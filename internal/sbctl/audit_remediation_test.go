package sbctl

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestTimezoneEmbeddedAndBillingLocations(t *testing.T) {
	t.Setenv("TZDIR", filepath.Join(t.TempDir(), "missing-tzdata"))
	for _, zone := range []string{"America/Los_Angeles", "Asia/Shanghai", "UTC"} {
		if _, err := time.LoadLocation(zone); err != nil {
			t.Fatalf("expected embedded tzdata to load %s: %v", zone, err)
		}
	}
	b := NodeBilling{
		QuotaBytes:     "1073741824",
		ResetDay:       1,
		AccountingMode: "both",
		WarnPercent:    80,
		Source:         "inbounds",
		CycleTimezone:  "America/Los_Angeles",
	}
	b.NormalizeAndValidate()
}

func TestUserQuotaTrafficFailureDoesNotZeroBaselinesOrResolveAlerts(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})

	c.CreateUser("admin", "audit-uq-create-u1-0001", CreateUser{DisplayName: "配额用户一", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "1000"}, nil)
	c.CreateUser("admin", "audit-uq-create-u2-0001", CreateUser{DisplayName: "配额用户二", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "5000"}, nil)
	w.Step()

	var u1ID, u2ID string
	var u2Key string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		u1ID = str(d.Value("SELECT id FROM users WHERE display_name='配额用户一'"))
		u2ID = str(d.Value("SELECT id FROM users WHERE display_name='配额用户二'"))
		u2Key = str(d.Value("SELECT token_hash FROM subscriptions WHERE user_id=?", u2ID))
	})
	if u1ID == "" || u2ID == "" || u2Key == "" {
		t.Fatal("expected seeded users and subscription keys")
	}

	ts := now()
	epoch := "ctr@1"
	cfgHash := strings.Repeat("c", 64)
	snap1 := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_hk",
		Seq:           1,
		StartedAt:     ts,
		SampledAt:     &ts,
		SourceEpoch:   &epoch,
		ConfigHash:    &cfgHash,
		Inbounds: []LedgerInbound{{
			InboundID: "inb_any",
			Tag:       "anytls-in",
			Protocol:  "anytls",
			Upload:    "500",
			Download:  "700",
			Port:      443,
			StartedAt: ts,
			Active:    true,
		}},
		ManagedUsers: []LedgerLocalUser{
			{Name: u1ID, Upload: "400", Download: "500", StartedAt: ts, Active: true},
			{Name: u2ID, Upload: "100", Download: "200", StartedAt: ts, Active: true},
		},
		TotalInbounds: 2,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap1.Seal()
	tr.Ingest("node_hk", snap1)

	var v1 int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		v1 = integer(d.Value("SELECT COALESCE(version,0) FROM user_management WHERE user_id=?", u1ID))
	})
	c.ResetUserQuota("admin", "audit-uq-reset-ok-0001", u1ID, ResetUserQuota{Version: &v1, Reason: "记录基线"})
	c.RefreshSubscription(u2ID)

	u2Entry := mapping(c.Public.Current()[u2Key])
	if !strings.Contains(str(u2Entry["userinfo"]), "upload=100; download=200;") {
		t.Fatalf("expected published u2 userinfo to contain upload=100; download=200;, got %q", str(u2Entry["userinfo"]))
	}

	snap2 := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_hk",
		Seq:           2,
		StartedAt:     ts,
		SampledAt:     &ts,
		SourceEpoch:   &epoch,
		ConfigHash:    &cfgHash,
		Inbounds:      snap1.Inbounds,
		ManagedUsers: []LedgerLocalUser{
			{Name: u1ID, Upload: "1600", Download: "600", StartedAt: ts, Active: true},
			{Name: u2ID, Upload: "100", Download: "200", StartedAt: ts, Active: true},
		},
		TotalInbounds: 2,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap2.Seal()
	tr.Ingest("node_hk", snap2)
	w.Reconcile()

	var u1Rev int64
	var u1MetaVer int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if str(d.Value("SELECT status FROM users WHERE id=?", u1ID)) != "disabled" {
			t.Fatal("expected quota exceeded user u1 to be disabled by Reconcile")
		}
		if str(d.Value("SELECT state FROM alerts WHERE dedupe_key=?", "user-quota:"+u1ID)) != "open" {
			t.Fatal("expected open user-quota alert for u1")
		}
		u1Rev = integer(d.Value("SELECT revision FROM users WHERE id=?", u1ID))
		u1MetaVer = integer(d.Value("SELECT COALESCE(version,0) FROM user_management WHERE user_id=?", u1ID))
	})

	// Break snapshots document inside traffic.db with updated seq so cached fingerprint invalidates and unmarshal fails.
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("UPDATE snapshots SET seq=seq+1, document='{corrupted-json' WHERE node_id='node_hk'")
	})

	expectFault(t, "TRAFFIC_UNAVAILABLE", func() {
		c.ResetUserQuota("admin", "audit-uq-reset-fail-0001", u1ID, ResetUserQuota{Version: &u1MetaVer, Reason: "故障保护"})
	})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT upload_offset,download_offset FROM user_quota_baselines WHERE user_id=?", u1ID)
		if row == nil || str(row["upload_offset"]) != "400" || str(row["download_offset"]) != "500" {
			t.Fatalf("baseline corrupted on traffic failure: %#v", row)
		}
	})

	expectFault(t, "TRAFFIC_UNAVAILABLE", func() {
		c.EnableUser("admin", "audit-uq-enable-fail-0001", u1ID, EnableUser{Revision: &u1Rev, Reason: "故障保护"})
	})

	w.Reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if str(d.Value("SELECT state FROM alerts WHERE dedupe_key=?", "user-quota:"+u1ID)) != "open" {
			t.Fatal("Reconcile must not resolve user-quota alert when traffic.db is unreadable")
		}
		if str(d.Value("SELECT status FROM users WHERE id=?", u2ID)) == "disabled" {
			t.Fatal("Reconcile must not disable active user u2 on transient traffic failure")
		}
	})

	c.EditUser("admin", "audit-uq-edit-nonzero-0001", u1ID, UserMetadata{
		Version:         &u1MetaVer,
		DisplayName:     "配额用户一",
		Note:            "keep alert",
		QuotaLimitBytes: "2000",
	})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if str(d.Value("SELECT state FROM alerts WHERE dedupe_key=?", "user-quota:"+u1ID)) != "open" {
			t.Fatal("EditUser with non-zero quota must not resolve alert when traffic.db is unreadable")
		}
	})

	c.RefreshSubscription(u2ID)
	u2EntryAfter := mapping(c.Public.Current()[u2Key])
	if !strings.Contains(str(u2EntryAfter["userinfo"]), "upload=100; download=200;") {
		t.Fatalf("expected RefreshSubscription to preserve existing upload/download on traffic failure, got %q", str(u2EntryAfter["userinfo"]))
	}

	nextVer := u1MetaVer + 1
	c.EditUser("admin", "audit-uq-edit-zero-0001", u1ID, UserMetadata{
		Version:         &nextVer,
		DisplayName:     "配额用户一",
		Note:            "clear quota",
		QuotaLimitBytes: "0",
	})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if str(d.Value("SELECT state FROM alerts WHERE dedupe_key=?", "user-quota:"+u1ID)) != "resolved" {
			t.Fatal("EditUser clearing quota_limit_bytes=0 should still resolve user-quota alert")
		}
	})

	// Restore valid snapshot document with higher seq and verify fingerprint cache invalidates cleanly.
	snap3 := snap2
	snap3.Seq = 4
	snap3.ManagedUsers = []LedgerLocalUser{
		{Name: u1ID, Upload: "1600", Download: "600", StartedAt: ts, Active: true},
		{Name: u2ID, Upload: "300", Download: "400", StartedAt: ts, Active: true},
	}
	snap3.Seal()
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("UPDATE snapshots SET seq=?,checksum=?,document=? WHERE node_id='node_hk'", snap3.Seq, snap3.Checksum, string(canonical(snap3)))
	})
	loaded, err := loadManagedUserTotals(c.Settings.TrafficDB)
	if err != nil {
		t.Fatalf("expected recovered traffic.db to load cleanly, got %v", err)
	}
	if loaded[u2ID].Upload.String() != "300" || loaded[u2ID].Download.String() != "400" {
		t.Fatalf("expected updated cache totals 300/400, got %s/%s", loaded[u2ID].Upload.String(), loaded[u2ID].Download.String())
	}
}

