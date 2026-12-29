package sbctl

import (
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
