// Package subrender renders, filters, validates, and redacts multi-client
// subscription profiles (Surge, Clash/Mihomo, sing-box, V2Ray) with zero
// database or master-key dependencies.
package subrender

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"sbctl/internal/kernel"
	"sbctl/internal/singbox"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
)

type M = kernel.M
type Fault = kernel.Fault

func fail(code, message string, status ...int)            { kernel.Fail(code, message, status...) }
func check(err error)                                     { kernel.Check(err) }
func Attempt(fn func()) error                             { return kernel.Attempt(fn) }
func now() string                                         { return kernel.Now() }
func hash(b []byte) string                                { return kernel.Hash(b) }
func canonical(v any) []byte                              { return kernel.Canonical(v) }
func prettyJSON(v any) []byte                             { return kernel.PrettyJSON(v) }
func digest(v any) string                                 { return kernel.Digest(v) }
func decode(data []byte, target any)                      { kernel.Decode(data, target) }
func decodeLimited(data []byte, target any, limit int)    { kernel.DecodeLimited(data, target, limit) }
func decodeTrusted(data []byte, target any)               { kernel.DecodeTrusted(data, target) }
func object(data []byte) M                                { return kernel.Object(data) }
func objectTrusted(data []byte) M                         { return kernel.ObjectTrusted(data) }
func read(path string) []byte                             { return kernel.Read(path) }
func readLimited(path string, limit int) []byte           { return kernel.ReadLimited(path, limit) }
func atomicWrite(path string, data []byte, m os.FileMode) { kernel.AtomicWrite(path, data, m) }
func atomicWriteNoDirSync(p string, d []byte, m os.FileMode) { kernel.AtomicWriteNoDirSync(p, d, m) }
func syncDir(dir string)                                  { kernel.SyncDir(dir) }
func fileLock(path string, timeout time.Duration) func()  { return kernel.FileLock(path, timeout) }
func exists(path string) bool                             { return kernel.Exists(path) }
func inode(info os.FileInfo) uint64                       { return kernel.FileInode("", info) }
func str(v any) string                                    { return kernel.Str(v) }
func integer(v any) int64                                 { return kernel.Integer(v) }
func boolean(v any) bool                                  { return kernel.Boolean(v) }
func mapping(v any) M                                     { return kernel.Mapping(v) }
func array(v any) []any                                   { return kernel.Array(v) }
func stringsOf(v any) []string                            { return kernel.StringsOf(v) }
func contains(a []string, s string) bool                  { return kernel.Contains(a, s) }

var _ = time.Second
var _ = os.ModePerm

const (
	InternalMetaFile         = "_meta.json"
	maxSubscriptionCustomRulesLen = 8192
	maxSubscriptionCustomRulesCnt = 200
)

var SubscriptionFiles = []string{
	"surge.conf", "surge-profile.conf", "mihomo.yaml", "clash.yaml",
	"proxies.yaml", "sing-box.json", "sing-box-profile.json", "v2ray.txt",
}

func sanitizeNodeConfig(cfg M) M {
	return singbox.SanitizeConfig(cfg)
}

func ParseUserinfo(raw string) (up, down, total, expire string) {
	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "upload":
			up = strings.TrimSpace(v)
		case "download":
			down = strings.TrimSpace(v)
		case "total":
			total = strings.TrimSpace(v)
		case "expire":
			expire = strings.TrimSpace(v)
		}
	}
	return up, down, total, expire
}

