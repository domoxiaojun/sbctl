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
	worldDate, china4Date, china6Date       string
	reloadedAt                              string
}

type ipLocation struct {
	provider, countryCode, country, subdivision, city, databaseDate string
	radius                                                          uint16
}

type ipLookup func(netip.Addr) ipLocation

var publicV6 = netip.MustParsePrefix("2000::/3")
var cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")

func classifyIPAddress(addr netip.Addr) string {
	addr = addr.Unmap()
	if !addr.IsValid() {
		return "reserved"
	}
	if addr.IsLoopback() {
		return "loopback"
	}
	if addr.Is4() && cgnatPrefix.Contains(addr) {
		return "cgnat"
	}
	if addr.IsPrivate() || addr.IsLinkLocalUnicast() || addr.IsLinkLocalMulticast() {
		return "private"
	}
	if publicGeoIP(addr) {
		return "public"
	}
	return "reserved"
}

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

func mmdbCityToLocation(row *geoip2.City, dbDate string) ipLocation {
	if row == nil {
		return ipLocation{}
	}
	code := strings.ToUpper(geoText(row.Country.ISOCode))
	country := geoNames(row.Country.Names)
	fromPrimary := code != ""
	if code == "" {
		// Global Anycast ranges (e.g. Cloudflare 1.1.1.1, Quad9 9.9.9.9) often leave
		// Country empty in MaxMind MMDBs and populate RegisteredCountry instead.
		if reg := strings.ToUpper(geoText(row.RegisteredCountry.ISOCode)); reg != "" {
			code = reg
			country = geoNames(row.RegisteredCountry.Names)
		} else if rep := strings.ToUpper(geoText(row.RepresentedCountry.ISOCode)); rep != "" {
			code = rep
			country = geoNames(row.RepresentedCountry.Names)
		}
	}
	if code == "" || code == "PRIVATE" || code == "LAN" {
		return ipLocation{}
	}
	loc := ipLocation{
		provider: "maxmind", countryCode: code, country: country,
		radius: row.Location.AccuracyRadius, databaseDate: dbDate,
	}
	// Never attach subdivision/city for Anycast records or RegisteredCountry-only fallbacks.
	if fromPrimary && !row.Traits.IsAnycast {
		if len(row.Subdivisions) > 0 {
			loc.subdivision = geoNames(row.Subdivisions[0].Names)
		}
		// Without a reasonably narrow radius, avoid presenting a city as meaningful.
		if loc.radius > 0 && loc.radius <= 100 {
			loc.city = geoNames(row.City.Names)
		}
	}
	return loc
}

