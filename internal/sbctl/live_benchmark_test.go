package sbctl

import (
	"fmt"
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
