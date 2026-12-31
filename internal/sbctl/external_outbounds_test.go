package sbctl

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"sbctl/contracts"
)

func TestMultiFormatOutboundParser(t *testing.T) {
	t.Parallel()

	vmessJSON := `{"v":"2","ps":"HK-VMess","add":"hk.example.com","port":"443","id":"11111111-1111-1111-1111-111111111111","aid":"0","net":"ws","path":"/ws","host":"cdn.example.com","tls":"tls","sni":"hk.example.com"}`
	vmessURI := "vmess://" + base64.StdEncoding.EncodeToString([]byte(vmessJSON))
	ssURI := "ss://" + base64.RawURLEncoding.EncodeToString([]byte("2022-blake3-aes-128-gcm:serverpass:userpass")) + "@1.2.3.4:8388#JP-SS"
	vlessURI := "vless://22222222-2222-2222-2222-222222222222@us.example.com:443?security=reality&sni=www.microsoft.com&pbk=pubKey123&sid=abcd&flow=xtls-rprx-vision#US%20Reality"
	hy2URI := "hysteria2://hy2pass@sg.example.com:8443?sni=sg.example.com&obfs=salamander&obfs-password=obfspw#SG-Hy2"
	tuicURI := "tuic://33333333-3333-3333-3333-333333333333:tuicpw@de.example.com:9443?sni=de.example.com&congestion_control=bbr#DE-TUIC"
	anytlsURI := "anytls://anypass@uk.example.com:443?sni=uk.example.com#UK-AnyTLS"

	rawList := strings.Join([]string{vlessURI, vmessURI, ssURI, hy2URI, tuicURI, anytlsURI, "invalid://broken"}, "\n")
	res := ParseMultiFormatOutbounds(rawList)
	if res.SourceType != "uri" || len(res.Items) != 6 || len(res.Skipped) != 1 {
		t.Fatalf("expected 6 parsed URI items + 1 skipped, got source=%s items=%d skipped=%d", res.SourceType, len(res.Items), len(res.Skipped))
	}
	if str(res.Items[0].Outbound["flow"]) != "xtls-rprx-vision" || str(mapping(mapping(res.Items[0].Outbound["tls"])["reality"])["public_key"]) != "pubKey123" {
		t.Fatalf("unexpected VLESS Reality outbound: %#v", res.Items[0].Outbound)
	}
	if str(mapping(res.Items[3].Outbound["obfs"])["type"]) != "salamander" {
		t.Fatalf("unexpected Hy2 obfs outbound: %#v", res.Items[3].Outbound)
	}

	// Base64-encoded subscription list
	b64Sub := base64.StdEncoding.EncodeToString([]byte(vlessURI + "\n" + ssURI))
	b64Res := ParseMultiFormatOutbounds(b64Sub)
	if b64Res.SourceType != "base64" || len(b64Res.Items) != 2 {
		t.Fatalf("expected base64 source with 2 items, got %#v", b64Res)
	}

	// Clash YAML
	clashYAML := `
proxies:
  - name: "HK Home"
    type: vless
    server: hk-home.example.com
    port: 443
    uuid: 44444444-4444-4444-4444-444444444444
    tls: true
    servername: www.apple.com
    reality-opts:
      public-key: clashPubKey
      short-id: 1234
  - name: "JP Socks"
    type: socks5
    server: 8.8.4.4
    port: 1080
    username: u1
    password: p1
`
	clashRes := ParseMultiFormatOutbounds(clashYAML)
	if clashRes.SourceType != "clash" || len(clashRes.Items) != 2 {
		t.Fatalf("expected clash source with 2 items, got %#v", clashRes)
	}
	if str(clashRes.Items[0].Outbound["type"]) != "vless" || str(clashRes.Items[1].Outbound["type"]) != "socks" {
		t.Fatalf("unexpected clash conversion: %#v", clashRes.Items)
	}

	// sing-box JSON (skips direct/block)
	sbJSON := `{"outbounds":[{"type":"direct","tag":"direct"},{"type":"trojan","tag":"tw-landing","server":"tw.example.com","server_port":443,"password":"pw","tls":{"enabled":true,"server_name":"tw.example.com"}}]}`
	sbRes := ParseMultiFormatOutbounds(sbJSON)
	if sbRes.SourceType != "sing-box" || len(sbRes.Items) != 1 || sbRes.Items[0].Tag != "tw-landing" {
		t.Fatalf("expected sing-box source with 1 item, got %#v", sbRes)
	}
}

