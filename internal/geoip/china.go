package geoip

import (
	"bufio"
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	ipdb "github.com/ipipdotnet/ipdb-go"
	"github.com/oschwald/maxminddb-golang/v2"
)

//go:embed data/cn_divisions.txt.gz
var cnDivisionsGZ []byte

var (
	cnDivisionsOnce sync.Once
	cnDivisionsMap  map[uint32]string
)

func loadCNDivisions() map[uint32]string {
	cnDivisionsOnce.Do(func() {
		m := make(map[uint32]string, 3700)
		gz, err := gzip.NewReader(bytes.NewReader(cnDivisionsGZ))
		if err != nil {
			cnDivisionsMap = m
			return
		}
		defer gz.Close()
		sc := bufio.NewScanner(gz)
		for sc.Scan() {
			line := strings.TrimSpace(sc.Text())
			if line == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 2)
			if len(parts) != 2 {
				continue
			}
			code, err := strconv.ParseUint(strings.TrimSpace(parts[0]), 10, 32)
			if err != nil || code == 0 {
				continue
			}
			name := strings.TrimSpace(parts[1])
			if name != "" {
				m[uint32(code)] = name
			}
		}
		cnDivisionsMap = m
	})
	return cnDivisionsMap
}

func isPlaceholderCNDivision(name string) bool {
	switch strings.TrimSpace(name) {
	case "", "市辖区", "县", "省直辖县级行政区划", "自治区直辖县级行政区划", "重庆城区", "重庆郊县":
		return true
	}
	return false
}

// resolveCNDivision converts a 6-digit GB/T 2260 administrative division code
// (as stored in GeoCN.mmdb) into clean (Subdivision, city, district) names.
func resolveCNDivision(code uint32) (Subdivision, city, district string) {
	if code == 0 {
		return "", "", ""
	}
	divs := loadCNDivisions()
	provCode := (code / 10000) * 10000
	cityCode := (code / 100) * 100

	prov := geoText(divs[provCode])
	Subdivision = prov

	if cityCode != provCode {
		if c := geoText(divs[cityCode]); !isPlaceholderCNDivision(c) && !sameAdminDivision(c, prov) {
			city = c
		}
	}
	if code != cityCode && code != provCode {
		if d := geoText(divs[code]); !isPlaceholderCNDivision(d) && !sameAdminDivision(d, city) && !sameAdminDivision(d, prov) {
			if city == "" && (strings.HasSuffix(d, "市") || strings.HasSuffix(d, "州") || strings.HasSuffix(d, "盟") || strings.HasSuffix(d, "地区")) {
				// Province-administered county-level city (e.g. 济源市, 仙桃市, 石河子市)
				city = d
			} else {
				district = d
			}
		}
	}
	return Subdivision, city, district
}

// xdbReader is a zero-dependency, concurrency-safe in-memory reader for
// ip2region v2 (IPv4) and v3 (IPv4/IPv6) .xdb databases.
type xdbReader struct {
	buf       []byte
	version   uint16 // 2 or 3
	ipVersion int    // 4 or 6
	ipBytes   int    // 4 or 16
	segSize   int    // 14 or 38
	createdAt time.Time
}

const (
	xdbHeaderLen    = 256
	xdbVectorCols   = 256
	xdbVectorSize   = 8
	xdbVectorBytes  = 256 * 256 * 8
	xdbMinFileBytes = xdbHeaderLen + xdbVectorBytes + 14
)

func openXDBFromBytes(data []byte) (*xdbReader, error) {
	if len(data) < xdbMinFileBytes {
		return nil, fmt.Errorf("XDB file too small")
	}
	ver := binary.LittleEndian.Uint16(data[0:2])
	indexPolicy := binary.LittleEndian.Uint16(data[2:4])
	createdUnix := binary.LittleEndian.Uint32(data[4:8])
	startPtr := binary.LittleEndian.Uint32(data[8:12])
	endPtr := binary.LittleEndian.Uint32(data[12:16])
	fileLen := uint64(len(data))
	if indexPolicy != 1 || startPtr < xdbHeaderLen+xdbVectorBytes || endPtr < startPtr || uint64(endPtr) >= fileLen {
		return nil, fmt.Errorf("invalid XDB header pointers")
	}
	var ipVer, ipBytes, segSize int
	switch ver {
	case 2:
		ipVer, ipBytes, segSize = 4, 4, 14
	case 3:
		if ptrBytes := binary.LittleEndian.Uint16(data[18:20]); ptrBytes != 0 && ptrBytes != 4 {
			return nil, fmt.Errorf("unsupported XDB v3 pointer width %d", ptrBytes)
		}
		switch binary.LittleEndian.Uint16(data[16:18]) {
		case 4:
			ipVer, ipBytes, segSize = 4, 4, 14
		case 6:
			ipVer, ipBytes, segSize = 6, 16, 38
		default:
			return nil, fmt.Errorf("unsupported XDB v3 IP version")
		}
	default:
		return nil, fmt.Errorf("unsupported XDB version %d", ver)
	}
	if uint64(endPtr)+uint64(segSize) > fileLen {
		return nil, fmt.Errorf("truncated XDB segment index")
	}
	return &xdbReader{
		buf:       data,
		version:   ver,
		ipVersion: ipVer,
		ipBytes:   ipBytes,
		segSize:   segSize,
		createdAt: time.Unix(int64(createdUnix), 0).UTC(),
	}, nil
}