func TestAgentPeerRejectsProxiedAndSpoofedLoopbackRequests(t *testing.T) {
	t.Parallel()
	doRegister := func(h http.Handler, remoteAddr string, hdrs map[string]string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/register", strings.NewReader("{}"))
		req.RemoteAddr = remoteAddr
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var body M
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, str(body["code"])
	}

	cNoProxy := testControl(t)
	cNoProxy.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	hNoProxy := API(cNoProxy)

	for _, tc := range []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		wantReject bool
	}{
		{"loopback with XFF rejected", "127.0.0.1:1234", map[string]string{"X-Forwarded-For": "203.0.113.5"}, true},
		{"loopback with X-Real-IP rejected", "127.0.0.1:1234", map[string]string{"X-Real-IP": "203.0.113.5"}, true},
		{"loopback with Forwarded rejected", "127.0.0.1:1234", map[string]string{"Forwarded": "for=100.70.0.10"}, true},
		{"direct loopback allowed", "127.0.0.1:1234", nil, false},
		{"direct tailnet allowed", "100.70.0.10:1234", nil, false},
	} {
		status, code := doRegister(hNoProxy, tc.remoteAddr, tc.headers)
		rejected := status == 403 && code == "AGENT_ORIGIN_REJECTED"
		if rejected != tc.wantReject {
			t.Fatalf("%s: status=%d code=%s (wantReject=%v)", tc.name, status, code, tc.wantReject)
		}
	}

	cProxy := testControl(t)
	cProxy.Settings.TrustedProxies = []string{"172.18.0.1"}
	cProxy.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	hProxy := API(cProxy)

	for _, tc := range []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		wantReject bool
	}{
		{"trusted proxy without headers rejected", "172.18.0.1:1234", nil, true},
		{"trusted proxy with public XFF rejected", "172.18.0.1:1234", map[string]string{"X-Forwarded-For": "203.0.113.5"}, true},
		{"trusted proxy with loopback XFF rejected", "172.18.0.1:1234", map[string]string{"X-Forwarded-For": "127.0.0.1"}, true},
		{"trusted proxy with only X-Real-IP rejected", "172.18.0.1:1234", map[string]string{"X-Real-IP": "100.70.0.10"}, true},
		{"trusted proxy with tailnet XFF allowed", "172.18.0.1:1234", map[string]string{"X-Forwarded-For": "100.70.0.10"}, false},
		{"direct tailnet peer allowed", "100.70.0.10:1234", nil, false},
	} {
		status, code := doRegister(hProxy, tc.remoteAddr, tc.headers)
		rejected := status == 403 && code == "AGENT_ORIGIN_REJECTED"
		if rejected != tc.wantReject {
			t.Fatalf("%s: status=%d code=%s (wantReject=%v)", tc.name, status, code, tc.wantReject)
		}
	}
}

