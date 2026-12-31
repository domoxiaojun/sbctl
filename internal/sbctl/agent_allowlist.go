package sbctl

import (
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
)

const agentAccessMetaKey = "agent-access-settings"

type storedAgentAccessSettings struct {
	AllowAnyIP               *bool    `json:"allow_any_ip,omitempty"`
	AutoAllowRegisteredNodes bool     `json:"auto_allow_registered_nodes"`
	ExtraCIDRs               []string `json:"extra_cidrs"`
	UpdatedAt                string   `json:"updated_at,omitempty"`
}

type AgentAccessSettingsInput struct {
	AllowAnyIP               *bool    `json:"allow_any_ip,omitempty"`
	AutoAllowRegisteredNodes bool     `json:"auto_allow_registered_nodes"`
	ExtraCIDRs               []string `json:"extra_cidrs"`
}

func isDefaultLoopbackAllowlist(cidrs []string) bool {
	if cidrs == nil {
		return true
	}
	return len(cidrs) == 2 && cidrs[0] == "127.0.0.0/8" && cidrs[1] == "::1/128"
}

func defaultAllowAnyIP(s Settings) bool {
	// Default to token-authenticated direct access when no custom static IP allowlist
	// is configured in server.toml. Explicit static agent_allowed_cidrs (including [])
	// starts in strict mode until toggled in the UI.
	return isDefaultLoopbackAllowlist(s.AgentAllowedCIDRs)
}

func resolveAllowAnyIP(cfg storedAgentAccessSettings, s Settings) bool {
	if cfg.AllowAnyIP != nil {
		return *cfg.AllowAnyIP
	}
	return defaultAllowAnyIP(s)
}

func normalizeAgentAllowCIDR(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		fail("INVALID_REQUEST", "白名单条目不能为空", 422)
	}
	p, ok := proxyPrefix(s)
	if !ok {
		fail("INVALID_REQUEST", "Agent 白名单 IP/CIDR 格式无效: "+s, 422)
	}
	if p.Bits() == 0 {
		fail("INVALID_REQUEST", "安全策略禁止将全网段 (0.0.0.0/0 或 ::/0) 加入 Agent 白名单", 422)
	}
	return p.Masked().String()
}

func (a *AgentAccessSettingsInput) Validate() {
	if len(a.ExtraCIDRs) > 200 {
		fail("INVALID_REQUEST", "动态 Agent 白名单最多配置 200 条 CIDR", 422)
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(a.ExtraCIDRs))
	for _, raw := range a.ExtraCIDRs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		norm := normalizeAgentAllowCIDR(raw)
		if !seen[norm] {
			seen[norm] = true
			clean = append(clean, norm)
		}
	}
	sort.Strings(clean)
	a.ExtraCIDRs = clean
}

func loadAgentAccessTx(d *DB) storedAgentAccessSettings {
	out := storedAgentAccessSettings{ExtraCIDRs: []string{}}
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", agentAccessMetaKey)); raw != "" {
		_ = Attempt(func() { decode([]byte(raw), &out) })
	}
	if out.ExtraCIDRs == nil {
		out.ExtraCIDRs = []string{}
	}
	return out
}

func (c *Control) invalidateAgentAllowlist() {
	c.hub().invalidateAgentAllowlist()
}

func (c *Control) loadAgentAllowlistCache() (agentAllowlistSnapshot, error) {
	snap := agentAllowlistSnapshot{allowAnyIP: defaultAllowAnyIP(c.Settings)}
	err := Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cfg := loadAgentAccessTx(d)
			snap.allowAnyIP = resolveAllowAnyIP(cfg, c.Settings)
			snap.autoAllowNodes = cfg.AutoAllowRegisteredNodes
			for _, cidr := range cfg.ExtraCIDRs {
				if p, ok := proxyPrefix(cidr); ok && p.Bits() > 0 {
					snap.extraPrefixes = append(snap.extraPrefixes, p)
				}
			}
			if cfg.AutoAllowRegisteredNodes {
				snap.nodeIPs = map[netip.Addr]bool{}
				for _, r := range d.Rows("SELECT management_address FROM nodes WHERE enabled=1") {
					if a, err := netip.ParseAddr(strings.TrimSpace(str(r["management_address"]))); err == nil {
						snap.nodeIPs[a.Unmap()] = true
					}
				}
			}
		})
	})
	return snap, err
}

