package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/netip"
	"net/url"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"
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
	publicHost := str(nodeRow["public_host"])
	publicIPv4 := str(nodeRow["public_ipv4"])
	publicIPv6 := str(nodeRow["public_ipv6"])
	mode := str(nodeRow["subscription_address_mode"])
	if mode == "" {
		mode = "dual_stack"
	}

	origServer := str(base["server"])
	tlsEnabled := base["tls"] == nil || boolean(base["tls"])
	// Preserve TLS SNI from domain BEFORE substituting a relay server_override or literal IPv4/IPv6 server.
	if tlsEnabled && str(base["sni"]) == "" {
		if isDomainName(origServer) {
			base["sni"] = origServer
		} else if isDomainName(publicHost) {
			base["sni"] = publicHost
		}
	}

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

func hostForURI(server string) string {
	if strings.Contains(server, ":") && !strings.HasPrefix(server, "[") {
		return "[" + server + "]"
	}
	return server
}
// escapeURIUserinfo percent-encodes a single URI userinfo component (username or password)
// per RFC 3986 without turning spaces into '+' as url.QueryEscape does.
func escapeURIUserinfo(s string) string {
	const hexChars = "0123456789ABCDEF"
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' || c == '.' || c == '_' || c == '~' {
			b.WriteByte(c)
		} else {
			b.WriteByte('%')
			b.WriteByte(hexChars[c>>4])
			b.WriteByte(hexChars[c&15])
		}
	}
	return b.String()
}

func buildSBTLS(sni string, alpn []string) M {
	tls := M{"enabled": true}
	if sni != "" {
		tls["server_name"] = sni
	}
	if len(alpn) > 0 {
		tls["alpn"] = alpn
	}
	return tls
}

func buildSBTLSWithUTLS(sni string, alpn []string) M {
	tls := buildSBTLS(sni, alpn)
	tls["utls"] = M{"enabled": true, "fingerprint": "chrome"}
	return tls
}

func buildSBTransport(trType, trPath, trHost, trSvc string) M {
	if trType == "" {
		return nil
	}
	tr := M{"type": trType}
	switch trType {
	case "ws":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["headers"] = M{"Host": trHost}
		}
	case "grpc":
		if trSvc != "" {
			tr["service_name"] = trSvc
		}
	case "http":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["host"] = []string{trHost}
		}
	case "httpupgrade":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["host"] = trHost
		}
	}
	return tr
}

func applyMihomoTransport(p M, trType, trPath, trHost, trSvc string, tlsEnabled bool) {
	switch trType {
	case "ws":
		p["network"] = "ws"
		opts := M{}
		if trPath != "" {
			opts["path"] = trPath
		}
		if trHost != "" {
			opts["headers"] = M{"Host": trHost}
		}
		if len(opts) > 0 {
			p["ws-opts"] = opts
		}
	case "httpupgrade":
		p["network"] = "ws"
		opts := M{"v2ray-http-upgrade": true, "v2ray-http-upgrade-fast-open": true}
		if trPath != "" {
			opts["path"] = trPath
		}
		if trHost != "" {
			opts["headers"] = M{"Host": trHost}
		}
		p["ws-opts"] = opts
	case "grpc":
		p["network"] = "grpc"
		if trSvc != "" {
			p["grpc-opts"] = M{"grpc-service-name": trSvc}
		}
	case "http":
		if tlsEnabled {
			p["network"] = "h2"
			opts := M{}
			if trPath != "" {
				opts["path"] = trPath
			}
			if trHost != "" {
				opts["host"] = []string{trHost}
			}
			if len(opts) > 0 {
				p["h2-opts"] = opts
			}
		} else {
			p["network"] = "http"
			opts := M{"method": "GET"}
			if trPath != "" {
				opts["path"] = []string{trPath}
			} else {
				opts["path"] = []string{"/"}
			}
			if trHost != "" {
				opts["headers"] = M{"Host": []string{trHost}}
			}
			p["http-opts"] = opts
		}
	}
}

