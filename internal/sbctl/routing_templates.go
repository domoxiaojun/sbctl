package sbctl

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

const (
	routingTemplatesMetaKey        = "routing-templates"
	routingTemplateHistoryMetaKey  = "routing-template-history"
	routingNodeBindingsMetaKey     = "routing-node-bindings"
	routingNodeAppliedMetaPrefix   = "routing-node-applied:"
	maxRoutingTemplates            = 64
	maxRoutingTemplateHistoryPerID = 20
	maxRoutingRulesPerTemplate     = 200
	maxRoutingRuleSetsPerTemplate  = 64
	maxRoutingCustomRulesPerNode   = 100
)

type RoutingTemplateRevision struct {
	RevisionID string          `json:"revision_id"`
	TemplateID string          `json:"template_id"`
	SavedAt    string          `json:"saved_at"`
	SavedBy    string          `json:"saved_by"`
	Note       string          `json:"note"`
	RuleCount  int             `json:"rule_count"`
	SetCount   int             `json:"set_count"`
	Snapshot   RoutingTemplate `json:"snapshot"`
}

func loadRoutingTemplateHistory(d *DB) map[string][]RoutingTemplateRevision {
	raw := str(d.Value("SELECT value FROM meta WHERE key=?", routingTemplateHistoryMetaKey))
	out := map[string][]RoutingTemplateRevision{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func saveRoutingTemplateHistory(d *DB, hist map[string][]RoutingTemplateRevision) {
	d.Exec("INSERT INTO meta(key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", routingTemplateHistoryMetaKey, string(canonical(hist)))
}

func recordRoutingTemplateRevision(d *DB, tpl RoutingTemplate, actor, note string) {
	hist := loadRoutingTemplateHistory(d)
	list := hist[tpl.ID]
	rev := RoutingTemplateRevision{
		RevisionID: identifier("rtrev"),
		TemplateID: tpl.ID,
		SavedAt:    now(),
		SavedBy:    actor,
		Note:       note,
		RuleCount:  len(tpl.Rules),
		SetCount:   len(tpl.RuleSets),
		Snapshot:   tpl,
	}
	list = append([]RoutingTemplateRevision{rev}, list...)
	if len(list) > maxRoutingTemplateHistoryPerID {
		list = list[:maxRoutingTemplateHistoryPerID]
	}
	hist[tpl.ID] = list
	saveRoutingTemplateHistory(d, hist)
}

type RoutingRuleSet struct {
	Tag            string `json:"tag"`
	Type           string `json:"type"`   // "remote" | "local"
	Format         string `json:"format"` // "binary" | "source"
	URL            string `json:"url,omitempty"`
	Path           string `json:"path,omitempty"`
	DownloadDetour string `json:"download_detour,omitempty"`
	UpdateInterval string `json:"update_interval,omitempty"`
}

type RoutingTemplateRule struct {
	ID        string   `json:"id"`
	Name      string   `json:"name,omitempty"`
	Enabled   bool     `json:"enabled"`
	MatchType string   `json:"match_type"` // domain_suffix | domain | domain_keyword | ip_cidr | rule_set | protocol | port | ip_is_private | inbound
	Values    []string `json:"values,omitempty"`
	Action    string   `json:"action"` // route | reject | sniff | hijack-dns | resolve
	Outbound  string   `json:"outbound,omitempty"`
}

type RoutingTemplate struct {
	ID            string                `json:"id"`
	Name          string                `json:"name"`
	Description   string                `json:"description,omitempty"`
	Builtin       bool                  `json:"builtin,omitempty"`
	RuleSets      []RoutingRuleSet      `json:"rule_sets"`
	Rules         []RoutingTemplateRule `json:"rules"`
	FinalOutbound string                `json:"final_outbound,omitempty"`
	UpdatedAt     string                `json:"updated_at,omitempty"`
}

type NodeRoutingBinding struct {
	NodeID          string                `json:"node_id"`
	TemplateIDs     []string              `json:"template_ids"`
	OutboundMap     map[string]string     `json:"outbound_map"`
	DisabledRuleIDs []string              `json:"disabled_rule_ids"`
	CustomRules     []RoutingTemplateRule `json:"custom_rules"`
	FinalOutbound   string                `json:"final_outbound,omitempty"`
	UpdatedAt       string                `json:"updated_at,omitempty"`
}

type NodeRoutingBindingInput struct {
	TemplateIDs     []string              `json:"template_ids"`
	OutboundMap     map[string]string     `json:"outbound_map,omitempty"`
	DisabledRuleIDs []string              `json:"disabled_rule_ids,omitempty"`
	CustomRules     []RoutingTemplateRule `json:"custom_rules,omitempty"`
	FinalOutbound   string                `json:"final_outbound,omitempty"`
	Apply           bool                  `json:"apply,omitempty"`
}

type RoutingSyncInput struct {
	NodeIDs []string `json:"node_ids,omitempty"`
}

type storedRoutingNodeApplied struct {
	CompiledHash string   `json:"compiled_hash"`
	RuleHashes   []string `json:"rule_hashes"`
	RuleSetTags  []string `json:"rule_set_tags"`
	AppliedAt    string   `json:"applied_at"`
}

type RoutingRuleSetCatalogItem struct {
	Tag         string `json:"tag"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Format      string `json:"format"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

var builtinRuleSetCatalog = []RoutingRuleSetCatalogItem{
	{
		Tag:         "geosite-openai",
		Name:        "OpenAI / ChatGPT",
		Category:    "AI",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-openai.srs",
		Description: "OpenAI、ChatGPT 及相关 API 域名规则集",
	},
	{
		Tag:         "geosite-anthropic",
		Name:        "Anthropic / Claude",
		Category:    "AI",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-anthropic.srs",
		Description: "Anthropic / Claude 域名规则集",
	},
	{
		Tag:         "geosite-google-gemini",
		Name:        "Google Gemini",
		Category:    "AI",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-google-gemini.srs",
		Description: "Google Gemini / AI Studio 域名规则集",
	},
	{
		Tag:         "geosite-netflix",
		Name:        "Netflix",
		Category:    "流媒体",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-netflix.srs",
		Description: "Netflix 流媒体解锁域名规则集",
	},
	{
		Tag:         "geosite-disney",
		Name:        "Disney+",
		Category:    "流媒体",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-disney.srs",
		Description: "Disney+ 流媒体解锁域名规则集",
	},
	{
		Tag:         "geosite-youtube",
		Name:        "YouTube",
		Category:    "流媒体",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-youtube.srs",
		Description: "YouTube 域名规则集",
	},
	{
		Tag:         "geosite-category-ads-all",
		Name:        "常见广告拦截",
		Category:    "拦截",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ads-all.srs",
		Description: "主流广告与追踪域名规则集",
	},
	{
		Tag:         "geosite-cn",
		Name:        "中国大陆常见域名",
		Category:    "直连",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs",
		Description: "中国大陆常用网站域名规则集",
	},
	{
		Tag:         "geoip-cn",
		Name:        "中国大陆 IP 网段",
		Category:    "直连",
		Format:      "binary",
		URL:         "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs",
		Description: "中国大陆 IP 段规则集",
	},
}

func defaultRoutingTemplates() []RoutingTemplate {
	return []RoutingTemplate{
		{
			ID:          "tpl-standard",
			Name:        "标准出海分流",
			Description: "私有地址与常见广告防护基础模板，适合大多数直出落地节点。",
			Builtin:     true,
			RuleSets: []RoutingRuleSet{
				{
					Tag:            "geosite-category-ads-all",
					Type:           "remote",
					Format:         "binary",
					URL:            "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ads-all.srs",
					DownloadDetour: "direct",
					UpdateInterval: "1d",
				},
			},
			Rules: []RoutingTemplateRule{
				{
					ID:        "std-private-direct",
					Name:      "私有与局域网 IP 拦截回流",
					Enabled:   true,
					MatchType: "ip_is_private",
					Action:    "reject",
				},
				{
					ID:        "std-ads-reject",
					Name:      "屏蔽常见广告域名",
					Enabled:   true,
					MatchType: "rule_set",
					Values:    []string{"geosite-category-ads-all"},
					Action:    "reject",
				},
			},
			FinalOutbound: "direct",
		},
		{
			ID:          "tpl-ai-unlock",
			Name:        "AI 与流媒体落地分流",
			Description: "将 OpenAI、Claude、Gemini 与 Netflix 流量导向 {{unlock}} 槽位（可在单节点绑定为 WARP 或家宽出站）。",
			Builtin:     true,
			RuleSets: []RoutingRuleSet{
				{
					Tag:            "geosite-openai",
					Type:           "remote",
					Format:         "binary",
					URL:            "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-openai.srs",
					DownloadDetour: "direct",
					UpdateInterval: "1d",
				},
				{
					Tag:            "geosite-anthropic",
					Type:           "remote",
					Format:         "binary",
					URL:            "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-anthropic.srs",
					DownloadDetour: "direct",
					UpdateInterval: "1d",
				},
				{
					Tag:            "geosite-google-gemini",
					Type:           "remote",
					Format:         "binary",
					URL:            "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-google-gemini.srs",
					DownloadDetour: "direct",
					UpdateInterval: "1d",
				},
				{
					Tag:            "geosite-netflix",
					Type:           "remote",
					Format:         "binary",
					URL:            "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-netflix.srs",
					DownloadDetour: "direct",
					UpdateInterval: "1d",
				},
			},
			Rules: []RoutingTemplateRule{
				{
					ID:        "ai-openai-claude",
					Name:      "AI 平台走解锁落地",
					Enabled:   true,
					MatchType: "rule_set",
					Values:    []string{"geosite-openai", "geosite-anthropic", "geosite-google-gemini"},
					Action:    "route",
					Outbound:  "{{unlock}}",
				},
				{
					ID:        "media-netflix",
					Name:      "Netflix 走解锁落地",
					Enabled:   true,
					MatchType: "rule_set",
					Values:    []string{"geosite-netflix"},
					Action:    "route",
					Outbound:  "{{unlock}}",
				},
			},
		},
		{
			ID:          "tpl-abuse-shield",
			Name:        "防滥用与邮件端口拦截",
			Description: "阻断 BitTorrent 协议及 SMTP 垃圾邮件端口，降低 VPS 封机风险。",
			Builtin:     true,
			RuleSets:    []RoutingRuleSet{},
			Rules: []RoutingTemplateRule{
				{
					ID:        "shield-bt",
					Name:      "拦截 BitTorrent",
					Enabled:   true,
					MatchType: "protocol",
					Values:    []string{"bittorrent"},
					Action:    "reject",
				},
				{
					ID:        "shield-smtp",
					Name:      "拦截 SMTP 端口",
					Enabled:   true,
					MatchType: "port",
					Values:    []string{"25", "465", "587"},
					Action:    "reject",
				},
			},
		},
	}
}

func loadRoutingTemplates(d *DB) []RoutingTemplate {
	raw := str(d.Value("SELECT value FROM meta WHERE key=?", routingTemplatesMetaKey))
	if raw == "" {
		return defaultRoutingTemplates()
	}
	var list []RoutingTemplate
	if err := json.Unmarshal([]byte(raw), &list); err != nil || list == nil {
		return defaultRoutingTemplates()
	}
	for i := range list {
		if list[i].RuleSets == nil {
			list[i].RuleSets = []RoutingRuleSet{}
		}
		if list[i].Rules == nil {
			list[i].Rules = []RoutingTemplateRule{}
		}
	}
	return list
}

func saveRoutingTemplates(d *DB, list []RoutingTemplate) {
	putMeta(d, routingTemplatesMetaKey, string(canonical(list)))
}

func loadNodeRoutingBindings(d *DB) map[string]NodeRoutingBinding {
	raw := str(d.Value("SELECT value FROM meta WHERE key=?", routingNodeBindingsMetaKey))
	if raw == "" {
		return map[string]NodeRoutingBinding{}
	}
	var bindings map[string]NodeRoutingBinding
	if err := json.Unmarshal([]byte(raw), &bindings); err != nil || bindings == nil {
		return map[string]NodeRoutingBinding{}
	}
	for id, b := range bindings {
		b.NodeID = id
		if b.TemplateIDs == nil {
			b.TemplateIDs = []string{}
		}
		if b.OutboundMap == nil {
			b.OutboundMap = map[string]string{}
		}
		if b.DisabledRuleIDs == nil {
			b.DisabledRuleIDs = []string{}
		}
		if b.CustomRules == nil {
			b.CustomRules = []RoutingTemplateRule{}
		}
		bindings[id] = b
	}
	return bindings
}

func saveNodeRoutingBindings(d *DB, bindings map[string]NodeRoutingBinding) {
	putMeta(d, routingNodeBindingsMetaKey, string(canonical(bindings)))
}

func loadRoutingNodeApplied(d *DB, nodeID string) *storedRoutingNodeApplied {
	raw := str(d.Value("SELECT value FROM meta WHERE key=?", routingNodeAppliedMetaPrefix+nodeID))
	if raw == "" {
		return nil
	}
	var applied storedRoutingNodeApplied
	if err := json.Unmarshal([]byte(raw), &applied); err != nil {
		return nil
	}
	return &applied
}

func saveRoutingNodeApplied(d *DB, nodeID string, applied storedRoutingNodeApplied) {
	putMeta(d, routingNodeAppliedMetaPrefix+nodeID, string(canonical(applied)))
}

var allowedRoutingMatchTypes = []string{
	"domain_suffix", "domain", "domain_keyword", "ip_cidr",
	"rule_set", "protocol", "port", "ip_is_private", "inbound",
}

var allowedRoutingActions = []string{
	"route", "reject", "sniff", "hijack-dns", "resolve",
}

func normalizeRoutingRuleSet(rs RoutingRuleSet) RoutingRuleSet {
	rs.Tag = strings.TrimSpace(rs.Tag)
	rs.Type = strings.TrimSpace(rs.Type)
	rs.Format = strings.TrimSpace(rs.Format)
	rs.URL = strings.TrimSpace(rs.URL)
	rs.Path = strings.TrimSpace(rs.Path)
	rs.DownloadDetour = strings.TrimSpace(rs.DownloadDetour)
	rs.UpdateInterval = strings.TrimSpace(rs.UpdateInterval)
	if rs.Tag == "" || !match(`^[a-zA-Z0-9._-]{1,64}$`, rs.Tag) {
		fail("INVALID_REQUEST", fmt.Sprintf("规则集标识无效：%s", rs.Tag), 422)
	}
	if rs.Type == "" {
		rs.Type = "remote"
	}
	if rs.Type != "remote" && rs.Type != "local" {
		fail("INVALID_REQUEST", "规则集类型仅支持 remote 或 local", 422)
	}
	if rs.Format == "" {
		rs.Format = "binary"
	}
	if rs.Format != "binary" && rs.Format != "source" {
		fail("INVALID_REQUEST", "规则集格式仅支持 binary 或 source", 422)
	}
	if rs.Type == "remote" {
		if strings.ContainsAny(rs.URL, "\x00\r\n") {
			fail("INVALID_REQUEST", fmt.Sprintf("远程规则集 %s URL 包含非法字符", rs.Tag), 422)
		}
		u, err := url.Parse(rs.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
			fail("INVALID_REQUEST", fmt.Sprintf("远程规则集 %s 需要有效的 HTTP(S) URL", rs.Tag), 422)
		}
		host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
		if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
			fail("INVALID_REQUEST", fmt.Sprintf("远程规则集 %s 不允许指向本机或内网域名", rs.Tag), 422)
		}
		if ip, err := netip.ParseAddr(host); err == nil {
			ip = ip.Unmap()
			if ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast() {
				fail("INVALID_REQUEST", fmt.Sprintf("远程规则集 %s 不允许指向回环或内网 IP", rs.Tag), 422)
			}
		}
	} else {
		if rs.Path == "" || strings.ContainsAny(rs.Path, "\x00\r\n") {
			fail("INVALID_REQUEST", fmt.Sprintf("本地规则集 %s 需要填写有效文件路径", rs.Tag), 422)
		}
		cleaned := filepath.ToSlash(filepath.Clean(rs.Path))
		if !strings.HasPrefix(cleaned, "/etc/sing-box/") && !strings.HasPrefix(cleaned, "/var/lib/sing-box/") {
			fail("INVALID_REQUEST", fmt.Sprintf("本地规则集 %s 路径须位于 /etc/sing-box/ 或 /var/lib/sing-box/ 目录内", rs.Tag), 422)
		}
		if strings.Contains(rs.Path, "..") {
			fail("INVALID_REQUEST", fmt.Sprintf("本地规则集 %s 路径不允许包含 ..", rs.Tag), 422)
		}
		rs.Path = cleaned
	}
	if rs.DownloadDetour != "" && !match(`^[a-zA-Z0-9._-]{1,64}$`, rs.DownloadDetour) {
		fail("INVALID_REQUEST", fmt.Sprintf("规则集 %s 的 download_detour 标识无效", rs.Tag), 422)
	}
	return rs
}

func normalizeRoutingRule(r RoutingTemplateRule, idx int) RoutingTemplateRule {
	r.ID = strings.TrimSpace(r.ID)
	if r.ID == "" {
		r.ID = fmt.Sprintf("rule-%d", idx+1)
	}
	if strings.ContainsAny(r.ID, "\x00\r\n") || len(r.ID) > 80 {
		fail("INVALID_REQUEST", "规则标识无效", 422)
	}
	r.Name = strings.TrimSpace(r.Name)
	if strings.ContainsAny(r.Name, "\x00\r\n") {
		fail("INVALID_REQUEST", "规则名称包含非法控制字符", 422)
	}
	r.MatchType = strings.TrimSpace(r.MatchType)
	r.Action = strings.TrimSpace(r.Action)
	r.Outbound = strings.TrimSpace(r.Outbound)
	if !contains(allowedRoutingMatchTypes, r.MatchType) {
		fail("INVALID_REQUEST", fmt.Sprintf("不支持的匹配类型：%s", r.MatchType), 422)
	}
	if r.Action == "" {
		r.Action = "route"
	}
	if !contains(allowedRoutingActions, r.Action) {
		fail("INVALID_REQUEST", fmt.Sprintf("不支持的路由动作：%s", r.Action), 422)
	}
	if r.Action == "route" && r.Outbound == "" {
		r.Outbound = "direct"
	}
	if r.Outbound != "" {
		if strings.HasPrefix(r.Outbound, "{{") && strings.HasSuffix(r.Outbound, "}}") {
			slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.Outbound, "{{"), "}}"))
			if !match(`^[a-zA-Z0-9._-]{1,64}$`, slot) {
				fail("INVALID_REQUEST", fmt.Sprintf("出站槽位名称无效：%s", r.Outbound), 422)
			}
		} else if !match(`^[a-zA-Z0-9._-]{1,80}$`, r.Outbound) {
			fail("INVALID_REQUEST", fmt.Sprintf("出站标签无效：%s", r.Outbound), 422)
		}
	}
	vals := make([]string, 0, len(r.Values))
	seen := map[string]bool{}
	for _, raw := range r.Values {
		v := strings.TrimSpace(raw)
		if v == "" || seen[v] {
			continue
		}
		if strings.ContainsAny(v, "\x00\r\n") || len(v) > 256 {
			fail("INVALID_REQUEST", fmt.Sprintf("规则匹配值包含非法字符或过长：%s", v), 422)
		}
		switch r.MatchType {
		case "port":
			p, err := strconv.Atoi(v)
			if err != nil || p < 1 || p > 65535 {
				fail("INVALID_REQUEST", fmt.Sprintf("端口值无效：%s", v), 422)
			}
		case "ip_cidr":
			if _, err := netip.ParsePrefix(v); err != nil {
				if _, errIP := netip.ParseAddr(v); errIP != nil {
					fail("INVALID_REQUEST", fmt.Sprintf("IP/CIDR 格式无效：%s", v), 422)
				}
			}
		}
		seen[v] = true
		vals = append(vals, v)
	}
	if r.MatchType != "ip_is_private" && len(vals) == 0 {
		fail("INVALID_REQUEST", fmt.Sprintf("规则「%s」至少需要填写一个匹配值", firstNonEmpty(r.Name, r.ID)), 422)
	}
	r.Values = vals
	return r
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

