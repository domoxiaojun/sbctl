package sbctl

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"sbctl/contracts"
)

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

	geoPath := "/api/v1/traffic/ip-locations"
	validateOpenAPI(geoPath, "post", callAPI("POST", geoPath, M{"addresses": []string{"10.0.0.1", "::1", "81.2.69.142"}}, "geo-batch-lookup-001"))
	usagePath := "/api/v1/traffic/managed-users"
	validateOpenAPI(usagePath, "get", callAPI("GET", usagePath+"?breakdown=1", nil, ""))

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
	verifyCatalogOnlyProbes(t, c, w)
}
