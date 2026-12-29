package sbctl

import (
	"encoding/base64"
	"go.yaml.in/yaml/v3"
	"strings"
)

func renderSubscriptions(endpoints []M, presetArgs ...string) (map[string]string, []M) {
	rulePreset := "balanced"
	if len(presetArgs) > 0 && presetArgs[0] != "" {
		rulePreset = presetArgs[0]
	}
	proxies := []M{}
	sbOutbounds := []M{}
	uris := []string{}
	entries := make([]M, 0, len(endpoints))
	metaEntries := make([]M, 0, len(endpoints))
	surge := []string{}
	nameCounts := map[string]int{}
	for _, e := range endpoints {
		protocol := str(e["protocol"])
		name := str(e["route_label"])
		if name == "" {
			name = defaultSubscriptionBaseName(e, nil)
		}
		nameCounts[name]++
		if nameCounts[name] > 1 {
			name += "-" + str(e["inbound_id"])
		}
		for _, k := range []string{"server", "sni", "uuid", "route_label"} {
			s := str(e[k])
			if strings.ContainsAny(s, ",;[]=\r\n\x00") {
				fail("SUBSCRIPTION_INVALID", "订阅字段包含不支持的分隔符")
			}
		}
		for _, k := range []string{"password", "server_password", "obfs_password", "transport_path", "transport_host", "transport_service_name"} {
			s := str(e[k])
			if strings.ContainsAny(s, ",;[]\r\n\x00") {
				fail("SUBSCRIPTION_INVALID", "订阅凭据或传输字段包含不支持的分隔符")
			}
		}
		p, sbOutbound, uri, alpn, surgeLine := renderSubscriptionEndpoint(e, protocol, name)
		if surgeLine != "" {
			surge = append(surge, surgeLine)
		}
		proxies = append(proxies, p)
		sbOutbounds = append(sbOutbounds, sbOutbound)
		uris = append(uris, uri)
		entry := pick(e, "node_id", "node_name", "inbound_id", "tag", "protocol", "server", "port", "sni", "credential_generation")
		if family := str(e["address_family"]); family != "" {
			entry["address_family"] = family
		}
		entry["client_name"] = name
		entry["alpn"] = strings.Join(alpn, ", ")
		entries = append(entries, entry)
		metaEntry := M{
			"client_name":    name,
			"node_id":        str(e["node_id"]),
			"node_name":      str(e["node_name"]),
			"region":         str(e["region"]),
			"protocol":       protocol,
			"address_family": str(e["address_family"]),
		}
		metaEntries = append(metaEntries, metaEntry)
	}
	if len(proxies) == 0 {
		fail("NOT_READY", "尚无已验证的订阅节点", 409)
	}
	surgeList := "# No Surge-compatible nodes available\n"
	if len(surge) > 0 {
		surgeList = strings.Join(surge, "\n") + "\n"
	}
	proxiesOnly, err := yaml.Marshal(M{"proxies": proxies})
	check(err)
	nodelistYAML := string(proxiesOnly)
	clashYAML := buildClashFullProfile(proxies, rulePreset)
	sbJSON := string(canonical(M{"outbounds": sbOutbounds}))
	sbProfileJSON := buildSingBoxFullProfile(sbOutbounds, rulePreset)
	v2rayTxt := base64.StdEncoding.EncodeToString([]byte(strings.Join(uris, "\n")))
	metaIndex := buildSubscriptionMetaIndex(metaEntries)
	return map[string]string{
		"surge.conf":                 surgeList,
		"mihomo.yaml":                nodelistYAML,
		"clash.yaml":                 clashYAML,
		"proxies.yaml":               nodelistYAML,
		"sing-box.json":              sbJSON,
		"sing-box-profile.json":      sbProfileJSON,
		"v2ray.txt":                  v2rayTxt,
		internalSubscriptionMetaFile: metaIndex,
	}, entries
}
