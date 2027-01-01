package sbctl

import (
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

func TestV24FullSiteIPGeolocationAndHotReload(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	cn4Path := writeTestCityIPDB(t, 1, "广州")
	cn6Path := writeTestCityIPDB(t, 2, "深圳")
	c.Settings.IPGeoWorldMMDB = testCityMMDB
	c.Settings.IPGeoChinaIPv4 = cn4Path
	c.Settings.IPGeoChinaIPv6 = cn6Path
	c.connectionGeo = loadConnectionGeo(c.Settings)
	defer func() {
		if g := c.geo(); g != nil {
			g.close()
		}
	}()

	// Update node_hk with public IPv4/IPv6 + CGNAT management address to verify node geo enrichment.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET management_address=?, public_ipv4=?, public_ipv6=? WHERE id='node_hk'", "100.64.1.9", "81.2.69.142", "2001:218::1")
	})

	// Seed a live sample on node_hk with public source/dest IP and live target rankings.
	c.hub().updateLive("node_hk", M{
		"sampled_at":         time.Now().UTC().Format(time.RFC3339Nano),
		"upload_bps":         12000,
		"download_bps":       85000,
		"active_connections": 2,
		"active_items": []M{
			{
				"id":               "live-geo-1",
				"inbound":          "anytls-in",
				"inbound_type":     "anytls",
				"network":          "tcp",
				"domain":           "api.example.test",
				"destination":      "81.2.69.142:443",
				"destination_ip":   "81.2.69.142",
				"destination_port": 443,
				"source":           "[2600:1234::3]:54321",
				"outbound":         "direct",
				"outbound_type":    "direct",
				"rule":             "final",
				"upload_bytes":     "1024",
				"download_bytes":   "8192",
				"started_at":       time.Now().UTC().Add(-15 * time.Second).Format(time.RFC3339Nano),
			},
		},
		"targets": M{
			"domains": []M{{
				"name": "api.example.test", "active_connections": 1,
				"upload_bps": 12000, "download_bps": 85000,
				"upload_bytes": "1024", "download_bytes": "8192",
			}},
			"ips": []M{{
				"name": "81.2.69.142", "active_connections": 1,
				"upload_bps": 12000, "download_bps": 85000,
				"upload_bytes": "1024", "download_bytes": "8192",
			}},
			"domain_count":       1,
			"ip_count":           1,
			"domain_connections": 1,
			"ip_connections":     1,
			"rate_window_ms":     2000,
		},
	}, 0, "", true)

	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// 1. GET /api/v1/settings/ip-geo
	geoStatus := validateOpenAPI("/api/v1/settings/ip-geo", "get", callAPI("GET", "/api/v1/settings/ip-geo", nil, ""))
	if !boolean(geoStatus["enabled"]) {
		t.Fatalf("expected ip-geo enabled=true, got %v", geoStatus)
	}
	if str(mapping(geoStatus["world"])["status"]) != "ready" || str(mapping(geoStatus["china_ipv4"])["status"]) != "ready" || str(mapping(geoStatus["china_ipv6"])["status"]) != "ready" {
		t.Fatalf("expected all 3 geo DBs ready, got %v", geoStatus)
	}

	// 2. POST /api/v1/settings/ip-geo/lookup (public v4, public v6, CGNAT, loopback)
	luV4 := validateOpenAPI("/api/v1/settings/ip-geo/lookup", "post", callAPI("POST", "/api/v1/settings/ip-geo/lookup", M{"ip": "81.2.69.142"}, ""))
	if str(luV4["classification"]) != "public" || str(mapping(luV4["geo"])["country_code"]) != "GB" {
		t.Fatalf("unexpected lookup for 81.2.69.142: %v", luV4)
	}
	luV6 := validateOpenAPI("/api/v1/settings/ip-geo/lookup", "post", callAPI("POST", "/api/v1/settings/ip-geo/lookup", M{"ip": "2600:1234::3"}, ""))
	if str(luV6["family"]) != "ipv6" || str(mapping(luV6["geo"])["city"]) != "深圳" {
		t.Fatalf("unexpected lookup for 2600:1234::3: %v", luV6)
	}
	luCgnat := validateOpenAPI("/api/v1/settings/ip-geo/lookup", "post", callAPI("POST", "/api/v1/settings/ip-geo/lookup", M{"ip": "100.64.1.9"}, ""))
	if str(luCgnat["classification"]) != "cgnat" || luCgnat["geo"] != nil || !strings.Contains(str(luCgnat["label"]), "CGNAT") {
		t.Fatalf("unexpected lookup for CGNAT: %v", luCgnat)
	}

	// 3. Hot reload: swap china IPv4 DB city from 广州 -> 杭州 without restarting server
	newCn4 := writeTestCityIPDB(t, 1, "杭州")
	rawNew, err := os.ReadFile(newCn4)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cn4Path, rawNew, 0600); err != nil {
		t.Fatal(err)
	}
	reloaded := validateOpenAPI("/api/v1/settings/ip-geo/reload", "post", callAPI("POST", "/api/v1/settings/ip-geo/reload", nil, "reload-geo-key-0001"))
	if !boolean(reloaded["enabled"]) {
		t.Fatalf("expected enabled after reload: %v", reloaded)
	}
	luUpdated := validateOpenAPI("/api/v1/settings/ip-geo/lookup", "post", callAPI("POST", "/api/v1/settings/ip-geo/lookup", M{"ip": "11.0.0.3"}, ""))
	if str(mapping(luUpdated["geo"])["city"]) != "杭州" {
		t.Fatalf("expected reloaded city 杭州, got %v", luUpdated)
	}

	// 4. Node list & detail include public_ipv4_geo / public_ipv6_geo and omit management_geo for CGNAT
	nodeDetail := validateOpenAPI("/api/v1/nodes/{node_id}", "get", callAPI("GET", "/api/v1/nodes/node_hk", nil, ""))
	if nodeDetail["management_geo"] != nil {
		t.Fatalf("expected nil management_geo for CGNAT 100.64.1.9, got %v", nodeDetail["management_geo"])
	}
	if str(mapping(nodeDetail["public_ipv4_geo"])["country_code"]) != "GB" {
		t.Fatalf("expected public_ipv4_geo GB, got %v", nodeDetail["public_ipv4_geo"])
	}
	if str(mapping(nodeDetail["public_ipv6_geo"])["country_code"]) != "JP" {
		t.Fatalf("expected public_ipv6_geo JP, got %v", nodeDetail["public_ipv6_geo"])
	}
	nodeList := validateOpenAPI("/api/v1/nodes", "get", callAPI("GET", "/api/v1/nodes", nil, ""))
	if len(array(nodeList["items"])) == 0 {
		t.Fatal("expected nodes in list")
	}

	// 5. Live traffic includes source_ip, source_geo, destination_geo, rankings.destination_ips[*].geo & ip_geolocation
	live := validateOpenAPI("/api/v1/traffic/live", "get", callAPI("GET", "/api/v1/traffic/live?node=node_hk", nil, ""))
	if str(mapping(live["ip_geolocation"])["world"]) != "ready" {
		t.Fatalf("expected ip_geolocation on live snapshot, got %v", live["ip_geolocation"])
	}
	activeItems := array(live["active_items"])
	if len(activeItems) != 1 {
		t.Fatalf("expected 1 active item, got %d", len(activeItems))
	}
	item0 := mapping(activeItems[0])
	if str(item0["source_ip"]) != "2600:1234::3" || str(mapping(item0["source_geo"])["city"]) != "深圳" || str(mapping(item0["destination_geo"])["country_code"]) != "GB" {
		t.Fatalf("unexpected live active item geo: %v", item0)
	}
	rankIPs := array(mapping(live["rankings"])["destination_ips"])
	if len(rankIPs) != 1 || str(mapping(mapping(rankIPs[0])["geo"])["country_code"]) != "GB" {
		t.Fatalf("unexpected live ranking destination_ips geo: %v", rankIPs)
	}
}

