package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"net/netip"
	"net/url"
	"strings"
)

func cloneEndpointMap(ep M) M {
	out := make(M, len(ep))
	for k, v := range ep {
		out[k] = v
	}
	return out
}

func isDomainName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	_, err := netip.ParseAddr(stripIPv6Brackets(s))
	return err != nil
}

const subscriptionNamingMetaKey = "subscription-naming-mode"

func subscriptionNamingMode(d *DB) string {
	if str(d.Value("SELECT value FROM meta WHERE key=?", subscriptionNamingMetaKey)) == "node_name" {
		return "node_name"
	}
	return "node_id"
}

func sanitizeSubscriptionLabel(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if strings.ContainsRune(",;[]=\r\n\x00", r) || r < 32 || r == 127 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func defaultSubscriptionBaseName(ep M, nodeRow M) string {
	protocol := str(ep["protocol"])
	if str(ep["naming_mode"]) == "node_name" {
		nodeName := str(ep["node_name"])
		if nodeName == "" && nodeRow != nil {
			nodeName = str(nodeRow["node_name"])
			if nodeName == "" {
				nodeName = str(nodeRow["name"])
			}
		}
		if clean := sanitizeSubscriptionLabel(nodeName); clean != "" {
			return clean + " · " + protocolDisplayName(protocol)
		}
	}
	return str(ep["node_id"]) + "-" + strings.ToUpper(protocol)
}

func extractSubscriptionNodeURIs(rawV2ray []byte) []M {
	trimmed := strings.TrimSpace(string(rawV2ray))
	if trimmed == "" {
		return nil
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil
		}
	}
	var out []M
	for _, line := range strings.Split(strings.TrimSpace(string(decoded)), "\n") {
		uri := strings.TrimSpace(line)
		if uri == "" {
			continue
		}
		scheme, rest, ok := strings.Cut(uri, "://")
		if !ok {
			continue
		}
		proto := strings.ToLower(strings.TrimSpace(scheme))
		if proto == "ss" {
			proto = "shadowsocks"
		}
		name := ""
		if proto == "vmess" {
			if payload, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(rest)); decErr == nil {
				var vm map[string]any
				if json.Unmarshal(payload, &vm) == nil {
					name = str(vm["ps"])
				}
			}
		} else if idx := strings.LastIndex(uri, "#"); idx >= 0 && idx+1 < len(uri) {
			frag := uri[idx+1:]
			if unesc, err := url.PathUnescape(frag); err == nil {
				name = unesc
			} else if unesc, err := url.QueryUnescape(frag); err == nil {
				name = unesc
			} else {
				name = frag
			}
		}
		if name == "" {
			name = protocolDisplayName(proto)
		}
		out = append(out, M{"name": name, "protocol": proto, "uri": uri})
	}
	return out
}

// expandSubscriptionEndpoints applies route overrides and node-level address mode
// (dual_stack, split_v4_v6, ipv4_only, ipv6_only) without altering node credentials.
func expandSubscriptionEndpoints(ep M, nodeRow M, route M) []M {
	base := cloneEndpointMap(ep)
	if route != nil {
		if po := integer(route["port_override"]); po > 0 {
			base["port"] = po
		}
		if lb := str(route["route_label"]); lb != "" {
			base["route_label"] = lb
		}
		if so := str(route["server_override"]); so != "" {
			base["server"] = so
			return []M{base}
		}
	}

	publicHost := str(nodeRow["public_host"])
	publicIPv4 := str(nodeRow["public_ipv4"])
	publicIPv6 := str(nodeRow["public_ipv6"])
	mode := str(nodeRow["subscription_address_mode"])
	if mode == "" {
		mode = "dual_stack"
	}

	origServer := str(base["server"])
	tlsEnabled := base["tls"] == nil || boolean(base["tls"])
	// Preserve TLS SNI from domain before substituting a literal IPv4/IPv6 server.
	if tlsEnabled && str(base["sni"]) == "" {
		if isDomainName(origServer) {
			base["sni"] = origServer
		} else if isDomainName(publicHost) {
			base["sni"] = publicHost
		}
	}

	baseLabel := str(base["route_label"])
	if baseLabel == "" {
		baseLabel = defaultSubscriptionBaseName(base, nodeRow)
	}

	switch mode {
	case "ipv4_only":
		if publicIPv4 != "" {
			base["server"] = publicIPv4
		}
		return []M{base}
	case "ipv6_only":
		if publicIPv6 != "" {
			base["server"] = publicIPv6
		}
		return []M{base}
	case "split_v4_v6":
		var out []M
		if publicIPv4 != "" {
			v4 := cloneEndpointMap(base)
			v4["server"] = publicIPv4
			v4["route_label"] = baseLabel + "-IPv4"
			v4["address_family"] = "ipv4"
			out = append(out, v4)
		}
		if publicIPv6 != "" {
			v6 := cloneEndpointMap(base)
			v6["server"] = publicIPv6
			v6["route_label"] = baseLabel + "-IPv6"
			v6["address_family"] = "ipv6"
			out = append(out, v6)
		}
		if len(out) > 0 {
			return out
		}
	}

	// dual_stack (default): prefer configured endpoint server / public_host, fallback to IPv4/IPv6.
	if str(base["server"]) == "" {
		switch {
		case publicHost != "":
			base["server"] = publicHost
		case publicIPv4 != "":
			base["server"] = publicIPv4
		case publicIPv6 != "":
			base["server"] = publicIPv6
		}
	}
	return []M{base}
}
