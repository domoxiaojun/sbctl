package sbctl

import (
	"context"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDBObservabilityMetricsAndWALProbe(t *testing.T) {
	dir := t.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.TrafficDB = filepath.Join(dir, "traffic.db")
	s.TrafficSnapshot = filepath.Join(dir, "telemetry.json")
	s.KeyFile = filepath.Join(dir, "key")
	s.PublicDir = filepath.Join(dir, "publication", "subscriptions")
	s.InventoryFile = filepath.Join(dir, "inventory.json")
	s.PublicBaseURL = "https://sub.test"
	s.AllowedOrigins = []string{"https://admin.test"}
	t.Cleanup(func() {
		invalidatePooledDB(s.ControlDB)
		invalidatePooledDB(s.TrafficDB)
	})

	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	tr := Traffic{Path: s.TrafficDB, Export: s.TrafficSnapshot}
	tr.Initialize()

	globalMetrics.resetDBStats()

	for i := range 10 {
		transaction(s.TrafficDB, true, func(d *DB) {
			ts := connectionTime(time.Now().UTC().Add(-time.Duration(i) * time.Second))
			d.Exec(`INSERT INTO connections(node_id,connection_id,domain,upload,download,started_at,observed_at) VALUES ('node_01',?,'example.test',100,200,?,?)`,
				fmt.Sprintf("obs_c_%d", i), ts, ts)
		})
		transaction(s.TrafficDB, false, func(d *DB) {
			_ = d.Value("SELECT count(*) FROM connections")
		})
	}

	holdReady := make(chan struct{})
	releaseRead := make(chan struct{})
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		transaction(s.TrafficDB, false, func(d *DB) {
			_ = d.Value("SELECT count(*) FROM connections")
			close(holdReady)
			<-releaseRead
		})
	}()
	<-holdReady

	transaction(s.TrafficDB, true, func(d *DB) {
		ts := connectionTime(time.Now().UTC())
		for i := range 40 {
			d.Exec(`INSERT INTO connections(node_id,connection_id,domain,upload,download,started_at,observed_at) VALUES ('node_01',?,?,1024,2048,?,?)`,
				fmt.Sprintf("obs_wal_%d", i), strings.Repeat("a", 80)+".example.test", ts, ts)
		}
	})

	stWhileHeld := probeWALCheckpointPassive(s.TrafficDB)
	if !stWhileHeld.CheckpointValid {
		t.Fatalf("expected valid passive checkpoint probe while reader active, got %+v", stWhileHeld)
	}
	if stWhileHeld.WALBytes <= 0 || stWhileHeld.CheckpointLog <= 0 {
		t.Fatalf("expected non-zero WAL while reader pins snapshot, got %+v", stWhileHeld)
	}
	if stWhileHeld.CheckpointBusy == 0 && stWhileHeld.CheckpointFlushed == stWhileHeld.CheckpointLog {
		t.Fatalf("expected reader snapshot to block full passive checkpoint, got %+v", stWhileHeld)
	}

	close(releaseRead)
	<-readDone

	stAfterRelease := probeWALCheckpointPassive(s.TrafficDB)
	if !stAfterRelease.CheckpointValid || stAfterRelease.CheckpointBusy != 0 || stAfterRelease.CheckpointFlushed < stAfterRelease.CheckpointLog {
		t.Fatalf("expected passive checkpoint to catch up after reader closed, got %+v", stAfterRelease)
	}

	prom := renderPrometheus(c)
	for _, want := range []string{
		`sbctl_db_wal_bytes{db="control"}`,
		`sbctl_db_wal_bytes{db="traffic"}`,
		`sbctl_db_wal_checkpoint_busy{db="traffic"}`,
		`sbctl_db_wal_checkpoint_log_frames{db="traffic"}`,
		`sbctl_db_wal_checkpoint_checkpointed_frames{db="traffic"}`,
		`sbctl_db_transaction_duration_quantile_seconds{db="traffic",mode="rw",quantile="0.5"}`,
		`sbctl_db_transaction_duration_quantile_seconds{db="traffic",mode="rw",quantile="0.95"}`,
		`sbctl_db_transaction_duration_quantile_seconds{db="traffic",mode="rw",quantile="0.99"}`,
		`sbctl_db_wait_duration_quantile_seconds{db="traffic",mode="rw",quantile="0.99"}`,
		`sbctl_db_phase_duration_seconds_sum{db="traffic",mode="rw",phase="conn_wait"}`,
		`sbctl_db_phase_duration_seconds_sum{db="traffic",mode="rw",phase="lock_wait"}`,
		`sbctl_db_phase_duration_seconds_sum{db="traffic",mode="rw",phase="exec"}`,
		`sbctl_db_phase_duration_seconds_sum{db="traffic",mode="rw",phase="commit"}`,
	} {
		if !strings.Contains(prom, want) {
			t.Fatalf("renderPrometheus missing %q", want)
		}
	}

	snap := globalMetrics.snapshotDBLatency()
	rw := snap["traffic\x00rw"]
	if rw.Count < 11 || rw.ExecUs == 0 {
		t.Fatalf("unexpected traffic rw latency breakdown: %+v", rw)
	}
}

