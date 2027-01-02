package sbctl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	geoip2 "github.com/oschwald/geoip2-golang/v2"
)

const testCityMMDB = "testdata/ip-geo/GeoIP2-City-Test.mmdb"

// A single valid record, on both limbs of the fixture trie. The loader only
// queries these synthetic files in tests; this is not a provider database.
func writeTestCityIPDB(t *testing.T, version int, city string) string {
	t.Helper()
	record := []byte("中国\t广东\t" + city + "\tCN")
	body := make([]byte, 11+len(record))
	binary.BigEndian.PutUint32(body[:4], 2)
	binary.BigEndian.PutUint32(body[4:8], 2)
	binary.BigEndian.PutUint16(body[9:11], uint16(len(record)))
	copy(body[11:], record)
	meta, err := json.Marshal(M{
		"build": 1767225600, "ip_version": version, "node_count": 1, "total_size": len(body),
		"languages": M{"CN": 0}, "fields": []string{"country_name", "region_name", "city_name", "country_code"},
	})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	binary.BigEndian.PutUint32(buf, uint32(len(meta)))
	path := filepath.Join(t.TempDir(), "synthetic.ipdb")
	if err := os.WriteFile(path, append(append(buf, meta...), body...), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestOfflineConnectionGeoUsesActualDualStackReaders(t *testing.T) {
	t.Parallel()
	s := Settings{IPGeoWorldMMDB: testCityMMDB, IPGeoChinaIPv4: writeTestCityIPDB(t, 1, "广州"), IPGeoChinaIPv6: writeTestCityIPDB(t, 2, "深圳")}
	g := loadConnectionGeo(s)
	defer g.Close()
	items := []M{
		{"source": "[2600:1234::3]:53000", "destination_ip": "11.0.0.3", "destination": "must-not-be-resolved.test:443"},
		{"source": "100.64.1.2:1234", "destination_ip": "81.2.69.142"},          // official synthetic GB record
		{"source": "[fd7a:115c:a1e0::1]:1234", "destination_ip": "2001:218::1"}, // official synthetic JP record
		{"destination": "not-looked-up.test:443"},
		{"destination": "[::ffff:11.0.0.3]:443"}, // legacy literal and mapped IPv4
	}
	summary := M{
		"source_ips":      []M{{"name": "2600:1234::3"}, {"name": "100.64.1.2"}},
		"destination_ips": []M{{"name": "81.2.69.142"}, {"name": "2001:218::1"}},
	}
	report := M{"items": items, "summary": summary, "total": 5, "upload_bytes": "12"}
	g.Annotate(report)
	status := mapping(report["ip_geolocation"])
	if status["world"] != "ready" || status["china_ipv4"] != "ready" || status["china_ipv6"] != "ready" {
		t.Fatalf("unexpected database status %v", status)
	}
	for _, want := range []struct {
		item                        int
		field, provider, code, city string
	}{
		{0, "source_geo", "ipip", "CN", "深圳"},
		{0, "destination_geo", "ipip", "CN", "广州"},
		{1, "destination_geo", "maxmind", "GB", ""},
		{2, "destination_geo", "maxmind", "JP", ""},
		{4, "destination_geo", "ipip", "CN", "广州"},
	} {
		got := mapping(items[want.item][want.field])
		if got["source"] != want.provider || got["country_code"] != want.code || (want.city != "" && got["city"] != want.city) {
			t.Errorf("unexpected %+v: %v", want, got)
		}
	}
	if items[1]["source_geo"] != nil || items[2]["source_geo"] != nil || items[3]["destination_geo"] != nil ||
		report["total"] != 5 || report["upload_bytes"] != "12" || items[0]["destination"] != "must-not-be-resolved.test:443" {
		t.Fatalf("geo enriched a non-public address or altered the report: %v", report)
	}
	srcRanks := summary["source_ips"].([]M)
	dstRanks := summary["destination_ips"].([]M)
	if mapping(srcRanks[0]["geo"])["city"] != "深圳" || srcRanks[1]["geo"] != nil ||
		mapping(dstRanks[0]["geo"])["country_code"] != "GB" || mapping(dstRanks[1]["geo"])["country_code"] != "JP" {
		t.Fatalf("unexpected ranking geo enrichment: src=%v dst=%v", srcRanks, dstRanks)
	}
}

func TestOfflineConnectionGeoFailSoftAndCombinedIPDB(t *testing.T) {
	t.Parallel()
	if loadConnectionGeo(Settings{}) != nil {
		t.Fatal("must be opt-in")
	}
	onlyV4 := writeTestCityIPDB(t, 1, "广州")
	f := loadConnectionGeo(Settings{IPGeoWorldMMDB: filepath.Join(t.TempDir(), "missing"), IPGeoChinaIPv6: onlyV4})
	defer f.Close()
	output := M{"items": []M{{"destination_ip": "2600:1234::3"}}}
	f.Annotate(output)
	st := mapping(output["ip_geolocation"])
	if st["world"] != "unavailable" || st["china_ipv6"] != "unsupported" || output["items"].([]M)[0]["destination_geo"] != nil {
		t.Fatalf("wrong degraded state: %v", output)
	}
	both := writeTestCityIPDB(t, 3, "广州")
	d := loadConnectionGeo(Settings{IPGeoChinaIPv4: both, IPGeoChinaIPv6: both})
	defer d.Close()
	if d.China4Reader() == nil || d.China4Reader() != d.China6Reader() {
		t.Fatal("combined file should serve both families with one load")
	}
}

func TestOfflineConnectionGeoSkipsNonPublicAndRespectsConfirmedCountry(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"127.0.0.1:81", "100.100.100.100", "10.20.30.40", "192.0.2.4", "198.51.100.1",
		"203.0.113.1", "[fe80::1%eth0]:443", "fd7a:115c:a1e0::1", "2001:db8::1", "ff02::1", "3fff::1", "example.test", "::ffff:127.0.0.1"} {
		got := chooseIPLocation(connectionIP(input), func(netip.Addr) ipLocation { t.Fatal("non-public global lookup:", input); return ipLocation{} },
			func(netip.Addr) ipLocation { t.Fatal("non-public domestic lookup:", input); return ipLocation{} })
		if got.CountryCode != "" {
			t.Fatal(input, got)
		}
	}
	public := netip.MustParseAddr("11.0.0.3")
	foreign := chooseIPLocation(public, func(netip.Addr) ipLocation { return ipLocation{CountryCode: "HK"} },
		func(netip.Addr) ipLocation {
			t.Fatal("confirmed non-mainland address cannot enter IPIP")
			return ipLocation{}
		})
	if foreign.CountryCode != "HK" {
		t.Fatal(foreign)
	}
	coarse := chooseIPLocation(public, func(netip.Addr) ipLocation {
		return ipLocation{CountryCode: "CN", City: "测试市", Provider: "maxmind"}
	},
		func(netip.Addr) ipLocation {
			return ipLocation{CountryCode: "CN", Subdivision: "测试省", Provider: "ipip"}
		})
	if coarse.Provider != "maxmind" || coarse.Subdivision != "" {
		t.Fatalf("do not fabricate a cross-provider address: %+v", coarse)
	}
}

func TestOfflineConnectionGeoOnlyOnAuthorizedReport(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	c.Settings.IPGeoWorldMMDB = testCityMMDB
	c.Settings.IPGeoChinaIPv6 = writeTestCityIPDB(t, 2, "深圳")
	c.connectionGeo = loadConnectionGeo(c.Settings)
	defer c.connectionGeo.Close()

	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	s := historySnapshot(1, "2026-01-01T00:00:00Z", "12", "34")
	s.Connections = []TrafficConnection{{
		ID: "dual", InboundID: "inb_geo", Inbound: "anytls-in", InboundType: "anytls",
		Network: "tcp", Destination: "81.2.69.142:443", Source: "[2600:1234::3]:5000",
		Upload: "12", Download: "34",
		StartedAt: time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339Nano),
		ClosedAt:  time.Now().UTC().Add(-time.Minute).Format(time.RFC3339Nano),
	}}
	s.Seal()
	tr.Ingest("node_hk", s)
	h := AdminOnlyAPI(c)
	request := func(method, endpoint string, body []byte, cookie *http.Cookie) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, endpoint, bytes.NewReader(body))
		r.RemoteAddr = "127.0.0.1:1000"
		if method == "POST" {
			r.Header.Set("Origin", c.Settings.AllowedOrigins[0])
			r.Header.Set("Content-Type", "application/json")
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	endpoint := "/api/v1/traffic/connections"
	if r := request("GET", endpoint, nil, nil); r.Code != 401 {
		t.Fatal(r.Code)
	}
	login := request("POST", "/api/v1/session", []byte(`{"login_name":"admin","password":"only-a-test-password"}`), nil)
	if login.Code != 200 {
		t.Fatal(login.Code, login.Body.String())
	}
	r := request("GET", endpoint, nil, login.Result().Cookies()[0])
	if r.Code != 200 {
		t.Fatal(r.Code, r.Body.String())
	}
	body := object(r.Body.Bytes())
	items := array(body["items"])
	if len(items) != 1 || mapping(mapping(items[0])["source_geo"])["city"] != "深圳" ||
		mapping(mapping(items[0])["destination_geo"])["country_code"] != "GB" || body["upload_bytes"] != "12" {
		t.Fatal(body)
	}
	if raw := (Views{c.Settings}).TrafficConnections(nil); mapping(array(raw["items"])[0])["source_geo"] != nil {
		t.Fatal("enrichment must not be stored on the record")
	}
}

