package sbctl

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestLiveRateWindowThroughTelemetryAndViews(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	v := Views{c.Settings}
	reg := c.CreateAgentRegistration("admin", "rate-semantics-registration", "node_hk")
	tok := str(c.AgentRegister(M{"node_id": "node_hk", "registration_code": reg["registration_code"], "public_key": strings.Repeat("a", 40)}, "100.70.0.10")["agent_token"])
	start := time.Now().UTC().Add(-5 * time.Second)
	stampAt := func(at time.Time) string { return at.Format(time.RFC3339Nano) }
	post := func(at time.Time, valid bool, speed, connections int) {
		c.AgentTelemetry(tok, M{"live": M{"sampled_at": stampAt(at), "rate_valid": valid, "upload_bps": speed, "download_bps": 0, "active_connections": connections}})
	}
	post(start, false, 0, 4)
	checkRate := func(want bool, connections, speed, coverage int) {
		t.Helper()
		n := v.Nodes()[0]
		summary := v.Overview()
		frame := c.hub().LiveSnapshot([]string{"node_hk"})
		row := mapping(array(frame["nodes"])[0])
		regions := array(summary["regions"])
		if len(regions) != 1 || mapping(regions[0])["id"] != "hk" {
			t.Fatalf("unexpected overview regions: %v", regions)
		}
		local := mapping(mapping(regions[0])["snapshot"])
		if integer(local["active_connections"]) != int64(connections) || integer(local["upload_bps"]) != int64(speed) || integer(local["rate_node_count"]) != int64(coverage) || integer(local["fresh_node_count"]) != 1 {
			t.Fatalf("regional snapshot did not track telemetry: %v", local)
		}
		if n["live_rate_valid"] != want || n["live_fresh"] != true || integer(n["active_connections"]) != int64(connections) || integer(n["upload_bps"]) != int64(speed) || integer(summary["rate_node_count"]) != int64(coverage) || integer(summary["fresh_node_count"]) != 1 || integer(summary["active_connections"]) != int64(connections) || integer(frame["rate_node_count"]) != int64(coverage) || row["rate_valid"] != want || integer(frame["active_connections"]) != int64(connections) {
			t.Fatalf("valid=%v node=%v summary=%v frame=%v", want, n, summary, frame)
		}
	}
	checkRate(false, 4, 0, 0)
	post(start.Add(time.Second), true, 0, 2)
	checkRate(true, 2, 0, 1)
	post(start.Add(2*time.Second), true, 70, 1)
	checkRate(true, 1, 70, 1)
	c.hub().updateLive("other", M{"sampled_at": stampAt(start), "targets": M{"rate_window_ms": 0}, "upload_bps": 0, "download_bps": 0, "active_connections": 3}, 0, "", false)
	mix := c.hub().LiveSnapshot([]string{"node_hk", "other"})
	if integer(mix["fresh_node_count"]) != 2 || integer(mix["rate_node_count"]) != 1 || integer(mix["upload_bps"]) != 70 || integer(mix["active_connections"]) != 4 {
		t.Fatal(mix)
	}
	for _, tc := range []struct {
		raw   M
		known bool
	}{{M{"rate_valid": false}, false}, {M{"rate_valid": true}, true}, {M{"targets": M{"rate_window_ms": 0}}, false}, {M{"targets": M{"rate_window_ms": 500}}, true}, {M{}, true}} {
		raw := merge(M{"sampled_at": stampAt(start), "active_connections": 2, "upload_bps": 0, "download_bps": 0}, tc.raw)
		s, ok := readLiveSample(raw, start)
		if !ok || s.RateValid != tc.known {
			t.Fatalf("legacy/explicit marker %v: %v %v", tc.raw, s, ok)
		}
	}
	last := start.Truncate(time.Minute).Add(-time.Minute)
	ls := last.Format(time.RFC3339)
	snapshot := historySnapshot(1, ls, "100", "0")
	send := func(field string, r finishedLiveMinute) M {
		return c.AgentTelemetry(tok, M{"snapshot": snapshot, field: []finishedLiveMinute{r}})
	}
	row := finishedLiveMinute{Minute: ls, Samples: 1, Up: 90, UpPeak: 90, Active: 1}
	reply := send("minute_history", row)
	if reply["acked_minute"] != ls || integer(reply["minute_history_version"]) != 2 {
		t.Fatal(reply)
	}
	row.BaselineSamples = 1
	row.BaselineActiveSum = 3
	reply = send("minute_history_v2", row)
	if reply["acked_minute_v2"] != ls || reply["acked_minute"] != nil {
		t.Fatal(reply)
	}
	row = finishedLiveMinute{Minute: last.Add(-time.Minute).Format(time.RFC3339), BaselineSamples: 1, BaselineActiveSum: 5}
	for range 2 {
		send("minute_history_v2", row)
	}
	minutes := array(v.liveMinutes(url.Values{"minutes": {"2"}, "to": {last.Add(time.Minute).Format(time.RFC3339)}}, time.Now())["points"])
	first, second := mapping(minutes[0]), mapping(minutes[1])
	if first["avg_upload_bps"] != nil || first["peak_node_download_bps"] != nil || integer(first["rate_nodes"]) != 0 || integer(first["sample_count"]) != 1 || integer(first["avg_active_connections"]) != 5 || integer(second["sample_count"]) != 2 || integer(second["rate_sample_count"]) != 1 || integer(second["avg_upload_bps"]) != 90 || integer(second["avg_active_connections"]) != 2 {
		t.Fatal(minutes)
	}
}