func normalizeRoutingTemplate(in RoutingTemplate) RoutingTemplate {
	in.ID = strings.TrimSpace(in.ID)
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.FinalOutbound = strings.TrimSpace(in.FinalOutbound)
	if in.Name == "" || len(in.Name) > 80 {
		fail("INVALID_REQUEST", "模板名称不能为空且不超过 80 字", 422)
	}
	if in.ID == "" {
		in.ID = identifier("tpl")
	}
	if !match(`^[a-zA-Z0-9._-]{2,64}$`, in.ID) {
		fail("INVALID_REQUEST", "模板 ID 仅允许字母、数字及 ._- 符号", 422)
	}
	if len(in.RuleSets) > maxRoutingRuleSetsPerTemplate {
		fail("INVALID_REQUEST", fmt.Sprintf("单个模板最多包含 %d 个规则集", maxRoutingRuleSetsPerTemplate), 422)
	}
	if len(in.Rules) > maxRoutingRulesPerTemplate {
		fail("INVALID_REQUEST", fmt.Sprintf("单个模板最多包含 %d 条规则", maxRoutingRulesPerTemplate), 422)
	}
	seenRS := map[string]bool{}
	rsOut := make([]RoutingRuleSet, 0, len(in.RuleSets))
	for _, rs := range in.RuleSets {
		n := normalizeRoutingRuleSet(rs)
		if seenRS[n.Tag] {
			continue
		}
		seenRS[n.Tag] = true
		rsOut = append(rsOut, n)
	}
	in.RuleSets = rsOut

	rulesOut := make([]RoutingTemplateRule, 0, len(in.Rules))
	for i, r := range in.Rules {
		rulesOut = append(rulesOut, normalizeRoutingRule(r, i))
	}
	in.Rules = rulesOut
	in.UpdatedAt = now()
	return in
}

