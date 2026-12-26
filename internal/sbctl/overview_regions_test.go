package sbctl

import "testing"

func TestOverviewRegionCountersUseAllRegisteredNodesAndDefensibleSamples(t *testing.T) {
	t.Parallel()
	nodes := []M{
		{"region": "us", "location": "Virginia", "status": "online", "live_fresh": true, "live_rate_valid": true, "upload_bps": 20, "download_bps": 80, "active_connections": 3},
		{"region": "us", "location": "Oregon", "status": "degraded", "live_fresh": true, "live_rate_valid": false, "upload_bps": 300, "download_bps": 600, "active_connections": 2},
		{"region": "us", "location": "California", "status": "offline", "live_fresh": false, "live_rate_valid": true, "upload_bps": 700, "download_bps": 900, "active_connections": 9},
		{"region": "jp", "location": "Tokyo", "status": "online", "live_fresh": true, "live_rate_valid": true, "upload_bps": 10, "download_bps": 40, "active_connections": 1},
	}
	// More than a directory page of records from the same region.
	for range 9 {
		nodes = append(nodes, M{"region": "us", "location": "Virginia", "status": "online"})
	}
	fleet, regions := summarizeOverviewNodes(nodes)
	if fleet.nodeCount != 13 || fleet.online != 11 || fleet.fresh != 3 || fleet.measured != 2 || fleet.upload != 30 || fleet.download != 120 || fleet.connections != 6 {
		t.Fatalf("fleet counters include a stale or unmeasured value: %+v", fleet)
	}
	if len(regions) != 2 || regions[0]["id"] != "jp" || regions[1]["id"] != "us" {
		t.Fatalf("want only registered regions, got %v", regions)
	}
	us := regions[1]
	if integer(us["node_count"]) != 12 || integer(us["online_count"]) != 10 {
		t.Fatalf("US counters should include all pages: %v", us)
	}
	snap := mapping(us["snapshot"])
	for key, want := range map[string]int64{
		"degraded_count": 1, "offline_count": 1, "fresh_node_count": 2, "rate_node_count": 1,
		"upload_bps": 20, "download_bps": 80, "active_connections": 5,
	} {
		if integer(snap[key]) != want {
			t.Errorf("%s = %v, want %d; US snapshot %v", key, snap[key], want, snap)
		}
	}
	empty, noRegions := summarizeOverviewNodes(nil)
	if empty.nodeCount != 0 || noRegions == nil || len(noRegions) != 0 {
		t.Fatalf("empty fleet should have a non-nil empty list: %+v %v", empty, noRegions)
	}
}

func TestOverviewRegionReportsAValidZeroRate(t *testing.T) {
	t.Parallel()
	_, regions := summarizeOverviewNodes([]M{
		{"region": "us", "status": "online", "live_fresh": true, "live_rate_valid": true, "upload_bps": 0, "download_bps": 0, "active_connections": 0},
	})
	us := mapping(regions[0]["snapshot"])
	if integer(us["rate_node_count"]) != 1 || integer(us["fresh_node_count"]) != 1 || integer(us["upload_bps"]) != 0 {
		t.Fatal(us)
	}
}