func TestMultiGroupNodeMetadataPreservesMemberships(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO groups VALUES ('grp_vip','VIP 分组')")
		d.Exec("INSERT INTO group_nodes VALUES ('grp_vip','node_hk')")
	})

	cfg := c.NodeConfig("node_hk")
	var draft NodeDraft
	decode(canonical(cfg["draft"]), &draft)
	draft.Name = "香港多组节点"
	draft.Location = "香港沙田"
	draft.GroupID = "grp_hk"
	draft.GroupName = "香港"
	c.UpdateNodeLabels("admin", "audit-mg-save-0001", "node_hk", integer(cfg["version"]), draft)

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rows := d.Rows("SELECT group_id FROM group_nodes WHERE node_id='node_hk' ORDER BY group_id")
		if len(rows) != 2 || str(rows[0]["group_id"]) != "grp_hk" || str(rows[1]["group_id"]) != "grp_vip" {
			t.Fatalf("expected both grp_hk and grp_vip preserved, got %#v", rows)
		}
		if str(d.Value("SELECT name FROM nodes WHERE id='node_hk'")) != "香港多组节点" {
			t.Fatal("expected updated node name")
		}
	})

	cfg2 := c.NodeConfig("node_hk")
	draft.GroupID = "grp_other"
	draft.GroupName = "其他组"
	expectFault(t, "GROUP_IN_USE", func() {
		c.UpdateNodeLabels("admin", "audit-mg-conflict-0001", "node_hk", integer(cfg2["version"]), draft)
	})

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM group_nodes WHERE node_id='node_hk'")
	})
	noGroupCfg := c.NodeConfig("node_hk")
	if noGroupCfg["draft"] == nil {
		t.Fatal("expected NodeConfig to handle node without group rows")
	}
}