func resolveOutboundSlot(raw string, outboundMap map[string]string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "{{") && strings.HasSuffix(s, "}}") {
		slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "{{"), "}}"))
		if mapped := strings.TrimSpace(outboundMap[slot]); mapped != "" {
			return mapped
		}
		return "direct"
	}
	if s == "" {
		return "direct"
	}
	return s
}

func compileRoutingRuleToSingBox(r RoutingTemplateRule, outboundMap map[string]string) M {
	m := M{}
	switch r.MatchType {
	case "ip_is_private":
		m["ip_is_private"] = true
	case "port":
		ports := make([]int, 0, len(r.Values))
		for _, v := range r.Values {
			if p, err := strconv.Atoi(v); err == nil {
				ports = append(ports, p)
			}
		}
		m["port"] = ports
	default:
		if len(r.Values) == 1 {
			m[r.MatchType] = []string{r.Values[0]}
		} else {
			m[r.MatchType] = r.Values
		}
	}
	switch r.Action {
	case "route":
		m["outbound"] = resolveOutboundSlot(r.Outbound, outboundMap)
	default:
		m["action"] = r.Action
	}
	return m
}

func compileRoutingRuleSetToSingBox(rs RoutingRuleSet) M {
	m := M{
		"tag":    rs.Tag,
		"type":   rs.Type,
		"format": rs.Format,
	}
	if rs.Type == "remote" {
		m["url"] = rs.URL
		if rs.DownloadDetour != "" {
			m["download_detour"] = rs.DownloadDetour
		}
		if rs.UpdateInterval != "" {
			m["update_interval"] = rs.UpdateInterval
		}
	} else {
		m["path"] = rs.Path
	}
	return m
}