func TestMMDBAnycastFallbackCountryTypesAndMunicipalityDedup(t *testing.T) {
	t.Parallel()

	// 1. RegisteredCountry fallback (e.g. Cloudflare 1.1.1.1 / Quad9 9.9.9.9 in GeoLite2-City.mmdb)
	anycastReg := &geoip2.City{}
	anycastReg.RegisteredCountry.ISOCode = "AU"
	anycastReg.RegisteredCountry.Names.SimplifiedChinese = "澳大利亚"
	anycastReg.City.Names.SimplifiedChinese = "不应该出现的城市"
	anycastReg.Location.AccuracyRadius = 20
	got := mmdbCityToLocation(anycastReg, "2026-12-25")
	if got.CountryCode != "AU" || got.Country != "澳大利亚" || got.Subdivision != "" || got.City != "" {
		t.Fatalf("RegisteredCountry fallback must resolve country without City: %+v", got)
	}

	// 2. RepresentedCountry fallback when Country and RegisteredCountry are both empty
	rep := &geoip2.City{}
	rep.RepresentedCountry.ISOCode = "US"
	rep.RepresentedCountry.Names.SimplifiedChinese = "美国"
	got = mmdbCityToLocation(rep, "2026-12-25")
	if got.CountryCode != "US" || got.Country != "美国" || got.City != "" {
		t.Fatalf("RepresentedCountry fallback failed: %+v", got)
	}

	// 3. Primary country with Traits.IsAnycast must never attach subdivision or city
	anycastFlag := &geoip2.City{}
	anycastFlag.Country.ISOCode = "US"
	anycastFlag.Country.Names.SimplifiedChinese = "美国"
	anycastFlag.Subdivisions = []geoip2.CitySubdivision{{Names: geoip2.Names{SimplifiedChinese: "加利福尼亚州"}}}
	anycastFlag.City.Names.SimplifiedChinese = "洛杉矶"
	anycastFlag.Location.AccuracyRadius = 10
	anycastFlag.Traits.IsAnycast = true
	got = mmdbCityToLocation(anycastFlag, "2026-12-25")
	if got.CountryCode != "US" || got.Subdivision != "" || got.City != "" {
		t.Fatalf("Anycast record must never expose subdivision/city: %+v", got)
	}

	// 4. Community MMDB pseudo-codes: ignore PRIVATE/LAN, preserve service tags like CLOUDFLARE
	priv := &geoip2.City{}
	priv.Country.ISOCode = "PRIVATE"
	if got = mmdbCityToLocation(priv, "2026-12-25"); got.CountryCode != "" {
		t.Fatalf("PRIVATE pseudo-code must be ignored: %+v", got)
	}
	cf := &geoip2.City{}
	cf.Country.ISOCode = "CLOUDFLARE"
	got = mmdbCityToLocation(cf, "2026-12-25")
	if got.CountryCode != "CLOUDFLARE" || got.Response()["country"] != "CLOUDFLARE" {
		t.Fatalf("community service code handling failed: %+v", got)
	}

	// 5. Supported world MMDB database types (City, Country, Enterprise, DB-IP)
	for _, okType := range []string{
		"GeoIP2-City", "GeoLite2-City", "GeoIP2-Country", "GeoLite2-Country",
		"GeoIP2-Enterprise", "DBIP-City-Lite", "DBIP-Country-Lite", "DBIP-Country", "DBIP-Location (compat=City)",
	} {
		if !supportedWorldMMDBType(okType) {
			t.Errorf("expected %q to be supported", okType)
		}
	}
	for _, badType := range []string{"", "GeoLite2-ASN", "GeoIP2-ISP", "GeoIP2-Anonymous-IP", "GeoIP2-Domain"} {
		if supportedWorldMMDBType(badType) {
			t.Errorf("expected %q to be rejected", badType)
		}
	}

	// 6. Municipality and city-state deduplication without falsely collapsing 吉林省/吉林市
	cases := []struct {
		loc       ipLocation
		wantLabel string
		wantSub   any
		wantCity  any
	}{
		{
			ipLocation{Provider: "ipip", CountryCode: "CN", Country: "中国", Subdivision: "上海", City: "上海市"},
			"中国 · 上海", "上海", nil,
		},
		{
			ipLocation{Provider: "maxmind", CountryCode: "HK", Country: "香港", Subdivision: "香港特别行政区"},
			"香港", nil, nil,
		},
		{
			ipLocation{Provider: "maxmind", CountryCode: "SG", Country: "新加坡", City: "新加坡"},
			"新加坡", nil, nil,
		},
		{
			ipLocation{Provider: "ipip", CountryCode: "CN", Country: "中国", Subdivision: "吉林省", City: "吉林市"},
			"中国 · 吉林省 · 吉林市", "吉林省", "吉林市",
		},
	}
	for _, tc := range cases {
		if gotLabel := tc.loc.Label(); gotLabel != tc.wantLabel {
			t.Errorf("label(%+v) = %q, want %q", tc.loc, gotLabel, tc.wantLabel)
		}
		resp := tc.loc.Response()
		if resp["subdivision"] != tc.wantSub || resp["city"] != tc.wantCity {
			t.Errorf("response(%+v) = %v, want sub=%v city=%v", tc.loc, resp, tc.wantSub, tc.wantCity)
		}
	}
}

