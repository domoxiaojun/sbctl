package sbctl

import (
	"fmt"
	"net/netip"
	"sbctl/internal/agent"
	"strings"
)

const agentAccessMetaKey = agent.AccessMetaKey

type storedAgentAccessSettings = agent.StoredAccessSettings
type AgentAccessSettingsInput = agent.AccessSettingsInput

func isDefaultLoopbackAllowlist(cidrs []string) bool {
	return agent.IsDefaultLoopbackAllowlist(cidrs)
}

func defaultAllowAnyIP(s Settings) bool {
	return isDefaultLoopbackAllowlist(s.AgentAllowedCIDRs)
}

func resolveAllowAnyIP(cfg storedAgentAccessSettings, s Settings) bool {
	if cfg.AllowAnyIP != nil {
		return *cfg.AllowAnyIP
	}
	return defaultAllowAnyIP(s)
}

func normalizeAgentAllowCIDR(raw string) string { return agent.NormalizeAllowCIDR(raw) }
func loadAgentAccessTx(d *DB) storedAgentAccessSettings { return agent.LoadAccessTx(d) }

func (c *Control) invalidateAgentAllowlist() {
	c.hub().invalidateAgentAllowlist()
}

func (c *Control) loadAgentAllowlistCache() (agentAllowlistSnapshot, error) {
	snap := agentAllowlistSnapshot{AllowAnyIP: defaultAllowAnyIP(c.Settings)}
	err := Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cfg := loadAgentAccessTx(d)
			snap.AllowAnyIP = resolveAllowAnyIP(cfg, c.Settings)
			snap.AutoAllowNodes = cfg.AutoAllowRegisteredNodes
			for _, cidr := range cfg.ExtraCIDRs {
				if p, ok := proxyPrefix(cidr); ok && p.Bits() > 0 {
					snap.ExtraPrefixes = append(snap.ExtraPrefixes, p)
				}
			}
			if cfg.AutoAllowRegisteredNodes {
				snap.NodeIPs = map[netip.Addr]bool{}
				for _, r := range d.Rows("SELECT management_address FROM nodes WHERE enabled=1") {
					if a, err := netip.ParseAddr(strings.TrimSpace(str(r["management_address"]))); err == nil {
						snap.NodeIPs[a.Unmap()] = true
					}
				}
			}
		})
	})
	return snap, err
}

func (c *Control) agentAllowsAnyIP() bool {
	return c.hub().getAgentAllowlist(c.loadAgentAllowlistCache).AllowAnyIP
}

func (c *Control) allowsAgentPeer(rawAddr string) bool {
	snap := c.hub().getAgentAllowlist(c.loadAgentAllowlistCache)
	return agent.AllowsPeer(rawAddr, snap, c.Settings.allowsAgentPeer)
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