type compiledNodeRouting struct {
	Rules         []M
	RuleSets      []M
	RuleSetTags   []string
	FinalOutbound string
	Hash          string
	ActiveSlots   []string
}

func compileNodeRoutingPlan(templates []RoutingTemplate, binding NodeRoutingBinding) compiledNodeRouting {
	tplByID := map[string]RoutingTemplate{}
	for _, t := range templates {
		tplByID[t.ID] = t
	}
	disabled := map[string]bool{}
	for _, id := range binding.DisabledRuleIDs {
		disabled[id] = true
	}

	seenRS := map[string]bool{}
	ruleSets := make([]M, 0)
	ruleSetTags := make([]string, 0)
	rules := make([]M, 0)
	slotSet := map[string]bool{}
	finalOutbound := strings.TrimSpace(binding.FinalOutbound)

	// 1. Node-specific custom rules first (highest priority overrides).
	for _, r := range binding.CustomRules {
		if !r.Enabled {
			continue
		}
		if strings.HasPrefix(r.Outbound, "{{") && strings.HasSuffix(r.Outbound, "}}") {
			slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.Outbound, "{{"), "}}"))
			if slot != "" {
				slotSet[slot] = true
			}
		}
		rules = append(rules, compileRoutingRuleToSingBox(r, binding.OutboundMap))
	}

	// 2. Bound templates in priority order.
	for _, tid := range binding.TemplateIDs {
		tpl, ok := tplByID[tid]
		if !ok {
			continue
		}
		for _, rs := range tpl.RuleSets {
			if seenRS[rs.Tag] {
				continue
			}
			seenRS[rs.Tag] = true
			ruleSets = append(ruleSets, compileRoutingRuleSetToSingBox(rs))
			ruleSetTags = append(ruleSetTags, rs.Tag)
		}
		for _, r := range tpl.Rules {
			if !r.Enabled || disabled[r.ID] || disabled[tpl.ID+":"+r.ID] {
				continue
			}
			if strings.HasPrefix(r.Outbound, "{{") && strings.HasSuffix(r.Outbound, "}}") {
				slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.Outbound, "{{"), "}}"))
				if slot != "" {
					slotSet[slot] = true
				}
			}
			rules = append(rules, compileRoutingRuleToSingBox(r, binding.OutboundMap))
		}
		if finalOutbound == "" && tpl.FinalOutbound != "" {
			finalOutbound = tpl.FinalOutbound
		}
	}

	slots := make([]string, 0, len(slotSet))
	for s := range slotSet {
		slots = append(slots, s)
	}
	sort.Strings(slots)

	hash := digest(M{
		"rules":          rules,
		"rule_sets":      ruleSets,
		"final_outbound": finalOutbound,
	})
	return compiledNodeRouting{
		Rules:         rules,
		RuleSets:      ruleSets,
		RuleSetTags:   ruleSetTags,
		FinalOutbound: finalOutbound,
		Hash:          hash,
		ActiveSlots:   slots,
	}
}

