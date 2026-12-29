package sbctl

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentPeerRejectsProxiedAndSpoofedLoopbackRequests(t *testing.T) {
	t.Parallel()
	doRegister := func(h http.Handler, remoteAddr string, hdrs map[string]string) (int, string) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/register", strings.NewReader("{}"))
		req.RemoteAddr = remoteAddr
		for k, v := range hdrs {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var body M
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return rec.Code, str(body["code"])
	}

	cNoProxy := testControl(t)
	cNoProxy.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	hNoProxy := API(cNoProxy)

	for _, tc := range []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		wantReject bool
	}{
		{"loopback with XFF rejected", "127.0.0.1:1234", map[string]string{"X-Forwarded-For": "203.0.113.5"}, true},
		{"loopback with X-Real-IP rejected", "127.0.0.1:1234", map[string]string{"X-Real-IP": "203.0.113.5"}, true},
		{"loopback with Forwarded rejected", "127.0.0.1:1234", map[string]string{"Forwarded": "for=100.70.0.10"}, true},
		{"direct loopback allowed", "127.0.0.1:1234", nil, false},
		{"direct tailnet allowed", "100.70.0.10:1234", nil, false},
	} {
		status, code := doRegister(hNoProxy, tc.remoteAddr, tc.headers)
		rejected := status == 403 && code == "AGENT_ORIGIN_REJECTED"
		if rejected != tc.wantReject {
			t.Fatalf("%s: status=%d code=%s (wantReject=%v)", tc.name, status, code, tc.wantReject)
		}
	}

	cProxy := testControl(t)
	cProxy.Settings.TrustedProxies = []string{"172.18.0.1"}
	cProxy.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	hProxy := API(cProxy)

	for _, tc := range []struct {
		name       string
		remoteAddr string
		headers    map[string]string
		wantReject bool
	}{
		{"trusted proxy without headers rejected", "172.18.0.1:1234", nil, true},
		{"trusted proxy with public XFF rejected", "172.18.0.1:1234", map[string]string{"X-Forwarded-For": "203.0.113.5"}, true},
		{"trusted proxy with loopback XFF rejected", "172.18.0.1:1234", map[string]string{"X-Forwarded-For": "127.0.0.1"}, true},
		{"trusted proxy with only X-Real-IP rejected", "172.18.0.1:1234", map[string]string{"X-Real-IP": "100.70.0.10"}, true},
		{"trusted proxy with tailnet XFF allowed", "172.18.0.1:1234", map[string]string{"X-Forwarded-For": "100.70.0.10"}, false},
		{"direct tailnet peer allowed", "100.70.0.10:1234", nil, false},
	} {
		status, code := doRegister(hProxy, tc.remoteAddr, tc.headers)
		rejected := status == 403 && code == "AGENT_ORIGIN_REJECTED"
		if rejected != tc.wantReject {
			t.Fatalf("%s: status=%d code=%s (wantReject=%v)", tc.name, status, code, tc.wantReject)
		}
	}
}

func TestMultiGroupNodeMetadataPreservesMemberships(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO groups VALUES ('grp_vip','VIP 分组')")
		d.Exec("INSERT INTO group_nodes VALUES ('grp_vip','node_hk')")
	})

	cfg := c.NodeConfig("node_hk")
	var draft NodeDraft
	decode(canonical(cfg["draft"]), &draft)
	draft.Name = "香港多组节点"
	draft.Location = "香港沙田"
	draft.GroupID = "grp_hk"
	draft.GroupName = "香港"
	c.UpdateNodeLabels("admin", "audit-mg-save-0001", "node_hk", integer(cfg["version"]), draft)

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rows := d.Rows("SELECT group_id FROM group_nodes WHERE node_id='node_hk' ORDER BY group_id")
		if len(rows) != 2 || str(rows[0]["group_id"]) != "grp_hk" || str(rows[1]["group_id"]) != "grp_vip" {
			t.Fatalf("expected both grp_hk and grp_vip preserved, got %#v", rows)
		}
		if str(d.Value("SELECT name FROM nodes WHERE id='node_hk'")) != "香港多组节点" {
			t.Fatal("expected updated node name")
		}
	})

	cfg2 := c.NodeConfig("node_hk")
	draft.GroupID = "grp_other"
	draft.GroupName = "其他组"
	expectFault(t, "GROUP_IN_USE", func() {
		c.UpdateNodeLabels("admin", "audit-mg-conflict-0001", "node_hk", integer(cfg2["version"]), draft)
	})

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM group_nodes WHERE node_id='node_hk'")
	})
	noGroupCfg := c.NodeConfig("node_hk")
	if noGroupCfg["draft"] == nil {
		t.Fatal("expected NodeConfig to handle node without group rows")
	}
}