func TestSaveNodeRoutesRejectsEqualsInRouteLabel(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	var inboundID string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		eps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))
		inboundID = eps[0].InboundID
	})
	expectFault(t, "INVALID_REQUEST", func() {
		c.SaveNodeRoutes("admin", "audit-route-eq-0001", "node_hk", SaveNodeRoutesInput{
			Routes: []NodeRouteItem{{InboundID: inboundID, RouteLabel: "HK=01"}},
		})
	})
	saved := c.SaveNodeRoutes("admin", "audit-route-ok-0001", "node_hk", SaveNodeRoutesInput{
		Routes: []NodeRouteItem{{InboundID: inboundID, RouteLabel: "HK-IEPL-01"}},
	})
	if len(saved["routes"].([]M)) != 1 {
		t.Fatalf("expected 1 saved route, got %#v", saved["routes"])
	}
}

func TestPaginateSortByBytesForNodesAndUsers(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Register(M{
		"id":            "node_jp",
		"name":          "日本",
		"region":        "jp",
		"location":      "东京",
		"connection":    M{"address": "100.70.0.11"},
		"endpoints":     []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: "jp.example.test", Port: 443, SNI: "jp.example.test"}},
		"template_hash": strings.Repeat("c", 64),
		"image_digest":  "sha256:" + strings.Repeat("d", 64),
		"group_id":      "grp_jp",
		"group_name":    "日本",
	})
	markTestEndpointsVerified(c)

	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})
	c.CreateUser("admin", "audit-sort-u1-0001", CreateUser{DisplayName: "低流量用户", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "100000"}, nil)
	c.CreateUser("admin", "audit-sort-u2-0001", CreateUser{DisplayName: "高流量用户", GroupIDs: []string{"grp_jp"}, QuotaLimitBytes: "100000"}, nil)
	w.Step()

	var uLow, uHigh string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uLow = str(d.Value("SELECT id FROM users WHERE display_name='低流量用户'"))
		uHigh = str(d.Value("SELECT id FROM users WHERE display_name='高流量用户'"))
	})

	ts := now()
	epoch := "ctr@1"
	cfgHash := strings.Repeat("e", 64)
	sHK := Snapshot{
		SchemaVersion: 1, NodeID: "node_hk", LedgerID: "ledger_hk", Seq: 1,
		StartedAt: ts, SampledAt: &ts, SourceEpoch: &epoch, ConfigHash: &cfgHash,
		Inbounds:      []LedgerInbound{{InboundID: "inb_hk", Tag: "anytls-in", Protocol: "anytls", Upload: "100", Download: "200", Port: 443, StartedAt: ts, Active: true}},
		ManagedUsers:  []LedgerLocalUser{{Name: uLow, Upload: "100", Download: "200", StartedAt: ts, Active: true}},
		TotalInbounds: 1, Quality: DataQuality{Integrity: "ok"},
	}
	sHK.Seal()
	tr.Ingest("node_hk", sHK)

	sJP := Snapshot{
		SchemaVersion: 1, NodeID: "node_jp", LedgerID: "ledger_jp", Seq: 1,
		StartedAt: ts, SampledAt: &ts, SourceEpoch: &epoch, ConfigHash: &cfgHash,
		Inbounds:      []LedgerInbound{{InboundID: "inb_jp", Tag: "anytls-in", Protocol: "anytls", Upload: "5000", Download: "6000", Port: 443, StartedAt: ts, Active: true}},
		ManagedUsers:  []LedgerLocalUser{{Name: uHigh, Upload: "2000", Download: "3000", StartedAt: ts, Active: true}},
		TotalInbounds: 1, Quality: DataQuality{Integrity: "ok"},
	}
	sJP.Seal()
	tr.Ingest("node_jp", sJP)

	v := Views{c.Settings}
	userPage := Paginate(v.Users(), Filters{Sort: "bytes", Page: 1, PageSize: 10})
	userItems := userPage["items"].([]M)
	if len(userItems) != 2 || str(userItems[0]["id"]) != uHigh || str(userItems[1]["id"]) != uLow {
		t.Fatalf("unexpected users bytes sort order: %#v", userItems)
	}
	nodePage := Paginate(v.Nodes(), Filters{Sort: "bytes", Page: 1, PageSize: 10})
	nodeItems := nodePage["items"].([]M)
	if len(nodeItems) != 2 || str(nodeItems[0]["id"]) != "node_jp" || str(nodeItems[1]["id"]) != "node_hk" {
		t.Fatalf("unexpected nodes bytes sort order: %#v", nodeItems)
	}
}