func mergeCompiledRoutingIntoRoute(route M, prev *storedRoutingNodeApplied, plan compiledNodeRouting) (M, []string, []string) {
	next := M{}
	for k, v := range route {
		next[k] = v
	}

	prevRuleHashes := map[string]bool{}
	prevRSTags := map[string]bool{}
	if prev != nil {
		for _, h := range prev.RuleHashes {
			prevRuleHashes[h] = true
		}
		for _, t := range prev.RuleSetTags {
			prevRSTags[t] = true
		}
	}

	newRuleHashes := make([]string, 0, len(plan.Rules))
	newRuleSet := map[string]bool{}
	for _, r := range plan.Rules {
		h := digest(r)
		newRuleHashes = append(newRuleHashes, h)
		newRuleSet[h] = true
	}

	// Merge route.rules: keep leading sniff/dns infra rules, drop previous managed rules, insert new compiled rules, preserve manual custom rules.
	var existingRules []any
	if raw, ok := route["rules"].([]any); ok {
		existingRules = raw
	}
	cleanedRules := make([]any, 0, len(existingRules))
	for _, item := range existingRules {
		rm := mapping(item)
		if rm != nil {
			h := digest(rm)
			if prevRuleHashes[h] || newRuleSet[h] {
				continue
			}
		}
		cleanedRules = append(cleanedRules, item)
	}
	insertAt := 0
	for insertAt < len(cleanedRules) {
		rm := mapping(cleanedRules[insertAt])
		if rm != nil && isLeadingInfraRouteRule(rm) {
			insertAt++
			continue
		}
		break
	}
	mergedRules := make([]any, 0, len(cleanedRules)+len(plan.Rules))
	mergedRules = append(mergedRules, cleanedRules[:insertAt]...)
	for _, r := range plan.Rules {
		mergedRules = append(mergedRules, r)
	}
	mergedRules = append(mergedRules, cleanedRules[insertAt:]...)
	next["rules"] = mergedRules

	// Merge route.rule_set: preserve unrelated manual rule_sets, replace previous/new managed tags.
	newTagSet := map[string]bool{}
	for _, t := range plan.RuleSetTags {
		newTagSet[t] = true
	}
	var existingRS []any
	if raw, ok := route["rule_set"].([]any); ok {
		existingRS = raw
	}
	mergedRS := make([]any, 0, len(existingRS)+len(plan.RuleSets))
	for _, item := range existingRS {
		rm := mapping(item)
		tag := str(rm["tag"])
		if tag != "" && (prevRSTags[tag] || newTagSet[tag]) {
			continue
		}
		mergedRS = append(mergedRS, item)
	}
	for _, rs := range plan.RuleSets {
		mergedRS = append(mergedRS, rs)
	}
	if len(mergedRS) > 0 {
		next["rule_set"] = mergedRS
	} else {
		delete(next, "rule_set")
	}

	if plan.FinalOutbound != "" {
		next["final"] = plan.FinalOutbound
	}
	return next, newRuleHashes, plan.RuleSetTags
}

