package sbctl

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestSourceAttributionMigratesAndCombinesNormalizedPeers(t *testing.T) {
	t.Parallel()
	tr := Traffic{Path: filepath.Join(t.TempDir(), "traffic.db")}
	tr.Initialize()
	recent := time.Now().Add(-time.Minute)
	insert := func(node, id, source, tag string, up int) {
		transaction(tr.Path, true, func(d *DB) {
			storeTrafficConnections(d, node, []TrafficConnection{{ID: id, StartedAt: connectionTime(recent), Source: source, Destination: "198.51.100.3:443", Inbound: tag, InboundType: "vless", Upload: strconv.Itoa(up), Download: "7"}})
		})
	}
	insert("node_hk", "a", "[::ffff:192.0.2.8]:9941", "vless-9443", 10)
	insert("node_hk", "b", "192.0.2.8:9942", "vless-9443", 20)
	insert("node_hk", "b", "192.0.2.8:9942", "vless-9443", 18)
	insert("node_hk", "c", "[2001:db8::1]:441", "vless-9443", 9)
	insert("node_hk", "d", "unresolved.local:443", "vless-9443", 4)
	insert("node_us", "e", "192.0.2.8:9922", "vless-9443", 200)
	insert("node_hk", "f", "192.0.2.8:9933", "other", 400)
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("DROP TRIGGER connection_revision_update")
		d.Exec("DROP INDEX traffic_connections_source_ip_time")
		d.Exec("ALTER TABLE connections DROP COLUMN source_ip")
	})
	tr.Initialize()
	tr.Initialize()
	view := Views{Settings{TrafficDB: tr.Path}}
	q := url.Values{"node": {"node_hk"}, "inbound": {"vless-9443"}, "match": {"exact"}, "summary_by": {"source_ips"}}
	out := view.TrafficConnections(q)
	rows := array(mapping(out["summary"])["source_ips"])
	if len(rows) != 2 || mapping(rows[0])["name"] != "192.0.2.8" || mapping(rows[0])["upload_bytes"] != "30" || integer(mapping(rows[0])["connections"]) != 2 || mapping(rows[1])["name"] != "2001:db8::1" {
		t.Fatalf("bad normalization, cross-filter, replay, or migration: %#v", out)
	}
	if unknown := mapping(out["source_ip_unattributed"]); integer(unknown["connections"]) != 1 || unknown["upload_bytes"] != "4" || unknown["download_bytes"] != "7" {
		t.Fatal(unknown)
	}
	q.Set("source_ip", "::ffff:c000:208")
	out = view.TrafficConnections(q)
	if integer(out["total"]) != 2 || out["download_bytes"] != "14" || mapping(array(out["items"])[0])["source_ip"] != "192.0.2.8" {
		t.Fatal(out)
	}
	q.Set("source_ip", "192.0.2.8:100")
	expectFault(t, "INVALID_REQUEST", func() { view.TrafficConnections(q) })
}

