package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

const (
	subscriptionRulePresetMetaKey = "subscription-rule-preset"
	internalSubscriptionMetaFile  = "_meta.json"
)

func subscriptionRulePreset(d *DB) string {
	switch str(d.Value("SELECT value FROM meta WHERE key=?", subscriptionRulePresetMetaKey)) {
	case "global":
		return "global"
	case "minimal":
		return "minimal"
	default:
		return "balanced"
	}
}

func buildClashFullProfile(proxies []M, rulePreset string) string {
	names := make([]string, 0, len(proxies))
	for _, p := range proxies {
		if n := str(p["name"]); n != "" {
			names = append(names, n)
		}
	}
	selectList := []string{}
	groups := []M{}
	if rulePreset == "minimal" {
		selectList = append(selectList, names...)
		selectList = append(selectList, "DIRECT")
		groups = []M{
			{"name": "🚀 节点选择", "type": "select", "proxies": selectList},
			{"name": "🎯 全球直连", "type": "select", "proxies": []string{"DIRECT", "🚀 节点选择"}},
		}
	} else {
		selectList = append(selectList, "♻️ 自动选择", "🛡️ 故障转移")
		selectList = append(selectList, names...)
		selectList = append(selectList, "DIRECT")
		groups = []M{
			{"name": "🚀 节点选择", "type": "select", "proxies": selectList},
			{"name": "♻️ 自动选择", "type": "url-test", "proxies": names, "url": "https://www.gstatic.com/generate_204", "interval": 300, "tolerance": 50},
			{"name": "🛡️ 故障转移", "type": "fallback", "proxies": names, "url": "https://www.gstatic.com/generate_204", "interval": 300},
			{"name": "🎯 全球直连", "type": "select", "proxies": []string{"DIRECT", "🚀 节点选择"}},
		}
	}
	rules := []string{
		"IP-CIDR,127.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,10.0.0.0/8,DIRECT,no-resolve",
		"IP-CIDR,172.16.0.0/12,DIRECT,no-resolve",
		"IP-CIDR,192.168.0.0/16,DIRECT,no-resolve",
		"IP-CIDR,100.64.0.0/10,DIRECT,no-resolve",
		"IP-CIDR6,::1/128,DIRECT,no-resolve",
		"IP-CIDR6,fc00::/7,DIRECT,no-resolve",
		"IP-CIDR6,fe80::/10,DIRECT,no-resolve",
	}
	if rulePreset != "global" && rulePreset != "minimal" {
		rules = append(rules,
			"DOMAIN-SUFFIX,cn,🎯 全球直连",
			"DOMAIN-SUFFIX,local,🎯 全球直连",
			"GEOIP,CN,🎯 全球直连,no-resolve",
		)
	}
	rules = append(rules, "MATCH,🚀 节点选择")

	doc := M{
		"mixed-port":          7890,
		"allow-lan":           false,
		"mode":                "rule",
		"log-level":           "info",
		"ipv6":                true,
		"unified-delay":       true,
		"tcp-concurrent":      true,
		"find-process-mode":   "strict",
		"global-client-fingerprint": "chrome",
		"dns": M{
			"enable":              true,
			"ipv6":                true,
			"enhanced-mode":       "fake-ip",
			"fake-ip-range":       "198.18.0.1/16",
			"default-nameserver":  []string{"223.5.5.5", "1.1.1.1"},
			"nameserver":          []string{"https://dns.alidns.com/dns-query", "https://doh.pub/dns-query"},
			"fallback":            []string{"https://1.1.1.1/dns-query", "https://dns.google/dns-query"},
			"fallback-filter":     M{"geoip": true, "geoip-code": "CN"},
		},
		"proxies":      proxies,
		"proxy-groups": groups,
		"rules":        rules,
	}
	out, err := yaml.Marshal(doc)
	check(err)
	return string(out)
}

