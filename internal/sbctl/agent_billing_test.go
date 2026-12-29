package sbctl

import (
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNodeBillingCycleClampingModesAndThresholdAlerts(t *testing.T) {
	t.Parallel()
	// Reset day 31 clamps cleanly across February (non-leap & leap) and 30-day months.
	febNonLeap := time.Date(2026, 2, 10, 12, 0, 0, 0, trafficZone)
	start, end := billingCycleWindow(febNonLeap, 31)
	if start.Format(time.DateOnly) != "2026-01-31" || end.Format(time.DateOnly) != "2026-02-28" {
		t.Fatalf("unexpected non-leap Feb window: %s -> %s", start.Format(time.DateOnly), end.Format(time.DateOnly))
	}
	febLeap := time.Date(2028, 2, 29, 0, 0, 0, 0, trafficZone)
	start2, end2 := billingCycleWindow(febLeap, 31)
	if start2.Format(time.DateOnly) != "2028-02-29" || end2.Format(time.DateOnly) != "2028-03-31" {
		t.Fatalf("unexpected leap Feb reset day window: %s -> %s", start2.Format(time.DateOnly), end2.Format(time.DateOnly))
	}

	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	t0 := time.Now().UTC().Add(-30 * time.Second).Format(time.RFC3339Nano)
	t1 := time.Now().UTC().Format(time.RFC3339Nano)
	epoch := "e1"
	cfgHash := strings.Repeat("c", 64)
	s1 := Snapshot{SchemaVersion: 1, NodeID: "node_hk", LedgerID: "led_bill", Seq: 1, StartedAt: t0, SampledAt: &t0, SourceEpoch: &epoch, ConfigHash: &cfgHash, Inbounds: []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Port: 443, Upload: "0", Download: "0", StartedAt: t0, Active: true}}, Quality: DataQuality{Integrity: "ok"}}
	s1.Seal()
	tr.Ingest("node_hk", s1)
	s2 := Snapshot{SchemaVersion: 1, NodeID: "node_hk", LedgerID: "led_bill", Seq: 2, StartedAt: t0, SampledAt: &t1, SourceEpoch: &epoch, ConfigHash: &cfgHash, Inbounds: []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Port: 443, Upload: "300", Download: "600", StartedAt: t0, Active: true}}, Quality: DataQuality{Integrity: "ok"}}
	s2.Seal()
	tr.Ingest("node_hk", s2)

	for _, tc := range []struct {
		mode     string
		expected string
		state    string
	}{
		{"both", "900", "warning"},
		{"download_only", "600", "unknown"},
		{"upload_only", "300", "unknown"},
		{"max_direction", "600", "unknown"},
	} {
		view := computeNodeBillingView(c.Settings, "node_hk", NodeBilling{QuotaBytes: "1000", ResetDay: 1, AccountingMode: tc.mode, WarnPercent: 80}, time.Now())
		if str(view["used_bytes"]) != tc.expected || str(view["state"]) != tc.state {
			t.Fatalf("mode %s expected used=%s state=%s, got %v", tc.mode, tc.expected, tc.state, view)
		}
	}

	// Reconcile emits warning alert at 90% and critical alert when exceeded.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		b := &NodeBilling{QuotaBytes: "1000", ResetDay: 1, AccountingMode: "both", WarnPercent: 80}
		saveNodeBilling(d, "node_hk", b)
	})
	w := NewWorker(c, &fakeTransport{})
	w.Reconcile()
	var sev string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		sev = str(d.Value("SELECT severity FROM alerts WHERE dedupe_key='billing:node_hk' AND state='open'"))
	})
	if sev != "medium" {
		t.Fatalf("expected medium billing alert, got %q", sev)
	}

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		b := &NodeBilling{QuotaBytes: "800", ResetDay: 1, AccountingMode: "both", WarnPercent: 80}
		saveNodeBilling(d, "node_hk", b)
	})
	w.Reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		sev = str(d.Value("SELECT severity FROM alerts WHERE dedupe_key='billing:node_hk' AND state='open'"))
	})
	if sev != "high" {
		t.Fatalf("expected high billing alert when quota exceeded, got %q", sev)
	}
	c.Settings.TrafficSnapshot = filepath.Join(t.TempDir(), "no-history.json")
	empty := computeNodeBillingView(c.Settings, "node_hk", NodeBilling{QuotaBytes: "800", ResetDay: 1, AccountingMode: "both", WarnPercent: 80}, time.Now())
	if empty["state"] != "unknown" || empty["completeness"] != "unavailable" {
		t.Fatalf("missing quota coverage: %v", empty)
	}
	w.Reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.Value("SELECT state FROM alerts WHERE dedupe_key='billing:node_hk'") != "open" {
			t.Fatal("missing usage must preserve the previous quota alert")
		}
	})
	day := time.Date(2026, 1, 1, 0, 0, 0, 0, trafficZone)
	end = day.Add(time.Hour)
	atomicWrite(historyPath(c.Settings.TrafficSnapshot, "node_hk", day.Format(time.DateOnly)), canonical(M{"from": day, "to": end, "inbounds": M{}}), 0644)
	zero := computeNodeBillingView(c.Settings, "node_hk", NodeBilling{QuotaBytes: "800", ResetDay: 1, AccountingMode: "both", WarnPercent: 80}, end)
	if zero["state"] != "normal" || zero["completeness"] != "complete" || zero["used_bytes"] != "0" {
		t.Fatalf("complete measured zero: %v", zero)
	}
}

