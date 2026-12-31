package sbctl

import (
	"fmt"
	"io"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	ipdb "github.com/ipipdotnet/ipdb-go"
	geoip2 "github.com/oschwald/geoip2-golang/v2"
	"github.com/oschwald/maxminddb-golang/v2"
)

type geoWorldReader struct {
	geoip     *geoip2.Reader
	raw       *maxminddb.Reader
	dbType    string
	provider  string // "maxmind" | "dbip" | "ipinfo"
	precision string // "enterprise" | "city" | "country_only"
	isEnt     bool
	isDBIP    bool
	isIPinfo  bool
	dbDate    string
	fileSize  int64
}

func (r *geoWorldReader) close() {
	if r == nil {
		return
	}
	if r.geoip != nil {
		_ = r.geoip.Close()
		r.geoip = nil
	}
	if r.raw != nil {
		_ = r.raw.Close()
		r.raw = nil
	}
}

type geoASNReader struct {
	geoip    *geoip2.Reader
	raw      *maxminddb.Reader
	dbType   string
	provider string // "maxmind" | "dbip" | "ipinfo"
	mode     string // "asn" | "isp" | "enterprise" | "ipinfo"
	dbDate   string
	fileSize int64
}

func (r *geoASNReader) close() {
	if r == nil {
		return
	}
	if r.geoip != nil {
		_ = r.geoip.Close()
		r.geoip = nil
	}
	if r.raw != nil {
		_ = r.raw.Close()
		r.raw = nil
	}
}

type ipinfoRecord struct {
	CountryCode string `maxminddb:"country_code"`
	Country     string `maxminddb:"country"`
	Region      string `maxminddb:"region"`
	City        string `maxminddb:"city"`
	ASN         string `maxminddb:"asn"`
	ASName      string `maxminddb:"as_name"`
	ASType      string `maxminddb:"as_type"`
	Anycast     bool   `maxminddb:"anycast"`
}

// Only enrich an already-authorized page of connection rows, never the ledger.
type connectionGeo struct {
	mu                                                  sync.RWMutex
	world                                               *geoWorldReader
	asn                                                 *geoASNReader
	china4, china6                                      *ipdb.City
	worldStatus, asnStatus, china4Status, china6Status  string
	worldDate, asnDate, china4Date, china6Date          string
	worldType, asnType, china4Type, china6Type          string
	worldPrec, asnPrec, china4Prec, china6Prec          string
	worldSize, asnSize, china4Size, china6Size          int64
	worldManaged, asnManaged, china4Managed, china6Managed bool
	reloadedAt                                          string
}

type ipLocation struct {
	provider, countryCode, country, subdivision, city, district string
	isp, asOrg                                                  string
	asn                                                         uint
	isAnycast                                                   bool
	radius                                                      uint16
	databaseDate                                                string
}

