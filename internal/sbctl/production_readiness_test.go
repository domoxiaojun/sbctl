package sbctl

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"sbctl/contracts"

	"github.com/santhosh-tekuri/jsonschema/v6"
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
		d.Exec("INSERT OR REPLACE INTO connection_cursors(node_id,ledger_id,seq,history_gap) VALUES ('node_hk','ledger_del_runtime',1,0)")
		d.Exec("INSERT INTO connection_gap_events(node_id,ledger_id,occurred_at,reason,missing_estimate,acknowledged) VALUES ('node_hk','ledger_del_runtime',?,'agent_reported',0,0)", ts)
		d.Exec("INSERT OR REPLACE INTO host_interfaces VALUES ('node_hk','eth0','boot1',1,1,2,3,'10','20','10','20',1,1,0,0,'',1.0,2.0)")
		d.Exec("INSERT OR REPLACE INTO history_hours(node_id,hour,document,dirty) VALUES ('node_hk','2026-12-01T00','{}',0)")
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
		for _, table := range []string{"observations", "live_minutes", "connections", "connection_cursors", "connection_gap_events", "host_interfaces", "history_hours"} {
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

func TestProdReadyWorkerHistoryPruneAndTrafficConnectionCap(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})

	old30d := nowMinus(30 * 86400)
	old2d := nowMinus(2 * 86400)
	old95d := nowMinus(95 * 86400)

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET revision=5,applied_revision=5 WHERE id='node_hk'")
		for i := 1; i <= 5; i++ {
			ts := nowMinus((35 - i) * 86400)
			d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,?,?,?,?,?,?)",
				fmt.Sprintf("njob_old_%d", i), "check", "node_hk", "completed", "{}", ts, ts)
			d.Exec("INSERT INTO node_requests(id,node_id,revision,payload_hash,payload_ciphertext,created_at) VALUES (?,?,?,?,?,?)",
				fmt.Sprintf("nreq_old_%d", i), "node_hk", i, strings.Repeat("b", 64), "cipher", ts)
			d.Exec("INSERT INTO revocations(node_id,fingerprint,credential_id,created_at) VALUES ('node_hk',?,?,?)",
				fmt.Sprintf("fp_old_%d", i), fmt.Sprintf("cred_old_%d", i), ts)
			audit(d, "admin", "test", "node_hk", fmt.Sprintf("audit_%d", i))
		}
		audit(d, "admin", "test", "node_hk", "audit_6")

		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at) VALUES ('acmd_done_old','node_hk','check','{}','done',?,?)", old2d, old2d)
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at) VALUES ('acmd_queued_old','node_hk','check','{}','queued',?,?)", old2d, old2d)

		d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES ('op_hist_95d','create_user',NULL,'subj','completed',10,?)", old95d)
		d.Exec("INSERT INTO operation_targets(operation_id,node_id,state,message,request_id) VALUES ('op_hist_95d','node_hk','verified','done',NULL)")
		putMeta(d, "operation-revision:op_hist_95d", "1")
		putMeta(d, "batch-users:op_hist_95d", `["u1"]`)
		_ = old30d
	})

	w.pruneControlHistoryWithLimits(2, 2, 2, 3)

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if n := integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id='node_hk'")); n != 2 {
			t.Fatalf("expected 2 node_jobs after prune, got %d", n)
		}
		if n := integer(d.Value("SELECT count(*) FROM node_requests WHERE node_id='node_hk'")); n != 2 {
			t.Fatalf("expected 2 node_requests after prune, got %d", n)
		}
		if n := integer(d.Value("SELECT count(*) FROM revocations WHERE node_id='node_hk'")); n != 2 {
			t.Fatalf("expected 2 revocations after prune, got %d", n)
		}
		if n := integer(d.Value("SELECT count(*) FROM audit")); n != 3 {
			t.Fatalf("expected 3 audit rows after prune, got %d", n)
		}
		if d.Value("SELECT id FROM agent_commands WHERE id='acmd_done_old'") != nil {
			t.Fatal("expected old done agent_command deleted")
		}
		if d.Value("SELECT id FROM agent_commands WHERE id='acmd_queued_old'") == nil {
			t.Fatal("expected queued agent_command preserved")
		}
		if d.Value("SELECT id FROM operations WHERE id='op_hist_95d'") != nil {
			t.Fatal("expected 95d completed operation pruned")
		}
		if integer(d.Value("SELECT count(*) FROM operation_targets WHERE operation_id='op_hist_95d'")) != 0 {
			t.Fatal("expected 95d operation_targets pruned")
		}
		if d.Value("SELECT value FROM meta WHERE key='operation-revision:op_hist_95d'") != nil || d.Value("SELECT value FROM meta WHERE key='batch-users:op_hist_95d'") != nil {
			t.Fatal("expected 95d operation meta entries pruned")
		}
	})

	baseTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		expiredAt := baseTime.AddDate(0, 0, -100).Format(time.RFC3339Nano)
		d.Exec("INSERT INTO connections(node_id,connection_id,started_at,observed_at) VALUES ('node_hk','conn_expired',?,?)", expiredAt, expiredAt)
		for i := 1; i <= 10; i++ {
			st := baseTime.Add(-time.Duration(11-i) * time.Minute).Format(time.RFC3339Nano)
			d.Exec("INSERT INTO connections(node_id,connection_id,started_at,observed_at) VALUES ('node_hk',?,?,?)",
				fmt.Sprintf("conn_recent_%02d", i), st, st)
		}
	})
	tr.pruneConnectionHistoryWithCap(90, 5, baseTime)
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		if n := integer(d.Value("SELECT count(*) FROM connections")); n != 5 {
			t.Fatalf("expected connections capped at 5 rows, got %d", n)
		}
		if d.Value("SELECT connection_id FROM connections WHERE connection_id='conn_expired'") != nil {
			t.Fatal("expected expired connection deleted")
		}
		if d.Value("SELECT connection_id FROM connections WHERE connection_id='conn_recent_10'") == nil ||
			d.Value("SELECT connection_id FROM connections WHERE connection_id='conn_recent_05'") != nil {
			t.Fatal("expected newest 5 recent connections retained and oldest 5 evicted")
		}
	})
}

