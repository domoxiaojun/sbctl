package sbctl

import (
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func explainPlanLines(d *DB, sqlStmt string, args ...any) []string {
	rows := d.Rows("EXPLAIN QUERY PLAN "+sqlStmt, args...)
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, str(r["detail"]))
	}
	return out
}

func TestTrafficQueryPlansAndUserTrafficDetailSinglePass(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(dir) })
	trafficDB := filepath.Join(dir, "traffic.db")
	controlDB := filepath.Join(dir, "control.db")
	initialize(controlDB, "control")
	Traffic{Path: trafficDB}.initialize(true)

	baseTime := time.Date(2026, 6, 15, 10, 0, 0, 0, time.UTC)
	transaction(controlDB, true, func(d *DB) {
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES('usr_perf01','性能测试用户','','active',1,?)", now())
		d.Exec("INSERT INTO subscriptions(user_id,token_hash,token_ciphertext,state,generation,publish_revision) VALUES('usr_perf01','h1','c1','published',1,1)")
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,enabled,revision,applied_revision,created_at) VALUES('node_hk','香港节点','hk','香港','198.51.100.1','hk.test','{}','[]','th','id',1,1,1,?)", now())
	})

	transaction(trafficDB, true, func(d *DB) {
		for i := 0; i < 600; i++ {
			uid := fmt.Sprintf("usr_perf%02d", (i%10)+1)
			nid := "node_hk"
			if (i/10)%2 == 1 {
				nid = "node_sg"
			}
			started := baseTime.Add(time.Duration(i) * time.Minute).Format(time.RFC3339Nano)
			closed := baseTime.Add(time.Duration(i)*time.Minute + 30*time.Second).Format(time.RFC3339Nano)
			if i >= 590 {
				closed = ""
			}
			obs := time.Now().UTC().Format(time.RFC3339Nano)
			d.Exec(
				"INSERT INTO connections(node_id,connection_id,user_id,inbound_id,inbound_tag,inbound_type,network,domain,destination,source,outbound,source_ip,destination_ip,destination_port,requested_destination,domain_source,outbound_type,chain_json,rule,upload,download,started_at,closed_at,observed_at) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
				nid, fmt.Sprintf("conn_%04d", i), uid, "inb_1", "anytls-in", "anytls", "tcp",
				fmt.Sprintf("site%d.example.com", (i/10)%5), "1.1.1.1:443", "203.0.113.9:50000", "direct",
				fmt.Sprintf("203.0.113.%d", (i%4)+1), "1.1.1.1", 443, "", "", "direct", "[]", "final",
				int64(1000+i), int64(5000+i), started, closed, obs,
			)
		}
		for i := 0; i < 200; i++ {
			uid := fmt.Sprintf("usr_perf%02d", (i%20)+1)
			day := fmt.Sprintf("2026-06-%02d", (i%25)+1)
			nid := "node_hk"
			if (i/20)%2 == 1 {
				nid = "node_sg"
			}
			d.Exec("INSERT OR REPLACE INTO managed_usage_spans(day_from,day_to,node_id,user_id,upload,download) VALUES(?,?,?,?,?,?)",
				day, day, nid, uid, "100", "200")
		}
		d.Exec("INSERT OR REPLACE INTO managed_usage_spans(day_from,day_to,node_id,user_id,upload,download) VALUES('2026-06-15','2026-06-15','node_hk','usr_perf01','100','200')")
		d.Exec("INSERT OR REPLACE INTO managed_usage_spans(day_from,day_to,node_id,user_id,upload,download) VALUES('2026-06-15','2026-06-15','node_sg','usr_perf01','100','200')")
		d.Exec("ANALYZE")
	})

	readTrafficDB(trafficDB, func(d *DB) {
		p1 := strings.Join(explainPlanLines(d,
			"SELECT user_id, source_ip, source FROM connections WHERE closed_at='' AND user_id<>'' AND user_id=? AND observed_at>=?",
			"usr_perf01", "2026-06-15T00:00:00Z"), " | ")
		if !strings.Contains(p1, "traffic_connections_active_user") {
			t.Fatalf("expected ActiveUserOnlineIPsFor(single) to use traffic_connections_active_user, got: %s", p1)
		}

		p2 := strings.Join(explainPlanLines(d,
			"SELECT node_id,inbound_type,domain,destination_ip,destination_port,source_ip,upload,download,started_at,closed_at FROM connections WHERE user_id<>'' AND user_id=? AND started_at>=? AND started_at<?",
			"usr_perf01", "2026-06-15T00:00:00Z", "2026-06-16T23:59:59Z"), " | ")
		if !strings.Contains(p2, "traffic_connections_user_time") {
			t.Fatalf("expected UserTrafficDetail single-pass to use traffic_connections_user_time, got: %s", p2)
		}

		p3 := strings.Join(explainPlanLines(d,
			"SELECT * FROM connections WHERE user_id<>'' AND user_id=? AND node_id=? AND started_at>=? AND started_at<? ORDER BY started_at DESC LIMIT 20",
			"usr_perf01", "node_hk", "2026-06-15T00:00:00Z", "2026-06-16T23:59:59Z"), " | ")
		if !strings.Contains(p3, "traffic_connections_user_node_time") {
			t.Fatalf("expected user+node query to use traffic_connections_user_node_time, got: %s", p3)
		}

		p4 := strings.Join(explainPlanLines(d,
			"SELECT day_from,day_to,upload,download FROM managed_usage_spans WHERE user_id=? AND day_to>=? AND day_from<=?",
			"usr_perf01", "2026-06-01", "2026-06-30"), " | ")
		if !strings.Contains(p4, "managed_usage_spans_user") {
			t.Fatalf("expected managed_usage_spans lookup to use managed_usage_spans_user, got: %s", p4)
		}
	})

	// Verify ActiveUserOnlineIPsFor single-user vs fleet-wide consistency.
	s := Settings{ControlDB: controlDB, TrafficDB: trafficDB}
	allOnline := ActiveUserOnlineIPsFor(s, "")
	oneOnline := ActiveUserOnlineIPsFor(s, "usr_perf01")
	if len(oneOnline["usr_perf01"]) == 0 || len(oneOnline["usr_perf01"]) != len(allOnline["usr_perf01"]) {
		t.Fatalf("ActiveUserOnlineIPsFor mismatch: single=%v all=%v", oneOnline, allOnline["usr_perf01"])
	}

	// Verify UserTrafficDetail single-pass output accuracy.
	v := Views{Settings: s}
	q := url.Values{
		"from": {"2026-06-15"},
		"to":   {"2026-06-16"},
	}
	detail := v.UserTrafficDetail("usr_perf01", q)
	summary := mapping(detail["summary"])
	if integer(summary["connection_count"]) != 60 {
		t.Fatalf("expected 60 connections for usr_perf01, got %v (summary=%#v)", summary["connection_count"], summary)
	}
	if len(array(detail["nodes"])) != 2 || len(array(detail["domains"])) == 0 || len(array(detail["recent_connections"])) != 20 {
		t.Fatalf("unexpected UserTrafficDetail breakdown: nodes=%d domains=%d recent=%d",
			len(array(detail["nodes"])), len(array(detail["domains"])), len(array(detail["recent_connections"])))
	}
}