type ipLookup func(netip.Addr) ipLocation
type asnLookup func(netip.Addr) (uint, string, string)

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
	if s == "0" || s == "-" || strings.EqualFold(s, "unknown") || s == "未知" || s == "*" {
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

func geoShortText(s string, maxRunes int) string {
	s = geoText(s)
	if maxRunes > 0 && utf8.RuneCountInString(s) > maxRunes {
		s = strings.TrimSpace(string([]rune(s)[:maxRunes]))
	}
	return s
}

func parseASNString(raw string) uint {
	s := strings.TrimSpace(strings.ToUpper(raw))
	s = strings.TrimPrefix(s, "AS")
	if s == "" {
		return 0
	}
	n, err := strconv.ParseUint(s, 10, 32)
	if err != nil {
		return 0
	}
	return uint(n)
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
	return mmdbCityToLocationWithOptions(row, "maxmind", false, dbDate)
}

func mmdbCityToLocationWithOptions(row *geoip2.City, provider string, isDBIP bool, dbDate string) ipLocation {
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
	if provider == "" {
		provider = "maxmind"
	}
	loc := ipLocation{
		provider: provider, countryCode: code, country: country,
		isAnycast: row.Traits.IsAnycast,
		radius:    row.Location.AccuracyRadius, databaseDate: dbDate,
	}
	// Never attach subdivision/city for Anycast records or RegisteredCountry-only fallbacks.
	if fromPrimary && !row.Traits.IsAnycast {
		if len(row.Subdivisions) > 0 {
			loc.subdivision = geoNames(row.Subdivisions[0].Names)
		}
		// DB-IP City MMDBs always report AccuracyRadius=0, so honor populated cities directly.
		// MaxMind City MMDBs provide AccuracyRadius; suppress cities with coarse >100 km radius.
		if isDBIP || (loc.radius > 0 && loc.radius <= 100) {
			loc.city = geoNames(row.City.Names)
		}
	}
	return loc
}

func mmdbEnterpriseToLocation(row *geoip2.Enterprise, provider string, isDBIP bool, dbDate string) ipLocation {
	if row == nil {
		return ipLocation{}
	}
	code := strings.ToUpper(geoText(row.Country.ISOCode))
	country := geoNames(row.Country.Names)
	fromPrimary := code != ""
	if code == "" {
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
	if provider == "" {
		provider = "maxmind"
	}
	loc := ipLocation{
		provider:     provider,
		countryCode:  code,
		country:      country,
		isp:          geoShortText(row.Traits.ISP, 64),
		asOrg:        geoShortText(row.Traits.AutonomousSystemOrganization, 80),
		asn:          row.Traits.AutonomousSystemNumber,
		isAnycast:    row.Traits.IsAnycast,
		radius:       row.Location.AccuracyRadius,
		databaseDate: dbDate,
	}
	if loc.asOrg == "" {
		loc.asOrg = geoShortText(row.Traits.Organization, 80)
	}
	if fromPrimary && !row.Traits.IsAnycast {
		if len(row.Subdivisions) > 0 {
			loc.subdivision = geoNames(row.Subdivisions[0].Names)
		}
		if isDBIP || (loc.radius > 0 && loc.radius <= 100) {
			loc.city = geoNames(row.City.Names)
		}
	}
	return loc
}

func ipinfoToLocation(rec ipinfoRecord, dbDate string) ipLocation {
	code := strings.ToUpper(geoText(rec.CountryCode))
	if code == "" || code == "PRIVATE" || code == "LAN" {
		return ipLocation{}
	}
	loc := ipLocation{
		provider:     "ipinfo",
		countryCode:  code,
		country:      geoText(rec.Country),
		asn:          parseASNString(rec.ASN),
		asOrg:        geoShortText(rec.ASName, 80),
		isAnycast:    rec.Anycast,
		databaseDate: dbDate,
	}
	if !rec.Anycast {
		loc.subdivision = geoText(rec.Region)
		loc.city = geoText(rec.City)
	}
	return loc
}

func readWorldMMDB(w *geoWorldReader, addr netip.Addr) ipLocation {
	if w == nil {
		return ipLocation{}
	}
	if w.isIPinfo && w.raw != nil {
		var rec ipinfoRecord
		res := w.raw.Lookup(addr)
		if !res.Found() || res.Decode(&rec) != nil {
			return ipLocation{}
		}
		return ipinfoToLocation(rec, w.dbDate)
	}
	if w.geoip == nil {
		return ipLocation{}
	}
	if w.isEnt {
		row, err := w.geoip.Enterprise(addr)
		if err != nil || row == nil {
			return ipLocation{}
		}
		return mmdbEnterpriseToLocation(row, w.provider, w.isDBIP, w.dbDate)
	}
	row, err := w.geoip.City(addr)
	if err != nil || row == nil {
		return ipLocation{}
	}
	return mmdbCityToLocationWithOptions(row, w.provider, w.isDBIP, w.dbDate)
}

func readASNMMDB(r *geoASNReader, addr netip.Addr) (uint, string, string) {
	if r == nil {
		return 0, "", ""
	}
	switch r.mode {
	case "asn":
		if r.geoip == nil {
			return 0, "", ""
		}
		row, err := r.geoip.ASN(addr)
		if err != nil || row == nil {
			return 0, "", ""
		}
		return row.AutonomousSystemNumber, geoShortText(row.AutonomousSystemOrganization, 80), ""
	case "isp":
		if r.geoip == nil {
			return 0, "", ""
		}
		row, err := r.geoip.ISP(addr)
		if err != nil || row == nil {
			return 0, "", ""
		}
		org := geoShortText(row.AutonomousSystemOrganization, 80)
		if org == "" {
			org = geoShortText(row.Organization, 80)
		}
		return row.AutonomousSystemNumber, org, geoShortText(row.ISP, 64)
	case "enterprise":
		if r.geoip == nil {
			return 0, "", ""
		}
		row, err := r.geoip.Enterprise(addr)
		if err != nil || row == nil {
			return 0, "", ""
		}
		org := geoShortText(row.Traits.AutonomousSystemOrganization, 80)
		if org == "" {
			org = geoShortText(row.Traits.Organization, 80)
		}
		return row.Traits.AutonomousSystemNumber, org, geoShortText(row.Traits.ISP, 64)
	case "ipinfo":
		if r.raw == nil {
			return 0, "", ""
		}
		var rec ipinfoRecord
		res := r.raw.Lookup(addr)
		if !res.Found() || res.Decode(&rec) != nil {
			return 0, "", ""
		}
		return parseASNString(rec.ASN), geoShortText(rec.ASName, 80), ""
	default:
		return 0, "", ""
	}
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
	district := geoText(raw["district_name"])
	isp := geoShortText(raw["isp_domain"], 48)
	if isp == "" {
		isp = geoShortText(raw["owner_domain"], 48)
	}
	code := strings.ToUpper(geoText(raw["country_code"]))
	if code == "" {
		code = strings.ToUpper(geoText(raw["country_code3"]))
	}
	if (code != "" && code != "CN" && code != "CHN") || (code == "" && !mainlandName(country)) ||
		(country != "" && !mainlandName(country)) || nonMainlandRegion(subdivision, city) {
		return ipLocation{}
	}
	if sameAdminDivision(district, city) || sameAdminDivision(district, subdivision) {
		district = ""
	}
	return ipLocation{
		provider: "ipip", countryCode: "CN", country: "中国", subdivision: subdivision,
		city: city, district: district, isp: isp, databaseDate: geoDate(db.BuildTime()),
	}
}

func chooseIPLocation(addr netip.Addr, world, mainland ipLookup) ipLocation {
	return chooseIPLocationWithASN(addr, world, mainland, nil)
}

func chooseIPLocationWithASN(addr netip.Addr, world, mainland ipLookup, asnFn asnLookup) ipLocation {
	if !publicGeoIP(addr) {
		return ipLocation{}
	}
	outside := world(addr)
	var chosen ipLocation
	if (outside.countryCode != "" && outside.countryCode != "CN") || nonMainlandRegion(outside.subdivision, outside.city) {
		chosen = outside
	} else {
		domestic := mainland(addr)
		if domestic.countryCode == "CN" && (outside.countryCode == "" ||
			domestic.city != "" || (outside.city == "" && domestic.subdivision != "")) {
			chosen = domestic
			// Preserve ASN/ASOrg if the global enterprise/IPinfo reader already resolved them.
			if chosen.asn == 0 && outside.asn > 0 {
				chosen.asn = outside.asn
			}
			if chosen.asOrg == "" && outside.asOrg != "" {
				chosen.asOrg = outside.asOrg
			}
			if chosen.isp == "" && outside.isp != "" {
				chosen.isp = outside.isp
			}
		} else {
			chosen = outside
			// Even when MaxMind keeps a narrow-radius CN city, attach concise domestic ISP/district when available.
			if domestic.countryCode == "CN" {
				if chosen.isp == "" && domestic.isp != "" {
					chosen.isp = domestic.isp
				}
				if chosen.district == "" && domestic.district != "" && sameAdminDivision(chosen.city, domestic.city) {
					chosen.district = domestic.district
				}
			}
		}
	}
	if asnFn != nil {
		asn, asOrg, isp := asnFn(addr)
		if chosen.asn == 0 && asn > 0 {
			chosen.asn = asn
		}
		if chosen.asOrg == "" && asOrg != "" {
			chosen.asOrg = asOrg
		}
		if chosen.isp == "" && isp != "" && !strings.EqualFold(isp, chosen.asOrg) {
			chosen.isp = isp
		}
	}
	return chosen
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
	if l.district != "" && !sameAdminDivision(l.district, l.city) && !sameAdminDivision(l.district, l.subdivision) && !sameAdminDivision(l.district, country) {
		parts = append(parts, l.district)
	}
	return strings.Join(parts, " · ")
}

func (l ipLocation) networkLabel() string {
	parts := []string{}
	if l.isp != "" {
		parts = append(parts, l.isp)
	}
	if l.asn > 0 {
		asnStr := fmt.Sprintf("AS%d", l.asn)
		if l.asOrg != "" && !strings.EqualFold(l.asOrg, l.isp) {
			parts = append(parts, asnStr+" "+l.asOrg)
		} else {
			parts = append(parts, asnStr)
		}
	} else if l.asOrg != "" && !strings.EqualFold(l.asOrg, l.isp) {
		parts = append(parts, l.asOrg)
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
	if l.district != "" && !sameAdminDivision(l.district, l.city) && !sameAdminDivision(l.district, l.subdivision) && !sameAdminDivision(l.district, country) {
		out["district"] = l.district
	}
	if l.isp != "" {
		out["isp"] = l.isp
	}
	if l.asn > 0 {
		out["asn"] = l.asn
	}
	if l.asOrg != "" {
		out["as_org"] = l.asOrg
	}
	if l.isAnycast {
		out["is_anycast"] = true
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
	_, _, _, _, ok := classifyWorldMMDBType(dbType)
	return ok
}

func classifyWorldMMDBType(dbType string) (provider, precision string, isEnt, isDBIP, ok bool) {
	switch dbType {
	case "GeoIP2-Enterprise", "GeoIP-Enterprise-Redacted-US":
		return "maxmind", "high", true, false, true
	case "DBIP-Location-ISP (compat=Enterprise)":
		return "dbip", "high", true, true, true
	case "GeoIP2-City", "GeoLite2-City", "GeoIP-City-Redacted-US", "GeoIP2-Precision-City",
		"GeoIP2-City-Africa", "GeoIP2-City-Asia-Pacific", "GeoIP2-City-Europe",
		"GeoIP2-City-North-America", "GeoIP2-City-South-America":
		return "maxmind", "high", false, false, true
	case "DBIP-City-Lite", "DBIP-City", "DBIP-Location (compat=City)":
		return "dbip", "high", false, true, true
	case "GeoIP2-Country", "GeoLite2-Country":
		return "maxmind", "country_only", false, false, true
	case "DBIP-Country-Lite", "DBIP-Country":
		return "dbip", "country_only", false, true, true
	default:
		return "", "", false, false, false
	}
}

func classifyASNMMDBType(dbType string) (provider, mode string, ok bool) {
	switch dbType {
	case "GeoLite2-ASN":
		return "maxmind", "asn", true
	case "DBIP-ASN-Lite (compat=GeoLite2-ASN)":
		return "dbip", "asn", true
	case "GeoIP2-ISP", "GeoIP2-Precision-ISP":
		return "maxmind", "isp", true
	case "GeoIP2-Enterprise", "GeoIP-Enterprise-Redacted-US":
		return "maxmind", "enterprise", true
	case "DBIP-ISP (compat=Enterprise)", "DBIP-Location-ISP (compat=Enterprise)":
		return "dbip", "enterprise", true
	default:
		return "", "", false
	}
}

func probeIPinfoSchema(raw *maxminddb.Reader) (hasCountry, hasCity, hasASN bool) {
	if raw == nil {
		return false, false, false
	}
	for _, sample := range []string{"8.8.8.8", "1.1.1.1", "45.33.32.156", "138.201.81.199"} {
		addr := netip.MustParseAddr(sample)
		res := raw.Lookup(addr)
		if !res.Found() {
			continue
		}
		var rec ipinfoRecord
		if res.Decode(&rec) != nil {
			continue
		}
		if rec.CountryCode != "" {
			hasCountry = true
		}
		if rec.City != "" || rec.Region != "" {
			hasCity = true
		}
		if rec.ASN != "" || rec.ASName != "" {
			hasASN = true
		}
	}
	return hasCountry, hasCity, hasASN
}

func openGeoWorld(path string) (*geoWorldReader, string) {
	if path == "" {
		return nil, "not_configured"
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 5 || info.Size() > maxGeoDBBytes {
		return nil, "unavailable"
	}
	db, err := geoip2.Open(path)
	if err == nil {
		meta := db.Metadata()
		provider, prec, isEnt, isDBIP, ok := classifyWorldMMDBType(meta.DatabaseType)
		if meta.IPVersion != 6 || !ok {
			_ = db.Close()
			return nil, "unsupported"
		}
		return &geoWorldReader{
			geoip:     db,
			dbType:    meta.DatabaseType,
			provider:  provider,
			precision: prec,
			isEnt:     isEnt,
			isDBIP:    isDBIP,
			dbDate:    geoDate(time.Unix(int64(meta.BuildEpoch), 0)),
			fileSize:  info.Size(),
		}, "ready"
	}
	// Fallback to raw maxminddb for IPinfo flat-schema MMDB files (ipinfo_core / ipinfo_city / ipinfo_lite).
	raw, rawErr := maxminddb.Open(path)
	if rawErr != nil {
		return nil, "unavailable"
	}
	meta := raw.Metadata
	lowerType := strings.ToLower(meta.DatabaseType)
	hasCountry, hasCity, _ := probeIPinfoSchema(raw)
	if meta.IPVersion != 6 || (!strings.Contains(lowerType, "ipinfo") && !hasCountry) {
		_ = raw.Close()
		return nil, "unsupported"
	}
	prec := "country_only"
	if hasCity || strings.Contains(lowerType, "city") || strings.Contains(lowerType, "core") || strings.Contains(lowerType, "plus") {
		prec = "high"
	}
	dbType := meta.DatabaseType
	if dbType == "" {
		dbType = "IPinfo-MMDB"
	}
	return &geoWorldReader{
		raw:       raw,
		dbType:    dbType,
		provider:  "ipinfo",
		precision: prec,
		isIPinfo:  true,
		dbDate:    geoDate(time.Unix(int64(meta.BuildEpoch), 0)),
		fileSize:  info.Size(),
	}, "ready"
}

func openGeoASN(path string) (*geoASNReader, string) {
	if path == "" {
		return nil, "not_configured"
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() < 5 || info.Size() > maxGeoDBBytes {
		return nil, "unavailable"
	}
	db, err := geoip2.Open(path)
	if err == nil {
		meta := db.Metadata()
		provider, mode, ok := classifyASNMMDBType(meta.DatabaseType)
		if meta.IPVersion != 6 || !ok {
			_ = db.Close()
			return nil, "unsupported"
		}
		return &geoASNReader{
			geoip:    db,
			dbType:   meta.DatabaseType,
			provider: provider,
			mode:     mode,
			dbDate:   geoDate(time.Unix(int64(meta.BuildEpoch), 0)),
			fileSize: info.Size(),
		}, "ready"
	}
	raw, rawErr := maxminddb.Open(path)
	if rawErr != nil {
		return nil, "unavailable"
	}
	meta := raw.Metadata
	lowerType := strings.ToLower(meta.DatabaseType)
	_, _, hasASN := probeIPinfoSchema(raw)
	if meta.IPVersion != 6 || (!strings.Contains(lowerType, "ipinfo") && !hasASN) {
		_ = raw.Close()
		return nil, "unsupported"
	}
	dbType := meta.DatabaseType
	if dbType == "" {
		dbType = "IPinfo-ASN"
	}
	return &geoASNReader{
		raw:      raw,
		dbType:   dbType,
		provider: "ipinfo",
		mode:     "ipinfo",
		dbDate:   geoDate(time.Unix(int64(meta.BuildEpoch), 0)),
		fileSize: info.Size(),
	}, "ready"
}

type resolvedGeoPaths struct {
	world, asn, china4, china6                         string
	worldManaged, asnManaged, china4Managed, china6Managed bool
}

func managedIPGeoDir(s Settings) string {
	if strings.TrimSpace(s.ControlDB) == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(s.ControlDB), "ip-geo")
}

func resolveGeoPaths(s Settings) resolvedGeoPaths {
	return resolveGeoPathsWithOverride(s, managedIPGeoOverrideEnabled(s))
}

func resolveGeoPathsWithOverride(s Settings, managedOverride bool) resolvedGeoPaths {
	res := resolvedGeoPaths{
		world:  strings.TrimSpace(s.IPGeoWorldMMDB),
		asn:    strings.TrimSpace(s.IPGeoASNMMDB),
		china4: strings.TrimSpace(s.IPGeoChinaIPv4),
		china6: strings.TrimSpace(s.IPGeoChinaIPv6),
	}
	dir := managedIPGeoDir(s)
	if dir == "" {
		return res
	}
	pickManaged := func(explicit, candidate string) (string, bool) {
		if exists(candidate) {
			if explicit == "" || managedOverride {
				return candidate, true
			}
		}
		return explicit, false
	}
	res.world, res.worldManaged = pickManaged(res.world, filepath.Join(dir, "world.mmdb"))
	res.asn, res.asnManaged = pickManaged(res.asn, filepath.Join(dir, "asn.mmdb"))
	cn4Managed := filepath.Join(dir, "china_ipv4.ipdb")
	cn6Managed := filepath.Join(dir, "china_ipv6.ipdb")
	res.china4, res.china4Managed = pickManaged(res.china4, cn4Managed)
	if exists(cn6Managed) {
		res.china6, res.china6Managed = pickManaged(res.china6, cn6Managed)
	} else if exists(cn4Managed) {
		// Single dual-stack managed China IPDB serves both IPv4 & IPv6 with one load.
		res.china6, res.china6Managed = pickManaged(res.china6, cn4Managed)
	}
	return res
}

func loadConnectionGeo(s Settings) *connectionGeo {
	paths := resolveGeoPaths(s)
	if paths.world == "" && paths.asn == "" && paths.china4 == "" && paths.china6 == "" {
		return nil
	}
	g := &connectionGeo{
		worldManaged:  paths.worldManaged,
		asnManaged:    paths.asnManaged,
		china4Managed: paths.china4Managed,
		china6Managed: paths.china6Managed,
	}
	g.world, g.worldStatus = openGeoWorld(paths.world)
	if g.world != nil {
		g.worldDate = g.world.dbDate
		g.worldType = g.world.dbType
		g.worldPrec = g.world.precision
		g.worldSize = g.world.fileSize
	} else {
		g.worldPrec = "none"
	}
	g.asn, g.asnStatus = openGeoASN(paths.asn)
	if g.asn != nil {
		g.asnDate = g.asn.dbDate
		g.asnType = g.asn.dbType
		g.asnPrec = "asn"
		g.asnSize = g.asn.fileSize
	} else {
		g.asnPrec = "none"
	}
	cached := map[string]*ipdb.City{}
	cachedSizes := map[string]int64{}
	budget := int64(maxGeoDBBytes)
	load := func(path string, v4 bool) (*ipdb.City, string, int64) {
		if path == "" {
			return nil, "not_configured", 0
		}
		db := cached[path]
		size := cachedSizes[path]
		if db == nil {
			var err error
			db, size, err = readGeoIPDB(path, budget)
			if err != nil {
				return nil, "unavailable", 0
			}
			budget -= size
			cached[path] = db
			cachedSizes[path] = size
		}
		if (v4 && !db.IsIPv4()) || (!v4 && !db.IsIPv6()) {
			return nil, "unsupported", 0
		}
		return db, "ready", size
	}
	g.china4, g.china4Status, g.china4Size = load(paths.china4, true)
	g.china6, g.china6Status, g.china6Size = load(paths.china6, false)
	if g.china4 != nil {
		g.china4Date = geoDate(g.china4.BuildTime())
		g.china4Prec = "high"
		if g.china4.IsIPv6() {
			g.china4Type = "IPDB-DualStack"
		} else {
			g.china4Type = "IPDB-IPv4"
		}
	} else {
		g.china4Prec = "none"
	}
	if g.china6 != nil {
		g.china6Date = geoDate(g.china6.BuildTime())
		g.china6Prec = "high"
		if g.china6.IsIPv4() {
			g.china6Type = "IPDB-DualStack"
		} else {
			g.china6Type = "IPDB-IPv6"
		}
	} else {
		g.china6Prec = "none"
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
		g.world.close()
		g.world = nil
	}
	if g.asn != nil {
		g.asn.close()
		g.asn = nil
	}
	g.china4, g.china6 = nil, nil
}

func (g *connectionGeo) lookupLocked(addr netip.Addr) ipLocation {
	return chooseIPLocationWithASN(addr, func(a netip.Addr) ipLocation {
		return readWorldMMDB(g.world, a)
	}, func(a netip.Addr) ipLocation {
		if a.Is4() {
			return readIPDB(g.china4, a)
		}
		return readIPDB(g.china6, a)
	}, func(a netip.Addr) (uint, string, string) {
		return readASNMMDB(g.asn, a)
	})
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
	loc := g.lookupLocked(addr)
	g.mu.RUnlock()
	return loc.label()
}

func (g *connectionGeo) lookupNetworkLabel(raw string) string {
	if g == nil {
		return ""
	}
	addr := connectionIP(raw)
	if !publicGeoIP(addr) {
		return ""
	}
	g.mu.RLock()
	loc := g.lookupLocked(addr)
	g.mu.RUnlock()
	return loc.networkLabel()
}

func (g *connectionGeo) annotate(report M) {
	if g == nil {
		return
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	report["ip_geolocation"] = M{
		"world": g.worldStatus, "asn": g.asnStatus, "china_ipv4": g.china4Status, "china_ipv6": g.china6Status,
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
		loc := g.lookupLocked(addr)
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
	return g.lookupLocked(addr)
}

func (g *connectionGeo) statusMap() M {
	if g == nil {
		return M{"world": "not_configured", "asn": "not_configured", "china_ipv4": "not_configured", "china_ipv6": "not_configured"}
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return M{"world": g.worldStatus, "asn": g.asnStatus, "china_ipv4": g.china4Status, "china_ipv6": g.china6Status}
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
	snapshot["ip_geolocation"] = M{
		"world": g.worldStatus, "asn": g.asnStatus, "china_ipv4": g.china4Status, "china_ipv6": g.china6Status,
	}
	seen := map[netip.Addr]ipLocation{}
	find := func(raw string) M {
		addr := connectionIP(raw)
		if !publicGeoIP(addr) {
			return nil
		}
		if cached, ok := seen[addr]; ok {
			return cached.response()
		}
		loc := g.lookupLocked(addr)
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
	return c.ipGeoSettingsWithUpdater(c.loadIPGeoUpdaterConfig())
}

func (c *Control) ipGeoSettingsWithUpdater(cfg storedIPGeoUpdaterConfig) M {
	g := c.geo()
	paths := resolveGeoPathsWithOverride(c.Settings, cfg.ManagedOverride)
	worldCfg := paths.world != ""
	asnCfg := paths.asn != ""
	cn4Cfg := paths.china4 != ""
	cn6Cfg := paths.china6 != ""
	updater := formatIPGeoUpdaterView(cfg)
	dbInfo := func(status string, configured bool, date, dbType, prec string, managed bool, size int64) M {
		if prec == "" {
			prec = "none"
		}
		return M{
			"status":          status,
			"configured":      configured,
			"database_date":   date,
			"database_type":   dbType,
			"precision":       prec,
			"managed":         managed,
			"file_size_bytes": size,
		}
	}
	if g == nil {
		return M{
			"enabled":     false,
			"world":       dbInfo("not_configured", worldCfg, "", "", "none", paths.worldManaged, 0),
			"asn":         dbInfo("not_configured", asnCfg, "", "", "none", paths.asnManaged, 0),
			"china_ipv4":  dbInfo("not_configured", cn4Cfg, "", "", "none", paths.china4Managed, 0),
			"china_ipv6":  dbInfo("not_configured", cn6Cfg, "", "", "none", paths.china6Managed, 0),
			"reloaded_at": nil,
			"updater":     updater,
		}
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	enabled := g.worldStatus == "ready" || g.asnStatus == "ready" || g.china4Status == "ready" || g.china6Status == "ready"
	var reloaded any
	if g.reloadedAt != "" {
		reloaded = g.reloadedAt
	}
	return M{
		"enabled":     enabled,
		"world":       dbInfo(g.worldStatus, worldCfg, g.worldDate, g.worldType, g.worldPrec, g.worldManaged, g.worldSize),
		"asn":         dbInfo(g.asnStatus, asnCfg, g.asnDate, g.asnType, g.asnPrec, g.asnManaged, g.asnSize),
		"china_ipv4":  dbInfo(g.china4Status, cn4Cfg, g.china4Date, g.china4Type, g.china4Prec, g.china4Managed, g.china4Size),
		"china_ipv6":  dbInfo(g.china6Status, cn6Cfg, g.china6Date, g.china6Type, g.china6Prec, g.china6Managed, g.china6Size),
		"reloaded_at": reloaded,
		"updater":     updater,
	}
}

func (c *Control) ReloadIPGeo(actor, key string) M {
	fresh := loadConnectionGeo(c.Settings)
	connectionGeoSwapMu.Lock()
	old := c.connectionGeo
	c.connectionGeo = fresh
	connectionGeoSwapMu.Unlock()
	if old != nil {
		// Delay closing old readers briefly so in-flight HTTP/CSV queries using old pointers complete cleanly.
		go func(stale *connectionGeo) {
			time.Sleep(5 * time.Second)
			stale.close()
		}(old)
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
				if netLbl := loc.networkLabel(); netLbl != "" {
					if label != "" {
						label += " · " + netLbl
					} else {
						label = netLbl
					}
				}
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
