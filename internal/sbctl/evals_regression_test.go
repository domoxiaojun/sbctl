package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestEvalReconcileSteadyStateZeroRewrite(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})

	for i := 0; i < 10; i++ {
		c.CreateUser("admin", "eval-rec-u-"+str(i)+"-00001", CreateUser{
			DisplayName: "稳态用户 " + str(i),
			GroupIDs:    []string{"grp_hk"},
		}, nil)
	}
	w.Step()

	// Warm publish fingerprints & live index on first reconcile.
	w.Reconcile()
	var uid string
	var revBefore int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uid = str(d.Value("SELECT id FROM users ORDER BY id LIMIT 1"))
		revBefore = integer(d.Value("SELECT publish_revision FROM subscriptions WHERE user_id=?", uid))
	})

	// Seq 1: first non-zero traffic updates userinfo header in-place WITHOUT bumping publish_revision.
	ts := now()
	snap1 := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_eval_rec",
		Seq:           1,
		StartedAt:     ts,
		SampledAt:     &ts,
		ManagedUsers:  []LedgerLocalUser{{Name: uid, Upload: "1024", Download: "4096", StartedAt: ts, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap1.Seal()
	tr.Ingest("node_hk", snap1)
	w.Reconcile()
	var revAfterFirst int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		revAfterFirst = integer(d.Value("SELECT publish_revision FROM subscriptions WHERE user_id=?", uid))
	})
	if revAfterFirst != revBefore {
		t.Fatalf("expected userinfo-only traffic update not to bump publish_revision (%d -> %d)", revBefore, revAfterFirst)
	}

	// Seq 2: steady-state traffic delta (<10 MiB threshold) must skip both publish and index.json rewrite.
	idxBefore := read(c.Settings.PublicDir + "/index.json")
	if len(idxBefore) == 0 {
		t.Fatal("expected populated public subscription index.json")
	}
	ts2 := now()
	snap2 := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_eval_rec",
		Seq:           2,
		StartedAt:     ts,
		SampledAt:     &ts2,
		ManagedUsers:  []LedgerLocalUser{{Name: uid, Upload: "2048", Download: "8192", StartedAt: ts, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap2.Seal()
	tr.Ingest("node_hk", snap2)

	w.Reconcile()
	idxAfter := read(c.Settings.PublicDir + "/index.json")
	if string(idxBefore) != string(idxAfter) {
		t.Fatal("expected steady-state Reconcile with <10 MiB delta not to rewrite index.json")
	}
}

func TestEvalConnectionRetentionCapTrimPreservesRecentDayCaches(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	nowT := time.Now().UTC().Truncate(time.Second)
	oldDay := nowT.Add(-5 * 24 * time.Hour)
	yesterday := nowT.Add(-24 * time.Hour)
	yesterdayStr := yesterday.In(trafficZone).Format(time.DateOnly)

	transaction(tr.Path, true, func(d *DB) {
		for i := 0; i < 6; i++ {
			ts := oldDay.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
			d.Exec("INSERT INTO connections(node_id,connection_id,started_at,observed_at,domain,upload,download) VALUES (?,?,?,?,?,?,?)",
				"node_hk", "old_"+str(i), ts, ts, "old.example", 100, 200)
		}
		for i := 0; i < 4; i++ {
			ts := yesterday.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
			d.Exec("INSERT INTO connections(node_id,connection_id,started_at,observed_at,domain,upload,download) VALUES (?,?,?,?,?,?,?)",
				"node_hk", "recent_"+str(i), ts, ts, "recent.example", 300, 400)
		}
	})

	// Warm yesterday's cached historical connection rollup.
	report := (Views{c.Settings}).TrafficConnections(url.Values{"from": {yesterdayStr}, "to": {yesterdayStr}, "summary_by": {"domains"}})
	if integer(report["total"]) != 4 {
		t.Fatalf("expected 4 connections for yesterday, got %v", report["total"])
	}
	countCachedForDB := func() int {
		historicalConnectionGroups.Lock()
		defer historicalConnectionGroups.Unlock()
		n := 0
		for _, entry := range historicalConnectionGroups.entries {
			if entry.dbPath == tr.Path {
				n++
			}
		}
		return n
	}
	cachedBefore := countCachedForDB()
	if cachedBefore == 0 {
		t.Fatal("expected yesterday rollup cached before cap trim")
	}

	// Trim down to 5 rows (deletes 5 of the 6 old rows from 5 days ago; yesterday untouched).
	tr.pruneConnectionHistoryWithCap(30, 5, nowT)
	transaction(tr.Path, false, func(d *DB) {
		if got := integer(d.Value("SELECT count(*) FROM connections")); got != 5 {
			t.Fatalf("expected 5 remaining rows after cap trim, got %d", got)
		}
	})

	if cachedAfter := countCachedForDB(); cachedAfter < cachedBefore {
		t.Fatalf("expected yesterday's cached connection rollup to survive trimming of 5-day-old rows (before=%d after=%d)", cachedBefore, cachedAfter)
	}
}

type recordingTransport struct {
	mu    sync.Mutex
	calls []string
}

func (r *recordingTransport) Call(n NodeConnection, body M, stats bool) M {
	r.mu.Lock()
	r.calls = append(r.calls, n.Address+":"+str(body["action"]))
	r.mu.Unlock()
	return M{"inbounds": []M{}}
}

func TestEvalSyncProtocolCatalogsSkipsPendingOutboxActiveJobAndSyncConflict(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	for _, extra := range [][2]string{
		{"node_outbox", "100.70.0.11"},
		{"node_job", "100.70.0.12"},
		{"node_conflict", "100.70.0.13"},
	} {
		host := strings.ReplaceAll(extra[0], "_", "-") + ".test"
		c.Register(M{
			"id":            extra[0],
			"name":          extra[0],
			"region":        "ap",
			"location":      "AP",
			"connection":    M{"address": extra[1]},
			"endpoints":     []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: host, Port: 443, SNI: host}},
			"template_hash": strings.Repeat("a", 64),
			"image_digest":  "sha256:" + strings.Repeat("b", 64),
			"group_id":      "grp_hk",
			"group_name":    "香港",
		})
	}
	ts := now()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES ('op_sync_1','sync_test',NULL,'sync_test','queued',10,?)", ts)
		d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,attempts,next_attempt_at) VALUES ('out_sync_1','op_sync_1','node_outbox',10,'pending',0,0)")
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES ('njob_busy','check','node_job','running','{}',?,?)", ts, ts)
		d.Exec("INSERT OR REPLACE INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,error_code,checked_at,updated_at) VALUES ('node_conflict',1,?,'e1','{}','{}','conflict',NULL,?,?)",
			strings.Repeat("a", 64), ts, ts)
	})

	rec := &recordingTransport{}
	w := NewWorker(c, rec)
	w.syncProtocolCatalogs(nil)

	rec.mu.Lock()
	defer rec.mu.Unlock()
	if len(rec.calls) != 1 || !strings.HasPrefix(rec.calls[0], "100.70.0.10:") {
		t.Fatalf("expected only idle node_hk (100.70.0.10) to refresh catalog, got calls=%v", rec.calls)
	}
}