func TestProdReadyPublicIndexBatchAndAsyncAccessDedupe(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tokA := token(48)
	keyA := hash([]byte(tokA))
	tokB := token(48)
	keyB := hash([]byte(tokB))

	filesA := map[string]string{"surge.conf": "[Proxy]\nhk = direct", "mihomo.yaml": "proxies: []"}
	filesB := map[string]string{"surge.conf": "[Proxy]\nb = direct", "mihomo.yaml": "proxies: []"}
	c.Public.PreparePublishFiles(keyA, 1, filesA)
	c.Public.PreparePublishFiles(keyB, 1, filesB)

	batch := c.Public.NewIndexBatch()
	batch.StageSet(keyA, 1, filesA, "upload=0; download=0;")
	batch.StageSet(keyB, 1, filesB, "")
	batch.StageUserinfo(keyA, "upload=10; download=20;")
	batch.StageRevoke(keyB)
	batch.Commit()

	if !strings.Contains(string(c.Public.Read(tokA, "surge.conf")), "hk = direct") {
		t.Fatal("expected committed keyA file readable")
	}
	if str(mapping(c.Public.Current()[keyA])["userinfo"]) != "upload=10; download=20;" {
		t.Fatalf("unexpected staged userinfo: %#v", c.Public.Current()[keyA])
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tokB, "surge.conf") })

	// 5 秒内同一 (key, IP) 的 blocked_bot 去重；200 正常记录且 ReadAccess 立即合并内存队列
	for range 3 {
		c.Public.RecordAccessAsync(tokA, "203.0.113.5", "BotCrawler/1.0", "surge.conf", "blocked_bot")
	}
	c.Public.RecordAccessAsync(tokA, "203.0.113.5", "Surge/5", "surge.conf", "200")
	c.Public.RecordAccessAsync(tokA, "203.0.113.5", "Clash/1", "mihomo.yaml", "200")

	report := c.Public.ReadAccess(keyA)
	if integer(report["blocked_count"]) != 1 || len(array(report["items"])) != 3 {
		t.Fatalf("expected 1 blocked_bot (deduped) + 2 OK = 3 items, got %#v", report)
	}

	// 验证异步批写终会落盘到 .jsonl
	accessPath := filepath.Join(c.Public.EffectiveAccessDir(), keyA+".jsonl")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !exists(accessPath) {
		time.Sleep(15 * time.Millisecond)
	}
	if !exists(accessPath) {
		t.Fatalf("expected async access log flushed to %s", accessPath)
	}
	lines := strings.Split(strings.TrimSpace(string(read(accessPath))), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 flushed jsonl lines, got %d (%v)", len(lines), lines)
	}
}