func buildSingBoxFullProfile(sbOutbounds []M, rulePreset string) string {
	tags := make([]string, 0, len(sbOutbounds))
	for _, ob := range sbOutbounds {
		if tag := str(ob["tag"]); tag != "" {
			tags = append(tags, tag)
		}
	}
	allOutbounds := []M{}
	if rulePreset == "minimal" {
		sel := append([]string{}, tags...)
		sel = append(sel, "direct")
		allOutbounds = append(allOutbounds, M{"type": "selector", "tag": "🚀 节点选择", "outbounds": sel, "default": tags[0]})
	} else {
		sel := append([]string{"♻️ 自动选择"}, tags...)
		sel = append(sel, "direct")
		allOutbounds = append(allOutbounds,
			M{"type": "selector", "tag": "🚀 节点选择", "outbounds": sel, "default": "♻️ 自动选择"},
			M{"type": "urltest", "tag": "♻️ 自动选择", "outbounds": tags, "url": "https://www.gstatic.com/generate_204", "interval": "5m", "tolerance": 50},
		)
	}
	allOutbounds = append(allOutbounds, sbOutbounds...)
	allOutbounds = append(allOutbounds, M{"type": "direct", "tag": "direct"})

	routeRules := []M{
		{"action": "sniff"},
		{"protocol": "dns", "action": "hijack-dns"},
		{"ip_is_private": true, "outbound": "direct"},
	}
	if rulePreset != "global" && rulePreset != "minimal" {
		routeRules = append(routeRules, M{"domain_suffix": []string{".cn", ".local"}, "outbound": "direct"})
	}

	doc := M{
		"log": M{"level": "info", "timestamp": true},
		"dns": M{
			"servers": []M{
				{"tag": "remote", "type": "https", "server": "1.1.1.1", "detour": "🚀 节点选择"},
				{"tag": "local", "type": "https", "server": "223.5.5.5"},
			},
			"rules": []M{
				{"domain_suffix": []string{".cn", ".local"}, "server": "local"},
			},
			"final": "remote",
		},
		"inbounds": []M{
			{"type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": 7890},
		},
		"outbounds": allOutbounds,
		"route": M{
			"auto_detect_interface": true,
			"final":                 "🚀 节点选择",
			"rules":                 routeRules,
		},
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	check(err)
	return string(raw) + "\n"
}

func buildSubscriptionMetaIndex(entries []M) string {
	meta := make([]M, 0, len(entries))
	for _, e := range entries {
		meta = append(meta, M{
			"name":           str(e["client_name"]),
			"node_id":        str(e["node_id"]),
			"node_name":      str(e["node_name"]),
			"region":         strings.ToLower(str(e["region"])),
			"protocol":       strings.ToLower(str(e["protocol"])),
			"address_family": strings.ToLower(str(e["address_family"])),
		})
	}
	return string(canonical(meta))
}

func (p PublicStore) ReadInternalMeta(t string) []M {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) {
		return nil
	}
	key := hash([]byte(t))
	entry := mapping(p.cachedCurrent()[key])
	if len(entry) == 0 {
		return nil
	}
	rev := integer(entry["revision"])
	if rev < 1 {
		return nil
	}
	path := filepath.Join(p.Root, "data", key, fmt.Sprint(rev), internalSubscriptionMetaFile)
	if !exists(path) {
		return nil
	}
	var out []M
	_ = Attempt(func() {
		raw := read(path)
		if expected := str(mapping(entry["files"])[internalSubscriptionMetaFile]); expected != "" && hash(raw) != expected {
			return
		}
		var list []any
		decode(raw, &list)
		for _, item := range list {
			if m := mapping(item); len(m) > 0 {
				out = append(out, m)
			}
		}
	})
	return out
}

type SubscriptionFilter struct {
	Regions   []string
	Protocols []string
	Stack     string
	Query     string
}

func (f SubscriptionFilter) Active() bool {
	return len(f.Regions) > 0 || len(f.Protocols) > 0 || f.Stack != "" || f.Query != ""
}

func normalizeProtocolFilter(raw string) string {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "ss" {
		return "shadowsocks"
	}
	if p == "hy2" {
		return "hysteria2"
	}
	return p
}

