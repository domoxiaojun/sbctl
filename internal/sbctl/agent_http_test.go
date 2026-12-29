package sbctl

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentHTTPBoundariesEnrollTelemetryAndLiveSSE(t *testing.T) {
	c := testControl(t)
	c.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	handler := API(c)
	validate := contractValidator(t)
	req := agentHTTPRequest(handler)
	loginW := req("POST", "/api/v1/session", M{"login_name": "admin", "password": "only-a-test-password"}, "127.0.0.1:1000", "", "https://admin.test", "", "", nil)
	if loginW.Code != 200 {
		t.Fatal(loginW.Code, loginW.Body.String())
	}
	var sessionCookie *http.Cookie
	for _, ck := range loginW.Result().Cookies() {
		if ck.Name == CookieName {
			sessionCookie = ck
		}
	}
	csrf := str(object(loginW.Body.Bytes())["csrf_token"])

	// Enroll a new single-container node with monthly billing quota.
	enrollBody := M{
		"draft": M{
			"id":          "node_jp",
			"name":        "日本东京一区",
			"region":      "日本",
			"location":    "东京",
			"group_id":    "grp_jp",
			"group_name":  "日本组",
			"connection":  M{"address": "100.70.0.22"},
			"container":   "sing-box",
			"config_dir":  "/etc/sing-box",
			"public_host": "jp.example.test",
		},
		"billing": M{
			"quota_bytes":     "1073741824000",
			"reset_day":       15,
			"accounting_mode": "both",
			"warn_percent":    80,
		},
		"control_url": "http://100.64.0.1:8080",
	}
	enrollW := req("POST", "/api/v1/nodes/enroll", enrollBody, "127.0.0.1:1000", "", "https://admin.test", csrf, "enroll-node-jp-key-0001", sessionCookie)
	if enrollW.Code != 201 {
		t.Fatalf("enroll failed: %d %s", enrollW.Code, enrollW.Body.String())
	}
	validate("/api/v1/nodes/enroll", "post", 201, enrollW.Body.Bytes())
	enrollRes := object(enrollW.Body.Bytes())
	if !strings.Contains(str(enrollRes["compose_yaml"]), fmt.Sprintf("SBCTL_REGISTRATION_CODE: %q", enrollRes["registration_code"])) {
		t.Fatalf("compose_yaml missing registration code: %s", enrollRes["compose_yaml"])
	}

	regCodeW := req("POST", "/api/v1/nodes/node_hk/agent-registration", nil, "127.0.0.1:1000", "", "https://admin.test", csrf, "agent-http-reg-key-01", sessionCookie)
	if regCodeW.Code != 201 {
		t.Fatal(regCodeW.Code, regCodeW.Body.String())
	}
	validate("/api/v1/nodes/{id}/agent-registration", "post", 201, regCodeW.Body.Bytes())
	code := str(object(regCodeW.Body.Bytes())["registration_code"])

	// Public peer is rejected on all Agent routes including telemetry.
	pubPayload := M{"node_id": "node_hk", "registration_code": code, "public_key": strings.Repeat("p", 40)}
	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/agent/register", pubPayload},
		{"GET", "/api/v1/agent/poll?wait=0", nil},
		{"POST", "/api/v1/agent/receipt", M{"command_id": "c1"}},
		{"POST", "/api/v1/agent/telemetry", M{"live": M{"upload_bps": 100}}},
	} {
		if w := req(tc.method, tc.path, tc.body, "203.0.113.10:12345", "tok", "", "", "", nil); w.Code != 403 {
			t.Fatalf("expected 403 for public peer on %s, got %d", tc.path, w.Code)
		}
	}

	// Rate limiting triggers after 20 failures.
	for i := range 20 {
		bad := M{"node_id": "node_hk", "registration_code": strings.Repeat("x", 32), "public_key": strings.Repeat("p", 40)}
		w := req("POST", "/api/v1/agent/register", bad, "100.70.0.10:4444", "", "", "", "", nil)
		if w.Code != 409 {
			t.Fatalf("attempt %d expected 409, got %d", i, w.Code)
		}
	}
	if w := req("POST", "/api/v1/agent/register", pubPayload, "100.70.0.10:4444", "", "", "", "", nil); w.Code != 429 {
		t.Fatalf("expected 429 rate limit, got %d", w.Code)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) { d.Exec("DELETE FROM login_failures") })

	regW := req("POST", "/api/v1/agent/register", M{"node_id": "node_hk", "registration_code": code, "public_key": strings.Repeat("p", 40), "version": "1.14.4-sbctl.2"}, "100.70.0.10:4444", "", "", "", "", nil)
	if regW.Code != 201 {
		t.Fatal(regW.Code, regW.Body.String())
	}
	validate("/api/v1/agent/register", "post", 201, regW.Body.Bytes())
	tok := str(object(regW.Body.Bytes())["agent_token"])

	// Push live telemetry + outbound counters + closed connections.
	sampleAt := now()
	epoch := "box-epoch-1"
	cfgHash := strings.Repeat("b", 64)
	snap := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "led_hk_01",
		Seq:           1,
		StartedAt:     sampleAt,
		SampledAt:     &sampleAt,
		SourceEpoch:   &epoch,
		ConfigHash:    &cfgHash,
		Inbounds:      []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Port: 443, Upload: "1000", Download: "5000", StartedAt: sampleAt, Active: true}},
		Outbounds: []LedgerOutbound{
			{Tag: "direct", Upload: "400", Download: "1000", StartedAt: sampleAt, Active: true},
			{Tag: "warp-out", Upload: "600", Download: "4000", StartedAt: sampleAt, Active: true},
		},
		TotalInbounds: 1,
		ConnectionSeq: 2,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap.Seal()

	telemetryPayload := M{
		"host_interface":   M{"name": "eth0", "boot_id": ifaceTestBoot, "ifindex": 2, "sampled_at": sampleAt, "rx_bytes": "100", "tx_bytes": "200"},
		"version":          "1.14.4-sbctl.2",
		"snapshot":         snap,
		"connection_after": 0,
		"connection_next":  2,
		"connections": []M{
			{"sequence": 1, "id": "c_big_bytes", "inbound": "anytls-in", "inbound_type": "anytls", "network": "tcp", "domain": "video.example.com", "destination": "93.184.216.34:443", "source": "198.51.100.8:51000", "outbound": "warp-out", "outbound_type": "wireguard", "chain": []string{"warp-out"}, "rule": "geosite:streaming", "upload_bytes": "500", "download_bytes": "4000", "started_at": sampleAt, "closed_at": sampleAt},
			{"sequence": 2, "id": "c_many_small", "inbound": "anytls-in", "inbound_type": "anytls", "network": "udp", "domain": "dns.example.com", "destination": "1.1.1.1:53", "source": "198.51.100.8:51001", "outbound": "direct", "outbound_type": "direct", "chain": []string{"direct"}, "rule": "protocol=dns", "upload_bytes": "50", "download_bytes": "50", "started_at": sampleAt, "closed_at": sampleAt},
		},
		"live": M{
			"sampled_at":         sampleAt,
			"upload_bps":         125000,
			"download_bps":       980000,
			"active_connections": 1,
			"inbounds":           []M{{"tag": "anytls-in", "upload_bps": 125000, "download_bps": 980000}},
			"outbounds":          []M{{"tag": "warp-out", "upload_bps": 125000, "download_bps": 980000}},
			"active_items": []M{
				{"id": "c_live_1", "inbound": "anytls-in", "inbound_type": "anytls", "network": "tcp", "domain": "live.example.com", "destination": "104.16.0.1:443", "source": "198.51.100.8:52000", "outbound": "warp-out", "outbound_type": "wireguard", "chain": []string{"warp-out"}, "rule": "final", "upload_bytes": "2048", "download_bytes": "65536", "started_at": sampleAt},
			},
		},
	}
	telW := req("POST", "/api/v1/agent/telemetry", telemetryPayload, "100.70.0.10:4444", tok, "", "", "", nil)
	if telW.Code != 200 {
		t.Fatalf("telemetry failed: %d %s", telW.Code, telW.Body.String())
	}
	validate("/api/v1/agent/telemetry", "post", 200, telW.Body.Bytes())
	iface := req("GET", "/api/v1/traffic/interface?node=node_hk", nil, "127.0.0.1:1000", "", "", "", "", sessionCookie)
	if iface.Code != 200 || object(iface.Body.Bytes())["state"] != "baseline" {
		t.Fatalf("interface baseline: %d %s", iface.Code, iface.Body.String())
	}
	validate("/api/v1/traffic/interface", "get", 200, iface.Body.Bytes())
	if integer(object(telW.Body.Bytes())["acked_connection_seq"]) != 2 || integer(object(telW.Body.Bytes())["next_interval_ms"]) != 5000 {
		t.Fatalf("unexpected telemetry ack: %s", telW.Body.String())
	}

	// Verify GET /api/v1/traffic/live, /api/v1/overview, /api/v1/nodes, /api/v1/traffic?scope=outbounds, and byte-ranked connections.
	liveW := req("GET", "/api/v1/traffic/live", nil, "127.0.0.1:1000", "", "", "", "", sessionCookie)
	if liveW.Code != 200 {
		t.Fatalf("live traffic failed: %d %s", liveW.Code, liveW.Body.String())
	}
	validate("/api/v1/traffic/live", "get", 200, liveW.Body.Bytes())
	liveObj := object(liveW.Body.Bytes())
	if integer(liveObj["download_bps"]) != 980000 || len(array(liveObj["active_items"])) != 1 {
		t.Fatalf("unexpected live snapshot: %v", liveObj)
	}

	overviewW := req("GET", "/api/v1/overview", nil, "127.0.0.1:1000", "", "", "", "", sessionCookie)
	if overviewW.Code != 200 {
		t.Fatal(overviewW.Code, overviewW.Body.String())
	}
	validate("/api/v1/overview", "get", 200, overviewW.Body.Bytes())
	if integer(object(overviewW.Body.Bytes())["download_bps"]) != 980000 {
		t.Fatalf("overview missing live throughput: %s", overviewW.Body.String())
	}

	nodesW := req("GET", "/api/v1/nodes?q=node_hk", nil, "127.0.0.1:1000", "", "", "", "", sessionCookie)
	if nodesW.Code != 200 {
		t.Fatal(nodesW.Code, nodesW.Body.String())
	}
	validate("/api/v1/nodes", "get", 200, nodesW.Body.Bytes())
	nodes := array(object(nodesW.Body.Bytes())["items"])
	if len(nodes) != 1 {
		t.Fatalf("expected one matching node, got %d", len(nodes))
	}
	node := mapping(nodes[0])
	if node["id"] != "node_hk" || node["status"] != "online" || node["agent_state"] != "online" || node["live_fresh"] != true {
		t.Fatalf("expected a healthy node with fresh live telemetry, got %v", node)
	}

	outTrafficW := req("GET", "/api/v1/traffic?scope=outbounds&outbound=warp-out", nil, "127.0.0.1:1000", "", "", "", "", sessionCookie)
	if outTrafficW.Code != 200 {
		t.Fatalf("outbound traffic failed: %d %s", outTrafficW.Code, outTrafficW.Body.String())
	}
	validate("/api/v1/traffic", "get", 200, outTrafficW.Body.Bytes())
	outNodes := array(object(outTrafficW.Body.Bytes())["nodes"])
	if len(outNodes) == 0 || str(mapping(outNodes[0])["outbound_download_bytes"]) != "4000" {
		t.Fatalf("expected filtered warp-out download_bytes=4000, got %v", outNodes)
	}

	connW := req("GET", "/api/v1/traffic/connections", nil, "127.0.0.1:1000", "", "", "", "", sessionCookie)
	if connW.Code != 200 {
		t.Fatal(connW.Code, connW.Body.String())
	}
	validate("/api/v1/traffic/connections", "get", 200, connW.Body.Bytes())
	topDomains := array(mapping(object(connW.Body.Bytes())["summary"])["domains"])
	if len(topDomains) < 2 || str(mapping(topDomains[0])["name"]) != "video.example.com" {
		t.Fatalf("expected byte-ranked top domain video.example.com first, got %v", topDomains)
	}

	// Verify SSE stream delivers immediate frame and switches agent telemetry cadence to 1500ms.
	srv := httptest.NewServer(handler)
	defer srv.Close()
	sseCtx, cancelSSE := context.WithCancel(context.Background())
	defer cancelSSE()
	sseReq, err := http.NewRequestWithContext(sseCtx, "GET", srv.URL+"/api/v1/traffic/live/stream", nil)
	check(err)
	sseReq.AddCookie(sessionCookie)
	sseResp, err := http.DefaultClient.Do(sseReq)
	check(err)
	defer sseResp.Body.Close()
	reader := bufio.NewReader(sseResp.Body)
	line, err := reader.ReadString('\n')
	check(err)
	if !strings.HasPrefix(line, "data: ") {
		t.Fatalf("unexpected SSE first line: %q", line)
	}

	telW2 := req("POST", "/api/v1/agent/telemetry", M{"live": M{"upload_bps": 200000, "download_bps": 500000}}, "100.70.0.10:4444", tok, "", "", "", nil)
	if integer(object(telW2.Body.Bytes())["next_interval_ms"]) != 1500 {
		t.Fatalf("expected 1500ms fast cadence while SSE subscriber connected, got %s", telW2.Body.String())
	}
	cancelSSE()

	// Submit >64 KiB receipt to verify MaxDocument body limit works.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cipher := c.Vault.Encrypt(M{"body": M{"action": "config_snapshot"}, "stats": false})
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,created_at,updated_at) VALUES (?,?,?,?,?,?)", "acmd_large", "node_hk", "config_snapshot", cipher, now(), now())
	})
	pollW := req("GET", "/api/v1/agent/poll?wait=0", nil, "100.70.0.10:4444", tok, "", "", "", nil)
	if pollW.Code != 200 {
		t.Fatal(pollW.Code, pollW.Body.String())
	}
	validate("/api/v1/agent/poll", "get", 200, pollW.Body.Bytes())
	largeReceipt := M{"command_id": "acmd_large", "result": M{"config_blob": strings.Repeat("a", 80*1024)}}
	receiptW := req("POST", "/api/v1/agent/receipt", largeReceipt, "100.70.0.10:4444", tok, "", "", "", nil)
	if receiptW.Code != 200 {
		t.Fatalf("large receipt failed with %d: %s", receiptW.Code, receiptW.Body.String())
	}
	validate("/api/v1/agent/receipt", "post", 200, receiptW.Body.Bytes())
}