func TestProdReadyAsyncGroupAndResetSubscriptionRefresh(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()

	// 插入 node_sg 并写入可用入站，用于触发组内节点变更刷新
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		hkEps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))
		sgEps := make([]Endpoint, 0, len(hkEps))
		for i, ep := range hkEps {
			ep.InboundID = fmt.Sprintf("inb_sg_%d", i+1)
			ep.Tag = fmt.Sprintf("sg-%s", ep.Tag)
			sgEps = append(sgEps, ep)
		}
		zeros := strings.Repeat("0", 64)
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,enabled,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,1,?)",
			"node_sg", "SG测试节点", "sg", "新加坡", "100.64.0.29", "sg.example.test", `{"address":"100.64.0.29","version":"1.14.4-sbctl.3"}`, string(canonical(sgEps)), zeros, "sha256:"+zeros, now())
	})

	// 1. <= 10 名用户：SaveGroup 同步刷新
	c.SaveGroup("admin", "grp-sync-init-001", SaveGroupInput{ID: "grp_sync", Name: "同步测试组", NodeIDs: []string{"node_hk", "node_sg"}})
	for i := 1; i <= 2; i++ {
		c.CreateUser("admin", fmt.Sprintf("sync-user-%02d-00001", i), CreateUser{DisplayName: fmt.Sprintf("同步用户%d", i), GroupIDs: []string{"grp_sync"}}, nil)
	}
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}

	c.SaveGroup("admin", "grp-sync-trim-001", SaveGroupInput{ID: "grp_sync", Name: "同步测试组", NodeIDs: []string{"node_hk"}})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		pending := integer(d.Value("SELECT count(*) FROM subscriptions s JOIN grants g ON g.user_id=s.user_id WHERE g.group_id='grp_sync' AND s.state<>'published'"))
		if pending != 0 {
			t.Fatalf("expected <=10 affected users to publish synchronously on SaveGroup, pending=%d", pending)
		}
	})

	// 2. > 10 名用户（12 名）：SaveGroup 异步交由 Worker 刷新，不阻塞请求
	c.SaveGroup("admin", "grp-async-init-01", SaveGroupInput{ID: "grp_async", Name: "异步测试组", NodeIDs: []string{"node_hk", "node_sg"}})
	for i := 1; i <= 12; i++ {
		c.CreateUser("admin", fmt.Sprintf("async-user-%02d-0001", i), CreateUser{DisplayName: fmt.Sprintf("异步用户%d", i), GroupIDs: []string{"grp_async"}}, nil)
	}
	for w.Step() {
	}

	c.SaveGroup("admin", "grp-async-trim-01", SaveGroupInput{ID: "grp_async", Name: "异步测试组", NodeIDs: []string{"node_hk"}})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		pending := integer(d.Value("SELECT count(*) FROM subscriptions s JOIN grants g ON g.user_id=s.user_id WHERE g.group_id='grp_async' AND s.state='pending'"))
		if pending != 12 {
			t.Fatalf("expected >10 affected users to defer publication asynchronously, got pending=%d", pending)
		}
	})
	for w.Step() {
	}
	w.Reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		pending := integer(d.Value("SELECT count(*) FROM subscriptions s JOIN grants g ON g.user_id=s.user_id WHERE g.group_id='grp_async' AND s.state<>'published'"))
		if pending != 0 {
			t.Fatalf("expected worker reconcile to publish all deferred async group users, remaining=%d", pending)
		}
	})

	// 3. ResetSubscription 立即吊销旧链接并同步发布新链接
	var uid string
	var rev, gen int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT u.id,u.revision,s.generation FROM users u JOIN subscriptions s ON s.user_id=u.id JOIN grants g ON g.user_id=u.id WHERE g.group_id='grp_sync' LIMIT 1")
		uid, rev, gen = str(row["id"]), integer(row["revision"]), integer(row["generation"])
	})
	oldTok := strings.Split(str(c.SubscriptionLink("admin", "reset-sub-old-001", uid)["url"]), "/")[4]
	resetRes := c.ResetSubscription("admin", "reset-sub-act-001", uid, ResetSubscription{Revision: &rev, Generation: &gen, Reason: "轮换订阅链接"})
	if integer(resetRes["generation"]) != gen+1 {
		t.Fatalf("expected generation %d, got %v", gen+1, resetRes["generation"])
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(oldTok, "surge.conf") })
	newTok := strings.Split(str(c.SubscriptionLink("admin", "reset-sub-new-001", uid)["url"]), "/")[4]
	if newTok == oldTok || len(c.Public.Read(newTok, "surge.conf")) == 0 {
		t.Fatal("expected new subscription token published immediately after ResetSubscription")
	}
}