func (c *Control) RoutingTemplatesOverview() M {
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		templates := loadRoutingTemplates(d)
		bindings := loadNodeRoutingBindings(d)
		nodes := d.Rows("SELECT n.id,n.name,n.region,n.location,n.enabled,COALESCE(a.state,'offline') AS agent_state,COALESCE(a.last_seen,'') AS agent_last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id ORDER BY n.created_at DESC, n.id ASC")
		nodeViews := make([]M, 0, len(nodes))
		driftedCount := 0
		for _, row := range nodes {
			nodeID := str(row["id"])
			b, hasBinding := bindings[nodeID]
			if !hasBinding {
				b = NodeRoutingBinding{
					NodeID:          nodeID,
					TemplateIDs:     []string{},
					OutboundMap:     map[string]string{},
					DisabledRuleIDs: []string{},
					CustomRules:     []RoutingTemplateRule{},
				}
			}
			plan := compileNodeRoutingPlan(templates, b)
			applied := loadRoutingNodeApplied(d, nodeID)
			syncState := "unbound"
			hasDesired := len(b.TemplateIDs) > 0 || len(b.CustomRules) > 0 || b.FinalOutbound != ""
			hasStaleApplied := applied != nil && (len(applied.RuleHashes) > 0 || len(applied.RuleSetTags) > 0)
			if hasDesired || hasStaleApplied {
				if applied != nil && applied.CompiledHash == plan.Hash {
					syncState = "synced"
				} else {
					syncState = "drifted"
					driftedCount++
				}
			}
			appliedAt := ""
			if applied != nil {
				appliedAt = applied.AppliedAt
			}
			nodeViews = append(nodeViews, M{
				"node_id":             nodeID,
				"node_name":           str(row["name"]),
				"region":              str(row["region"]),
				"location":            str(row["location"]),
				"enabled":             integer(row["enabled"]) != 0,
				"agent_state":         func() string { if agentOnline(str(row["agent_state"]), str(row["agent_last_seen"])) { return "online" }; return "offline" }(),
				"binding":             b,
				"sync_state":          syncState,
				"compiled_rule_count": len(plan.Rules),
				"rule_set_count":      len(plan.RuleSets),
				"active_slots":        plan.ActiveSlots,
				"applied_at":          appliedAt,
			})
		}
		out = M{
			"templates":        templates,
			"node_bindings":    nodeViews,
			"drifted_count":    driftedCount,
			"rule_set_catalog": builtinRuleSetCatalog,
		}
	})
	return out
}

func (c *Control) runRoutingIdempotent(actor, key, path string, req any, fn func() M) M {
	if strings.TrimSpace(key) == "" {
		return fn()
	}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, req)
		})
		if out != nil {
			return
		}
		res := fn()
		out = res
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, req); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, req, out, 200, false)
		})
	})
	return out
}

func (c *Control) SaveRoutingTemplateWithKey(actor, key string, in RoutingTemplate) M {
	return c.runRoutingIdempotent(actor, key, "/routing/templates", in, func() M {
		return c.SaveRoutingTemplate(in, actor)
	})
}

func (c *Control) DeleteRoutingTemplateWithKey(actor, key, id string) M {
	return c.runRoutingIdempotent(actor, key, "/routing/templates/"+id+"/delete", M{"id": id}, func() M {
		return c.DeleteRoutingTemplate(id, actor)
	})
}

func (c *Control) RollbackRoutingTemplateWithKey(actor, key, templateID, revisionID string) M {
	return c.runRoutingIdempotent(actor, key, "/routing/templates/"+templateID+"/rollback", M{"revision_id": revisionID}, func() M {
		return c.RollbackRoutingTemplate(templateID, revisionID, actor)
	})
}

func (c *Control) UpdateNodeRoutingBindingWithKey(actor, key, nodeID string, in NodeRoutingBindingInput) M {
	return c.runRoutingIdempotent(actor, key, "/nodes/"+nodeID+"/routing-binding", in, func() M {
		return c.UpdateNodeRoutingBinding(nodeID, in, actor)
	})
}

func (c *Control) SyncRoutingTemplatesWithKey(actor, key string, in RoutingSyncInput) M {
	return c.runRoutingIdempotent(actor, key, "/routing/sync", in, func() M {
		return c.SyncRoutingTemplates(in, actor)
	})
}

func (c *Control) SaveRoutingTemplate(in RoutingTemplate, actor string) M {
	tpl := normalizeRoutingTemplate(in)
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		list := loadRoutingTemplates(d)
		replaced := false
		for i := range list {
			if list[i].ID == tpl.ID {
				tpl.Builtin = list[i].Builtin
				list[i] = tpl
				replaced = true
				break
			}
		}
		if !replaced {
			if len(list) >= maxRoutingTemplates {
				fail("INVALID_REQUEST", fmt.Sprintf("最多支持 %d 个分流规则模板", maxRoutingTemplates), 422)
			}
			list = append(list, tpl)
		}
		saveRoutingTemplates(d, list)
		recordRoutingTemplateRevision(d, tpl, actor, fmt.Sprintf("保存 %d 条规则 / %d 个规则集", len(tpl.Rules), len(tpl.RuleSets)))
		audit(d, actor, "save_routing_template", tpl.ID, fmt.Sprintf("保存分流规则模板 %s（%d 条规则，%d 个规则集）", tpl.Name, len(tpl.Rules), len(tpl.RuleSets)))
	})
	out = c.RoutingTemplatesOverview()
	out["saved_template"] = tpl
	return out
}

func (c *Control) DeleteRoutingTemplate(id string, actor string) M {
	id = strings.TrimSpace(id)
	if id == "" {
		fail("INVALID_REQUEST", "模板 ID 不能为空", 422)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		list := loadRoutingTemplates(d)
		next := make([]RoutingTemplate, 0, len(list))
		found := false
		for _, t := range list {
			if t.ID == id {
				found = true
				continue
			}
			next = append(next, t)
		}
		if !found {
			fail("NOT_FOUND", "分流规则模板不存在", 404)
		}
		saveRoutingTemplates(d, next)
		bindings := loadNodeRoutingBindings(d)
		for nodeID, b := range bindings {
			filtered := make([]string, 0, len(b.TemplateIDs))
			for _, tid := range b.TemplateIDs {
				if tid != id {
					filtered = append(filtered, tid)
				}
			}
			b.TemplateIDs = filtered
			bindings[nodeID] = b
		}
		saveNodeRoutingBindings(d, bindings)
		audit(d, actor, "delete_routing_template", id, "删除分流规则模板 "+id)
	})
	return c.RoutingTemplatesOverview()
}