func TestEvalMonthlyQuotaAutoResetClockLeapYearAndDeferredReenable(t *testing.T) {
	t.Parallel()
	// 1. Leap-year cycle clamping verification.
	leapFeb28 := time.Date(2028, 2, 28, 12, 0, 0, 0, trafficZone)
	leapFeb29 := time.Date(2028, 2, 29, 12, 0, 0, 0, trafficZone)
	nonLeapFeb28 := time.Date(2027, 2, 28, 12, 0, 0, 0, trafficZone)
	if got := userQuotaCycleKey(leapFeb28, 31); got != "2028-01" {
		t.Fatalf("2028-02-28 (leap year) with resetDay=31 should still be 2028-01, got %q", got)
	}
	if got := userQuotaCycleKey(leapFeb29, 31); got != "2028-02" {
		t.Fatalf("2028-02-29 (leap year) with resetDay=31 should advance to 2028-02, got %q", got)
	}
	if got := userQuotaCycleKey(nonLeapFeb28, 31); got != "2027-02" {
		t.Fatalf("2027-02-28 (non-leap year) with resetDay=31 should clamp and advance to 2027-02, got %q", got)
	}

	// 2. Deferred auto-reenable after transient maintenance node_job + injected clock expiry guard.
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})

	c.CreateUser("admin", "eval-quota-u1-00001", CreateUser{
		DisplayName:     "月度恢复用户",
		GroupIDs:        []string{"grp_hk"},
		QuotaLimitBytes: "1000",
		QuotaResetDay:   15,
	}, nil)
	c.CreateUser("admin", "eval-quota-u2-00001", CreateUser{
		DisplayName:     "已过期超额用户",
		GroupIDs:        []string{"grp_hk"},
		QuotaLimitBytes: "1000",
		QuotaResetDay:   15,
	}, nil)
	w.Step()

	var uActive, uExpired string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uActive = str(d.Value("SELECT id FROM users WHERE display_name='月度恢复用户'"))
		uExpired = str(d.Value("SELECT id FROM users WHERE display_name='已过期超额用户'"))
	})

	futureNow := time.Date(2028, 4, 15, 10, 0, 0, 0, trafficZone)
	prevCycle := "2028-03"
	ts := now()
	snap := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_eval_q",
		Seq:           1,
		StartedAt:     ts,
		SampledAt:     &ts,
		ManagedUsers: []LedgerLocalUser{
			{Name: uActive, Upload: "800", Download: "800", StartedAt: ts, Active: true},
			{Name: uExpired, Upload: "800", Download: "800", StartedAt: ts, Active: true},
		},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap.Seal()
	tr.Ingest("node_hk", snap)

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE user_management SET quota_reset_cycle=?,expires_at=? WHERE user_id=?", prevCycle, futureNow.Add(24*time.Hour).UTC().Format(time.RFC3339), uActive)
		d.Exec("UPDATE user_management SET quota_reset_cycle=?,expires_at=? WHERE user_id=?", prevCycle, futureNow.Add(-1*time.Hour).UTC().Format(time.RFC3339), uExpired)
		d.Exec("UPDATE users SET status='disabled' WHERE id IN (?,?)", uActive, uExpired)
		audit(d, "system", "quota_exceeded_user", uActive, "超额停用")
		audit(d, "system", "quota_exceeded_user", uExpired, "超额停用")
		// Active maintenance job temporarily defers auto-reenable on node_hk.
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES ('njob_maint','configure','node_hk','running','{}',?,?)", ts, ts)
	})

	rawTotals, err := loadManagedUserTotals(c.Settings.TrafficDB)
	if err != nil {
		t.Fatalf("loadManagedUserTotals: %v", err)
	}

	// First tick: quota baseline resets, but maintenance job defers auto-reenable.
	c.reconcileMonthlyUserQuotas(futureNow, rawTotals)
	if status := str((Views{c.Settings}).User(uActive)["status"]); status != "disabled" {
		t.Fatalf("expected user to stay disabled while maintenance job is active, got %s", status)
	}

	// Clear maintenance job; second tick must recover deferred auto-reenable via injected futureNow!
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE node_jobs SET state='completed' WHERE id='njob_maint'")
	})
	c.reconcileMonthlyUserQuotas(futureNow, rawTotals)
	if status := str((Views{c.Settings}).User(uActive)["status"]); status != "provisioning" {
		t.Fatalf("expected deferred auto-reenable to transition active user to provisioning, got %s", status)
	}
	if status := str((Views{c.Settings}).User(uExpired)["status"]); status != "disabled" {
		t.Fatalf("expected expired user to remain disabled under injected clock, got %s", status)
	}
}