func TestSSRFBlockedHostsAndPrefixes(t *testing.T) {
	t.Parallel()
	blocked := []string{
		"127.0.0.1", "localhost", "foo.localhost", "0177.0.0.1", "0x7f000001", "2130706433",
		"100.100.100.200", "198.18.0.1", "192.0.2.1", "240.0.0.1", "0.0.0.1",
		"fd00:ec2::254", "64:ff9b::1.2.3.4", "2002::1", "fec0::1", "fe80::1%eth0",
	}
	for _, h := range blocked {
		if !isDisallowedPublicHost(h) {
			t.Fatalf("expected host %q to be disallowed", h)
		}
	}
	allowed := []string{"1.1.1.1", "8.8.8.8", "2606:4700:4700::1111", "hk.example.com"}
	for _, h := range allowed {
		if isDisallowedPublicHost(h) {
			t.Fatalf("expected public host %q to be allowed", h)
		}
	}
}

func TestExternalOutboundsCRUDProbePushAndAuthUserSimulate(t *testing.T) {
	c := testControl(t)
	c.allowPrivateTLSDial = true
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")

	// Local TCP listener for probing
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	check(err)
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

	// Seed node_hk snapshot with an auth_user rule
	cfg := M{
		"inbounds": []M{{"type": "vless", "tag": "vless-in", "listen_port": 443}},
		"outbounds": []M{
			{"type": "direct", "tag": "direct"},
			{"type": "socks", "tag": "hk-home", "server": "127.0.0.1", "server_port": tcpPort},
		},
		"route": M{
			"rules": []M{
				{"auth_user": []string{"usr_alice"}, "domain_suffix": []string{"openai.com"}, "outbound": "hk-home"},
			},
			"final": "direct",
		},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec(`INSERT INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,checked_at,updated_at)
			VALUES('node_hk',1,?,'ep1',?,?,'synced',?,?)
			ON CONFLICT(node_id) DO UPDATE SET config_ciphertext=excluded.config_ciphertext`,
			digest(cfg), c.Vault.Encrypt(cfg), c.Vault.Encrypt(M{}), now(), now())
	})

	// 1. AuthUser route simulation
	simAlice := c.SimulateNodeRoute("node_hk", RouteSimulateInput{Domain: "api.openai.com", Port: 443, AuthUser: "usr_alice"})
	if str(simAlice["outbound"]) != "hk-home" || !boolean(simAlice["matched"]) {
		t.Fatalf("expected usr_alice to match hk-home, got %#v", simAlice)
	}
	simBob := c.SimulateNodeRoute("node_hk", RouteSimulateInput{Domain: "api.openai.com", Port: 443, AuthUser: "usr_bob"})
	if str(simBob["outbound"]) != "direct" {
		t.Fatalf("expected usr_bob to fall back to direct, got %#v", simBob)
	}

	// 2. HTTP + OpenAPI contract validation for external outbounds
	h := API(c)
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", bytes.NewReader(canonical(M{"login_name": "admin", "password": "only-a-test-password"})))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://admin.test")
	loginW := httptest.NewRecorder()
	h.ServeHTTP(loginW, loginReq)
	csrf := str(object(loginW.Body.Bytes())["csrf_token"])
	cookie := loginW.Result().Cookies()[0]

	schemaDoc := object(contracts.OpenAPI)
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", schemaDoc))
	validate := func(openapiPath, method string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("%s %s returned %d: %s", method, openapiPath, rec.Code, rec.Body.String())
		}
		ptr := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll(openapiPath, "/", "~1") + "/" + method + "/responses/200/content/application~1json/schema"
		s, err := compiler.Compile(ptr)
		check(err)
		var v any
		check(json.Unmarshal(rec.Body.Bytes(), &v))
		if err := s.Validate(v); err != nil {
			t.Fatalf("schema mismatch for %s %s: %v\nbody=%s", method, openapiPath, err, rec.Body.String())
		}
	}
	call := func(method, path, key string, body any) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			rdr = bytes.NewReader(canonical(body))
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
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
		h.ServeHTTP(rec, req)
		return rec
	}

	rawInput := "socks5://secretuser:secretpass@127.0.0.1:" + strconv.Itoa(tcpPort) + "#Local-Landing"
	parseW := call(http.MethodPost, "/api/v1/external-outbounds/parse", "", M{"raw": rawInput})
	validate("/api/v1/external-outbounds/parse", "post", parseW)

	createW := call(http.MethodPost, "/api/v1/external-outbounds", "ext-create-key-00001", M{"raw": rawInput, "remark": "test landing"})
	validate("/api/v1/external-outbounds", "post", createW)
	created := array(object(createW.Body.Bytes())["created"])
	if len(created) != 1 {
		t.Fatalf("expected 1 created external outbound, got %s", createW.Body.String())
	}
	extID := str(mapping(created[0])["id"])

	// Verify secret is encrypted at rest
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		ct := str(d.Value("SELECT outbound_ciphertext FROM external_outbounds WHERE id=?", extID))
		if strings.Contains(ct, "secretpass") {
			t.Fatal("external outbound secret stored in plaintext")
		}
	})

	listW := call(http.MethodGet, "/api/v1/external-outbounds", "", nil)
	validate("/api/v1/external-outbounds", "get", listW)

	probeW := call(http.MethodPost, "/api/v1/external-outbounds/"+extID+"/probe", "", nil)
	validate("/api/v1/external-outbounds/{id}/probe", "post", probeW)
	probeObj := object(probeW.Body.Bytes())
	if str(probeObj["last_probe_status"]) != "ok" || integer(probeObj["last_probe_latency_ms"]) < 1 {
		t.Fatalf("expected ok probe result, got %s", probeW.Body.String())
	}

	probeAllW := call(http.MethodPost, "/api/v1/external-outbounds/probe-all", "", nil)
	validate("/api/v1/external-outbounds/probe-all", "post", probeAllW)

	pushW := call(http.MethodPost, "/api/v1/external-outbounds/"+extID+"/push", "ext-push-key-0000001", M{"node_ids": []string{"node_hk"}})
	validate("/api/v1/external-outbounds/{id}/push", "post", pushW)
	pushObj := object(pushW.Body.Bytes())
	if len(array(pushObj["submitted"])) != 1 {
		t.Fatalf("expected 1 submitted node job, got %s", pushW.Body.String())
	}

	patchW := call(http.MethodPatch, "/api/v1/external-outbounds/"+extID, "ext-patch-key-000001", M{"remark": "updated"})
	validate("/api/v1/external-outbounds/{id}", "patch", patchW)

	delW := call(http.MethodDelete, "/api/v1/external-outbounds/"+extID, "ext-delete-key-00001", nil)
	validate("/api/v1/external-outbounds/{id}", "delete", delW)
}

func TestPortalRendersPendingSyncBanner(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest(http.MethodGet, "https://sub.example.test/s/token/portal", nil)
	html := string(renderSubscriptionPortalHTML(req, "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", M{
		"userinfo": "upload=0; download=0; total=0;",
		"portal":   M{"name": "Alice", "reset_day": 1, "pending_nodes": 2},
	}, []M{{"name": "HK", "region": "hk", "protocol": "vless"}}))
	if !strings.Contains(html, `"pendingNodes":2`) || !strings.Contains(html, `sync-banner`) {
		t.Fatalf("expected portal HTML to include pendingNodes=2 and sync-banner")
	}
}
