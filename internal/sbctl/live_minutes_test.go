package sbctl

import (
	"context"
	"net/url"
	"testing"
	"time"
)

func TestMinuteReplayReplacesProvisionalSamplesAndSurvivesRestart(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	snap := historySnapshot(1, now(), "0", "0")
	tr.Ingest(snap.NodeID, snap)
	nowTime := time.Now().UTC().Truncate(time.Minute)
	first := nowTime.Add(-31 * time.Minute)
	bucket := func(n int) string { return first.Add(time.Duration(n) * time.Minute).Format(time.RFC3339) }
	provisional := liveSample{SampledAt: first.Add(10 * time.Second), RateValid: true, UploadBps: 10, ActiveConnections: 1}
	transaction(tr.Path, true, func(d *DB) {
		recordLiveMinute(d, snap.NodeID, &provisional, nowTime)
		recordLiveMinute(d, snap.NodeID, &provisional, nowTime)
	})
	rows := []finishedLiveMinute{{Minute: bucket(0), Samples: 3, Up: 60, Active: 3, UpPeak: 30}, {Minute: bucket(2), Samples: 1}}
	for range 2 {
		if ack := tr.receiveFinishedMinutes(snap.NodeID, snap.LedgerID, finishedMinutes(rows, nowTime), nowTime); ack != bucket(2) {
			t.Fatal("missing committed acknowledgement")
		}
	}
	provisional.SampledAt = first.Add(45 * time.Second)
	transaction(tr.Path, true, func(d *DB) { recordLiveMinute(d, snap.NodeID, &provisional, nowTime) })
	invalidatePooledDB(tr.Path)
	tr.Initialize()
	v := Views{c.Settings}
	r := v.liveMinutes(url.Values{"minutes": {"3"}, "to": {bucket(3)}, "node": {snap.NodeID}}, nowTime)
	points := array(r["points"])
	a, b, z := mapping(points[0]), mapping(points[1]), mapping(points[2])
	if len(points) != 3 || integer(a["sample_count"]) != 3 || integer(a["avg_upload_bps"]) != 20 || integer(a["peak_node_upload_bps"]) != 30 || b["avg_upload_bps"] != nil || integer(b["sampled_nodes"]) != 0 || z["avg_upload_bps"] == nil || integer(z["avg_upload_bps"]) != 0 {
		t.Fatalf("unexpected minute history: %v", points)
	}
	expectFault(t, "LEDGER_CHANGED", func() { tr.receiveFinishedMinutes(snap.NodeID, "wrong", rows, nowTime) })
	expectFault(t, "MINUTE_HISTORY_INVALID", func() { finishedMinutes([]finishedLiveMinute{rows[0], rows[0]}, nowTime) })
	expectFault(t, "DATE_RANGE_INVALID", func() { v.liveMinutes(url.Values{"minutes": {"1441"}}, nowTime) })
}

func TestScopedLiveSubscriptionsAndAttributableTargetRows(t *testing.T) {
	t.Parallel()
	h := NewAgentHub()
	a, closeA := h.SubscribeLive("node_a")
	defer closeA()
	all, closeAll := h.SubscribeLive("")
	defer closeAll()
	if h.Subscribers("node_a") != 2 || h.Subscribers("node_b") != 1 {
		t.Fatal("unrelated subscriber raised cadence")
	}
	sample := func(node string, ts time.Time, rates int, up int64) {
		row := liveTarget{Name: "EXAMPLE.org.", Active: 1, Up: up, Upload: "10", Download: "5"}
		targets := nodeLiveTargets{Domains: []liveTarget{row}, DomainCount: 1, DomainConnections: 1, WindowMS: rates}
		h.updateLive(node, M{"sampled_at": ts, "upload_bps": up, "download_bps": 0, "active_connections": 1, "targets": targets}, 0, "", false)
	}
	when := time.Now().UTC()
	sample("node_b", when, 1500, 3)
	select {
	case <-a:
		t.Fatal("other node woke filtered subscriber")
	default:
	}
	select {
	case <-all:
	default:
		t.Fatal("missed fleet update")
	}
	sample("node_a", when, 0, 7)
	select {
	case <-a:
	default:
		t.Fatal("missing selected node update")
	}
	h.updateLive("old", M{"sampled_at": when, "upload_bps": 1, "download_bps": 0, "active_connections": 1}, 0, "", false)
	r := h.LiveSnapshot([]string{"node_a", "node_b", "old"})
	rank := mapping(r["rankings"])
	rs := rank["domains"].([]liveTarget)
	if integer(rank["sampled_nodes"]) != 2 || integer(rank["rate_nodes"]) != 1 || integer(rank["domain_connections"]) != 2 || len(rs) != 1 || rs[0].Name != "example.org" || rs[0].Up != 3 || rs[0].Upload != "20" {
		t.Fatalf("bad live ranks: %+v", rank)
	}
}

func TestDeferredExportRebuildsFromDurableSnapshots(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	s := historySnapshot(1, now(), "5", "10")
	tr.ingest(s.NodeID, s, "", false)
	h := NewAgentHub()
	stop := h.startTelemetryExport(context.Background(), tr, time.Hour)
	h.publishTelemetry(tr)
	h.publishTelemetry(tr)
	stop()
	doc := object(read(tr.Export))
	if row := mapping(mapping(mapping(doc["nodes"])[s.NodeID])["snapshot"]); row["ledger_id"] != s.LedgerID {
		t.Fatal("terminal flush lost durable latest snapshot")
	}
}