func TestEvalBillingFractionalTimezoneAndDST(t *testing.T) {
	t.Parallel()
	// 1. DST boundary accuracy in America/Los_Angeles (2026-03-08 spring forward, 2026-11-01 fall back).
	la, err := cachedLocation("America/Los_Angeles")
	if err != nil {
		t.Fatalf("load America/Los_Angeles: %v", err)
	}
	springNow := time.Date(2026, 3, 10, 12, 0, 0, 0, la)
	sStart, sEnd := billingCycleWindowIn(springNow, 1, la)
	if sStart.Format(time.DateOnly) != "2026-03-01" || sEnd.Format(time.DateOnly) != "2026-04-01" {
		t.Fatalf("unexpected spring DST cycle window: %s .. %s", sStart, sEnd)
	}
	if gotHours := sEnd.Sub(sStart).Hours(); gotHours != 31*24-1 {
		t.Fatalf("expected March 2026 in America/Los_Angeles to have 743 hours (spring DST), got %v", gotHours)
	}
	fallNow := time.Date(2026, 11, 10, 12, 0, 0, 0, la)
	fStart, fEnd := billingCycleWindowIn(fallNow, 1, la)
	if gotHours := fEnd.Sub(fStart).Hours(); gotHours != 30*24+1 {
		t.Fatalf("expected November 2026 in America/Los_Angeles to have 721 hours (fall DST), got %v", gotHours)
	}

	// 2. Fractional-hour timezone (Asia/Kolkata UTC+5:30) marks inbound hourly billing partial.
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	kolkata, err := cachedLocation("Asia/Kolkata")
	if err != nil {
		t.Fatalf("load Asia/Kolkata: %v", err)
	}
	ref := time.Date(2026, 5, 10, 14, 0, 0, 0, kolkata)
	cfg := NodeBilling{
		QuotaBytes:     "1000000",
		ResetDay:       1,
		AccountingMode: "both",
		WarnPercent:    80,
		Source:         "inbounds",
		CycleTimezone:  "Asia/Kolkata",
	}
	ts := ref.Add(-30 * time.Minute).UTC().Format(time.RFC3339)
	snap := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_kolkata",
		Seq:           1,
		StartedAt:     ref.Add(-2 * time.Hour).UTC().Format(time.RFC3339),
		SampledAt:     &ts,
		Inbounds:      []LedgerInbound{{InboundID: "inb_1", Tag: "anytls-in", Protocol: "anytls", Upload: "500", Download: "1000", Port: 443, StartedAt: ts, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap.Seal()
	tr.Ingest("node_hk", snap)

	view := computeNodeBillingView(c.Settings, "node_hk", cfg, ref)
	if str(view["completeness"]) == "complete" {
		t.Fatalf("expected fractional-hour timezone Asia/Kolkata not to report complete hourly alignment, got %#v", view)
	}
}

func TestEvalUpdateInboundUsersLastEndpointRevokesAndGuardsErrors(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	w := NewWorker(c, &fakeTransport{})

	var inb1, inb2 string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		eps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))
		inb1, inb2 = eps[0].InboundID, eps[1].InboundID
	})

	// Create user granted only inb1 directly.
	c.CreateUser("admin", "eval-inb-u1-000001", CreateUser{
		DisplayName: "单入口用户",
		Endpoints:   []EndpointGrant{{NodeID: "node_hk", InboundID: inb1}},
	}, nil)
	c.CreateUser("admin", "eval-inb-u2-000001", CreateUser{
		DisplayName: "禁用测试用户",
		Endpoints:   []EndpointGrant{{NodeID: "node_hk", InboundID: inb2}},
	}, nil)
	w.Step()

	var u1, u2 string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		u1 = str(d.Value("SELECT id FROM users WHERE display_name='单入口用户'"))
		u2 = str(d.Value("SELECT id FROM users WHERE display_name='禁用测试用户'"))
	})

	// 1. INBOUND_NOT_GRANTABLE error guard.
	expectFault(t, "INBOUND_NOT_GRANTABLE", func() {
		c.UpdateInboundUsers("admin", "eval-inb-err-0001", "node_hk", "inb_missing", UpdateInboundUsersInput{AddUserIDs: []string{u1}})
	})

	// 2. USER_DISABLED error guard.
	u2Rev := integer((Views{c.Settings}).User(u2)["revision"])
	c.DisableUser("admin", "eval-inb-dis-u2-01", u2, DisableUser{Revision: &u2Rev, Reason: "禁用"})
	expectFault(t, "USER_DISABLED", func() {
		c.UpdateInboundUsers("admin", "eval-inb-err-0002", "node_hk", inb1, UpdateInboundUsersInput{AddUserIDs: []string{u2}})
	})

	// 3. Removing user's last remaining endpoint transitions subscription to 'revoked'.
	c.UpdateInboundUsers("admin", "eval-inb-rm-last-1", "node_hk", inb1, UpdateInboundUsersInput{RemoveUserIDs: []string{u1}, Reason: "移除唯一入口"})
	w.Step()
	var subState string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		subState = str(d.Value("SELECT state FROM subscriptions WHERE user_id=?", u1))
	})
	if subState != "revoked" {
		t.Fatalf("expected subscription state 'revoked' after removing last endpoint, got %q", subState)
	}

	// 4. NODE_DISABLED error guard.
	nVer := integer(c.NodeConfig("node_hk")["version"])
	c.DisableNode("admin", "eval-inb-dis-node1", "node_hk", NodeDisableInput{Version: &nVer, Reason: "维护"})
	expectFault(t, "NODE_DISABLED", func() {
		c.UpdateInboundUsers("admin", "eval-inb-err-0003", "node_hk", inb1, UpdateInboundUsersInput{AddUserIDs: []string{u1}})
	})
}

