package sbctl

import (
	"fmt"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Exercise the real inventory view with 20 nodes, each reporting 100 active connections.
func BenchmarkFleetNodeViews(b *testing.B) {
	dir := b.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.KeyFile = filepath.Join(dir, "key")
	s.InventoryFile = filepath.Join(dir, "inventory.json")
	s.TrafficSnapshot = filepath.Join(dir, "telemetry.json")
	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	defer invalidatePooledDB(s.ControlDB)
	for n := range 20 {
		id := fmt.Sprintf("node_%02d", n)
		c.Register(M{"id": id, "name": id, "region": "hk", "location": "test", "connection": M{"address": fmt.Sprintf("100.70.0.%d", n+1)}, "endpoints": []Endpoint{}, "template_hash": strings.Repeat("a", 64), "image_digest": "sha256:" + strings.Repeat("b", 64), "group_id": "grp_test", "group_name": "test"})
		items := make([]TrafficConnection, 100)
		for i := range items {
			items[i] = TrafficConnection{ID: fmt.Sprintf("conn_%d", i), Upload: strconv.Itoa((i*31 + n) % 50), Download: strconv.Itoa(i * 17), StartedAt: now()}
		}
		c.hub().updateLive(id, M{"sampled_at": time.Now().UTC(), "upload_bps": 1, "download_bps": 2, "active_connections": 100, "active_items": items}, 0, "", false)
	}
	view := Views{s}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if len(view.nodesFrom(M{})) != 20 {
			b.Fatal("inventory size")
		}
	}
}

// One iteration represents a 20-node push burst. The batched case includes the final
// synchronous flush, so both variants finish with the complete JSON projection on disk.
func BenchmarkFleetExportBurst(b *testing.B) {
	for _, deferred := range []bool{false, true} {
		label := "synchronous"
		if deferred {
			label = "coalesced"
		}
		b.Run(label, func(b *testing.B) {
			dir := b.TempDir()
			tr := Traffic{filepath.Join(dir, "traffic.db"), filepath.Join(dir, "traffic.json")}
			tr.Initialize()
			defer invalidatePooledDB(tr.Path)
			hub := NewAgentHub()
			base := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
			ids := make([]string, 20)
			for i := range ids {
				ids[i] = fmt.Sprintf("node_%02d", i)
			}
			b.ResetTimer()
			for round := range b.N {
				var flush func()
				if deferred {
					flush = hub.startTelemetryExport(b.Context(), tr, 2*time.Second)
				}
				for _, id := range ids {
					sample := historySnapshot(int64(round+1), base.Add(time.Duration(round)*time.Second).Format(time.RFC3339Nano), strconv.Itoa(round*67), strconv.Itoa(round*43))
					sample.NodeID = id
					sample.Seal()
					tr.ingest(id, sample, "", false)
					hub.publishTelemetry(tr)
				}
				if flush != nil {
					flush()
				}
			}
			b.StopTimer()
			if got := len(mapping(object(read(tr.Export))["nodes"])); got != len(ids) {
				b.Fatalf("export retained %d/%d nodes", got, len(ids))
			}
		})
	}
}

func BenchmarkWorkerReconcileSteadyState50Users(b *testing.B) {
	dir := b.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.KeyFile = filepath.Join(dir, "key")
	s.PublicDir = filepath.Join(dir, "publication", "subscriptions")
	s.TrafficSnapshot = filepath.Join(dir, "traffic.json")
	s.TrafficDB = filepath.Join(dir, "traffic.db")
	s.InventoryFile = filepath.Join(dir, "inventory.json")
	s.PublicBaseURL = "https://sub.test"
	s.AllowedOrigins = []string{"https://admin.test"}
	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	defer invalidatePooledDB(s.ControlDB)
	defer invalidatePooledDB(s.TrafficDB)

	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("node_b_%02d", i)
		host := fmt.Sprintf("node-b-%02d.test", i)
		c.Register(M{
			"id": id, "name": "Bench " + id, "region": "ap", "location": "AP",
			"connection":    M{"address": fmt.Sprintf("100.70.1.%d", i+1)},
			"endpoints":     []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: host, Port: 443, SNI: host}},
			"template_hash": strings.Repeat("a", 64),
			"image_digest":  "sha256:" + strings.Repeat("b", 64),
			"group_id":      "grp_bench", "group_name": "Bench",
		})
	}
	markTestEndpointsVerified(c)
	tr := Traffic{s.TrafficDB, s.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})

	for i := 0; i < 50; i++ {
		c.CreateUser("admin", fmt.Sprintf("bench-rec-u-%03d-001", i), CreateUser{
			DisplayName: fmt.Sprintf("Bench User %02d", i),
			GroupIDs:    []string{"grp_bench"},
		}, nil)
	}
	w.Step()
	w.Reconcile()

	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		w.Reconcile()
	}
}

func BenchmarkTrafficConnectionsMultiDim5000Rows(b *testing.B) {
	dir := b.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.TrafficDB = filepath.Join(dir, "traffic.db")
	s.TrafficSnapshot = filepath.Join(dir, "traffic.json")
	s.KeyFile = filepath.Join(dir, "key")
	s.PublicBaseURL = "https://sub.test"
	s.AllowedOrigins = []string{"https://admin.test"}
	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	tr := Traffic{s.TrafficDB, s.TrafficSnapshot}
	tr.Initialize()
	defer invalidatePooledDB(s.ControlDB)
	defer invalidatePooledDB(s.TrafficDB)

	day := time.Now().UTC().In(trafficZone).Format(time.DateOnly)
	base := time.Now().UTC().Truncate(time.Second)
	transaction(tr.Path, true, func(d *DB) {
		for i := 0; i < 5000; i++ {
			ts := base.Add(-time.Duration(i) * time.Second).Format(time.RFC3339Nano)
			d.Exec(`INSERT INTO connections(node_id,connection_id,started_at,observed_at,network,source_ip,destination,destination_ip,destination_port,domain,inbound_tag,inbound_type,outbound,rule,chain_json,upload,download)
				VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`,
				fmt.Sprintf("node_%02d", i%10),
				fmt.Sprintf("conn_%05d", i),
				ts, ts, "tcp",
				fmt.Sprintf("10.0.%d.%d", (i/250)%20, i%250),
				fmt.Sprintf("svc%d.example.test:443", i%80),
				fmt.Sprintf("198.51.100.%d", i%200),
				443,
				fmt.Sprintf("svc%d.example.test", i%80),
				"anytls-in", "anytls", "direct", "final",
				`["direct"]`,
				1000+i, 5000+i*2,
			)
		}
	})

	q := url.Values{"from": {day}, "to": {day}, "summary_by": {"domains"}, "page": {"1"}, "page_size": {"20"}}
	v := Views{s}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		res := v.TrafficConnections(q)
		if integer(res["total"]) != 5000 {
			b.Fatalf("unexpected total %v", res["total"])
		}
	}
}