func TestSaveNodeRoutesRejectsEqualsInRouteLabel(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	var inboundID string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		eps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))
		inboundID = eps[0].InboundID
	})
	expectFault(t, "INVALID_REQUEST", func() {
		c.SaveNodeRoutes("admin", "audit-route-eq-0001", "node_hk", SaveNodeRoutesInput{
			Routes: []NodeRouteItem{{InboundID: inboundID, RouteLabel: "HK=01"}},
		})
	})
	saved := c.SaveNodeRoutes("admin", "audit-route-ok-0001", "node_hk", SaveNodeRoutesInput{
		Routes: []NodeRouteItem{{InboundID: inboundID, RouteLabel: "HK-IEPL-01"}},
	})
	if len(saved["routes"].([]M)) != 1 {
		t.Fatalf("expected 1 saved route, got %#v", saved["routes"])
	}
}

func TestPaginateSortByBytesForNodesAndUsers(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Register(M{
		"id":            "node_jp",
		"name":          "日本",
		"region":        "jp",
		"location":      "东京",
		"connection":    M{"address": "100.70.0.11"},
		"endpoints":     []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: "jp.example.test", Port: 443, SNI: "jp.example.test"}},
		"template_hash": strings.Repeat("c", 64),
		"image_digest":  "sha256:" + strings.Repeat("d", 64),
		"group_id":      "grp_jp",
		"group_name":    "日本",
	})
	markTestEndpointsVerified(c)

	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})
	c.CreateUser("admin", "audit-sort-u1-0001", CreateUser{DisplayName: "低流量用户", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "100000"}, nil)
	c.CreateUser("admin", "audit-sort-u2-0001", CreateUser{DisplayName: "高流量用户", GroupIDs: []string{"grp_jp"}, QuotaLimitBytes: "100000"}, nil)
	w.Step()

	var uLow, uHigh string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uLow = str(d.Value("SELECT id FROM users WHERE display_name='低流量用户'"))
		uHigh = str(d.Value("SELECT id FROM users WHERE display_name='高流量用户'"))
	})

	ts := now()
	epoch := "ctr@1"
	cfgHash := strings.Repeat("e", 64)
	sHK := Snapshot{
		SchemaVersion: 1, NodeID: "node_hk", LedgerID: "ledger_hk", Seq: 1,
		StartedAt: ts, SampledAt: &ts, SourceEpoch: &epoch, ConfigHash: &cfgHash,
		Inbounds:      []LedgerInbound{{InboundID: "inb_hk", Tag: "anytls-in", Protocol: "anytls", Upload: "100", Download: "200", Port: 443, StartedAt: ts, Active: true}},
		ManagedUsers:  []LedgerLocalUser{{Name: uLow, Upload: "100", Download: "200", StartedAt: ts, Active: true}},
		TotalInbounds: 1, Quality: DataQuality{Integrity: "ok"},
	}
	sHK.Seal()
	tr.Ingest("node_hk", sHK)

	sJP := Snapshot{
		SchemaVersion: 1, NodeID: "node_jp", LedgerID: "ledger_jp", Seq: 1,
		StartedAt: ts, SampledAt: &ts, SourceEpoch: &epoch, ConfigHash: &cfgHash,
		Inbounds:      []LedgerInbound{{InboundID: "inb_jp", Tag: "anytls-in", Protocol: "anytls", Upload: "5000", Download: "6000", Port: 443, StartedAt: ts, Active: true}},
		ManagedUsers:  []LedgerLocalUser{{Name: uHigh, Upload: "2000", Download: "3000", StartedAt: ts, Active: true}},
		TotalInbounds: 1, Quality: DataQuality{Integrity: "ok"},
	}
	sJP.Seal()
	tr.Ingest("node_jp", sJP)

	v := Views{c.Settings}
	userPage := Paginate(v.Users(), Filters{Sort: "bytes", Page: 1, PageSize: 10})
	userItems := userPage["items"].([]M)
	if len(userItems) != 2 || str(userItems[0]["id"]) != uHigh || str(userItems[1]["id"]) != uLow {
		t.Fatalf("unexpected users bytes sort order: %#v", userItems)
	}
	nodePage := Paginate(v.Nodes(), Filters{Sort: "bytes", Page: 1, PageSize: 10})
	nodeItems := nodePage["items"].([]M)
	if len(nodeItems) != 2 || str(nodeItems[0]["id"]) != "node_jp" || str(nodeItems[1]["id"]) != "node_hk" {
		t.Fatalf("unexpected nodes bytes sort order: %#v", nodeItems)
	}
}