func TestEvalSubscriptionTransportsAndDelimiterInjection(t *testing.T) {
	t.Parallel()
	base := func(proto, id, trType, path, host, svc string) M {
		return M{
			"node_id":                "node_hk",
			"node_name":              "香港节点",
			"inbound_id":             id,
			"protocol":               proto,
			"server":                 "hk.example.test",
			"port":                   int64(443),
			"sni":                    "hk.example.test",
			"tls":                    true,
			"uuid":                   "11111111-2222-4333-8444-555555555555",
			"password":               "safe-secret-pass",
			"transport_type":         trType,
			"transport_path":         path,
			"transport_host":         host,
			"transport_service_name": svc,
		}
	}
	eps := []M{
		base("vless", "inb_ws", "ws", "/ws-path", "cdn.example.test", ""),
		base("vless", "inb_up", "httpupgrade", "/up-path", "cdn.example.test", ""),
		base("vless", "inb_vless_grpc", "grpc", "", "", "vless-svc"),
		base("vmess", "inb_grpc", "grpc", "", "", "tun-svc"),
		base("trojan", "inb_h2", "http", "/h2-path", "cdn.example.test", ""),
	}

	files, _ := renderSubscriptions(eps)
	mihomo := files["mihomo.yaml"]
	for _, want := range []string{"ws-opts", "v2ray-http-upgrade: true", "grpc-service-name: tun-svc", "h2-opts", "/ws-path", "/h2-path"} {
		if !strings.Contains(mihomo, want) {
			t.Fatalf("expected mihomo.yaml to contain %q\n%s", want, mihomo)
		}
	}
	var sbDoc M
	if err := json.Unmarshal([]byte(files["sing-box.json"]), &sbDoc); err != nil {
		t.Fatalf("invalid sing-box.json: %v", err)
	}
	rawV2, err := base64.StdEncoding.DecodeString(strings.TrimSpace(files["v2ray.txt"]))
	if err != nil {
		t.Fatalf("invalid base64 v2ray.txt: %v", err)
	}
	v2Text := string(rawV2)
	for _, want := range []string{"type=ws", "type=httpupgrade", "serviceName=vless-svc", "type=http", "vmess://"} {
		if !strings.Contains(v2Text, want) {
			t.Fatalf("expected decoded v2ray.txt to contain %q\n%s", want, v2Text)
		}
	}

	// Delimiter injection guard across critical fields.
	for _, tc := range []struct {
		field, bad string
	}{
		{"route_label", "HK=01"},
		{"server", "bad,host.test"},
		{"password", "pass;word"},
		{"transport_path", "/bad\npath"},
	} {
		injected := base("vless", "inb_bad", "ws", "/ok", "cdn.example.test", "")
		injected[tc.field] = tc.bad
		expectFault(t, "SUBSCRIPTION_INVALID", func() { renderSubscriptions([]M{injected}) })
	}
}