func TestProdReadyEncryptedBindingPresetsAndBootstrapping(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	draft := draftFor(c)
	draft.ID = "node_enc_preset"
	draft.Name = "加密预设节点"
	draft.Connection.Address = "100.64.0.99"
	draft.PublicHost = "enc-preset.example.test"

	plainPriv := "super-secret-reality-priv-key"
	plainPass := "cGxhaW4tc3MyMDIyLXNlY3JldC1wYXNzd29yZA=="

	c.EnrollNode("admin", "enroll-enc-preset-1", draft, nil, "https://ctrl.example.com", NodeBootstrapOptions{
		Presets: []BootstrapInboundPreset{
			{Protocol: "vless_reality", Port: 443, HandshakeServer: "www.microsoft.com", PrivateKey: plainPriv, ShortID: "0102030405060708"},
			{Protocol: "shadowsocks_2022", Port: 8388, Method: "2022-blake3-aes-128-gcm", ServerPassword: plainPass},
		},
	})

	var rawBinding string
	var decoded bootstrapDeployment
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rawBinding = str(d.Value("SELECT binding_json FROM node_management WHERE node_id=?", draft.ID))
		decoded = bootstrapDeploymentFor(d, draft.ID, c.Vault)
	})

	if strings.Contains(rawBinding, plainPriv) || strings.Contains(rawBinding, plainPass) {
		t.Fatal("binding_json stored plaintext secrets instead of enc: ciphertext")
	}
	rawPresets := array(object([]byte(rawBinding))["bootstrap_presets"])
	if len(rawPresets) != 2 ||
		!strings.HasPrefix(str(mapping(rawPresets[0])["private_key"]), "enc:") ||
		!strings.HasPrefix(str(mapping(rawPresets[1])["server_password"]), "enc:") {
		t.Fatalf("expected enc: prefixes in raw stored presets: %#v", rawPresets)
	}
	if len(decoded.Presets) != 2 || decoded.Presets[0].PrivateKey != plainPriv || decoded.Presets[1].ServerPassword != plainPass {
		t.Fatalf("expected bootstrapDeploymentFor to decrypt presets cleanly, got %+v", decoded.Presets)
	}
}

