package sbctl

import (
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	ipdb "github.com/ipipdotnet/ipdb-go"
	geoip2 "github.com/oschwald/geoip2-golang/v2"
)

// Only enrich an already-authorized page of connection rows, never the ledger.
type connectionGeo struct {
	mu                                      sync.RWMutex
	world                                   *geoip2.Reader
	china4, china6                          *ipdb.City
	worldStatus, china4Status, china6Status string
}

type ipLocation struct {
	provider, countryCode, country, subdivision, city, databaseDate string
	radius                                                          uint16
}

type ipLookup func(netip.Addr) ipLocation

var publicV6 = netip.MustParsePrefix("2000::/3")

var skipGeoPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("2001::/23"), netip.MustParsePrefix("2001:db8::/32"),
	netip.MustParsePrefix("2002::/16"), netip.MustParsePrefix("3fff::/20"),
}

func connectionIP(value string) netip.Addr {
	value = strings.TrimSpace(value)
	addr, err := netip.ParseAddr(value)
	if err != nil {
		if ap, e := netip.ParseAddrPort(value); e == nil {
			addr = ap.Addr()
		} else if strings.HasPrefix(value, "[") && strings.HasSuffix(value, "]") {
			addr, _ = netip.ParseAddr(value[1 : len(value)-1])
		}
	}
	if addr.Zone() != "" {
		return netip.Addr{}
	}
	return addr.Unmap()
}

func publicGeoIP(addr netip.Addr) bool {
	if !addr.IsGlobalUnicast() || addr.IsPrivate() || (addr.Is6() && !publicV6.Contains(addr)) {
		return false
	}
	for _, prefix := range skipGeoPrefixes {
		if prefix.Contains(addr) {
			return false
		}
	}
	return true
}

func geoText(s string) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if s == "0" || s == "-" || strings.EqualFold(s, "unknown") || s == "未知" {
		return ""
	}
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, s)
	if utf8.RuneCountInString(s) > 100 {
		s = string([]rune(s)[:100])
	}
	return strings.TrimSpace(s)
}

func geoDate(t time.Time) string {
	if t.Year() < 2000 || t.Year() > 9999 {
		return ""
	}
	return t.UTC().Format(time.DateOnly)
}

func geoNames(n geoip2.Names) string {
	if s := geoText(n.SimplifiedChinese); s != "" {
		return s
	}
	return geoText(n.English)
}

func readMMDB(db *geoip2.Reader, addr netip.Addr) ipLocation {
	if db == nil {
		return ipLocation{}
	}
	row, err := db.City(addr)
	if err != nil || row == nil || row.Country.ISOCode == "" {
		return ipLocation{}
	}
	loc := ipLocation{
		provider: "maxmind", countryCode: strings.ToUpper(row.Country.ISOCode), country: geoNames(row.Country.Names),
		radius: row.Location.AccuracyRadius, databaseDate: geoDate(time.Unix(int64(db.Metadata().BuildEpoch), 0)),
	}
	if len(row.Subdivisions) > 0 {
		loc.subdivision = geoNames(row.Subdivisions[0].Names)
	}
	// Without a reasonably narrow radius, avoid presenting a city as meaningful.
	if loc.radius > 0 && loc.radius <= 100 {
		loc.city = geoNames(row.City.Names)
	}
	return loc
}

func mainlandName(country string) bool {
	return strings.EqualFold(country, "China") || country == "中国" || country == "中国大陆" || country == "中华人民共和国"
}

func nonMainlandRegion(region, city string) bool {
	display := strings.ToLower(region + " " + city)
	for _, name := range []string{"香港", "澳门", "澳門", "台湾", "臺灣", "台灣", "hong kong", "macao", "macau", "taiwan"} {
		if strings.Contains(display, name) {
			return true
		}
	}
	return false
}

func readIPDB(db *ipdb.City, addr netip.Addr) (loc ipLocation) {
	// An operator-supplied file must never interrupt an otherwise valid connection report.
	defer func() {
		if recover() != nil {
			loc = ipLocation{}
		}
	}()
	if db == nil {
		return ipLocation{}
	}
	language := "CN"
	if !slices.Contains(db.Languages(), language) {
		language = "EN"
	}
	raw, err := db.FindMap(addr.String(), language)
	if err != nil {
		return ipLocation{}
	}
	country, subdivision, city := geoText(raw["country_name"]), geoText(raw["region_name"]), geoText(raw["city_name"])
	code := strings.ToUpper(geoText(raw["country_code"]))
	if code == "" {
		code = strings.ToUpper(geoText(raw["country_code3"]))
	}
	if (code != "" && code != "CN" && code != "CHN") || (code == "" && !mainlandName(country)) ||
		(country != "" && !mainlandName(country)) || nonMainlandRegion(subdivision, city) {
		return ipLocation{}
	}
	return ipLocation{
		provider: "ipip", countryCode: "CN", country: "中国", subdivision: subdivision,
		city: city, databaseDate: geoDate(db.BuildTime()),
	}
}