func TestLiveCoverageUsesNodeTimeAndPreservesMeasuredZero(t *testing.T) {
	t.Parallel()
	h := NewAgentHub()
	at := time.Now().UTC().Add(-time.Second)
	sample := func(t time.Time, rate int) M {
		return M{"sampled_at": t.Format(time.RFC3339Nano), "upload_bps": rate, "download_bps": 0, "active_connections": 0}
	}
	ids := []string{"missing", "delayed", "idle"}
	h.updateLive("missing", M{}, 4, "config", true)
	h.updateLive("delayed", sample(at.Add(-10*time.Minute), 73), 0, "", false)
	h.updateLive("idle", sample(at, 0), 0, "", false)
	full := h.LiveSnapshot(ids)
	if full["fresh_node_count"] != 1 || full["expected_node_count"] != 3 || integer(full["upload_bps"]) != 0 || full["sampled_at"] != at.Format(time.RFC3339Nano) {
		t.Fatalf("fleet zero with partial coverage: %v", full)
	}
	if seq, _, _, ext := h.ObservedConfigEvent("missing"); seq != 4 || !ext {
		t.Fatal("config event was lost without a live sample")
	}
	row := mapping(array(h.LiveSnapshot([]string{"idle"})["nodes"])[0])
	if !boolean(row["fresh"]) || !stamp(str(row["received_at"])).After(at) {
		t.Fatalf("node clocks: %v", row)
	}
	for _, invalid := range []M{sample(at, 99), sample(at.Add(-time.Second), 99), sample(at.Add(time.Hour), 99), {"sampled_at": now(), "upload_bps": 0}, sample(at.Add(time.Millisecond), -1)} {
		h.updateLive("idle", invalid, 0, "", false)
	}
	filtered := h.LiveSnapshot([]string{"idle"})
	row = mapping(array(filtered["nodes"])[0])
	if integer(filtered["upload_bps"]) != 0 || len(array(row["history"])) != 1 || stamp(str(row["received_at"])).Before(at) {
		t.Fatalf("invalid frame updated current sample: %v", filtered)
	}
	missing := h.LiveSnapshot([]string{"missing"})
	if missing["sampled_at"] != nil || missing["fresh_node_count"] != 0 || missing["expected_node_count"] != 1 || len(array(missing["history"])) != 0 {
		t.Fatalf("missing sample counted as zero: %v", missing)
	}
	h.updateLive("missing", sample(at, 2), 0, "", false)
	history := array(h.LiveSnapshot(ids)["history"])
	if pt := mapping(history[len(history)-1]); integer(pt["sampled_nodes"]) != 2 || integer(pt["upload_bps"]) != 2 {
		t.Fatalf("coverage by time bucket: %v", history)
	}
}