func parseSubscriptionFilter(q url.Values) SubscriptionFilter {
	splitList := func(raw string, transform func(string) string) []string {
		out := []string{}
		for _, part := range strings.Split(raw, ",") {
			v := strings.TrimSpace(part)
			if v == "" {
				continue
			}
			if transform != nil {
				v = transform(v)
			} else {
				v = strings.ToLower(v)
			}
			if v != "" && !contains(out, v) {
				out = append(out, v)
			}
		}
		return out
	}
	stack := strings.ToLower(strings.TrimSpace(q.Get("stack")))
	if stack != "" && !contains([]string{"ipv4", "ipv6", "dual"}, stack) {
		fail("INVALID_REQUEST", "stack 筛选参数仅支持 ipv4、ipv6 或 dual", 422)
	}
	return SubscriptionFilter{
		Regions:   splitList(q.Get("region"), nil),
		Protocols: splitList(q.Get("protocol"), normalizeProtocolFilter),
		Stack:     stack,
		Query:     strings.ToLower(strings.TrimSpace(q.Get("q"))),
	}
}

func (f SubscriptionFilter) QueryString() string {
	q := url.Values{}
	if len(f.Regions) > 0 {
		q.Set("region", strings.Join(f.Regions, ","))
	}
	if len(f.Protocols) > 0 {
		q.Set("protocol", strings.Join(f.Protocols, ","))
	}
	if f.Stack != "" {
		q.Set("stack", f.Stack)
	}
	if f.Query != "" {
		q.Set("q", f.Query)
	}
	encoded := q.Encode()
	if encoded == "" {
		return ""
	}
	return "?" + encoded
}

func (f SubscriptionFilter) matchesMeta(item M) bool {
	if len(f.Regions) > 0 {
		reg := strings.ToLower(str(item["region"]))
		if !contains(f.Regions, reg) {
			return false
		}
	}
	if len(f.Protocols) > 0 {
		proto := normalizeProtocolFilter(str(item["protocol"]))
		if !contains(f.Protocols, proto) {
			return false
		}
	}
	if f.Stack != "" {
		fam := strings.ToLower(str(item["address_family"]))
		switch f.Stack {
		case "ipv4":
			if fam != "ipv4" && fam != "" {
				return false
			}
		case "ipv6":
			if fam != "ipv6" {
				return false
			}
		case "dual":
			if fam != "" && fam != "dual" {
				return false
			}
		}
	}
	if f.Query != "" {
		hay := strings.ToLower(str(item["name"]) + " " + str(item["node_id"]) + " " + str(item["node_name"]))
		if !strings.Contains(hay, f.Query) {
			return false
		}
	}
	return true
}