func TestSummaryListEndpointsContractAndIsolation(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	// Intentionally point TrafficDB & TrafficSnapshot to nonexistent paths to prove
	// view=summary has zero dependency on traffic.db or traffic.json.
	c.Settings.TrafficDB = filepath.Join(t.TempDir(), "missing-traffic.db")
	c.Settings.TrafficSnapshot = filepath.Join(t.TempDir(), "missing-traffic.json")
	markTestEndpointsVerified(c)

	var grpID string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		grpID = str(d.Value("SELECT id FROM groups LIMIT 1"))
	})
	_ = c.CreateUser("admin", "summary-test-user-01", CreateUser{DisplayName: "摘要用户", GroupIDs: []string{grpID}}, nil)

	adminHandler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, adminHandler)

	// 1. view=summary with page_size=200 succeeds and validates against OpenAPI schema.
	nodesRes := callAPI(http.MethodGet, "/api/v1/nodes?view=summary&page=1&page_size=200", nil, "")
	if nodesRes.Code != 200 {
		t.Fatalf("expected 200 for nodes summary, got %d: %s", nodesRes.Code, nodesRes.Body.String())
	}
	nodesObj := validateOpenAPI("/api/v1/nodes", "get", nodesRes)
	if len(array(nodesObj["items"])) == 0 {
		t.Fatalf("expected nodes in summary response: %#v", nodesObj)
	}
	firstNode := mapping(array(nodesObj["items"])[0])
	if len(array(firstNode["managed_endpoints"])) == 0 {
		t.Fatalf("expected managed_endpoints populated in nodes summary: %#v", firstNode)
	}

	usersRes := callAPI(http.MethodGet, "/api/v1/users?view=summary&archived=false&page=1&page_size=200", nil, "")
	if usersRes.Code != 200 {
		t.Fatalf("expected 200 for users summary, got %d: %s", usersRes.Code, usersRes.Body.String())
	}
	usersObj := validateOpenAPI("/api/v1/users", "get", usersRes)
	if len(array(usersObj["items"])) == 0 {
		t.Fatalf("expected users in summary response: %#v", usersObj)
	}

	// 2. Full mode still enforces page_size <= 50; summary mode enforces <= 500; alerts rejects view=summary.
	if rec := callAPI(http.MethodGet, "/api/v1/users?page=1&page_size=200", nil, ""); rec.Code != 422 {
		t.Fatalf("expected 422 when page_size=200 without view=summary, got %d", rec.Code)
	}
	if rec := callAPI(http.MethodGet, "/api/v1/nodes?view=summary&page=1&page_size=501", nil, ""); rec.Code != 422 {
		t.Fatalf("expected 422 when summary page_size=501, got %d", rec.Code)
	}
	if rec := callAPI(http.MethodGet, "/api/v1/alerts?view=summary", nil, ""); rec.Code != 422 {
		t.Fatalf("expected 422 when view=summary passed to alerts, got %d", rec.Code)
	}
}
