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
	defer g.close()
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
	g.annotate(report)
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
	defer f.close()
	output := M{"items": []M{{"destination_ip": "2600:1234::3"}}}
	f.annotate(output)
	st := mapping(output["ip_geolocation"])
	if st["world"] != "unavailable" || st["china_ipv6"] != "unsupported" || output["items"].([]M)[0]["destination_geo"] != nil {
		t.Fatalf("wrong degraded state: %v", output)
	}
	both := writeTestCityIPDB(t, 3, "广州")
	d := loadConnectionGeo(Settings{IPGeoChinaIPv4: both, IPGeoChinaIPv6: both})
	defer d.close()
	if d.china4 == nil || d.china4 != d.china6 {
		t.Fatal("combined file should serve both families with one load")
	}
}

func TestOfflineConnectionGeoSkipsNonPublicAndRespectsConfirmedCountry(t *testing.T) {
	t.Parallel()
	for _, input := range []string{"127.0.0.1:81", "100.100.100.100", "10.20.30.40", "192.0.2.4", "198.51.100.1",
		"203.0.113.1", "[fe80::1%eth0]:443", "fd7a:115c:a1e0::1", "2001:db8::1", "ff02::1", "3fff::1", "example.test", "::ffff:127.0.0.1"} {
		got := chooseIPLocation(connectionIP(input), func(netip.Addr) ipLocation { t.Fatal("non-public global lookup:", input); return ipLocation{} },
			func(netip.Addr) ipLocation { t.Fatal("non-public domestic lookup:", input); return ipLocation{} })
		if got.countryCode != "" {
			t.Fatal(input, got)
		}
	}
	public := netip.MustParseAddr("11.0.0.3")
	foreign := chooseIPLocation(public, func(netip.Addr) ipLocation { return ipLocation{countryCode: "HK"} },
		func(netip.Addr) ipLocation {
			t.Fatal("confirmed non-mainland address cannot enter IPIP")
			return ipLocation{}
		})
	if foreign.countryCode != "HK" {
		t.Fatal(foreign)
	}
	coarse := chooseIPLocation(public, func(netip.Addr) ipLocation {
		return ipLocation{countryCode: "CN", city: "测试市", provider: "maxmind"}
	},
		func(netip.Addr) ipLocation {
			return ipLocation{countryCode: "CN", subdivision: "测试省", provider: "ipip"}
		})
	if coarse.provider != "maxmind" || coarse.subdivision != "" {
		t.Fatalf("do not fabricate a cross-provider address: %+v", coarse)
	}
}