func TestV24DeepMultiDimTrafficAuditAndCSVExport(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.IPGeoWorldMMDB = testCityMMDB
	c.Settings.IPGeoChinaIPv4 = writeTestCityIPDB(t, 1, "广州")
	c.Settings.IPGeoChinaIPv6 = writeTestCityIPDB(t, 2, "深圳")
	c.connectionGeo = loadConnectionGeo(c.Settings)
	defer func() {
		if g := c.geo(); g != nil {
			g.close()
		}
	}()

	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	baseTime := time.Now().UTC().Add(-2 * time.Hour)
	s := historySnapshot(1, "2026-01-01T00:00:00Z", "100", "200")
	s.Connections = []TrafficConnection{
		{
			// 1. Large long TCP IPv4 HTTPS to GB from CN IPv6
			ID: "c-large-gb", InboundID: "inb_a", Inbound: "anytls-in", InboundType: "anytls",
			Network: "tcp", Domain: "cdn.video.example", Destination: "81.2.69.142:443",
			DestinationIP: "81.2.69.142", DestinationPort: 443, Source: "[2600:1234::3]:50001",
			Outbound: "direct", OutboundType: "direct", Rule: "final",
			Upload: "2097152", Download: "62914560", // 2 MiB up, 60 MiB down (>50 MiB large)
			StartedAt: baseTime.Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(15 * time.Minute).Format(time.RFC3339Nano), // >10 min long
		},
		{
			// 2. Upload-heavy sensitive SSH port 22 TCP IPv6 to JP from CGNAT private IP
			ID: "c-ssh-up", InboundID: "inb_a", Inbound: "anytls-in", InboundType: "anytls",
			Network: "tcp", Domain: "=evil-csv.example", Destination: "[2001:218::1]:22",
			DestinationIP: "2001:218::1", DestinationPort: 22, Source: "100.64.2.5:50002",
			Outbound: "warp-out", OutboundType: "wireguard", Rule: "geosite:ssh",
			Upload: "5242880", Download: "1048576", // 5 MiB up > 1 MiB down (upload_heavy)
			StartedAt: baseTime.Add(5 * time.Minute).Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(6 * time.Minute).Format(time.RFC3339Nano),
		},
		{
			// 3. Blocked UDP DNS to CN IPv4 from CN IPv4
			ID: "c-block-udp", InboundID: "inb_b", Inbound: "tuic-in", InboundType: "tuic",
			Network: "udp", Domain: "ads.tracker.example", Destination: "11.0.0.3:53",
			DestinationIP: "11.0.0.3", DestinationPort: 53, Source: "11.0.0.3:50003",
			Outbound: "block", OutboundType: "block", Rule: "geosite:category-ads",
			Upload: "512", Download: "256",
			StartedAt: baseTime.Add(10 * time.Minute).Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(10*time.Minute + 2*time.Second).Format(time.RFC3339Nano),
		},
	}
	s.Seal()
	tr.Ingest("node_hk", s)

	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	allDims := "source_ips,domains,destination_ips,destination_ports,networks,protocols,inbounds,outbounds,outbound_types,rules,nodes,ip_versions,source_countries,destination_countries"
	report := validateOpenAPI("/api/v1/traffic/connections", "get", callAPI("GET", "/api/v1/traffic/connections?summary_by="+allDims+"&trend_by=hour", nil, ""))
	if integer(report["total"]) != 3 {
		t.Fatalf("expected total=3, got %v", report["total"])
	}
	insights := mapping(report["audit_insights"])
	if integer(insights["unique_source_ips"]) != 3 || integer(insights["unique_domains"]) != 3 || integer(insights["unique_destination_ips"]) != 3 {
		t.Fatalf("unexpected unique counts: %v", insights)
	}
	if integer(insights["tcp_connections"]) != 2 || integer(insights["udp_connections"]) != 1 {
		t.Fatalf("unexpected tcp/udp split: %v", insights)
	}
	if integer(insights["ipv4_connections"]) != 2 || integer(insights["ipv6_connections"]) != 1 {
		t.Fatalf("unexpected ipv4/ipv6 split: %v", insights)
	}
	if integer(insights["upload_heavy_connections"]) != 1 || integer(insights["sensitive_port_connections"]) != 1 ||
		integer(insights["blocked_connections"]) != 1 || integer(insights["large_connections"]) != 1 || integer(insights["long_connections"]) != 1 {
		t.Fatalf("unexpected audit risk counters: %v", insights)
	}

	summary := mapping(report["summary"])
	if len(array(summary["outbound_types"])) != 3 || len(array(summary["ip_versions"])) != 2 {
		t.Fatalf("unexpected outbound_types / ip_versions summary: %v", summary)
	}
	srcCountries := array(summary["source_countries"])
	dstCountries := array(summary["destination_countries"])
	if len(srcCountries) != 2 || len(dstCountries) != 3 {
		t.Fatalf("expected 2 source_countries (CN, PRIVATE) and 3 destination_countries (GB, JP, CN), got src=%v dst=%v", srcCountries, dstCountries)
	}

	// Verify audit filter params
	for _, tc := range []struct {
		name  string
		query string
		want  string
	}{
		{"fuzzy q", "q=tracker", "c-block-udp"},
		{"min_bytes 50MiB", "min_bytes=52428800", "c-large-gb"},
		{"min_duration_sec 600", "min_duration_sec=600", "c-large-gb"},
		{"direction upload_heavy + port_group sensitive", "direction=upload_heavy&port_group=sensitive", "c-ssh-up"},
		{"ip_version ipv6", "ip_version=ipv6", "c-ssh-up"},
		{"source_country PRIVATE", "source_country=PRIVATE", "c-ssh-up"},
		{"destination_country GB", "destination_country=GB", "c-large-gb"},
	} {
		res := validateOpenAPI("/api/v1/traffic/connections", "get", callAPI("GET", "/api/v1/traffic/connections?"+tc.query+"&summary_by=source_countries,destination_countries", nil, ""))
		items := array(res["items"])
		if len(items) != 1 || str(mapping(items[0])["connection_id"]) != tc.want {
			t.Errorf("%s: want single item %s, got %v", tc.name, tc.want, items)
		}
	}

	// Verify CSV audit export (including BOM, geo labels, port service, and formula injection protection)
	csvRec := callAPI("GET", "/api/v1/traffic/connections/export.csv?sort=bytes&order=desc", nil, "")
	if csvRec.Code != http.StatusOK {
		t.Fatalf("csv export failed: %d %s", csvRec.Code, csvRec.Body.String())
	}
	csvBody := csvRec.Body.String()
	if !strings.HasPrefix(csvBody, "\xef\xbb\xbf建立时间,结束时间,持续秒数,") {
		t.Fatalf("expected UTF-8 BOM CSV header, got %q", csvBody[:min(80, len(csvBody))])
	}
	for _, want := range []string{"英国", "深圳", "HTTPS/QUIC", "SSH", "CGNAT/内网", "'=evil-csv.example"} {
		if !strings.Contains(csvBody, want) {
			t.Errorf("csv export missing %q in:\n%s", want, csvBody)
		}
	}
}