func TestProdReadyArgon2OutsideTxAndRecoveryCodes16Hex(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "initial-password-1")

	plain, hashes := generateRecoveryCodes(4)
	if len(plain) != 4 || len(hashes) != 4 {
		t.Fatalf("unexpected recovery codes count: plain=%d hashes=%d", len(plain), len(hashes))
	}
	codeRe := regexp.MustCompile(`^[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}$`)
	for _, code := range plain {
		if !codeRe.MatchString(code) {
			t.Fatalf("expected 16-hex recovery code format, got %q", code)
		}
	}
	normalizedInput := strings.ToLower(strings.ReplaceAll(plain[0], "-", ""))
	ok, rem := verifyAndConsumeRecoveryCode(hashes, normalizedInput)
	if !ok || len(rem) != 3 {
		t.Fatalf("expected recovery code consume success, ok=%v rem=%d", ok, len(rem))
	}
	if okReuse, _ := verifyAndConsumeRecoveryCode(rem, plain[0]); okReuse {
		t.Fatal("consumed recovery code succeeded a second time")
	}

	// 兼容旧版 8-hex 格式（不带或带连字符同样通过归一化校验）
	legacyPlain := "A1B2-C3D4"
	okLegacy, _ := verifyAndConsumeRecoveryCode([]string{hash([]byte("totp-recovery:A1B2C3D4"))}, legacyPlain)
	if !okLegacy {
		t.Fatal("expected legacy 8-hex recovery code format to remain verifiable")
	}

	// ChangeAdminPassword + LoginWithTOTP（Argon2id 在写事务外运行）
	tok1, admin1 := LoginWithTOTP(c, "admin", "initial-password-1", "", "127.0.0.1")
	if tok1 == "" || str(admin1["admin_id"]) == "" {
		t.Fatal("expected initial login success")
	}
	c.ChangeAdminPassword(str(admin1["admin_id"]), tok1, "chg-pw-req-00001", "initial-password-1", "updated-password-2", "127.0.0.1")
	expectFault(t, "LOGIN_FAILED", func() {
		LoginWithTOTP(c, "admin", "initial-password-1", "", "127.0.0.1")
	})
	tok2, _ := LoginWithTOTP(c, "admin", "updated-password-2", "", "127.0.0.1")
	if tok2 == "" {
		t.Fatal("expected login with updated password to succeed")
	}
}

func TestProdReadyWebhookSSRFBlockAndHMACSignature(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	event := M{"id": "evt_1", "title": "测试告警", "severity": "high", "state": "open", "created_at": now()}

	// 1. 本地与内网目标均应被 dialer.Control 阻断。
	for _, privateURL := range []string{
		"http://127.0.0.1:9999/hook",
		"http://10.0.0.5/hook",
		"http://100.64.0.1/hook",
	} {
		s := c.Settings
		s.AlertWebhookURL = privateURL
		if outcome := newAlertWebhook(s).deliver(context.Background(), event); outcome != "DELIVERY_FAILED" {
			t.Fatalf("expected SSRF private address %s blocked with DELIVERY_FAILED, got %q", privateURL, outcome)
		}
	}

	// 2. 配置 AlertWebhookSecret 并使用 RoundTripper 检查 HMAC-SHA256 签名（零真实监听）
	s := c.Settings
	s.AlertWebhookURL = "https://hooks.example.invalid/alert"
	s.AlertWebhookSecret = "prod-ready-hmac-secret"
	hook := newAlertWebhook(s)

	var gotSig string
	var gotBody []byte
	hook.client.Transport = prodReadyRoundTripper(func(r *http.Request) (*http.Response, error) {
		gotSig = r.Header.Get("X-Sbctl-Signature")
		gotBody, _ = io.ReadAll(r.Body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	})

	if outcome := hook.deliver(context.Background(), event); outcome != "" {
		t.Fatalf("expected mock webhook delivery success, got %q", outcome)
	}
	mac := hmac.New(sha256.New, []byte(s.AlertWebhookSecret))
	mac.Write(gotBody)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != expectedSig {
		t.Fatalf("X-Sbctl-Signature mismatch: got %q expected %q", gotSig, expectedSig)
	}
}

func TestProdReadyRotateMasterKeyEndToEndAndFailSafe(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")

	draft := draftFor(c)
	draft.ID = "node_rot1"
	draft.Connection.Address = "100.64.0.88"
	draft.PublicHost = "rot1.example.test"
	c.EnrollNode("admin", "rot-enroll-000001", draft, nil, "https://ctrl.example.com", NodeBootstrapOptions{
		Presets: []BootstrapInboundPreset{
			{Protocol: "vless_reality", Port: 443, HandshakeServer: "www.microsoft.com", PrivateKey: "rot-priv-secret", ShortID: "1122334455667788"},
		},
	})
	c.CreateUser("admin", "rot-user-0000001", CreateUser{DisplayName: "轮换用户", GroupIDs: []string{"grp_hk"}}, nil)
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}
	tokSess, admin := LoginWithTOTP(c, "admin", "only-a-test-password", "", "127.0.0.1")
	if tokSess == "" || str(admin["admin_id"]) == "" {
		t.Fatal("failed to create admin session")
	}
	origKeyBytes := read(c.Settings.KeyFile)

	// 1. 失败安全性：主密钥所在目录不可写，必须前置报错 KEY_NOT_WRITABLE 且不损坏原密钥和数据
	if runtime.GOOS != "windows" {
		keyDir := filepath.Dir(c.Settings.KeyFile)
		check(os.Chmod(keyDir, 0500))
		t.Cleanup(func() { _ = os.Chmod(keyDir, 0700) })
		expectFault(t, "KEY_NOT_WRITABLE", func() {
			RotateMasterKey(c.Settings, "", true)
		})
		check(os.Chmod(keyDir, 0700))
		if string(read(c.Settings.KeyFile)) != string(origKeyBytes) {
			t.Fatal("failed key rotation modified original key file")
		}
	}

	// 2. 正常密钥轮换（--generate 原地原子切换并备份旧密钥）
	rotRes := RotateMasterKey(c.Settings, "", true)
	if !boolean(rotRes["rotated"]) || !exists(str(rotRes["backup_key"])) {
		t.Fatalf("unexpected RotateMasterKey result: %#v", rotRes)
	}
	if string(read(c.Settings.KeyFile)) == string(origKeyBytes) || string(read(str(rotRes["backup_key"]))) != string(origKeyBytes) {
		t.Fatal("expected new master key written and backup key preserving original bytes")
	}

	c2 := NewControl(c.Settings)
	transaction(c2.Settings.ControlDB, false, func(d *DB) {
		if sessCount := integer(d.Value("SELECT count(*) FROM sessions")); sessCount != 0 {
			t.Fatalf("expected all sessions wiped after key rotation, got %d", sessCount)
		}
		dep := bootstrapDeploymentFor(d, draft.ID, c2.Vault)
		if len(dep.Presets) != 1 || dep.Presets[0].PrivateKey != "rot-priv-secret" {
			t.Fatalf("failed to decrypt presets under new master key: %+v", dep.Presets)
		}
	})
	newTok, _ := LoginWithTOTP(c2, "admin", "only-a-test-password", "", "127.0.0.1")
	if newTok == "" {
		t.Fatal("expected admin login to work after master key rotation")
	}
	uID := str((Views{c2.Settings}).Users()[0]["id"])
	subLink := c2.SubscriptionLink("admin", "rot-link-0000001", uID)
	if !strings.Contains(str(subLink["url"]), "/s/") {
		t.Fatalf("expected valid subscription link after rotation, got %#v", subLink)
	}
}