func (c *Control) agentAllowsAnyIP() bool {
	return c.hub().getAgentAllowlist(c.loadAgentAllowlistCache).allowAnyIP
}

func (c *Control) allowsAgentPeer(rawAddr string) bool {
	host := rawAddr
	if h, _, err := net.SplitHostPort(rawAddr); err == nil {
		host = h
	}
	a, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return false
	}
	a = a.Unmap()
	snap := c.hub().getAgentAllowlist(c.loadAgentAllowlistCache)
	if snap.allowAnyIP {
		return true
	}
	if c.Settings.allowsAgentPeer(rawAddr) {
		return true
	}
	for _, p := range snap.extraPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	if snap.autoAllowNodes && snap.nodeIPs[a] {
		return true
	}
	return false
}

func (c *Control) AgentAccessSettings() M {
	var cfg storedAgentAccessSettings
	registered := []string{}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		cfg = loadAgentAccessTx(d)
		for _, r := range d.Rows("SELECT DISTINCT management_address FROM nodes WHERE enabled=1 ORDER BY management_address") {
			if addr := strings.TrimSpace(str(r["management_address"])); addr != "" {
				registered = append(registered, addr)
			}
		}
	})
	staticCIDRs := append([]string{}, c.Settings.AgentAllowedCIDRs...)
	if staticCIDRs == nil {
		staticCIDRs = []string{"127.0.0.0/8", "::1/128"}
	}
	var updatedAt any
	if cfg.UpdatedAt != "" {
		updatedAt = cfg.UpdatedAt
	}
	return M{
		"allow_any_ip":                resolveAllowAnyIP(cfg, c.Settings),
		"auto_allow_registered_nodes": cfg.AutoAllowRegisteredNodes,
		"extra_cidrs":                 cfg.ExtraCIDRs,
		"static_cidrs":                staticCIDRs,
		"registered_node_ips":         registered,
		"updated_at":                  updatedAt,
	}
}

func (c *Control) SaveAgentAccessSettings(actor, key string, req AgentAccessSettingsInput) M {
	req.Validate()
	path := "/settings/agent-access"
	var out M
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		allowAny := false
		if req.AllowAnyIP != nil {
			allowAny = *req.AllowAnyIP
		}
		stored := storedAgentAccessSettings{
			AllowAnyIP:               &allowAny,
			AutoAllowRegisteredNodes: req.AutoAllowRegisteredNodes,
			ExtraCIDRs:               req.ExtraCIDRs,
			UpdatedAt:                now(),
		}
		putMeta(d, agentAccessMetaKey, string(canonical(stored)))
		registered := []string{}
		for _, r := range d.Rows("SELECT DISTINCT management_address FROM nodes WHERE enabled=1 ORDER BY management_address") {
			if addr := strings.TrimSpace(str(r["management_address"])); addr != "" {
				registered = append(registered, addr)
			}
		}
		staticCIDRs := append([]string{}, c.Settings.AgentAllowedCIDRs...)
		if staticCIDRs == nil {
			staticCIDRs = []string{"127.0.0.0/8", "::1/128"}
		}
		out = M{
			"allow_any_ip":                allowAny,
			"auto_allow_registered_nodes": stored.AutoAllowRegisteredNodes,
			"extra_cidrs":                 stored.ExtraCIDRs,
			"static_cidrs":                staticCIDRs,
			"registered_node_ips":         registered,
			"updated_at":                  stored.UpdatedAt,
		}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "update_agent_access", "controller", fmt.Sprintf("更新 Agent 访问控制（允许任意 IP 凭 Token 直连=%v，自动放行已登记节点=%v，额外 CIDR=%d 条）", allowAny, stored.AutoAllowRegisteredNodes, len(stored.ExtraCIDRs)))
	})
	if !replayed {
		c.invalidateAgentAllowlist()
	}
	return out
}
