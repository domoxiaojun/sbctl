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

func TestNodeConfigHistoryRedactsSecretsAndRetainsCap(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for seq := int64(1); seq <= 24; seq++ {
			cfg := M{
				"log": M{"level": "info"},
				"inbounds": []any{
					M{
						"tag":  "vless-in",
						"type": "vless",
						"users": []any{
							M{"name": "alice", "uuid": "11111111-2222-3333-4444-555555555555", "password": "super-secret-password"},
						},
						"tls": M{
							"enabled": true,
							"reality": M{
								"enabled":     true,
								"private_key": "raw-private-key-material",
								"public_key":  "keep-public-key-visible",
								"short_id":    []any{"deadbeef"},
								"short_ids":   []string{"cafebabe"},
							},
						},
						"acme": M{
							"dns01_challenge": M{
								"api_token":         "cf-secret-token-123",
								"access_key_secret": "aliyun-secret-456",
							},
							"external_account": M{
								"hmac_key": "eab-hmac-secret",
								"key_id":   "eab-public-key-id",
							},
						},
						"tailscale": M{"auth_key": "tskey-auth-secret-789"},
					},
				},
				"route": M{"final": "direct", "seq_marker": seq},
			}
			recordNodeConfigHistory(d, c.Vault, "node_hk", seq, digest(cfg), "external", "synced", "外部修改", cfg)
		}
	})

	// Verify config_json is encrypted at rest in SQLite.
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		stored := str(d.Value("SELECT config_json FROM node_config_history WHERE node_id='node_hk' ORDER BY id DESC LIMIT 1"))
		if !strings.HasPrefix(stored, "enc:") {
			t.Fatalf("expected encrypted config_json at rest, got prefix %q", stored[:min(20, len(stored))])
		}
		if strings.Contains(stored, "vless-in") || strings.Contains(stored, "cf-secret-token-123") {
			t.Fatalf("config_json at rest should not expose plaintext config")
		}
	})

	hist := c.NodeConfigHistory("node_hk")
	items := hist["items"].([]M)
	if len(items) != maxNodeConfigHistory {
		t.Fatalf("expected retention cap %d, got %d", maxNodeConfigHistory, len(items))
	}
	if integer(items[0]["event_seq"]) != 24 || integer(items[len(items)-1]["event_seq"]) != 5 {
		t.Fatalf("unexpected history ordering: newest=%v oldest=%v", items[0]["event_seq"], items[len(items)-1]["event_seq"])
	}
	raw := string(canonical(items[0]["config"]))
	for _, secret := range []string{"super-secret-password", "11111111-2222-3333-4444-555555555555", "raw-private-key-material", "deadbeef", "cafebabe", "cf-secret-token-123", "aliyun-secret-456", "eab-hmac-secret", "tskey-auth-secret-789"} {
		if strings.Contains(raw, secret) {
			t.Fatalf("config history leaked secret %q in sanitized config: %s", secret, raw)
		}
	}
	for _, keep := range []string{"keep-public-key-visible", "eab-public-key-id"} {
		if !strings.Contains(raw, keep) {
			t.Fatalf("expected non-secret key %q preserved in sanitized config: %s", keep, raw)
		}
	}
	if !strings.Contains(raw, "••••••") {
		t.Fatalf("expected redacted placeholder in sanitized config: %s", raw)
	}
}