func filterSubscriptionContent(format string, raw []byte, metaEntries []M, f SubscriptionFilter) ([]byte, int, int) {
	total := len(metaEntries)
	if !f.Active() {
		return raw, total, total
	}
	allowedNames := map[string]bool{}
	allowedIdx := map[int]bool{}
	matched := 0
	for i, item := range metaEntries {
		if f.matchesMeta(item) {
			allowedNames[str(item["name"])] = true
			allowedIdx[i] = true
			matched++
		}
	}
	if matched == 0 {
		fail("NO_MATCHING_NODES", "筛选条件未匹配到可用节点", 404)
	}

	switch format {
	case "mihomo.yaml", "proxies.yaml":
		var doc M
		check(yaml.Unmarshal(raw, &doc))
		filtered := []any{}
		for _, item := range array(doc["proxies"]) {
			if m := mapping(item); allowedNames[str(m["name"])] {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) == 0 {
			fail("NO_MATCHING_NODES", "筛选条件未匹配到可用节点", 404)
		}
		out, err := yaml.Marshal(M{"proxies": filtered})
		check(err)
		return out, len(filtered), total

	case "clash.yaml":
		var doc M
		check(yaml.Unmarshal(raw, &doc))
		filtered := []any{}
		keptNames := map[string]bool{}
		for _, item := range array(doc["proxies"]) {
			if m := mapping(item); allowedNames[str(m["name"])] {
				filtered = append(filtered, item)
				keptNames[str(m["name"])] = true
			}
		}
		if len(filtered) == 0 {
			fail("NO_MATCHING_NODES", "筛选条件未匹配到可用节点", 404)
		}
		doc["proxies"] = filtered
		builtin := map[string]bool{"🚀 节点选择": true, "♻️ 自动选择": true, "🛡️ 故障转移": true, "🎯 全球直连": true, "DIRECT": true, "REJECT": true}
		nextGroups := []any{}
		for _, rawGrp := range array(doc["proxy-groups"]) {
			grp := mapping(rawGrp)
			kept := []string{}
			for _, pName := range stringsOf(grp["proxies"]) {
				if builtin[pName] || keptNames[pName] {
					kept = append(kept, pName)
				}
			}
			if len(kept) > 0 {
				grp["proxies"] = kept
				nextGroups = append(nextGroups, grp)
			}
		}
		doc["proxy-groups"] = nextGroups
		out, err := yaml.Marshal(doc)
		check(err)
		return out, len(filtered), total

	case "sing-box.json":
		doc := object(raw)
		filtered := []any{}
		for _, item := range array(doc["outbounds"]) {
			if m := mapping(item); allowedNames[str(m["tag"])] {
				filtered = append(filtered, item)
			}
		}
		if len(filtered) == 0 {
			fail("NO_MATCHING_NODES", "筛选条件未匹配到可用节点", 404)
		}
		return canonical(M{"outbounds": filtered}), len(filtered), total

	case "sing-box-profile.json":
		doc := object(raw)
		keptTags := []string{}
		keptSet := map[string]bool{}
		rawOutbounds := array(doc["outbounds"])
		for _, item := range rawOutbounds {
			m := mapping(item)
			t := str(m["type"])
			if t == "selector" || t == "urltest" || t == "direct" || t == "block" {
				continue
			}
			if allowedNames[str(m["tag"])] {
				keptTags = append(keptTags, str(m["tag"]))
				keptSet[str(m["tag"])] = true
			}
		}
		if len(keptTags) == 0 {
			fail("NO_MATCHING_NODES", "筛选条件未匹配到可用节点", 404)
		}
		builtin := map[string]bool{"🚀 节点选择": true, "♻️ 自动选择": true, "direct": true}
		nextOut := []any{}
		for _, item := range rawOutbounds {
			m := mapping(item)
			t := str(m["type"])
			if t == "selector" || t == "urltest" {
				kept := []string{}
				for _, ref := range stringsOf(m["outbounds"]) {
					if builtin[ref] || keptSet[ref] {
						kept = append(kept, ref)
					}
				}
				if len(kept) == 0 {
					continue
				}
				m["outbounds"] = kept
				if def := str(m["default"]); def != "" && !contains(kept, def) {
					m["default"] = kept[0]
				}
				nextOut = append(nextOut, m)
			} else if t == "direct" || t == "block" || keptSet[str(m["tag"])] {
				nextOut = append(nextOut, m)
			}
		}
		doc["outbounds"] = nextOut
		out, err := json.MarshalIndent(doc, "", "  ")
		check(err)
		return append(out, '\n'), len(keptTags), total

	case "surge.conf":
		lines := []string{}
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			trimmed := strings.TrimSpace(line)
			if trimmed == "" || strings.HasPrefix(trimmed, "#") {
				continue
			}
			namePart, _, ok := strings.Cut(trimmed, " = ")
			if ok && allowedNames[strings.TrimSpace(namePart)] {
				lines = append(lines, trimmed)
			}
		}
		if len(lines) == 0 {
			fail("NO_MATCHING_NODES", "筛选条件未匹配到可用节点", 404)
		}
		return []byte(strings.Join(lines, "\n") + "\n"), len(lines), total

	case "v2ray.txt":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil {
			decoded = raw
		}
		lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
		kept := []string{}
		for idx, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if allowedIdx[idx] {
				kept = append(kept, line)
			}
		}
		if len(kept) == 0 {
			fail("NO_MATCHING_NODES", "筛选条件未匹配到可用节点", 404)
		}
		encoded := base64.StdEncoding.EncodeToString([]byte(strings.Join(kept, "\n")))
		return []byte(encoded), len(kept), total
	}
	return raw, matched, total
}

