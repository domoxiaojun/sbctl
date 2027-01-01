package sbctl

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"sbctl/contracts"
)

func dailySnapshot(nodeID string, seq int64, startedAt, sampled, upload, download string) Snapshot {
	s := Snapshot{
		SchemaVersion: 1,
		NodeID:        nodeID,
		LedgerID:      "ledger_" + nodeID,
		Seq:           seq,
		StartedAt:     startedAt,
		SampledAt:     &sampled,
		Inbounds: []LedgerInbound{{
			InboundID: "inb_" + nodeID,
			Tag:       "anytls-in",
			Protocol:  "anytls",
			Port:      443,
			Upload:    upload,
			Download:  download,
			StartedAt: startedAt,
			Active:    true,
		}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
	}
	s.Seal()
	return s
}

func TestOverviewDailyTrafficAggregatesNodesStatusAndBigInt(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	const baseStarted = "2025-12-30T00:00:00Z"

	// Add a second enabled node and a paused node to verify multi-node aggregation & completeness rules.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec(`INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled)
VALUES ('node_jp','JP Edge','jp','Tokyo','100.64.0.2','jp.example.test','{"address":"100.64.0.2","version":"1.14.0"}','[]','h','d',1,1,'2025-12-30T00:00:00Z',1)`)
		d.Exec(`INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled)
VALUES ('node_paused','SG Legacy','sg','Singapore','100.64.0.3','sg.example.test','{"address":"100.64.0.3","version":"1.14.0"}','[]','h','d',1,1,'2025-12-30T00:00:00Z',0)`)
	})

	// Day 2026-01-01 (UTC+8): 2025-12-31T16:00:00Z .. 2026-01-01T16:00:00Z
	// Day 2026-01-02 (UTC+8): 2026-01-01T16:00:00Z .. 2026-01-02T16:00:00Z
	// node_hk covers all of 2026-01-01 and 2026-01-02 (up to nowRef = 2026-01-02T03:15:00+08:00 = 2026-01-01T19:15:00Z)
	tr.Ingest("node_hk", dailySnapshot("node_hk", 1, baseStarted, "2025-12-31T16:00:00Z", "9007199254740993", "1000"))
	tr.Ingest("node_hk", dailySnapshot("node_hk", 2, baseStarted, "2026-01-01T16:00:00Z", "9007199254741093", "1500"))
	tr.Ingest("node_hk", dailySnapshot("node_hk", 3, baseStarted, "2026-01-01T19:14:00Z", "9007199254741493", "2700"))

	// node_jp covers 2026-01-02 completely (baseline at exact midnight UTC+8), missing 2026-01-01.
	tr.Ingest("node_jp", dailySnapshot("node_jp", 1, baseStarted, "2026-01-01T16:00:00Z", "50", "100"))
	tr.Ingest("node_jp", dailySnapshot("node_jp", 2, baseStarted, "2026-01-01T19:14:30Z", "250", "900"))

	// node_paused contributed traffic on 2026-01-01 before being paused; has no sample on 2026-01-02.
	tr.Ingest("node_paused", dailySnapshot("node_paused", 1, baseStarted, "2025-12-31T16:00:00Z", "10", "20"))
	tr.Ingest("node_paused", dailySnapshot("node_paused", 2, baseStarted, "2026-01-01T15:59:00Z", "40", "120"))

	nowRef := time.Date(2026, 1, 2, 3, 15, 0, 0, trafficZone)
	res := (Views{c.Settings}).overviewDailyTrafficAt(nowRef, 3)

	if str(res["timezone"]) != "Asia/Singapore" || integer(res["days"]) != 3 || integer(res["node_count"]) != 2 {
		t.Fatalf("unexpected header: %#v", res)
	}
	if str(res["from"]) != "2025-12-31" || str(res["to"]) != "2026-01-02" {
		t.Fatalf("unexpected date span: %#v", res)
	}
	items := array(res["items"])
	if len(items) != 3 {
		t.Fatalf("want 3 items, got %d", len(items))
	}

	// 2025-12-31: no samples -> unavailable with null byte fields
	d0 := mapping(items[0])
	if str(d0["date"]) != "2025-12-31" || str(d0["status"]) != "unavailable" || d0["upload_bytes"] != nil || d0["download_bytes"] != nil || d0["total_bytes"] != nil {
		t.Fatalf("missing day must stay unavailable/null: %#v", d0)
	}

	// 2026-01-01: node_hk (+100 up, +500 down) + node_paused (+30 up, +100 down); node_jp missing -> partial
	d1 := mapping(items[1])
	if str(d1["date"]) != "2026-01-01" || str(d1["upload_bytes"]) != "130" || str(d1["download_bytes"]) != "600" || str(d1["total_bytes"]) != "730" || str(d1["status"]) != "partial" {
		t.Fatalf("unexpected 2026-01-01 bucket: %#v", d1)
	}

	// 2026-01-02: node_hk (+400 up, +1200 down) + node_jp (+200 up, +800 down); all enabled nodes complete
	d2 := mapping(items[2])
	if str(d2["date"]) != "2026-01-02" || str(d2["upload_bytes"]) != "600" || str(d2["download_bytes"]) != "2000" || str(d2["total_bytes"]) != "2600" || str(d2["status"]) != "complete" {
		t.Fatalf("unexpected 2026-01-02 bucket: %#v", d2)
	}

	// Verify today mirrors the last item and totals sum across known days
	today := mapping(res["today"])
	if str(today["date"]) != "2026-01-02" || str(today["total_bytes"]) != "2600" {
		t.Fatalf("unexpected today: %#v", today)
	}
	if integer(res["known_days"]) != 2 || integer(res["complete_days"]) != 1 {
		t.Fatalf("unexpected day counters: known=%v complete=%v", res["known_days"], res["complete_days"])
	}
	if str(res["total_upload_bytes"]) != "730" || str(res["total_download_bytes"]) != "2600" || str(res["total_bytes"]) != "3330" {
		t.Fatalf("unexpected grand totals: %#v", res)
	}

	// Cross-check exact parity with TrafficReport for 2026-01-01 and 2026-01-02
	report := (Views{c.Settings}).TrafficReport(url.Values{"from": {"2026-01-01"}, "to": {"2026-01-02"}})
	trend := array(report["trend"])
	if len(trend) != 2 {
		t.Fatalf("unexpected report trend len: %d", len(trend))
	}
	for idx, overviewItem := range []M{d1, d2} {
		trItem := mapping(trend[idx])
		if str(trItem["upload_bytes"]) != str(overviewItem["upload_bytes"]) || str(trItem["download_bytes"]) != str(overviewItem["download_bytes"]) {
			t.Fatalf("day %s mismatch with TrafficReport: overview=%#v report=%#v", overviewItem["date"], overviewItem, trItem)
		}
	}
}

func TestOverviewDailyTrafficEmptyFleet(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.TrafficDB = filepath.Join(dir, "traffic.db")
	s.TrafficSnapshot = filepath.Join(dir, "traffic.json")
	initialize(s.ControlDB, "control")
	t.Cleanup(func() { invalidatePooledDB(s.ControlDB) })
	nowRef := time.Date(2026, 1, 2, 3, 15, 0, 0, trafficZone)
	res := (Views{s}).overviewDailyTrafficAt(nowRef, 7)
	if integer(res["node_count"]) != 0 || integer(res["known_days"]) != 0 || integer(res["complete_days"]) != 0 {
		t.Fatalf("unexpected empty fleet header: %#v", res)
	}
	items := array(res["items"])
	if len(items) != 7 {
		t.Fatalf("want 7 items, got %d", len(items))
	}
	for _, raw := range items {
		item := mapping(raw)
		if str(item["status"]) != "unavailable" || item["upload_bytes"] != nil || item["download_bytes"] != nil || item["total_bytes"] != nil {
			t.Fatalf("empty fleet day must be unavailable/null: %#v", item)
		}
	}
}

func TestOverviewDailyTrafficHTTPAndOpenAPIContract(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	nowUTC := time.Now().UTC()
	started := nowUTC.Add(-time.Hour).Format(time.RFC3339Nano)
	earlier := nowUTC.Add(-2 * time.Minute).Format(time.RFC3339Nano)
	latest := nowUTC.Add(-10 * time.Second).Format(time.RFC3339Nano)
	tr.Ingest("node_hk", dailySnapshot("node_hk", 1, started, earlier, "100", "200"))
	tr.Ingest("node_hk", dailySnapshot("node_hk", 2, started, latest, "1024", "4096"))

	h := API(c)
	// Unauthenticated request rejected with 401
	unauth := httptest.NewRecorder()
	h.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/v1/overview/daily-traffic", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("want 401, got %d", unauth.Code)
	}

	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", bytes.NewReader(canonical(M{"login_name": "admin", "password": "only-a-test-password"})))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://admin.test")
	loginW := httptest.NewRecorder()
	h.ServeHTTP(loginW, loginReq)
	if loginW.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginW.Code, loginW.Body.String())
	}
	cookie := loginW.Result().Cookies()[0]

	schemaDoc := object(contracts.OpenAPI)
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", schemaDoc))
	ptr := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll("/api/v1/overview/daily-traffic", "/", "~1") + "/get/responses/200/content/application~1json/schema"
	compiled, err := compiler.Compile(ptr)
	check(err)

	for _, tc := range []struct {
		query    string
		wantDays int64
	}{
		{"", 7},
		{"?days=14", 14},
		{"?days=30", 30},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/overview/daily-traffic"+tc.query, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s returned %d: %s", tc.query, rec.Code, rec.Body.String())
		}
		var raw any
		check(json.Unmarshal(rec.Body.Bytes(), &raw))
		if err := compiled.Validate(raw); err != nil {
			t.Fatalf("OpenAPI schema mismatch for %s: %v", tc.query, err)
		}
		body := object(rec.Body.Bytes())
		if integer(body["days"]) != tc.wantDays || int64(len(array(body["items"]))) != tc.wantDays {
			t.Fatalf("unexpected days for %s: %#v", tc.query, body)
		}
	}

	for _, bad := range []string{"?days=0", "?days=91", "?days=-5", "?days=abc"} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/overview/daily-traffic"+bad, nil)
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("GET %s want 422, got %d: %s", bad, rec.Code, rec.Body.String())
		}
	}
}
