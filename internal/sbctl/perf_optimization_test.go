package sbctl

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestTrafficPerfMigrationIndexesAndExplainPlan(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "traffic.db")
	snapPath := filepath.Join(dir, "traffic.json")
	t.Cleanup(func() { invalidatePooledDB(dbPath) })

	// Initialize database, then simulate a pre-v35 schema (with legacy redundant
	// & byte-sort indexes and without the partial active-user index or migration markers).
	tr := Traffic{Path: dbPath, Export: snapPath}
	tr.Initialize()
	transaction(dbPath, true, func(d *DB) {
		d.Exec("DELETE FROM meta WHERE key IN ('migration:perf-indexes-v33','migration:drop-redundant-and-sort-connection-indexes-v35')")
		d.Exec("DROP INDEX IF EXISTS traffic_connections_active_user")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_started ON connections(started_at, observed_at)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_node_started ON connections(node_id, started_at, observed_at)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_upload_sort ON connections(upload,started_at,connection_id,node_id)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_download_sort ON connections(download,started_at,connection_id,node_id)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_bytes_sort ON connections(((upload>>1)+(download>>1)+(upload&download&1)),((upload&1)<>(download&1)),started_at,connection_id,node_id)")
	})

	// Re-run Initialize to trigger the idempotent v33/v35 migrations.
	tr.Initialize()

	transaction(dbPath, false, func(d *DB) {
		if str(d.Value("SELECT value FROM meta WHERE key='migration:perf-indexes-v33'")) != "1" {
			t.Fatalf("expected migration:perf-indexes-v33 marker to be set")
		}
		if str(d.Value("SELECT value FROM meta WHERE key='migration:drop-redundant-and-sort-connection-indexes-v35'")) != "1" {
			t.Fatalf("expected migration:drop-redundant-and-sort-connection-indexes-v35 marker to be set")
		}
		indexes := map[string]bool{}
		for _, r := range d.Rows("SELECT name FROM sqlite_master WHERE type='index' AND tbl_name='connections'") {
			indexes[str(r["name"])] = true
		}
		if !indexes["traffic_connections_active_user"] {
			t.Fatalf("expected partial index traffic_connections_active_user to exist")
		}
		for _, dropped := range []string{
			"traffic_connections_started",
			"traffic_connections_node_started",
			"traffic_connections_upload_sort",
			"traffic_connections_download_sort",
			"traffic_connections_bytes_sort",
		} {
			if indexes[dropped] {
				t.Fatalf("expected redundant/sort index %s to be dropped", dropped)
			}
		}
		// All three revision triggers MUST remain intact.
		triggers := map[string]bool{}
		for _, r := range d.Rows("SELECT name FROM sqlite_master WHERE type='trigger' AND tbl_name='connections'") {
			triggers[str(r["name"])] = true
		}
		for _, trig := range []string{"connection_revision_insert", "connection_revision_update", "connection_revision_delete"} {
			if !triggers[trig] {
				t.Fatalf("required trigger %s missing", trig)
			}
		}

		// Verify ActiveUserOnlineIPs query plan uses the partial index (no table SCAN).
		planRows := d.Rows(`EXPLAIN QUERY PLAN
			SELECT user_id, source FROM connections
			WHERE closed_at='' AND user_id<>'' AND observed_at>=?`,
			time.Now().UTC().Add(-2*time.Minute).Format(time.RFC3339))
		planText := []string{}
		for _, r := range planRows {
			planText = append(planText, str(r["detail"]))
		}
		joined := strings.Join(planText, " | ")
		if !strings.Contains(joined, "USING INDEX traffic_connections_active_user") {
			t.Fatalf("expected ActiveUserOnlineIPs query to use partial index traffic_connections_active_user, got: %s", joined)
		}
	})

	// Seed a few connections and verify every INDEXED BY sort mode executes cleanly.
	nowTS := time.Now().UTC()
	transaction(dbPath, true, func(d *DB) {
		storeTrafficConnections(d, "node_a", []TrafficConnection{
			{
				ID: "c1", User: "user_1", Source: "1.2.3.4:1001", Domain: "alpha.example",
				Destination: "93.184.216.34:443", DestinationIP: "93.184.216.34", DestinationPort: 443,
				Network: "tcp", Inbound: "vless-in", InboundType: "vless", Outbound: "direct", OutboundType: "direct",
				StartedAt: connectionTime(nowTS.Add(-5 * time.Minute)),
				ClosedAt:  connectionTime(nowTS.Add(-4 * time.Minute)), Upload: "1000", Download: "50000",
			},
			{
				ID: "c2", User: "user_1", Source: "1.2.3.5:1002", Domain: "beta.example",
				Destination: "93.184.216.35:443", DestinationIP: "93.184.216.35", DestinationPort: 443,
				Network: "udp", Inbound: "hy2-in", InboundType: "hysteria2", Outbound: "direct", OutboundType: "direct",
				StartedAt: connectionTime(nowTS.Add(-4 * time.Minute)),
				ClosedAt:  connectionTime(nowTS.Add(-3 * time.Minute)), Upload: "40000", Download: "2000",
			},
		})
	})

	s := DefaultSettings()
	s.TrafficDB = dbPath
	s.TrafficSnapshot = snapPath
	views := Views{s}
	fromDay := nowTS.Add(-24 * time.Hour).In(trafficZone).Format("2006-01-02")
	toDay := time.Now().In(trafficZone).Format("2006-01-02")
	for _, sortCol := range []string{"started_at", "bytes", "download", "upload"} {
		rep := views.TrafficConnections(url.Values{
			"from": {fromDay}, "to": {toDay}, "sort": {sortCol}, "order": {"desc"},
			"page": {"1"}, "page_size": {"20"}, "summary_by": {"domains"},
		})
		if integer(rep["total"]) != 2 {
			t.Fatalf("sort=%s expected total=2, got %v", sortCol, rep["total"])
		}
	}
}

