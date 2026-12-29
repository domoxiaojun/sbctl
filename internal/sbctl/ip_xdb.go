package sbctl

import (
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
)

// Cache the 512 KiB vector index only. Seek and the searcher's IO counter
// belong to one reader, so serialize a search within each address family.
type cityXDB struct {
	mu     sync.Mutex
	reader *xdb.Searcher
	date   string
}

func openCityXDB(path string, family *xdb.Version) (*cityXDB, string) {
	if path == "" {
		return nil, "not_configured"
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, "unavailable"
	}
	keep := false
	defer func() {
		if !keep {
			_ = f.Close()
		}
	}()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < xdb.HeaderInfoLength+xdb.VectorIndexBytes || st.Size() > maxGeoDBBytes {
		return nil, "unsupported"
	}
	if xdb.Verify(f) != nil {
		return nil, "unsupported"
	}
	h, err := xdb.LoadHeader(f)
	if err != nil || h.StartIndexPtr > h.EndIndexPtr || int64(h.EndIndexPtr) >= st.Size() || h.StartIndexPtr < xdb.HeaderInfoLength+xdb.VectorIndexBytes {
		return nil, "unsupported"
	}
	v, err := xdb.VersionFromHeader(h)
	if err != nil || v != family {
		return nil, "unsupported"
	}
	index, err := xdb.LoadVectorIndex(f)
	if err != nil {
		return nil, "unavailable"
	}
	reader, err := xdb.NewWithReader(v, f, index, nil)
	if err != nil {
		return nil, "unsupported"
	}
	keep = true
	return &cityXDB{reader: reader, date: geoDate(time.Unix(int64(h.CreatedAt), 0))}, "ready"
}

func (db *cityXDB) lookup(ip netip.Addr) (loc ipLocation) {
	if db == nil {
		return ipLocation{}
	}
	db.mu.Lock()
	defer db.mu.Unlock()
	// Operator-provided files are optional. Treat malformed index entries as misses.
	defer func() {
		if recover() != nil {
			loc = ipLocation{}
		}
	}()
	raw, err := db.reader.Search(ip.AsSlice())
	if err != nil {
		return ipLocation{}
	}
	return mainlandXDBRecord(raw, db.date)
}

func mainlandXDBRecord(raw, date string) ipLocation {
	// Current dual-stack XDB layout: country|province|city|isp|ISO2.
	fields := strings.Split(raw, "|")
	if len(fields) != 5 || !mainlandName(geoText(fields[0])) || !strings.EqualFold(strings.TrimSpace(fields[4]), "CN") {
		return ipLocation{}
	}
	province, city := geoText(fields[1]), geoText(fields[2])
	if nonMainlandRegion(province, city) {
		return ipLocation{}
	}
	return ipLocation{provider: "ip2region", countryCode: "CN", country: "中国", subdivision: province, city: city, databaseDate: date}
}
