package sbctl

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestConfigSyncPreservesDisabledAndAutoDrainedNodeState(t *testing.T) {
	t.Parallel()
	c, w, b, _ := syncFixture(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET enabled=0 WHERE id='node_hk'")
	})
	writeManual(b, func(config M) {
		config["route"] = M{"final": "direct"}
	}, true)
	w.SyncConfigSnapshots()
	if syncState(c) != "synced" {
		t.Fatalf("expected synced state, got %s", syncState(c))
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT enabled FROM nodes WHERE id='node_hk'")) != 0 {
			t.Fatal("syncNodeConfig re-enabled a disabled node")
		}
	})
}

func TestWorkerPruneControlHistoryAndRevocations(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	w := NewWorker(c, nil)
	opCreate := str(c.CreateUser("admin", "prune-create-user-01", CreateUser{DisplayName: "裁剪测试", GroupIDs: []string{"grp_hk"}}, nil)["operation_id"])
	oldStamp := nowMinus(40 * 86400)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		uid := str(d.Value("SELECT user_id FROM operations WHERE id=?", opCreate))
		d.Exec("UPDATE nodes SET revision=1,applied_revision=1 WHERE id='node_hk'")
		// Mark operations/outbox old & completed.
		d.Exec("UPDATE outbox SET state='done'")
		d.Exec("UPDATE operations SET state='completed',created_at=?", oldStamp)

		// 4 completed node_jobs: keep latest 2 + 1 protected by inbound_retirements.
		for i := 1; i <= 4; i++ {
			id := "njob_old_" + string(rune('0'+i))
			ts := nowMinus((35 - i) * 86400)
			d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,?,?,?,?,?,?)", id, "check", "node_hk", "completed", "{}", ts, ts)
		}
		opRetire := operation(d, "retire_inbound", uid, "裁剪测试", []string{"node_hk"}, 1)
		d.Exec("UPDATE outbox SET state='done' WHERE operation_id=?", opRetire)
		d.Exec("UPDATE operations SET state='completed',created_at=? WHERE id=?", oldStamp, opRetire)
		d.Exec("INSERT INTO inbound_retirements(job_id,operation_id,inbound_id,template_hash) VALUES ('njob_old_1',?,?,?)", opRetire, "anytls-in", strings.Repeat("a", 64))

		// 4 old node_requests: limit=2 keeps latest 2 revisions.
		for rev := 10; rev <= 13; rev++ {
			id := "req_prune_" + string(rune('a'+rev-10))
			d.Exec("INSERT INTO node_requests(id,node_id,revision,payload_hash,payload_ciphertext,created_at) VALUES (?,?,?,?,?,?)", id, "node_hk", rev, strings.Repeat("b", 64), "v2:dummy", oldStamp)
		}

		// 5 revocations on settled node_hk: limit=3 keeps newest 3.
		for i := 1; i <= 5; i++ {
			fp := "fp_prune_" + string(rune('0'+i))
			cid := "cred_prune_" + string(rune('0'+i))
			d.Exec("INSERT INTO revocations(node_id,fingerprint,credential_id,created_at) VALUES ('node_hk',?,?,?)", fp, cid, nowMinus((10-i)*3600))
		}

		// Audit > 5 entries.
		for i := 0; i < 8; i++ {
			audit(d, "test", "prune_audit", "node_hk", "log")
		}
	})

	w.pruneControlHistoryWithLimits(3, 2, 2, 5)

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM outbox WHERE state='done'")) != 0 {
			t.Fatal("expected old completed outbox tasks to be pruned")
		}
		if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id='node_hk'")) != 3 {
			t.Fatalf("expected 2 latest + 1 retired-ref node_job = 3, got %d", integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id='node_hk'")))
		}
		if d.Value("SELECT 1 FROM node_jobs WHERE id='njob_old_1'") == nil {
			t.Fatal("inbound_retirements referenced job should never be pruned")
		}
		if integer(d.Value("SELECT count(*) FROM node_requests WHERE node_id='node_hk'")) != 2 {
			t.Fatalf("expected 2 retained node_requests, got %d", integer(d.Value("SELECT count(*) FROM node_requests WHERE node_id='node_hk'")))
		}
		if integer(d.Value("SELECT count(*) FROM revocations WHERE node_id='node_hk'")) != 3 {
			t.Fatalf("expected 3 retained revocations, got %d", integer(d.Value("SELECT count(*) FROM revocations WHERE node_id='node_hk'")))
		}
		if integer(d.Value("SELECT count(*) FROM audit")) > 5 {
			t.Fatalf("expected <=5 audit entries, got %d", integer(d.Value("SELECT count(*) FROM audit")))
		}
	})
}