func validateSubscriptionSyntax(format string, raw []byte) bool {
	if len(bytesTrimSpace(raw)) == 0 {
		return false
	}
	switch format {
	case "mihomo.yaml", "proxies.yaml", "clash.yaml":
		var doc M
		if err := yaml.Unmarshal(raw, &doc); err != nil {
			return false
		}
		if len(array(doc["proxies"])) == 0 {
			return false
		}
		if format == "clash.yaml" && len(array(doc["proxy-groups"])) == 0 {
			return false
		}
		return true
	case "sing-box.json", "sing-box-profile.json":
		var doc M
		if err := json.Unmarshal(raw, &doc); err != nil {
			return false
		}
		return len(array(doc["outbounds"])) > 0
	case "v2ray.txt":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil {
			return false
		}
		return strings.Contains(string(decoded), "://")
	case "surge.conf":
		return strings.Contains(string(raw), " = ") || strings.HasPrefix(string(raw), "#")
	default:
		return false
	}
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

var (
	surgeSecretRE = regexp.MustCompile(`(?i)\b(password|uuid|username|obfs-password)=([^,\r\n]+)`)
	uriSecretRE   = regexp.MustCompile(`^([a-zA-Z0-9+.-]+://)([^@#\r\n]+)(@.+)$`)
)

func redactSubscriptionContent(format string, raw []byte) string {
	switch format {
	case "mihomo.yaml", "proxies.yaml", "clash.yaml":
		var doc M
		if err := yaml.Unmarshal(raw, &doc); err == nil {
			sanitized := sanitizeNodeConfig(doc)
			if out, err := yaml.Marshal(sanitized); err == nil {
				return string(out)
			}
		}
	case "sing-box.json", "sing-box-profile.json":
		var doc M
		if err := json.Unmarshal(raw, &doc); err == nil {
			sanitized := sanitizeNodeConfig(doc)
			if out, err := json.MarshalIndent(sanitized, "", "  "); err == nil {
				return string(out) + "\n"
			}
		}
	case "surge.conf":
		return surgeSecretRE.ReplaceAllString(string(raw), "${1}=••••••")
	case "v2ray.txt":
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(raw)))
		if err != nil {
			decoded = raw
		}
		lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			if strings.HasPrefix(line, "vmess://") {
				if vmRaw, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(line, "vmess://")); err == nil {
					var vm M
					if err := json.Unmarshal(vmRaw, &vm); err == nil {
						if str(vm["id"]) != "" {
							vm["id"] = "••••••"
						}
						out = append(out, "vmess://"+string(canonical(vm)))
						continue
					}
				}
			}
			out = append(out, uriSecretRE.ReplaceAllString(line, "${1}••••••${3}"))
		}
		return strings.Join(out, "\n") + "\n"
	}
	return string(raw)
}

type SubscriptionPreviewInput struct {
	Format   string `json:"format,omitempty"`
	Region   string `json:"region,omitempty"`
	Protocol string `json:"protocol,omitempty"`
	Stack    string `json:"stack,omitempty"`
	Query    string `json:"q,omitempty"`
	Redact   *bool  `json:"redact,omitempty"`
}

func (c *Control) PreviewSubscription(userID string, req SubscriptionPreviewInput) M {
	validIdentity(userID)
	format := strings.TrimSpace(req.Format)
	if format == "" {
		format = "clash.yaml"
	}
	if !contains(subscriptionFiles, format) {
		fail("INVALID_REQUEST", "不支持的预览订阅格式", 422)
	}
	q := url.Values{}
	if req.Region != "" {
		q.Set("region", req.Region)
	}
	if req.Protocol != "" {
		q.Set("protocol", req.Protocol)
	}
	if req.Stack != "" {
		q.Set("stack", req.Stack)
	}
	if req.Query != "" {
		q.Set("q", req.Query)
	}
	filter := parseSubscriptionFilter(q)

	var tok string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		r := d.One("SELECT s.*,u.status FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE user_id=?", userID)
		if r == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		if str(r["state"]) != "published" || str(r["status"]) != "active" {
			fail("NOT_READY", "订阅尚未发布或已撤销", 409)
		}
		tok = str(c.Vault.Decrypt(str(r["token_ciphertext"])))
	})

	raw, _ := c.Public.ReadWithMeta(tok, format)
	metaEntries := c.Public.ReadInternalMeta(tok)
	filteredRaw, matchedCount, totalCount := filterSubscriptionContent(format, raw, metaEntries, filter)
	if totalCount == 0 {
		totalCount = matchedCount
	}
	syntaxOK := validateSubscriptionSyntax(format, filteredRaw)

	regionsSet := map[string]bool{}
	protocolsSet := map[string]bool{}
	for _, m := range metaEntries {
		if r := str(m["region"]); r != "" {
			regionsSet[r] = true
		}
		if p := str(m["protocol"]); p != "" {
			protocolsSet[p] = true
		}
	}
	regions := make([]string, 0, len(regionsSet))
	for r := range regionsSet {
		regions = append(regions, r)
	}
	slices.Sort(regions)
	protocols := make([]string, 0, len(protocolsSet))
	for p := range protocolsSet {
		protocols = append(protocols, p)
	}
	slices.Sort(protocols)

	redact := true
	if req.Redact != nil {
		redact = *req.Redact
	}
	content := string(filteredRaw)
	if redact {
		content = redactSubscriptionContent(format, filteredRaw)
	} else if format == "v2ray.txt" {
		if decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(filteredRaw))); err == nil {
			content = string(decoded)
		}
	}

	return M{
		"user_id":          userID,
		"format":           format,
		"content":          content,
		"node_count":       matchedCount,
		"total_node_count": totalCount,
		"regions":          regions,
		"protocols":        protocols,
		"syntax_ok":        syntaxOK,
		"redacted":         redact,
		"query_string":     filter.QueryString(),
	}
}

