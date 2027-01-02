// Package geoip provides offline MaxMind MMDB, DB-IP, IPinfo, IPIP IPDB,
// GeoCN, and ip2region XDB dual-stack IP geolocation with zero database or HTTP dependencies.
package geoip

import (
	"fmt"
	"net/netip"
	"os"
	"sbctl/internal/kernel"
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
	Provider  string // "maxmind" | "dbip" | "ipinfo"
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
	Provider string // "maxmind" | "dbip" | "ipinfo"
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

type M = kernel.M
func now() string          { return kernel.Now() }
func str(v any) string     { return kernel.Str(v) }
func mapping(v any) M      { return kernel.Mapping(v) }
func array(v any) []any                 { return kernel.Array(v) }
func contains(a []string, s string) bool { return kernel.Contains(a, s) }

type Paths struct {
	World, ASN, China4, China6                         string
	WorldManaged, ASNManaged, China4Managed, China6Managed bool
}

type Engine struct {
	mu                                                     sync.RWMutex
	world                                                  *geoWorldReader
	asnReader                                              *geoASNReader
	china4, china6                                         *geoChinaReader
	WorldStatus, ASNStatus, China4Status, China6Status     string
	WorldDate, ASNDate, China4Date, China6Date             string
	WorldType, ASNType, China4Type, China6Type             string
	WorldPrec, ASNPrec, China4Prec, China6Prec             string
	WorldSize, ASNSize, China4Size, China6Size             int64
	WorldManaged, ASNManaged, China4Managed, China6Managed bool
	ReloadedAt                                             string
}

type Location struct {
	Provider, CountryCode, Country, Subdivision, City, District string
	ISP, ASOrg                                                  string
	ASN                                                         uint
	IsAnycast                                                   bool
	Radius                                                      uint16
	DatabaseDate                                                string
}

type ipLookup func(netip.Addr) Location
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
	if !addr.IsValid() || addr.Zone() != "" {
		return false
	}
	addr = addr.Unmap()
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

func mmdbCityToLocation(row *geoip2.City, dbDate string) Location {
	return mmdbCityToLocationWithOptions(row, "maxmind", false, dbDate)
}

func mmdbCityToLocationWithOptions(row *geoip2.City, provider string, isDBIP bool, dbDate string) Location {
	if row == nil {
		return Location{}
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
		return Location{}
	}
	if provider == "" {
		provider = "maxmind"
	}
	loc := Location{
		Provider: provider, CountryCode: code, Country: country,
		IsAnycast: row.Traits.IsAnycast,
		Radius:    row.Location.AccuracyRadius, DatabaseDate: dbDate,
	}
	// Never attach Subdivision/city for Anycast records or RegisteredCountry-only fallbacks.
	if fromPrimary && !row.Traits.IsAnycast {
		if len(row.Subdivisions) > 0 {
			loc.Subdivision = geoNames(row.Subdivisions[0].Names)
		}
		// DB-IP City MMDBs always report AccuracyRadius=0, so honor populated cities directly.
		// MaxMind City MMDBs provide AccuracyRadius; allow up to 250 km so accurate metro
		// regions (e.g. Tokyo / US West / EU ~200 km) retain cities while suppressing 500-1000 km
		// country-centroid fallbacks and radius=0 records.
		if isDBIP || (loc.Radius > 0 && loc.Radius <= 250) {
			loc.City = geoNames(row.City.Names)
		}
	}
	return loc
}

func mmdbEnterpriseToLocation(row *geoip2.Enterprise, provider string, isDBIP bool, dbDate string) Location {
	if row == nil {
		return Location{}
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
		return Location{}
	}
	if provider == "" {
		provider = "maxmind"
	}
	loc := Location{
		Provider:     provider,
		CountryCode:  code,
		Country:      country,
		ISP:          geoShortText(row.Traits.ISP, 64),
		ASOrg:        geoShortText(row.Traits.AutonomousSystemOrganization, 80),
		ASN:          row.Traits.AutonomousSystemNumber,
		IsAnycast:    row.Traits.IsAnycast,
		Radius:       row.Location.AccuracyRadius,
		DatabaseDate: dbDate,
	}
	if loc.ASOrg == "" {
		loc.ASOrg = geoShortText(row.Traits.Organization, 80)
	}
	if fromPrimary && !row.Traits.IsAnycast {
		if len(row.Subdivisions) > 0 {
			loc.Subdivision = geoNames(row.Subdivisions[0].Names)
		}
		if isDBIP || (loc.Radius > 0 && loc.Radius <= 250) {
			loc.City = geoNames(row.City.Names)
		}
	}
	return loc
}

func ipinfoToLocation(rec ipinfoRecord, dbDate string) Location {
	code := strings.ToUpper(geoText(rec.CountryCode))
	if code == "" || code == "PRIVATE" || code == "LAN" {
		return Location{}
	}
	loc := Location{
		Provider:     "ipinfo",
		CountryCode:  code,
		Country:      geoText(rec.Country),
		ASN:          parseASNString(rec.ASN),
		ASOrg:        geoShortText(rec.ASName, 80),
		IsAnycast:    rec.Anycast,
		DatabaseDate: dbDate,
	}
	if !rec.Anycast {
		loc.Subdivision = geoText(rec.Region)
		loc.City = geoText(rec.City)
	}
	return loc
}

func readWorldMMDB(w *geoWorldReader, addr netip.Addr) Location {
	if w == nil {
		return Location{}
	}
	if w.isIPinfo && w.raw != nil {
		var rec ipinfoRecord
		res := w.raw.Lookup(addr)
		if !res.Found() || res.Decode(&rec) != nil {
			return Location{}
		}
		return ipinfoToLocation(rec, w.dbDate)
	}
	if w.geoip == nil {
		return Location{}
	}
	if w.isEnt {
		row, err := w.geoip.Enterprise(addr)
		if err != nil || row == nil {
			return Location{}
		}
		return mmdbEnterpriseToLocation(row, w.Provider, w.isDBIP, w.dbDate)
	}
	row, err := w.geoip.City(addr)
	if err != nil || row == nil {
		return Location{}
	}
	return mmdbCityToLocationWithOptions(row, w.Provider, w.isDBIP, w.dbDate)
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

func readIPDB(db *ipdb.City, addr netip.Addr) (loc Location) {
	// An operator-supplied file must never interrupt an otherwise valid connection report.
	defer func() {
		if recover() != nil {
			loc = Location{}
		}
	}()
	if db == nil {
		return Location{}
	}
	language := "CN"
	if !slices.Contains(db.Languages(), language) {
		language = "EN"
	}
	raw, err := db.FindMap(addr.String(), language)
	if err != nil {
		return Location{}
	}
	country, Subdivision, city := geoText(raw["country_name"]), geoText(raw["region_name"]), geoText(raw["city_name"])
	district := geoText(raw["district_name"])
	isp := geoShortText(raw["isp_domain"], 36)
	owner := geoShortText(raw["owner_domain"], 44)
	if isp == "" {
		isp = owner
	} else if owner != "" && !redundantDomesticToken(isp, owner) {
		isp = geoShortText(isp+" · "+owner, 64)
	}
	code := strings.ToUpper(geoText(raw["country_code"]))
	if code == "" {
		code = strings.ToUpper(geoText(raw["country_code3"]))
	}
	if (code != "" && code != "CN" && code != "CHN") || (code == "" && !mainlandName(country)) ||
		(country != "" && !mainlandName(country)) || nonMainlandRegion(Subdivision, city) {
		return Location{}
	}
	if sameAdminDivision(district, city) || sameAdminDivision(district, Subdivision) {
		district = ""
	}
	return Location{
		Provider: "ipip", CountryCode: "CN", Country: "中国", Subdivision: Subdivision,
		City: city, District: district, ISP: isp, DatabaseDate: geoDate(db.BuildTime()),
	}
}

func chooseIPLocation(addr netip.Addr, world, mainland ipLookup) Location {
	return chooseIPLocationWithASN(addr, world, mainland, nil)
}

func chooseIPLocationWithASN(addr netip.Addr, world, mainland ipLookup, asnFn asnLookup) Location {
	if !publicGeoIP(addr) {
		return Location{}
	}
	outside := world(addr)
	var chosen Location
	if (outside.CountryCode != "" && outside.CountryCode != "CN") || nonMainlandRegion(outside.Subdivision, outside.City) {
		chosen = outside
	} else {
		domestic := mainland(addr)
		if domestic.CountryCode == "CN" && (outside.CountryCode == "" ||
			domestic.City != "" || domestic.District != "" || (outside.City == "" && domestic.Subdivision != "")) {
			chosen = domestic
			// Preserve ASN/ASOrg if the global enterprise/IPinfo reader already resolved them.
			if chosen.ASN == 0 && outside.ASN > 0 {
				chosen.ASN = outside.ASN
			}
			if chosen.ASOrg == "" && outside.ASOrg != "" {
				chosen.ASOrg = outside.ASOrg
			}
			if chosen.ISP == "" && outside.ISP != "" {
				chosen.ISP = outside.ISP
			}
		} else {
			chosen = outside
			// Even when MaxMind keeps a narrow-radius CN city, attach concise domestic ISP/district when available.
			if domestic.CountryCode == "CN" {
				if chosen.ISP == "" && domestic.ISP != "" {
					chosen.ISP = domestic.ISP
				}
				if chosen.District == "" && domestic.District != "" && sameAdminDivision(chosen.City, domestic.City) {
					chosen.District = domestic.District
				}
			}
		}
	}
	if asnFn != nil {
		asn, ASOrg, isp := asnFn(addr)
		if chosen.ASN == 0 && asn > 0 {
			chosen.ASN = asn
		}
		if chosen.ASOrg == "" && ASOrg != "" {
			chosen.ASOrg = ASOrg
		}
		if chosen.ISP == "" && isp != "" && !strings.EqualFold(isp, chosen.ASOrg) {
			chosen.ISP = isp
		}
	}
	return chosen
}

func adminDivisionType(s string) (base string, level int) {
	// level: 1 = province/autonomous region, 2 = city/municipality, 3 = SAR, 0 = bare
	for _, suf := range []string{"壮族自治区", "回族自治区", "维吾尔自治区", "自治区", "省"} {
		if trimmed := strings.TrimSuffix(s, suf); trimmed != s && trimmed != "" {
			return trimmed, 1
		}
	}
	if trimmed := strings.TrimSuffix(s, "特别行政区"); trimmed != s && trimmed != "" {
		return trimmed, 3
	}
	if trimmed := strings.TrimSuffix(s, "市"); trimmed != s && trimmed != "" {
		return trimmed, 2
	}
	return s, 0
}

func sameAdminDivision(a, b string) bool {
	a, b = strings.TrimSpace(a), strings.TrimSpace(b)
	if a == "" || b == "" {
		return false
	}
	if strings.EqualFold(a, b) {
		return true
	}
	baseA, lvlA := adminDivisionType(a)
	baseB, lvlB := adminDivisionType(b)
	// Never collapse distinct administrative levels such as 吉林省 vs 吉林市.
	if (lvlA == 1 && lvlB == 2) || (lvlA == 2 && lvlB == 1) {
		return false
	}
	return strings.EqualFold(baseA, baseB)
}

func normalizeCarrierToken(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.TrimPrefix(s, "中国")
	return s
}

func redundantDomesticToken(existing, candidate string) bool {
	e := normalizeCarrierToken(existing)
	c := normalizeCarrierToken(candidate)
	if e == "" || c == "" {
		return true
	}
	if e == c {
		return true
	}
	// If existing already carries a more specific phrase containing candidate (e.g. "腾讯云" vs "腾讯")
	if strings.Contains(e, c) {
		return true
	}
	return false
}

func mergeDomesticISP(primary, secondary string) string {
	primary = strings.TrimSpace(primary)
	secondary = strings.TrimSpace(secondary)
	if primary == "" {
		return geoShortText(secondary, 64)
	}
	if secondary == "" {
		return geoShortText(primary, 64)
	}
	splitTokens := func(s string) []string {
		raw := strings.Split(s, "·")
		out := make([]string, 0, len(raw))
		for _, part := range raw {
			if t := strings.TrimSpace(part); t != "" {
				out = append(out, t)
			}
		}
		return out
	}
	tokens := splitTokens(primary)
	for _, cand := range splitTokens(secondary) {
		dup := false
		for _, cur := range tokens {
			if redundantDomesticToken(cur, cand) {
				dup = true
				break
			}
			// Avoid duplicating a carrier name with "中国" prefix (e.g. "电信" + "中国电信").
			if strings.TrimPrefix(strings.ToLower(cand), "中国") == strings.ToLower(cur) {
				dup = true
				break
			}
		}
		if !dup {
			tokens = append(tokens, cand)
		}
	}
	return geoShortText(strings.Join(tokens, " · "), 64)
}

func cnPrecisionScore(l Location) int {
	score := 0
	if l.District != "" {
		score += 4
	}
	if l.City != "" && !sameAdminDivision(l.City, l.Subdivision) {
		score += 2
	}
	if l.Subdivision != "" {
		score += 1
	}
	return score
}

func sameCNLocality(a, b Location) bool {
	if a.Subdivision != "" && b.Subdivision != "" && !sameAdminDivision(a.Subdivision, b.Subdivision) {
		return false
	}
	cityA := a.City
	if sameAdminDivision(cityA, a.Subdivision) {
		cityA = ""
	}
	cityB := b.City
	if sameAdminDivision(cityB, b.Subdivision) {
		cityB = ""
	}
	if cityA != "" && cityB != "" {
		return sameAdminDivision(cityA, cityB)
	}
	if cityA == "" && cityB == "" {
		return a.Subdivision != "" && b.Subdivision != ""
	}
	// One side is a municipality or province-only record while the other agrees on province.
	return a.Subdivision != "" && b.Subdivision != ""
}

// mergeChinaLocations fuses two domestic China IP databases (typically GeoCN.mmdb + QQWry.ipdb)
// at the field level: picks the finer administrative hierarchy (district > city > province,
// preferring GB/T 2260 GeoCN names on tie), safely supplements missing district/city only when
// both databases agree on locality, adopts canonical GeoCN division names when matching, and
// enriches carrier/access-type/cloud-owner metadata.
func mergeChinaLocations(a, b Location) Location {
	if a.CountryCode != "CN" {
		return b
	}
	if b.CountryCode != "CN" {
		return a
	}
	scoreA, scoreB := cnPrecisionScore(a), cnPrecisionScore(b)
	primary, secondary := a, b
	if scoreB > scoreA || (scoreB == scoreA && b.Provider == "geocn" && a.Provider != "geocn") {
		primary, secondary = b, a
	}
	if sameCNLocality(primary, secondary) {
		if primary.Subdivision == "" && secondary.Subdivision != "" {
			primary.Subdivision = secondary.Subdivision
		} else if secondary.Provider == "geocn" && secondary.Subdivision != "" && sameAdminDivision(primary.Subdivision, secondary.Subdivision) {
			primary.Subdivision = secondary.Subdivision
		}
		if primary.City == "" && primary.District == "" && secondary.City != "" && !sameAdminDivision(secondary.City, primary.Subdivision) {
			primary.City = secondary.City
		} else if secondary.Provider == "geocn" && secondary.City != "" && sameAdminDivision(primary.City, secondary.City) {
			primary.City = secondary.City
		}
		if primary.District == "" && secondary.District != "" &&
			!sameAdminDivision(secondary.District, primary.City) &&
			!sameAdminDivision(secondary.District, primary.Subdivision) {
			primary.District = secondary.District
		}
	}
	if primary.Subdivision == "" || secondary.Subdivision == "" || sameAdminDivision(primary.Subdivision, secondary.Subdivision) {
		primary.ISP = mergeDomesticISP(primary.ISP, secondary.ISP)
	}
	return primary
}

func (l Location) label() string {
	if l.CountryCode == "" {
		return ""
	}
	country := l.Country
	if country == "" {
		country = l.CountryCode
	}
	parts := []string{country}
	if l.Subdivision != "" && !sameAdminDivision(l.Subdivision, country) {
		parts = append(parts, l.Subdivision)
	}
	if l.City != "" && !sameAdminDivision(l.City, l.Subdivision) && !sameAdminDivision(l.City, country) {
		parts = append(parts, l.City)
	}
	if l.District != "" && !sameAdminDivision(l.District, l.City) && !sameAdminDivision(l.District, l.Subdivision) && !sameAdminDivision(l.District, country) {
		parts = append(parts, l.District)
	}
	return strings.Join(parts, " · ")
}

func (l Location) networkLabel() string {
	parts := []string{}
	if l.ISP != "" {
		parts = append(parts, l.ISP)
	}
	if l.ASN > 0 {
		asnStr := fmt.Sprintf("AS%d", l.ASN)
		if l.ASOrg != "" && !strings.EqualFold(l.ASOrg, l.ISP) {
			parts = append(parts, asnStr+" "+l.ASOrg)
		} else {
			parts = append(parts, asnStr)
		}
	} else if l.ASOrg != "" && !strings.EqualFold(l.ASOrg, l.ISP) {
		parts = append(parts, l.ASOrg)
	}
	return strings.Join(parts, " · ")
}

func (l Location) response() M {
	if l.CountryCode == "" {
		return nil
	}
	country := l.Country
	if country == "" {
		country = l.CountryCode
	}
	out := M{"source": l.Provider, "country_code": l.CountryCode, "country": country}
	if l.Subdivision != "" && !sameAdminDivision(l.Subdivision, country) {
		out["subdivision"] = l.Subdivision
	}
	if l.City != "" && !sameAdminDivision(l.City, l.Subdivision) && !sameAdminDivision(l.City, country) {
		out["city"] = l.City
	}
	if l.District != "" && !sameAdminDivision(l.District, l.City) && !sameAdminDivision(l.District, l.Subdivision) && !sameAdminDivision(l.District, country) {
		out["district"] = l.District
	}
	if l.ISP != "" {
		out["isp"] = l.ISP
	}
	if l.ASN > 0 {
		out["asn"] = l.ASN
	}
	if l.ASOrg != "" {
		out["as_org"] = l.ASOrg
	}
	if l.IsAnycast {
		out["is_anycast"] = true
	}
	if l.Radius > 0 {
		out["accuracy_radius_km"] = l.Radius
	}
	if l.DatabaseDate != "" {
		out["database_date"] = l.DatabaseDate
	}
	return out
}

const maxGeoDBBytes = 256 << 20 // Applies per file; IPDB's aggregate RAM budget is the same.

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
			Provider:  provider,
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
		Provider:  "ipinfo",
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
			Provider: provider,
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
		Provider: "ipinfo",
		mode:     "ipinfo",
		dbDate:   geoDate(time.Unix(int64(meta.BuildEpoch), 0)),
		fileSize: info.Size(),
	}, "ready"
}
func (g *Engine) close() {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.world != nil {
		g.world.close()
		g.world = nil
	}
	if g.asnReader != nil {
		g.asnReader.close()
		g.asnReader = nil
	}
	if g.china4 != nil {
		g.china4.close()
	}
	if g.china6 != nil && g.china6 != g.china4 {
		g.china6.close()
	}
	g.china4, g.china6 = nil, nil
}

