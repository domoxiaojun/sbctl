package sbctl

import (
	"net/netip"
	"os"
	"path/filepath"
	"sync"
	"testing"
)

func TestIPLocationBatchBoundaries(t *testing.T) {
	t.Parallel()
	var g *connectionGeo
	for _, items := range [][]string{nil, make([]string, 101)} {
		if err := Attempt(func() { g.batch(ipLocationRequest{Addresses: items}) }); err == nil {
			t.Fatal("expected length check")
		}
	}
	req := ipLocationRequest{Addresses: []string{"10.0.0.2", "[::1]:44", "example.org", "81.2.69.142", "::ffff:81.2.69.142"}}
	if got := g.batch(req)["items"].([]M)[3]["state"]; got != "not_configured" {
		t.Fatal(got)
	}
	g = loadConnectionGeo(Settings{IPGeoWorldMMDB: testCityMMDB})
	defer g.close()
	results := g.batch(req)["items"].([]M)
	for i, want := range []string{"non_public", "non_public", "invalid", "found", "found"} {
		if results[i]["state"] != want {
			t.Fatal(results)
		}
	}
	if mapping(results[4]["geo"])["city"] == nil {
		t.Fatal(results)
	}
}

func TestMainlandXDB(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{"中国|香港|0|0|CN", "中国|浙江|杭州|ISP|US", "中国|0|广东|广州|ISP", "invalid"} {
		if mainlandXDBRecord(raw, "").countryCode != "" {
			t.Fatal(raw)
		}
	}
	r := mainlandXDBRecord("中国|广东省|深圳市|电信|CN", "2026-01-01")
	if r.city != "深圳市" || r.provider != "ip2region" {
		t.Fatal(r)
	}
	file := filepath.Join(t.TempDir(), "truncated.xdb")
	if err := os.WriteFile(file, []byte("truncated"), 0600); err != nil {
		t.Fatal(err)
	}
	g := loadConnectionGeo(Settings{IPGeoChina4XDB: file, IPGeoChina6XDB: file + ".missing"})
	defer g.close()
	if g.china4Status != "unsupported" || g.china6Status != "unavailable" {
		t.Fatal(g)
	}
}

// Optional integration check against the operator's offline data, no network.
func TestLocalCityXDBReaders(t *testing.T) {
	dir := os.Getenv("SBCTL_TEST_XDB_DIR")
	if dir == "" {
		t.Skip("set SBCTL_TEST_XDB_DIR to verify downloaded dual-stack data")
	}
	g := loadConnectionGeo(Settings{IPGeoChina4XDB: filepath.Join(dir, "ip2region_v4.xdb"), IPGeoChina6XDB: filepath.Join(dir, "ip2region_v6.xdb")})
	defer g.close()
	if g.china4Status != "ready" || g.china6Status != "ready" {
		t.Fatalf("v4=%s v6=%s", g.china4Status, g.china6Status)
	}
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for _, ip := range []string{"114.114.114.114", "240e:4c:4008::1"} {
				loc := g.lookup(netip.MustParseAddr(ip))
				if loc.countryCode != "CN" || loc.databaseDate == "" {
					t.Errorf("no mainland record for %s: %+v", ip, loc)
				}
			}
		})
	}
	wg.Wait()
}
