package sbctl

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPreflightInterfaceBillingExcludesSplitDays(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{Path: c.Settings.TrafficDB}
	tr.Initialize()
	cfg := NodeBilling{QuotaBytes: "1000", ResetDay: 1, CycleTimezone: "UTC", Source: "host_interface"}
	transaction(c.Settings.ControlDB, true, func(d *DB) { saveNodeBilling(d, "node_hk", &cfg) })
	// Both deltas are in the same UTC+8 day bucket, on opposite sides of UTC midnight.
	reset := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	sample := func(at time.Time, rx string) {
		t.Helper()
		if tr.receiveHostInterface("node_hk", M{"name": "eth0", "boot_id": ifaceTestBoot, "ifindex": 1, "sampled_at": at, "rx_bytes": rx, "tx_bytes": "0"}, at) != "recorded" {
			t.Fatal("sample rejected")
		}
	}
	sample(reset.Add(-2*time.Minute), "0")
	sample(reset.Add(-time.Minute), "1200")
	sample(reset.Add(time.Minute), "1250")
	q := url.Values{"node": {"node_hk"}}
	nowTime := reset.Add(time.Minute)
	first := computeNodeBillingView(c.Settings, "node_hk", cfg, nowTime)
	panel := Views{c.Settings}.hostInterface(q, nowTime)
	if first["completeness"] != "unavailable" || first["state"] != "unknown" || first["used_bytes"] != "0" || panel["cycle_rx_bytes"] != nil || panel["cycle_coverage"] != "unavailable" {
		t.Errorf("ambiguous day charged as current cycle: bill=%v, panel=%v", first, panel)
	}

	// A separate regular day and an interior midnight interval belong to March only.
	midnight := time.Date(2026, 3, 2, 0, 0, 0, 0, trafficZone)
	sample(midnight.Add(-time.Second), "1500")
	sample(midnight.Add(time.Second), "1520")
	sample(midnight.Add(2*time.Second), "1550")
	nowTime = midnight.Add(2 * time.Second)
	bill := computeNodeBillingView(c.Settings, "node_hk", cfg, nowTime)
	panel = Views{c.Settings}.hostInterface(q, nowTime)
	if bill["completeness"] != "partial" || bill["used_bytes"] != "50" || panel["cycle_coverage"] != "partial" || panel["cycle_rx_bytes"] != "50" {
		t.Errorf("bill and panel must include only attributable deltas: bill=%v, panel=%v", bill, panel)
	}
	if panel["history_to"] != "2026-03-02" || len(array(panel["days"])) != 2 {
		t.Errorf("daily history must still use UTC+8: %v", panel)
	}
	// Historical cycles must not charge the ambiguous day on either side of the boundary.
	nowTime = reset.AddDate(0, 1, 1)
	feb := computeCycleBillingView(c.Settings, "node_hk", cfg, reset.AddDate(0, -1, 0), reset, time.UTC, nowTime)
	mar := computeCycleBillingView(c.Settings, "node_hk", cfg, reset, reset.AddDate(0, 1, 0), time.UTC, nowTime)
	if feb["used_bytes"] != "0" || feb["completeness"] != "unavailable" || mar["used_bytes"] != "50" || mar["completeness"] != "partial" {
		t.Errorf("overlapping cycles duplicated boundary traffic: Feb=%v Mar=%v", feb, mar)
	}
}

func TestPreflightDrainIgnoresLostTelemetry(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{Path: c.Settings.TrafficDB}
	tr.Initialize()
	at := time.Now().UTC()
	cfg := NodeBilling{QuotaBytes: "1000", ResetDay: at.In(trafficZone).AddDate(0, 0, -5).Day(), Source: "host_interface", AutoDrainPercent: 90}
	save := func() { transaction(c.Settings.ControlDB, true, func(d *DB) { saveNodeBilling(d, "node_hk", &cfg) }) }
	save()
	sample := func(name string, when time.Time, rx string) {
		t.Helper()
		if tr.receiveHostInterface("node_hk", M{"name": name, "boot_id": ifaceTestBoot, "ifindex": 1, "sampled_at": when, "rx_bytes": rx, "tx_bytes": "0"}, when) != "recorded" {
			t.Fatal("sample rejected")
		}
	}
	sample("eth0", at.Add(-10*time.Second), "0")
	sample("eth0", at.Add(-8*time.Second), "950")
	w := NewWorker(c, &fakeTransport{})
	check := func(stage string, drained bool) {
		t.Helper()
		w.Reconcile()
		view := Views{c.Settings}.Node("node_hk")
		if boolean(view["enabled"]) == drained || boolean(mapping(view["billing"])["auto_drained"]) != drained {
			t.Fatalf("%s: enabled=%v billing=%v", stage, view["enabled"], view["billing"])
		}
	}
	check("threshold", true)
	sample("ens3", at.Add(-6*time.Second), "10")
	check("no measured interval on replacement interface", true)
	sample("ens3", at.Add(-4*time.Second), "11")
	check("incomplete telemetry below threshold in unchanged cycle", true)
	cfg.AutoDrainPercent = 0
	save()
	check("operator disabled automatic drain", false)
}

