package sbctl

import (
	"fmt"
	"io"
	"os"
	"slices"

	ipdb "github.com/ipipdotnet/ipdb-go"
	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
	geoip2 "github.com/oschwald/geoip2-golang/v2"
)

const maxGeoDBBytes = 256 << 20 // Applies per file; IPDB's aggregate RAM budget is the same.

func readGeoIPDB(path string, limit int64) (db *ipdb.City, size int64, err error) {
	defer func() {
		if recover() != nil {
			db, size, err = nil, 0, fmt.Errorf("invalid IPDB")
		}
	}()
	info, err := os.Stat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() || info.Size() < 5 || info.Size() > limit {
		return nil, 0, fmt.Errorf("IPDB file size or type is unsupported")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != info.Size() {
		return nil, 0, fmt.Errorf("IPDB could not be read")
	}
	db, err = ipdb.NewCityFromBytes(data)
	if err != nil {
		return nil, 0, err
	}
	if (!slices.Contains(db.Languages(), "CN") && !slices.Contains(db.Languages(), "EN")) ||
		!slices.Contains(db.Fields(), "country_name") || !slices.Contains(db.Fields(), "city_name") {
		return nil, 0, fmt.Errorf("IPDB is not a city database")
	}
	return db, int64(len(data)), nil
}

func openGeoWorld(path string) (*geoip2.Reader, string) {
	if path == "" {
		return nil, "not_configured"
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 5 || info.Size() > maxGeoDBBytes {
		return nil, "unavailable"
	}
	db, err := geoip2.Open(path)
	if err != nil {
		return nil, "unavailable"
	}
	meta := db.Metadata()
	if meta.IPVersion != 6 || (meta.DatabaseType != "GeoIP2-City" && meta.DatabaseType != "GeoLite2-City") {
		_ = db.Close()
		return nil, "unsupported"
	}
	return db, "ready"
}

func loadConnectionGeo(s Settings) *connectionGeo {
	if s.IPGeoWorldMMDB == "" && s.IPGeoChinaIPv4 == "" && s.IPGeoChinaIPv6 == "" && s.IPGeoChina4XDB == "" && s.IPGeoChina6XDB == "" {
		return nil
	}
	g := &connectionGeo{}
	g.world, g.worldStatus = openGeoWorld(s.IPGeoWorldMMDB)
	cached := map[string]*ipdb.City{}
	budget := int64(maxGeoDBBytes)
	load := func(path string, v4 bool) (*ipdb.City, string) {
		if path == "" {
			return nil, "not_configured"
		}
		db := cached[path]
		if db == nil {
			var size int64
			var err error
			db, size, err = readGeoIPDB(path, budget)
			if err != nil {
				return nil, "unavailable"
			}
			budget -= size
			cached[path] = db
		}
		if (v4 && !db.IsIPv4()) || (!v4 && !db.IsIPv6()) {
			return nil, "unsupported"
		}
		return db, "ready"
	}
	g.china4, g.china4Status = load(s.IPGeoChinaIPv4, true)
	g.china6, g.china6Status = load(s.IPGeoChinaIPv6, false)
	if s.IPGeoChina4XDB != "" {
		g.x4, g.china4Status = openCityXDB(s.IPGeoChina4XDB, xdb.IPv4)
	}
	if s.IPGeoChina6XDB != "" {
		g.x6, g.china6Status = openCityXDB(s.IPGeoChina6XDB, xdb.IPv6)
	}
	return g
}

func (g *connectionGeo) close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.world != nil {
		_ = g.world.Close()
		g.world = nil
	}
	g.china4, g.china6 = nil, nil
	for _, r := range []*cityXDB{g.x4, g.x6} {
		if r != nil {
			r.reader.Close()
		}
	}
	g.x4, g.x6 = nil, nil
}