func appendTransportParams(q url.Values, trType, trPath, trHost, trSvc string, tlsEnabled bool) {
	if trType == "" || trType == "tcp" {
		q.Set("type", "tcp")
		return
	}
	if trType == "http" {
		if tlsEnabled {
			q.Set("type", "h2")
		} else {
			q.Set("type", "tcp")
			q.Set("headerType", "http")
		}
	} else {
		q.Set("type", trType)
	}
	if trPath != "" {
		q.Set("path", trPath)
	}
	if trHost != "" {
		q.Set("host", trHost)
	}
	if trSvc != "" {
		q.Set("serviceName", trSvc)
		if trType == "grpc" {
			q.Set("mode", "gun")
		}
	}
}

func formatSurgeWSHeaders(host string) string {
	return fmt.Sprintf(`Host:"%s"`, host)
}

func renderSubscriptions(endpoints []M, presetArgs ...string) (map[string]string, []M) {
	rulePreset := "balanced"
	if len(presetArgs) > 0 && presetArgs[0] != "" {
		rulePreset = presetArgs[0]
	}
	customRules := ""
	if len(presetArgs) > 1 {
		customRules = presetArgs[1]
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
		for _, k := range []string{"server", "sni", "uuid", "route_label", "method", "user_id", "flow", "reality_public_key", "reality_short_id", "obfs_type", "congestion_control", "udp_relay_mode"} {
			s := str(e[k])
			if strings.ContainsAny(s, ",;[]=\r\n\x00|") {
				fail("SUBSCRIPTION_INVALID", "订阅字段包含不支持的分隔符")
			}
		}
		for _, k := range []string{"password", "server_password", "obfs_password", "transport_service_name"} {
			s := str(e[k])
			if strings.ContainsAny(s, ",;[]\r\n\x00") {
				fail("SUBSCRIPTION_INVALID", "订阅凭据或传输字段包含不支持的分隔符")
			}
		}
		// Allow '=' in transport_path for WebSocket Early Data query strings (e.g. /ws?ed=2048).
		if strings.ContainsAny(str(e["transport_path"]), ",;[]|\r\n\t \x00") {
			fail("SUBSCRIPTION_INVALID", "传输层 Path 包含非法分隔符")
		}
		if strings.ContainsAny(str(e["transport_host"]), ",;[]|=\r\n\t \x00") {
			fail("SUBSCRIPTION_INVALID", "传输层 Host 包含非法分隔符")
		}
		server := str(e["server"])
		port := integer(e["port"])
		sni := str(e["sni"])
		password := str(e["password"])
		uuidStr := str(e["uuid"])
		alpn := stringsOf(e["alpn"])
		tlsEnabled := e["tls"] == nil || boolean(e["tls"])
		flow := str(e["flow"])
		method := str(e["method"])
		serverPassword := str(e["server_password"])
		realityPub := str(e["reality_public_key"])
		realitySID := str(e["reality_short_id"])
		obfsType := str(e["obfs_type"])
		obfsPassword := str(e["obfs_password"])
		serverUpMbps := integer(e["up_mbps"])
		serverDownMbps := integer(e["down_mbps"])
		trType := str(e["transport_type"])
		trPath := str(e["transport_path"])
		trHost := str(e["transport_host"])
		trSvc := str(e["transport_service_name"])
		congestionCtrl := strings.ToLower(strings.TrimSpace(str(e["congestion_control"])))
		zeroRTT := boolean(e["zero_rtt_handshake"])
		udpRelayMode := strings.ToLower(strings.TrimSpace(str(e["udp_relay_mode"])))

		var p M
		var sbOutbound M
		var uri string
		switch protocol {
		case "tuic":
			if len(alpn) == 0 {
				alpn = []string{"h3"}
			}
			for _, a := range alpn {
				if !match(`^[A-Za-z0-9./_-]{1,32}$`, a) {
					fail("SUBSCRIPTION_INVALID", "ALPN 字段无效")
				}
			}
			if congestionCtrl == "" {
				congestionCtrl = "bbr"
			}
			if udpRelayMode == "" {
				udpRelayMode = "native"
			}
			p = M{
				"name":                  name,
				"type":                  "tuic",
				"server":                server,
				"port":                  port,
				"uuid":                  uuidStr,
				"password":              password,
				"alpn":                  alpn,
				"congestion-controller": congestionCtrl,
				"udp-relay-mode":        udpRelayMode,
				"skip-cert-verify":      false,
				"udp":                   true,
			}
			if zeroRTT {
				p["reduce-rtt"] = true
			}
			surgeLine := fmt.Sprintf("%s = tuic-v5, %s, %d, uuid=%s, password=%s", name, server, port, uuidStr, password)
			if sni != "" {
				p["sni"] = sni
				surgeLine += fmt.Sprintf(", sni=%s", sni)
			}
			surgeLine += fmt.Sprintf(", alpn=%s, skip-cert-verify=false", alpn[0])
			surge = append(surge, surgeLine)
			sbOutbound = M{
				"type":               "tuic",
				"tag":                name,
				"server":             server,
				"server_port":        port,
				"uuid":               uuidStr,
				"password":           password,
				"congestion_control": congestionCtrl,
				"udp_relay_mode":     udpRelayMode,
				"tls":                buildSBTLS(sni, alpn),
			}
			if zeroRTT {
				sbOutbound["zero_rtt_handshake"] = true
			}
			tq := url.Values{
				"congestion_control": {congestionCtrl},
				"udp_relay_mode":     {udpRelayMode},
				"alpn":               {strings.Join(alpn, ",")},
			}
			if sni != "" {
				tq.Set("sni", sni)
			}
			uri = fmt.Sprintf("tuic://%s:%s@%s:%d/?%s#%s",
				escapeURIUserinfo(uuidStr), escapeURIUserinfo(password),
				hostForURI(server), port,
				tq.Encode(), url.PathEscape(name))
		case "anytls":
			p = M{"name": name, "type": "anytls", "server": server, "port": port, "password": password, "client-fingerprint": "chrome", "skip-cert-verify": false, "udp": true}
			if len(alpn) > 0 {
				p["alpn"] = alpn
			}
			surgeLine := fmt.Sprintf("%s = anytls, %s, %d, password=%s", name, server, port, password)
			if sni != "" {
				p["sni"] = sni
				surgeLine += fmt.Sprintf(", sni=%s", sni)
			}
			if len(alpn) > 0 {
				surgeLine += fmt.Sprintf(", alpn=%s", alpn[0])
			}
			surgeLine += ", skip-cert-verify=false"
			surge = append(surge, surgeLine)
			sbOutbound = M{
				"type": "anytls", "tag": name, "server": server, "server_port": port,
				"password": password, "tls": buildSBTLS(sni, alpn),
			}
			aq := url.Values{}
			if sni != "" {
				aq.Set("sni", sni)
			}
			if len(alpn) > 0 {
				aq.Set("alpn", strings.Join(alpn, ","))
			}
			if rawQ := aq.Encode(); rawQ != "" {
				uri = fmt.Sprintf("anytls://%s@%s:%d/?%s#%s",
					escapeURIUserinfo(password), hostForURI(server), port, rawQ, url.PathEscape(name))
			} else {
				uri = fmt.Sprintf("anytls://%s@%s:%d#%s",
					escapeURIUserinfo(password), hostForURI(server), port, url.PathEscape(name))
			}
		case "vless":
			effectiveFlow := flow
			if trType != "" && trType != "tcp" {
				effectiveFlow = ""
			}
			p = M{"name": name, "type": "vless", "server": server, "port": port, "uuid": uuidStr, "udp": true, "packet-encoding": "xudp"}
			if trType == "" || trType == "tcp" {
				p["network"] = "tcp"
			}
			if effectiveFlow != "" {
				p["flow"] = effectiveFlow
			}
			sbOutbound = M{"type": "vless", "tag": name, "server": server, "server_port": port, "uuid": uuidStr}
			if effectiveFlow != "" {
				sbOutbound["flow"] = effectiveFlow
			}
			q := url.Values{"encryption": {"none"}}
			if effectiveFlow != "" {
				q.Set("flow", effectiveFlow)
			}
			if realityPub != "" {
				p["tls"] = true
				p["client-fingerprint"] = "chrome"
				if sni != "" {
					p["servername"] = sni
					q.Set("sni", sni)
				}
				ro := M{"public-key": realityPub}
				if realitySID != "" {
					ro["short-id"] = realitySID
					q.Set("sid", realitySID)
				}
				p["reality-opts"] = ro
				sbReality := M{"enabled": true, "public_key": realityPub}
				if realitySID != "" {
					sbReality["short_id"] = realitySID
				}
				sbTLS := M{
					"enabled": true,
					"utls":    M{"enabled": true, "fingerprint": "chrome"},
					"reality": sbReality,
				}
				if sni != "" {
					sbTLS["server_name"] = sni
				}
				sbOutbound["tls"] = sbTLS
				q.Set("security", "reality")
				q.Set("pbk", realityPub)
				q.Set("fp", "chrome")
			} else if tlsEnabled {
				p["tls"] = true
				p["client-fingerprint"] = "chrome"
				p["skip-cert-verify"] = false
				if sni != "" {
					p["servername"] = sni
					q.Set("sni", sni)
				}
				if len(alpn) > 0 {
					p["alpn"] = alpn
					q.Set("alpn", strings.Join(alpn, ","))
				}
				sbOutbound["tls"] = buildSBTLSWithUTLS(sni, alpn)
				q.Set("security", "tls")
				q.Set("fp", "chrome")
			} else {
				q.Set("security", "none")
			}
			applyMihomoTransport(p, trType, trPath, trHost, trSvc, tlsEnabled || realityPub != "")
			if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
				sbOutbound["transport"] = sbTr
			}
			appendTransportParams(q, trType, trPath, trHost, trSvc, tlsEnabled || realityPub != "")
			uri = fmt.Sprintf("vless://%s@%s:%d/?%s#%s", escapeURIUserinfo(uuidStr), hostForURI(server), port, q.Encode(), url.PathEscape(name))
		case "vmess":
			p = M{"name": name, "type": "vmess", "server": server, "port": port, "uuid": uuidStr, "alterId": 0, "cipher": "auto", "udp": true}
			sbOutbound = M{"type": "vmess", "tag": name, "server": server, "server_port": port, "uuid": uuidStr, "security": "auto", "alter_id": 0}
			surgeLine := fmt.Sprintf("%s = vmess, %s, %d, username=%s, encrypt-method=auto, vmess-aead=true", name, server, port, uuidStr)
			if tlsEnabled {
				p["tls"] = true
				p["client-fingerprint"] = "chrome"
				p["skip-cert-verify"] = false
				if sni != "" {
					p["servername"] = sni
					surgeLine += fmt.Sprintf(", tls=true, sni=%s, skip-cert-verify=false", sni)
				} else {
					surgeLine += ", tls=true, skip-cert-verify=false"
				}
				if len(alpn) > 0 {
					p["alpn"] = alpn
				}
				sbOutbound["tls"] = buildSBTLS(sni, alpn)
			}
			applyMihomoTransport(p, trType, trPath, trHost, trSvc, tlsEnabled)
			if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
				sbOutbound["transport"] = sbTr
			}
			if trType == "" || trType == "tcp" || trType == "ws" {
				if trType == "ws" {
					wsPath := trPath
					if wsPath == "" {
						wsPath = "/"
					}
					surgeLine += fmt.Sprintf(", ws=true, ws-path=%s", wsPath)
					if trHost != "" {
						surgeLine += fmt.Sprintf(", ws-headers=%s", formatSurgeWSHeaders(trHost))
					}
				}
				surge = append(surge, surgeLine)
			}
			vmessNet := trType
			vmessHeaderType := "none"
			switch vmessNet {
			case "":
				vmessNet = "tcp"
			case "http":
				if tlsEnabled {
					vmessNet = "h2"
				} else {
					vmessNet = "tcp"
					vmessHeaderType = "http"
				}
			}
			vmessHost, vmessPath := trHost, trPath
			if vmessNet == "grpc" {
				vmessPath = trSvc
			}
			tlsFlag := ""
			vmObj := M{
				"v":    "2",
				"ps":   name,
				"add":  server,
				"port": strconv.FormatInt(port, 10),
				"id":   uuidStr,
				"aid":  "0",
				"scy":  "auto",
				"net":  vmessNet,
				"type": vmessHeaderType,
				"host": vmessHost,
				"path": vmessPath,
				"tls":  tlsFlag,
				"sni":  sni,
			}
			if tlsEnabled {
				vmObj["tls"] = "tls"
				vmObj["fp"] = "chrome"
				if len(alpn) > 0 {
					vmObj["alpn"] = strings.Join(alpn, ",")
				}
			}
			vmJSON := canonical(vmObj)
			uri = "vmess://" + base64.StdEncoding.EncodeToString(vmJSON)
		case "trojan":
			p = M{"name": name, "type": "trojan", "server": server, "port": port, "password": password, "udp": true}
			sbOutbound = M{"type": "trojan", "tag": name, "server": server, "server_port": port, "password": password}
			q := url.Values{}
			if realityPub != "" {
				p["client-fingerprint"] = "chrome"
				if sni != "" {
					p["sni"] = sni
					q.Set("sni", sni)
				}
				ro := M{"public-key": realityPub}
				if realitySID != "" {
					ro["short-id"] = realitySID
					q.Set("sid", realitySID)
				}
				p["reality-opts"] = ro
				sbReality := M{"enabled": true, "public_key": realityPub}
				if realitySID != "" {
					sbReality["short_id"] = realitySID
				}
				sbTLS := M{
					"enabled": true,
					"utls":    M{"enabled": true, "fingerprint": "chrome"},
					"reality": sbReality,
				}
				if sni != "" {
					sbTLS["server_name"] = sni
				}
				sbOutbound["tls"] = sbTLS
				q.Set("security", "reality")
				q.Set("pbk", realityPub)
				q.Set("fp", "chrome")
			} else if tlsEnabled || sni != "" {
				p["client-fingerprint"] = "chrome"
				p["skip-cert-verify"] = false
				if sni != "" {
					p["sni"] = sni
					q.Set("sni", sni)
				}
				if len(alpn) > 0 {
					p["alpn"] = alpn
					q.Set("alpn", strings.Join(alpn, ","))
				}
				sbOutbound["tls"] = buildSBTLS(sni, alpn)
				q.Set("security", "tls")
			} else {
				q.Set("security", "none")
			}
			applyMihomoTransport(p, trType, trPath, trHost, trSvc, tlsEnabled || realityPub != "")
			if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
				sbOutbound["transport"] = sbTr
			}
			if realityPub == "" && (tlsEnabled || sni != "") && (trType == "" || trType == "tcp" || trType == "ws") {
				surgeLine := fmt.Sprintf("%s = trojan, %s, %d, password=%s", name, server, port, password)
				if sni != "" {
					surgeLine += ", sni=" + sni
				}
				if len(alpn) > 0 {
					surgeLine += ", alpn=" + alpn[0]
				}
				surgeLine += ", skip-cert-verify=false"
				if trType == "ws" {
					wsPath := trPath
					if wsPath == "" {
						wsPath = "/"
					}
					surgeLine += fmt.Sprintf(", ws=true, ws-path=%s", wsPath)
					if trHost != "" {
						surgeLine += fmt.Sprintf(", ws-headers=%s", formatSurgeWSHeaders(trHost))
					}
				}
				surge = append(surge, surgeLine)
			}
			if trType != "" {
				appendTransportParams(q, trType, trPath, trHost, trSvc, tlsEnabled || realityPub != "")
			}
			if rawQ := q.Encode(); rawQ != "" {
				uri = fmt.Sprintf("trojan://%s@%s:%d/?%s#%s", escapeURIUserinfo(password), hostForURI(server), port, rawQ, url.PathEscape(name))
			} else {
				uri = fmt.Sprintf("trojan://%s@%s:%d#%s", escapeURIUserinfo(password), hostForURI(server), port, url.PathEscape(name))
			}
		case "hysteria2":
			// Server inbound up_mbps limits server-to-client download; server down_mbps limits client-to-server upload.
			clientDownMbps := serverUpMbps
			clientUpMbps := serverDownMbps
			p = M{"name": name, "type": "hysteria2", "server": server, "port": port, "password": password, "skip-cert-verify": false, "udp": true}
			if sni != "" {
				p["sni"] = sni
			}
			if len(alpn) > 0 {
				p["alpn"] = alpn
			}
			if clientUpMbps > 0 {
				p["up"] = fmt.Sprintf("%d Mbps", clientUpMbps)
			}
			if clientDownMbps > 0 {
				p["down"] = fmt.Sprintf("%d Mbps", clientDownMbps)
			}
			if obfsType != "" {
				p["obfs"] = obfsType
				if obfsPassword != "" {
					p["obfs-password"] = obfsPassword
				}
			}
			surgeLine := fmt.Sprintf("%s = hysteria2, %s, %d, password=%s", name, server, port, password)
			if sni != "" {
				surgeLine += fmt.Sprintf(", sni=%s", sni)
			}
			if len(alpn) > 0 {
				surgeLine += fmt.Sprintf(", alpn=%s", alpn[0])
			}
			surgeLine += ", skip-cert-verify=false"
			if clientDownMbps > 0 {
				surgeLine += fmt.Sprintf(", download-bandwidth=%d", clientDownMbps)
			}
			if obfsType == "salamander" && obfsPassword != "" {
				// Surge manual specifies salamander-password (not obfs/obfs-password).
				surgeLine += fmt.Sprintf(", salamander-password=%s", obfsPassword)
			}
			surge = append(surge, surgeLine)
			sbOutbound = M{"type": "hysteria2", "tag": name, "server": server, "server_port": port, "password": password, "tls": buildSBTLS(sni, alpn)}
			if clientUpMbps > 0 {
				sbOutbound["up_mbps"] = clientUpMbps
			}
			if clientDownMbps > 0 {
				sbOutbound["down_mbps"] = clientDownMbps
			}
			if obfsType != "" {
				obfsObj := M{"type": obfsType}
				if obfsPassword != "" {
					obfsObj["password"] = obfsPassword
				}
				sbOutbound["obfs"] = obfsObj
			}
			q := url.Values{}
			if sni != "" {
				q.Set("sni", sni)
			}
			if len(alpn) > 0 {
				q.Set("alpn", strings.Join(alpn, ","))
			}
			if obfsType != "" {
				q.Set("obfs", obfsType)
				if obfsPassword != "" {
					q.Set("obfs-password", obfsPassword)
				}
			}
			if rawQ := q.Encode(); rawQ != "" {
				uri = fmt.Sprintf("hysteria2://%s@%s:%d/?%s#%s", escapeURIUserinfo(password), hostForURI(server), port, rawQ, url.PathEscape(name))
			} else {
				uri = fmt.Sprintf("hysteria2://%s@%s:%d#%s", escapeURIUserinfo(password), hostForURI(server), port, url.PathEscape(name))
			}
		case "shadowsocks":
			if method == "" {
				method = "2022-blake3-aes-128-gcm"
			}
			clientPass := password
			if serverPassword != "" {
				clientPass = serverPassword + ":" + password
			}
			p = M{"name": name, "type": "ss", "server": server, "port": port, "cipher": method, "password": clientPass, "udp": true}
			surge = append(surge, fmt.Sprintf("%s = ss, %s, %d, encrypt-method=%s, password=%s, udp-relay=true", name, server, port, method, clientPass))
			sbOutbound = M{"type": "shadowsocks", "tag": name, "server": server, "server_port": port, "method": method, "password": clientPass}
			if strings.HasPrefix(method, "2022-") {
				// SIP022: Shadowsocks-2022 userinfo MUST NOT be base64-encoded; percent-encode
				// the entire password (including the ':' separating server iPSK and user uPSK as %3A).
				uri = fmt.Sprintf("ss://%s:%s@%s:%d#%s", escapeURIUserinfo(method), escapeURIUserinfo(clientPass), hostForURI(server), port, url.PathEscape(name))
			} else {
				userInfoEnc := base64.StdEncoding.EncodeToString([]byte(method + ":" + clientPass))
				uri = fmt.Sprintf("ss://%s@%s:%d#%s", userInfoEnc, hostForURI(server), port, url.PathEscape(name))
			}
		case "naive":
			user := str(e["user_id"])
			if user == "" {
				user = "user"
			}
			p = M{"name": name, "type": "http", "server": server, "port": port, "username": user, "password": password, "tls": true, "skip-cert-verify": false}
			if sni != "" {
				p["sni"] = sni
			}
			sbOutbound = M{
				"type": "http", "tag": name, "server": server, "server_port": port,
				"username": user, "password": password,
				"tls": buildSBTLS(sni, alpn),
			}
			uri = fmt.Sprintf("naive+https://%s:%s@%s:%d#%s", escapeURIUserinfo(user), escapeURIUserinfo(password), hostForURI(server), port, url.PathEscape(name))
		case "shadowtls":
			p = M{"name": name, "type": "ss", "server": server, "port": port, "cipher": "aes-256-gcm", "password": password, "plugin": "shadow-tls", "plugin-opts": M{"host": sni, "password": password, "version": 3}}
			sbOutbound = M{
				"type": "shadowtls", "tag": name, "server": server, "server_port": port,
				"version": 3, "password": password,
				"tls": buildSBTLSWithUTLS(sni, alpn),
			}
			sq := url.Values{"version": {"3"}}
			if sni != "" {
				sq.Set("sni", sni)
			}
			uri = fmt.Sprintf("shadowtls://%s@%s:%d/?%s#%s", escapeURIUserinfo(password), hostForURI(server), port, sq.Encode(), url.PathEscape(name))
		case "socks", "mixed":
			user := str(e["user_id"])
			p = M{"name": name, "type": "socks5", "server": server, "port": port, "udp": true}
			sbOutbound = M{"type": "socks", "tag": name, "server": server, "server_port": port, "version": "5"}
			if e["tls"] != nil && boolean(e["tls"]) {
				p["tls"] = true
				p["skip-cert-verify"] = false
				if sni != "" {
					p["sni"] = sni
				}
			}
			if user != "" && password != "" {
				p["username"] = user
				p["password"] = password
				sbOutbound["username"] = user
				sbOutbound["password"] = password
				surge = append(surge, fmt.Sprintf("%s = socks5, %s, %d, username=%s, password=%s, udp-relay=true", name, server, port, user, password))
				uri = fmt.Sprintf("socks5://%s:%s@%s:%d#%s", escapeURIUserinfo(user), escapeURIUserinfo(password), hostForURI(server), port, url.PathEscape(name))
			} else {
				surge = append(surge, fmt.Sprintf("%s = socks5, %s, %d, udp-relay=true", name, server, port))
				uri = fmt.Sprintf("socks5://%s:%d#%s", hostForURI(server), port, url.PathEscape(name))
			}
		case "http":
			user := str(e["user_id"])
			httpTLS := e["tls"] != nil && boolean(e["tls"])
			p = M{"name": name, "type": "http", "server": server, "port": port}
			sbOutbound = M{"type": "http", "tag": name, "server": server, "server_port": port}
			surgeProto := "http"
			uriScheme := "http"
			if httpTLS {
				p["tls"] = true
				p["skip-cert-verify"] = false
				if sni != "" {
					p["sni"] = sni
				}
				sbOutbound["tls"] = buildSBTLS(sni, alpn)
				surgeProto = "https"
				uriScheme = "https"
			}
			if user != "" && password != "" {
				p["username"] = user
				p["password"] = password
				sbOutbound["username"] = user
				sbOutbound["password"] = password
				surgeLine := fmt.Sprintf("%s = %s, %s, %d, username=%s, password=%s", name, surgeProto, server, port, user, password)
				if httpTLS && sni != "" {
					surgeLine += ", sni=" + sni
				}
				surge = append(surge, surgeLine)
				uri = fmt.Sprintf("%s://%s:%s@%s:%d#%s", uriScheme, escapeURIUserinfo(user), escapeURIUserinfo(password), hostForURI(server), port, url.PathEscape(name))
			} else {
				surgeLine := fmt.Sprintf("%s = %s, %s, %d", name, surgeProto, server, port)
				if httpTLS && sni != "" {
					surgeLine += ", sni=" + sni
				}
				surge = append(surge, surgeLine)
				uri = fmt.Sprintf("%s://%s:%d#%s", uriScheme, hostForURI(server), port, url.PathEscape(name))
			}
		case "hysteria":
			hyUp := serverDownMbps
			if hyUp <= 0 {
				hyUp = 50
			}
			hyDown := serverUpMbps
			if hyDown <= 0 {
				hyDown = 200
			}
			p = M{"name": name, "type": "hysteria", "server": server, "port": port, "auth-str": password, "up": fmt.Sprintf("%d Mbps", hyUp), "down": fmt.Sprintf("%d Mbps", hyDown), "skip-cert-verify": false}
			if sni != "" {
				p["sni"] = sni
			}
			if len(alpn) > 0 {
				p["alpn"] = alpn
			}
			sbOutbound = M{"type": "hysteria", "tag": name, "server": server, "server_port": port, "auth_str": password, "up_mbps": hyUp, "down_mbps": hyDown, "tls": buildSBTLS(sni, alpn)}
			hq := url.Values{
				"auth":     {password},
				"upmbps":   {strconv.FormatInt(hyUp, 10)},
				"downmbps": {strconv.FormatInt(hyDown, 10)},
			}
			if sni != "" {
				hq.Set("peer", sni)
				hq.Set("sni", sni)
			}
			if len(alpn) > 0 {
				hq.Set("alpn", strings.Join(alpn, ","))
			}
			uri = fmt.Sprintf("hysteria://%s:%d/?%s#%s", hostForURI(server), port, hq.Encode(), url.PathEscape(name))
		default:
			fail("SUBSCRIPTION_INVALID", "协议不受支持")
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
		if e["latency_ms"] != nil {
			metaEntry["latency_ms"] = integer(e["latency_ms"])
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
	surgeProfile := buildSurgeFullProfile(surge, rulePreset, customRules)
	proxiesOnly, err := yaml.Marshal(M{"proxies": proxies})
	check(err)
	nodelistYAML := string(proxiesOnly)
	clashYAML := buildClashFullProfile(proxies, rulePreset, customRules)
	sbJSON := string(canonical(M{"outbounds": sbOutbounds}))
	sbProfileJSON := buildSingBoxFullProfile(sbOutbounds, rulePreset, customRules)
	v2rayTxt := base64.StdEncoding.EncodeToString([]byte(strings.Join(uris, "\n")))
	metaIndex := buildSubscriptionMetaIndex(metaEntries)
	return map[string]string{
		"surge.conf":                 surgeList,
		"surge-profile.conf":         surgeProfile,
		"mihomo.yaml":                nodelistYAML,
		"clash.yaml":                 clashYAML,
		"proxies.yaml":               nodelistYAML,
		"sing-box.json":              sbJSON,
		"sing-box-profile.json":      sbProfileJSON,
		"v2ray.txt":                  v2rayTxt,
		internalSubscriptionMetaFile: metaIndex,
	}, entries
}