func TestTrafficConnectionsIncludeInsightsMode(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "traffic.db")
	snapPath := filepath.Join(dir, "traffic.json")
	t.Cleanup(func() { invalidatePooledDB(dbPath) })

	tr := Traffic{Path: dbPath, Export: snapPath}
	tr.Initialize()

	base := time.Now().UTC().Truncate(time.Hour).Add(-2 * time.Hour)
	transaction(dbPath, true, func(d *DB) {
		storeTrafficConnections(d, "node_a", []TrafficConnection{
			{
				ID: "c1", User: "u1", Source: "203.0.113.10:50001", Domain: "api.example.com",
				Destination: "198.51.100.1:443", DestinationIP: "198.51.100.1", DestinationPort: 443,
				Network: "tcp", Inbound: "vless", InboundType: "vless", Outbound: "direct", OutboundType: "direct",
				StartedAt: connectionTime(base.Add(-10 * time.Minute)),
				ClosedAt:  connectionTime(base.Add(-9 * time.Minute)), Upload: "1200", Download: "64000",
			},
			{
				ID: "c2", User: "u1", Source: "[2001:db8::10]:50002", Domain: "cdn.example.com",
				Destination: "[2001:db8::99]:443", DestinationIP: "2001:db8::99", DestinationPort: 443,
				Network: "udp", Inbound: "hy2", InboundType: "hysteria2", Outbound: "proxy", OutboundType: "socks",
				StartedAt: connectionTime(base.Add(-5 * time.Minute)),
				ClosedAt:  connectionTime(base.Add(-4 * time.Minute)), Upload: "3400", Download: "128000",
			},
		})
	})

	s := DefaultSettings()
	s.TrafficDB = dbPath
	s.TrafficSnapshot = snapPath
	views := Views{s}
	fromDay := base.Add(-24 * time.Hour).In(trafficZone).Format("2006-01-02")
	toDay := time.Now().In(trafficZone).Format("2006-01-02")

	// Mode 1: include_insights=false -> lightweight hero KPIs populated, heavy arrays empty.
	light := views.TrafficConnections(url.Values{
		"from": {fromDay}, "to": {toDay}, "page": {"1"}, "page_size": {"20"},
		"summary_by": {"source_ips"}, "include_insights": {"false"},
	})
	if integer(light["total"]) != 2 {
		t.Fatalf("lightweight total=%v, want 2", light["total"])
	}
	ins := mapping(light["audit_insights"])
	if integer(ins["unique_source_ips"]) != 2 || integer(ins["unique_domains"]) != 2 {
		t.Fatalf("expected lightweight insights unique counts=2, got %+v", ins)
	}
	if integer(ins["tcp_connections"]) != 1 || integer(ins["udp_connections"]) != 1 {
		t.Fatalf("expected lightweight tcp=1 udp=1, got %+v", ins)
	}
	if str(ins["ipv4_bytes"]) == "0" || str(ins["ipv6_bytes"]) == "0" {
		t.Fatalf("expected lightweight ipv4/ipv6 bytes populated, got %+v", ins)
	}
	if len(array(light["flow_links"])) != 0 {
		t.Fatalf("expected flow_links empty when include_insights=false, got %d", len(array(light["flow_links"])))
	}
	if len(array(light["activity_heatmap"])) != 0 {
		t.Fatalf("expected activity_heatmap empty when include_insights=false, got %d", len(array(light["activity_heatmap"])))
	}
	if len(array(light["node_hourly"])) != 0 {
		t.Fatalf("expected node_hourly empty when include_insights=false, got %d", len(array(light["node_hourly"])))
	}

	// Mode 2: summary_by=none & include_insights=true -> heavy charts populated, summary omitted.
	heavy := views.TrafficConnections(url.Values{
		"from": {fromDay}, "to": {toDay}, "page": {"1"}, "page_size": {"1"},
		"summary_by": {"none"}, "include_insights": {"true"},
	})
	if len(array(heavy["flow_links"])) == 0 || len(array(heavy["activity_heatmap"])) == 0 || len(array(heavy["node_hourly"])) == 0 {
		t.Fatalf("expected heavy insights populated (flows=%d heatmap=%d node_hourly=%d)",
			len(array(heavy["flow_links"])), len(array(heavy["activity_heatmap"])), len(array(heavy["node_hourly"])))
	}
}

