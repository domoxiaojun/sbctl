package sbctl

import (
	"fmt"
	"path/filepath"
	"testing"
)

func TestLedgerAndTrafficMonotonicity(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	l := Ledger{filepath.Join(dir, "ledger.db"), filepath.Join(dir, "export.json"), "node_hk"}
	l.Create()
	rt := testRuntime()
	rt.Statistics = &StatisticsManifest{Inbounds: []InboundIdentity{{"relay", "direct", 443, ""}}, TotalInbounds: 1}
	l.Ingest(rt, rt, counters("100", "200"), false)
	s := l.Snapshot()
	if s.Inbounds[0].Upload != "0" {
		t.Fatal("first observation should baseline")
	}
	l.Ingest(rt, rt, counters("140", "260"), false)
	s = l.Snapshot()
	if s.Inbounds[0].Upload != "40" || s.Inbounds[0].Download != "60" {
		t.Fatal("delta")
	}
	l.Ingest(rt, rt, counters("140", "260"), false)
	if l.Snapshot().Inbounds[0].Upload != "40" {
		t.Fatal("double count")
	}
	expectFault(t, "COUNTER_REGRESSION", func() { l.Ingest(rt, rt, counters("130", "260"), false) })
	s = l.Snapshot()
	if s.Inbounds[0].Upload != "40" || s.Quality.Integrity != "counter_error" {
		t.Fatal("regression not frozen")
	}
	expectFault(t, "COUNTER_REGRESSION", func() { l.Ingest(rt, rt, []M{}, false) })
	l.Ingest(rt, rt, counters("150", "270"), false)
	rt.StartedAt = "epoch-2"
	l.Ingest(rt, rt, counters("10", "20"), false)
	s = l.Snapshot()
	if s.Inbounds[0].Upload != "60" || s.Quality.Gaps != 1 {
		t.Fatal("restart totals")
	}
	other := rt
	other.NodeRevision++
	expectFault(t, "RUNTIME_CHANGED", func() { l.Ingest(rt, other, counters("20", "30"), false) })
	expectFault(t, "DUPLICATE_COUNTER", func() { l.Ingest(rt, rt, append(counters("10", "20"), counters("10", "20")[0]), false) })
	expectFault(t, "LEDGER_EXISTS", l.Create)
	traffic := Traffic{filepath.Join(dir, "traffic.db"), filepath.Join(dir, "traffic.json")}
	traffic.Initialize()
	if !traffic.Ingest("node_hk", s) || traffic.Ingest("node_hk", s) {
		t.Fatal("snapshot dedup")
	}
	bad := s
	bad.Seq--
	bad.Seal()
	expectFault(t, "SNAPSHOT_OLD", func() { traffic.Ingest("node_hk", bad) })
	bad = s
	bad.LedgerID = "ledger_other"
	bad.Seal()
	expectFault(t, "LEDGER_CHANGED", func() { traffic.Ingest("node_hk", bad) })
	bad = s
	bad.Seq++
	bad.Inbounds = nil
	bad.Seal()
	expectFault(t, "TOTAL_REGRESSION", func() { traffic.Ingest("node_hk", bad) })
	traffic.Failed("node_hk", "LEDGER_CHANGED")
	export := object(read(traffic.Export))
	if str(mapping(mapping(mapping(export["nodes"])["node_hk"])["snapshot"])["snapshot_seq"]) != fmt.Sprint(s.Seq) {
		t.Fatal("historical snapshot lost")
	}
}
func TestLegacyDataRefused(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	path := filepath.Join(dir, "legacy.db")
	initialize(path, "control")
	transaction(path, true, func(d *DB) { putMeta(d, "schema_version", "1") })
	expectFault(t, "SCHEMA_MISMATCH", func() { initialize(path, "control") })
	expectFault(t, "SCHEMA_MISMATCH", func() { transaction(path, false, func(d *DB) {}) })
}