func readMMDB(db *geoip2.Reader, addr netip.Addr) ipLocation {
	if db == nil {
		return ipLocation{}
	}
	row, err := db.City(addr)
	if err != nil || row == nil {
		return ipLocation{}
	}
	return mmdbCityToLocation(row, geoDate(time.Unix(int64(db.Metadata().BuildEpoch), 0)))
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

func sameAdminDivision(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(a, b) {
		return true
	}
	strip := func(s string) string {
		if trimmed := strings.TrimSuffix(s, "市"); trimmed != s && trimmed != "" {
			return trimmed
		}
		if trimmed := strings.TrimSuffix(s, "特别行政区"); trimmed != s && trimmed != "" {
			return trimmed
		}
		return s
	}
	return strings.EqualFold(strip(a), strip(b))
}

func (l ipLocation) label() string {
	if l.countryCode == "" {
		return ""
	}
	country := l.country
	if country == "" {
		country = l.countryCode
	}
	parts := []string{country}
	if l.subdivision != "" && !sameAdminDivision(l.subdivision, country) {
		parts = append(parts, l.subdivision)
	}
	if l.city != "" && !sameAdminDivision(l.city, l.subdivision) && !sameAdminDivision(l.city, country) {
		parts = append(parts, l.city)
	}
	return strings.Join(parts, " · ")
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
	if l.subdivision != "" && !sameAdminDivision(l.subdivision, country) {
		out["subdivision"] = l.subdivision
	}
	if l.city != "" && !sameAdminDivision(l.city, l.subdivision) && !sameAdminDivision(l.city, country) {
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

func supportedWorldMMDBType(dbType string) bool {
	switch dbType {
	case "GeoIP2-City", "GeoLite2-City",
		"GeoIP2-Country", "GeoLite2-Country",
		"GeoIP2-Enterprise",
		"DBIP-City-Lite", "DBIP-Country-Lite", "DBIP-Country", "DBIP-Location (compat=City)":
		return true
	default:
		return false
	}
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
	if meta.IPVersion != 6 || !supportedWorldMMDBType(meta.DatabaseType) {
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
	if g.world != nil {
		g.worldDate = geoDate(time.Unix(int64(g.world.Metadata().BuildEpoch), 0))
	}
	if g.china4 != nil {
		g.china4Date = geoDate(g.china4.BuildTime())
	}
	if g.china6 != nil {
		g.china6Date = geoDate(g.china6.BuildTime())
	}
	g.reloadedAt = now()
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
	return loc.label()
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

func (g *connectionGeo) lookupLocation(raw string) ipLocation {
	if g == nil {
		return ipLocation{}
	}
	addr := connectionIP(raw)
	if !publicGeoIP(addr) {
		return ipLocation{}
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return chooseIPLocation(addr, func(a netip.Addr) ipLocation {
		return readMMDB(g.world, a)
	}, func(a netip.Addr) ipLocation {
		if a.Is4() {
			return readIPDB(g.china4, a)
		}
		return readIPDB(g.china6, a)
	})
}

func (g *connectionGeo) statusMap() M {
	if g == nil {
		return M{"world": "not_configured", "china_ipv4": "not_configured", "china_ipv6": "not_configured"}
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return M{"world": g.worldStatus, "china_ipv4": g.china4Status, "china_ipv6": g.china6Status}
}

func (g *connectionGeo) annotateNode(node M) {
	if g == nil || node == nil {
		return
	}
	for _, pair := range [][2]string{
		{"management_address", "management_geo"},
		{"public_ipv4", "public_ipv4_geo"},
		{"public_ipv6", "public_ipv6_geo"},
	} {
		raw := strings.TrimSpace(str(node[pair[0]]))
		if raw == "" {
			continue
		}
		if loc := g.lookupLocation(raw).response(); loc != nil {
			node[pair[1]] = loc
		}
	}
}

func (g *connectionGeo) annotateNodes(nodes []M) {
	if g == nil || len(nodes) == 0 {
		return
	}
	for _, n := range nodes {
		g.annotateNode(n)
	}
}

func (g *connectionGeo) annotateLive(snapshot M) {
	if g == nil || snapshot == nil {
		return
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	snapshot["ip_geolocation"] = M{"world": g.worldStatus, "china_ipv4": g.china4Status, "china_ipv6": g.china6Status}
	seen := map[netip.Addr]ipLocation{}
	find := func(raw string) M {
		addr := connectionIP(raw)
		if !publicGeoIP(addr) {
			return nil
		}
		if cached, ok := seen[addr]; ok {
			return cached.response()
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
	if activeItems, ok := snapshot["active_items"].([]M); ok {
		for _, row := range activeItems {
			src := str(row["source_ip"])
			if src == "" {
				src = str(row["source"])
			}
			if loc := find(src); loc != nil {
				row["source_geo"] = loc
			}
			target := str(row["destination_ip"])
			if target == "" {
				target = str(row["destination"])
			}
			if loc := find(target); loc != nil {
				row["destination_geo"] = loc
			}
		}
	}
	if rankings, ok := snapshot["rankings"].(M); ok {
		if dstIPs, ok := rankings["destination_ips"].([]liveTarget); ok {
			for i := range dstIPs {
				if loc := find(dstIPs[i].Name); loc != nil {
					dstIPs[i].Geo = loc
				}
			}
		}
	}
}

var connectionGeoSwapMu sync.RWMutex

func (c *Control) geo() *connectionGeo {
	connectionGeoSwapMu.RLock()
	g := c.connectionGeo
	connectionGeoSwapMu.RUnlock()
	return g
}

func (c *Control) IPGeoSettings() M {
	g := c.geo()
	worldCfg := strings.TrimSpace(c.Settings.IPGeoWorldMMDB) != ""
	cn4Cfg := strings.TrimSpace(c.Settings.IPGeoChinaIPv4) != ""
	cn6Cfg := strings.TrimSpace(c.Settings.IPGeoChinaIPv6) != ""
	if g == nil {
		return M{
			"enabled": false,
			"world": M{
				"status":        "not_configured",
				"configured":    worldCfg,
				"database_date": "",
			},
			"china_ipv4": M{
				"status":        "not_configured",
				"configured":    cn4Cfg,
				"database_date": "",
			},
			"china_ipv6": M{
				"status":        "not_configured",
				"configured":    cn6Cfg,
				"database_date": "",
			},
			"reloaded_at": nil,
		}
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	enabled := g.worldStatus == "ready" || g.china4Status == "ready" || g.china6Status == "ready"
	var reloaded any
	if g.reloadedAt != "" {
		reloaded = g.reloadedAt
	}
	return M{
		"enabled": enabled,
		"world": M{
			"status":        g.worldStatus,
			"configured":    worldCfg,
			"database_date": g.worldDate,
		},
		"china_ipv4": M{
			"status":        g.china4Status,
			"configured":    cn4Cfg,
			"database_date": g.china4Date,
		},
		"china_ipv6": M{
			"status":        g.china6Status,
			"configured":    cn6Cfg,
			"database_date": g.china6Date,
		},
		"reloaded_at": reloaded,
	}
}

func (c *Control) ReloadIPGeo(actor, key string) M {
	if key != "" {
		validIdentity(key)
	}
	fresh := loadConnectionGeo(c.Settings)
	connectionGeoSwapMu.Lock()
	old := c.connectionGeo
	c.connectionGeo = fresh
	connectionGeoSwapMu.Unlock()
	if old != nil {
		old.close()
	}
	c.hub().ClearLiveFrames()
	if exists(c.Settings.ControlDB) {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			audit(d, actor, "reload_ip_geo", "controller", "热重载本地离线 IP 归属地数据库")
		})
	}
	return c.IPGeoSettings()
}

func (c *Control) LookupIPGeo(raw string) M {
	raw = strings.TrimSpace(raw)
	addr := connectionIP(raw)
	if !addr.IsValid() {
		fail("INVALID_REQUEST", "请输入有效的 IPv4 或 IPv6 地址", 422)
	}
	family := "ipv4"
	if addr.Is6() {
		family = "ipv6"
	}
	cls := classifyIPAddress(addr)
	var geoResp any
	label := ""
	switch cls {
	case "loopback":
		label = "本机回环"
	case "cgnat":
		label = "CGNAT / 虚拟内网"
	case "private":
		label = "私有内网"
	case "reserved":
		label = "保留 / 文档测试网段"
	case "public":
		if g := c.geo(); g != nil {
			loc := g.lookupLocation(addr.String())
			if resp := loc.response(); resp != nil {
				geoResp = resp
				label = loc.label()
			}
		}
	}
	return M{
		"ip":             raw,
		"normalized_ip":  addr.String(),
		"family":         family,
		"classification": cls,
		"geo":            geoResp,
		"label":          label,
	}
}
