package sbctl

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"sbctl/contracts"
)

func TestFullProfilesAllProtocolsAndSubSubscriptionFiltering(t *testing.T) {
	t.Parallel()
	endpoints := []M{
		{
			"node_id": "node_hk", "node_name": "香港 01", "region": "hk", "inbound_id": "inb_anytls",
			"tag": "anytls-in", "protocol": "anytls", "server": "hk.example.invalid", "port": 5443,
			"sni": "hk.example.invalid", "password": "secret-anytls-password-1234", "alpn": []string{"h2"},
			"address_family": "ipv4", "naming_mode": "node_name",
		},
		{
			"node_id": "node_hk", "node_name": "香港 01", "region": "hk", "inbound_id": "inb_tuic",
			"tag": "tuic-in", "protocol": "tuic", "server": "2001:db8::1", "port": 4443,
			"sni": "hk.example.invalid", "uuid": "11111111-2222-3333-4444-555555555555", "password": "secret-tuic-password-1234",
			"alpn": []string{"h3"}, "address_family": "ipv6", "naming_mode": "node_name",
		},
		{
			"node_id": "node_sg", "node_name": "新加坡 01", "region": "sg", "inbound_id": "inb_vless",
			"tag": "vless-in", "protocol": "vless", "server": "sg.example.invalid", "port": 443,
			"sni": "www.microsoft.com", "uuid": "22222222-3333-4444-5555-666666666666", "flow": "xtls-rprx-vision",
			"reality_public_key": "reality-pub-key-demo", "reality_short_id": "a1b2c3d4",
			"address_family": "", "naming_mode": "node_name",
		},
		{
			"node_id": "node_sg", "node_name": "新加坡 01", "region": "sg", "inbound_id": "inb_vmess",
			"tag": "vmess-in", "protocol": "vmess", "server": "sg.example.invalid", "port": 10443,
			"sni": "sg.example.invalid", "uuid": "33333333-4444-5555-6666-777777777777",
			"transport_type": "ws", "transport_path": "/ws", "transport_host": "sg.example.invalid",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_jp", "node_name": "日本 01", "region": "jp", "inbound_id": "inb_trojan",
			"tag": "trojan-in", "protocol": "trojan", "server": "jp.example.invalid", "port": 9443,
			"sni": "jp.example.invalid", "password": "secret-trojan-password-1234", "naming_mode": "node_name",
		},
		{
			"node_id": "node_jp", "node_name": "日本 01", "region": "jp", "inbound_id": "inb_hy2",
			"tag": "hy2-in", "protocol": "hysteria2", "server": "jp.example.invalid", "port": 8443,
			"sni": "jp.example.invalid", "password": "secret-hy2-password-1234", "up_mbps": 100, "down_mbps": 200,
			"obfs_type": "salamander", "obfs_password": "obfs-secret-1234", "naming_mode": "node_name",
		},
		{
			"node_id": "node_us", "node_name": "美国 01", "region": "us", "inbound_id": "inb_ss",
			"tag": "ss-in", "protocol": "shadowsocks", "server": "us.example.invalid", "port": 8388,
			"method": "2022-blake3-aes-128-gcm", "server_password": "c2VydmVyS2V5MTIzNDU2Nzg=", "password": "dXNlcktleTEyMzQ1Njc4OTA=",
			"naming_mode": "node_name",
		},
	}

	for _, preset := range []string{"balanced", "global", "minimal"} {
		files, entries := renderSubscriptions(endpoints, preset)
		if len(entries) != 7 {
			t.Fatalf("preset=%s: expected 7 entries, got %d", preset, len(entries))
		}
		for _, fname := range subscriptionFiles {
			if files[fname] == "" {
				t.Fatalf("preset=%s: missing file %s", preset, fname)
			}
			if !validateSubscriptionSyntax(fname, []byte(files[fname])) {
				t.Fatalf("preset=%s: invalid syntax in %s", preset, fname)
			}
		}
		if files[internalSubscriptionMetaFile] == "" {
			t.Fatalf("preset=%s: missing internal meta index", preset)
		}

		// Verify clash.yaml structure and every proxy-group reference resolves cleanly.
		var clashDoc M
		if err := yaml.Unmarshal([]byte(files["clash.yaml"]), &clashDoc); err != nil {
			t.Fatalf("clash.yaml unmarshal failed: %v", err)
		}
		proxyNames := map[string]bool{}
		for _, item := range array(clashDoc["proxies"]) {
			proxyNames[str(mapping(item)["name"])] = true
		}
		if len(proxyNames) != 7 {
			t.Fatalf("expected 7 proxies in clash.yaml, got %d", len(proxyNames))
		}
		groupNames := map[string]bool{"DIRECT": true, "REJECT": true}
		for _, item := range array(clashDoc["proxy-groups"]) {
			groupNames[str(mapping(item)["name"])] = true
		}
		for _, item := range array(clashDoc["proxy-groups"]) {
			grp := mapping(item)
			for _, ref := range stringsOf(grp["proxies"]) {
				if !proxyNames[ref] && !groupNames[ref] {
					t.Fatalf("preset=%s: clash.yaml group %s references unknown proxy %q", preset, grp["name"], ref)
				}
			}
		}

		// Verify sing-box-profile.json structure and tag resolution.
		var sbDoc M
		if err := json.Unmarshal([]byte(files["sing-box-profile.json"]), &sbDoc); err != nil {
			t.Fatalf("sing-box-profile.json unmarshal failed: %v", err)
		}
		obTags := map[string]bool{}
		for _, item := range array(sbDoc["outbounds"]) {
			obTags[str(mapping(item)["tag"])] = true
		}
		for _, item := range array(sbDoc["outbounds"]) {
			ob := mapping(item)
			if ob["type"] == "selector" || ob["type"] == "urltest" {
				for _, ref := range stringsOf(ob["outbounds"]) {
					if !obTags[ref] {
						t.Fatalf("preset=%s: sing-box-profile group %s references unknown tag %q", preset, ob["tag"], ref)
					}
				}
			}
		}

		// Verify v2ray.txt decodes to 7 parseable URIs.
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(files["v2ray.txt"]))
		if err != nil {
			t.Fatalf("v2ray.txt base64 decode failed: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
		if len(lines) != 7 {
			t.Fatalf("expected 7 URIs in v2ray.txt, got %d", len(lines))
		}
		for _, line := range lines {
			if _, err := url.Parse(line); err != nil {
				t.Fatalf("invalid URI in v2ray.txt: %q (%v)", line, err)
			}
		}
	}

	// Test public store stateless query filtering + _meta.json isolation.
	pubDir := t.TempDir()
	t.Cleanup(publicAccessWriter.flushOnce)
	store := PublicStore{Root: pubDir}
	tok := strings.Repeat("a", 48)
	files, _ := renderSubscriptions(endpoints, "balanced")
	store.Publish(hash([]byte(tok)), 1, files)

	pubHandler := PublicAPIWithOptions(store, nil)

	// _meta.json must NEVER be downloadable externally.
	metaReq := httptest.NewRequest("GET", "/s/"+tok+"/_meta.json", nil)
	metaRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(metaRec, metaReq)
	if metaRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for internal _meta.json, got %d", metaRec.Code)
	}

	// Filter clash.yaml to region=hk&protocol=anytls -> exactly 1 proxy and valid YAML.
	filtReq := httptest.NewRequest("GET", "/s/"+tok+"/clash.yaml?region=hk&protocol=anytls", nil)
	filtRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(filtRec, filtReq)
	if filtRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for filtered clash.yaml, got %d (%s)", filtRec.Code, filtRec.Body.String())
	}
	var filteredClash M
	if err := yaml.Unmarshal(filtRec.Body.Bytes(), &filteredClash); err != nil {
		t.Fatalf("filtered clash.yaml invalid yaml: %v", err)
	}
	if len(array(filteredClash["proxies"])) != 1 {
		t.Fatalf("expected 1 filtered proxy in clash.yaml, got %d", len(array(filteredClash["proxies"])))
	}

	// Filter sing-box-profile.json to region=sg -> 2 proxies (vless + vmess).
	sbReq := httptest.NewRequest("GET", "/s/"+tok+"/sing-box-profile.json?region=sg", nil)
	sbRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(sbRec, sbReq)
	if sbRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for filtered sing-box-profile.json, got %d", sbRec.Code)
	}
	if !validateSubscriptionSyntax("sing-box-profile.json", sbRec.Body.Bytes()) {
		t.Fatal("filtered sing-box-profile.json failed syntax validation")
	}

	// Unmatched filter returns 404.
	missReq := httptest.NewRequest("GET", "/s/"+tok+"/clash.yaml?region=antarctica", nil)
	missRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unmatched region filter, got %d", missRec.Code)
	}
}