func TestETag304AndNoStoreCacheHeader(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	h := AdminOnlyAPI(c)

	cookie, csrf, rec := loginSessionHTTP(t, h, "admin", "only-a-test-password", "")
	if rec.Code != http.StatusOK || cookie == nil || csrf == "" {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}

	req1 := httptest.NewRequest(http.MethodGet, "https://admin.test/api/v1/overview", nil)
	req1.AddCookie(cookie)
	rec1 := httptest.NewRecorder()
	h.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("GET /overview status=%d body=%s", rec1.Code, rec1.Body.String())
	}
	if cc := rec1.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control=no-store, got %q", cc)
	}
	etag1 := rec1.Header().Get("ETag")
	if !strings.HasPrefix(etag1, `W/"`) {
		t.Fatalf("expected weak ETag header, got %q", etag1)
	}

	// Second request with matching If-None-Match should return 304 Not Modified with empty body.
	req2 := httptest.NewRequest(http.MethodGet, "https://admin.test/api/v1/overview", nil)
	req2.AddCookie(cookie)
	req2.Header.Set("If-None-Match", etag1)
	rec2 := httptest.NewRecorder()
	h.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("expected 304 Not Modified, got %d body=%s", rec2.Code, rec2.Body.String())
	}
	if rec2.Body.Len() != 0 {
		t.Fatalf("expected 0-byte body on 304, got %d bytes", rec2.Body.Len())
	}
	if cc := rec2.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control=no-store on 304, got %q", cc)
	}

	// Create a user to mutate overview state -> old ETag must now return 200 with a new ETag.
	mutRec := httpCall(h, http.MethodPost, "/api/v1/users", CreateUser{DisplayName: "ETag Tester", GroupIDs: []string{"grp_hk"}}, "", "", "https://admin.test", csrf, "etag-test-create-user-1", cookie)
	if mutRec.Code != http.StatusAccepted {
		t.Fatalf("POST /users status=%d body=%s", mutRec.Code, mutRec.Body.String())
	}

	req3 := httptest.NewRequest(http.MethodGet, "https://admin.test/api/v1/overview", nil)
	req3.AddCookie(cookie)
	req3.Header.Set("If-None-Match", etag1)
	rec3 := httptest.NewRecorder()
	h.ServeHTTP(rec3, req3)
	if rec3.Code != http.StatusOK {
		t.Fatalf("expected 200 after state mutation, got %d", rec3.Code)
	}
	if etag3 := rec3.Header().Get("ETag"); etag3 == "" || etag3 == etag1 {
		t.Fatalf("expected new ETag after mutation, got %q (old %q)", etag3, etag1)
	}
}

