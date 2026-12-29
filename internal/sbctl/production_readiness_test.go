package sbctl

import (
	"math/big"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

type prodReadyRoundTripper func(*http.Request) (*http.Response, error)

func (f prodReadyRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

func TestProdReadyObservabilityMetricsAuthAndRequests(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	handler := API(c)

	// 1. 回环直连（无代理头）允许匿名抓取 /metrics
	reqDirect := httptest.NewRequest("GET", "/metrics", nil)
	reqDirect.RemoteAddr = "127.0.0.1:41000"
	reqDirect.Header.Set("X-Request-Id", "req-trace-001")
	recDirect := httptest.NewRecorder()
	handler.ServeHTTP(recDirect, reqDirect)
	if recDirect.Code != http.StatusOK {
		t.Fatalf("expected 200 for direct loopback /metrics, got %d: %s", recDirect.Code, recDirect.Body.String())
	}
	if !strings.Contains(recDirect.Header().Get("Content-Type"), "text/plain") {
		t.Fatalf("unexpected /metrics content-type: %q", recDirect.Header().Get("Content-Type"))
	}
	if !strings.Contains(recDirect.Body.String(), "sbctl_") {
		t.Fatalf("expected sbctl_ metrics in body: %s", recDirect.Body.String())
	}
	if got := recDirect.Header().Get("X-Request-Id"); got != "req-trace-001" {
		t.Fatalf("expected echoed X-Request-Id, got %q", got)
	}

	// 2. 带代理头即使源 IP 为回环也拒绝未认证请求
	reqProxy := httptest.NewRequest("GET", "/metrics", nil)
	reqProxy.RemoteAddr = "127.0.0.1:41000"
	reqProxy.Header.Set("X-Forwarded-For", "203.0.113.10")
	recProxy := httptest.NewRecorder()
	handler.ServeHTTP(recProxy, reqProxy)
	if recProxy.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for proxied /metrics without session, got %d", recProxy.Code)
	}
	if recProxy.Header().Get("X-Request-Id") == "" {
		t.Fatal("expected generated X-Request-Id when header omitted")
	}

	// 3. 公网源 IP 无管理员 Cookie 拒绝
	reqRemote := httptest.NewRequest("GET", "/metrics", nil)
	reqRemote.RemoteAddr = "203.0.113.10:55123"
	recRemote := httptest.NewRecorder()
	handler.ServeHTTP(recRemote, reqRemote)
	if recRemote.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for remote /metrics without session, got %d", recRemote.Code)
	}

	// 4. 携带管理员 Cookie 时即使经过代理头仍允许读取 /metrics
	ck, _, _ := loginSessionHTTP(t, handler, "admin", "only-a-test-password", "")
	reqAdmin := httptest.NewRequest("GET", "/metrics", nil)
	reqAdmin.RemoteAddr = "203.0.113.10:55123"
	reqAdmin.Header.Set("X-Forwarded-For", "203.0.113.10")
	reqAdmin.AddCookie(ck)
	recAdmin := httptest.NewRecorder()
	handler.ServeHTTP(recAdmin, reqAdmin)
	if recAdmin.Code != http.StatusOK || !strings.Contains(recAdmin.Body.String(), "sbctl_") {
		t.Fatalf("expected 200 for authenticated admin /metrics, got %d", recAdmin.Code)
	}
}

