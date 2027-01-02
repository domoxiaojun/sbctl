package sbctl

import (
	"encoding/json"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"sbctl/contracts"
)

type testConnectionFeed struct{ ledger Ledger }

func (f testConnectionFeed) Call(_ NodeConnection, body M, stats bool) M {
	if !stats || body["action"] != "connections" {
		panic("unexpected transport call")
	}
	return object(canonical(f.ledger.connectionPage(integer(body["after"]))))
}

func TestConnectionFeedPagesAndResumes(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	root := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(root) })
	ledger := Ledger{filepath.Join(root, "node.db"), filepath.Join(root, "snapshot.json"), "node_hk"}
	ledger.Create()
	runtime := testRuntime()
	runtime.Statistics = &StatisticsManifest{Inbounds: []InboundIdentity{{Tag: "entry", Protocol: "anytls", InboundID: "inb_test"}}}
	end := time.Now().UTC().Add(-time.Minute)
	var rows []TrafficConnection
	for range connectionPageSize + 1 {
		rows = append(rows, TrafficConnection{ID: identifier("conn"), Inbound: "entry", InboundType: "anytls", Domain: "example.com", Upload: "42", Download: "24", StartedAt: connectionTime(end.Add(-time.Second)), ClosedAt: connectionTime(end)})
	}
	ledger.IngestWithConnections(runtime, runtime, nil, rows[:connectionPageSize], "epoch_a", connectionPageSize, true, false)
	ledger.IngestWithConnections(runtime, runtime, nil, rows[connectionPageSize:], "epoch_a", connectionPageSize+1, false, false)
	snapshot := ledger.Snapshot()
	if !snapshot.ConnectionFeed || len(snapshot.Connections) != 0 {
		t.Fatal("cumulative snapshot contains connection history")
	}
	batch := ledger.connectionPage(0)
	if !batch.More || batch.Next != connectionPageSize || batch.Items[0].InboundID != "inb_test" {
		t.Fatalf("invalid page cursor or attribution: %d, %t", batch.Next, batch.More)
	}
	traffic := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	traffic.Initialize()
	traffic.Ingest(ledger.NodeID, snapshot)
	for range 2 {
		traffic.syncConnectionPages(testConnectionFeed{ledger}, NodeConnection{}, ledger.NodeID, snapshot)
	}
	report := (Views{c.Settings}).TrafficConnections(url.Values{"node": {ledger.NodeID}, "protocol": {"anytls"}})
	if integer(report["total"]) != connectionPageSize+1 || report["history_gap"] != true {
		t.Fatalf("pagination failed to persist traffic or gap: total=%v gap=%v", report["total"], report["history_gap"])
	}
}

func TestPushedConnectionAcknowledgementSurvivesAgentRewind(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	s := historySnapshot(1, now(), "0", "0")
	tr.Ingest(s.NodeID, s)
	row := TrafficConnection{ID: "conn_first", StartedAt: now(), Upload: "1", Download: "2"}
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 0, 1, false, []TrafficConnection{row})
	if ack := tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 0, 0, true, nil); ack != 1 {
		t.Fatalf("rewind acknowledged %d", ack)
	}
	report := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	if report["history_gap"] != false || integer(report["total"]) != 1 {
		t.Fatalf("already persisted page changed coverage: %v %v", report["history_gap"], report["total"])
	}
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 1, 1, true, nil)
	report = Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	if report["history_gap"] != true {
		t.Fatal("explicit loss at the current cursor was discarded")
	}
}

