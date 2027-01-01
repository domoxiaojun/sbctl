package sbctl

import (
	"fmt"
	"net/url"
	"testing"
	"time"
)

func TestTrafficCycleAttribution(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	for _, tc := range []struct {
		name, from, end      string
		day, cycle, boundary int
		state                string
	}{
		{"delayed_same_day", "2026-11-15T10:00:00+08:00", "2026-11-15T10:10:00+08:00", 100, 100, 0, "exceeded"},
		{"cross_reset", "2026-11-14T23:59:40+08:00", "2026-11-15T00:00:20+08:00", 0, 0, 100, "unknown"},
		{"same_cycle_cross_days", "2026-11-15T18:00:00+08:00", "2026-11-18T12:00:00+08:00", 0, 100, 0, "exceeded"},
		{"cross_midnight_same_cycle", "2026-11-15T23:59:40+08:00", "2026-11-16T00:00:20+08:00", 0, 100, 0, "exceeded"},
		{"sample_exactly_at_reset", "2026-11-14T23:59:40+08:00", "2026-11-15T00:00:00+08:00", 0, 0, 0, "normal"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testControl(t)
			tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
			tr.Initialize()
			a := historySnapshot(1, tc.from, "0", "0")
			b := historySnapshot(2, tc.end, fmt.Sprint(100*mib), "0")
			tr.Ingest("node_hk", a)
			tr.Ingest("node_hk", b)
			tr.Ingest("node_hk", b)
			day := stamp(tc.end).In(trafficZone).Format(time.DateOnly)
			fromDay := stamp(tc.from).In(trafficZone).Format(time.DateOnly)
			view := Views{c.Settings}
			report := view.TrafficReport(url.Values{"node": {"node_hk"}, "from": {fromDay}, "to": {day}})
			if trendPoint(report, day)["upload_bytes"] != fmt.Sprint(tc.day*mib) || mapping(array(report["nodes"])[0])["inbound_upload_bytes"] != fmt.Sprint(100*mib) {
				t.Fatal(report["trend"], report["periods"])
			}
			bill := computeNodeBillingView(c.Settings, "node_hk", NodeBilling{QuotaBytes: fmt.Sprint(80 * mib), ResetDay: 15, AccountingMode: "upload_only", WarnPercent: 80}, stamp(tc.end))
			if bill["used_bytes"] != fmt.Sprint(tc.cycle*mib) || bill["boundary_upload_bytes"] != fmt.Sprint(tc.boundary*mib) || bill["state"] != tc.state {
				t.Fatal(bill)
			}
		})
	}
}