func TestOfflineConnectionGeoOnlyOnAuthorizedReport(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	c.Settings.IPGeoWorldMMDB = testCityMMDB
	c.Settings.IPGeoChinaIPv6 = writeTestCityIPDB(t, 2, "深圳")
	c.connectionGeo = loadConnectionGeo(c.Settings)
	defer c.connectionGeo.close()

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
	if got.countryCode != "AU" || got.country != "澳大利亚" || got.subdivision != "" || got.city != "" {
		t.Fatalf("RegisteredCountry fallback must resolve country without city: %+v", got)
	}

	// 2. RepresentedCountry fallback when Country and RegisteredCountry are both empty
	rep := &geoip2.City{}
	rep.RepresentedCountry.ISOCode = "US"
	rep.RepresentedCountry.Names.SimplifiedChinese = "美国"
	got = mmdbCityToLocation(rep, "2026-12-25")
	if got.countryCode != "US" || got.country != "美国" || got.city != "" {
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
	if got.countryCode != "US" || got.subdivision != "" || got.city != "" {
		t.Fatalf("Anycast record must never expose subdivision/city: %+v", got)
	}

	// 4. Community MMDB pseudo-codes: ignore PRIVATE/LAN, preserve service tags like CLOUDFLARE
	priv := &geoip2.City{}
	priv.Country.ISOCode = "PRIVATE"
	if got = mmdbCityToLocation(priv, "2026-12-25"); got.countryCode != "" {
		t.Fatalf("PRIVATE pseudo-code must be ignored: %+v", got)
	}
	cf := &geoip2.City{}
	cf.Country.ISOCode = "CLOUDFLARE"
	got = mmdbCityToLocation(cf, "2026-12-25")
	if got.countryCode != "CLOUDFLARE" || got.response()["country"] != "CLOUDFLARE" {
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
			ipLocation{provider: "ipip", countryCode: "CN", country: "中国", subdivision: "上海", city: "上海市"},
			"中国 · 上海", "上海", nil,
		},
		{
			ipLocation{provider: "maxmind", countryCode: "HK", country: "香港", subdivision: "香港特别行政区"},
			"香港", nil, nil,
		},
		{
			ipLocation{provider: "maxmind", countryCode: "SG", country: "新加坡", city: "新加坡"},
			"新加坡", nil, nil,
		},
		{
			ipLocation{provider: "ipip", countryCode: "CN", country: "中国", subdivision: "吉林省", city: "吉林市"},
			"中国 · 吉林省 · 吉林市", "吉林省", "吉林市",
		},
	}
	for _, tc := range cases {
		if gotLabel := tc.loc.label(); gotLabel != tc.wantLabel {
			t.Errorf("label(%+v) = %q, want %q", tc.loc, gotLabel, tc.wantLabel)
		}
		resp := tc.loc.response()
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
	if gotDBIP.provider != "dbip" || gotDBIP.city != "London" || gotDBIP.subdivision != "England" {
		t.Fatalf("DB-IP City must keep city when radius=0: %+v", gotDBIP)
	}
	// Whereas MaxMind City with radius=0 must suppress city
	gotMM := mmdbCityToLocationWithOptions(dbipRow, "maxmind", false, "2026-12-01")
	if gotMM.city != "" {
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
	if gotEnt.city != "Falkenstein" || gotEnt.asn != 24940 || gotEnt.asOrg != "Hetzner Online GmbH" || gotEnt.isp != "Hetzner" {
		t.Fatalf("Enterprise lookup missing fields: %+v", gotEnt)
	}

	// 3. IPinfo flat MMDB schema extracts City + ASN + respects Anycast
	gotInfo := ipinfoToLocation(ipinfoRecord{
		CountryCode: "US", Country: "United States", Region: "California", City: "Fremont",
		ASN: "AS63949", ASName: "Akamai Connected Cloud", Anycast: false,
	}, "2026-12-25")
	if gotInfo.provider != "ipinfo" || gotInfo.city != "Fremont" || gotInfo.asn != 63949 || gotInfo.asOrg != "Akamai Connected Cloud" {
		t.Fatalf("IPinfo lookup failed: %+v", gotInfo)
	}
	gotInfoAnycast := ipinfoToLocation(ipinfoRecord{
		CountryCode: "US", Country: "United States", Region: "California", City: "San Jose",
		ASN: "AS13335", ASName: "Cloudflare, Inc.", Anycast: true,
	}, "2026-12-25")
	if !gotInfoAnycast.isAnycast || gotInfoAnycast.city != "" || gotInfoAnycast.subdivision != "" || gotInfoAnycast.asn != 13335 {
		t.Fatalf("IPinfo Anycast must drop city/region while keeping ASN: %+v", gotInfoAnycast)
	}

	// 4. Rich China IPDB (district + ISP) fused with ASN reader
	richPath := writeRichTestCityIPDB(t, 3, "广东", "深圳", "南山区", "电信")
	g := loadConnectionGeo(Settings{IPGeoChinaIPv4: richPath, IPGeoChinaIPv6: richPath})
	defer g.close()
	loc := chooseIPLocationWithASN(netip.MustParseAddr("113.108.81.189"),
		func(netip.Addr) ipLocation { return ipLocation{provider: "maxmind", countryCode: "CN", country: "中国"} },
		func(a netip.Addr) ipLocation { return readIPDB(g.china4, a) },
		func(netip.Addr) (uint, string, string) { return 4134, "Chinanet", "" },
	)
	if loc.district != "南山区" || loc.isp != "电信" || loc.asn != 4134 || loc.asOrg != "Chinanet" {
		t.Fatalf("rich China IPDB + ASN fusion failed: %+v", loc)
	}
	if lbl := loc.label(); lbl != "中国 · 广东 · 深圳 · 南山区" {
		t.Fatalf("unexpected label: %q", lbl)
	}
	if netLbl := loc.networkLabel(); netLbl != "电信 · AS4134 Chinanet" {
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
	defer c.geo().close()

	// 5. Scheduled auto-update cadence check
	if c.shouldRunScheduledIPGeoUpdate(time.Now()) {
		t.Fatal("should not immediately re-run right after an update")
	}
	if !c.shouldRunScheduledIPGeoUpdate(time.Now().Add(7 * time.Hour)) {
		t.Fatal("failed scheduled update should retry after 6 hours")
	}
}
