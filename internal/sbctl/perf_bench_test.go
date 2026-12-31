package sbctl

import (
	"compress/gzip"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func benchControl(b *testing.B) *Control {
	b.Helper()
	dir := b.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.KeyFile = filepath.Join(dir, "key")
	s.PublicDir = filepath.Join(dir, "publication", "subscriptions")
	s.TrafficSnapshot = filepath.Join(dir, "traffic.json")
	s.TrafficDB = filepath.Join(dir, "traffic.db")
	s.WebDir = filepath.Join(dir, "web")
	s.InventoryFile = filepath.Join(dir, "inventory.json")
	s.PublicBaseURL = "https://sub.test"
	s.AllowedOrigins = []string{"https://admin.test"}
	b.Cleanup(func() {
		invalidatePooledDB(s.ControlDB)
		invalidatePooledDB(s.TrafficDB)
	})
	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	CreateAdmin(s, "admin", "管理员", "ChangeMeNow!2026")
	return c
}

func BenchmarkAuthenticate(b *testing.B) {
	c := benchControl(b)
	tok, _ := Login(c.Settings, "admin", "ChangeMeNow!2026", "127.0.0.1")
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		_ = Authenticate(c.Settings, tok)
	}
}

func BenchmarkPublicStoreReadWithMeta(b *testing.B) {
	p := PublicStore{Root: b.TempDir()}
	tok := token(48)
	key := hash([]byte(tok))
	payload := strings.Repeat("  - { name: hk-01-anytls, type: anytls, server: hk01.example.invalid, port: 443, password: demo }\n", 800)
	p.Publish(key, 1, map[string]string{
		"surge.conf":  payload,
		"mihomo.yaml": "proxies:\n" + payload,
	}, M{"userinfo": "upload=100; download=200; total=1000"})
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		data, _ := p.ReadWithMeta(tok, "mihomo.yaml")
		if len(data) == 0 {
			b.Fatal("empty")
		}
	}
}

func BenchmarkStaticAssetServing(b *testing.B) {
	c := benchControl(b)
	assetsDir := filepath.Join(c.Settings.WebDir, "assets")
	if err := os.MkdirAll(assetsDir, 0755); err != nil {
		b.Fatal(err)
	}
	js := strings.Repeat("export function panelWidget(x){return x.map(i=>i.name+':'+i.bytes).join(',')};\n", 3000)
	if err := os.WriteFile(filepath.Join(assetsDir, "vendor-bench-Ab12Cd34.js"), []byte(js), 0644); err != nil {
		b.Fatal(err)
	}
	h := API(c)
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/assets/vendor-bench-Ab12Cd34.js", nil)
		req.Header.Set("Accept-Encoding", "gzip")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			b.Fatalf("status=%d", w.Code)
		}
	}
}