func compareXDBIPv4(bigEndianIP, littleEndianBound []byte) int {
	for i, j := 0, 3; i < 4; i, j = i+1, j-1 {
		if bigEndianIP[i] < littleEndianBound[j] {
			return -1
		}
		if bigEndianIP[i] > littleEndianBound[j] {
			return 1
		}
	}
	return 0
}

func (x *xdbReader) search(addr netip.Addr) string {
	if x == nil {
		return ""
	}
	addr = addr.Unmap()
	var key []byte
	if x.ipVersion == 4 {
		if !addr.Is4() {
			return ""
		}
		b4 := addr.As4()
		key = b4[:]
	} else {
		if !addr.Is6() {
			return ""
		}
		b16 := addr.As16()
		key = b16[:]
	}
	idx := (int(key[0])*xdbVectorCols + int(key[1])) * xdbVectorSize
	sPtr := binary.LittleEndian.Uint32(x.buf[xdbHeaderLen+idx:])
	ePtr := binary.LittleEndian.Uint32(x.buf[xdbHeaderLen+idx+4:])
	fileLen := uint64(len(x.buf))
	if sPtr == 0 || ePtr == 0 || ePtr < sPtr || uint64(ePtr)+uint64(x.segSize) > fileLen {
		return ""
	}
	low, high := uint64(0), uint64(ePtr-sPtr)/uint64(x.segSize)
	dBytes := uint64(x.ipBytes * 2)
	for low <= high {
		mid := low + (high-low)/2
		pos64 := uint64(sPtr) + mid*uint64(x.segSize)
		if pos64 < xdbHeaderLen || pos64+uint64(x.segSize) > fileLen {
			return ""
		}
		pos := int(pos64)
		var cmpStart, cmpEnd int
		if x.ipVersion == 4 {
			cmpStart = compareXDBIPv4(key, x.buf[pos:pos+4])
			if cmpStart < 0 {
				if mid == 0 {
					return ""
				}
				high = mid - 1
				continue
			}
			cmpEnd = compareXDBIPv4(key, x.buf[pos+4:pos+8])
		} else {
			cmpStart = bytes.Compare(key, x.buf[pos:pos+16])
			if cmpStart < 0 {
				if mid == 0 {
					return ""
				}
				high = mid - 1
				continue
			}
			cmpEnd = bytes.Compare(key, x.buf[pos+16:pos+32])
		}
		if cmpEnd > 0 {
			low = mid + 1
			continue
		}
		dataLen := uint64(binary.LittleEndian.Uint16(x.buf[pos+int(dBytes):]))
		dataPtr := uint64(binary.LittleEndian.Uint32(x.buf[pos+int(dBytes)+2:]))
		if dataLen == 0 || dataPtr < xdbHeaderLen || dataPtr+dataLen > fileLen {
			return ""
		}
		return string(x.buf[int(dataPtr) : int(dataPtr+dataLen)])
	}
	return ""
}

func isASCIIAlpha2Upper(s string) bool {
	return len(s) == 2 && s[0] >= 'A' && s[0] <= 'Z' && s[1] >= 'A' && s[1] <= 'Z'
}

