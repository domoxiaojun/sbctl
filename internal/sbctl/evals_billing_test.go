package sbctl

import (
	"testing"
	"time"
)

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