func TestProdReadyBatchAckAlertsAndBatchUserMetadataOpenAPI(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")

	c.CreateUser("admin", "batch-user1-000001", CreateUser{DisplayName: "批用户1", GroupIDs: []string{"grp_hk"}}, nil)
	c.CreateUser("admin", "batch-user2-000001", CreateUser{DisplayName: "批用户2", GroupIDs: []string{"grp_hk"}}, nil)
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}
	users := (Views{c.Settings}).Users()
	u1, u2 := str(users[0]["id"]), str(users[1]["id"])

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM alerts")
		ts := now()
		d.Exec("INSERT INTO alerts(id,dedupe_key,title,description,severity,state,node_id,created_at) VALUES ('alert_batch_1','batch-k1','告警1','详情1','high','open',NULL,?)", ts)
		d.Exec("INSERT INTO alerts(id,dedupe_key,title,description,severity,state,node_id,created_at) VALUES ('alert_batch_2','batch-k2','告警2','详情2','medium','open',NULL,?)", ts)
		d.Exec("INSERT INTO alerts(id,dedupe_key,title,description,severity,state,node_id,created_at) VALUES ('alert_batch_3','batch-k3','告警3','详情3','low','open',NULL,?)", ts)
	})

	handler := API(c)
	ck, csrf, _ := loginSessionHTTP(t, handler, "admin", "only-a-test-password", "")

	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", object(contracts.OpenAPI)))
	validate := func(openapiPath, method string, expectedStatus int, rec *httptest.ResponseRecorder) M {
		t.Helper()
		if rec.Code != expectedStatus {
			t.Fatalf("%s %s returned %d (expected %d): %s", method, openapiPath, rec.Code, expectedStatus, rec.Body.String())
		}
		ptr := fmt.Sprintf("https://schema.sbctl.test/openapi.json#/paths/%s/%s/responses/%d/content/application~1json/schema",
			strings.ReplaceAll(openapiPath, "/", "~1"), method, expectedStatus)
		s, err := compiler.Compile(ptr)
		check(err)
		var v any
		check(json.Unmarshal(rec.Body.Bytes(), &v))
		if err := s.Validate(v); err != nil {
			t.Fatalf("OpenAPI schema mismatch for %s %s: %v\nbody=%s", method, openapiPath, err, rec.Body.String())
		}
		return object(rec.Body.Bytes())
	}

	// 1. 批量按 alert_ids 确认及幂等重放
	ackBody := M{"alert_ids": []string{"alert_batch_1", "alert_batch_2"}, "reason": "批量处理"}
	ackRes1 := validate("/api/v1/alerts/ack-batch", "post", 200,
		httpCall(handler, "POST", "/api/v1/alerts/ack-batch", ackBody, "", "", "https://admin.test", csrf, "batch-ack-req-0001", ck))
	if integer(ackRes1["acknowledged"]) != 2 {
		t.Fatalf("expected 2 acknowledged, got %#v", ackRes1)
	}
	ackReplay := validate("/api/v1/alerts/ack-batch", "post", 200,
		httpCall(handler, "POST", "/api/v1/alerts/ack-batch", ackBody, "", "", "https://admin.test", csrf, "batch-ack-req-0001", ck))
	if integer(ackReplay["acknowledged"]) != 2 {
		t.Fatalf("expected replayed 2 acknowledged, got %#v", ackReplay)
	}

	// 2. 一键 ack_all 确认其余 open 告警
	ackAllRes := validate("/api/v1/alerts/ack-batch", "post", 200,
		httpCall(handler, "POST", "/api/v1/alerts/ack-batch", M{"ack_all": true, "reason": "全部确认"}, "", "", "https://admin.test", csrf, "batch-ack-all-0001", ck))
	if integer(ackAllRes["acknowledged"]) != 1 {
		t.Fatalf("expected 1 remaining alert acknowledged, got %#v", ackAllRes)
	}

	// 3. 批量修改用户到期日与流量配额（含清零恢复）及校验 422
	expFuture := "2099-06-01T00:00:00Z"
	metaRes := validate("/api/v1/users/batch-metadata", "post", 200,
		httpCall(handler, "POST", "/api/v1/users/batch-metadata", M{
			"user_ids":          []string{u1, u2},
			"set_expires_at":    true,
			"expires_at":        expFuture,
			"set_quota_limit":   true,
			"quota_limit_bytes": "1073741824",
			"reason":            "统一延保提额",
		}, "", "", "https://admin.test", csrf, "batch-meta-set-0001", ck))
	if integer(metaRes["updated"]) != 2 {
		t.Fatalf("expected updated=2, got %#v", metaRes)
	}

	clearRes := validate("/api/v1/users/batch-metadata", "post", 200,
		httpCall(handler, "POST", "/api/v1/users/batch-metadata", M{
			"user_ids":          []string{u1, u2},
			"set_expires_at":    true,
			"expires_at":        nil,
			"set_quota_limit":   true,
			"quota_limit_bytes": "0",
			"reason":            "恢复无限制",
		}, "", "", "https://admin.test", csrf, "batch-meta-clr-0001", ck))
	if integer(clearRes["updated"]) != 2 {
		t.Fatalf("expected updated=2 on clear, got %#v", clearRes)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, uid := range []string{u1, u2} {
			row := d.One("SELECT expires_at,quota_limit_bytes FROM user_management WHERE user_id=?", uid)
			if row["expires_at"] != nil || str(row["quota_limit_bytes"]) != "0" {
				t.Fatalf("expected cleared user_management for %s, got %#v", uid, row)
			}
		}
	})

	badMeta := httpCall(handler, "POST", "/api/v1/users/batch-metadata", M{
		"user_ids":        []string{},
		"set_quota_limit": true,
	}, "", "", "https://admin.test", csrf, "batch-meta-bad-0001", ck)
	if badMeta.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for empty user_ids, got %d: %s", badMeta.Code, badMeta.Body.String())
	}
}