func parseXDBChinaRegion(raw, dbDate string, isV3 bool) Location {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return Location{}
	}
	parts := strings.Split(raw, "|")
	for i := range parts {
		parts[i] = geoText(parts[i])
	}
	country := ""
	Subdivision := ""
	city := ""
	isp := ""
	code := ""
	if len(parts) >= 1 {
		country = parts[0]
	}
	if isV3 && len(parts) >= 5 && isASCIIAlpha2Upper(parts[4]) {
		// v3 format: Country|Province|City|ISP|ISO
		Subdivision = parts[1]
		city = parts[2]
		isp = geoShortText(parts[3], 48)
		code = parts[4]
	} else if len(parts) >= 5 {
		// v2 format: Country|Region|Province|City|ISP
		Subdivision = parts[2]
		city = parts[3]
		isp = geoShortText(parts[4], 48)
	} else if len(parts) == 4 {
		Subdivision = parts[1]
		city = parts[2]
		isp = geoShortText(parts[3], 48)
	} else if len(parts) == 3 {
		Subdivision = parts[1]
		city = parts[2]
	}
	if (code != "" && code != "CN") || !mainlandName(country) || nonMainlandRegion(Subdivision, city) {
		return Location{}
	}
	return Location{
		Provider:     "ip2region",
		CountryCode:  "CN",
		Country:      "中国",
		Subdivision:  Subdivision,
		City:         city,
		ISP:          isp,
		DatabaseDate: dbDate,
	}
}

type geocnRecord struct {
	DivisionCode uint32 `maxminddb:"division_code"`
	ISP          string `maxminddb:"isp"`
	NetType      string `maxminddb:"type"`
	Province     string `maxminddb:"province"`
	City         string `maxminddb:"city"`
	Districts    string `maxminddb:"districts"`
	District     string `maxminddb:"district"`
}

func probeGeoCNMMDB(raw *maxminddb.Reader) bool {
	if raw == nil {
		return false
	}
	lowerType := strings.ToLower(raw.Metadata.DatabaseType)
	if strings.Contains(lowerType, "geocn") {
		return true
	}
	// Avoid misclassifying standard MaxMind / DB-IP / IPinfo global databases as GeoCN.
	if strings.Contains(lowerType, "geolite") || strings.Contains(lowerType, "geoip") ||
		strings.Contains(lowerType, "dbip") || strings.Contains(lowerType, "ipinfo") {
		return false
	}
	for _, sample := range []string{"240e:3b3:2e00::1", "2409:8a55:40a0:b760::1", "222.172.244.80", "114.114.114.114"} {
		addr := netip.MustParseAddr(sample)
		if addr.Is6() && raw.Metadata.IPVersion != 6 {
			continue
		}
		res := raw.Lookup(addr)
		if !res.Found() {
			continue
		}
		var rec geocnRecord
		if res.Decode(&rec) == nil && (rec.DivisionCode > 0 || rec.Province != "" || rec.City != "") {
			return true
		}
	}
	return false
}

// geoChinaReader unifies domestic China high-precision offline databases across
// three formats: GeoCN (.mmdb), ip2region (.xdb v2/v3), and IPIP/QQWry (.ipdb).
type geoChinaReader struct {
	kind   string // "geocn_mmdb" | "ip2region_xdb" | "ipdb"
	mmdb   *maxminddb.Reader
	xdb    *xdbReader
	ipdb   *ipdb.City
	dbType string
	dbDate string
	size   int64
	hasV4  bool
	hasV6  bool
}

func (r *geoChinaReader) isIPv4() bool { return r != nil && r.hasV4 }
func (r *geoChinaReader) isIPv6() bool { return r != nil && r.hasV6 }

func (r *geoChinaReader) close() {
	if r == nil {
		return
	}
	if r.mmdb != nil {
		_ = r.mmdb.Close()
		r.mmdb = nil
	}
	r.xdb = nil
	r.ipdb = nil
}

