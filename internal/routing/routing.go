// Package routing implements reusable sing-box routing templates, rule-set catalogs,
// SSRF/path normalization, slot compilation, route merging, and control.db meta persistence.
package routing

import (
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"path"
	"path/filepath"
	"sbctl/internal/kernel"
	"sbctl/internal/sqlitepool"
	"sort"
	"strconv"
	"strings"
)

type M = kernel.M
type DB = sqlitepool.DB

const (
	TemplatesMetaKey        = "routing-templates"
	TemplateHistoryMetaKey  = "routing-template-history"
	NodeBindingsMetaKey     = "routing-node-bindings"
	NodeAppliedMetaPrefix   = "routing-node-applied:"
	MaxTemplates            = 64
	MaxTemplateHistoryPerID = 20
	MaxRulesPerTemplate     = 200
	MaxRuleSetsPerTemplate  = 64
	MaxCustomRulesPerNode   = 100
)

type TemplateRevision struct {
	RevisionID string   `json:"revision_id"`
	TemplateID string   `json:"template_id"`
	SavedAt    string   `json:"saved_at"`
	SavedBy    string   `json:"saved_by"`
	Note       string   `json:"note"`
	RuleCount  int      `json:"rule_count"`
	SetCount   int      `json:"set_count"`
	Snapshot   Template `json:"snapshot"`
}

type RuleSet struct {
	Tag            string `json:"tag"`
	Type           string `json:"type"`   // "remote" | "local"
	Format         string `json:"format"` // "binary" | "source"
	URL            string `json:"url,omitempty"`
	Path           string `json:"path,omitempty"`
	DownloadDetour string `json:"download_detour,omitempty"`
	UpdateInterval string `json:"update_interval,omitempty"`
}

type TemplateRule struct {
	ID        string   `json:"id"`
	Name      string   `json:"name,omitempty"`
	Enabled   bool     `json:"enabled"`
	MatchType string   `json:"match_type"` // domain_suffix | domain | domain_keyword | ip_cidr | rule_set | protocol | port | ip_is_private | inbound
	Values    []string `json:"values,omitempty"`
	Action    string   `json:"action"` // route | reject | sniff | hijack-dns | resolve
	Outbound  string   `json:"outbound,omitempty"`
}

type Template struct {
	ID            string         `json:"id"`
	Name          string         `json:"name"`
	Description   string         `json:"description,omitempty"`
	Builtin       bool           `json:"builtin,omitempty"`
	RuleSets      []RuleSet      `json:"rule_sets"`
	Rules         []TemplateRule `json:"rules"`
	FinalOutbound string         `json:"final_outbound,omitempty"`
	UpdatedAt     string         `json:"updated_at,omitempty"`
}

type NodeBinding struct {
	NodeID          string            `json:"node_id"`
	TemplateIDs     []string          `json:"template_ids"`
	OutboundMap     map[string]string `json:"outbound_map"`
	DisabledRuleIDs []string          `json:"disabled_rule_ids"`
	CustomRules     []TemplateRule    `json:"custom_rules"`
	FinalOutbound   string            `json:"final_outbound,omitempty"`
	UpdatedAt       string            `json:"updated_at,omitempty"`
}

type NodeBindingInput struct {
	TemplateIDs     []string          `json:"template_ids"`
	OutboundMap     map[string]string `json:"outbound_map,omitempty"`
	DisabledRuleIDs []string          `json:"disabled_rule_ids,omitempty"`
	CustomRules     []TemplateRule    `json:"custom_rules,omitempty"`
	FinalOutbound   string            `json:"final_outbound,omitempty"`
	Apply           bool              `json:"apply,omitempty"`
}

type SyncInput struct {
	NodeIDs []string `json:"node_ids,omitempty"`
}

type StoredNodeApplied struct {
	CompiledHash string   `json:"compiled_hash"`
	RuleHashes   []string `json:"rule_hashes"`
	RuleSetTags  []string `json:"rule_set_tags"`
	AppliedAt    string   `json:"applied_at"`
}