func detectSubscriptionClient(ua string) string {
	low := strings.ToLower(strings.TrimSpace(ua))
	if low == "" {
		return "未知客户端"
	}
	switch {
	case strings.Contains(low, "clash-verge"), strings.Contains(low, "clash verge"):
		return "Clash Verge"
	case strings.Contains(low, "flclash"):
		return "FlClash"
	case strings.Contains(low, "nyanpasu"):
		return "Clash Nyanpasu"
	case strings.Contains(low, "mihomo"), strings.Contains(low, "clash.meta"):
		return "Mihomo"
	case strings.Contains(low, "stash"):
		return "Stash"
	case strings.Contains(low, "clash"):
		return "Clash"
	case strings.Contains(low, "shadowrocket"):
		return "Shadowrocket"
	case strings.Contains(low, "surge"):
		return "Surge"
	case strings.Contains(low, "sing-box"), strings.Contains(low, "singbox"), strings.Contains(low, "sfi"), strings.Contains(low, "sfa"), strings.Contains(low, "sfm"):
		return "sing-box"
	case strings.Contains(low, "quantumult"):
		return "Quantumult X"
	case strings.Contains(low, "loon"):
		return "Loon"
	case strings.Contains(low, "karing"):
		return "Karing"
	case strings.Contains(low, "hiddify"):
		return "Hiddify"
	case strings.Contains(low, "streisand"):
		return "Streisand"
	case strings.Contains(low, "nekobox"), strings.Contains(low, "nekoray"):
		return "NekoBox"
	case strings.Contains(low, "v2ray"):
		return "V2Ray"
	case strings.Contains(low, "mozilla"), strings.Contains(low, "chrome"), strings.Contains(low, "safari"):
		return "浏览器"
	case strings.Contains(low, "curl"), strings.Contains(low, "wget"):
		return "命令行工具"
	default:
		return "其他客户端"
	}
}

func enrichSubscriptionAccess(settings Settings, report M) M {
	geo := loadConnectionGeo(settings)
	defer geo.close()

	items, _ := report["items"].([]M)
	cutoff := time.Now().UTC().Add(-24 * time.Hour)
	locations24h := map[string]bool{}
	for _, item := range items {
		item["client_name"] = detectSubscriptionClient(str(item["user_agent"]))
		ip := str(item["ip"])
		loc := ""
		if ip != "" && geo != nil {
			loc = geo.lookupLabel(ip)
		}
		item["ip_location"] = loc
		if loc != "" && str(item["status"]) == "delivered" {
			if ts, err := time.Parse(time.RFC3339Nano, str(item["at"])); err == nil && !ts.Before(cutoff) {
				locations24h[loc] = true
			}
		}
	}
	uniqueIPs := int(integer(report["unique_ips_24h"]))
	uniqueLocs := len(locations24h)
	reasons := []string{}
	if uniqueIPs >= 5 {
		reasons = append(reasons, fmt.Sprintf("过去 24 小时出现 %d 个不同来源 IP", uniqueIPs))
	}
	if uniqueLocs >= 3 {
		reasons = append(reasons, fmt.Sprintf("过去 24 小时跨 %d 个不同归属地拉取", uniqueLocs))
	}
	report["unique_locations_24h"] = uniqueLocs
	report["anomaly_reasons"] = reasons
	if len(reasons) > 0 {
		report["leak_warning"] = true
	}
	return report
}