func TestNodeEndpointProbeAndOpenAPIContracts(t *testing.T) {
	c := testControl(t)
	c.allowPrivateTLSDial = true
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")

	// Start a real local TCP listener to verify actual latency measurement.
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

	// Register endpoints: 1 reachable TCP (shadowsocks), 1 unreachable TCP (shadowsocks), 1 UDP (tuic).
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen temp tcp: %v", err)
	}
	closedPort := closedLn.Addr().(*net.TCPAddr).Port
	_ = closedLn.Close()

	// Start a local UDP responder returning RFC 9000 QUIC Version Negotiation.
	udpConn, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen udp: %v", err)
	}
	defer udpConn.Close()
	go func() {
		buf := make([]byte, 2048)
		for {
			n, addr, err := udpConn.ReadFrom(buf)
			if err != nil {
				return
			}
			if n < 7 || buf[0]&0x80 == 0 {
				continue
			}
			dcidLen := int(buf[5])
			if n < 6+dcidLen+1 {
				continue
			}
			dcid := buf[6 : 6+dcidLen]
			scidLen := int(buf[6+dcidLen])
			if n < 7+dcidLen+scidLen {
				continue
			}
			scid := buf[7+dcidLen : 7+dcidLen+scidLen]
			resp := make([]byte, 0, 7+len(scid)+len(dcid)+4)
			resp = append(resp, 0x80, 0, 0, 0, 0)
			resp = append(resp, byte(len(scid)))
			resp = append(resp, scid...)
			resp = append(resp, byte(len(dcid)))
			resp = append(resp, dcid...)
			resp = append(resp, 0x00, 0x00, 0x00, 0x01)
			_, _ = udpConn.WriteTo(resp, addr)
		}
	}()
	udpPort := udpConn.LocalAddr().(*net.UDPAddr).Port

	eps := []Endpoint{
		{InboundID: "inb_tcp_ok", Tag: "ss-ok", Protocol: "shadowsocks", Server: "127.0.0.1", Port: tcpPort},
		{InboundID: "inb_tcp_fail", Tag: "ss-down", Protocol: "shadowsocks", Server: "127.0.0.1", Port: closedPort},
		{InboundID: "inb_udp", Tag: "tuic-in", Protocol: "tuic", Server: "127.0.0.1", Port: udpPort, SNI: "hk.test"},
		{InboundID: "inb_hy2_obfs", Tag: "hy2-obfs", Protocol: "hysteria2", Server: "127.0.0.1", Port: 4444, SNI: "hk.test", ObfsType: "salamander", ObfsPassword: "secret"},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET endpoints_json=?,public_host='127.0.0.1' WHERE id='node_hk'", string(canonical(eps)))
		recordNodeConfigHistory(d, c.Vault, "node_hk", 1, strings.Repeat("a", 64), "controller", "synced", "初始快照", M{"log": M{"level": "info"}})
	})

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
			t.Fatalf("schema mismatch for %s %s: %v", method, openapiPath, err)
		}
	}

	call := func(method, path, key string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, nil)
		req.AddCookie(cookie)
		req.Header.Set("Origin", "https://admin.test")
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

	probeW := call(http.MethodPost, "/api/v1/nodes/node_hk/probe", "probe-contract-test-001")
	validate("/api/v1/nodes/{id}/probe", "post", probeW)
	probeObj := object(probeW.Body.Bytes())
	if str(probeObj["status"]) != "degraded" {
		t.Fatalf("expected degraded probe status (1 ok, 1 down, 1 udp), got %s", probeW.Body.String())
	}
	entries := array(probeObj["entries"])
	if len(entries) != 4 {
		t.Fatalf("expected 4 probe entries, got %d", len(entries))
	}
	if !boolean(mapping(entries[0])["reachable"]) || integer(mapping(entries[0])["latency_ms"]) < 1 {
		t.Fatalf("expected first TCP entry reachable with latency >= 1ms, got %+v", entries[0])
	}
	if boolean(mapping(entries[1])["reachable"]) || str(mapping(entries[1])["status"]) != "error" {
		t.Fatalf("expected second TCP entry error, got %+v", entries[1])
	}
	if !boolean(mapping(entries[2])["reachable"]) || str(mapping(entries[2])["status"]) != "ok" || integer(mapping(entries[2])["latency_ms"]) < 1 {
		t.Fatalf("expected third QUIC UDP entry reachable with latency >= 1ms, got %+v", entries[2])
	}
	if str(mapping(entries[3])["status"]) != "udp_skipped" {
		t.Fatalf("expected fourth obfuscated QUIC entry udp_skipped, got %+v", entries[3])
	}

	// GET /api/v1/nodes/{id} must include persisted endpoint_probe and pass schema.
	nodeW := call(http.MethodGet, "/api/v1/nodes/node_hk", "")
	validate("/api/v1/nodes/{node_id}", "get", nodeW)
	if mapping(object(nodeW.Body.Bytes())["endpoint_probe"]) == nil {
		t.Fatalf("expected persisted endpoint_probe on node view: %s", nodeW.Body.String())
	}

	// GET /api/v1/nodes/{id}/config/history must pass schema.
	histW := call(http.MethodGet, "/api/v1/nodes/node_hk/config/history", "")
	validate("/api/v1/nodes/{id}/config/history", "get", histW)
	if len(array(object(histW.Body.Bytes())["items"])) != 1 {
		t.Fatalf("expected 1 history item, got %s", histW.Body.String())
	}
}