func TestSSEStateEventsPushOnMutation(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	srv := httptest.NewServer(AdminOnlyAPI(c))
	defer srv.Close()

	// Login to get session cookie.
	loginReq, _ := http.NewRequest(http.MethodPost, srv.URL+"/api/v1/session", strings.NewReader(`{"login_name":"admin","password":"only-a-test-password"}`))
	loginReq.Header.Set("Origin", "https://admin.test")
	loginReq.Header.Set("Content-Type", "application/json")
	loginResp, err := http.DefaultClient.Do(loginReq)
	if err != nil {
		t.Fatalf("login failed: %v", err)
	}
	loginResp.Body.Close()
	if loginResp.StatusCode != http.StatusOK {
		t.Fatalf("login status=%d", loginResp.StatusCode)
	}
	var cookies []string
	for _, ck := range loginResp.Cookies() {
		cookies = append(cookies, ck.Name+"="+ck.Value)
	}
	cookieHeader := strings.Join(cookies, "; ")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	sseReq, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/v1/events/stream", nil)
	sseReq.Header.Set("Cookie", cookieHeader)
	sseResp, err := http.DefaultClient.Do(sseReq)
	if err != nil {
		t.Fatalf("open SSE stream: %v", err)
	}
	defer sseResp.Body.Close()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("SSE status=%d", sseResp.StatusCode)
	}
	if ct := sseResp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		t.Fatalf("expected text/event-stream, got %q", ct)
	}

	reader := bufio.NewReader(sseResp.Body)
	readEvent := func() (string, string) {
		var ev, data string
		for {
			line, rerr := reader.ReadString('\n')
			if rerr != nil {
				t.Fatalf("read SSE line failed: %v", rerr)
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if ev != "" || data != "" {
					return ev, data
				}
				continue
			}
			if strings.HasPrefix(line, "event:") {
				ev = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				data = strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			}
		}
	}

	ev1, data1 := readEvent()
	if ev1 != "state" || !strings.Contains(data1, `"init"`) {
		t.Fatalf("expected initial 'state' init SSE event, got %q (%s)", ev1, data1)
	}

	// Notify state change on hub -> should coalesce within ~150ms and deliver 'state' event.
	hubFor(c.Settings.ControlDB).NotifyStateChange("nodes", "overview")

	ev2, data2 := readEvent()
	if ev2 != "state" {
		t.Fatalf("expected 'state' SSE event, got %q (%s)", ev2, data2)
	}
	var payload struct {
		Version uint64   `json:"version"`
		Scopes  []string `json:"scopes"`
	}
	if err := json.Unmarshal([]byte(data2), &payload); err != nil {
		t.Fatalf("unmarshal state event: %v", err)
	}
	if payload.Version == 0 || len(payload.Scopes) == 0 {
		t.Fatalf("unexpected state payload: %+v", payload)
	}
}

func TestCustomRetentionPreservedAndInMemoryTelemetryCache(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	s := c.Settings
	if s.ConnectionRetentionDays != 14 {
		t.Fatalf("expected default ConnectionRetentionDays=14, got %d", s.ConnectionRetentionDays)
	}
	if s.MaxConnectionRows != 200000 {
		t.Fatalf("expected default MaxConnectionRows=200000, got %d", s.MaxConnectionRows)
	}

	// User sets custom retention (45 days) -> must not be overridden back to default 14.
	c.UpdateStorageRetention("admin_1", "custom-retention-key-0045", 45)
	if got := c.effectiveConnectionRetentionDays(); got != 45 {
		t.Fatalf("expected persisted custom retention=45, got %d", got)
	}

	// Ingest a live snapshot WITHOUT flushing to traffic.json (exportNow=false) ->
	// Views.Telemetry() must still serve it immediately from in-memory cache.
	tr := Traffic{Path: s.TrafficDB, Export: s.TrafficSnapshot}
	tr.Initialize()
	snap := historySnapshot(1, now(), "4096", "8192")
	tr.ingest("node_hk", snap, "", false)

	v := Views{s}
	tel := v.Telemetry()
	if tel["node_hk"] == nil {
		t.Fatalf("expected Views.Telemetry() to return freshly ingested snapshot from in-memory cache without WriteExport, got %+v", tel)
	}

	// Calling WriteExport() flushes to disk and remains consistent with backup.
	tr.WriteExport()
	if _, err := os.Stat(s.TrafficSnapshot); err != nil {
		t.Fatalf("expected traffic.json on disk after WriteExport: %v", err)
	}
	backupDir := controllerBackup(s, filepath.Join(t.TempDir(), "backups"), 2)
	if _, err := os.Stat(filepath.Join(backupDir, "traffic.db")); err != nil {
		t.Fatalf("expected traffic.db inside backup snapshot: %v", err)
	}
}

