package sbctl

import (
	"fmt"
	"math/big"
	"net/url"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestDatabaseReadWritePoolSeparationAndMigrations(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "control.db")
	initialize(dbPath, "control")

	// Simulate an older control.db missing agent_commands.expires_at and migration metadata.
	invalidatePooledDB(dbPath)
	rawDB, rawConn := connectMode(dbPath, "rw")
	d := &DB{conn: rawConn}
	d.Exec("DROP INDEX IF EXISTS agent_commands_ready")
	d.Exec("DROP TABLE agent_commands")
	d.Exec(`CREATE TABLE agent_commands (
 id TEXT PRIMARY KEY, node_id TEXT NOT NULL REFERENCES nodes(id), action TEXT NOT NULL,
 body_ciphertext TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'queued', response_ciphertext TEXT,
 error_code TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 lease_until REAL NOT NULL DEFAULT 0
)`)
	d.Exec("DELETE FROM meta WHERE key='migration:agent-commands-expires-at'")
	rawConn.Close()
	rawDB.Close()

	initialize(dbPath, "control")
	initialize(dbPath, "control")
	transaction(dbPath, false, func(d *DB) {
		if d.Value("SELECT 1 FROM pragma_table_info('agent_commands') WHERE name='expires_at'") == nil {
			t.Fatal("migration did not restore agent_commands.expires_at")
		}
		if str(d.Value("SELECT value FROM meta WHERE key='migration:agent-commands-expires-at'")) != "1" {
			t.Fatal("migration metadata not recorded")
		}
	})

	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	// Read-only pool must reject write statements at SQLite connection level.
	if err := Attempt(func() {
		transaction(tr.Path, false, func(d *DB) {
			d.Exec("INSERT INTO observations VALUES ('ro_probe',NULL,?)", now())
		})
	}); err == nil {
		t.Fatal("read pool unexpectedly permitted write statement")
	}

	// Concurrent multi-node telemetry writes alongside heavy read queries must not hit SQLITE_BUSY.
	base := time.Now().UTC().Add(-2 * time.Minute)
	for n := range 4 {
		nodeID := fmt.Sprintf("node_w%d", n)
		snap := historySnapshot(1, base.Format(time.RFC3339Nano), "10", "20")
		snap.NodeID = nodeID
		snap.LedgerID = "ledger_" + nodeID
		snap.Seal()
		tr.Ingest(nodeID, snap)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for w := range 4 {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			nodeID := fmt.Sprintf("node_w%d", workerID)
			for step := 2; step <= 12; step++ {
				at := base.Add(time.Duration(step) * time.Second)
				snap := historySnapshot(int64(step), at.Format(time.RFC3339Nano), fmt.Sprint(step*100), fmt.Sprint(step*200))
				snap.NodeID = nodeID
				snap.LedgerID = "ledger_" + nodeID
				snap.Seal()
				if err := Attempt(func() {
					sample := &liveSample{SampledAt: at, RateValid: true, UploadBps: int64(step * 10), DownloadBps: int64(step * 20), ActiveConnections: 1}
					conns := []TrafficConnection{{ID: fmt.Sprintf("c_%d_%d", workerID, step), Inbound: "anytls-in", InboundType: "anytls", Domain: "pool.example.test", Destination: "93.184.216.34:443", Outbound: "direct", OutboundType: "direct", Upload: "10", Download: "20", StartedAt: at.Format(time.RFC3339Nano), ClosedAt: at.Format(time.RFC3339Nano)}}
					transaction(tr.Path, true, func(d *DB) {
						tr.ingestSampleTx(d, nodeID, snap, "", sample, at)
						ingestConnectionBatchTx(d, nodeID, snap.LedgerID, int64(step-2), int64(step-1), false, conns)
					})
				}); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	views := Views{c.Settings}
	today := time.Now().In(trafficZone).Format(time.DateOnly)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 12 {
				if err := Attempt(func() {
					views.TrafficReport(url.Values{"from": {today}, "to": {today}})
					views.liveMinutes(url.Values{"minutes": {"60"}}, time.Now())
					views.TrafficConnections(url.Values{"from": {today}, "to": {today}})
				}); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read/write failed: %v", err)
	}
}

func TestHotReloadPreservesShortIntervalDailyAndBillingTotals(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	t1 := "2026-03-01T10:00:00Z"
	t2 := "2026-03-01T10:00:15Z"
	nowAt := time.Date(2026, 3, 1, 10, 1, 0, 0, time.UTC)

	s1 := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "led_reload",
		Seq:           1,
		StartedAt:     t1,
		SampledAt:     &t1,
		Inbounds:      []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Port: 443, Upload: "100", Download: "200", StartedAt: t1, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok", Gaps: 0},
	}
	s1.Seal()
	tr.Ingest("node_hk", s1)

	s2 := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "led_reload",
		Seq:           2,
		StartedAt:     t1,
		SampledAt:     &t2,
		Inbounds:      []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Port: 443, Upload: "500", Download: "1000", StartedAt: t1, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok", HasGap: true, Gaps: 1},
	}
	s2.Seal()
	tr.Ingest("node_hk", s2)

	views := Views{c.Settings}
	daily := views.TrafficReport(url.Values{"from": {"2026-03-01"}, "to": {"2026-03-01"}})
	node := mapping(array(daily["nodes"])[0])
	if str(node["inbound_upload_bytes"]) != "400" || str(node["inbound_download_bytes"]) != "800" {
		t.Fatalf("short-interval hot reload delta lost in daily history: %v", node)
	}
	if str(mapping(array(daily["periods"])[0])["status"]) != "partial" {
		t.Fatalf("hot reload period should remain marked partial: %v", daily["periods"])
	}

	hourly := views.TrafficReport(url.Values{"from": {"2026-03-01"}, "to": {"2026-03-01"}, "granularity": {"hour"}})
	upSum, downSum := new(big.Int), new(big.Int)
	for _, raw := range array(hourly["trend"]) {
		p := mapping(raw)
		if p["upload_bytes"] != nil {
			upSum.Add(upSum, bytesInt(p["upload_bytes"]))
			downSum.Add(downSum, bytesInt(p["download_bytes"]))
		}
	}
	if upSum.String() != "400" || downSum.String() != "800" {
		t.Fatalf("hourly sum mismatch after hot reload: up=%s down=%s", upSum, downSum)
	}

	billing := computeNodeBillingView(c.Settings, "node_hk", NodeBilling{QuotaBytes: "2000", ResetDay: 1, AccountingMode: "both", WarnPercent: 50}, nowAt)
	if str(billing["used_bytes"]) != "1200" || str(billing["state"]) != "warning" || str(billing["completeness"]) != "partial" {
		t.Fatalf("hot reload delta lost in billing view: %v", billing)
	}
}