func TestDBQueryPlanGuardrails(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.TrafficDB = filepath.Join(dir, "traffic.db")
	s.TrafficSnapshot = filepath.Join(dir, "telemetry.json")
	s.KeyFile = filepath.Join(dir, "key")
	s.PublicDir = filepath.Join(dir, "publication", "subscriptions")
	s.InventoryFile = filepath.Join(dir, "inventory.json")
	s.PublicBaseURL = "https://sub.test"
	s.AllowedOrigins = []string{"https://admin.test"}
	t.Cleanup(func() {
		invalidatePooledDB(s.ControlDB)
		invalidatePooledDB(s.TrafficDB)
	})

	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	tr := Traffic{Path: s.TrafficDB, Export: s.TrafficSnapshot}
	tr.Initialize()

	base := time.Now().UTC().Add(-10 * 24 * time.Hour)
	nowStr := now()
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec("INSERT OR IGNORE INTO groups(id,name) VALUES ('grp_1','G1')")
		for i := range 10 {
			nid := fmt.Sprintf("node_%02d", i)
			d.Exec(`INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled)
VALUES (?,?,?,?,?,?,'{}','[]',?,?,1,1,?,1)`,
				nid, nid, "hk", "HK", fmt.Sprintf("10.0.0.%d", i+1), nid+".test", strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64), nowStr)
		}
		for i := range 200 {
			oid := fmt.Sprintf("op_%04d", i)
			nid := fmt.Sprintf("node_%02d", i%10)
			state := "done"
			lease := 0.0
			if i >= 190 {
				state = "queued"
			}
			if i >= 198 {
				lease = timestamp() + 60
			}
			d.Exec("INSERT INTO operations(id,kind,subject,state,priority,created_at) VALUES (?,'update_grants',?,'completed',10,?)", oid, oid, nowStr)
			d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,attempts,next_attempt_at,lease_until) VALUES (?,?,?,?,?,0,0,?)", fmt.Sprintf("ob_%04d", i), oid, nid, 10, state, lease)
		}
	})

	transaction(s.TrafficDB, true, func(d *DB) {
		stmt, err := d.Conn().PrepareContext(context.Background(), `INSERT INTO connections(node_id,connection_id,user_id,domain,source_ip,destination_ip,destination_port,upload,download,started_at,observed_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)`)
		check(err)
		defer stmt.Close()
		for i := range 4000 {
			ts := connectionTime(base.Add(time.Duration(i) * 3 * time.Minute))
			_, err := stmt.ExecContext(context.Background(),
				fmt.Sprintf("node_%02d", i%10),
				fmt.Sprintf("c_%06d", i),
				fmt.Sprintf("usr_%03d", i%50),
				fmt.Sprintf("d%03d.example.test", i%100),
				fmt.Sprintf("198.51.100.%d", (i%200)+1),
				fmt.Sprintf("203.0.113.%d", (i%200)+1),
				443, int64(1000+i), int64(2000+i), ts, ts)
			check(err)
		}
	})

	// Run PRAGMA optimize=0x10002 (same as initializeDB / compactDB).
	for _, p := range []string{s.ControlDB, s.TrafficDB} {
		_, conn, rel := pooledDB(p, true)
		_, err := conn.ExecContext(context.Background(), "PRAGMA optimize=0x10002")
		check(err)
		_ = conn.Close()
		rel()
	}

	explain := func(dbPath, query string, args ...any) string {
		var details []string
		transaction(dbPath, false, func(d *DB) {
			for _, r := range d.Rows("EXPLAIN QUERY PLAN "+query, args...) {
				details = append(details, str(r["detail"]))
			}
		})
		return strings.Join(details, " | ")
	}

	// 1. Verify dropped indexes are absent and sqlite_stat1 is populated.
	transaction(s.TrafficDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM sqlite_stat1")) == 0 {
			t.Fatal("expected sqlite_stat1 to be populated after PRAGMA optimize=0x10002")
		}
		for _, dropped := range []string{
			"traffic_connections_started",
			"traffic_connections_node_started",
			"traffic_connections_upload_sort",
			"traffic_connections_download_sort",
			"traffic_connections_bytes_sort",
		} {
			if d.Value("SELECT 1 FROM sqlite_master WHERE type='index' AND name=?", dropped) != nil {
				t.Fatalf("unexpected dropped index still exists: %s", dropped)
			}
		}
	})

	st := connectionTime(base)
	en := connectionTime(time.Now().UTC())

	// 2. User filter must activate partial index traffic_connections_user_time.
	pUser := explain(s.TrafficDB, "SELECT * FROM connections WHERE started_at>=? AND started_at<? AND user_id<>'' AND user_id=? ORDER BY started_at DESC LIMIT 100", st, en, "usr_001")
	if !strings.Contains(pUser, "traffic_connections_user_time") {
		t.Fatalf("expected user filter to use traffic_connections_user_time, got: %s", pUser)
	}

	// 3. Default time-ordered paging must use traffic_connections_started_order without temp B-Tree sort.
	pPage := explain(s.TrafficDB, "SELECT * FROM connections WHERE started_at>=? AND started_at<? ORDER BY started_at DESC, connection_id DESC, node_id DESC LIMIT 100 OFFSET 0", st, en)
	if !strings.Contains(pPage, "traffic_connections_started_order") || strings.Contains(pPage, "USE TEMP B-TREE FOR ORDER BY") {
		t.Fatalf("expected default paging to stream from traffic_connections_started_order without temp sort, got: %s", pPage)
	}

	// 4. Prune subquery must use covering index traffic_connections_started_order.
	pPrune := explain(s.TrafficDB, "DELETE FROM connections WHERE rowid IN (SELECT rowid FROM connections WHERE started_at<? ORDER BY started_at LIMIT 2048)", st)
	if !strings.Contains(pPrune, "COVERING INDEX traffic_connections_started_order") {
		t.Fatalf("expected prune subquery to use COVERING INDEX traffic_connections_started_order, got: %s", pPrune)
	}

	// 5. Worker.Claim busy subquery must activate partial index outbox_node_lease.
	ts := timestamp()
	pClaim := explain(s.ControlDB, "SELECT o.* FROM outbox o WHERE o.state<>'done' AND o.next_attempt_at<=? AND o.lease_until<? AND NOT EXISTS(SELECT 1 FROM outbox busy WHERE busy.node_id=o.node_id AND busy.lease_until>0 AND busy.lease_until>=?) AND NOT EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=o.node_id AND j.kind IN ('configure','protocol_change','config_change','outbound_change','restart','verify_inbounds') AND j.state='running' AND j.lease_until>=?) ORDER BY o.priority DESC,o.next_attempt_at,o.id LIMIT 1", ts, ts, ts, ts)
	if !strings.Contains(pClaim, "outbox_node_lease") {
		t.Fatalf("expected Worker.Claim busy check to use partial index outbox_node_lease, got: %s", pClaim)
	}
}