func TestConnectionGapEventsTimeWindowAndStickyAgentEdgeDetection(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	s := historySnapshot(1, now(), "10", "20")
	tr.Ingest(s.NodeID, s)
	row := func(id string) TrafficConnection {
		return TrafficConnection{ID: id, StartedAt: now(), Upload: "1", Download: "2"}
	}

	// 1. Rising edge of sticky pageGap=true records a single agent_reported event.
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 0, 1, true, []TrafficConnection{row("c1")})
	// Subsequent contiguous pages from a sticky agent carrying pageGap=true must NOT duplicate events.
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 1, 2, true, []TrafficConnection{row("c2")})
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 2, 3, true, []TrafficConnection{row("c3")})

	report := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	details := array(report["history_gap_details"])
	if !boolean(report["history_gap"]) || len(details) != 1 || integer(mapping(details[0])["count"]) != 1 || str(mapping(details[0])["reason"]) != gapReasonAgentReported {
		t.Fatalf("expected 1 agent_reported gap detail, got %v", details)
	}

	// 2. Acknowledge gaps; sticky agent continuing with pageGap=true and contiguous seq stays clean.
	ack := c.AckTrafficConnectionGaps("admin", "idem-ack-gap-edge-01", TrafficConnectionGapAckInput{Nodes: []string{s.NodeID}})
	if integer(ack["acknowledged_events"]) != 1 {
		t.Fatalf("expected 1 acknowledged event, got %v", ack)
	}
	// Idempotent replay returns identical payload.
	ackReplay := c.AckTrafficConnectionGaps("admin", "idem-ack-gap-edge-01", TrafficConnectionGapAckInput{Nodes: []string{s.NodeID}})
	if str(ackReplay["acknowledged_at"]) != str(ack["acknowledged_at"]) {
		t.Fatalf("expected idempotent replay, got %v vs %v", ackReplay, ack)
	}
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 3, 4, true, []TrafficConnection{row("c4")})
	clean := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	if boolean(clean["history_gap"]) || len(array(clean["history_gap_details"])) != 0 {
		t.Fatalf("sticky pageGap=true re-triggered after ack: %v", clean["history_gap_details"])
	}

	// 3. Real sequence skip (next-after > len(items)) is ALWAYS captured even while last_page_gap=1.
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 4, 7, true, []TrafficConnection{row("c5")})
	skipped := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	skipDetails := array(skipped["history_gap_details"])
	if !boolean(skipped["history_gap"]) || len(skipDetails) != 1 || str(mapping(skipDetails[0])["reason"]) != gapReasonSequenceSkip || integer(mapping(skipDetails[0])["missing_estimate"]) != 2 {
		t.Fatalf("expected sequence_skip missing=2, got %v", skipDetails)
	}

	// 4. Time-window scoping: move the event 10 days into the past; default 24h view must be clean,
	// while querying that historical day surfaces the exact gap.
	oldAt := time.Now().UTC().AddDate(0, 0, -10)
	oldDay := oldAt.In(trafficZone).Format(time.DateOnly)
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("UPDATE connection_gap_events SET occurred_at=? WHERE node_id=?", connectionTime(oldAt), s.NodeID)
		d.Exec("UPDATE connection_cursors SET last_gap_at=? WHERE node_id=?", connectionTime(oldAt), s.NodeID)
	})
	recent := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	if boolean(recent["history_gap"]) || len(stringsOf(recent["history_gap_nodes"])) != 0 {
		t.Fatalf("old gap leaked into recent 24h window: %v", recent["history_gap_details"])
	}
	historical := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}, "from": {oldDay}, "to": {oldDay}})
	if !boolean(historical["history_gap"]) || len(array(historical["history_gap_details"])) != 1 {
		t.Fatalf("expected old gap inside its historical date window, got %v", historical["history_gap_details"])
	}

	// 5. Falling edge resets edge detector; next pageGap=true triggers a new agent_reported event.
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 7, 8, false, []TrafficConnection{row("c8")})
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 8, 9, true, []TrafficConnection{row("c9")})
	retriggered := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	if !boolean(retriggered["history_gap"]) || str(mapping(array(retriggered["history_gap_details"])[0])["reason"]) != gapReasonAgentReported {
		t.Fatalf("rising edge after recovery failed to record new gap: %v", retriggered["history_gap_details"])
	}
}