func TestPreflightResumeRequiresNewCycleMeasurementOrOperator(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{Path: c.Settings.TrafficDB}
	tr.Initialize()
	at := time.Now().UTC()
	cfg := NodeBilling{QuotaBytes: "1000", ResetDay: at.In(trafficZone).AddDate(0, 0, -5).Day(), Source: "host_interface", AutoDrainPercent: 90}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		saveNodeBilling(d, "node_hk", &cfg)
		d.Exec("UPDATE node_billing SET auto_drained=1 WHERE node_id='node_hk'")
		d.Exec("UPDATE nodes SET enabled=0 WHERE id='node_hk'")
	})
	start, _ := billingCycleWindow(at, cfg.ResetDay)
	prior := computeNodeBillingView(c.Settings, "node_hk", cfg, start.Add(-time.Minute))
	prior["used_bytes"] = "950"
	evidence := string(canonical(drainEvidence(prior)))
	current := computeNodeBillingView(c.Settings, "node_hk", cfg, at)
	if canResumeBilling(current, evidence) {
		t.Fatal("missing data cannot release a pause on rollover")
	}
	// Keep both observations in the same UTC+8 bucket when the test runs at midnight.
	for _, offset := range []time.Duration{0, time.Millisecond} {
		when := at.Add(offset)
		if tr.receiveHostInterface("node_hk", M{"name": "eth0", "boot_id": ifaceTestBoot, "ifindex": 1, "sampled_at": when, "rx_bytes": "500", "tx_bytes": "100"}, when) != "recorded" {
			t.Fatal("sample rejected")
		}
	}
	current = computeNodeBillingView(c.Settings, "node_hk", cfg, at.Add(time.Millisecond))
	if current["used_bytes"] != "0" || current["completeness"] == "unavailable" || !canResumeBilling(current, evidence) || canResumeBilling(current, "") {
		t.Fatal("measured zero should restore only a known prior-cycle pause", current)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) { putMeta(d, "auto-drain:node_hk", evidence) })
	NewWorker(c, &fakeTransport{}).Reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT enabled FROM nodes WHERE id='node_hk'")) != 1 || d.Value("SELECT value FROM meta WHERE key='auto-drain:node_hk'") != nil {
			t.Fatal("new cycle with measured zero did not atomically resume and clear prior proof")
		}
	})
}

func TestPreflightMissingQuotaLedgerPreservesBaselineAndPublication(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	if totals, err := loadManagedUserTotals(tr.Path); err != nil || len(totals) != 0 {
		t.Fatal("initialized empty ledger should be readable", err)
	}
	if _, err := loadManagedUserTotals(c.Settings.ControlDB); err == nil {
		t.Fatal("wrong database must not be interpreted as empty traffic")
	}
	c.CreateUser("admin", "traffic-quota-ledger-create", CreateUser{DisplayName: "采样缺失", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "10000"}, nil)
	w := NewWorker(c, &fakeTransport{})
	w.Step()
	user := Views{c.Settings}.Users()[0]
	id, ver := str(user["id"]), integer(user["metadata_version"])
	var sub string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		sub = str(d.Value("SELECT token_hash FROM subscriptions WHERE user_id=?", id))
	})
	report := func(seq int64, up string) {
		s := historySnapshot(seq, now(), up, "8")
		s.ManagedUsers = []LedgerLocalUser{{Name: id, Upload: up, Download: "8", Active: true, StartedAt: s.StartedAt}}
		s.Seal()
		tr.Ingest("node_hk", s)
	}
	report(1, "100")
	reset := ResetUserQuota{Version: &ver, Reason: "初始基线"}
	const key = "traffic-quota-ledger-reset"
	result := c.ResetUserQuota("admin", key, id, reset)
	next := integer(result["version"])
	report(2, "150")
	c.RefreshSubscription(id)
	published := str(mapping(c.Public.Current()[sub])["userinfo"])
	if !strings.Contains(published, "upload=50;") {
		t.Fatalf("expected delta, got %s", published)
	}
	c.Settings.TrafficDB = tr.Path + ".absent"
	if view := (Views{c.Settings}).User(id); view["quota_state"] != "unknown" {
		t.Fatalf("missing ledger reported as %v", view["quota_state"])
	}
	if replay := c.ResetUserQuota("admin", key, id, reset); integer(replay["version"]) != next {
		t.Fatal("successful retry lost its receipt")
	}
	expectFault(t, "TRAFFIC_UNAVAILABLE", func() {
		c.ResetUserQuota("admin", "traffic-quota-ledger-retry", id, ResetUserQuota{Version: &next, Reason: "缺库保护"})
	})
	c.RefreshSubscription(id)
	if got := str(mapping(c.Public.Current()[sub])["userinfo"]); got != published {
		t.Fatalf("missing ledger replaced published counters: %s", got)
	}
	c.Settings.TrafficDB = tr.Path
	if view := (Views{c.Settings}).User(id); view["quota_used_bytes"] != "50" || view["quota_state"] != "normal" {
		t.Fatalf("lost baseline after recovery: %v", view)
	}
}