func TestProdReadyBackupPaginatedExportAndRestorePathRewrite(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()

	srcRoot := filepath.Dir(filepath.Dir(c.Settings.ControlDB))
	c.Settings.PublicAccessDir = filepath.Join(srcRoot, "public-access")
	c.Settings.BackupDir = filepath.Join(srcRoot, "backups")
	check(os.MkdirAll(c.Settings.PublicAccessDir, 0700))

	for i := 1; i <= 25; i++ {
		c.CreateUser("admin", fmt.Sprintf("backup-u-%03d-00001", i), CreateUser{DisplayName: fmt.Sprintf("备份用户%d", i), GroupIDs: []string{"grp_hk"}}, nil)
	}
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}

	backupDir := controllerBackup(c.Settings, c.Settings.BackupDir, 2)
	destDir := filepath.Join(t.TempDir(), "restored-ctrl")
	restored := restoreController(backupDir, destDir, c.Settings.KeyFile)

	for name, p := range map[string]string{
		"ControlDB":       restored.ControlDB,
		"TrafficDB":       restored.TrafficDB,
		"TrafficSnapshot": restored.TrafficSnapshot,
		"PublicDir":       restored.PublicDir,
		"PublicAccessDir": restored.PublicAccessDir,
		"BackupDir":       restored.BackupDir,
	} {
		if !strings.HasPrefix(p, destDir+string(filepath.Separator)) {
			t.Fatalf("expected restored %s rewritten under %s, got %q", name, destDir, p)
		}
	}

	restoredCtrl := NewControl(restored)
	t.Cleanup(restoredCtrl.Close)
	if str(restoredCtrl.Doctor()["language"]) != "go" {
		t.Fatalf("unexpected restored Doctor output: %#v", restoredCtrl.Doctor())
	}
	if got := len((Views{restored}).Users()); got != 25 {
		t.Fatalf("expected 25 restored users, got %d", got)
	}
}