func (c *Control) applyCompiledRoutingToNode(nodeID string, actor string) M {
	var templates []RoutingTemplate
	var binding NodeRoutingBinding
	var prev *storedRoutingNodeApplied
	var hasNode bool
	var isAgentOnline bool
	var baseHash string
	var currentRoute M
	var draft NodeDraft
	var expectedVersion int64

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT n.id,COALESCE(a.state,'offline') AS agent_state,COALESCE(a.last_seen,'') AS agent_last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id WHERE n.id=?", nodeID)
		if row == nil {
			return
		}
		hasNode = true
		isAgentOnline = agentOnline(str(row["agent_state"]), str(row["agent_last_seen"]))
		templates = loadRoutingTemplates(d)
		bindings := loadNodeRoutingBindings(d)
		binding = bindings[nodeID]
		binding.NodeID = nodeID
		prev = loadRoutingNodeApplied(d, nodeID)

		var ok bool
		draft, expectedVersion, ok = loadNodeDraftAndVersionTx(d, nodeID)
		if !ok {
			hasNode = false
			return
		}
		snap := d.One("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", nodeID)
		if snap != nil {
			if rawCipher := str(snap["config_ciphertext"]); rawCipher != "" {
				var cfg M
				if err := Attempt(func() { cfg = mapping(c.Vault.Decrypt(rawCipher)) }); err == nil && cfg != nil {
					baseHash = configSectionsHash(cfg)
					if cfg["route"] != nil {
						currentRoute = mapping(cfg["route"])
					}
				}
			}
		}
	})

	if !hasNode {
		return M{"node_id": nodeID, "status": "failed", "message": "节点不存在"}
	}
	if !isAgentOnline {
		return M{"node_id": nodeID, "status": "skipped", "message": "节点 Agent 离线，已保存绑定配置，上线后可一键同步"}
	}
	if baseHash == "" {
		return M{"node_id": nodeID, "status": "skipped", "message": "尚未读取过节点配置基线，请先在节点详情读取一次配置"}
	}
	if currentRoute == nil {
		currentRoute = M{}
	}

	plan := compileNodeRoutingPlan(templates, binding)
	mergedRoute, newRuleHashes, newRSTags := mergeCompiledRoutingIntoRoute(currentRoute, prev, plan)

	pendingApplied := &storedRoutingNodeApplied{
		CompiledHash: plan.Hash,
		RuleHashes:   newRuleHashes,
		RuleSetTags:  newRSTags,
	}
	var jobResp M
	err := Attempt(func() {
		jobKey := "routing-sync-" + identifier("job")
		jobResp = c.SubmitNodeJob(actor, jobKey, NodeJobInput{
			Kind:            "config_change",
			Draft:           draft,
			ExpectedVersion: expectedVersion,
			ConfigChange: &ConfigChange{
				BaseHash: baseHash,
				Section:  "route",
				Content:  mergedRoute,
			},
			PendingRoutingApplied: pendingApplied,
		})
	})
	if err != nil {
		return M{"node_id": nodeID, "status": "failed", "message": PublicFault(err).Message}
	}
	return M{
		"node_id": nodeID,
		"status":  "queued",
		"job_id":  str(jobResp["job_id"]),
		"message": "已提交分流配置预检与热生效任务",
	}
}

func (c *Control) UpdateNodeRoutingBinding(nodeID string, in NodeRoutingBindingInput, actor string) M {
	nodeID = strings.TrimSpace(nodeID)
	if len(in.CustomRules) > maxRoutingCustomRulesPerNode {
		fail("INVALID_REQUEST", fmt.Sprintf("单节点自定义规则最多支持 %d 条", maxRoutingCustomRulesPerNode), 422)
	}
	var saved NodeRoutingBinding
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if d.Value("SELECT 1 FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		templates := loadRoutingTemplates(d)
		validTpl := map[string]bool{}
		for _, t := range templates {
			validTpl[t.ID] = true
		}
		tplIDs := make([]string, 0, len(in.TemplateIDs))
		seen := map[string]bool{}
		for _, id := range in.TemplateIDs {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] || !validTpl[id] {
				continue
			}
			seen[id] = true
			tplIDs = append(tplIDs, id)
		}
		outMap := map[string]string{}
		for k, v := range in.OutboundMap {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k != "" && v != "" {
				outMap[k] = v
			}
		}
		disabled := make([]string, 0, len(in.DisabledRuleIDs))
		seenDis := map[string]bool{}
		for _, id := range in.DisabledRuleIDs {
			id = strings.TrimSpace(id)
			if id != "" && !seenDis[id] {
				seenDis[id] = true
				disabled = append(disabled, id)
			}
		}
		custom := make([]RoutingTemplateRule, 0, len(in.CustomRules))
		for i, r := range in.CustomRules {
			custom = append(custom, normalizeRoutingRule(r, i))
		}
		saved = NodeRoutingBinding{
			NodeID:          nodeID,
			TemplateIDs:     tplIDs,
			OutboundMap:     outMap,
			DisabledRuleIDs: disabled,
			CustomRules:     custom,
			FinalOutbound:   strings.TrimSpace(in.FinalOutbound),
			UpdatedAt:       now(),
		}
		bindings := loadNodeRoutingBindings(d)
		bindings[nodeID] = saved
		saveNodeRoutingBindings(d, bindings)
		audit(d, actor, "update_node_routing_binding", nodeID, fmt.Sprintf("更新节点分流绑定（%d 个模板，%d 条节点自定义规则）", len(tplIDs), len(custom)))
	})

	var applyResult M
	if in.Apply {
		applyResult = c.applyCompiledRoutingToNode(nodeID, actor)
	}
	out := c.RoutingTemplatesOverview()
	out["binding"] = saved
	if applyResult != nil {
		out["apply_result"] = applyResult
	}
	return out
}

func (c *Control) SyncRoutingTemplates(in RoutingSyncInput, actor string) M {
	targetIDs := make([]string, 0, len(in.NodeIDs))
	if len(in.NodeIDs) > 0 {
		seen := map[string]bool{}
		for _, id := range in.NodeIDs {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				targetIDs = append(targetIDs, id)
			}
		}
	} else {
		overview := c.RoutingTemplatesOverview()
		if list, ok := overview["node_bindings"].([]M); ok {
			for _, item := range list {
				if str(item["sync_state"]) == "drifted" {
					targetIDs = append(targetIDs, str(item["node_id"]))
				}
			}
		}
	}
	results := make([]M, 0, len(targetIDs))
	for _, nodeID := range targetIDs {
		results = append(results, c.applyCompiledRoutingToNode(nodeID, actor))
	}
	out := c.RoutingTemplatesOverview()
	out["sync_results"] = results
	return out
}