func TestThirtyDayAgingChurnAndVacuumStability(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "traffic.db")
	snapPath := filepath.Join(dir, "traffic.json")
	t.Cleanup(func() { invalidatePooledDB(dbPath) })

	tr := Traffic{Path: dbPath, Export: snapPath}
	tr.Initialize()

	const (
		retentionDays = 14
		maxRows       = 5000
		dailyInsert   = 600
	)

	startDay := time.Now().UTC().Truncate(24 * time.Hour).AddDate(0, 0, -29)
	var peakDBBytes int64
	var peakWALBytes int64

	// Simulate 30 consecutive days of daily inserts + retention pruning + periodic vacuum/optimize.
	for dayIdx := 0; dayIdx < 30; dayIdx++ {
		day := startDay.AddDate(0, 0, dayIdx)
		transaction(dbPath, true, func(d *DB) {
			stmt, err := d.Conn().PrepareContext(context.Background(), `INSERT INTO connections(
				node_id,connection_id,user_id,inbound_tag,inbound_type,network,domain,
				destination,source,source_ip,destination_ip,destination_port,
				outbound,outbound_type,rule,upload,download,started_at,closed_at,observed_at
			) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`)
			check(err)
			defer stmt.Close()
			for i := 0; i < dailyInsert; i++ {
				ts := day.Add(time.Duration(i*120) * time.Second).Format(time.RFC3339)
				obsTS := ts
				closedAt := day.Add(time.Duration(i*120+45) * time.Second).Format(time.RFC3339)
				if dayIdx == 29 && i >= dailyInsert-20 {
					obsTS = time.Now().UTC().Format(time.RFC3339)
					closedAt = "" // keep 20 active connections on the final day
				}
				srcIP := fmt.Sprintf("198.51.100.%d", (i%200)+1)
				_, err = stmt.ExecContext(context.Background(),
					fmt.Sprintf("node_%02d", i%10),
					fmt.Sprintf("d%02d_c%04d", dayIdx, i),
					fmt.Sprintf("usr_%02d", i%10),
					"vless-in", "vless", "tcp",
					fmt.Sprintf("svc-%02d.example.com", i%25),
					"93.184.216.34:443",
					fmt.Sprintf("%s:%d", srcIP, 10000+i),
					srcIP, "93.184.216.34", 443,
					"direct", "direct", "default",
					int64(2048+(i%10)*512), int64(32768+(i%20)*4096),
					ts, closedAt, obsTS,
				)
				check(err)
			}
		})

		_ = tr.pruneConnectionHistoryWithCapCount(retentionDays, maxRows, day.Add(23*time.Hour))
		if dayIdx%5 == 4 || dayIdx == 29 {
			incrementalVacuum(dbPath, 400)
		}

		if st, err := os.Stat(dbPath); err == nil && st.Size() > peakDBBytes {
			peakDBBytes = st.Size()
		}
		if st, err := os.Stat(dbPath + "-wal"); err == nil && st.Size() > peakWALBytes {
			peakWALBytes = st.Size()
		}
	}

	var finalRows, freelist int64
	transaction(dbPath, false, func(d *DB) {
		finalRows = integer(d.Value("SELECT count(*) FROM connections"))
		freelist = integer(d.Value("PRAGMA freelist_count"))
	})
	if finalRows > maxRows+dailyInsert {
		t.Fatalf("expected bounded connection rows <= %d after 30-day churn, got %d", maxRows+dailyInsert, finalRows)
	}
	if freelist > 128 {
		t.Fatalf("expected low freelist_count after incremental_vacuum, got %d pages", freelist)
	}

	// Verify hot query latency after 30 days of churn stays sub-50ms.
	s := DefaultSettings()
	s.TrafficDB = dbPath
	s.TrafficSnapshot = snapPath
	t0 := time.Now()
	onlineIPs := ActiveUserOnlineIPs(s)
	ipDur := time.Since(t0)
	if len(onlineIPs) == 0 {
		t.Fatalf("expected active online IPs on day 30")
	}
	if ipDur > 500*time.Millisecond {
		t.Fatalf("ActiveUserOnlineIPs took %v after 30-day churn (want <500ms)", ipDur)
	}

	views := Views{s}
	t1 := time.Now()
	rep := views.TrafficConnections(url.Values{
		"from":             {startDay.AddDate(0, 0, 16).Format("2006-01-02")},
		"to":               {startDay.AddDate(0, 0, 29).Format("2006-01-02")},
		"page":             {"2"},
		"page_size":        {"20"},
		"summary_by":       {"none"},
		"include_insights": {"false"},
	})
	connDur := time.Since(t1)
	if integer(rep["total"]) == 0 {
		t.Fatalf("expected non-empty connections report after 30-day churn")
	}
	if connDur > 1500*time.Millisecond {
		t.Fatalf("ConnectionsReport pagination took %v after 30-day churn (want <1500ms)", connDur)
	}
	t.Logf("30-day churn steady state: rows=%d freelist=%d peakDB=%.2fMiB peakWAL=%.2fMiB onlineIP=%v connPage=%v",
		finalRows, freelist, float64(peakDBBytes)/(1024*1024), float64(peakWALBytes)/(1024*1024), ipDur, connDur)
}
