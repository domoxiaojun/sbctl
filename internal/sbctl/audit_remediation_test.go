package sbctl

import (
	"path/filepath"
	"strings"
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