func BenchmarkConnectionReportScanMultiDim(b *testing.B) {
	dir := b.TempDir()
	dbPath := filepath.Join(dir, "traffic.db")
	tr := Traffic{Path: dbPath, Export: filepath.Join(dir, "telemetry.json")}
	tr.Initialize()
	base := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	transaction(dbPath, true, func(d *DB) {
		for i := 0; i < 10000; i++ {
			ts := base.Add(time.Duration(i*5) * time.Second)
			d.Exec(`INSERT INTO connections(node_id,connection_id,user_id,inbound_id,inbound_tag,inbound_type,network,domain,destination,destination_ip,destination_port,requested_destination,domain_source,source,source_ip,outbound,outbound_type,chain_json,rule,upload,download,started_at,closed_at,observed_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				fmt.Sprintf("node_%02d", i%10),
				fmt.Sprintf("conn_%06d", i),
				fmt.Sprintf("usr_%03d", i%50),
				"inb_1",
				"anytls-in",
				"anytls",
				"tcp",
				fmt.Sprintf("svc-%03d.example.test", i%200),
				fmt.Sprintf("198.51.100.%d:443", (i%200)+1),
				fmt.Sprintf("198.51.100.%d", (i%200)+1),
				443+(i%5),
				"",
				"sniff",
				fmt.Sprintf("203.0.113.%d:50000", (i%100)+1),
				fmt.Sprintf("203.0.113.%d", (i%100)+1),
				"direct",
				"direct",
				`["direct"]`,
				"final",
				int64(1024*(i%100+1)),
				int64(4096*(i%200+1)),
				connectionTime(ts),
				connectionTime(ts.Add(2*time.Second)),
				connectionTime(ts.Add(2*time.Second)),
			)
		}
	})
	q := parseConnectionQuery(url.Values{
		"from":       {"2026-11-20"},
		"to":         {"2026-11-21"},
		"summary_by": {"domains,destinations,outbounds,rules,destination_ports,ip_versions"},
		"trend_by":   {"hour"},
	})
	dims := []string{"", "hour", "domains", "destinations", "outbounds", "rules", "destination_ports", "ip_versions"}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		transaction(dbPath, false, func(d *DB) {
			res := q.scanRangeMultiDim(d, dims, base, base.Add(24*time.Hour))
			if len(res["domains"]) == 0 {
				b.Fatal("empty domains")
			}
		})
	}
}

func BenchmarkOverview(b *testing.B) {
	c := benchControl(b)
	telemetryNodes := M{}
	inbounds := make([]M, 0, 12)
	for j := 0; j < 12; j++ {
		inbounds = append(inbounds, M{
			"inbound_id":     fmt.Sprintf("inb_%d", j),
			"tag":            fmt.Sprintf("inb-%d", j),
			"protocol":       "vless",
			"port":           10000 + j,
			"upload_bytes":   "104857600",
			"download_bytes": "524288000",
			"started_at":     now(),
			"active":         true,
		})
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for i := 0; i < 40; i++ {
			id := fmt.Sprintf("node_%02d", i)
			region := []string{"hk", "jp", "sg", "us"}[i%4]
			host := fmt.Sprintf("node-%02d.example.invalid", i)
			eps := make([]Endpoint, 0, 4)
			for j := 0; j < 4; j++ {
				eps = append(eps, Endpoint{Tag: fmt.Sprintf("inb-%d", j), Protocol: "anytls", Port: 20000 + j, Server: host, SNI: host})
			}
			eps = normalizeEndpoints(eps)
			d.Exec(`INSERT OR IGNORE INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,1)`, id, "Node "+id, region, strings.ToUpper(region), fmt.Sprintf("100.64.0.%d", i+10), host, `{"address":"100.64.0.10","version":"1.14.0"}`, string(canonical(eps)), "hash", "digest", 1, 1, now())
			d.Exec(`INSERT OR REPLACE INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,'online')`, id, hash([]byte("tok-"+id)), "pk", "1.14.0", "{}", now())
			d.Exec(`INSERT OR REPLACE INTO node_billing(node_id,quota_bytes,reset_day,accounting_mode,warn_percent,source,cycle_timezone,auto_drain_percent,auto_drained,monthly_cost,currency,billing_cycle,renew_at,auto_renew,renew_remind_days,updated_at) VALUES (?,1099511627776,1,'both',80,'inbounds','Asia/Singapore',0,0,10,'USD','monthly','',0,7,?)`, id, now())
			putMeta(d, "endpoint-probe:"+id, string(canonical(M{"node_id": id, "checked_at": now(), "status": "ok", "entries": []M{}})))
			telemetryNodes[id] = M{
				"snapshot": M{
					"ledger_id":      "ledger_" + id,
					"started_at":     now(),
					"sampled_at":     now(),
					"total_inbounds": 12,
					"inbounds":       inbounds,
					"outbounds":      []M{{"tag": "direct", "upload_bytes": "1000", "download_bytes": "2000", "active": true}},
					"local_users":    []M{{"name": "u1", "upload_bytes": "100", "download_bytes": "200", "active": true}},
					"data_quality":   M{"integrity_state": "ok", "gap_count": 0, "has_historical_gap": false},
				},
				"synced_at": now(),
			}
		}
	})
	atomicWrite(c.Settings.TrafficSnapshot, canonical(M{"schema_version": 1, "nodes": telemetryNodes}), 0644)
	v := Views{c.Settings}
	_ = v.Telemetry()
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		ov := v.Overview()
		if integer(ov["node_count"]) < 40 {
			b.Fatalf("unexpected node_count=%v", ov["node_count"])
		}
	}
}

func BenchmarkWriteExport(b *testing.B) {
	dir := b.TempDir()
	tr := Traffic{Path: filepath.Join(dir, "traffic.db"), Export: filepath.Join(dir, "telemetry.json")}
	tr.Initialize()
	ts := now()
	inbounds := make([]LedgerInbound, 0, 10)
	for j := 0; j < 10; j++ {
		inbounds = append(inbounds, LedgerInbound{InboundID: fmt.Sprintf("inb_%d", j), Tag: fmt.Sprintf("tag-%d", j), Protocol: "vless", Port: 10000 + j, Upload: "100000", Download: "200000", StartedAt: ts, Active: true})
	}
	managed := make([]LedgerLocalUser, 0, 100)
	for j := 0; j < 100; j++ {
		managed = append(managed, LedgerLocalUser{Name: fmt.Sprintf("usr_%06d", j), Upload: "50000", Download: "150000", StartedAt: ts, Active: true})
	}
	transaction(tr.Path, true, func(d *DB) {
		for i := 0; i < 30; i++ {
			nid := fmt.Sprintf("node_%02d", i)
			snap := Snapshot{
				SchemaVersion: 1,
				NodeID:        nid,
				LedgerID:      "ledger_" + nid,
				Seq:           10,
				StartedAt:     ts,
				SampledAt:     &ts,
				TotalInbounds: len(inbounds),
				Inbounds:      inbounds,
				Outbounds:     []LedgerOutbound{{Tag: "direct", Upload: "100", Download: "200", StartedAt: ts, Active: true}},
				ManagedUsers:  managed,
				Quality:       DataQuality{Integrity: "ok"},
			}
			doc := string(canonical(snap))
			d.Exec("INSERT INTO snapshots(node_id,ledger_id,seq,checksum,document,synced_at) VALUES (?,?,?,?,?,?)", nid, snap.LedgerID, snap.Seq, hash([]byte(doc)), doc, ts)
			d.Exec("INSERT INTO observations(node_id,error_code,checked_at) VALUES (?,NULL,?)", nid, ts)
			d.Exec("INSERT INTO history_nodes(node_id,started_at) VALUES (?,?)", nid, ts)
		}
	})
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		tr.WriteExport()
	}
}

func BenchmarkIngestConnectionsBatch(b *testing.B) {
	dir := b.TempDir()
	tr := Traffic{Path: filepath.Join(dir, "traffic.db"), Export: filepath.Join(dir, "telemetry.json")}
	tr.Initialize()
	base := time.Now().UTC().Add(-time.Hour)
	conns := make([]TrafficConnection, 0, 200)
	for i := 0; i < 200; i++ {
		st := base.Add(time.Duration(i) * time.Second)
		cl := st.Add(2 * time.Second)
		conns = append(conns, TrafficConnection{
			ID:           fmt.Sprintf("c_%06d", i),
			User:         fmt.Sprintf("usr_%04d", i%40),
			InboundID:    "inb_1",
			Inbound:      "anytls-in",
			InboundType:  "anytls",
			Network:      "tcp",
			Domain:       fmt.Sprintf("host-%d.example.test", i%50),
			Destination:  "198.51.100.10:443",
			Source:       "203.0.113.10:50000",
			Outbound:     "direct",
			OutboundType: "direct",
			Chain:        []string{"direct"},
			Rule:         "final",
			Upload:       "10240",
			Download:     "40960",
			StartedAt:    connectionTime(st),
			ClosedAt:     connectionTime(cl),
		})
	}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		prefix := fmt.Sprintf("r%d_", i)
		batch := make([]TrafficConnection, len(conns))
		for j := range conns {
			batch[j] = conns[j]
			batch[j].ID = prefix + conns[j].ID
		}
		transaction(tr.Path, true, func(d *DB) {
			storeTrafficConnections(d, "node_01", batch)
		})
	}
}

func BenchmarkRecordManagedTraffic(b *testing.B) {
	dir := b.TempDir()
	tr := Traffic{Path: filepath.Join(dir, "traffic.db"), Export: filepath.Join(dir, "telemetry.json")}
	tr.Initialize()
	t0 := time.Now().UTC().Add(-2 * time.Minute)
	t1 := t0.Add(time.Minute)
	s0Str := t0.Format(time.RFC3339Nano)
	s1Str := t1.Format(time.RFC3339Nano)
	prevUsers := make([]LedgerLocalUser, 0, 200)
	nextUsers := make([]LedgerLocalUser, 0, 200)
	for i := 0; i < 200; i++ {
		uid := fmt.Sprintf("usr_%06d", i)
		prevUsers = append(prevUsers, LedgerLocalUser{Name: uid, Upload: "1000", Download: "2000", StartedAt: s0Str, Active: true})
		nextUsers = append(nextUsers, LedgerLocalUser{Name: uid, Upload: "5000", Download: "12000", StartedAt: s0Str, Active: true})
	}
	prevSnap := Snapshot{SchemaVersion: 1, NodeID: "node_01", LedgerID: "ledger_01", Seq: 1, StartedAt: s0Str, SampledAt: &s0Str, ManagedUsers: prevUsers, Quality: DataQuality{Integrity: "ok"}}
	nextSnap := Snapshot{SchemaVersion: 1, NodeID: "node_01", LedgerID: "ledger_01", Seq: 2, StartedAt: s0Str, SampledAt: &s1Str, ManagedUsers: nextUsers, Quality: DataQuality{Integrity: "ok"}}
	prevRow := M{"ledger_id": "ledger_01", "seq": int64(1)}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		transaction(tr.Path, true, func(d *DB) {
			recordManagedTraffic(d, "node_01", prevRow, &prevSnap, nextSnap)
		})
	}
}

func BenchmarkPaginateUsers(b *testing.B) {
	rows := make([]M, 0, 2000)
	expSoon := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	expOld := time.Now().UTC().Add(-24 * time.Hour).Format(time.RFC3339)
	for i := 0; i < 2000; i++ {
		exp := ""
		if i%3 == 0 {
			exp = expSoon
		} else if i%7 == 0 {
			exp = expOld
		}
		rows = append(rows, M{
			"id":                 fmt.Sprintf("usr_%06d", i),
			"display_name":       fmt.Sprintf("用户 %04d", i),
			"note":               "bench",
			"status":             "active",
			"archived":           false,
			"expires_at":         exp,
			"quota_state":        "normal",
			"quota_limit_bytes":  "107374182400",
			"quota_used_bytes":   fmt.Sprintf("%d", i*1048576),
			"max_online_ips":     int64(3),
			"online_ip_count":    int64(i % 4),
			"subscription_state": "published",
			"group_ids":          []string{"grp_hk"},
			"created_at":         "2026-11-01T00:00:00Z",
		})
	}
	f := Filters{Archived: "false", Sort: "bytes", Page: 1, PageSize: 20}
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		page := PaginateUsers(rows, f)
		if integer(page["total"]) != 2000 {
			b.Fatalf("unexpected total=%v", page["total"])
		}
	}
}

func BenchmarkStaticAsset304(b *testing.B) {
	c := benchControl(b)
	assetsDir := filepath.Join(c.Settings.WebDir, "assets")
	if err := os.MkdirAll(assetsDir, 0755); err != nil {
		b.Fatal(err)
	}
	js := strings.Repeat("export const v=1;\n", 2000)
	if err := os.WriteFile(filepath.Join(assetsDir, "chunk-etag-Ab12Cd34.js"), []byte(js), 0644); err != nil {
		b.Fatal(err)
	}
	h := API(c)
	w0 := httptest.NewRecorder()
	h.ServeHTTP(w0, httptest.NewRequest(http.MethodGet, "/assets/chunk-etag-Ab12Cd34.js", nil))
	etag := w0.Header().Get("ETag")
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		req := httptest.NewRequest(http.MethodGet, "/assets/chunk-etag-Ab12Cd34.js", nil)
		req.Header.Set("If-None-Match", etag)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != http.StatusNotModified {
			b.Fatalf("status=%d", w.Code)
		}
	}
}

func TestPerfCacheInvalidationAndOverflow(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "ChangeMeNow!2026")
	tok1, _ := Login(c.Settings, "admin", "ChangeMeNow!2026", "127.0.0.1")
	tok2, _ := Login(c.Settings, "admin", "ChangeMeNow!2026", "127.0.0.1")

	// Warm session cache for both tokens
	if got := Authenticate(c.Settings, tok1); str(got["admin_id"]) == "" {
		t.Fatal("expected valid tok1")
	}
	if got := Authenticate(c.Settings, tok2); str(got["admin_id"]) == "" {
		t.Fatal("expected valid tok2")
	}
	// Logout immediately invalidates tok1 despite warm cache
	Logout(c.Settings, tok1)
	expectFault(t, "UNAUTHENTICATED", func() { Authenticate(c.Settings, tok1) })
	// tok2 still works until revoked
	if got := Authenticate(c.Settings, tok2); str(got["admin_id"]) == "" {
		t.Fatal("expected valid tok2")
	}
	// ResetAdminPassword immediately invalidates tok2
	ResetAdminPassword(c.Settings, "admin", "NextStrongPass!2026")
	expectFault(t, "UNAUTHENTICATED", func() { Authenticate(c.Settings, tok2) })

	// Static asset pre-compression + ETag 304 + gunzip integrity
	c.Settings.WebDir = t.TempDir()
	assetsDir := filepath.Join(c.Settings.WebDir, "assets")
	if err := os.MkdirAll(assetsDir, 0755); err != nil {
		t.Fatal(err)
	}
	rawJS := strings.Repeat("console.log('sbctl-asset-check');\n", 50)
	if err := os.WriteFile(filepath.Join(assetsDir, "app-Test1234.js"), []byte(rawJS), 0644); err != nil {
		t.Fatal(err)
	}
	h := API(c)
	req := httptest.NewRequest(http.MethodGet, "/assets/app-Test1234.js", nil)
	req.Header.Set("Accept-Encoding", "gzip")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	if w.Code != http.StatusOK || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("ETag") == "" {
		t.Fatalf("unexpected static response: code=%d enc=%q etag=%q", w.Code, w.Header().Get("Content-Encoding"), w.Header().Get("ETag"))
	}
	gr, err := gzip.NewReader(w.Body)
	if err != nil {
		t.Fatal(err)
	}
	unzipped, err := io.ReadAll(gr)
	_ = gr.Close()
	if err != nil || string(unzipped) != rawJS {
		t.Fatalf("gzip roundtrip mismatch: err=%v len=%d", err, len(unzipped))
	}
	req304 := httptest.NewRequest(http.MethodGet, "/assets/app-Test1234.js", nil)
	req304.Header.Set("If-None-Match", w.Header().Get("ETag"))
	w304 := httptest.NewRecorder()
	h.ServeHTTP(w304, req304)
	if w304.Code != http.StatusNotModified {
		t.Fatalf("expected 304, got %d", w304.Code)
	}

	// Verify fastConnGroup uint64 overflow promotes cleanly to big.Int
	var fg fastConnGroup
	fg.name = "overflow.test"
	fg.add(math.MaxInt64, math.MaxInt64)
	fg.add(math.MaxInt64, math.MaxInt64)
	fg.add(math.MaxInt64, math.MaxInt64)
	cg := fg.toConnectionGroup()
	if cg.count != 3 || cg.up.String() != "27670116110564327421" || cg.total.String() != "55340232221128654842" {
		t.Fatalf("unexpected overflow sum: count=%d up=%s total=%s", cg.count, cg.up.String(), cg.total.String())
	}
}