func TestV24ManagedUserTrafficBreakdownAndQuota(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	// Create 2 managed users with quota on node_hk & node_sg
	var uidA, uidB string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		uidA = "usr_v24_alice"
		uidB = "usr_v24_bob"
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES (?,?,?,?,?,?)",
			uidA, "Alice 旗舰", "", "active", 1, now())
		d.Exec("INSERT INTO user_management(user_id,version,quota_limit_bytes,quota_reset_day) VALUES (?,?,?,?)",
			uidA, 0, "104857600", 1)
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES (?,?,?,?,?,?)",
			uidB, "Bob 标准", "", "active", 1, now())
		d.Exec("INSERT INTO user_management(user_id,version,quota_limit_bytes,quota_reset_day) VALUES (?,?,?,?)",
			uidB, 0, "0", 0)
	})

	sHK := historySnapshot(1, "2026-01-01T00:00:00Z", "100", "200")
	sHK.NodeID = "node_hk"
	sHK.ManagedUsers = []LedgerLocalUser{
		{Name: uidA, Upload: "10485760", Download: "41943040", StartedAt: "2026-01-01T00:00:00Z", Active: true}, // 50 MiB
		{Name: uidB, Upload: "1048576", Download: "2097152", StartedAt: "2026-01-01T00:00:00Z", Active: true},   // 3 MiB
	}
	sHK.Seal()
	tr.Ingest("node_hk", sHK)

	sSG := historySnapshot(1, "2026-01-01T00:00:00Z", "100", "200")
	sSG.NodeID = "node_sg"
	sSG.ManagedUsers = []LedgerLocalUser{
		{Name: uidA, Upload: "5242880", Download: "31457280", StartedAt: "2026-01-01T00:00:00Z", Active: true}, // 35 MiB -> total 85 MiB / 100 MiB = 85% warning
	}
	sSG.Seal()
	tr.Ingest("node_sg", sSG)

	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	res := validateOpenAPI("/api/v1/traffic/managed-users", "get", callAPI("GET", "/api/v1/traffic/managed-users", nil, ""))
	rows := array(res["rows"])
	if len(rows) != 2 {
		t.Fatalf("expected 2 managed users, got %d", len(rows))
	}
	alice := mapping(rows[0])
	if str(alice["user_id"]) != uidA || str(alice["quota_state"]) != "warning" {
		t.Fatalf("expected Alice first with quota_state=warning, got %v", alice)
	}
	nb := array(alice["node_breakdown"])
	if len(nb) != 2 || str(mapping(nb[0])["node_id"]) != "node_hk" || str(mapping(nb[1])["node_id"]) != "node_sg" {
		t.Fatalf("expected 2-node breakdown ordered hk then sg, got %v", nb)
	}

	// Verify q search filter
	filtered := validateOpenAPI("/api/v1/traffic/managed-users", "get", callAPI("GET", "/api/v1/traffic/managed-users?q=Bob", nil, ""))
	if len(array(filtered["rows"])) != 1 || str(mapping(array(filtered["rows"])[0])["user_id"]) != uidB {
		t.Fatalf("expected only Bob for q=Bob, got %v", filtered["rows"])
	}
}

