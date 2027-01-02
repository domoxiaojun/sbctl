package sbctl

import (
	"fmt"
	"math/big"
	"net/url"
	"path/filepath"
	"testing"
	"time"
)

func TestConnectionTimeSliceAndFlowLinksAndUserID(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(dir) })
	trafficDB := filepath.Join(dir, "traffic.db")
	controlDB := filepath.Join(dir, "control.db")
	settings := Settings{ControlDB: controlDB, TrafficDB: trafficDB}
	tr := Traffic{Path: trafficDB}
	tr.Initialize()

	nowUTC := time.Now().UTC().Truncate(time.Hour)
	h1 := nowUTC.Add(-2 * time.Hour)
	h2 := nowUTC.Add(-1 * time.Hour)

	transaction(trafficDB, true, func(d *DB) {
		insert := func(id, node, uid, src, domain, out string, up, down int64, started time.Time) {
			d.Exec(
				`INSERT INTO connections(node_id,connection_id,user_id,inbound_id,inbound_tag,inbound_type,network,domain,destination,destination_ip,destination_port,source,source_ip,outbound,outbound_type,chain_json,rule,upload,download,started_at,closed_at,observed_at)
				 VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				node, id, uid, "inb_1", "anytls-in", "anytls", "tcp",
				domain, domain+":443", "1.1.1.1", 443,
				src+":50000", src, out, "direct", `["`+out+`"]`, "final",
				up, down,
				started.UTC().Format(time.RFC3339Nano),
				started.Add(2*time.Minute).UTC().Format(time.RFC3339Nano),
				started.Add(2*time.Minute).UTC().Format(time.RFC3339Nano),
			)
		}
		// Hour 1: 8 distinct sources to verify top-6 + __other__ folding conservation
		for i := 1; i <= 8; i++ {
			insert(
				fmt.Sprintf("c-h1-%d", i), "node_hk", "usr_alice",
				fmt.Sprintf("10.0.0.%d", i), fmt.Sprintf("svc%d.example.com", i), "direct",
				int64(i*100), int64(i*1000), h1.Add(time.Duration(i)*time.Minute),
			)
		}
		// Hour 2: 1 distinct connection in a different hour & user
		insert("c-h2-1", "node_jp", "usr_bob", "10.0.1.9", "chatgpt.com", "proxy-jp", 500, 5000, h2.Add(15*time.Minute))
	})

	views := Views{Settings: settings}

	// 1. Exact hour slice for h1 should only return the 8 connections from h1.
	rep := views.TrafficConnections(url.Values{
		"from_ts": {h1.Format(time.RFC3339)},
		"to_ts":   {h2.Format(time.RFC3339)},
	})
	if total := integer(rep["total"]); total != 8 {
		t.Fatalf("expected 8 sliced connections in h1, got %d", total)
	}
	items := rep["items"].([]M)
	if len(items) == 0 || str(items[0]["user_id"]) != "usr_alice" {
		t.Fatalf("expected user_id=usr_alice on connection item, got %+v", items)
	}

	// Verify flow_links exist across all 3 stages and conserve total bytes (sum 1..8 * 1100 = 36*1100 = 39600).
	flowLinks := rep["flow_links"].([]M)
	stageTotals := map[string]*big.Int{}
	hasOther := false
	for _, link := range flowLinks {
		st := str(link["stage"])
		if str(link["source"]) == "__other__" || str(link["target"]) == "__other__" {
			hasOther = true
		}
		b, ok := new(big.Int).SetString(str(link["bytes"]), 10)
		if !ok {
			t.Fatalf("invalid bytes in flow link: %+v", link)
		}
		if stageTotals[st] == nil {
			stageTotals[st] = new(big.Int)
		}
		stageTotals[st].Add(stageTotals[st], b)
	}
	if !hasOther {
		t.Fatalf("expected top-6 folding to produce __other__ node for 8 sources, got %+v", flowLinks)
	}
	for _, st := range []string{"source_node", "node_outbound", "outbound_target"} {
		if stageTotals[st] == nil || stageTotals[st].Int64() != 39600 {
			t.Fatalf("stage %s expected total 39600 bytes, got %v", st, stageTotals[st])
		}
	}

	// Verify activity_heatmap & node_hourly carry the exact same 39600 bytes in h1.
	heatmap := rep["activity_heatmap"].([]M)
	if len(heatmap) != 1 || str(heatmap[0]["bytes"]) != "39600" || integer(heatmap[0]["connections"]) != 8 {
		t.Fatalf("unexpected activity_heatmap: %+v", heatmap)
	}
	nodeHourly := rep["node_hourly"].([]M)
	if len(nodeHourly) != 1 || str(nodeHourly[0]["node_id"]) != "node_hk" || str(nodeHourly[0]["bytes"]) != "39600" {
		t.Fatalf("unexpected node_hourly: %+v", nodeHourly)
	}

	// 2. Exact hour slice for h2 returns only bob's connection.
	rep2 := views.TrafficConnections(url.Values{
		"from_ts": {h2.Format(time.RFC3339)},
		"to_ts":   {h2.Add(time.Hour).Format(time.RFC3339)},
	})
	if total := integer(rep2["total"]); total != 1 {
		t.Fatalf("expected 1 sliced connection in h2, got %d", total)
	}

	// 2b. Default frontend dimension summary_by=source_ips MUST also include summary.domains and summary.destination_ips
	// so the App Treemap and exact filter autocomplete always have full top-20 data.
	repSrc := views.TrafficConnections(url.Values{
		"from_ts":    {h1.Format(time.RFC3339)},
		"to_ts":      {h2.Format(time.RFC3339)},
		"summary_by": {"source_ips"},
	})
	sumSrc := mapping(repSrc["summary"])
	if len(sumSrc["domains"].([]M)) == 0 || len(sumSrc["destination_ips"].([]M)) == 0 {
		t.Fatalf("summary_by=source_ips must still populate domains and destination_ips summaries: %+v", sumSrc)
	}

	// 2c. summary_by=none skips heavy flow/heatmap computation while preserving paginated items and totals.
	repNone := views.TrafficConnections(url.Values{
		"from_ts":    {h1.Format(time.RFC3339)},
		"to_ts":      {h2.Format(time.RFC3339)},
		"summary_by": {"none"},
	})
	if integer(repNone["total"]) != 8 || len(repNone["flow_links"].([]M)) != 0 || len(repNone["activity_heatmap"].([]M)) != 0 {
		t.Fatalf("unexpected summary_by=none report: total=%v flows=%v", repNone["total"], repNone["flow_links"])
	}

	// 2d. Sub-second end timestamp must not drop connections on the exact boundary second of cutoff24h.
	endWithSubsec := time.Date(2026, 12, 31, 12, 0, 10, 543_000_000, time.UTC)
	mat := newTemporalMatrixAccumulator(endWithSubsec)
	mat.observe("node_hk", "2026-12-30T12:00:10.123Z", 100, 200)
	if got := mat.nodeHourlyResult(); len(got) != 1 || str(got[0]["bytes"]) != "300" {
		t.Fatalf("sub-second cutoff24h dropped boundary-second connection: %+v", got)
	}

	// 3. Invalid partial from_ts without to_ts should fail with 422.
	if err := Attempt(func() {
		views.TrafficConnections(url.Values{"from_ts": {h1.Format(time.RFC3339)}})
	}); err == nil {
		t.Fatalf("expected error when to_ts is missing")
	}

	// 4. LiveSnapshot exposes user_id on active_items.
	hub := NewAgentHub()
	tsNow := time.Now().UTC().Format(time.RFC3339)
	hub.updateLive("node_hk", M{
		"sampled_at":         tsNow,
		"rate_valid":         true,
		"upload_bps":         100,
		"download_bps":       200,
		"active_connections": 1,
		"active_items": []any{
			M{
				"id":             "live-1",
				"user":           "usr_alice",
				"domain":         "chatgpt.com",
				"source":         "10.0.0.1:44444",
				"outbound":       "direct",
				"upload_bytes":   "100",
				"download_bytes": "200",
				"started_at":     tsNow,
			},
		},
	}, 0, "", false)
	snap := hub.LiveSnapshot([]string{"node_hk"})
	activeItems := snap["active_items"].([]M)
	if len(activeItems) != 1 || str(activeItems[0]["user_id"]) != "usr_alice" {
		t.Fatalf("expected live active item to expose user_id=usr_alice, got %+v", activeItems)
	}
}