func NegotiateFile(r *http.Request) string {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format"))) {
	case "":
	case "surge", "surge.conf":
		return "surge.conf"
	case "surge-profile", "surge-profile.conf":
		return "surge-profile.conf"
	case "mihomo", "mihomo.yaml":
		return "mihomo.yaml"
	case "clash", "clash.yaml", "full":
		return "clash.yaml"
	case "proxies", "proxies.yaml", "substore":
		return "proxies.yaml"
	case "sing-box", "singbox", "sing-box.json":
		return "sing-box.json"
	case "singbox-profile", "sing-box-profile", "sing-box-profile.json":
		return "sing-box-profile.json"
	case "v2ray", "shadowrocket", "base64", "v2ray.txt":
		return "v2ray.txt"
	default:
		fail("INVALID_REQUEST", "不支持的订阅格式参数", 422)
	}
	ua := strings.ToLower(r.UserAgent())
	switch {
	case strings.Contains(ua, "surge"):
		return "surge.conf"
	case strings.Contains(ua, "clash"), strings.Contains(ua, "mihomo"), strings.Contains(ua, "stash"),
		strings.Contains(ua, "flclash"), strings.Contains(ua, "nyanpasu"), strings.Contains(ua, "verge"):
		return "clash.yaml"
	case strings.Contains(ua, "sing-box"), strings.Contains(ua, "singbox"), strings.Contains(ua, "sfa"),
		strings.Contains(ua, "sfi"), strings.Contains(ua, "sfm"), strings.Contains(ua, "hiddify"),
		strings.Contains(ua, "nekobox"), strings.Contains(ua, "nekoray"):
		return "sing-box-profile.json"
	case strings.Contains(ua, "shadowrocket"), strings.Contains(ua, "quantumult"), strings.Contains(ua, "v2ray"),
		strings.Contains(ua, "loon"), strings.Contains(ua, "karing"), strings.Contains(ua, "streisand"):
		return "v2ray.txt"
	default:
		return "clash.yaml"
	}
}

type CustomRule = customSubscriptionRule

type customSubscriptionRule struct {
	Kind      string
	Value     string
	Target    string // "proxy", "direct", "reject"
	NoResolve bool
}

var customRuleDomainRE = regexp.MustCompile(`^[A-Za-z0-9._-]{1,253}$`)
var customRuleCountryRE = regexp.MustCompile(`^[A-Za-z]{2,8}$`)

func parseCustomSubscriptionRules(raw string) ([]customSubscriptionRule, string) {
	if len(raw) > maxSubscriptionCustomRulesLen {
		fail("INVALID_REQUEST", "自定义分流规则不能超过 8192 字符", 400)
	}
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	var parsed []customSubscriptionRule
	var normalized []string
	for idx, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "#") {
			normalized = append(normalized, line)
			continue
		}
		if len(parsed) >= maxSubscriptionCustomRulesCnt {
			fail("INVALID_REQUEST", fmt.Sprintf("自定义分流规则最多支持 %d 条", maxSubscriptionCustomRulesCnt), 400)
		}
		parts := strings.Split(line, ",")
		for i := range parts {
			parts[i] = strings.TrimSpace(parts[i])
		}
		if len(parts) < 3 || len(parts) > 4 {
			fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行规则格式无效（需为 类型,匹配值,目标[,no-resolve]）", idx+1), 400)
		}
		kind := strings.ToUpper(parts[0])
		val := parts[1]
		targetRaw := strings.ToUpper(parts[2])
		noResolve := false
		if len(parts) == 4 {
			if strings.EqualFold(parts[3], "no-resolve") {
				noResolve = true
			} else {
				fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行第 4 列仅支持 no-resolve", idx+1), 400)
			}
		}
		var target string
		switch targetRaw {
		case "PROXY", "🚀 节点选择":
			target = "proxy"
		case "DIRECT", "🎯 全球直连":
			target = "direct"
		case "REJECT":
			target = "reject"
		default:
			fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行规则目标须为 PROXY、DIRECT 或 REJECT", idx+1), 400)
		}
		switch kind {
		case "DOMAIN", "DOMAIN-SUFFIX", "DOMAIN-KEYWORD":
			if noResolve {
				fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行域名规则不支持 no-resolve", idx+1), 400)
			}
			if !customRuleDomainRE.MatchString(val) || strings.Trim(val, ".") == "" {
				fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行域名或关键词包含不支持字符", idx+1), 400)
			}
			val = strings.ToLower(val)
		case "IP-CIDR", "IP-CIDR6":
			pfx, err := netip.ParsePrefix(val)
			if err != nil {
				fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行 IP CIDR 格式无效：%s", idx+1, val), 400)
			}
			if kind == "IP-CIDR" && !pfx.Addr().Is4() {
				fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行 IP-CIDR 需为 IPv4 网段", idx+1), 400)
			}
			if kind == "IP-CIDR6" && !pfx.Addr().Is6() {
				fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行 IP-CIDR6 需为 IPv6 网段", idx+1), 400)
			}
			val = pfx.String()
		case "GEOIP":
			if !customRuleCountryRE.MatchString(val) {
				fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行 GEOIP 国家代码无效", idx+1), 400)
			}
			val = strings.ToUpper(val)
		default:
			fail("INVALID_REQUEST", fmt.Sprintf("第 %d 行不支持的规则类型 %s（支持 DOMAIN / DOMAIN-SUFFIX / DOMAIN-KEYWORD / IP-CIDR / IP-CIDR6 / GEOIP）", idx+1, kind), 400)
		}
		parsed = append(parsed, customSubscriptionRule{Kind: kind, Value: val, Target: target, NoResolve: noResolve})
		canonTarget := map[string]string{"proxy": "PROXY", "direct": "DIRECT", "reject": "REJECT"}[target]
		if noResolve {
			normalized = append(normalized, fmt.Sprintf("%s,%s,%s,no-resolve", kind, val, canonTarget))
		} else {
			normalized = append(normalized, fmt.Sprintf("%s,%s,%s", kind, val, canonTarget))
		}
	}
	return parsed, strings.Join(normalized, "\n")
}