func TestSourceIPRegionAggregationMultiCityDualStackAndOpenAPI(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.IPGeoWorldMMDB = testCityMMDB
	c.Settings.IPGeoChinaIPv4 = writeTestCityIPDB(t, 1, "广州")
	c.Settings.IPGeoChinaIPv6 = writeTestCityIPDB(t, 2, "深圳")
	c.connectionGeo = loadConnectionGeo(c.Settings)
	defer func() {
		if g := c.geo(); g != nil {
			g.close()
		}
	}()

	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	baseTime := time.Now().UTC().Add(-1 * time.Hour)
	s := historySnapshot(1, "2026-01-01T00:00:00Z", "100", "200")
	s.Connections = []TrafficConnection{
		{
			// CN Guangdong IPv4 #1 (Guangzhou) — 2 separate connections from SAME IP must count as 1 unique IP!
			ID: "r-cn4-a1", InboundID: "inb_a", Inbound: "anytls-in", InboundType: "anytls",
			Network: "tcp", Domain: "a.example", Destination: "81.2.69.142:443",
			DestinationIP: "81.2.69.142", DestinationPort: 443, Source: "11.0.0.3:50001",
			Outbound: "direct", OutboundType: "direct", Rule: "final",
			Upload: "1000", Download: "2000",
			StartedAt: baseTime.Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(time.Minute).Format(time.RFC3339Nano),
		},
		{
			ID: "r-cn4-a2", InboundID: "inb_a", Inbound: "anytls-in", InboundType: "anytls",
			Network: "tcp", Domain: "a2.example", Destination: "81.2.69.142:443",
			DestinationIP: "81.2.69.142", DestinationPort: 443, Source: "11.0.0.3:50002",
			Outbound: "direct", OutboundType: "direct", Rule: "final",
			Upload: "500", Download: "500",
			StartedAt: baseTime.Add(2 * time.Minute).Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(3 * time.Minute).Format(time.RFC3339Nano),
		},
		{
			// CN Guangdong IPv4 #2 (Guangzhou)
			ID: "r-cn4-b", InboundID: "inb_a", Inbound: "anytls-in", InboundType: "anytls",
			Network: "tcp", Domain: "b.example", Destination: "81.2.69.142:443",
			DestinationIP: "81.2.69.142", DestinationPort: 443, Source: "11.0.0.4:50003",
			Outbound: "direct", OutboundType: "direct", Rule: "final",
			Upload: "100", Download: "200",
			StartedAt: baseTime.Add(4 * time.Minute).Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(5 * time.Minute).Format(time.RFC3339Nano),
		},
		{
			// CN Guangdong IPv6 #1 (Shenzhen)
			ID: "r-cn6-c", InboundID: "inb_a", Inbound: "anytls-in", InboundType: "anytls",
			Network: "tcp", Domain: "c.example", Destination: "81.2.69.142:443",
			DestinationIP: "81.2.69.142", DestinationPort: 443, Source: "[2600:1234::3]:50004",
			Outbound: "direct", OutboundType: "direct", Rule: "final",
			Upload: "400", Download: "600",
			StartedAt: baseTime.Add(6 * time.Minute).Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(7 * time.Minute).Format(time.RFC3339Nano),
		},
		{
			// GB IPv4 #1
			ID: "r-gb-1", InboundID: "inb_a", Inbound: "anytls-in", InboundType: "anytls",
			Network: "tcp", Domain: "d.example", Destination: "11.0.0.3:443",
			DestinationIP: "11.0.0.3", DestinationPort: 443, Source: "81.2.69.142:50005",
			Outbound: "direct", OutboundType: "direct", Rule: "final",
			Upload: "300", Download: "700",
			StartedAt: baseTime.Add(8 * time.Minute).Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(9 * time.Minute).Format(time.RFC3339Nano),
		},
		{
			// Private CGNAT IPv4 #1
			ID: "r-priv-1", InboundID: "inb_a", Inbound: "anytls-in", InboundType: "anytls",
			Network: "tcp", Domain: "e.example", Destination: "11.0.0.3:443",
			DestinationIP: "11.0.0.3", DestinationPort: 443, Source: "100.64.2.9:50006",
			Outbound: "direct", OutboundType: "direct", Rule: "final",
			Upload: "50", Download: "50",
			StartedAt: baseTime.Add(10 * time.Minute).Format(time.RFC3339Nano),
			ClosedAt:  baseTime.Add(11 * time.Minute).Format(time.RFC3339Nano),
		},
	}
	s.Seal()
	tr.Ingest("node_hk", s)

	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// 1. Default unfiltered path
	report := validateOpenAPI("/api/v1/traffic/connections", "get", callAPI("GET", "/api/v1/traffic/connections?summary_by=source_ips", nil, ""))
	regions := array(report["source_ip_regions"])
	if len(regions) != 3 {
		t.Fatalf("expected 3 source regions (CN:广东省, GB, PRIVATE), got %d: %v", len(regions), regions)
	}
	gd := mapping(regions[0])
	if str(gd["key"]) != "CN:广东省" || str(gd["label"]) != "中国 · 广东省" ||
		integer(gd["unique_ips"]) != 3 || integer(gd["ipv4_ips"]) != 2 || integer(gd["ipv6_ips"]) != 1 ||
		integer(gd["connections"]) != 4 {
		t.Fatalf("unexpected Guangdong region rollup: %v", gd)
	}
	cities := array(gd["cities"])
	if len(cities) != 2 {
		t.Fatalf("expected 2 cities under Guangdong (广州=2 IP, 深圳=1 IP), got %v", cities)
	}
	if str(mapping(cities[0])["label"]) != "广州" || integer(mapping(cities[0])["unique_ips"]) != 2 ||
		str(mapping(cities[1])["label"]) != "深圳" || integer(mapping(cities[1])["unique_ips"]) != 1 {
		t.Fatalf("unexpected city breakdown under Guangdong: %v", cities)
	}

	// 2. Country-filtered path must also populate source_ip_regions accurately
	cnOnly := validateOpenAPI("/api/v1/traffic/connections", "get", callAPI("GET", "/api/v1/traffic/connections?source_country=CN&summary_by=source_ips", nil, ""))
	cnRegions := array(cnOnly["source_ip_regions"])
	if len(cnRegions) != 1 || str(mapping(cnRegions[0])["key"]) != "CN:广东省" || integer(mapping(cnRegions[0])["unique_ips"]) != 3 {
		t.Fatalf("unexpected country-filtered source_ip_regions: %v", cnRegions)
	}
}