func TestManagedTrafficPrivateDateLedgerAndCumulative(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	dates := time.Now().In(trafficZone).AddDate(0, 0, -2)
	end := time.Date(dates.Year(), dates.Month(), dates.Day(), 23, 58, 0, 0, trafficZone)
	snap := func(seq int64, ts time.Time, total int, name string) Snapshot {
		s := historySnapshot(seq, ts.UTC().Format(time.RFC3339), "10", "20")
		s.Inbounds[0].StartedAt = end.Add(-time.Hour).UTC().Format(time.RFC3339)
		s.LocalUsers[0].StartedAt = s.Inbounds[0].StartedAt
		s.StartedAt = s.Inbounds[0].StartedAt
		s.ManagedUsers = []LedgerLocalUser{{Name: name, Upload: strconv.Itoa(total), Download: strconv.Itoa(total * 2), StartedAt: s.StartedAt, Active: true}}
		s.Seal()
		return s
	}
	first := snap(1, end, 500, "usr_sample")
	second := snap(2, end.Add(time.Minute), 515, "usr_sample")
	cross := snap(3, end.Add(3*time.Minute), 700, "usr_sample")
	after := snap(4, end.Add(4*time.Minute), 730, "usr_sample")
	for _, s := range []Snapshot{first, second, second, cross, after} {
		tr.Ingest("node_hk", s)
	}
	view := Views{c.Settings}
	rows := func(q url.Values) (M, M) {
		report := view.ManagedUserTraffic(q)
		data := array(report["rows"])
		if len(data) != 1 {
			t.Fatalf("wanted one authorized user, got %v", report)
		}
		return report, mapping(data[0])
	}
	a, r := rows(url.Values{"node": {"node_hk"}, "from": {end.Format(time.DateOnly)}, "to": {end.Format(time.DateOnly)}})
	if a["scope"] != "period" || a["attribution_incomplete"] != true || r["upload_bytes"] != "15" || r["download_bytes"] != "30" {
		t.Fatal(a)
	}
	next := end.AddDate(0, 0, 1).Format(time.DateOnly)
	a, r = rows(url.Values{"node": {"node_hk"}, "from": {next}, "to": {next}})
	if r["upload_bytes"] != "30" || r["download_bytes"] != "60" || a["attribution_incomplete"] != true {
		t.Fatal(a)
	}
	a, r = rows(url.Values{"node": {"node_hk"}, "from": {end.Format(time.DateOnly)}, "to": {next}, "breakdown": {"1"}, "user": {"usr_sample"}})
	detail := mapping(a["breakdown"])
	if len(detail["links"].([]M)) != 1 || detail["links"].([]M)[0]["upload_bytes"] != "230" || detail["unassigned_upload_bytes"] != "185" || len(detail["daily"].([]M)) != 2 || detail["daily"].([]M)[0]["upload_bytes"] != "15" {
		t.Fatal(detail)
	}
	other := view.ManagedUserTraffic(url.Values{"user": {"usr_other"}, "breakdown": {"1"}})
	if len(mapping(other["breakdown"])["links"].([]M)) != 0 {
		t.Fatal(other)
	}
	if r["upload_bytes"] != "230" || r["download_bytes"] != "460" {
		t.Fatal("a fully selected cross-day interval must be counted exactly once", a)
	}
	a, r = rows(url.Values{"node": {"node_hk"}})
	if a["scope"] != "cumulative" || r["upload_bytes"] != "730" || r["download_bytes"] != "1460" {
		t.Fatal(a)
	}
	missing := view.ManagedUserTraffic(url.Values{"node": {"node_other"}, "from": {next}, "to": {next}})
	if missing["attribution_incomplete"] != true || len(array(missing["rows"])) != 0 {
		t.Fatal(missing)
	}
	exportedDay := string(read(historyPath(tr.Export, "node_hk", end.Format(time.DateOnly))))
	if strings.Contains(exportedDay, "usr_sample") || strings.Contains(exportedDay, "managed_usage_days") {
		t.Fatalf("private dated user usage leaks into history export: %s", exportedDay)
	}
	if strings.Contains(string(read(tr.Export)), "managed_usage_days") {
		t.Fatal("private dated user projection was appended to the existing runtime snapshot export")
	}
}

func TestManagedTrafficEndpointRequiresAdminAndCannotBeCached(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	h := AdminOnlyAPI(c)
	req := func(method, url string, data []byte, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, url, bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:1000"
		if method == "POST" {
			r.Header.Set("Origin", c.Settings.AllowedOrigins[0])
			r.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	for _, url := range []string{"/api/v1/traffic/managed-users", "/api/v1/traffic/connections?summary_by=source_ips"} {
		if answer := req("GET", url, nil, nil); answer.Code != http.StatusUnauthorized {
			t.Fatal(url, answer.Code)
		}
	}
	login := req("POST", "/api/v1/session", []byte(`{"login_name":"admin","password":"only-a-test-password"}`), nil)
	if login.Code != http.StatusOK {
		t.Fatal(login.Code, login.Body.String())
	}
	out := req("GET", "/api/v1/traffic/managed-users", nil, login.Result().Cookies()[0])
	if out.Code != http.StatusOK || out.Header().Get("Cache-Control") != "no-store" || object(out.Body.Bytes())["scope"] != "cumulative" {
		t.Fatal(out.Code, out.Header(), out.Body.String())
	}
}
