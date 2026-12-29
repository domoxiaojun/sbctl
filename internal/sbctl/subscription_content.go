package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"strings"

	"go.yaml.in/yaml/v3"
)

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