func TestTelemetryReadsOver2MiBCacheAndTimezoneInterfaceBilling(t *testing.T) {
	t.Parallel()
	c := testControl(t)

	// Telemetry export larger than 2 MiB MaxDocument must still parse & cache cleanly.
	padding := strings.Repeat("x", 2*1024*1024+128*1024)
	atomicWrite(c.Settings.TrafficSnapshot, canonical(M{
		"schema_version": 1,
		"nodes": M{
			"node_hk": M{
				"synced_at": now(),
				"snapshot": M{
					"started_at": now(),
					"sampled_at": now(),
					"padding":    padding,
				},
			},
		},
	}), 0644)
	got := Views{c.Settings}.Telemetry()
	if len(got) != 1 || mapping(got["node_hk"])["snapshot"] == nil {
		t.Fatalf("failed to read >2 MiB telemetry snapshot: %v", got)
	}
	if cached := (Views{c.Settings}).Telemetry(); len(cached) != 1 {
		t.Fatal("cached telemetry lookup failed")
	}

	// Historical host_interfaces.gaps must not taint a clean cycle row, and custom timezone aligns hostInterface with billing.
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	check(err)
	// Choose a time near midnight UTC+8 vs UTC+9: 2026-06-30 15:30 UTC is 2026-06-30 23:30 SG (June cycle)
	// and 2026-07-01 00:30 Tokyo (July cycle when reset_day=1).
	at := time.Date(2026, 6, 30, 15, 30, 0, 0, time.UTC)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		b := &NodeBilling{QuotaBytes: "1000000", ResetDay: 1, AccountingMode: "both", WarnPercent: 80, Source: "host_interface", CycleTimezone: "Asia/Tokyo"}
		saveNodeBilling(d, "node_hk", b)
	})
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	cycleStart, cycleEnd := billingCycleWindowIn(at, 1, tokyo)
	dayKey := at.In(trafficZone).Format(time.DateOnly)
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT INTO host_interfaces(node_id,name,boot_id,ifindex,first_ns,sampled_ns,received_ns,raw_rx,raw_tx,observed_rx,observed_tx,intervals,samples,gaps,last_gap_ns,last_gap_reason,rate_rx,rate_tx) VALUES ('node_hk','ens3','00000000-0000-0000-0000-000000000001',2,?,?,?,0,0,'1000','2000',1,2,5,?,'sample_gap',10,20)", at.Add(-time.Minute).UnixNano(), at.UnixNano(), at.UnixNano(), at.Add(-48*time.Hour).UnixNano())
		d.Exec("INSERT INTO host_interface_days(node_id,name,day,rx,tx,covered_ns,boundary_rx,boundary_tx,boundary_ns,samples,gaps) VALUES ('node_hk','ens3',?,'1000','2000',?,0,0,0,2,0)", dayKey, int64(30*time.Minute))
	})

	juneDay := time.Date(2026, 6, 15, 0, 0, 0, 0, trafficZone)
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT OR REPLACE INTO host_interface_days(node_id,name,day,rx,tx,covered_ns,boundary_rx,boundary_tx,boundary_ns,samples,gaps) VALUES ('node_hk','ens3','2026-06-15','1000','2000',?,0,0,0,2,0)", int64(time.Hour))
	})
	rxClean, txClean, compClean := interfaceCycleUsage(c.Settings, "node_hk", NodeBilling{ResetDay: 1, CycleTimezone: "Asia/Singapore"}, juneDay, juneDay.AddDate(0, 0, 1), juneDay.Add(12*time.Hour))
	if compClean != "complete" || rxClean.String() != "1000" || txClean.String() != "2000" {
		t.Fatalf("historical global gaps tainted clean period: comp=%s rx=%s tx=%s", compClean, rxClean, txClean)
	}

	hi := Views{c.Settings}.hostInterface(url.Values{"node": {"node_hk"}}, at)
	if str(hi["cycle_from"]) != cycleStart.Format(time.DateOnly) || str(hi["cycle_to"]) != cycleEnd.AddDate(0, 0, -1).Format(time.DateOnly) {
		t.Fatalf("hostInterface ignored node cycle_timezone: from=%v to=%v expected=%s..%s", hi["cycle_from"], hi["cycle_to"], cycleStart.Format(time.DateOnly), cycleEnd.AddDate(0, 0, -1).Format(time.DateOnly))
	}
}