func TestLegacyBillingBoundaryEvidence(t *testing.T) {
	t.Parallel()
	const mib = 1 << 20
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	day := "2026-11-15"
	at := stamp(day + "T12:00:00+08:00")
	before := "2026-11-14T23:59:55+08:00"
	legacy := func(from, to string, n int) M {
		return M{"from": from, "to": to, "incomplete": false, "inbounds": M{"vmess": M{"upload_bytes": fmt.Sprint(n * mib), "download_bytes": "0"}}}
	}
	doc := legacy(before, at.Format(time.RFC3339Nano), 100)
	hours := M{"00": legacy(before, day+"T00:59:55+08:00", 10), "12": legacy(day+"T11:59:55+08:00", at.Format(time.RFC3339Nano), 90)}
	atomicWrite(historyPath(tr.Export, "node_hk", day), canonical(doc), 0644)
	cfg := NodeBilling{QuotaBytes: fmt.Sprint(80 * mib), ResetDay: 15, AccountingMode: "upload_only", WarnPercent: 80}
	zeroDay := legacy(before, at.Format(time.RFC3339Nano), 0)
	start := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, trafficZone)
	if zero := historyForRange(zeroDay, start, start, at); boolean(zero["incomplete"]) {
		t.Fatal("a zero legacy interval has no bytes to misattribute")
	}
	bill := computeNodeBillingView(c.Settings, "node_hk", cfg, at)
	if bill["used_bytes"] != "0" || bill["boundary_upload_bytes"] != fmt.Sprint(100*mib) || bill["state"] != "unknown" {
		t.Fatal("legacy day has no finer evidence", bill)
	}
	atomicWrite(hoursPath(tr.Export, "node_hk", day), canonical(M{"hours": hours}), 0644)
	bill = computeNodeBillingView(c.Settings, "node_hk", cfg, at)
	if bill["used_bytes"] != fmt.Sprint(90*mib) || bill["boundary_upload_bytes"] != fmt.Sprint(10*mib) || bill["state"] != "exceeded" {
		t.Fatal("corroborated legacy hours must narrow mixed bytes", bill)
	}
	wider := computeNodeBillingView(c.Settings, "node_hk", NodeBilling{QuotaBytes: "1", ResetDay: 1, AccountingMode: "both", WarnPercent: 80}, at)
	if wider["used_bytes"] != fmt.Sprint(100*mib) || wider["boundary_upload_bytes"] != "0" {
		t.Fatal("a single enclosing cycle should count all bytes", wider)
	}
	// The first new update of an older day must persist this separation even after its hours expire.
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("INSERT INTO history_days(node_id,day,document,dirty) VALUES(?,?,?,1)", "node_hk", day, string(canonical(doc)))
		for hour, h := range hours {
			d.Exec("INSERT INTO history_hours(node_id,hour,document,dirty) VALUES(?,?,?,1)", "node_hk", day+"T"+hour, string(canonical(h)))
		}
		delta := newHistorySeries()
		mapping(delta["inbounds"])["vmess"] = M{"upload_bytes": fmt.Sprint(mib), "download_bytes": "0"}
		bin := historyBin{"history_days", "day", time.DateOnly, 24 * time.Hour}
		bin.record(d, "node_hk", at, at.Add(time.Second), delta, false, true)
	})
	tr.WriteExport()
	bill = computeNodeBillingView(c.Settings, "node_hk", cfg, at.Add(time.Second))
	if bill["used_bytes"] != fmt.Sprint(91*mib) || bill["boundary_upload_bytes"] != fmt.Sprint(10*mib) {
		t.Fatal(bill)
	}
}

func TestBillingAlertUpgradeKeepsOnlySupportedSeverity(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name                    string
		confirmed, boundary     int
		wantState, wantSeverity string
	}{
		{"upgrade_retracts_false_high", 0, 100, "resolved", "high"},
		{"upgrade_downgrades_to_confirmed_warning", 85, 20, "open", "medium"},
		{"upgrade_preserves_confirmed_acknowledgement", 110, 10, "acknowledged", "high"},
		{"unrelated_missing_samples_preserve_old_alert", 5, 10, "acknowledged", "high"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testControl(t)
			at := time.Now().In(trafficZone)
			start := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, trafficZone)
			cfg := NodeBilling{QuotaBytes: "100", ResetDay: at.Day(), AccountingMode: "upload_only", WarnPercent: 80}
			day := start.Format(time.DateOnly)
			legacy := digest(M{"cycle_from": day, "quota_bytes": "100", "warn_percent": 80, "accounting_mode": "upload_only"})
			key := "billing:node_hk"
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				saveNodeBilling(d, "node_hk", &cfg)
				putMeta(d, "billing-basis:node_hk", legacy)
				alert(d, key, "旧版告警", "测试", "high", "node_hk")
				d.Exec("UPDATE alerts SET state='acknowledged' WHERE dedupe_key=?", key)
			})
			span := M{"from": start.Add(-time.Second).Format(time.RFC3339Nano), "to": at.Format(time.RFC3339Nano), "inbounds": M{"vmess": M{"upload_bytes": fmt.Sprint(tc.boundary), "download_bytes": "0"}}}
			dayDoc := M{"attribution_version": 2, "from": start.Format(time.RFC3339Nano), "to": at.Format(time.RFC3339Nano), "boundary": span, "inbounds": M{"vmess": M{"upload_bytes": fmt.Sprint(tc.confirmed), "download_bytes": "0"}}}
			atomicWrite(historyPath(c.Settings.TrafficSnapshot, "node_hk", day), canonical(dayDoc), 0644)
			w := NewWorker(c, &fakeTransport{})
			w.Reconcile()
			w.Reconcile()
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				r := d.One("SELECT severity,state FROM alerts WHERE dedupe_key=?", key)
				if r["state"] != tc.wantState || r["severity"] != tc.wantSeverity {
					t.Fatalf("%s %v", tc.name, r)
				}
			})
		})
	}
}