func TestProdReadyTLSProbeUDPSkipComposeBaselineAndCLIHealthcheckUsage(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		eps := []Endpoint{{InboundID: "inb_tuic_only", Tag: "tuic-in", Protocol: "tuic", Server: "tuic.example.test", Port: 8443, SNI: "tuic.example.test"}}
		d.Exec("UPDATE nodes SET endpoints_json=? WHERE id='node_hk'", string(canonical(eps)))
	})

	tlsRes := c.probeNodeTLS("node_hk")
	items := array(tlsRes["entries"])
	if len(items) != 1 || str(mapping(items[0])["status"]) != "udp_skipped" {
		t.Fatalf("expected udp_skipped TLS probe result without TCP dial, got %#v", tlsRes)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.Value("SELECT value FROM meta WHERE key='tls-check:node_hk'") == nil {
			t.Fatal("expected tls-check:node_hk persisted in meta")
		}
	})

	pinnedImg := "ghcr.io/domoxiaojun/sing-box@sha256:" + strings.Repeat("a", 64)
	composeYAML := renderSingleContainerCompose("https://ctrl.example.com", "node_sec", "regcode", draftFor(c), NodeBootstrapOptions{
		AnyTLS: &BootstrapAnyTLS{Port: 443, CertificatePath: "/etc/ssl/cert.pem", KeyPath: "/etc/ssl/key.pem"},
	}, pinnedImg)
	for _, needle := range []string{"no-new-privileges:true", "cap_drop:", "- ALL", "NET_BIND_SERVICE", "mem_limit:", "pids_limit:"} {
		if !strings.Contains(composeYAML, needle) {
			t.Fatalf("expected security hardening %q in compose yaml:\n%s", needle, composeYAML)
		}
	}
	if cnt := strings.Count(composeYAML, "read_only: true"); cnt != 2 {
		t.Fatalf("expected read_only: true count == 2, got %d", cnt)
	}

	if code := ControllerMain([]string{"healthcheck", "ftp://invalid"}); code == 0 {
		t.Fatal("expected non-zero exit code for invalid healthcheck URL scheme")
	}
}