type RuleSetCatalogItem struct {
	Tag         string `json:"tag"`
	Name        string `json:"name"`
	Category    string `json:"category"`
	Format      string `json:"format"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

var builtinCatalog = []RuleSetCatalogItem{
	{Tag: "geosite-openai", Name: "OpenAI / ChatGPT", Category: "AI", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-openai.srs", Description: "OpenAI、ChatGPT 及相关 API 域名规则集"},
	{Tag: "geosite-anthropic", Name: "Anthropic / Claude", Category: "AI", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-anthropic.srs", Description: "Anthropic / Claude 域名规则集"},
	{Tag: "geosite-google-gemini", Name: "Google Gemini", Category: "AI", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-google-gemini.srs", Description: "Google Gemini / AI Studio 域名规则集"},
	{Tag: "geosite-netflix", Name: "Netflix", Category: "流媒体", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-netflix.srs", Description: "Netflix 流媒体解锁域名规则集"},
	{Tag: "geosite-disney", Name: "Disney+", Category: "流媒体", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-disney.srs", Description: "Disney+ 流媒体解锁域名规则集"},
	{Tag: "geosite-youtube", Name: "YouTube", Category: "流媒体", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-youtube.srs", Description: "YouTube 域名规则集"},
	{Tag: "geosite-category-ads-all", Name: "常见广告拦截", Category: "拦截", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ads-all.srs", Description: "主流广告与追踪域名规则集"},
	{Tag: "geosite-cn", Name: "中国大陆常见域名", Category: "直连", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-cn.srs", Description: "中国大陆常用网站域名规则集"},
	{Tag: "geoip-cn", Name: "中国大陆 IP 网段", Category: "直连", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-cn.srs", Description: "中国大陆 IP 段规则集"},
}

func BuiltinRuleSetCatalog() []RuleSetCatalogItem {
	out := make([]RuleSetCatalogItem, len(builtinCatalog))
	copy(out, builtinCatalog)
	return out
}

func DefaultTemplates() []Template {
	return []Template{
		{
			ID:          "tpl-standard",
			Name:        "标准出海分流",
			Description: "私有地址与常见广告防护基础模板，适合大多数直出落地节点。",
			Builtin:     true,
			RuleSets: []RuleSet{
				{Tag: "geosite-category-ads-all", Type: "remote", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-category-ads-all.srs", DownloadDetour: "direct", UpdateInterval: "1d"},
			},
			Rules: []TemplateRule{
				{ID: "std-private-direct", Name: "私有与局域网 IP 拦截回流", Enabled: true, MatchType: "ip_is_private", Action: "reject"},
				{ID: "std-ads-reject", Name: "屏蔽常见广告域名", Enabled: true, MatchType: "rule_set", Values: []string{"geosite-category-ads-all"}, Action: "reject"},
			},
			FinalOutbound: "direct",
		},
		{
			ID:          "tpl-ai-unlock",
			Name:        "AI 与流媒体落地分流",
			Description: "将 OpenAI、Claude、Gemini 与 Netflix 流量导向 {{unlock}} 槽位（可在单节点绑定为 WARP 或家宽出站）。",
			Builtin:     true,
			RuleSets: []RuleSet{
				{Tag: "geosite-openai", Type: "remote", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-openai.srs", DownloadDetour: "direct", UpdateInterval: "1d"},
				{Tag: "geosite-anthropic", Type: "remote", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-anthropic.srs", DownloadDetour: "direct", UpdateInterval: "1d"},
				{Tag: "geosite-google-gemini", Type: "remote", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-google-gemini.srs", DownloadDetour: "direct", UpdateInterval: "1d"},
				{Tag: "geosite-netflix", Type: "remote", Format: "binary", URL: "https://raw.githubusercontent.com/SagerNet/sing-geosite/rule-set/geosite-netflix.srs", DownloadDetour: "direct", UpdateInterval: "1d"},
			},
			Rules: []TemplateRule{
				{ID: "ai-openai-claude", Name: "AI 平台走解锁落地", Enabled: true, MatchType: "rule_set", Values: []string{"geosite-openai", "geosite-anthropic", "geosite-google-gemini"}, Action: "route", Outbound: "{{unlock}}"},
				{ID: "media-netflix", Name: "Netflix 走解锁落地", Enabled: true, MatchType: "rule_set", Values: []string{"geosite-netflix"}, Action: "route", Outbound: "{{unlock}}"},
			},
		},
		{
			ID:          "tpl-abuse-shield",
			Name:        "防滥用与邮件端口拦截",
			Description: "阻断 BitTorrent 协议及 SMTP 垃圾邮件端口，降低 VPS 封机风险。",
			Builtin:     true,
			RuleSets:    []RuleSet{},
			Rules: []TemplateRule{
				{ID: "shield-bt", Name: "拦截 BitTorrent", Enabled: true, MatchType: "protocol", Values: []string{"bittorrent"}, Action: "reject"},
				{ID: "shield-smtp", Name: "拦截 SMTP 端口", Enabled: true, MatchType: "port", Values: []string{"25", "465", "587"}, Action: "reject"},
			},
		},
	}
}

func putMeta(d *DB, key, value string) {
	d.Exec("INSERT INTO meta(key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", key, value)
}

func LoadHistory(d *DB) map[string][]TemplateRevision {
	raw := kernel.Str(d.Value("SELECT value FROM meta WHERE key=?", TemplateHistoryMetaKey))
	out := map[string][]TemplateRevision{}
	if raw != "" {
		_ = json.Unmarshal([]byte(raw), &out)
	}
	return out
}

func SaveHistory(d *DB, hist map[string][]TemplateRevision) {
	putMeta(d, TemplateHistoryMetaKey, string(kernel.Canonical(hist)))
}

func RecordRevision(d *DB, tpl Template, actor, note string) {
	hist := LoadHistory(d)
	list := hist[tpl.ID]
	rev := TemplateRevision{
		RevisionID: kernel.Identifier("rtrev"),
		TemplateID: tpl.ID,
		SavedAt:    kernel.Now(),
		SavedBy:    actor,
		Note:       note,
		RuleCount:  len(tpl.Rules),
		SetCount:   len(tpl.RuleSets),
		Snapshot:   tpl,
	}
	list = append([]TemplateRevision{rev}, list...)
	if len(list) > MaxTemplateHistoryPerID {
		list = list[:MaxTemplateHistoryPerID]
	}
	hist[tpl.ID] = list
	SaveHistory(d, hist)
}

func LoadTemplates(d *DB) []Template {
	raw := kernel.Str(d.Value("SELECT value FROM meta WHERE key=?", TemplatesMetaKey))
	if raw == "" {
		return DefaultTemplates()
	}
	var list []Template
	if err := json.Unmarshal([]byte(raw), &list); err != nil || list == nil {
		return DefaultTemplates()
	}
	for i := range list {
		if list[i].RuleSets == nil {
			list[i].RuleSets = []RuleSet{}
		}
		if list[i].Rules == nil {
			list[i].Rules = []TemplateRule{}
		}
	}
	return list
}

func SaveTemplates(d *DB, list []Template) {
	putMeta(d, TemplatesMetaKey, string(kernel.Canonical(list)))
}

func LoadNodeBindings(d *DB) map[string]NodeBinding {
	raw := kernel.Str(d.Value("SELECT value FROM meta WHERE key=?", NodeBindingsMetaKey))
	if raw == "" {
		return map[string]NodeBinding{}
	}
	var bindings map[string]NodeBinding
	if err := json.Unmarshal([]byte(raw), &bindings); err != nil || bindings == nil {
		return map[string]NodeBinding{}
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
			b.CustomRules = []TemplateRule{}
		}
		bindings[id] = b
	}
	return bindings
}

func SaveNodeBindings(d *DB, bindings map[string]NodeBinding) {
	putMeta(d, NodeBindingsMetaKey, string(kernel.Canonical(bindings)))
}

func LoadNodeApplied(d *DB, nodeID string) *StoredNodeApplied {
	raw := kernel.Str(d.Value("SELECT value FROM meta WHERE key=?", NodeAppliedMetaPrefix+nodeID))
	if raw == "" {
		return nil
	}
	var applied StoredNodeApplied
	if err := json.Unmarshal([]byte(raw), &applied); err != nil {
		return nil
	}
	return &applied
}

func SaveNodeApplied(d *DB, nodeID string, applied StoredNodeApplied) {
	putMeta(d, NodeAppliedMetaPrefix+nodeID, string(kernel.Canonical(applied)))
}

var allowedMatchTypes = []string{
	"domain_suffix", "domain", "domain_keyword", "ip_cidr",
	"rule_set", "protocol", "port", "ip_is_private", "inbound",
}

var allowedActions = []string{
	"route", "reject", "sniff", "hijack-dns", "resolve",
}

func NormalizeRuleSet(rs RuleSet) RuleSet {
	rs.Tag = strings.TrimSpace(rs.Tag)
	rs.Type = strings.TrimSpace(rs.Type)
	rs.Format = strings.TrimSpace(rs.Format)
	rs.URL = strings.TrimSpace(rs.URL)
	rs.Path = strings.TrimSpace(rs.Path)
	rs.DownloadDetour = strings.TrimSpace(rs.DownloadDetour)
	rs.UpdateInterval = strings.TrimSpace(rs.UpdateInterval)
	if rs.Tag == "" || !kernel.Match(`^[a-zA-Z0-9._-]{1,64}$`, rs.Tag) {
		kernel.Fail("INVALID_REQUEST", fmt.Sprintf("规则集标识无效：%s", rs.Tag), 422)
	}
	if rs.Type == "" {
		rs.Type = "remote"
	}
	if rs.Type != "remote" && rs.Type != "local" {
		kernel.Fail("INVALID_REQUEST", "规则集类型仅支持 remote 或 local", 422)
	}
	if rs.Format == "" {
		rs.Format = "binary"
	}
	if rs.Format != "binary" && rs.Format != "source" {
		kernel.Fail("INVALID_REQUEST", "规则集格式仅支持 binary 或 source", 422)
	}
	if rs.Type == "remote" {
		if strings.ContainsAny(rs.URL, "\x00\r\n") {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("远程规则集 %s URL 包含非法字符", rs.Tag), 422)
		}
		u, err := url.Parse(rs.URL)
		if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.User != nil {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("远程规则集 %s 需要有效的公开 HTTP(S) URL", rs.Tag), 422)
		}
		if kernel.IsDisallowedPublicHost(u.Hostname()) {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("远程规则集 %s 不允许指向本机、内网或保留地址", rs.Tag), 422)
		}
		if rs.UpdateInterval != "" && !kernel.Match(`^[0-9]{1,5}(s|m|h|d)$`, rs.UpdateInterval) {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("远程规则集 %s 的 update_interval 格式无效", rs.Tag), 422)
		}
	} else {
		if rs.Path == "" || strings.ContainsAny(rs.Path, "\x00\r\n") {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("本地规则集 %s 需要填写有效文件路径", rs.Tag), 422)
		}
		cleaned := path.Clean(filepath.ToSlash(rs.Path))
		if !strings.HasPrefix(cleaned, "/etc/sing-box/") && !strings.HasPrefix(cleaned, "/var/lib/sing-box/") {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("本地规则集 %s 路径须位于 /etc/sing-box/ 或 /var/lib/sing-box/ 目录内", rs.Tag), 422)
		}
		if cleaned == "/var/lib/sing-box/sbctl" || strings.HasPrefix(cleaned, "/var/lib/sing-box/sbctl/") {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("本地规则集 %s 不允许指向 Agent 私有状态目录", rs.Tag), 422)
		}
		if strings.Contains(rs.Path, "..") {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("本地规则集 %s 路径不允许包含 ..", rs.Tag), 422)
		}
		rs.Path = cleaned
	}
	if rs.DownloadDetour != "" && !kernel.Match(`^[a-zA-Z0-9._-]{1,64}$`, rs.DownloadDetour) {
		kernel.Fail("INVALID_REQUEST", fmt.Sprintf("规则集 %s 的 download_detour 标识无效", rs.Tag), 422)
	}
	return rs
}

func NormalizeRule(r TemplateRule, idx int) TemplateRule {
	r.ID = strings.TrimSpace(r.ID)
	if r.ID == "" {
		r.ID = fmt.Sprintf("rule-%d", idx+1)
	}
	if strings.ContainsAny(r.ID, "\x00\r\n") || len(r.ID) > 80 {
		kernel.Fail("INVALID_REQUEST", "规则标识无效", 422)
	}
	r.Name = strings.TrimSpace(r.Name)
	if strings.ContainsAny(r.Name, "\x00\r\n") {
		kernel.Fail("INVALID_REQUEST", "规则名称包含非法控制字符", 422)
	}
	r.MatchType = strings.TrimSpace(r.MatchType)
	r.Action = strings.TrimSpace(r.Action)
	r.Outbound = strings.TrimSpace(r.Outbound)
	if !kernel.Contains(allowedMatchTypes, r.MatchType) {
		kernel.Fail("INVALID_REQUEST", fmt.Sprintf("不支持的匹配类型：%s", r.MatchType), 422)
	}
	if r.Action == "" {
		r.Action = "route"
	}
	if !kernel.Contains(allowedActions, r.Action) {
		kernel.Fail("INVALID_REQUEST", fmt.Sprintf("不支持的路由动作：%s", r.Action), 422)
	}
	if r.Action == "route" && r.Outbound == "" {
		r.Outbound = "direct"
	}
	if r.Outbound != "" {
		if strings.HasPrefix(r.Outbound, "{{") && strings.HasSuffix(r.Outbound, "}}") {
			slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.Outbound, "{{"), "}}"))
			if !kernel.Match(`^[a-zA-Z0-9._-]{1,64}$`, slot) {
				kernel.Fail("INVALID_REQUEST", fmt.Sprintf("出站槽位名称无效：%s", r.Outbound), 422)
			}
		} else if !kernel.Match(`^[a-zA-Z0-9._-]{1,80}$`, r.Outbound) {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("出站标签无效：%s", r.Outbound), 422)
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
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("规则匹配值包含非法字符或过长：%s", v), 422)
		}
		switch r.MatchType {
		case "port":
			p, err := strconv.Atoi(v)
			if err != nil || p < 1 || p > 65535 {
				kernel.Fail("INVALID_REQUEST", fmt.Sprintf("端口值无效：%s", v), 422)
			}
		case "ip_cidr":
			if _, err := netip.ParsePrefix(v); err != nil {
				if _, errIP := netip.ParseAddr(v); errIP != nil {
					kernel.Fail("INVALID_REQUEST", fmt.Sprintf("IP/CIDR 格式无效：%s", v), 422)
				}
			}
		}
		seen[v] = true
		vals = append(vals, v)
	}
	if r.MatchType != "ip_is_private" && len(vals) == 0 {
		label := r.Name
		if label == "" {
			label = r.ID
		}
		kernel.Fail("INVALID_REQUEST", fmt.Sprintf("规则「%s」至少需要填写一个匹配值", label), 422)
	}
	r.Values = vals
	return r
}

func ValidateOutboundRef(raw string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return
	}
	if strings.HasPrefix(s, "{{") && strings.HasSuffix(s, "}}") {
		slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(s, "{{"), "}}"))
		if !kernel.Match(`^[a-zA-Z0-9._-]{1,64}$`, slot) {
			kernel.Fail("INVALID_REQUEST", fmt.Sprintf("出站槽位名称无效：%s", s), 422)
		}
		return
	}
	if !kernel.Match(`^[a-zA-Z0-9._-]{1,80}$`, s) {
		kernel.Fail("INVALID_REQUEST", fmt.Sprintf("出站标签无效：%s", s), 422)
	}
}

func NormalizeTemplate(in Template) Template {
	in.ID = strings.TrimSpace(in.ID)
	in.Name = strings.TrimSpace(in.Name)
	in.Description = strings.TrimSpace(in.Description)
	in.FinalOutbound = strings.TrimSpace(in.FinalOutbound)
	ValidateOutboundRef(in.FinalOutbound)
	if in.Name == "" || len(in.Name) > 80 {
		kernel.Fail("INVALID_REQUEST", "模板名称不能为空且不超过 80 字", 422)
	}
	if in.ID == "" {
		in.ID = kernel.Identifier("tpl")
	}
	if !kernel.Match(`^[a-zA-Z0-9._-]{2,64}$`, in.ID) {
		kernel.Fail("INVALID_REQUEST", "模板 ID 仅允许字母、数字及 ._- 符号", 422)
	}
	if len(in.RuleSets) > MaxRuleSetsPerTemplate {
		kernel.Fail("INVALID_REQUEST", fmt.Sprintf("单个模板最多包含 %d 个规则集", MaxRuleSetsPerTemplate), 422)
	}
	if len(in.Rules) > MaxRulesPerTemplate {
		kernel.Fail("INVALID_REQUEST", fmt.Sprintf("单个模板最多包含 %d 条规则", MaxRulesPerTemplate), 422)
	}
	seenRS := map[string]bool{}
	rsOut := make([]RuleSet, 0, len(in.RuleSets))
	for _, rs := range in.RuleSets {
		n := NormalizeRuleSet(rs)
		if seenRS[n.Tag] {
			continue
		}
		seenRS[n.Tag] = true
		rsOut = append(rsOut, n)
	}
	in.RuleSets = rsOut

	rulesOut := make([]TemplateRule, 0, len(in.Rules))
	for i, r := range in.Rules {
		rulesOut = append(rulesOut, NormalizeRule(r, i))
	}
	in.Rules = rulesOut
	in.UpdatedAt = kernel.Now()
	return in
}

func ResolveOutboundSlot(raw string, outboundMap map[string]string) string {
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

func CompileRuleToSingBox(r TemplateRule, outboundMap map[string]string) M {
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
		m["outbound"] = ResolveOutboundSlot(r.Outbound, outboundMap)
	default:
		m["action"] = r.Action
	}
	return m
}

func CompileRuleSetToSingBox(rs RuleSet) M {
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

type CompiledPlan struct {
	Rules         []M
	RuleSets      []M
	RuleSetTags   []string
	FinalOutbound string
	Hash          string
	ActiveSlots   []string
}

func CompileNodePlan(templates []Template, binding NodeBinding) CompiledPlan {
	tplByID := map[string]Template{}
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

	for _, r := range binding.CustomRules {
		if !r.Enabled {
			continue
		}
		if r.Action == "route" && strings.HasPrefix(r.Outbound, "{{") && strings.HasSuffix(r.Outbound, "}}") {
			slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.Outbound, "{{"), "}}"))
			if slot != "" {
				slotSet[slot] = true
			}
		}
		rules = append(rules, CompileRuleToSingBox(r, binding.OutboundMap))
	}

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
			ruleSets = append(ruleSets, CompileRuleSetToSingBox(rs))
			ruleSetTags = append(ruleSetTags, rs.Tag)
		}
		for _, r := range tpl.Rules {
			if !r.Enabled || disabled[r.ID] || disabled[tpl.ID+":"+r.ID] {
				continue
			}
			if r.Action == "route" && strings.HasPrefix(r.Outbound, "{{") && strings.HasSuffix(r.Outbound, "}}") {
				slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(r.Outbound, "{{"), "}}"))
				if slot != "" {
					slotSet[slot] = true
				}
			}
			rules = append(rules, CompileRuleToSingBox(r, binding.OutboundMap))
		}
		if finalOutbound == "" && tpl.FinalOutbound != "" {
			finalOutbound = tpl.FinalOutbound
		}
	}
	if finalOutbound != "" {
		if strings.HasPrefix(finalOutbound, "{{") && strings.HasSuffix(finalOutbound, "}}") {
			slot := strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(finalOutbound, "{{"), "}}"))
			if slot != "" {
				slotSet[slot] = true
			}
		}
		finalOutbound = ResolveOutboundSlot(finalOutbound, binding.OutboundMap)
	}

	slots := make([]string, 0, len(slotSet))
	for s := range slotSet {
		slots = append(slots, s)
	}
	sort.Strings(slots)

	hash := kernel.Digest(M{
		"rules":          rules,
		"rule_sets":      ruleSets,
		"final_outbound": finalOutbound,
	})
	return CompiledPlan{
		Rules:         rules,
		RuleSets:      ruleSets,
		RuleSetTags:   ruleSetTags,
		FinalOutbound: finalOutbound,
		Hash:          hash,
		ActiveSlots:   slots,
	}
}

func IsLeadingInfraRouteRule(rule M) bool {
	if rule == nil {
		return false
	}
	action := kernel.Str(rule["action"])
	if action == "sniff" || action == "hijack-dns" || action == "resolve" {
		return true
	}
	if kernel.Str(rule["outbound"]) == "dns-out" {
		return true
	}
	if proto := kernel.Str(rule["protocol"]); proto == "dns" {
		return true
	}
	if items := kernel.StringsOf(rule["protocol"]); len(items) == 1 && items[0] == "dns" {
		return true
	}
	return false
}

func MergeCompiledIntoRoute(route M, prev *StoredNodeApplied, plan CompiledPlan, protectedRuleHashes ...map[string]bool) (M, []string, []string) {
	next := M{}
	for k, v := range route {
		next[k] = v
	}

	protected := map[string]bool{}
	for _, m := range protectedRuleHashes {
		for h, ok := range m {
			if ok {
				protected[h] = true
			}
		}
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
	filteredPlanRules := make([]M, 0, len(plan.Rules))
	for _, r := range plan.Rules {
		h := kernel.Digest(r)
		// Do not duplicate or take ownership of active traffic-audit reject rules.
		if protected[h] {
			continue
		}
		newRuleHashes = append(newRuleHashes, h)
		newRuleSet[h] = true
		filteredPlanRules = append(filteredPlanRules, r)
	}

	var existingRules []any
	if raw, ok := route["rules"].([]any); ok {
		existingRules = raw
	}
	cleanedRules := make([]any, 0, len(existingRules))
	for _, item := range existingRules {
		rm := kernel.Mapping(item)
		if rm != nil {
			h := kernel.Digest(rm)
			if !protected[h] && (prevRuleHashes[h] || newRuleSet[h]) {
				continue
			}
		}
		cleanedRules = append(cleanedRules, item)
	}
	// Insert routing template rules after leading infra rules AND any active traffic-audit reject rules
	// so security blocking policies always retain higher precedence.
	insertAt := 0
	for insertAt < len(cleanedRules) {
		rm := kernel.Mapping(cleanedRules[insertAt])
		if rm != nil && (IsLeadingInfraRouteRule(rm) || protected[kernel.Digest(rm)]) {
			insertAt++
			continue
		}
		break
	}
	mergedRules := make([]any, 0, len(cleanedRules)+len(filteredPlanRules))
	mergedRules = append(mergedRules, cleanedRules[:insertAt]...)
	for _, r := range filteredPlanRules {
		mergedRules = append(mergedRules, r)
	}
	mergedRules = append(mergedRules, cleanedRules[insertAt:]...)
	next["rules"] = mergedRules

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
		rm := kernel.Mapping(item)
		tag := kernel.Str(rm["tag"])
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