func TestConnectionGapLedgerSwitchCleanDoesNotFalsePositive(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	t1 := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	t2 := time.Now().UTC().Add(-1 * time.Minute).Format(time.RFC3339)
	s1 := historySnapshot(1, t1, "10", "20")
	s1.LedgerID = "ledger_gen1"
	s1.Seal()
	tr.Ingest(s1.NodeID, s1)
	tr.IngestConnectionBatch(s1.NodeID, s1.LedgerID, 0, 1, false, []TrafficConnection{{ID: "g1_1", StartedAt: t1, Upload: "1", Download: "1"}})

	s2 := historySnapshot(1, t2, "5", "5")
	s2.LedgerID = "ledger_gen2"
	s2.Seal()
	tr.RegisterReplacement(s1.NodeID, s1.LedgerID, s2)
	tr.IngestConnectionBatch(s2.NodeID, s2.LedgerID, 0, 1, false, []TrafficConnection{{ID: "g2_1", StartedAt: t2, Upload: "2", Download: "2"}})

	report := Views{c.Settings}.TrafficConnections(url.Values{"node": {s2.NodeID}})
	if boolean(report["history_gap"]) || len(array(report["history_gap_details"])) != 0 {
		t.Fatalf("clean ledger replacement falsely marked history_gap: %v", report["history_gap_details"])
	}
}

func TestConnectionGapMigrationRetiresLegacyFlagAndPrimesStickyEdge(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	s := historySnapshot(1, now(), "10", "20")
	tr.Ingest(s.NodeID, s)
	// Simulate a pre-v35 traffic.db with the original 4-column connection_cursors table
	// and a timeless sticky history_gap=1 flag.
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("DELETE FROM meta WHERE key='migration:connection-gap-events-v35'")
		d.Exec("DROP TABLE connection_gap_events")
		for _, col := range []string{"last_page_gap", "last_gap_at", "last_gap_reason", "gap_count"} {
			d.Exec("ALTER TABLE connection_cursors DROP COLUMN " + col)
		}
		d.Exec("INSERT OR REPLACE INTO connection_cursors(node_id,ledger_id,seq,history_gap) VALUES (?,?,5,1)", s.NodeID, s.LedgerID)
	})
	tr.Initialize()
	tr.Initialize()

	report := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	if boolean(report["history_gap"]) {
		t.Fatalf("expected legacy timeless history_gap retired on migration, got %v", report["history_gap_details"])
	}
	// Sticky agent continues sending pageGap=true on contiguous batch -> no false alarm.
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 5, 6, true, []TrafficConnection{{ID: "post_mig_1", StartedAt: now(), Upload: "1", Download: "1"}})
	afterSticky := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	if boolean(afterSticky["history_gap"]) {
		t.Fatalf("expected primed last_page_gap=1 to suppress sticky re-trigger, got %v", afterSticky["history_gap_details"])
	}
	// Real cursor jump (after=10 > seq=6) is captured with missing_estimate=4.
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 10, 11, true, []TrafficConnection{{ID: "post_mig_2", StartedAt: now(), Upload: "1", Download: "1"}})
	afterJump := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	jumpDetails := array(afterJump["history_gap_details"])
	if !boolean(afterJump["history_gap"]) || len(jumpDetails) != 1 || str(mapping(jumpDetails[0])["reason"]) != gapReasonCursorJump || integer(mapping(jumpDetails[0])["missing_estimate"]) != 4 {
		t.Fatalf("expected cursor_jump missing=4, got %v", jumpDetails)
	}
}