func clashCustomRuleLines(raw string) []string {
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	var parsed []customSubscriptionRule
	if Attempt(func() { parsed, _ = parseCustomSubscriptionRules(raw) }) != nil {
		return nil
	}
	out := make([]string, 0, len(parsed))
	for _, r := range parsed {
		tgt := "🚀 节点选择"
		if r.Target == "direct" {
			tgt = "🎯 全球直连"
		} else if r.Target == "reject" {
			tgt = "REJECT"
		}
		if r.NoResolve || r.Kind == "IP-CIDR" || r.Kind == "IP-CIDR6" || r.Kind == "GEOIP" {
			out = append(out, fmt.Sprintf("%s,%s,%s,no-resolve", r.Kind, r.Value, tgt))
		} else {
			out = append(out, fmt.Sprintf("%s,%s,%s", r.Kind, r.Value, tgt))
		}
	}
	return out
}

func singBoxCustomRouteRules(raw string) ([]M, []M) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var parsed []customSubscriptionRule
	if Attempt(func() { parsed, _ = parseCustomSubscriptionRules(raw) }) != nil {
		return nil, nil
	}
	out := make([]M, 0, len(parsed))
	ruleSets := []M{}
	seenRuleSet := map[string]bool{}
	for _, r := range parsed {
		rule := M{}
		switch r.Kind {
		case "DOMAIN":
			rule["domain"] = []string{r.Value}
		case "DOMAIN-SUFFIX":
			// sing-box domain_suffix natively matches both root domain and subdomains without a leading dot.
			sfx := strings.TrimPrefix(r.Value, ".")
			rule["domain_suffix"] = []string{sfx}
		case "DOMAIN-KEYWORD":
			rule["domain_keyword"] = []string{r.Value}
		case "IP-CIDR", "IP-CIDR6":
			rule["ip_cidr"] = []string{r.Value}
		case "GEOIP":
			// sing-box 1.12+ uses rule_set instead of legacy inline geoip.
			cc := strings.ToLower(r.Value)
			tag := "geoip-" + cc
			rule["rule_set"] = []string{tag}
			if !seenRuleSet[tag] {
				seenRuleSet[tag] = true
				ruleSets = append(ruleSets, M{
					"tag":             tag,
					"type":            "remote",
					"format":          "binary",
					"url":             "https://raw.githubusercontent.com/SagerNet/sing-geoip/rule-set/geoip-" + cc + ".srs",
					"download_detour": "🚀 节点选择",
				})
			}
		}
		switch r.Target {
		case "reject":
			rule["action"] = "reject"
		case "direct":
			rule["outbound"] = "direct"
		default:
			rule["outbound"] = "🚀 节点选择"
		}
		out = append(out, rule)
	}
	return out, ruleSets
}