func (g *Engine) lookupLocked(addr netip.Addr) Location {
	return chooseIPLocationWithASN(addr, func(a netip.Addr) Location {
		return readWorldMMDB(g.world, a)
	}, func(a netip.Addr) Location {
		if a.Is4() {
			loc4 := readChinaLocation(g.china4, a)
			if g.china6 != nil && g.china6 != g.china4 && g.china6.isIPv4() {
				loc6 := readChinaLocation(g.china6, a)
				return mergeChinaLocations(loc4, loc6)
			}
			return loc4
		}
		loc6 := readChinaLocation(g.china6, a)
		if g.china4 != nil && g.china4 != g.china6 && g.china4.isIPv6() {
			loc4 := readChinaLocation(g.china4, a)
			return mergeChinaLocations(loc6, loc4)
		}
		return loc6
	}, func(a netip.Addr) (uint, string, string) {
		return readASNMMDB(g.asnReader, a)
	})
}

func (g *Engine) lookupLabel(raw string) string {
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

func (g *Engine) lookupNetworkLabel(raw string) string {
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

func (g *Engine) annotate(report M) {
	if g == nil {
		return
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	report["ip_geolocation"] = M{
		"world": g.WorldStatus, "asn": g.ASNStatus, "china_ipv4": g.China4Status, "china_ipv6": g.China6Status,
	}
	rows, _ := report["items"].([]M)
	seen := make(map[netip.Addr]Location, len(rows)*2)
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

func (g *Engine) lookupAddr(addr netip.Addr) Location {
	if g == nil || !publicGeoIP(addr) {
		return Location{}
	}
	addr = addr.Unmap()
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.lookupLocked(addr)
}

func (g *Engine) lookupLocation(raw string) Location {
	if g == nil {
		return Location{}
	}
	addr := connectionIP(raw)
	return g.lookupAddr(addr)
}

// LookupCache memoizes IP geolocation lookups within a single report/request
// so folding country, ASN, and regional breakdowns never hits MMDB/IPDB 3-4x per IP.
type LookupCache struct {
	geo  *Engine
	locs map[netip.Addr]Location
}

func NewLookupCache(geo *Engine) *LookupCache {
	if geo == nil {
		return nil
	}
	return &LookupCache{geo: geo, locs: make(map[netip.Addr]Location, 128)}
}

func (c *LookupCache) lookupAddr(addr netip.Addr) Location {
	if c == nil || c.geo == nil || !publicGeoIP(addr) {
		return Location{}
	}
	if loc, ok := c.locs[addr]; ok {
		return loc
	}
	loc := c.geo.lookupAddr(addr)
	c.locs[addr] = loc
	return loc
}

func (g *Engine) statusMap() M {
	if g == nil {
		return M{"world": "not_configured", "asn": "not_configured", "china_ipv4": "not_configured", "china_ipv6": "not_configured"}
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return M{"world": g.WorldStatus, "asn": g.ASNStatus, "china_ipv4": g.China4Status, "china_ipv6": g.China6Status}
}

func (g *Engine) annotateNode(node M) {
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

func (g *Engine) annotateNodes(nodes []M) {
	if g == nil || len(nodes) == 0 {
		return
	}
	for _, n := range nodes {
		g.annotateNode(n)
	}
}

const MaxGeoDBBytes = maxGeoDBBytes

type IPInfoRecord = ipinfoRecord
type GeoChinaReader = geoChinaReader

func Open(paths Paths) *Engine {
	if paths.World == "" && paths.ASN == "" && paths.China4 == "" && paths.China6 == "" {
		return nil
	}
	g := &Engine{
		WorldManaged:  paths.WorldManaged,
		ASNManaged:    paths.ASNManaged,
		China4Managed: paths.China4Managed,
		China6Managed: paths.China6Managed,
	}
	g.world, g.WorldStatus = openGeoWorld(paths.World)
	if g.world != nil {
		g.WorldDate = g.world.dbDate
		g.WorldType = g.world.dbType
		g.WorldPrec = g.world.precision
		g.WorldSize = g.world.fileSize
	} else {
		g.WorldPrec = "none"
	}
	g.asnReader, g.ASNStatus = openGeoASN(paths.ASN)
	if g.asnReader != nil {
		g.ASNDate = g.asnReader.dbDate
		g.ASNType = g.asnReader.dbType
		g.ASNPrec = "asn"
		g.ASNSize = g.asnReader.fileSize
	} else {
		g.ASNPrec = "none"
	}
	cached := map[string]*geoChinaReader{}
	budget := int64(maxGeoDBBytes)
	load := func(path string, v4 bool) (*geoChinaReader, string, int64) {
		if path == "" {
			return nil, "not_configured", 0
		}
		db := cached[path]
		if db == nil {
			var err error
			db, err = openGeoChina(path, budget)
			if err != nil {
				return nil, "unavailable", 0
			}
			budget -= db.size
			cached[path] = db
		}
		if (v4 && !db.isIPv4()) || (!v4 && !db.isIPv6()) {
			return nil, "unsupported", 0
		}
		return db, "ready", db.size
	}
	g.china4, g.China4Status, g.China4Size = load(paths.China4, true)
	g.china6, g.China6Status, g.China6Size = load(paths.China6, false)
	for _, db := range cached {
		if db != g.china4 && db != g.china6 {
			db.close()
		}
	}
	if g.china4 != nil {
		g.China4Date = g.china4.dbDate
		g.China4Prec = "high"
		g.China4Type = g.china4.dbType
	} else {
		g.China4Prec = "none"
	}
	if g.china6 != nil {
		g.China6Date = g.china6.dbDate
		g.China6Prec = "high"
		g.China6Type = g.china6.dbType
	} else {
		g.China6Prec = "none"
	}
	g.ReloadedAt = now()
	return g
}

func (g *Engine) RLock()                         { g.mu.RLock() }
func (g *Engine) RUnlock()                       { g.mu.RUnlock() }
func (g *Engine) Close()                         { g.close() }
func (g *Engine) LookupAddr(a netip.Addr) Location { return g.lookupAddr(a) }
func (g *Engine) LookupLocation(raw string) Location { return g.lookupLocation(raw) }
func (g *Engine) LookupLabel(raw string) string  { return g.lookupLabel(raw) }
func (g *Engine) LookupNetworkLabel(raw string) string { return g.lookupNetworkLabel(raw) }
func (g *Engine) Annotate(report M)              { g.annotate(report) }
func (g *Engine) AnnotateNode(node M)            { g.annotateNode(node) }
func (g *Engine) AnnotateNodes(nodes []M)        { g.annotateNodes(nodes) }
func (g *Engine) StatusMap() M                   { return g.statusMap() }
func (c *LookupCache) LookupAddr(a netip.Addr) Location { return c.lookupAddr(a) }

func (l Location) Label() string        { return l.label() }
func (l Location) NetworkLabel() string { return l.networkLabel() }
func (l Location) Response() M          { return l.response() }

// Exported pure functions for controller & test suites
const (
	XDBHeaderLen   = xdbHeaderLen
	XDBVectorCols  = xdbVectorCols
	XDBVectorBytes = xdbVectorBytes
	XDBVectorSize  = xdbVectorSize
)

func ClassifyIPAddress(a netip.Addr) string                    { return classifyIPAddress(a) }
func ConnectionIP(raw string) netip.Addr                       { return connectionIP(raw) }
func PublicGeoIP(a netip.Addr) bool                            { return publicGeoIP(a) }
func SameAdminDivision(a, b string) bool                       { return sameAdminDivision(a, b) }
func AdminDivisionType(s string) (string, int)                 { return adminDivisionType(s) }
func ResolveCNDivision(code uint32) (string, string, string)   { return resolveCNDivision(code) }
func ParseXDBChinaRegion(region, date string, isV3 bool) Location { return parseXDBChinaRegion(region, date, isV3) }
func ReadChinaLocation(r *geoChinaReader, a netip.Addr) Location { return readChinaLocation(r, a) }
func OpenGeoChina(path string, budget int64) (*geoChinaReader, error) { return openGeoChina(path, budget) }
func OpenGeoWorld(path string) (*geoWorldReader, string)       { return openGeoWorld(path) }
func OpenGeoASN(path string) (*geoASNReader, string)           { return openGeoASN(path) }
func (r *geoWorldReader) Close()                               { r.close() }
func (r *geoASNReader) Close()                                 { r.close() }
func (r *geoChinaReader) Close()                               { r.close() }

func ValidateSlotFile(slot, path string) (dbType, dbDate, precision string, size int64, err error) {
	switch slot {
	case "world":
		r, status := openGeoWorld(path)
		if status != "ready" || r == nil {
			return "", "", "", 0, fmt.Errorf("全球库校验失败（状态：%s，需双栈 MMDB）", status)
		}
		defer r.close()
		return r.dbType, r.dbDate, r.precision, r.fileSize, nil
	case "asn":
		r, status := openGeoASN(path)
		if status != "ready" || r == nil {
			return "", "", "", 0, fmt.Errorf("ASN/ISP 库校验失败（状态：%s，需双栈 ASN/ISP MMDB）", status)
		}
		defer r.close()
		return r.dbType, r.dbDate, "asn", r.fileSize, nil
	case "china_ipv4":
		db, readErr := openGeoChina(path, maxGeoDBBytes)
		if readErr != nil || db == nil {
			return "", "", "", 0, fmt.Errorf("国内 IPv4 库校验失败: %v", readErr)
		}
		defer db.close()
		if !db.isIPv4() {
			return "", "", "", 0, fmt.Errorf("该数据库不包含 IPv4 地址段")
		}
		return db.dbType, db.dbDate, "high", db.size, nil
	case "china_ipv6":
		db, readErr := openGeoChina(path, maxGeoDBBytes)
		if readErr != nil || db == nil {
			return "", "", "", 0, fmt.Errorf("国内 IPv6 库校验失败: %v", readErr)
		}
		defer db.close()
		if !db.isIPv6() {
			return "", "", "", 0, fmt.Errorf("该数据库不包含 IPv6 地址段")
		}
		return db.dbType, db.dbDate, "high", db.size, nil
	default:
		return "", "", "", 0, fmt.Errorf("未知库槽位: %s", slot)
	}
}
func SupportedWorldMMDBType(t string) bool                     { return supportedWorldMMDBType(t) }
func MMDBCityToLocation(r *geoip2.City, d string) Location     { return mmdbCityToLocation(r, d) }
func MMDBCityToLocationWithOptions(r *geoip2.City, provider string, isDBIP bool, dbDate string) Location {
	return mmdbCityToLocationWithOptions(r, provider, isDBIP, dbDate)
}
func MMDBEnterpriseToLocation(r *geoip2.Enterprise, provider string, isDBIP bool, dbDate string) Location {
	return mmdbEnterpriseToLocation(r, provider, isDBIP, dbDate)
}
func IPInfoToLocation(r ipinfoRecord, d string) Location { return ipinfoToLocation(r, d) }
func ChooseIPLocation(a netip.Addr, world, cn func(netip.Addr) Location) Location {
	return chooseIPLocation(a, world, cn)
}
func ChooseIPLocationWithASN(a netip.Addr, world, cn func(netip.Addr) Location, asnFn func(netip.Addr) (uint, string, string)) Location {
	return chooseIPLocationWithASN(a, world, cn, asnFn)
}
func MergeChinaLocations(primary, secondary Location) Location {
	return mergeChinaLocations(primary, secondary)
}

func (g *Engine) China4Reader() *GeoChinaReader {
	if g == nil {
		return nil
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.china4
}

func (g *Engine) China6Reader() *GeoChinaReader {
	if g == nil {
		return nil
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.china6
}
