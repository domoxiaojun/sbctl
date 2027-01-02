package sqlitepool

import (
	"path/filepath"
	"sbctl/internal/kernel"
	"sync/atomic"
	"testing"
)

type testObserver struct {
	txCount atomic.Int64
}

func (o *testObserver) ObserveDBPhases(_ string, _, _ bool, _ TxTiming) {
	o.txCount.Add(1)
}

func (o *testObserver) ObserveWALCheckpoint(_ string, _, _, _ int64) {}

func TestPoolTransactionTypedScanAndCleanClose(t *testing.T) {
	t.Parallel()
	dbPath := filepath.Join(t.TempDir(), "unit.db")
	rawDB, conn := ConnectMode(dbPath, "rwc")
	d := NewDB(conn, dbPath)
	_, _ = d.Value("PRAGMA journal_mode=WAL"), d.Exec("CREATE TABLE meta (key TEXT PRIMARY KEY, value TEXT NOT NULL)")
	d.Exec("INSERT INTO meta VALUES ('schema_version','3')")
	d.Exec("CREATE TABLE items (id TEXT PRIMARY KEY, count INTEGER NOT NULL)")
	_ = conn.Close()
	_ = rawDB.Close()

	obs := &testObserver{}
	pool := NewPool("3", 4, obs)
	t.Cleanup(pool.Close)

	pool.Transaction(dbPath, true, func(tx *DB) {
		tx.Exec("INSERT INTO items VALUES ('a', 10), ('b', 25)")
	})

	type itemDTO struct {
		ID    string
		Count int64
	}
	var got []itemDTO
	pool.Transaction(dbPath, false, func(tx *DB) {
		got = ScanRows(tx, func(m kernel.M) itemDTO {
			return itemDTO{ID: kernel.Str(m["id"]), Count: kernel.Integer(m["count"])}
		}, "SELECT id, count FROM items ORDER BY id")
	})

	if len(got) != 2 || got[0].ID != "a" || got[1].Count != 25 {
		t.Fatalf("unexpected typed scan result: %+v", got)
	}
	if obs.txCount.Load() != 2 {
		t.Fatalf("expected 2 observed transactions, got %d", obs.txCount.Load())
	}
	st := pool.ProbeWALCheckpointPassive(dbPath)
	if !st.CheckpointValid {
		t.Fatalf("expected valid WAL probe, got %+v", st)
	}
}