func TestEvalProbeNodeEndpointsSSRFBlockAndIdempotency(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	// Point node_hk TCP endpoint to loopback while keeping production allowPrivateTLSDial=false.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		eps := []Endpoint{
			{InboundID: "inb_loop", Protocol: "anytls", Tag: "anytls-in", Server: "127.0.0.1", Port: 443, SNI: "127.0.0.1"},
			{InboundID: "inb_udp", Protocol: "tuic", Tag: "tuic-in", Server: "127.0.0.1", Port: 443, SNI: "127.0.0.1"},
		}
		d.Exec("UPDATE nodes SET endpoints_json=? WHERE id='node_hk'", string(canonical(eps)))
	})

	first := c.ProbeNodeEndpoints("admin", "eval-probe-ssrf-01", "node_hk")
	if str(first["status"]) != "error" {
		t.Fatalf("expected loopback TCP probe blocked as error, got %#v", first)
	}
	entries := array(first["entries"])
	if len(entries) != 2 {
		t.Fatalf("expected 2 probe entries, got %d", len(entries))
	}
	tcpEntry := mapping(entries[0])
	if boolean(tcpEntry["reachable"]) || !strings.Contains(str(tcpEntry["error"]), "保留地址") {
		t.Fatalf("expected SSRF block message on loopback endpoint, got %#v", tcpEntry)
	}
	udpEntry := mapping(entries[1])
	if boolean(udpEntry["reachable"]) || str(udpEntry["status"]) != "error" || !strings.Contains(str(udpEntry["error"]), "保留地址") {
		t.Fatalf("expected SSRF block message on loopback QUIC UDP endpoint, got %#v", udpEntry)
	}

	// Idempotency replay returns identical checked_at timestamp without re-probing.
	second := c.ProbeNodeEndpoints("admin", "eval-probe-ssrf-01", "node_hk")
	if str(second["checked_at"]) != str(first["checked_at"]) {
		t.Fatalf("expected idempotent replay with matching checked_at, got %q vs %q", second["checked_at"], first["checked_at"])
	}
}