func TestProdReadyAutoDisableUserTOCTOUAndRegionsSort(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	// 1. Overview regions 稳定按 id 升序输出
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		zeros := strings.Repeat("0", 64)
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)",
			"node_aa", "AA节点", "aa", "地区AA", "100.64.0.21", "aa.example.test", `{"address":"100.64.0.21","version":"1.14.4-sbctl.3"}`, "[]", zeros, "sha256:"+zeros, now())
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)",
			"node_zz", "ZZ节点", "zz", "地区ZZ", "100.64.0.22", "zz.example.test", `{"address":"100.64.0.22","version":"1.14.4-sbctl.3"}`, "[]", zeros, "sha256:"+zeros, now())
	})
	ov := Views{c.Settings}.Overview()
	rawRegions := array(ov["regions"])
	regionIDs := make([]string, 0, len(rawRegions))
	for _, item := range rawRegions {
		regionIDs = append(regionIDs, str(mapping(item)["id"]))
	}
	if len(regionIDs) < 3 || !slices.IsSorted(regionIDs) {
		t.Fatalf("expected sorted overview regions, got %v", regionIDs)
	}

	// 准备两位用户并激活
	future := "2099-01-01T00:00:00Z"
	past := "2000-01-01T00:00:00Z"
	c.CreateUser("admin", "toctou-user1-00001", CreateUser{DisplayName: "续期用户", GroupIDs: []string{"grp_hk"}, ExpiresAt: &future}, nil)
	c.CreateUser("admin", "toctou-user2-00001", CreateUser{DisplayName: "提额用户", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "2000"}, nil)
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}

	var uExpID, uQuotaID string
	for _, u := range (Views{c.Settings}).Users() {
		if str(u["display_name"]) == "续期用户" {
			uExpID = str(u["id"])
		} else if str(u["display_name"]) == "提额用户" {
			uQuotaID = str(u["id"])
		}
	}
	if uExpID == "" || uQuotaID == "" {
		t.Fatal("failed to locate created users")
	}

	// 2. TOCTOU: 管理员已将过期时间续期到 2099，旧事件触发 autoDisableExpiredUser 不得误禁
	c.autoDisableExpiredUser(uExpID, "到期测试")
	if status := (Views{c.Settings}).User(uExpID)["status"]; status != "active" {
		t.Fatalf("expected future-expiry user to stay active, got %v", status)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE user_management SET expires_at=? WHERE user_id=?", past, uExpID)
	})
	c.autoDisableExpiredUser(uExpID, "确实到期")
	if status := (Views{c.Settings}).User(uExpID)["status"]; status != "disabled" {
		t.Fatalf("expected actually-expired user to be disabled, got %v", status)
	}

	// 3. TOCTOU: 写入 1100 字节流量快照，若当前配额为 2000（高于用量），即使传入过时 exceeded 视图也不得误禁
	ts := now()
	epoch := "ctr@1"
	cfgHash := strings.Repeat("c", 64)
	snap := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_toctou",
		Seq:           1,
		StartedAt:     ts,
		SampledAt:     &ts,
		SourceEpoch:   &epoch,
		ConfigHash:    &cfgHash,
		ManagedUsers:  []LedgerLocalUser{{Name: uQuotaID, Upload: "400", Download: "700", StartedAt: ts, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap.Seal()
	tr.Ingest("node_hk", snap)

	staleExceeded := UserQuotaView{Used: big.NewInt(5000), Limit: big.NewInt(1000), State: "exceeded"}
	c.autoDisableQuotaUser(uQuotaID, staleExceeded)
	if status := (Views{c.Settings}).User(uQuotaID)["status"]; status != "active" {
		t.Fatalf("expected raised-quota user to stay active under TOCTOU check, got %v", status)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE user_management SET quota_limit_bytes='1000' WHERE user_id=?", uQuotaID)
	})
	c.autoDisableQuotaUser(uQuotaID, staleExceeded)
	if status := (Views{c.Settings}).User(uQuotaID)["status"]; status != "disabled" {
		t.Fatalf("expected actually-exceeded user to be disabled, got %v", status)
	}
}

