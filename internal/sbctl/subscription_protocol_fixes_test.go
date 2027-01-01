package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestSubscriptionProtocolFixesMatrix(t *testing.T) {
	t.Parallel()

	// 1. Verify populateEndpointFromInbound extracts TUIC / Hysteria1 params and strips non-TCP VLESS flow.
	tuicEp := Endpoint{InboundID: "inb_tuic", Tag: "tuic-in", Protocol: "tuic"}
	populateEndpointFromInbound(&tuicEp, M{
		"type":               "tuic",
		"tag":                "tuic-in",
		"listen_port":        4443,
		"congestion_control": "bbr",
		"zero_rtt_handshake": true,
		"udp_relay_mode":     "quic",
		"tls":                M{"enabled": true, "server_name": "tuic.example.test", "alpn": []any{"h3"}},
	}, true)
	if tuicEp.CongestionControl != "bbr" || !tuicEp.ZeroRTTHandshake || tuicEp.UDPRelayMode != "quic" {
		t.Fatalf("unexpected TUIC endpoint extraction: %+v", tuicEp)
	}

	vlessWsEp := Endpoint{InboundID: "inb_vless_ws", Tag: "vless-ws", Protocol: "vless", Flow: "xtls-rprx-vision"}
	populateEndpointFromInbound(&vlessWsEp, M{
		"type":        "vless",
		"tag":         "vless-ws",
		"listen_port": 443,
		"users":       []any{M{"name": "u1", "uuid": "11111111-2222-4333-8444-555555555555", "flow": "xtls-rprx-vision"}},
		"transport":   M{"type": "ws", "path": "/ws?ed=2048", "headers": M{"Host": "cdn.example.test"}},
		"tls":         M{"enabled": true, "server_name": "vless.example.test", "alpn": []any{"h2", "http/1.1"}},
	}, true)
	if vlessWsEp.Flow != "" {
		t.Fatalf("expected non-TCP VLESS flow to be stripped, got %q", vlessWsEp.Flow)
	}

	hy1Ep := Endpoint{InboundID: "inb_hy1", Tag: "hy1-in", Protocol: "hysteria"}
	populateEndpointFromInbound(&hy1Ep, M{
		"type":        "hysteria",
		"tag":         "hy1-in",
		"listen_port": 5443,
		"up_mbps":     200,
		"down_mbps":   500,
		"obfs":        "hy1-obfs",
		"tls":         M{"enabled": true, "server_name": "hy1.example.test", "alpn": []any{"h3"}},
	}, true)
	if hy1Ep.UpMbps != 200 || hy1Ep.DownMbps != 500 || hy1Ep.ObfsPassword != "hy1-obfs" {
		t.Fatalf("unexpected Hysteria1 extraction: %+v", hy1Ep)
	}

	// 2. Verify expandSubscriptionEndpoints preserves TLS SNI before applying relay server_override.
	expanded := expandSubscriptionEndpoints(
		M{"node_id": "node_hk", "inbound_id": "inb_1", "protocol": "anytls", "server": "origin.example.test", "port": int64(443), "tls": true},
		M{"public_host": "origin.example.test", "subscription_address_mode": "dual_stack"},
		M{"server_override": "relay.example.net", "port_override": int64(8443), "route_label": "HK Relay"},
	)
	if len(expanded) != 1 || str(expanded[0]["server"]) != "relay.example.net" || str(expanded[0]["sni"]) != "origin.example.test" {
		t.Fatalf("expected relay server_override to preserve TLS SNI, got %#v", expanded)
	}

	// 3. Render comprehensive protocol matrix with custom GEOIP rule to exercise every client fix.
	ssServerKey := "AAA+BBB/CCC1234567890A=="
	ssUserKey := "DDD+EEE/FFF1234567890B=="
	eps := []M{
		{
			"node_id": "node_hk", "node_name": "香港节点", "region": "hk", "inbound_id": "inb_hy2",
			"protocol": "hysteria2", "server": "hk.example.test", "port": int64(4433), "sni": "hk.example.test",
			"alpn": []string{"h3"}, "password": "hy2 pass+1", "obfs_type": "salamander", "obfs_password": "salam-secret",
			"up_mbps": int64(100), "down_mbps": int64(500), "naming_mode": "node_name",
		},
		{
			"node_id": "node_hk", "node_name": "香港节点", "region": "hk", "inbound_id": "inb_ss2022",
			"protocol": "shadowsocks", "server": "hk.example.test", "port": int64(8388),
			"method": "2022-blake3-aes-128-gcm", "server_password": ssServerKey, "password": ssUserKey,
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_hk", "node_name": "香港节点", "region": "hk", "inbound_id": "inb_ss_legacy",
			"protocol": "shadowsocks", "server": "hk.example.test", "port": int64(8389),
			"method": "aes-256-gcm", "password": "legacy-pass+value",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_sg", "node_name": "新加坡节点", "region": "sg", "inbound_id": "inb_tuic",
			"protocol": "tuic", "server": "sg.example.test", "port": int64(4443), "sni": "sg.example.test",
			"alpn": []string{"h3"}, "uuid": "11111111-2222-4333-8444-555555555555", "password": "tuic-pass",
			"congestion_control": "bbr", "zero_rtt_handshake": true, "udp_relay_mode": "quic",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_sg", "node_name": "新加坡节点", "region": "sg", "inbound_id": "inb_vless_ws",
			"protocol": "vless", "server": "sg.example.test", "port": int64(443), "sni": "sg.example.test",
			"tls": true, "alpn": []string{"h2", "http/1.1"}, "uuid": "22222222-2222-4333-8444-555555555555",
			"flow": "xtls-rprx-vision", "transport_type": "ws", "transport_path": "/ws?ed=2048", "transport_host": "cdn.sg.test",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_jp", "node_name": "日本节点", "region": "jp", "inbound_id": "inb_trojan_reality",
			"protocol": "trojan", "server": "jp.example.test", "port": int64(443), "sni": "www.microsoft.com",
			"tls": true, "password": "trojan-reality-pass", "reality_public_key": "pubKeyTrojan1234567890", "reality_short_id": "ab12cd34",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_jp", "node_name": "日本节点", "region": "jp", "inbound_id": "inb_trojan_http_plain",
			"protocol": "trojan", "server": "jp.example.test", "port": int64(8080), "tls": false,
			"password": "trojan-plain-pass", "transport_type": "http", "transport_path": "/plain", "transport_host": "plain.jp.test",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_us", "node_name": "美国节点", "region": "us", "inbound_id": "inb_vmess_h2",
			"protocol": "vmess", "server": "us.example.test", "port": int64(443), "sni": "us.example.test",
			"tls": true, "alpn": []string{"h2"}, "uuid": "33333333-2222-4333-8444-555555555555",
			"transport_type": "http", "transport_path": "/h2", "transport_host": "h2.us.test",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_us", "node_name": "美国节点", "region": "us", "inbound_id": "inb_vmess_ws",
			"protocol": "vmess", "server": "us.example.test", "port": int64(8444), "sni": "us.example.test",
			"tls": true, "uuid": "33333333-2222-4333-8444-555555555556",
			"transport_type": "ws", "transport_path": "/vmess", "transport_host": "ws.us.test",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_us", "node_name": "美国节点", "region": "us", "inbound_id": "inb_anytls",
			"protocol": "anytls", "server": "us.example.test", "port": int64(5443), "sni": "us.example.test",
			"alpn": []string{"h2"}, "password": "anytls-pass", "naming_mode": "node_name",
		},
		{
			"node_id": "node_us", "node_name": "美国节点", "region": "us", "inbound_id": "inb_naive",
			"protocol": "naive", "server": "us.example.test", "port": int64(8443), "sni": "us.example.test",
			"user_id": "usr_naive", "password": "naive-pass", "naming_mode": "node_name",
		},
		{
			"node_id": "node_us", "node_name": "美国节点", "region": "us", "inbound_id": "inb_stls",
			"protocol": "shadowtls", "server": "us.example.test", "port": int64(9443), "sni": "www.apple.com",
			"password": "stls-pass", "naming_mode": "node_name",
		},
	}

	files, _ := renderSubscriptions(eps, "balanced", "GEOIP,JP,DIRECT\nDOMAIN-SUFFIX,openai.com,PROXY")

	// Validate Surge nodelist & Surge full profile.
	surgeConf := files["surge.conf"]
	if strings.Contains(surgeConf, "obfs=salamander") || strings.Contains(surgeConf, "obfs-password=") {
		t.Fatalf("Surge must use salamander-password instead of obfs=salamander/obfs-password:\n%s", surgeConf)
	}
	for _, want := range []string{
		"salamander-password=salam-secret",
		"download-bandwidth=100",
		"alpn=h3",
		"encrypt-method=auto",
		"alpn=h2",
	} {
		if !strings.Contains(surgeConf, want) {
			t.Fatalf("surge.conf missing %q:\n%s", want, surgeConf)
		}
	}
	surgeProfile := files["surge-profile.conf"]
	for _, sec := range []string{"[General]", "[Proxy]", "[Proxy Group]", "[Rule]", "GEOIP,JP,🎯 全球直连,no-resolve", "DOMAIN-SUFFIX,openai.com,🚀 节点选择"} {
		if !strings.Contains(surgeProfile, sec) {
			t.Fatalf("surge-profile.conf missing %q:\n%s", sec, surgeProfile)
		}
	}
	if !validateSubscriptionSyntax("surge-profile.conf", []byte(surgeProfile)) {
		t.Fatalf("surge-profile.conf failed syntax validation")
	}
	if validateSubscriptionSyntax("surge.conf", []byte("# No Surge-compatible nodes available\n")) {
		t.Fatalf("comment-only surge.conf must not pass validateSubscriptionSyntax")
	}
	redactedSurge := string(redactSubscriptionContent("surge-profile.conf", []byte(surgeProfile)))
	if strings.Contains(redactedSurge, "salam-secret") {
		t.Fatalf("redactSubscriptionContent did not redact salamander-password:\n%s", redactedSurge)
	}

	// Validate Clash / Mihomo profile & per-protocol fields.
	var clashDoc M
	check(yaml.Unmarshal([]byte(files["clash.yaml"]), &clashDoc))
	dnsDoc := mapping(clashDoc["dns"])
	if len(array(dnsDoc["proxy-server-nameserver"])) == 0 || len(array(dnsDoc["direct-nameserver"])) == 0 {
		t.Fatalf("clash.yaml dns missing proxy-server-nameserver or direct-nameserver: %#v", dnsDoc)
	}
	proxyByType := map[string][]M{}
	for _, raw := range array(clashDoc["proxies"]) {
		pm := mapping(raw)
		proxyByType[str(pm["type"])] = append(proxyByType[str(pm["type"])], pm)
	}
	hy2 := proxyByType["hysteria2"][0]
	if str(hy2["down"]) != "100 Mbps" || str(hy2["up"]) != "500 Mbps" {
		t.Fatalf("expected reversed client bandwidth on Mihomo hysteria2, got up=%v down=%v", hy2["up"], hy2["down"])
	}
	tuic := proxyByType["tuic"][0]
	if str(tuic["congestion-controller"]) != "bbr" || !boolean(tuic["reduce-rtt"]) || str(tuic["udp-relay-mode"]) != "quic" {
		t.Fatalf("unexpected Mihomo tuic config: %#v", tuic)
	}
	vless := proxyByType["vless"][0]
	if str(vless["flow"]) != "" || str(vless["client-fingerprint"]) != "chrome" {
		t.Fatalf("expected VLESS WS flow stripped and client-fingerprint=chrome, got %#v", vless)
	}
	anytls := proxyByType["anytls"][0]
	if str(anytls["client-fingerprint"]) != "chrome" {
		t.Fatalf("expected AnyTLS client-fingerprint=chrome, got %#v", anytls)
	}
	foundTrojanReality, foundTrojanPlainHTTP := false, false
	for _, tr := range proxyByType["trojan"] {
		if ro := mapping(tr["reality-opts"]); str(ro["public-key"]) == "pubKeyTrojan1234567890" {
			foundTrojanReality = true
			if str(tr["client-fingerprint"]) != "chrome" {
				t.Fatalf("expected Trojan Reality client-fingerprint=chrome: %#v", tr)
			}
		}
		if str(tr["network"]) == "http" {
			foundTrojanPlainHTTP = true
			if len(array(mapping(tr["http-opts"])["path"])) == 0 {
				t.Fatalf("expected Mihomo non-TLS http transport to emit http-opts.path array: %#v", tr)
			}
		}
	}
	if !foundTrojanReality || !foundTrojanPlainHTTP {
		t.Fatalf("missing trojan reality=%v or plain http=%v", foundTrojanReality, foundTrojanPlainHTTP)
	}
	for _, ss := range proxyByType["ss"] {
		if str(ss["plugin"]) == "shadow-tls" && str(ss["cipher"]) == "2022-blake3-aes-128-gcm" {
			t.Fatalf("ShadowTLS Mihomo fallback must not emit invalid 2022 cipher: %#v", ss)
		}
	}

	// Validate sing-box 1.12+ full profile.
	var sbDoc M
	check(json.Unmarshal([]byte(files["sing-box-profile.json"]), &sbDoc))
	sbRoute := mapping(sbDoc["route"])
	if str(sbRoute["default_domain_resolver"]) != "local" {
		t.Fatalf("sing-box-profile.json missing route.default_domain_resolver=local: %#v", sbRoute)
	}
	sbJSON := files["sing-box-profile.json"]
	if strings.Contains(sbJSON, `".cn"`) || strings.Contains(sbJSON, `".local"`) {
		t.Fatalf("sing-box domain_suffix must not have leading dot:\n%s", sbJSON)
	}
	if !strings.Contains(sbJSON, `"geoip-jp"`) {
		t.Fatalf("expected sing-box 1.12+ rule_set geoip-jp for custom GEOIP,JP rule:\n%s", sbJSON)
	}

	// Validate v2ray.txt URIs + SIP022 percent-encoding + outbound_parser roundtrip.
	rawV2, err := base64.StdEncoding.DecodeString(strings.TrimSpace(files["v2ray.txt"]))
	check(err)
	uriLines := strings.Split(strings.TrimSpace(string(rawV2)), "\n")
	foundSS2022, foundVMess, foundNaive, foundTrojanRealityURI, foundHy2Space := false, false, false, false, false
	for _, line := range uriLines {
		if _, parseErr := url.Parse(line); parseErr != nil {
			t.Fatalf("URI failed url.Parse: %q (%v)", line, parseErr)
		}
		switch {
		case strings.HasPrefix(line, "ss://2022-blake3-aes-128-gcm:"):
			foundSS2022 = true
			if !strings.Contains(line, "%3A") || !strings.Contains(line, "%2B") {
				t.Fatalf("SIP022 URI must percent-encode iPSK:uPSK separator colon and '+': %s", line)
			}
			parsed := ParseMultiFormatOutbounds(line)
			if len(parsed.Items) != 1 || str(parsed.Items[0].Outbound["password"]) != ssServerKey+":"+ssUserKey {
				t.Fatalf("SIP022 roundtrip failed: got %#v (skipped=%#v)", parsed.Items, parsed.Skipped)
			}
		case strings.HasPrefix(line, "vmess://"):
			b64 := strings.TrimPrefix(line, "vmess://")
			payload, decErr := base64.StdEncoding.DecodeString(b64)
			check(decErr)
			var vm M
			check(json.Unmarshal(payload, &vm))
			if _, ok := vm["port"].(string); !ok {
				t.Fatalf("vmess JSON port should be string, got %T (%v)", vm["port"], vm["port"])
			}
			if str(vm["net"]) == "h2" {
				foundVMess = true
				if str(vm["fp"]) != "chrome" || str(vm["alpn"]) != "h2" {
					t.Fatalf("unexpected vmess h2 JSON fields: %#v", vm)
				}
			}
		case strings.HasPrefix(line, "naive+https://"):
			foundNaive = true
		case strings.HasPrefix(line, "trojan://") && strings.Contains(line, "security=reality"):
			foundTrojanRealityURI = true
			if !strings.Contains(line, "pbk=pubKeyTrojan1234567890") || !strings.Contains(line, "fp=chrome") {
				t.Fatalf("Trojan Reality URI missing pbk/fp: %s", line)
			}
		case strings.HasPrefix(line, "hysteria2://"):
			foundHy2Space = true
			if !strings.Contains(line, "hy2%20pass%2B1@") {
				t.Fatalf("RFC3986 userinfo escaping expected %%20 and %%2B, got: %s", line)
			}
		}
	}
	if !foundSS2022 || !foundVMess || !foundNaive || !foundTrojanRealityURI || !foundHy2Space {
		t.Fatalf("missing expected URI checks: ss2022=%v vmess=%v naive=%v trojanReality=%v hy2=%v\n%s",
			foundSS2022, foundVMess, foundNaive, foundTrojanRealityURI, foundHy2Space, string(rawV2))
	}

	// 4. Verify UA negotiation returns runnable profiles for Clash/sing-box and nodelist for Surge.
	uaCases := []struct {
		ua   string
		want string
	}{
		{"Clash-Verge/2.2.0", "clash.yaml"},
		{"mihomo/1.19.0", "clash.yaml"},
		{"sing-box 1.12.0", "sing-box-profile.json"},
		{"SFA/1.12.0", "sing-box-profile.json"},
		{"Surge/5.0", "surge.conf"},
		{"Shadowrocket/2.2", "v2ray.txt"},
		{"curl/8.0", "clash.yaml"},
	}
	for _, tc := range uaCases {
		req := httptest.NewRequest("GET", "/s/tok", nil)
		req.Header.Set("User-Agent", tc.ua)
		if got := negotiateSubscriptionFile(req); got != tc.want {
			t.Fatalf("negotiateSubscriptionFile(%q) = %q, want %q", tc.ua, got, tc.want)
		}
	}

	// 5. Verify Shadowrocket portal deep link uses URL-Safe Base64 and Surge deep link targets surge-profile.conf.
	portalHTML := string(renderSubscriptionPortalHTML(
		httptest.NewRequest("GET", "https://sub.example.test/s/tok/portal", nil),
		strings.Repeat("b", 48),
		M{"portal": M{"name": "Tester"}},
		[]M{{"name": "HK", "region": "hk", "protocol": "anytls"}},
	))
	if !strings.Contains(portalHTML, "surge:///install-config?url=") || !strings.Contains(portalHTML, "surge-profile.conf") {
		t.Fatalf("expected Surge one-click install link to target surge-profile.conf")
	}
	if !strings.Contains(portalHTML, "shadowrocket://add/sub://") {
		t.Fatalf("expected Shadowrocket deep link in portal HTML")
	}

	// 6. Verify outbound_parser handles Clash httpupgrade and array http-opts.
	clashImport := `
proxies:
  - name: ws-upgrade
    type: vless
    server: up.example.test
    port: 443
    uuid: 11111111-2222-4333-8444-555555555555
    tls: true
    network: ws
    ws-opts:
      path: /up
      v2ray-http-upgrade: true
      headers:
        Host: up.example.test
`
	parsedClash := ParseMultiFormatOutbounds(clashImport)
	if len(parsedClash.Items) != 1 || str(mapping(parsedClash.Items[0].Outbound["transport"])["type"]) != "httpupgrade" {
		t.Fatalf("expected Clash v2ray-http-upgrade to parse as httpupgrade, got %#v", parsedClash)
	}
}
