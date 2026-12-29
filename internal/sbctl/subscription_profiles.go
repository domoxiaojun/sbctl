package sbctl

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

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
			"enable":             true,
			"ipv6":               true,
			"enhanced-mode":      "fake-ip",
			"fake-ip-range":      "198.18.0.1/16",
			"default-nameserver": []string{"223.5.5.5", "1.1.1.1"},
			"nameserver":         []string{"https://dns.alidns.com/dns-query", "https://doh.pub/dns-query"},
			"fallback":           []string{"https://1.1.1.1/dns-query", "https://dns.google/dns-query"},
			"fallback-filter":    M{"geoip": true, "geoip-code": "CN"},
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