func buildSurgeFullProfile(surgeLines []string, rulePreset string, customRaw ...string) string {
	var b strings.Builder
	b.WriteString("[General]\n")
	b.WriteString("loglevel = notify\n")
	b.WriteString("ipv6 = true\n")
	b.WriteString("dns-server = 223.5.5.5, 119.29.29.29, system\n")
	b.WriteString("skip-proxy = 127.0.0.1, 192.168.0.0/16, 10.0.0.0/8, 172.16.0.0/12, 100.64.0.0/10, localhost, *.local\n\n")
	b.WriteString("[Proxy]\n")
	names := make([]string, 0, len(surgeLines))
	if len(surgeLines) == 0 {
		b.WriteString("# No Surge-compatible nodes available\n")
	} else {
		for _, line := range surgeLines {
			clean := strings.TrimSpace(strings.ReplaceAll(strings.ReplaceAll(line, "\r", ""), "\n", ""))
			if clean == "" {
				continue
			}
			b.WriteString(clean)
			b.WriteByte('\n')
			if n, _, ok := strings.Cut(clean, " = "); ok && strings.TrimSpace(n) != "" {
				names = append(names, strings.TrimSpace(n))
			}
		}
	}
	b.WriteString("\n[Proxy Group]\n")
	if len(names) == 0 {
		b.WriteString("🚀 节点选择 = select, DIRECT\n")
		b.WriteString("🎯 全球直连 = select, DIRECT, 🚀 节点选择\n")
	} else if rulePreset == "minimal" {
		b.WriteString("🚀 节点选择 = select, " + strings.Join(names, ", ") + ", DIRECT\n")
		b.WriteString("🎯 全球直连 = select, DIRECT, 🚀 节点选择\n")
	} else {
		b.WriteString("🚀 节点选择 = select, ♻️ 自动选择, 🛡️ 故障转移, " + strings.Join(names, ", ") + ", DIRECT\n")
		b.WriteString("♻️ 自动选择 = url-test, " + strings.Join(names, ", ") + ", url=https://www.gstatic.com/generate_204, interval=300, tolerance=50\n")
		b.WriteString("🛡️ 故障转移 = fallback, " + strings.Join(names, ", ") + ", url=https://www.gstatic.com/generate_204, interval=300\n")
		b.WriteString("🎯 全球直连 = select, DIRECT, 🚀 节点选择\n")
	}
	b.WriteString("\n[Rule]\n")
	b.WriteString("IP-CIDR,127.0.0.0/8,DIRECT,no-resolve\n")
	b.WriteString("IP-CIDR,10.0.0.0/8,DIRECT,no-resolve\n")
	b.WriteString("IP-CIDR,172.16.0.0/12,DIRECT,no-resolve\n")
	b.WriteString("IP-CIDR,192.168.0.0/16,DIRECT,no-resolve\n")
	b.WriteString("IP-CIDR,100.64.0.0/10,DIRECT,no-resolve\n")
	b.WriteString("IP-CIDR6,::1/128,DIRECT,no-resolve\n")
	b.WriteString("IP-CIDR6,fc00::/7,DIRECT,no-resolve\n")
	b.WriteString("IP-CIDR6,fe80::/10,DIRECT,no-resolve\n")
	if len(customRaw) > 0 && strings.TrimSpace(customRaw[0]) != "" {
		for _, rLine := range clashCustomRuleLines(customRaw[0]) {
			b.WriteString(rLine)
			b.WriteByte('\n')
		}
	}
	if rulePreset != "global" && rulePreset != "minimal" {
		b.WriteString("DOMAIN-SUFFIX,cn,🎯 全球直连\n")
		b.WriteString("DOMAIN-SUFFIX,local,🎯 全球直连\n")
		b.WriteString("GEOIP,CN,🎯 全球直连,no-resolve\n")
	}
	b.WriteString("FINAL,🚀 节点选择\n")
	return b.String()
}