func chooseIPLocation(addr netip.Addr, world, mainland ipLookup) ipLocation {
	if !publicGeoIP(addr) {
		return ipLocation{}
	}
	outside := world(addr)
	if (outside.countryCode != "" && outside.countryCode != "CN") || nonMainlandRegion(outside.subdivision, outside.city) {
		return outside
	}
	domestic := mainland(addr)
	if domestic.countryCode == "CN" && (outside.countryCode == "" ||
		domestic.city != "" || (outside.city == "" && domestic.subdivision != "")) {
		return domestic
	}
	return outside
}

func (l ipLocation) response() M {
	if l.countryCode == "" {
		return nil
	}
	country := l.country
	if country == "" {
		country = l.countryCode
	}
	out := M{"source": l.provider, "country_code": l.countryCode, "country": country}
	if l.subdivision != "" {
		out["subdivision"] = l.subdivision
	}
	if l.city != "" && l.city != l.subdivision {
		out["city"] = l.city
	}
	if l.radius > 0 {
		out["accuracy_radius_km"] = l.radius
	}
	if l.databaseDate != "" {
		out["database_date"] = l.databaseDate
	}
	return out
}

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
	if s.IPGeoWorldMMDB == "" && s.IPGeoChinaIPv4 == "" && s.IPGeoChinaIPv6 == "" {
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
}

func (g *connectionGeo) lookupLabel(raw string) string {
	if g == nil {
		return ""
	}
	addr := connectionIP(raw)
	if !publicGeoIP(addr) {
		return ""
	}
	g.mu.RLock()
	loc := chooseIPLocation(addr, func(a netip.Addr) ipLocation {
		return readMMDB(g.world, a)
	}, func(a netip.Addr) ipLocation {
		if a.Is4() {
			return readIPDB(g.china4, a)
		}
		return readIPDB(g.china6, a)
	})
	g.mu.RUnlock()
	if loc.countryCode == "" {
		return ""
	}
	parts := []string{}
	country := loc.country
	if country == "" {
		country = loc.countryCode
	}
	parts = append(parts, country)
	if loc.subdivision != "" && loc.subdivision != country {
		parts = append(parts, loc.subdivision)
	}
	if loc.city != "" && loc.city != loc.subdivision && loc.city != country {
		parts = append(parts, loc.city)
	}
	return strings.Join(parts, " · ")
}

func (g *connectionGeo) annotate(report M) {
	if g == nil {
		return
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	report["ip_geolocation"] = M{
		"world": g.worldStatus, "china_ipv4": g.china4Status, "china_ipv6": g.china6Status,
	}
	rows, _ := report["items"].([]M)
	seen := make(map[netip.Addr]ipLocation, len(rows)*2)
	find := func(raw string) M {
		addr := connectionIP(raw)
		if !publicGeoIP(addr) {
			return nil
		}
		if result, seenAlready := seen[addr]; seenAlready {
			return result.response()
		}
		loc := chooseIPLocation(addr, func(a netip.Addr) ipLocation {
			return readMMDB(g.world, a)
		}, func(a netip.Addr) ipLocation {
			if a.Is4() {
				return readIPDB(g.china4, a)
			}
			return readIPDB(g.china6, a)
		})
		seen[addr] = loc
		return loc.response()
	}
	for _, row := range rows {
		src := str(row["source_ip"])
		if src == "" {
			src = str(row["source"])
		}
		if loc := find(src); loc != nil {
			row["source_geo"] = loc
		}
		target := str(row["destination_ip"])
		if target == "" {
			target = str(row["destination"]) // Only a literal address is accepted; never resolve DNS.
		}
		if loc := find(target); loc != nil {
			row["destination_geo"] = loc
		}
	}
	if summary, ok := report["summary"].(M); ok {
		for _, dim := range []string{"source_ips", "destination_ips"} {
			if entries, ok := summary[dim].([]M); ok {
				for _, entry := range entries {
					if loc := find(str(entry["name"])); loc != nil {
						entry["geo"] = loc
					}
				}
			}
		}
	}
}
