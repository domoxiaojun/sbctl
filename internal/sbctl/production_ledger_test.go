package sbctl

import (
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestProductionLedgerReplacementAndTLSCheck(t *testing.T) {
	c := testControl(t)
	c.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	reg := c.CreateAgentRegistration("admin", "e2e-ledger-agent-reg1", "node_hk")
	tok := str(c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        strings.Repeat("k", 40),
		"version":           Version,
	}, "100.70.0.10")["agent_token"])

	handler := API(c)
	ck, csrf, _ := loginSessionHTTP(t, handler, "admin", "only-a-test-password", "")

	ts := now()
	epoch := "ctr@1"
	cfgHash := strings.Repeat("c", 64)
	mkSnap := func(ledgerID string, seq int64) Snapshot {
		s := Snapshot{
			SchemaVersion: 1,
			NodeID:        "node_hk",
			LedgerID:      ledgerID,
			Seq:           seq,
			StartedAt:     ts,
			SampledAt:     &ts,
			SourceEpoch:   &epoch,
			ConfigHash:    &cfgHash,
			Inbounds: []LedgerInbound{{
				InboundID: "inb_any",
				Tag:       "anytls-in",
				Protocol:  "anytls",
				Upload:    "100",
				Download:  "200",
				Port:      443,
				StartedAt: ts,
				Active:    true,
			}},
			TotalInbounds: 1,
			Quality:       DataQuality{Integrity: "ok"},
		}
		s.Seal()
		return s
	}

	// 1) 初始账本上报
	okTel := httpCall(handler, "POST", "/api/v1/agent/telemetry", M{"node_id": "node_hk", "snapshot": mkSnap("ledger_hk_v1", 1)}, "100.70.0.10:5000", tok, "", "", "", nil)
	if okTel.Code != 200 {
		t.Fatalf("initial telemetry failed: %d %s", okTel.Code, okTel.Body.String())
	}

	// 2) 新账本上报触发 409 LEDGER_CHANGED 并保存 pending_replacement 与高优告警
	chgTel := httpCall(handler, "POST", "/api/v1/agent/telemetry", M{"node_id": "node_hk", "snapshot": mkSnap("ledger_hk_v2", 1)}, "100.70.0.10:5000", tok, "", "", "", nil)
	if chgTel.Code != 409 || str(object(chgTel.Body.Bytes())["code"]) != "LEDGER_CHANGED" {
		t.Fatalf("expected 409 LEDGER_CHANGED, got %d %s", chgTel.Code, chgTel.Body.String())
	}

	ledgerRec := httpCall(handler, "GET", "/api/v1/nodes/node_hk/ledger", nil, "", "", "", "", "", ck)
	if ledgerRec.Code != 200 {
		t.Fatalf("get ledger failed: %d", ledgerRec.Code)
	}
	ledger := object(ledgerRec.Body.Bytes())
	pending := mapping(ledger["pending_replacement"])
	if str(pending["previous_ledger_id"]) != "ledger_hk_v1" || str(pending["new_ledger_id"]) != "ledger_hk_v2" {
		t.Fatalf("unexpected pending replacement: %v", ledger)
	}

	// 3) Reconcile 不得把 LEDGER_CHANGED 降级成 medium
	w := NewWorker(c, &fakeTransport{})
	w.Reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		sev := str(d.Value("SELECT severity FROM alerts WHERE dedupe_key='telemetry:node_hk'"))
		if sev != "high" {
			t.Fatalf("expected Reconcile to preserve high LEDGER_CHANGED alert, got %s", sev)
		}
	})

	// 4) Web API 确认账本换代
	repRec := httpCall(handler, "POST", "/api/v1/nodes/node_hk/ledger/replace", M{
		"previous_ledger_id": "ledger_hk_v1",
		"ledger_id":          "ledger_hk_v2",
	}, "", "", "https://admin.test", csrf, "e2e-ledger-replace-1", ck)
	if repRec.Code != 200 || object(repRec.Body.Bytes())["replaced"] != true {
		t.Fatalf("replace ledger failed: %d %s", repRec.Code, repRec.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		st := str(d.Value("SELECT state FROM alerts WHERE dedupe_key='telemetry:node_hk'"))
		if st != "resolved" {
			t.Fatalf("expected telemetry alert resolved after replacement, got %s", st)
		}
	})
	okNext := httpCall(handler, "POST", "/api/v1/agent/telemetry", M{"node_id": "node_hk", "snapshot": mkSnap("ledger_hk_v2", 2)}, "100.70.0.10:5000", tok, "", "", "", nil)
	if okNext.Code != 200 {
		t.Fatalf("telemetry after replacement failed: %d %s", okNext.Code, okNext.Body.String())
	}

	// 5) TLS 证书到期检测（本地自签 TLS server + QUIC 跳过）
	c.allowPrivateTLSDial = true
	startTLS := func(cert tls.Certificate) (int, func()) {
		srv := httptest.NewUnstartedServer(http.NewServeMux())
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
		srv.StartTLS()
		_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
		check(err)
		port, err := strconv.Atoi(portStr)
		check(err)
		return port, srv.Close
	}

	nowT := time.Now().UTC()
	validPort, closeValid := startTLS(makeSelfSignedTLSCert(t, nowT.Add(-24*time.Hour), nowT.Add(90*24*time.Hour)))
	defer closeValid()
	expiringPort, closeExpiring := startTLS(makeSelfSignedTLSCert(t, nowT.Add(-24*time.Hour), nowT.Add(5*24*time.Hour)))
	defer closeExpiring()
	expiredPort, closeExpired := startTLS(makeSelfSignedTLSCert(t, nowT.Add(-60*24*time.Hour), nowT.Add(-2*24*time.Hour)))
	defer closeExpired()

	setNodeEndpoints := func(eps []Endpoint) {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			d.Exec("UPDATE nodes SET endpoints_json=?,public_host='127.0.0.1' WHERE id='node_hk'", string(canonical(eps)))
		})
	}

	setNodeEndpoints([]Endpoint{
		{InboundID: "inb_ok", Protocol: "anytls", Tag: "anytls-ok", Server: "127.0.0.1", Port: validPort, SNI: "localhost"},
		{InboundID: "inb_tuic", Protocol: "tuic", Tag: "tuic-udp", Server: "127.0.0.1", Port: 8443, SNI: "localhost"},
	})
	chkOK := httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-tls-ok-000000001", ck)
	if chkOK.Code != 200 || str(object(chkOK.Body.Bytes())["status"]) != "ok" {
		t.Fatalf("expected ok TLS check, got %d %s", chkOK.Code, chkOK.Body.String())
	}

	setNodeEndpoints([]Endpoint{
		{InboundID: "inb_ok", Protocol: "anytls", Tag: "anytls-ok", Server: "127.0.0.1", Port: validPort, SNI: "localhost"},
		{InboundID: "inb_exp", Protocol: "trojan", Tag: "trojan-soon", Server: "127.0.0.1", Port: expiringPort, SNI: "localhost", TLS: boolPtr(true)},
	})
	chkExp := httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-tls-exp-00000001", ck)
	if chkExp.Code != 200 || str(object(chkExp.Body.Bytes())["status"]) != "expiring" {
		t.Fatalf("expected expiring TLS check, got %d %s", chkExp.Code, chkExp.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,severity FROM alerts WHERE dedupe_key='tls-expiry:node_hk'")
		if row == nil || str(row["state"]) != "open" || str(row["severity"]) != "medium" {
			t.Fatalf("expected medium open tls-expiry alert, got %v", row)
		}
	})

	setNodeEndpoints([]Endpoint{
		{InboundID: "inb_dead", Protocol: "anytls", Tag: "anytls-dead", Server: "127.0.0.1", Port: expiredPort, SNI: "localhost"},
	})
	chkDead := httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-tls-dead-0000001", ck)
	if chkDead.Code != 200 || str(object(chkDead.Body.Bytes())["status"]) != "expired" {
		t.Fatalf("expected expired TLS check, got %d %s", chkDead.Code, chkDead.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,severity FROM alerts WHERE dedupe_key='tls-expiry:node_hk'")
		if row == nil || str(row["state"]) != "open" || str(row["severity"]) != "high" {
			t.Fatalf("expected high open tls-expiry alert, got %v", row)
		}
	})

	// 恢复有效证书后自动解决告警
	setNodeEndpoints([]Endpoint{
		{InboundID: "inb_ok", Protocol: "anytls", Tag: "anytls-ok", Server: "127.0.0.1", Port: validPort, SNI: "localhost"},
	})
	chkRecovered := httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-tls-rec-00000001", ck)
	if chkRecovered.Code != 200 || str(object(chkRecovered.Body.Bytes())["status"]) != "ok" {
		t.Fatalf("expected recovered TLS check ok, got %d %s", chkRecovered.Code, chkRecovered.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if st := str(d.Value("SELECT state FROM alerts WHERE dedupe_key='tls-expiry:node_hk'")); st != "resolved" {
			t.Fatalf("expected tls-expiry alert resolved, got %s", st)
		}
	})
}