func TestLiveMinuteExistingDatabaseAndBaselineAverages(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	v := Views{c.Settings}
	at := time.Now().UTC().Truncate(time.Minute).Add(-2 * time.Minute)
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("ALTER TABLE live_minutes DROP COLUMN baseline_samples")
		d.Exec("DELETE FROM meta WHERE key='migration:live-minute-rate-samples'")
		d.Exec(`INSERT INTO live_minutes(node_id,minute,last_ns,samples,upload_sum,download_sum,active_sum,upload_peak,download_peak) VALUES(?,?,?,2,40,0,2,30,0)`, "node_hk", at.Unix(), at.Add(time.Minute).UnixNano())
	})
	tr.Initialize()
	read := func(minute time.Time) M {
		r := v.liveMinutes(url.Values{"minutes": {"1"}, "to": {minute.Add(time.Minute).Format(time.RFC3339)}}, time.Now())
		return mapping(array(r["points"])[0])
	}
	p := read(at)
	if integer(p["rate_sample_count"]) != 2 || integer(p["avg_upload_bps"]) != 20 {
		t.Fatal("existing minute lost coverage", p)
	}
	min := at.Add(time.Minute)
	s := liveSample{SampledAt: min.Add(time.Second), ActiveConnections: 5}
	write := func() { transaction(tr.Path, true, func(d *DB) { recordLiveMinute(d, "node_hk", &s, time.Now()) }) }
	write()
	write()
	p = read(min)
	if integer(p["sample_count"]) != 1 || integer(p["rate_sample_count"]) != 0 || p["avg_upload_bps"] != nil || integer(p["avg_active_connections"]) != 5 {
		t.Fatal("baseline-only sample counted as rate", p)
	}
	s.SampledAt = min.Add(4 * time.Second)
	s.RateValid = true
	s.ActiveConnections = 1
	s.UploadBps = 80
	write()
	p = read(min)
	if integer(p["rate_nodes"]) != 1 || integer(p["rate_sample_count"]) != 1 || integer(p["avg_upload_bps"]) != 80 || integer(p["avg_active_connections"]) != 3 || integer(p["peak_node_upload_bps"]) != 80 {
		t.Fatal("baseline diluted provisional rate", p)
	}
}