func (c *Control) RoutingTemplateHistory(templateID string) M {
	templateID = strings.TrimSpace(templateID)
	if templateID == "" {
		fail("INVALID_REQUEST", "模板 ID 不能为空", 422)
	}
	var revisions []RoutingTemplateRevision
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		revisions = loadRoutingTemplateHistory(d)[templateID]
	})
	if revisions == nil {
		revisions = []RoutingTemplateRevision{}
	}
	return M{"template_id": templateID, "revisions": revisions}
}

func (c *Control) RollbackRoutingTemplate(templateID, revisionID, actor string) M {
	templateID = strings.TrimSpace(templateID)
	revisionID = strings.TrimSpace(revisionID)
	if templateID == "" || revisionID == "" {
		fail("INVALID_REQUEST", "模板 ID 与版本号不能为空", 422)
	}
	var restored RoutingTemplate
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		hist := loadRoutingTemplateHistory(d)
		var target *RoutingTemplateRevision
		for i := range hist[templateID] {
			if hist[templateID][i].RevisionID == revisionID {
				target = &hist[templateID][i]
				break
			}
		}
		if target == nil {
			fail("NOT_FOUND", "未找到该模板的历史版本", 404)
		}
		restored = normalizeRoutingTemplate(target.Snapshot)
		restored.ID = templateID
		restored.UpdatedAt = now()
		list := loadRoutingTemplates(d)
		replaced := false
		for i := range list {
			if list[i].ID == templateID {
				restored.Builtin = list[i].Builtin
				list[i] = restored
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, restored)
		}
		saveRoutingTemplates(d, list)
		recordRoutingTemplateRevision(d, restored, actor, "回滚至版本 "+revisionID)
		audit(d, actor, "rollback_routing_template", templateID, "将分流模板 "+templateID+" 回滚至版本 "+revisionID)
	})
	out := c.RoutingTemplatesOverview()
	out["restored_template"] = restored
	return out
}

func (c *Control) PreviewRoutingSync(in RoutingSyncInput) M {
	targetIDs := make([]string, 0, len(in.NodeIDs))
	if len(in.NodeIDs) > 0 {
		seen := map[string]bool{}
		for _, id := range in.NodeIDs {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				targetIDs = append(targetIDs, id)
			}
		}
	}
	previews := make([]M, 0)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		templates := loadRoutingTemplates(d)
		bindings := loadNodeRoutingBindings(d)
		rows := d.Rows("SELECT n.id,n.name,COALESCE(a.state,'offline') AS agent_state,COALESCE(a.last_seen,'') AS agent_last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id ORDER BY n.name ASC")
		if len(targetIDs) == 0 {
			for _, r := range rows {
				nid := str(r["id"])
				b := bindings[nid]
				prevApplied := loadRoutingNodeApplied(d, nid)
				hasResidual := prevApplied != nil && (len(prevApplied.RuleHashes) > 0 || len(prevApplied.RuleSetTags) > 0)
				if len(b.TemplateIDs) > 0 || len(b.CustomRules) > 0 || b.FinalOutbound != "" || hasResidual {
					targetIDs = append(targetIDs, nid)
				}
			}
		}
		nodeMeta := map[string]M{}
		for _, r := range rows {
			nodeMeta[str(r["id"])] = r
		}
		for _, nid := range targetIDs {
			meta := nodeMeta[nid]
			if meta == nil {
				continue
			}
			b := bindings[nid]
			b.NodeID = nid
			prev := loadRoutingNodeApplied(d, nid)
			var currentRoute M
			hasSnap := false
			if snap := d.One("SELECT semantic_hash,config_ciphertext FROM node_config_snapshots WHERE node_id=?", nid); snap != nil && str(snap["semantic_hash"]) != "" {
				hasSnap = true
				if rawCipher := str(snap["config_ciphertext"]); rawCipher != "" {
					if cfg := mapping(c.Vault.Decrypt(rawCipher)); cfg != nil && cfg["route"] != nil {
						currentRoute = mapping(cfg["route"])
					}
				}
			}
			plan := compileNodeRoutingPlan(templates, b)
			nextRoute, _, _ := mergeCompiledRoutingIntoRoute(currentRoute, prev, plan)

			curRules := array(currentRoute["rules"])
			nextRules := array(nextRoute["rules"])
			curSet := map[string]bool{}
			for _, r := range curRules {
				curSet[string(canonical(r))] = true
			}
			nextSet := map[string]bool{}
			added := make([]string, 0)
			for _, r := range nextRules {
				sig := string(canonical(r))
				nextSet[sig] = true
				if !curSet[sig] {
					added = append(added, summarizeRouteRule(mapping(r)))
				}
			}
			removed := make([]string, 0)
			for _, r := range curRules {
				sig := string(canonical(r))
				if !nextSet[sig] {
					removed = append(removed, summarizeRouteRule(mapping(r)))
				}
			}
			changed := string(canonical(currentRoute)) != string(canonical(nextRoute))
			previews = append(previews, M{
				"node_id":           nid,
				"node_name":         str(meta["name"]),
				"agent_online":      agentOnline(str(meta["agent_state"]), str(meta["agent_last_seen"])),
				"has_snapshot":      hasSnap,
				"changed":           changed,
				"rule_count_before": len(curRules),
				"rule_count_after":  len(nextRules),
				"rule_set_count":    len(array(nextRoute["rule_set"])),
				"added_rules":       added,
				"removed_rules":     removed,
				"current_route":     currentRoute,
				"next_route":        nextRoute,
			})
		}
	})
	return M{"previews": previews}
}

func summarizeRouteRule(r M) string {
	if r == nil {
		return "{}"
	}
	parts := []string{}
	for _, k := range []string{"domain", "domain_suffix", "domain_keyword", "ip_cidr", "rule_set", "port", "protocol", "inbound"} {
		if vals := stringListField(r[k]); len(vals) > 0 {
			label := strings.Join(vals, ",")
			if len(label) > 48 {
				label = label[:45] + "..."
			}
			parts = append(parts, k+"="+label)
		}
	}
	if r["ip_is_private"] != nil && boolean(r["ip_is_private"]) {
		parts = append(parts, "ip_is_private=true")
	}
	act := str(r["action"])
	if act == "" {
		act = "route→" + str(r["outbound"])
	}
	if len(parts) == 0 {
		return act
	}
	return strings.Join(parts, " & ") + " ⇒ " + act
}
