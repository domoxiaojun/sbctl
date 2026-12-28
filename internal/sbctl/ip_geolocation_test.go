package sbctl

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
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