func TestConnectionReportFusedAndCachedAuditParity(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.TrafficDB = filepath.Join(dir, "traffic.db")
	s.TrafficSnapshot = filepath.Join(dir, "telemetry.json")
	s.KeyFile = filepath.Join(dir, "key")
	s.PublicDir = filepath.Join(dir, "publication", "subscriptions")
	s.InventoryFile = filepath.Join(dir, "inventory.json")
	s.PublicBaseURL = "https://sub.test"
	s.AllowedOrigins = []string{"https://admin.test"}
	t.Cleanup(func() {
		invalidatePooledDB(s.ControlDB)
		invalidatePooledDB(s.TrafficDB)
	})

	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	tr := Traffic{Path: s.TrafficDB, Export: s.TrafficSnapshot}
	tr.Initialize()

	// Register a relay node so relay_connections is exercised both before and after node IP change.
	nowStr := now()
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec(`INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled)
VALUES ('node_relay','Relay HK','hk','HK','198.51.100.77','relay.test','198.51.100.77','{}','[]',?,?,1,1,?,1)`,
			strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64), nowStr)
	})

	// Span 3 sealed historical days + yesterday crossing the 24h cutoff + today unsealed tail.
	nowUTC := time.Now().UTC().Truncate(time.Second)
	todayCut := nowUTC.Truncate(24 * time.Hour)
	records := []TrafficConnection{
		// Sealed 3 days ago: large + upload-heavy + sensitive port 22 + long connection (>600s) + relay source
		{ID: "c_old_1", User: "usr_1", Inbound: "anytls-in", InboundType: "anytls", Network: "tcp", Domain: "ssh.example", Destination: "203.0.113.10:22", Source: "198.51.100.77:51000", Outbound: "direct", OutboundType: "direct", Rule: "final", Upload: "60000000", Download: "10000000", StartedAt: connectionTime(todayCut.Add(-72*time.Hour + 2*time.Hour)), ClosedAt: connectionTime(todayCut.Add(-72*time.Hour + 2*time.Hour + 700*time.Second))},
		// Sealed 2 days ago: blocked + IPv6 + direct inbound
		{ID: "c_old_2", User: "usr_2", Inbound: "direct-in", InboundType: "direct", Network: "udp", Domain: "ads.example", Destination: "[2001:db8::9]:443", Source: "198.51.100.20:52000", Outbound: "block", OutboundType: "block", Rule: "geosite-ads", Upload: "4096", Download: "8192", StartedAt: connectionTime(todayCut.Add(-48*time.Hour + 5*time.Hour)), ClosedAt: connectionTime(todayCut.Add(-48*time.Hour + 5*time.Hour + 10*time.Second))},
		// Sealed yesterday BEFORE 24h cutoff (should be in audit/flows/heatmap, NOT in 24h node_hourly)
		{ID: "c_yest_before24", User: "usr_1", Inbound: "vless-in", InboundType: "vless", Network: "tcp", Domain: "early.example", Destination: "203.0.113.20:443", Source: "198.51.100.21:53000", Outbound: "hk-out", OutboundType: "anytls", Rule: "stream", Upload: "2000", Download: "5000", StartedAt: connectionTime(todayCut.Add(-23 * time.Hour)), ClosedAt: connectionTime(todayCut.Add(-23*time.Hour + 5*time.Second))},
		// Sealed yesterday INSIDE 24h cutoff (20 minutes before midnight UTC, overlaps last 24h when nowUTC < 23:40)
		{ID: "c_yest_in24", User: "usr_2", Inbound: "vless-in", InboundType: "vless", Network: "tcp", Domain: "late.example", Destination: "203.0.113.21:443", Source: "198.51.100.77:54000", Outbound: "direct", OutboundType: "direct", Rule: "final", Upload: "3000", Download: "9000", StartedAt: connectionTime(todayCut.Add(-20 * time.Minute)), ClosedAt: connectionTime(todayCut.Add(-19 * time.Minute))},
		// Today unsealed tail
		{ID: "c_today_1", User: "usr_1", Inbound: "anytls-in", InboundType: "anytls", Network: "tcp", Domain: "today.example", Destination: "203.0.113.30:443", Source: "198.51.100.30:55000", Outbound: "direct", OutboundType: "direct", Rule: "final", Upload: "5000", Download: "15000", StartedAt: connectionTime(todayCut.Add(10 * time.Minute)), ClosedAt: connectionTime(todayCut.Add(12 * time.Minute))},
	}
	transaction(s.TrafficDB, true, func(d *DB) {
		storeTrafficConnections(d, "node_relay", records[:3])
		storeTrafficConnections(d, "node_sg", records[3:])
	})

	v := Views{Settings: s}
	q := url.Values{
		"from":     {todayCut.Add(-96 * time.Hour).In(trafficZone).Format(time.DateOnly)},
		"to":       {nowUTC.In(trafficZone).Format(time.DateOnly)},
		"trend_by": {"day"},
	}

	// 1. Cold run (fused single-pass populates sealed cache).
	purgeCachedConnectionGroups(s.TrafficDB, nowUTC.AddDate(10, 0, 0))
	cold := v.TrafficConnections(q)

	// 2. Warm run (sealed cache hit for both dims and audit + 24h node_hourly overlap fill).
	warm := v.TrafficConnections(q)

	// 3. Direct reference computation via original computeConnectionAuditInsightsAndFlows.
	f := parseConnectionQuery(q)
	relayNodes := v.clusterNodeIPMap()
	f.applySourceExclusions(relayNodes)
	var refInsights M
	var refFlows, refHeatmap, refNodeHourly []M
	readTrafficDB(s.TrafficDB, func(d *DB) {
		refInsights, refFlows, refHeatmap, refNodeHourly = computeConnectionAuditInsightsAndFlows(d, f, relayNodes)
	})

	assertEqualJSON := func(name string, got, want any) {
		t.Helper()
		g, w := string(canonical(got)), string(canonical(want))
		if g != w {
			t.Fatalf("%s mismatch:\n got: %s\nwant: %s", name, g, w)
		}
	}

	assertEqualJSON("cold vs ref audit_insights", cold["audit_insights"], refInsights)
	assertEqualJSON("cold vs ref flow_links", cold["flow_links"], refFlows)
	assertEqualJSON("cold vs ref activity_heatmap", cold["activity_heatmap"], refHeatmap)
	assertEqualJSON("cold vs ref node_hourly", cold["node_hourly"], refNodeHourly)

	assertEqualJSON("warm vs ref audit_insights", warm["audit_insights"], refInsights)
	assertEqualJSON("warm vs ref flow_links", warm["flow_links"], refFlows)
	assertEqualJSON("warm vs ref activity_heatmap", warm["activity_heatmap"], refHeatmap)
	assertEqualJSON("warm vs ref node_hourly", warm["node_hourly"], refNodeHourly)
	assertEqualJSON("warm vs cold summary", warm["summary"], cold["summary"])

	// 4. Mutate a sealed historical day and ensure revision trigger invalidates both caches.
	transaction(s.TrafficDB, true, func(d *DB) {
		storeTrafficConnections(d, "node_sg", []TrafficConnection{
			{ID: "c_old_late", User: "usr_2", Inbound: "vless-in", InboundType: "vless", Network: "tcp", Domain: "late-replay.example", Destination: "203.0.113.99:22", Source: "198.51.100.88:55555", Outbound: "block", OutboundType: "block", Rule: "ads", Upload: "100", Download: "200", StartedAt: connectionTime(todayCut.Add(-48*time.Hour + 6*time.Hour))},
		})
	})
	afterMutation := v.TrafficConnections(q)
	readTrafficDB(s.TrafficDB, func(d *DB) {
		refInsights, refFlows, refHeatmap, refNodeHourly = computeConnectionAuditInsightsAndFlows(d, f, relayNodes)
	})
	assertEqualJSON("after-mutation audit_insights", afterMutation["audit_insights"], refInsights)
	assertEqualJSON("after-mutation flow_links", afterMutation["flow_links"], refFlows)
	assertEqualJSON("after-mutation activity_heatmap", afterMutation["activity_heatmap"], refHeatmap)

	// 5. Changing relay node IP must immediately update relay_connections even with warm sealed cache.
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET management_address='198.51.100.20',public_ipv4='198.51.100.20' WHERE id='node_relay'")
	})
	afterRelayChange := v.TrafficConnections(q)
	if got := integer(mapping(afterRelayChange["audit_insights"])["relay_connections"]); got != 1 {
		t.Fatalf("expected updated relay_connections=1 with warm cache, got %d", got)
	}
}