func TestServingGracefulShutdownCancelsLiveSSE(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "AuditSsePass!2026")
	tok, _ := Login(c.Settings, "admin", "AuditSsePass!2026", "test")

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		serving(ctx, addr, API(c))
	}()

	var resp *http.Response
	client := &http.Client{}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		req, _ := http.NewRequest(http.MethodGet, "http://"+addr+"/api/v1/traffic/live/stream", nil)
		req.AddCookie(&http.Cookie{Name: CookieName, Value: tok})
		resp, err = client.Do(req)
		if err == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("failed to connect to SSE endpoint: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("unexpected SSE response status=%d type=%q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("serving did not shut down within 2s with live SSE connection open")
	}
}

func TestAlertWebhookDeliversUserQuotaCategory(t *testing.T) {
	t.Parallel()
	var received M
	var mu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body M
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			w.WriteHeader(400)
			return
		}
		mu.Lock()
		received = body
		mu.Unlock()
		w.WriteHeader(200)
		_, _ = w.Write([]byte("ok"))
	}))
	defer srv.Close()

	c := testControl(t)
	c.Settings.AlertWebhookURL = srv.URL
	c.Settings.AlertWebhookFormat = "json"
	hook := newAlertWebhook(c.Settings)
	hook.client.Transport = srv.Client().Transport
	hook.configure()

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		alert(d, "user-quota:usr_test", "用户流量配额已用尽", "detail", "high", "")
	})
	if !hook.step(context.Background()) {
		t.Fatal("expected webhook step to deliver user-quota event")
	}
	mu.Lock()
	gotType := str(received["type"])
	mu.Unlock()
	if gotType != "user-quota" {
		t.Fatalf("expected webhook type 'user-quota', got %q (%#v)", gotType, received)
	}
}