func TestV19PreviewAccessProbeHistoryAndOpenAPIContracts(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.allowPrivateTLSDial = true
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	w := NewWorker(c, &fakeTransport{})

	// Start a local TCP listener so endpoint probing succeeds deterministically.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp: %v", err)
	}
	defer ln.Close()
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	tcpPort := ln.Addr().(*net.TCPAddr).Port

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		eps := []Endpoint{
			{InboundID: "inb_ss_ok", Tag: "ss-ok", Protocol: "shadowsocks", Server: "127.0.0.1", Port: tcpPort},
		}
		d.Exec("UPDATE nodes SET public_host='127.0.0.1', endpoints_json=? WHERE id='node_hk'", string(canonical(eps)))
	})

	// Provision a user and verify subscription link + preview + access audit + probe history.
	created := c.CreateUser("admin", "v19-create-user-0001", CreateUser{DisplayName: "预览测试员", GroupIDs: []string{"grp_hk"}}, nil)
	for w.Step() {
	}
	var userID string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		userID = str(d.Value("SELECT user_id FROM operations WHERE id=?", created["operation_id"]))
	})

	apiHandler := AdminOnlyAPI(c)
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", bytes.NewReader(canonical(M{"login_name": "admin", "password": "only-a-test-password"})))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://admin.test")
	loginRec := httptest.NewRecorder()
	apiHandler.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != 200 {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	csrf := str(object(loginRec.Body.Bytes())["csrf_token"])
	cookie := loginRec.Result().Cookies()[0]

	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", object(contracts.OpenAPI)))
	validateOpenAPI := func(openapiPath, method string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("%s %s returned %d: %s", method, openapiPath, rec.Code, rec.Body.String())
		}
		ptr := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll(openapiPath, "/", "~1") + "/" + method + "/responses/200/content/application~1json/schema"
		schema, err := compiler.Compile(ptr)
		check(err)
		var v any
		check(json.Unmarshal(rec.Body.Bytes(), &v))
		if err := schema.Validate(v); err != nil {
			t.Fatalf("OpenAPI schema mismatch for %s %s: %v\nbody=%s", method, openapiPath, err, rec.Body.String())
		}
	}
	callAPI := func(method, path string, body M, key string) *httptest.ResponseRecorder {
		var r *bytes.Reader
		if body != nil {
			r = bytes.NewReader(canonical(body))
		} else {
			r = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, r)
		req.AddCookie(cookie)
		req.Header.Set("Origin", "https://admin.test")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		apiHandler.ServeHTTP(rec, req)
		return rec
	}

	// 1. SaveNotificationSettings with subscription_rule_preset="global"
	notifResp := callAPI("POST", "/api/v1/settings/notifications", M{"subscription_rule_preset": "global"}, "v19-notif-save-0001")
	validateOpenAPI("/api/v1/settings/notifications", "post", notifResp)
	if str(object(notifResp.Body.Bytes())["subscription_rule_preset"]) != "global" {
		t.Fatalf("expected global rule preset, got %s", notifResp.Body.String())
	}

	// 2. SubscriptionLink exposes clash_url and singbox_profile_url
	linkResp := callAPI("POST", "/api/v1/users/"+userID+"/subscription-link", nil, "v19-sub-link-0001")
	validateOpenAPI("/api/v1/users/{user_id}/subscription-link", "post", linkResp)
	linkObj := object(linkResp.Body.Bytes())
	if !strings.HasSuffix(str(linkObj["clash_url"]), "/clash.yaml") || !strings.HasSuffix(str(linkObj["singbox_profile_url"]), "/sing-box-profile.json") {
		t.Fatalf("expected clash_url and singbox_profile_url, got %#v", linkObj)
	}

	// 3. SubscriptionPreview returns redacted valid YAML/JSON matching OpenAPI contract
	prevResp := callAPI("POST", "/api/v1/users/"+userID+"/subscription-preview", M{"format": "clash.yaml", "protocol": "shadowsocks"}, "v19-preview-req-0001")
	validateOpenAPI("/api/v1/users/{id}/subscription-preview", "post", prevResp)
	prevObj := object(prevResp.Body.Bytes())
	if !boolean(prevObj["syntax_ok"]) || !boolean(prevObj["redacted"]) || integer(prevObj["node_count"]) != 1 {
		t.Fatalf("unexpected preview payload: %#v", prevObj)
	}
	if !strings.Contains(str(prevObj["content"]), "••••••") {
		t.Fatalf("expected redacted secrets in preview, got %s", str(prevObj["content"]))
	}

	// 4. SubscriptionAccess parses client_name + anomaly fields matching OpenAPI contract
	var tok string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		tok = str(c.Vault.Decrypt(str(d.Value("SELECT token_ciphertext FROM subscriptions WHERE user_id=?", userID))))
	})
	c.Public.RecordAccess(tok, "203.0.113.10", "Clash-Verge/2.1.0", "clash.yaml", "delivered")
	accResp := callAPI("GET", "/api/v1/users/"+userID+"/subscription-access", nil, "")
	validateOpenAPI("/api/v1/users/{id}/subscription-access", "get", accResp)
	accObj := object(accResp.Body.Bytes())
	firstItem := mapping(array(accObj["items"])[0])
	if str(firstItem["client_name"]) != "Clash Verge" {
		t.Fatalf("expected client_name 'Clash Verge', got %q", str(firstItem["client_name"]))
	}

	// 5. Probe endpoint + verify 24h probe history + 2-streak outage alert + auto-resolve
	probeResp := callAPI("POST", "/api/v1/nodes/node_hk/probe", nil, "v19-probe-req-0001")
	if probeResp.Code != 200 {
		t.Fatalf("probe failed: %d %s", probeResp.Code, probeResp.Body.String())
	}
	histResp := callAPI("GET", "/api/v1/nodes/node_hk/probe/history", nil, "")
	validateOpenAPI("/api/v1/nodes/{id}/probe/history", "get", histResp)
	if len(array(object(histResp.Body.Bytes())["items"])) != 1 {
		t.Fatalf("expected 1 probe history item, got %s", histResp.Body.String())
	}

	// Close listener to simulate 2 consecutive unreachable probes -> high-severity alert raised.
	_ = ln.Close()
	c.autoProbeNodeEndpoints("node_hk")
	c.autoProbeNodeEndpoints("node_hk")
	var alertState string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		alertState = str(d.Value("SELECT state FROM alerts WHERE dedupe_key='endpoint-probe:node_hk'"))
	})
	if alertState != "open" {
		t.Fatalf("expected endpoint-probe alert to open after 2 consecutive failures, got %q", alertState)
	}

	// Simulate recovery probe -> alert must auto-resolve.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		recordEndpointProbeResult(d, "node_hk", M{
			"node_id":    "node_hk",
			"checked_at": now(),
			"status":     "ok",
			"entries": []M{
				{"inbound_id": "inb_ss_ok", "tag": "ss-ok", "protocol": "shadowsocks", "transport": "tcp", "status": "ok", "reachable": true, "latency_ms": int64(18)},
			},
		})
	})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		alertState = str(d.Value("SELECT state FROM alerts WHERE dedupe_key='endpoint-probe:node_hk'"))
	})
	if alertState != "resolved" {
		t.Fatalf("expected endpoint-probe alert to auto-resolve on recovery, got %q", alertState)
	}

	// 6. Unmanaged node_catalog fallback: node with empty endpoints_json still probes active proxy inbounds and skips direct.
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp 2: %v", err)
	}
	defer ln2.Close()
	go func() {
		for {
			conn, err := ln2.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	tcpPort2 := ln2.Addr().(*net.TCPAddr).Port
	cat := ProtocolCatalog{
		NodeID:    "node_hk",
		Hash:      strings.Repeat("d", 64),
		CheckedAt: now(),
		Items: []ProtocolItem{
			{InboundID: "inb_direct", Tag: "fwd-direct", Protocol: "direct", Port: tcpPort2, Enabled: true},
			{InboundID: "inb_unmanaged_ss", Tag: "ss2022", Protocol: "shadowsocks", Port: tcpPort2, Enabled: true},
			{InboundID: "inb_unmanaged_vless", Tag: "vless-reality", Protocol: "vless", Port: tcpPort2, Enabled: true, TLS: true},
		},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET endpoints_json='[]',public_host='127.0.0.1' WHERE id='node_hk'")
		d.Exec("INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at", "node_hk", string(canonical(cat)), now())
	})
	unmanagedProbe := c.ProbeNodeEndpoints("admin", "v19-probe-unmanaged-0001", "node_hk")
	if str(unmanagedProbe["status"]) != "ok" {
		t.Fatalf("expected ok status probing unmanaged catalog endpoints, got %#v", unmanagedProbe)
	}
	unmanagedEntries := unmanagedProbe["entries"].([]M)
	if len(unmanagedEntries) != 2 {
		t.Fatalf("expected 2 proxy entries (skipping direct), got %d: %#v", len(unmanagedEntries), unmanagedEntries)
	}

	// 7. Worker background auto-probe and auto-TLS check must include nodes whose
	// active proxy inbounds come solely from node_catalog (empty endpoints_json).
	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(60 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &privKey.PublicKey, privKey)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	tlsLn, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{derBytes}, PrivateKey: privKey}},
	})
	if err != nil {
		t.Fatalf("tls listen: %v", err)
	}
	defer tlsLn.Close()
	go func() {
		for {
			conn, err := tlsLn.Accept()
			if err != nil {
				return
			}
			_ = conn.(*tls.Conn).Handshake()
			_ = conn.Close()
		}
	}()
	tlsPort := tlsLn.Addr().(*net.TCPAddr).Port
	catWithTLS := ProtocolCatalog{
		NodeID:    "node_hk",
		Hash:      strings.Repeat("e", 64),
		CheckedAt: now(),
		Items: []ProtocolItem{
			{InboundID: "inb_unmanaged_ss", Tag: "ss2022", Protocol: "shadowsocks", Port: tcpPort2, Enabled: true},
			{InboundID: "inb_unmanaged_anytls", Tag: "anytls-in", Protocol: "anytls", Port: tlsPort, Enabled: true, TLS: true},
		},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM meta WHERE key IN ('endpoint-probe:node_hk','tls-check:node_hk')")
		d.Exec("DELETE FROM node_probe_history WHERE node_id='node_hk'")
		d.Exec("INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at", "node_hk", string(canonical(catWithTLS)), now())
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES ('node_hk','tok-hash','pub','0.19.2','{}',?,'online') ON CONFLICT(node_id) DO UPDATE SET state='online',last_seen=excluded.last_seen", now())
	})
	w.probeRunning.Store(true)
	w.runAutoEndpointProbe(context.Background())
	w.tlsCheckRunning.Store(true)
	w.runAutoTLSCheck(context.Background())

	var autoProbeRaw, autoTLSRaw string
	var histCount int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		autoProbeRaw = str(d.Value("SELECT value FROM meta WHERE key='endpoint-probe:node_hk'"))
		autoTLSRaw = str(d.Value("SELECT value FROM meta WHERE key='tls-check:node_hk'"))
		histCount = integer(d.Value("SELECT COUNT(*) FROM node_probe_history WHERE node_id='node_hk'"))
	})
	if autoProbeRaw == "" || histCount != 1 {
		t.Fatalf("expected runAutoEndpointProbe to probe catalog-only node, meta=%q histCount=%d", autoProbeRaw, histCount)
	}
	if str(object([]byte(autoProbeRaw))["status"]) != "ok" {
		t.Fatalf("expected ok auto probe status, got %s", autoProbeRaw)
	}
	if autoTLSRaw == "" {
		t.Fatalf("expected runAutoTLSCheck to probe catalog-only TLS node, got empty meta")
	}
	tlsEntries := array(object([]byte(autoTLSRaw))["entries"])
	if len(tlsEntries) != 1 || str(mapping(tlsEntries[0])["tag"]) != "anytls-in" || str(mapping(tlsEntries[0])["status"]) != "ok" {
		t.Fatalf("expected 1 ok TLS entry for anytls-in, got %s", autoTLSRaw)
	}
}