func TestConnectionGapRetentionPurgeAndOpenAPIContract(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	s := historySnapshot(1, now(), "10", "20")
	tr.Ingest(s.NodeID, s)
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 0, 3, false, []TrafficConnection{{ID: "c1", StartedAt: now(), Upload: "1", Download: "1"}})

	report := Views{c.Settings}.TrafficConnections(url.Values{"node": {s.NodeID}})
	ackRes := c.AckTrafficConnectionGaps("admin", "idem-gap-schema-0001", TrafficConnectionGapAckInput{Nodes: []string{s.NodeID}})

	// Validate both payloads against OpenAPI contract schemas.
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", object(contracts.OpenAPI)))
	validate := func(openapiPath, method string, payload M) {
		t.Helper()
		ptr := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll(openapiPath, "/", "~1") + "/" + method + "/responses/200/content/application~1json/schema"
		sch, err := compiler.Compile(ptr)
		if err != nil {
			t.Fatalf("compile %s: %v", ptr, err)
		}
		var doc any
		if err := json.Unmarshal(canonical(payload), &doc); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if err := sch.Validate(doc); err != nil {
			t.Fatalf("schema mismatch for %s %s: %v", method, openapiPath, err)
		}
	}
	validate("/api/v1/traffic/connections", "get", report)
	validate("/api/v1/traffic/connections/gaps/ack", "post", ackRes)

	// Verify audit log recorded ack_connection_gaps.
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM audit WHERE action='ack_connection_gaps'")) != 1 {
			t.Fatal("expected ack_connection_gaps audit entry")
		}
	})

	// Insert an expired gap event and verify retention pruning removes it.
	oldAt := time.Now().UTC().AddDate(0, 0, -10)
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("INSERT INTO connection_gap_events(node_id,ledger_id,occurred_at,reason,missing_estimate,acknowledged) VALUES (?,?,?,?,?,0)", s.NodeID, s.LedgerID, connectionTime(oldAt), gapReasonSequenceSkip, 5)
		d.Exec("UPDATE connection_cursors SET history_gap=1, last_gap_at=? WHERE node_id=?", connectionTime(oldAt), s.NodeID)
	})
	tr.pruneConnectionHistory(3, time.Now().UTC())
	readTrafficDB(tr.Path, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM connection_gap_events WHERE node_id=? AND acknowledged=0", s.NodeID)) != 0 {
			t.Fatal("expired gap event survived retention prune")
		}
		if integer(d.Value("SELECT history_gap FROM connection_cursors WHERE node_id=?", s.NodeID)) != 0 {
			t.Fatal("expired history_gap flag was not cleared by retention prune")
		}
	})

	// Verify full connections purge clears gap events while preserving cursor seq and last_page_gap.
	tr.IngestConnectionBatch(s.NodeID, s.LedgerID, 3, 5, true, []TrafficConnection{{ID: "c2", StartedAt: now(), Upload: "1", Download: "1"}})
	tr.PurgeHistory(TrafficHistoryPurgeInput{Scopes: []string{"connections"}, Node: s.NodeID})
	readTrafficDB(tr.Path, func(d *DB) {
		cur := d.One("SELECT seq, history_gap, last_page_gap FROM connection_cursors WHERE node_id=?", s.NodeID)
		if integer(cur["seq"]) != 5 || integer(cur["history_gap"]) != 0 || integer(cur["last_page_gap"]) != 1 {
			t.Fatalf("unexpected cursor state after purge: %v", cur)
		}
		if integer(d.Value("SELECT count(*) FROM connection_gap_events WHERE node_id=?", s.NodeID)) != 0 {
			t.Fatal("gap events survived full connections purge")
		}
	})
}

func TestAgentTelemetryAcceleratesIntervalOnConnectionBacklog(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	token := registerFleetAgent(c, "node_hk", "100.70.0.10", "backlog-interval-reg-01")
	at := now()
	snap := historySnapshot(1, at, "100", "20")
	snap.ConnectionFeed, snap.ConnectionSeq = true, 50
	snap.Seal()

	// Behind snap.ConnectionSeq (acked=1 < 50) -> accelerate to 1000ms.
	replyBehind := c.AgentTelemetry(token, M{
		"snapshot": snap, "connection_after": 0, "connection_next": 1,
		"connections": []TrafficConnection{{ID: "b1", StartedAt: at, Upload: "1", Download: "2"}},
	})
	if integer(replyBehind["next_interval_ms"]) != 1000 {
		t.Fatalf("expected 1000ms interval during backlog, got %v", replyBehind["next_interval_ms"])
	}

	// Caught up (acked=50 == snap.ConnectionSeq) with small page -> normal 5000ms.
	replyCaughtUp := c.AgentTelemetry(token, M{
		"snapshot": snap, "connection_after": 49, "connection_next": 50,
		"connections": []TrafficConnection{{ID: "b50", StartedAt: at, Upload: "1", Download: "2"}},
	})
	if integer(replyCaughtUp["next_interval_ms"]) != 5000 {
		t.Fatalf("expected 5000ms interval once caught up, got %v", replyCaughtUp["next_interval_ms"])
	}
}