func writeRichTestCityIPDB(t *testing.T, version int, region, city, district, isp string) string {
	t.Helper()
	record := []byte("中国\t" + region + "\t" + city + "\t" + district + "\t" + isp + "\tCN")
	body := make([]byte, 11+len(record))
	binary.BigEndian.PutUint32(body[:4], 2)
	binary.BigEndian.PutUint32(body[4:8], 2)
	binary.BigEndian.PutUint16(body[9:11], uint16(len(record)))
	copy(body[11:], record)
	meta, err := json.Marshal(M{
		"build": 1767225600, "ip_version": version, "node_count": 1, "total_size": len(body),
		"languages": M{"CN": 0},
		"fields":    []string{"country_name", "region_name", "city_name", "district_name", "isp_domain", "country_code"},
	})
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 4)
	binary.BigEndian.PutUint32(buf, uint32(len(meta)))
	path := filepath.Join(t.TempDir(), "rich-synthetic.ipdb")
	if err := os.WriteFile(path, append(append(buf, meta...), body...), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestHighPrecisionDBIPEnterpriseIPinfoAndASNFusion(t *testing.T) {
	t.Parallel()

	// 1. DB-IP City MMDB reports AccuracyRadius=0; must preserve city with provider="dbip"
	dbipRow := &geoip2.City{}
	dbipRow.Country.ISOCode = "GB"
	dbipRow.Country.Names.English = "United Kingdom"
	dbipRow.Subdivisions = []geoip2.CitySubdivision{{Names: geoip2.Names{English: "England"}}}
	dbipRow.City.Names.English = "London"
	dbipRow.Location.AccuracyRadius = 0
	gotDBIP := mmdbCityToLocationWithOptions(dbipRow, "dbip", true, "2026-12-01")
	if gotDBIP.Provider != "dbip" || gotDBIP.City != "London" || gotDBIP.Subdivision != "England" {
		t.Fatalf("DB-IP City must keep city when radius=0: %+v", gotDBIP)
	}
	// Whereas MaxMind City with radius=0 must suppress city
	gotMM := mmdbCityToLocationWithOptions(dbipRow, "maxmind", false, "2026-12-01")
	if gotMM.City != "" {
		t.Fatalf("MaxMind City must suppress city when radius=0: %+v", gotMM)
	}

	// 2. GeoIP2-Enterprise extracts City + ASN + ASOrg + ISP in one lookup
	ent := &geoip2.Enterprise{}
	ent.Country.ISOCode = "DE"
	ent.Country.Names.SimplifiedChinese = "德国"
	ent.Subdivisions = []geoip2.EnterpriseSubdivision{{Names: geoip2.Names{SimplifiedChinese: "萨克森自由州"}}}
	ent.City.Names.English = "Falkenstein"
	ent.Location.AccuracyRadius = 20
	ent.Traits.AutonomousSystemNumber = 24940
	ent.Traits.AutonomousSystemOrganization = "Hetzner Online GmbH"
	ent.Traits.ISP = "Hetzner"
	gotEnt := mmdbEnterpriseToLocation(ent, "maxmind", false, "2026-12-25")
	if gotEnt.City != "Falkenstein" || gotEnt.ASN != 24940 || gotEnt.ASOrg != "Hetzner Online GmbH" || gotEnt.ISP != "Hetzner" {
		t.Fatalf("Enterprise lookup missing fields: %+v", gotEnt)
	}

	// 3. IPinfo flat MMDB schema extracts City + ASN + respects Anycast
	gotInfo := ipinfoToLocation(ipinfoRecord{
		CountryCode: "US", Country: "United States", Region: "California", City: "Fremont",
		ASN: "AS63949", ASName: "Akamai Connected Cloud", Anycast: false,
	}, "2026-12-25")
	if gotInfo.Provider != "ipinfo" || gotInfo.City != "Fremont" || gotInfo.ASN != 63949 || gotInfo.ASOrg != "Akamai Connected Cloud" {
		t.Fatalf("IPinfo lookup failed: %+v", gotInfo)
	}
	gotInfoAnycast := ipinfoToLocation(ipinfoRecord{
		CountryCode: "US", Country: "United States", Region: "California", City: "San Jose",
		ASN: "AS13335", ASName: "Cloudflare, Inc.", Anycast: true,
	}, "2026-12-25")
	if !gotInfoAnycast.IsAnycast || gotInfoAnycast.City != "" || gotInfoAnycast.Subdivision != "" || gotInfoAnycast.ASN != 13335 {
		t.Fatalf("IPinfo Anycast must drop city/region while keeping ASN: %+v", gotInfoAnycast)
	}

	// 4. Rich China IPDB (district + ISP) fused with ASN reader
	richPath := writeRichTestCityIPDB(t, 3, "广东", "深圳", "南山区", "电信")
	g := loadConnectionGeo(Settings{IPGeoChinaIPv4: richPath, IPGeoChinaIPv6: richPath})
	defer g.Close()
	loc := chooseIPLocationWithASN(netip.MustParseAddr("113.108.81.189"),
		func(netip.Addr) ipLocation { return ipLocation{Provider: "maxmind", CountryCode: "CN", Country: "中国"} },
		func(a netip.Addr) ipLocation { return readChinaLocation(g.China4Reader(), a) },
		func(netip.Addr) (uint, string, string) { return 4134, "Chinanet", "" },
	)
	if loc.District != "南山区" || loc.ISP != "电信" || loc.ASN != 4134 || loc.ASOrg != "Chinanet" {
		t.Fatalf("rich China IPDB + ASN fusion failed: %+v", loc)
	}
	if lbl := loc.Label(); lbl != "中国 · 广东 · 深圳 · 南山区" {
		t.Fatalf("unexpected label: %q", lbl)
	}
	if netLbl := loc.NetworkLabel(); netLbl != "电信 · AS4134 Chinanet" {
		t.Fatalf("unexpected networkLabel: %q", netLbl)
	}
}

func TestV25HighPrecisionIPGeoUpdaterAndAPI(t *testing.T) {
	t.Parallel()
	c := testControl(t)

	// Prepare a tar.gz containing GeoIP2-City-Test.mmdb and a .gz containing a rich dual-stack IPDB.
	mmdbBytes, err := os.ReadFile(testCityMMDB)
	if err != nil {
		t.Fatal(err)
	}
	var tarGzBuf bytes.Buffer
	gzw := gzip.NewWriter(&tarGzBuf)
	tw := tar.NewWriter(gzw)
	if err := tw.WriteHeader(&tar.Header{Name: "GeoLite2-City_20261225/GeoLite2-City.mmdb", Mode: 0644, Size: int64(len(mmdbBytes))}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(mmdbBytes); err != nil {
		t.Fatal(err)
	}
	_ = tw.Close()
	_ = gzw.Close()

	richIPDBPath := writeRichTestCityIPDB(t, 3, "广东", "深圳", "南山区", "电信")
	ipdbBytes, err := os.ReadFile(richIPDBPath)
	if err != nil {
		t.Fatal(err)
	}
	var ipdbGzBuf bytes.Buffer
	gz2 := gzip.NewWriter(&ipdbGzBuf)
	_, _ = gz2.Write(ipdbBytes)
	_ = gz2.Close()

	var seenAuth string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/world.tar.gz":
			w.WriteHeader(200)
			_, _ = w.Write(tarGzBuf.Bytes())
		case "/china.ipdb.gz":
			w.WriteHeader(200)
			_, _ = w.Write(ipdbGzBuf.Bytes())
		case "/bad.mmdb":
			w.WriteHeader(200)
			_, _ = w.Write([]byte("not-a-valid-mmdb-binary-payload-at-all"))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	c.alertWebhookTransport = srv.Client().Transport

	h := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, h)

	// 1. Save custom high-precision URLs (tar.gz world + gzipped dual-stack China IPDB)
	cfgObj := validateOpenAPI("/api/v1/settings/ip-geo/config", "post", callAPI("POST", "/api/v1/settings/ip-geo/config", M{
		"preset":               "custom_urls",
		"world_url":            srv.URL + "/world.tar.gz",
		"china_ipv4_url":       srv.URL + "/china.ipdb.gz",
		"auth_header":          "Bearer test-commercial-token",
		"auto_update":          true,
		"update_interval_days": 7,
	}, "v25-ipgeo-config-0001"))
	if !boolean(mapping(cfgObj["updater"])["has_auth_header"]) || !boolean(mapping(cfgObj["updater"])["auto_update"]) {
		t.Fatalf("updater config not persisted: %v", cfgObj["updater"])
	}

	// 2. Trigger one-click update -> downloads, unpacks tar.gz & gz, validates, atomically installs, hot-reloads!
	updObj := validateOpenAPI("/api/v1/settings/ip-geo/update", "post", callAPI("POST", "/api/v1/settings/ip-geo/update", M{}, "v25-ipgeo-update-0001"))
	if str(updObj["status"]) != "ok" {
		t.Fatalf("expected status=ok, got %v", updObj)
	}
	if seenAuth != "Bearer test-commercial-token" {
		t.Fatalf("expected auth header forwarded, got %q", seenAuth)
	}
	settings := mapping(updObj["settings"])
	if !boolean(settings["enabled"]) ||
		str(mapping(settings["world"])["status"]) != "ready" ||
		str(mapping(settings["world"])["precision"]) != "high" ||
		!boolean(mapping(settings["world"])["managed"]) ||
		str(mapping(settings["china_ipv4"])["status"]) != "ready" ||
		str(mapping(settings["china_ipv6"])["status"]) != "ready" {
		t.Fatalf("unexpected managed settings after update: %v", settings)
	}

	// 3. Lookup verifies hot-reloaded high-precision world + rich China district/ISP!
	lkObj := validateOpenAPI("/api/v1/settings/ip-geo/lookup", "post", callAPI("POST", "/api/v1/settings/ip-geo/lookup", M{"ip": "11.0.0.3"}, "v25-ipgeo-lookup-0001"))
	geo := mapping(lkObj["geo"])
	if str(geo["district"]) != "南山区" || str(geo["isp"]) != "电信" || !strings.Contains(str(lkObj["label"]), "南山区") {
		t.Fatalf("expected rich district & ISP from managed dual-stack IPDB, got %v", lkObj)
	}

	// 4. Fail-soft test: point world_url to corrupted payload -> must fail validation and KEEP existing world DB!
	validateOpenAPI("/api/v1/settings/ip-geo/config", "post", callAPI("POST", "/api/v1/settings/ip-geo/config", M{
		"preset": "custom_urls", "world_url": srv.URL + "/bad.mmdb", "china_ipv4_url": "",
	}, "v25-ipgeo-badcfg-0001"))
	badObj := validateOpenAPI("/api/v1/settings/ip-geo/update", "post", callAPI("POST", "/api/v1/settings/ip-geo/update", M{}, "v25-ipgeo-badupd-0001"))
	if str(badObj["status"]) != "failed" {
		t.Fatalf("expected status=failed for corrupted file, got %v", badObj)
	}
	// Existing working GB record from previous valid world.mmdb must still be intact!
	lkGB := validateOpenAPI("/api/v1/settings/ip-geo/lookup", "post", callAPI("POST", "/api/v1/settings/ip-geo/lookup", M{"ip": "81.2.69.142"}, "v25-ipgeo-lookup-0002"))
	if str(mapping(lkGB["geo"])["country_code"]) != "GB" {
		t.Fatalf("corrupted download must NOT wipe existing valid DB: %v", lkGB)
	}
	defer c.geo().Close()

	// 5. Scheduled auto-update cadence check
	if c.shouldRunScheduledIPGeoUpdate(time.Now()) {
		t.Fatal("should not immediately re-run right after an update")
	}
	if !c.shouldRunScheduledIPGeoUpdate(time.Now().Add(7 * time.Hour)) {
		t.Fatal("failed scheduled update should retry after 6 hours")
	}
}

func writeTestIPv6XDB(t *testing.T, startIP, endIP, region string) string {
	t.Helper()
	s16 := netip.MustParseAddr(startIP).As16()
	e16 := netip.MustParseAddr(endIP).As16()
	regionBytes := []byte(region)

	header := make([]byte, xdbHeaderLen)
	binary.LittleEndian.PutUint16(header[0:2], 3) // Structure 3.0
	binary.LittleEndian.PutUint16(header[2:4], 1) // VectorIndexPolicy
	binary.LittleEndian.PutUint32(header[4:8], uint32(time.Date(2026, 12, 20, 0, 0, 0, 0, time.UTC).Unix()))
	dataPtr := uint32(xdbHeaderLen + xdbVectorBytes)
	segPtr := dataPtr + uint32(len(regionBytes))
	binary.LittleEndian.PutUint32(header[8:12], segPtr)
	binary.LittleEndian.PutUint32(header[12:16], segPtr)
	binary.LittleEndian.PutUint16(header[16:18], 6) // IPv6
	binary.LittleEndian.PutUint16(header[18:20], 4)

	vector := make([]byte, xdbVectorBytes)
	idx := (int(s16[0])*xdbVectorCols + int(s16[1])) * xdbVectorSize
	binary.LittleEndian.PutUint32(vector[idx:], segPtr)
	binary.LittleEndian.PutUint32(vector[idx+4:], segPtr)

	seg := make([]byte, 38)
	copy(seg[0:16], s16[:])
	copy(seg[16:32], e16[:])
	binary.LittleEndian.PutUint16(seg[32:34], uint16(len(regionBytes)))
	binary.LittleEndian.PutUint32(seg[34:38], dataPtr)

	buf := make([]byte, 0, len(header)+len(vector)+len(regionBytes)+len(seg))
	buf = append(buf, header...)
	buf = append(buf, vector...)
	buf = append(buf, regionBytes...)
	buf = append(buf, seg...)

	path := filepath.Join(t.TempDir(), "test_v6.xdb")
	if err := os.WriteFile(path, buf, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestChinaDivisionResolutionAndIPv6XDBAndDefaultV6Targets(t *testing.T) {
	t.Parallel()

	// 1. Embedded GB/T 2260 administrative division lookup (province/city/district + municipalities)
	sub, city, dist := resolveCNDivision(440511)
	if sub != "广东省" || city != "汕头市" || dist != "金平区" {
		t.Fatalf("resolveCNDivision(440511) = (%q, %q, %q), want (广东省, 汕头市, 金平区)", sub, city, dist)
	}
	sub, city, dist = resolveCNDivision(310118)
	if sub != "上海市" || city != "" || dist != "青浦区" {
		t.Fatalf("resolveCNDivision(310118) = (%q, %q, %q), want (上海市, '', 青浦区)", sub, city, dist)
	}
	sub, city, dist = resolveCNDivision(419001)
	if sub != "河南省" || city != "济源市" || dist != "" {
		t.Fatalf("resolveCNDivision(419001) = (%q, %q, %q), want (河南省, 济源市, '')", sub, city, dist)
	}

	// 2. Synthetic ip2region v3 IPv6 XDB reader resolves city & ISP cleanly and rejects IPv4 slot
	xdbPath := writeTestIPv6XDB(t, "2409:8a55:4000::", "2409:8a55:40ff:ffff:ffff:ffff:ffff:ffff", "中国|广东省|汕头市|移动|CN")
	g := loadConnectionGeo(Settings{IPGeoChinaIPv6: xdbPath})
	defer g.Close()
	if g.China6Status != "ready" || g.China6Type != "ip2region-XDB-IPv6" {
		t.Fatalf("expected ip2region-XDB-IPv6 ready, got status=%q type=%q", g.China6Status, g.China6Type)
	}
	loc := g.LookupLocation("2409:8a55:40a0:b760:188a:82a9:b2be:6265")
	if loc.Provider != "ip2region" || loc.CountryCode != "CN" || loc.Subdivision != "广东省" || loc.City != "汕头市" || loc.ISP != "移动" {
		t.Fatalf("unexpected IPv6 XDB lookup result: %+v", loc)
	}
	if lbl := loc.Label(); lbl != "中国 · 广东省 · 汕头市" {
		t.Fatalf("unexpected label: %q", lbl)
	}

	// 3. Default update presets all include dedicated high-precision China IPv6 target (GeoCN.mmdb + ip2region v6 fallback)
	for _, preset := range []string{"high_precision_bundle", "dbip_high_precision", "maxmind_official"} {
		targets := buildGeoDownloadTargets(storedIPGeoUpdaterConfig{
			Preset:            preset,
			MaxMindEdition:    "geolite2",
			MaxMindAccountID:  "123",
			MaxMindLicenseKey: "key",
		}, t.TempDir(), time.Now())
		var foundV6 *geoDownloadTarget
		for i := range targets {
			if targets[i].slot == "china_ipv6" {
				foundV6 = &targets[i]
				break
			}
		}
		if foundV6 == nil || len(foundV6.urls) < 2 || !strings.Contains(foundV6.urls[0], "GeoCN.mmdb") || !strings.Contains(foundV6.urls[1], "ip2region_v6.xdb") {
			t.Fatalf("preset %q missing GeoCN + ip2region China IPv6 target: %+v", preset, foundV6)
		}
	}

	if realPath := os.Getenv("SBCTL_REAL_GEOCN_PATH"); realPath != "" {
		rg := loadConnectionGeo(Settings{IPGeoChinaIPv6: realPath})
		defer rg.Close()
		if rg.China6Status != "ready" || rg.China6Type != "GeoCN-MMDB" {
			t.Fatalf("real GeoCN load failed: status=%q type=%q", rg.China6Status, rg.China6Type)
		}
		for _, ip := range []string{
			"2409:8a55:40a0:b760:188a:82a9:b2be:6265",
			"2409:8a1e:baa1:b7a0:14b6:9ce4:ac93:5fc1",
			"240e:3b3:2e00::1",
			"240e:476::1",
			"2408:8459:100::1",
		} {
			got := rg.LookupLocation(ip)
			if got.Provider != "geocn" || got.CountryCode != "CN" || (got.City == "" && got.District == "") {
				t.Fatalf("real GeoCN failed for %s: %+v", ip, got)
			}
			t.Logf("REAL GeoCN %s => %s [%s]", ip, got.Label(), got.NetworkLabel())
		}
	}
}

func TestGeoCNMunicipalityDistrictChongqingAndRegionInference(t *testing.T) {
	t.Parallel()

	// 1. Chongqing districts must NOT expose placeholder "重庆城区" / "重庆郊县".
	sub, city, dist := resolveCNDivision(500103)
	if sub != "重庆市" || city != "" || dist != "渝中区" {
		t.Fatalf("resolveCNDivision(500103) = (%q, %q, %q), want (重庆市, '', 渝中区)", sub, city, dist)
	}

	// 2. Municipality with empty city but non-empty district must prefer GeoCN over World MMDB.
	loc := chooseIPLocationWithASN(
		netip.MustParseAddr("2409:8a1e::1"),
		func(netip.Addr) ipLocation {
			return ipLocation{Provider: "maxmind", CountryCode: "CN", Country: "中国", Subdivision: "上海"}
		},
		func(netip.Addr) ipLocation {
			return ipLocation{Provider: "geocn", CountryCode: "CN", Country: "中国", Subdivision: "上海市", District: "青浦区", ISP: "移动"}
		},
		func(netip.Addr) (uint, string, string) { return 9808, "China Mobile", "" },
	)
	if loc.Provider != "geocn" || loc.District != "青浦区" || loc.ISP != "移动" {
		t.Fatalf("municipality district from GeoCN must not be overridden by World MMDB: %+v", loc)
	}

	// 3. ip2region v2 2-letter ISP abbreviation (e.g. CT) must be preserved, while v3 trailing ISO code is stripped from ISP.
	v2 := parseXDBChinaRegion("中国|0|广东省|深圳市|CT", "2026-01-01", false)
	if v2.ISP != "CT" || v2.City != "深圳市" {
		t.Fatalf("v2 2-letter ISP must not be discarded: %+v", v2)
	}
	v3 := parseXDBChinaRegion("中国|广东省|深圳市|电信|CN", "2026-01-01", true)
	if v3.ISP != "电信" || v3.CountryCode != "CN" || v3.City != "深圳市" {
		t.Fatalf("v3 region parse mismatch: %+v", v3)
	}

	// 4. Provider brand names must NOT be misclassified by high-collision 2-letter suffixes.
	for _, brand := range []string{"vultr-edge", "linode-node", "america-01", "enterprise-gw"} {
		if code := inferRegionFromText(brand); code != "" {
			t.Fatalf("inferRegionFromText(%q) = %q, want empty", brand, code)
		}
	}
	if code := inferRegionFromText("tokyo-jp-01"); code != "jp" {
		t.Fatalf("expected jp for tokyo-jp-01, got %q", code)
	}
}

func TestHighPrecisionMultiSourceChinaFusionAndRadius(t *testing.T) {
	t.Parallel()

	// 1. sameAdminDivision supports provinces and autonomous regions without collapsing 吉林省 vs 吉林市.
	for _, tc := range []struct {
		a, b string
		want bool
	}{
		{"云南", "云南省", true},
		{"广东", "广东省", true},
		{"广西", "广西壮族自治区", true},
		{"宁夏", "宁夏回族自治区", true},
		{"新疆", "新疆维吾尔自治区", true},
		{"内蒙古", "内蒙古自治区", true},
		{"昆明", "昆明市", true},
		{"上海", "上海市", true},
		{"香港", "香港特别行政区", true},
		{"吉林省", "吉林市", false},
		{"广东", "广西", false},
	} {
		if got := sameAdminDivision(tc.a, tc.b); got != tc.want {
			t.Errorf("sameAdminDivision(%q, %q) = %v, want %v", tc.a, tc.b, got, tc.want)
		}
	}

	// 2. GeoCN district + QQWry cloud owner fusion (e.g. 上海杨浦 + 腾讯云)
	fusedCloud := mergeChinaLocations(
		ipLocation{Provider: "ipip", CountryCode: "CN", Country: "中国", Subdivision: "上海", City: "上海", ISP: "联通 · 腾讯云"},
		ipLocation{Provider: "geocn", CountryCode: "CN", Country: "中国", Subdivision: "上海市", District: "杨浦区", ISP: "联通 · 数据中心"},
	)
	if fusedCloud.Subdivision != "上海市" || fusedCloud.District != "杨浦区" || fusedCloud.ISP != "联通 · 数据中心 · 腾讯云" {
		t.Fatalf("GeoCN + QQWry cloud fusion failed: %+v", fusedCloud)
	}

	// 3. QQWry district supplements GeoCN municipality-only record while adopting canonical GeoCN province name
	fusedDist := mergeChinaLocations(
		ipLocation{Provider: "ipip", CountryCode: "CN", Country: "中国", Subdivision: "北京", City: "北京", District: "海淀区", ISP: "联通"},
		ipLocation{Provider: "geocn", CountryCode: "CN", Country: "中国", Subdivision: "北京市", ISP: "联通 · 宽带"},
	)
	if fusedDist.Subdivision != "北京市" || fusedDist.District != "海淀区" || fusedDist.ISP != "联通 · 宽带" {
		t.Fatalf("QQWry district + GeoCN canonical name fusion failed: %+v", fusedDist)
	}

	// 4. Tie in city precision prefers GeoCN canonical GB/T 2260 names + enriches owner from QQWry
	fusedTie := mergeChinaLocations(
		ipLocation{Provider: "ipip", CountryCode: "CN", Country: "中国", Subdivision: "广东", City: "深圳", ISP: "电信 · 腾讯云"},
		ipLocation{Provider: "geocn", CountryCode: "CN", Country: "中国", Subdivision: "广东省", City: "深圳市", ISP: "电信"},
	)
	if fusedTie.Subdivision != "广东省" || fusedTie.City != "深圳市" || fusedTie.ISP != "电信 · 腾讯云" {
		t.Fatalf("tie fusion failed: %+v", fusedTie)
	}

	// 5. Conflicting cities across DBs must NOT stitch district from a different city
	conflict := mergeChinaLocations(
		ipLocation{Provider: "ipip", CountryCode: "CN", Country: "中国", Subdivision: "广东", City: "广州", District: "天河区", ISP: "电信"},
		ipLocation{Provider: "geocn", CountryCode: "CN", Country: "中国", Subdivision: "广东省", City: "深圳市", ISP: "电信"},
	)
	if conflict.City != "广州" || conflict.District != "天河区" {
		t.Fatalf("expected finer record intact on conflict: %+v", conflict)
	}
	conflict2 := mergeChinaLocations(
		ipLocation{Provider: "ipip", CountryCode: "CN", Country: "中国", Subdivision: "广东", City: "深圳", District: "南山区", ISP: "电信"},
		ipLocation{Provider: "geocn", CountryCode: "CN", Country: "中国", Subdivision: "广东省", City: "广州市", District: "越秀区", ISP: "电信"},
	)
	if conflict2.City != "广州市" || conflict2.District != "越秀区" {
		t.Fatalf("expected GeoCN intact on equal-score city conflict: %+v", conflict2)
	}

	// 6. MaxMind AccuracyRadius <= 250 km preserves city (e.g. Tokyo / US West metro), >250 km suppresses
	metro := &geoip2.City{}
	metro.Country.ISOCode = "JP"
	metro.Country.Names.SimplifiedChinese = "日本"
	metro.City.Names.SimplifiedChinese = "东京"
	metro.Location.AccuracyRadius = 200
	if got := mmdbCityToLocation(metro, "2026-12-31"); got.City != "东京" {
		t.Fatalf("radius=200 must keep City: %+v", got)
	}
	metro.Location.AccuracyRadius = 500
	if got := mmdbCityToLocation(metro, "2026-12-31"); got.City != "" {
		t.Fatalf("radius=500 must suppress country-centroid City: %+v", got)
	}

	// 7. Optional real GeoCN + QQWry end-to-end fusion probe when local test fixtures are provided via env
	if qqwryPath, geocnPath := os.Getenv("SBCTL_REAL_QQWRY_PATH"), os.Getenv("SBCTL_REAL_GEOCN_PATH"); qqwryPath != "" && geocnPath != "" {
		rg := loadConnectionGeo(Settings{IPGeoChinaIPv4: qqwryPath, IPGeoChinaIPv6: geocnPath})
		defer rg.Close()
		for _, tc := range []struct {
			ip       string
			wantPart string
		}{
			{"222.172.244.80", "盘龙区"},
			{"112.92.74.12", "斗门区"},
			{"183.195.95.245", "青浦区"},
			{"114.242.248.10", "海淀区"},
			{"113.108.81.189", "腾讯云"},
			{"58.247.214.47", "杨浦区"},
			{"2409:8a55:40a0:b760:188a:82a9:b2be:6265", "金平区"},
			{"240e:476::1", "锦江区"},
		} {
			got := rg.LookupLocation(tc.ip)
			full := got.Label() + " | " + got.NetworkLabel()
			if !strings.Contains(full, tc.wantPart) {
				t.Errorf("real fusion %s => %s, missing %q", tc.ip, full, tc.wantPart)
			} else {
				t.Logf("REAL FUSION %s => %s", tc.ip, full)
			}
		}
	}
}