func openGeoChina(path string, limit int64) (*geoChinaReader, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() < 16 || info.Size() > limit {
		return nil, fmt.Errorf("domestic geo database size or file type is unsupported")
	}
	size := info.Size()

	// 1. Try GeoCN MMDB first (fast mmap, 0 RAM copy, IPv4+IPv6 district-level).
	if raw, mmdbErr := maxminddb.Open(path); mmdbErr == nil {
		if probeGeoCNMMDB(raw) {
			hasV6 := raw.Metadata.IPVersion == 6
			dbType := "GeoCN-MMDB"
			if !hasV6 {
				dbType = "GeoCN-MMDB-IPv4"
			}
			return &geoChinaReader{
				kind:   "geocn_mmdb",
				mmdb:   raw,
				dbType: dbType,
				dbDate: geoDate(time.Unix(int64(raw.Metadata.BuildEpoch), 0)),
				size:   size,
				hasV4:  true,
				hasV6:  hasV6,
			}, nil
		}
		_ = raw.Close()
	}

	// Pre-check 16-byte header to reject unrecognized huge files before full ReadAll.
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var hdr [16]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return nil, fmt.Errorf("failed to read domestic geo database header")
	}
	xdbVer := binary.LittleEndian.Uint16(hdr[0:2])
	ipdbMetaLen := binary.BigEndian.Uint32(hdr[0:4])
	looksXDB := xdbVer == 2 || xdbVer == 3
	looksIPDB := ipdbMetaLen >= 2 && int64(4+ipdbMetaLen) < size && hdr[4] == '{'
	if !looksXDB && !looksIPDB {
		return nil, fmt.Errorf("unrecognized domestic geo database format (supported: GeoCN .mmdb, ip2region .xdb, .ipdb)")
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, fmt.Errorf("failed to seek domestic geo database")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || int64(len(data)) != size {
		return nil, fmt.Errorf("failed to read domestic geo database")
	}

	// 2. Try ip2region XDB (v2 IPv4 or v3 IPv4/IPv6).
	if looksXDB {
		if xr, xErr := openXDBFromBytes(data); xErr == nil {
			dbType := "ip2region-XDB-IPv4"
			if xr.ipVersion == 6 {
				dbType = "ip2region-XDB-IPv6"
			}
			return &geoChinaReader{
				kind:   "ip2region_xdb",
				xdb:    xr,
				dbType: dbType,
				dbDate: geoDate(xr.createdAt),
				size:   size,
				hasV4:  xr.ipVersion == 4,
				hasV6:  xr.ipVersion == 6,
			}, nil
		}
	}

	// 3. Fallback to IPIP / QQWry IPDB format.
	var cityDB *ipdb.City
	if looksIPDB {
		func() {
			defer func() {
				if recover() != nil {
					cityDB = nil
				}
			}()
			parsed, pErr := ipdb.NewCityFromBytes(data)
			if pErr == nil && parsed != nil &&
				(slices.Contains(parsed.Languages(), "CN") || slices.Contains(parsed.Languages(), "EN")) &&
				contains(parsed.Fields(), "country_name") && contains(parsed.Fields(), "city_name") {
				cityDB = parsed
			}
		}()
	}
	if cityDB == nil {
		return nil, fmt.Errorf("unrecognized domestic geo database format (supported: GeoCN .mmdb, ip2region .xdb, .ipdb)")
	}
	dbType := "IPDB-IPv4"
	if cityDB.IsIPv4() && cityDB.IsIPv6() {
		dbType = "IPDB-DualStack"
	} else if cityDB.IsIPv6() {
		dbType = "IPDB-IPv6"
	}
	return &geoChinaReader{
		kind:   "ipdb",
		ipdb:   cityDB,
		dbType: dbType,
		dbDate: geoDate(cityDB.BuildTime()),
		size:   size,
		hasV4:  cityDB.IsIPv4(),
		hasV6:  cityDB.IsIPv6(),
	}, nil
}

func readGeoCNMMDB(r *geoChinaReader, addr netip.Addr) Location {
	if r == nil || r.mmdb == nil {
		return Location{}
	}
	if addr.Is6() && !r.hasV6 {
		return Location{}
	}
	res := r.mmdb.Lookup(addr)
	if !res.Found() {
		return Location{}
	}
	var rec geocnRecord
	if err := res.Decode(&rec); err != nil {
		return Location{}
	}
	Subdivision, city, district := resolveCNDivision(rec.DivisionCode)
	if Subdivision == "" {
		Subdivision = geoText(rec.Province)
	}
	if city == "" {
		city = geoText(rec.City)
	}
	if district == "" {
		district = geoText(rec.Districts)
		if district == "" {
			district = geoText(rec.District)
		}
	}
	if nonMainlandRegion(Subdivision, city) {
		return Location{}
	}
	if sameAdminDivision(district, city) || sameAdminDivision(district, Subdivision) {
		district = ""
	}
	isp := geoShortText(rec.ISP, 36)
	netType := geoShortText(rec.NetType, 16)
	if isp != "" && netType != "" && !strings.Contains(isp, netType) {
		isp = isp + " · " + netType
	} else if isp == "" && netType != "" {
		isp = netType
	}
	if Subdivision == "" && city == "" && district == "" && isp == "" {
		return Location{}
	}
	return Location{
		Provider:     "geocn",
		CountryCode:  "CN",
		Country:      "中国",
		Subdivision:  Subdivision,
		City:         city,
		District:     district,
		ISP:          isp,
		DatabaseDate: r.dbDate,
	}
}

func readChinaLocation(r *geoChinaReader, addr netip.Addr) Location {
	if r == nil {
		return Location{}
	}
	switch r.kind {
	case "geocn_mmdb":
		return readGeoCNMMDB(r, addr)
	case "ip2region_xdb":
		if r.xdb == nil {
			return Location{}
		}
		return parseXDBChinaRegion(r.xdb.search(addr), r.dbDate, r.xdb.version >= 3)
	case "ipdb":
		return readIPDB(r.ipdb, addr)
	default:
		return Location{}
	}
}