func TestRetryNodeJobIdempotencyAndStateCheck(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "RetryJobPass!2026")
	h := API(c)

	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", strings.NewReader(`{"login_name":"admin","password":"RetryJobPass!2026"}`))
	loginReq.Header.Set("Origin", "https://admin.test")
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != 200 {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var sessionBody M
	_ = json.Unmarshal(loginRec.Body.Bytes(), &sessionBody)
	csrf := str(sessionBody["csrf_token"])
	var sessionCookie *http.Cookie
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == CookieName {
			sessionCookie = ck
			break
		}
	}
	if sessionCookie == nil || csrf == "" {
		t.Fatal("missing session cookie or CSRF token")
	}

	ts := now()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES ('njob_done','check','node_hk','completed','{}',?,?)", ts, ts)
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,error_code,message,input_json,created_at,updated_at) VALUES ('njob_fail','check','node_hk','failed','ERR','failed','{}',?,?)", ts, ts)
	})

	callRetry := func(jobID, idemKey string) (int, M) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/node-jobs/"+jobID+"/retry", nil)
		req.Header.Set("Origin", "https://admin.test")
		req.Header.Set("X-CSRF-Token", csrf)
		if idemKey != "" {
			req.Header.Set("Idempotency-Key", idemKey)
		}
		req.AddCookie(sessionCookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out M
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}

	if st, body := callRetry("njob_fail", ""); st != 400 || str(body["code"]) != "KEY_REQUIRED" {
		t.Fatalf("expected 400 KEY_REQUIRED, got %d %#v", st, body)
	}
	if st, body := callRetry("njob_done", "retry-done-000001"); st != 409 || str(body["code"]) != "JOB_NOT_FAILED" {
		t.Fatalf("expected 409 JOB_NOT_FAILED for completed job, got %d %#v", st, body)
	}
	if st, body := callRetry("njob_fail", "retry-idemp-key-01"); st != 202 || str(body["job_id"]) != "njob_fail" {
		t.Fatalf("expected 202 for failed job retry, got %d %#v", st, body)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if str(d.Value("SELECT state FROM node_jobs WHERE id='njob_fail'")) != "queued" {
			t.Fatal("expected njob_fail state to become queued")
		}
	})
	if st, body := callRetry("njob_fail", "retry-idemp-key-01"); st != 202 || str(body["job_id"]) != "njob_fail" {
		t.Fatalf("expected idempotent 202 replay even after queued transition, got %d %#v", st, body)
	}
	if st, body := callRetry("njob_fail", "retry-idemp-key-02"); st != 409 || str(body["code"]) != "JOB_NOT_FAILED" {
		t.Fatalf("expected new key on non-failed job to return 409 JOB_NOT_FAILED, got %d %#v", st, body)
	}
}

func TestPublicStorePeriodicAccessPrune(t *testing.T) {
	dir := t.TempDir()
	store := PublicStore{Root: filepath.Join(dir, "subscriptions"), AccessDir: filepath.Join(dir, "access")}
	tok := strings.Repeat("a", 48)
	key := hash([]byte(tok))
	store.Publish(key, 1, map[string]string{
		"surge.conf":  "surge-body",
		"mihomo.yaml": "proxies: []",
	})

	orphan1 := filepath.Join(store.AccessDir, hash([]byte("orphan-1"))+".jsonl")
	if err := os.MkdirAll(store.AccessDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(orphan1, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}

	store.RecordAccess(tok, "1.1.1.1", "ua", "sing-box.json", "ok")
	if exists(orphan1) {
		t.Fatal("expected orphan1 to be pruned on initial access log creation")
	}

	orphan2 := filepath.Join(store.AccessDir, hash([]byte("orphan-2"))+".jsonl")
	if err := os.WriteFile(orphan2, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	accessPruneMu.Lock()
	accessPruneAt[store.accessDir()] = time.Now().Add(-11 * time.Minute)
	accessPruneMu.Unlock()

	store.RecordAccess(tok, "2.2.2.2", "ua", "sing-box.json", "ok")
	if exists(orphan2) {
		t.Fatal("expected orphan2 to be pruned periodically when accessPruneInterval elapsed")
	}
}

func TestPooledDBConcurrentEvictionSafety(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	n := maxPooledDatabases + 4
	paths := make([]string, n)
	for i := range paths {
		p := filepath.Join(dir, fmt.Sprintf("ctrl-%d.db", i))
		initialize(p, "control")
		paths[i] = p
	}

	var wg sync.WaitGroup
	for g := range 6 {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			for step := range 24 {
				p := paths[(workerID*7+step)%len(paths)]
				if step%4 == 0 {
					transaction(p, true, func(d *DB) {
						putMeta(d, fmt.Sprintf("k-%d", workerID), fmt.Sprint(step))
					})
				} else {
					transaction(p, false, func(d *DB) {
						_ = d.Value("SELECT value FROM meta WHERE key='schema_version'")
					})
				}
				if step%9 == 0 {
					invalidatePooledDB(p)
				}
			}
		}(g)
	}
	wg.Wait()
}