func TestHistoryVersionOptimisticDirtyClear(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tr := Traffic{Path: filepath.Join(dir, "traffic.db"), Export: filepath.Join(dir, "telemetry.json")}
	tr.Initialize()
	t.Cleanup(func() { invalidatePooledDB(tr.Path) })

	at := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	day := at.In(trafficZone).Format(time.DateOnly)
	bin := historyBin{"history_days", "day", time.DateOnly, 24 * time.Hour}

	var v1, v2 int64
	transaction(tr.Path, true, func(d *DB) {
		bin.store(d, "node_hk", at.In(trafficZone), M{"from": at.Format(time.RFC3339Nano), "to": at.Format(time.RFC3339Nano)})
		v1 = integer(d.Value("SELECT version FROM history_days WHERE node_id='node_hk' AND day=?", day))
		bin.store(d, "node_hk", at.In(trafficZone), M{"from": at.Format(time.RFC3339Nano), "to": at.Add(time.Minute).Format(time.RFC3339Nano)})
		v2 = integer(d.Value("SELECT version FROM history_days WHERE node_id='node_hk' AND day=?", day))
	})
	if v1 != 1 || v2 != 2 {
		t.Fatalf("expected monotonic version 1 -> 2, got %d -> %d", v1, v2)
	}

	// Clearing with stale version must keep dirty=1; clearing with current version clears dirty=0.
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("UPDATE history_days SET dirty=0 WHERE node_id='node_hk' AND day=? AND version=?", day, v1)
		if integer(d.Value("SELECT dirty FROM history_days WHERE node_id='node_hk' AND day=?", day)) != 1 {
			t.Fatal("stale version erroneously cleared dirty flag")
		}
	})
	tr.WriteExport()
	transaction(tr.Path, false, func(d *DB) {
		if integer(d.Value("SELECT dirty FROM history_days WHERE node_id='node_hk' AND day=?", day)) != 0 {
			t.Fatal("expected WriteExport to clear dirty using current version")
		}
	})
}