func buildClashFullProfile(proxies []M, rulePreset string, customRaw ...string) string {
	names := make([]string, 0, len(proxies))
	for _, p := range proxies {
		if n := str(p["name"]); n != "" {
			names = append(names, n)
		}
	}
	selectList := []string{}
	groups := []M{}
	if len(names) == 0 {
		groups = []M{
			{"name": "🚀 节点选择", "type": "select", "proxies": []string{"DIRECT"}},
			{"name": "🎯 全球直连", "type": "select", "proxies": []string{"DIRECT", "🚀 节点选择"}},
		}
	} else if rulePreset == "minimal" {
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
	if len(customRaw) > 0 && strings.TrimSpace(customRaw[0]) != "" {
		rules = append(rules, clashCustomRuleLines(customRaw[0])...)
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
		"mixed-port":                7890,
		"allow-lan":                 false,
		"mode":                      "rule",
		"log-level":                 "info",
		"ipv6":                      true,
		"unified-delay":             true,
		"tcp-concurrent":            true,
		"find-process-mode":         "strict",
		"global-client-fingerprint": "chrome",
		"dns": M{
			"enable":                  true,
			"ipv6":                    true,
			"enhanced-mode":           "fake-ip",
			"fake-ip-range":           "198.18.0.1/16",
			"default-nameserver":      []string{"223.5.5.5", "119.29.29.29"},
			"proxy-server-nameserver": []string{"223.5.5.5", "119.29.29.29"},
			"direct-nameserver":       []string{"223.5.5.5", "119.29.29.29"},
			"nameserver":              []string{"https://dns.alidns.com/dns-query", "https://doh.pub/dns-query"},
			"fallback":                []string{"https://1.1.1.1/dns-query", "https://dns.google/dns-query"},
			"fallback-filter":         M{"geoip": true, "geoip-code": "CN"},
		},
		"proxies":      proxies,
		"proxy-groups": groups,
		"rules":        rules,
	}
	out, err := yaml.Marshal(doc)
	check(err)
	return string(out)
}

func buildSingBoxFullProfile(sbOutbounds []M, rulePreset string, customRaw ...string) string {
	tags := make([]string, 0, len(sbOutbounds))
	for _, ob := range sbOutbounds {
		if tag := str(ob["tag"]); tag != "" {
			tags = append(tags, tag)
		}
	}
	allOutbounds := []M{}
	if len(tags) == 0 {
		allOutbounds = append(allOutbounds, M{"type": "selector", "tag": "🚀 节点选择", "outbounds": []string{"direct"}, "default": "direct"})
	} else if rulePreset == "minimal" {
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
	var ruleSets []M
	if len(customRaw) > 0 && strings.TrimSpace(customRaw[0]) != "" {
		customRules, customRuleSets := singBoxCustomRouteRules(customRaw[0])
		routeRules = append(routeRules, customRules...)
		ruleSets = append(ruleSets, customRuleSets...)
	}
	if rulePreset != "global" && rulePreset != "minimal" {
		routeRules = append(routeRules, M{"domain_suffix": []string{"cn", "local"}, "outbound": "direct"})
	}

	routeDoc := M{
		"auto_detect_interface":   true,
		"default_domain_resolver": "local",
		"final":                   "🚀 节点选择",
		"rules":                   routeRules,
	}
	if len(ruleSets) > 0 {
		routeDoc["rule_set"] = ruleSets
	}

	doc := M{
		"log": M{"level": "info", "timestamp": true},
		"dns": M{
			"servers": []M{
				{"tag": "remote", "type": "https", "server": "1.1.1.1", "detour": "🚀 节点选择"},
				{"tag": "local", "type": "https", "server": "223.5.5.5"},
			},
			"rules": []M{
				{"domain_suffix": []string{"cn", "local"}, "server": "local"},
			},
			"final": "remote",
		},
		"inbounds": []M{
			{"type": "mixed", "tag": "mixed-in", "listen": "127.0.0.1", "listen_port": 7890},
		},
		"outbounds": allOutbounds,
		"route":     routeDoc,
	}
	raw, err := json.MarshalIndent(doc, "", "  ")
	check(err)
	return string(raw) + "\n"
}

func buildSubscriptionMetaIndex(entries []M) string {
	meta := make([]M, 0, len(entries))
	for _, e := range entries {
		item := M{
			"name":           str(e["client_name"]),
			"node_id":        str(e["node_id"]),
			"node_name":      str(e["node_name"]),
			"region":         strings.ToLower(str(e["region"])),
			"protocol":       strings.ToLower(str(e["protocol"])),
			"address_family": strings.ToLower(str(e["address_family"])),
		}
		if e["latency_ms"] != nil {
			item["latency_ms"] = integer(e["latency_ms"])
		}
		meta = append(meta, item)
	}
	return string(canonical(meta))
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
		seen := map[string]bool{}
		for _, part := range strings.Split(raw, ",") {
			if len(out) >= 20 {
				break
			}
			v := strings.TrimSpace(part)
			if v == "" || len(v) > 64 {
				continue
			}
			if transform != nil {
				v = transform(v)
			} else {
				v = strings.ToLower(v)
			}
			if v != "" && !seen[v] {
				seen[v] = true
				out = append(out, v)
			}
		}
		return out
	}
	stack := strings.ToLower(strings.TrimSpace(q.Get("stack")))
	if stack != "" && !contains([]string{"ipv4", "ipv6", "dual"}, stack) {
		fail("INVALID_REQUEST", "stack 筛选参数仅支持 ipv4、ipv6 或 dual", 422)
	}
	queryText := strings.ToLower(strings.TrimSpace(q.Get("q")))
	if runes := []rune(queryText); len(runes) > 128 {
		queryText = string(runes[:128])
	}
	return SubscriptionFilter{
		Regions:   splitList(q.Get("region"), nil),
		Protocols: splitList(q.Get("protocol"), normalizeProtocolFilter),
		Stack:     stack,
		Query:     queryText,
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

	case "surge-profile.conf":
		var outLines []string
		keptProxyNames := map[string]bool{}
		section := ""
		builtinGroup := map[string]bool{"🚀 节点选择": true, "♻️ 自动选择": true, "🛡️ 故障转移": true, "🎯 全球直连": true, "DIRECT": true, "REJECT": true}
		for _, line := range strings.Split(strings.TrimRight(string(raw), "\r\n"), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
				section = trimmed
				outLines = append(outLines, line)
				continue
			}
			switch section {
			case "[Proxy]":
				if trimmed == "" || strings.HasPrefix(trimmed, "#") {
					continue
				}
				namePart, _, ok := strings.Cut(trimmed, " = ")
				if ok && allowedNames[strings.TrimSpace(namePart)] {
					keptProxyNames[strings.TrimSpace(namePart)] = true
					outLines = append(outLines, trimmed)
				}
			case "[Proxy Group]":
				if trimmed == "" {
					outLines = append(outLines, line)
					continue
				}
				gName, rhs, ok := strings.Cut(trimmed, " = ")
				if !ok {
					outLines = append(outLines, line)
					continue
				}
				parts := strings.Split(rhs, ",")
				if len(parts) < 2 {
					outLines = append(outLines, line)
					continue
				}
				keptParts := []string{strings.TrimSpace(parts[0])}
				for _, part := range parts[1:] {
					p := strings.TrimSpace(part)
					if strings.Contains(p, "=") || builtinGroup[p] || keptProxyNames[p] {
						keptParts = append(keptParts, p)
					}
				}
				outLines = append(outLines, strings.TrimSpace(gName)+" = "+strings.Join(keptParts, ", "))
			default:
				outLines = append(outLines, line)
			}
		}
		if len(keptProxyNames) == 0 {
			fail("NO_MATCHING_NODES", "筛选条件未匹配到可用节点", 404)
		}
		return []byte(strings.Join(outLines, "\n") + "\n"), len(keptProxyNames), total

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
		for _, line := range strings.Split(string(raw), "\n") {
			t := strings.TrimSpace(line)
			if t != "" && !strings.HasPrefix(t, "#") && strings.Contains(t, " = ") {
				return true
			}
		}
		return false
	case "surge-profile.conf":
		s := string(raw)
		if !strings.Contains(s, "[Proxy]") || !strings.Contains(s, "[Proxy Group]") {
			return false
		}
		inProxy := false
		for _, line := range strings.Split(s, "\n") {
			t := strings.TrimSpace(line)
			if strings.HasPrefix(t, "[") && strings.HasSuffix(t, "]") {
				inProxy = t == "[Proxy]"
				continue
			}
			if inProxy && t != "" && !strings.HasPrefix(t, "#") && strings.Contains(t, " = ") {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func bytesTrimSpace(b []byte) []byte {
	return []byte(strings.TrimSpace(string(b)))
}

var (
	surgeSecretRE = regexp.MustCompile(`(?i)\b(password|uuid|username|obfs-password|salamander-password)=([^,\r\n]+)`)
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
	case "surge.conf", "surge-profile.conf":
		return surgeSecretRE.ReplaceAllString(string(raw), "${1}=••••••")
	case "v2ray.txt":
		decodeAnyBase64 := func(rawStr string) ([]byte, bool) {
			s := strings.TrimSpace(rawStr)
			for _, enc := range []*base64.Encoding{base64.StdEncoding, base64.RawStdEncoding, base64.URLEncoding, base64.RawURLEncoding} {
				if b, err := enc.DecodeString(s); err == nil {
					return b, true
				}
			}
			return nil, false
		}
		decoded, ok := decodeAnyBase64(string(raw))
		if !ok {
			decoded = raw
		}
		const asciiPlaceholder = "__SBCTL_REDACTED__"
		lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
		out := make([]string, 0, len(lines))
		for _, line := range lines {
			line = strings.TrimSpace(line)
			if line == "" {
				continue
			}
			lowerLine := strings.ToLower(line)
			if strings.HasPrefix(lowerLine, "vmess://") {
				payload := line[len("vmess://"):]
				frag := ""
				if idx := strings.IndexByte(payload, '#'); idx >= 0 {
					frag = payload[idx:]
					payload = payload[:idx]
				}
				if vmRaw, ok := decodeAnyBase64(payload); ok {
					var vm M
					if err := json.Unmarshal(vmRaw, &vm); err == nil {
						if str(vm["id"]) != "" {
							vm["id"] = "••••••"
						}
						out = append(out, "vmess://"+string(canonical(vm))+frag)
						continue
					}
				}
				out = append(out, "vmess://••••••"+frag)
				continue
			}
			if strings.HasPrefix(lowerLine, "ss://") && !strings.Contains(line, "@") {
				payload := line[len("ss://"):]
				frag := ""
				if idx := strings.IndexByte(payload, '#'); idx >= 0 {
					frag = payload[idx:]
				}
				out = append(out, "ss://••••••"+frag)
				continue
			}
			// Use ASCII placeholder first so url.Parse accepts userinfo and can redact query secrets.
			redacted := uriSecretRE.ReplaceAllString(line, "${1}"+asciiPlaceholder+"${3}")
			if parsed, err := url.Parse(redacted); err == nil && parsed.RawQuery != "" {
				qVals := parsed.Query()
				changed := false
				for _, sk := range []string{"auth", "obfs-password", "password", "sid", "pbk", "token", "key"} {
					if qVals.Has(sk) {
						qVals.Set(sk, asciiPlaceholder)
						changed = true
					}
				}
				if changed {
					parsed.RawQuery = qVals.Encode()
					redacted = parsed.String()
				}
			}
			out = append(out, strings.ReplaceAll(redacted, asciiPlaceholder, "••••••"))
		}
		return strings.Join(out, "\n") + "\n"
	}
	return string(raw)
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

func ParseCustomRules(raw string) ([]CustomRule, string) { return parseCustomSubscriptionRules(raw) }
func BuildSurgeFullProfile(proxyLines []string, rulePreset string, customRaw ...string) string {
	return buildSurgeFullProfile(proxyLines, rulePreset, customRaw...)
}
func BuildClashFullProfile(proxies []M, rulePreset string, customRaw ...string) string {
	return buildClashFullProfile(proxies, rulePreset, customRaw...)
}
func BuildSingBoxFullProfile(outbounds []M, rulePreset string, customRaw ...string) string {
	return buildSingBoxFullProfile(outbounds, rulePreset, customRaw...)
}
func BuildMetaIndex(entries []M) string { return buildSubscriptionMetaIndex(entries) }
func ParseFilter(q url.Values) SubscriptionFilter { return parseSubscriptionFilter(q) }
func FilterContent(format string, raw []byte, metaEntries []M, f SubscriptionFilter) ([]byte, int, int) {
	return filterSubscriptionContent(format, raw, metaEntries, f)
}
func ValidateSyntax(format string, raw []byte) bool { return validateSubscriptionSyntax(format, raw) }
func RedactContent(format string, raw []byte) string { return redactSubscriptionContent(format, raw) }
func DetectClient(ua string) string                  { return detectSubscriptionClient(ua) }