func TestProdReadyDeleteNodeCleansAlertsMetaAndTrafficRuntime(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	ts := now()
	snap := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_del_runtime",
		Seq:           1,
		StartedAt:     ts,
		SampledAt:     &ts,
		Inbounds:      []LedgerInbound{{InboundID: "inb_1", Tag: "anytls-in", Protocol: "anytls", Upload: "100", Download: "200", Port: 443, StartedAt: ts, Active: true}},
		ManagedUsers:  []LedgerLocalUser{{Name: "usr_del_quota", Upload: "1000", Download: "2000", StartedAt: ts, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap.Seal()
	tr.Ingest("node_hk", snap)

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		alert(d, "telemetry:node_hk", "节点探测异常", "待删除清理", "high", "node_hk")
		putMeta(d, "inbound-probe:node_hk", `{"ok":true}`)
		putMeta(d, "billing-basis:node_hk", `{"ok":true}`)
		putMeta(d, "tls-check:node_hk", `{"ok":true}`)
	})
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT OR REPLACE INTO observations VALUES ('node_hk','',?)", ts)
		d.Exec("INSERT OR REPLACE INTO live_minutes VALUES ('node_hk',1000,1000,1,1,10,20,1,10,20)")
		d.Exec("INSERT INTO connections(node_id,connection_id,started_at,observed_at) VALUES ('node_hk','conn_rt_1',?,?)", ts, ts)
		d.Exec("INSERT OR REPLACE INTO connection_cursors VALUES ('node_hk','ledger_del_runtime',1,0)")
		d.Exec("INSERT OR REPLACE INTO host_interfaces VALUES ('node_hk','eth0','boot1',1,1,2,3,'10','20','10','20',1,1,0,0,'',1.0,2.0)")
		d.Exec("INSERT OR REPLACE INTO history_hours VALUES ('node_hk','2026-12-01T00','{}',0)")
		putMeta(d, "pending-ledger:node_hk", `{"pending":true}`)
	})

	ver := integer(c.NodeConfig("node_hk")["version"])
	paused := c.DisableNode("admin", "del-clean-dis-001", "node_hk", NodeDisableInput{Version: &ver, Reason: "下线排空"})
	nextVer := integer(paused["version"])
	res := c.DeleteNode("admin", "del-clean-rm-0001", "node_hk", NodeDeleteInput{Version: &nextVer, Reason: "彻底下线", ForceOffline: true})
	if !boolean(res["deleted"]) {
		t.Fatalf("expected deleted=true, got %#v", res)
	}

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if str(d.Value("SELECT state FROM alerts WHERE dedupe_key='telemetry:node_hk'")) != "resolved" {
			t.Fatal("expected node alert resolved on delete")
		}
		if integer(d.Value("SELECT count(*) FROM alerts WHERE node_id='node_hk'")) != 0 {
			t.Fatal("expected alert node_id cleared on delete")
		}
		if integer(d.Value("SELECT count(*) FROM meta WHERE key IN ('inbound-probe:node_hk','billing-basis:node_hk','tls-check:node_hk')")) != 0 {
			t.Fatal("expected node meta keys removed on delete")
		}
	})
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		for _, table := range []string{"observations", "live_minutes", "connections", "connection_cursors", "host_interfaces", "history_hours"} {
			if integer(d.Value("SELECT count(*) FROM "+table+" WHERE node_id='node_hk'")) != 0 {
				t.Fatalf("expected runtime traffic table %s purged for deleted node", table)
			}
		}
		if d.Value("SELECT value FROM meta WHERE key='pending-ledger:node_hk'") != nil {
			t.Fatal("expected pending-ledger meta removed for deleted node")
		}
		if integer(d.Value("SELECT count(*) FROM snapshots WHERE node_id='node_hk'")) != 1 {
			t.Fatal("expected durable snapshots preserved after node delete")
		}
	})
	totals, err := loadManagedUserTotals(c.Settings.TrafficDB)
	if err != nil {
		t.Fatalf("loadManagedUserTotals failed: %v", err)
	}
	if totals["usr_del_quota"].Upload.String() != "1000" || totals["usr_del_quota"].Download.String() != "2000" {
		t.Fatalf("expected managed user lifetime quota preserved after DeleteNode, got %+v", totals["usr_del_quota"])
	}
}
