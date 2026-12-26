package sbctl

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"sbctl/contracts"
)

func TestPhase3LiveConnectionRateAndSorting(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	reg := c.CreateAgentRegistration("admin", "phase3-live-reg-001", "node_hk")
	tok := str(c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        strings.Repeat("k", 40),
	}, "100.70.0.10")["agent_token"])

	t2 := time.Now().UTC().Truncate(time.Millisecond)
	t1 := t2.Add(-4 * time.Second)

	sendLive := func(sampledAt time.Time, seq int64, items []TrafficConnection) {
		snap := historySnapshot(seq, sampledAt.Format(time.RFC3339Nano), "1000", "2000")
		c.AgentTelemetry(tok, M{
			"node_id":  "node_hk",
			"snapshot": snap,
			"live": M{
				"sampled_at":         sampledAt.Format(time.RFC3339Nano),
				"upload_bps":         600,
				"download_bps":       1200,
				"active_connections": len(items),
				"rate_valid":         true,
				"active_items":       items,
			},
		})
	}

	sendLive(t1, 1, []TrafficConnection{
		{ID: "c-slow", Inbound: "anytls-in", Upload: "1000", Download: "1000", StartedAt: t1.Add(-10 * time.Second).Format(time.RFC3339Nano)},
		{ID: "c-fast", Inbound: "tuic-in", Upload: "500", Download: "500", StartedAt: t1.Add(-10 * time.Second).Format(time.RFC3339Nano)},
		{ID: "c-idle", Inbound: "anytls-in", Upload: "5000000", Download: "9000000", StartedAt: t1.Add(-60 * time.Second).Format(time.RFC3339Nano)},
	})
	sendLive(t2, 2, []TrafficConnection{
		{ID: "c-slow", Inbound: "anytls-in", Upload: "1400", Download: "1800", StartedAt: t1.Add(-10 * time.Second).Format(time.RFC3339Nano)},
		{ID: "c-fast", Inbound: "tuic-in", Upload: "2500", Download: "4500", StartedAt: t1.Add(-10 * time.Second).Format(time.RFC3339Nano)},
		{ID: "c-idle", Inbound: "anytls-in", Upload: "5000000", Download: "9000000", StartedAt: t1.Add(-60 * time.Second).Format(time.RFC3339Nano)},
	})

	snap := c.hub().LiveSnapshot([]string{"node_hk"})
	raw := object(canonical(snap))
	active := array(raw["active_items"])
	if len(active) != 3 {
		t.Fatalf("expected 3 active items, got %d", len(active))
	}
	first := mapping(active[0])
	second := mapping(active[1])
	third := mapping(active[2])
	if str(first["connection_id"]) != "c-fast" || integer(first["upload_bps"]) != 500 || integer(first["download_bps"]) != 1000 {
		t.Fatalf("unexpected fastest connection: %v", first)
	}
	if str(second["connection_id"]) != "c-slow" || integer(second["upload_bps"]) != 100 || integer(second["download_bps"]) != 200 {
		t.Fatalf("unexpected second connection: %v", second)
	}
	if str(third["connection_id"]) != "c-idle" || integer(third["upload_bps"]) != 0 || integer(third["download_bps"]) != 0 {
		t.Fatalf("idle high-byte connection should sort after active-rate items: %v", third)
	}
}

func TestPhase3RichAlertWebhooksAndAutoDrainCategory(t *testing.T) {
	c := testControl(t)
	var mu sync.Mutex
	var payloads []M
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		payloads = append(payloads, object(b))
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer srv.Close()

	// 验证 Settings 合法格式校验与拒绝非法格式
	cfgPath := filepath.Join(t.TempDir(), "server.toml")
	cfgSettings := c.Settings
	cfgSettings.AlertWebhookURL = "https://hooks.example.com/notify"
	cfgSettings.AlertWebhookFormat = "telegram"
	cfgSettings.AlertWebhookChatID = "-100123456"
	cfgBytes, err := toml.Marshal(cfgSettings)
	check(err)
	atomicWrite(cfgPath, cfgBytes, 0600)
	t.Setenv("SBCTL_CONFIG", cfgPath)
	loaded := LoadSettings()
	if loaded.AlertWebhookFormat != "telegram" || loaded.AlertWebhookChatID != "-100123456" {
		t.Fatalf("unexpected loaded webhook settings: %+v", loaded)
	}
	cfgSettings.AlertWebhookFormat = "discord"
	badBytes, err := toml.Marshal(cfgSettings)
	check(err)
	atomicWrite(cfgPath, badBytes, 0600)
	expectFault(t, "CONFIG_INVALID", func() { LoadSettings() })

	event := M{
		"event_id":    int64(101),
		"alert_id":    "alert_1",
		"category":    "auto-drain",
		"node_id":     "node_hk",
		"severity":    "high",
		"state":       "open",
		"started_at":  int64(1735689540),
		"occurred_at": int64(1735689600),
	}

	for _, tc := range []struct {
		format string
		chatID string
		check  func(M)
	}{
		{
			format: "",
			check: func(m M) {
				if len(m) != 7 || str(m["type"]) != "auto-drain" {
					t.Fatalf("default json payload must keep exact 7 fields: %v", m)
				}
			},
		},
		{
			format: "slack",
			check: func(m M) {
				if !strings.Contains(str(m["text"]), "香港") {
					t.Fatalf("slack payload missing node human name: %v", m)
				}
			},
		},
		{
			format: "bark",
			check: func(m M) {
				if str(m["group"]) != "sbctl" || !strings.Contains(str(m["body"]), "auto-drain") {
					t.Fatalf("unexpected bark payload: %v", m)
				}
			},
		},
		{
			format: "telegram",
			chatID: "-100999",
			check: func(m M) {
				if str(m["chat_id"]) != "-100999" || !strings.Contains(str(m["text"]), "香港") {
					t.Fatalf("unexpected telegram payload: %v", m)
				}
			},
		},
	} {
		s := c.Settings
		s.AlertWebhookURL = srv.URL
		s.AlertWebhookFormat = tc.format
		s.AlertWebhookChatID = tc.chatID
		hook := newAlertWebhook(s)
		hook.client = *srv.Client()
		hook.url = srv.URL
		if errCode := hook.deliver(context.Background(), event); errCode != "" {
			t.Fatalf("format %q deliver failed: %s", tc.format, errCode)
		}
		mu.Lock()
		got := payloads[len(payloads)-1]
		mu.Unlock()
		tc.check(got)
	}
}

func TestPhase3DualTrackBillingTimezoneHistoryAutoDrainAndResume(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	// 1. 验证 UTC 自定义时区下使用 .hours.json 准确切分 2025-03 账期边界（剔除 SG 00:00..07:00，即 UTC 2月28日）
	feb28 := time.Date(2025, 2, 28, 0, 0, 0, 0, trafficZone)
	mar01 := time.Date(2025, 3, 1, 0, 0, 0, 0, trafficZone)
	mar02 := time.Date(2025, 3, 2, 0, 0, 0, 0, trafficZone)
	writeHourlyFixture := func(day time.Time, buckets M) {
		atomicWrite(hoursPath(c.Settings.TrafficSnapshot, "node_hk", day.Format(time.DateOnly)), canonical(M{"hours": buckets}), 0644)
	}
	mar01Hours := M{}
	for h := 0; h < 24; h++ {
		hr := mar01.Add(time.Duration(h) * time.Hour)
		up, down := "100", "200" // 00..07 属于 UTC 二月
		if h >= 8 {
			up, down = "500", "1000" // 08..23 属于 UTC 三月 (16 小时 * 1500 = 24000)
		}
		mar01Hours[fmt.Sprintf("%02d", h)] = M{
			"from":     hr.Format(time.RFC3339Nano),
			"to":       hr.Add(time.Hour).Format(time.RFC3339Nano),
			"inbounds": M{"anytls-in": M{"upload_bytes": up, "download_bytes": down}},
		}
	}
	writeHourlyFixture(mar01, mar01Hours)
	atomicWrite(historyPath(c.Settings.TrafficSnapshot, "node_hk", mar01.Format(time.DateOnly)), canonical(M{
		"from":     mar01.Format(time.RFC3339Nano),
		"to":       mar02.Format(time.RFC3339Nano),
		"inbounds": M{"anytls-in": M{"upload_bytes": "999999", "download_bytes": "999999"}},
	}), 0644)
	mar02Hours := M{}
	for h := 0; h < 8; h++ {
		hr := mar02.Add(time.Duration(h) * time.Hour)
		mar02Hours[fmt.Sprintf("%02d", h)] = M{
			"from":     hr.Format(time.RFC3339Nano),
			"to":       hr.Add(time.Hour).Format(time.RFC3339Nano),
			"inbounds": M{"anytls-in": M{"upload_bytes": "100", "download_bytes": "200"}}, // 8 * 300 = 2400
		}
	}
	writeHourlyFixture(mar02, mar02Hours)
	_ = feb28

	utcCfg := NodeBilling{QuotaBytes: "50000", ResetDay: 1, AccountingMode: "both", WarnPercent: 80, Source: "inbounds", CycleTimezone: "UTC"}
	// 查截至 UTC 2025-03-02 00:00:00Z (= SG 2025-03-02 08:00:00)，应正好是 Mar01 08..23 = 24000（不含 Mar01 00..07 的 2400 与 Mar02 的 2400）
	viewUTC := computeNodeBillingView(c.Settings, "node_hk", utcCfg, time.Date(2025, 3, 2, 0, 0, 0, 0, time.UTC))
	if viewUTC["used_bytes"] != "24000" || viewUTC["cycle_from"] != "2025-03-01" || viewUTC["cycle_to"] != "2025-03-31" {
		t.Fatalf("UTC hourly cycle boundary failed: %v", viewUTC)
	}

	// 验证近 6 周期历史账单
	hist := Views{c.Settings}.NodeBillingHistory("node_hk", 6, time.Date(2025, 3, 15, 0, 0, 0, 0, time.UTC))
	cycles := hist["cycles"].([]M)
	if len(cycles) != 6 || cycles[0]["cycle_from"] != "2025-03-01" || cycles[1]["cycle_from"] != "2025-02-01" {
		t.Fatalf("unexpected billing history: %v", hist)
	}

	// 2. 验证 host_interface 双轨计费 + 超额自动熔断 + 调高配额自动恢复与补发凭据
	w := NewWorker(c, &fakeTransport{})
	c.CreateUser("admin", "phase3-drain-user-01", CreateUser{DisplayName: "熔断测试用户", GroupIDs: []string{"grp_hk"}}, nil)
	w.Step()
	uid := str(Views{c.Settings}.Users()[0]["id"])
	tok := strings.Split(str(c.SubscriptionLink("admin", "phase3-drain-link1", uid)["url"]), "/")[4]
	if len(c.Public.Read(tok, "surge.conf")) == 0 {
		t.Fatal("expected initial published subscription")
	}

	nowUTC := time.Now().UTC()
	resetDay := time.Now().In(trafficZone).AddDate(0, 0, -5).Day()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		b := NodeBilling{
			QuotaBytes:       "1000",
			ResetDay:         resetDay,
			AccountingMode:   "both",
			WarnPercent:      80,
			Source:           "host_interface",
			CycleTimezone:    "Asia/Singapore",
			AutoDrainPercent: 90,
		}
		saveNodeBilling(d, "node_hk", &b)
	})
	boot := "3101175f-7a05-4a53-8f59-d832389b81bc"
	s1 := nowUTC.Add(-10 * time.Second)
	s2 := nowUTC.Add(-2 * time.Second)
	tr.receiveHostInterface("node_hk", M{"name": "eth0", "boot_id": boot, "ifindex": 2, "sampled_at": s1, "rx_bytes": "100", "tx_bytes": "200"}, s1)
	tr.receiveHostInterface("node_hk", M{"name": "eth0", "boot_id": boot, "ifindex": 2, "sampled_at": s2, "rx_bytes": "500", "tx_bytes": "750"}, s2) // delta rx=400, tx=550, total=950 (>= 90% of 1000)

	w.Reconcile()
	nodeView := Views{c.Settings}.Node("node_hk")
	nb := mapping(nodeView["billing"])
	if boolean(nodeView["enabled"]) || !boolean(nb["auto_drained"]) || str(nb["source"]) != "host_interface" || str(nb["interface_used_bytes"]) != "950" {
		t.Fatalf("expected auto-drained node on host_interface billing, got node=%v billing=%v", nodeView["enabled"], nb)
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok, "surge.conf") })

	// 模拟进入新周期或提高配额上限 -> 自动恢复启用并补发凭据
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		b := NodeBilling{
			QuotaBytes:       "100000",
			ResetDay:         resetDay,
			AccountingMode:   "both",
			WarnPercent:      80,
			Source:           "host_interface",
			CycleTimezone:    "Asia/Singapore",
			AutoDrainPercent: 90,
		}
		saveNodeBilling(d, "node_hk", &b)
	})
	w.Reconcile()
	nodeResumed := Views{c.Settings}.Node("node_hk")
	nbResumed := mapping(nodeResumed["billing"])
	if !boolean(nodeResumed["enabled"]) || boolean(nbResumed["auto_drained"]) {
		t.Fatalf("expected auto-resumed node after quota increase: enabled=%v auto_drained=%v", nodeResumed["enabled"], nbResumed["auto_drained"])
	}
	w.Step() // 执行补发出的新凭据任务并发布订阅
	if len(c.Public.Read(tok, "surge.conf")) == 0 {
		t.Fatal("expected subscription republished after auto-resume")
	}
}

func TestPhase3UserExpiryAutoDisableAndEnableGuard(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	w := NewWorker(c, &fakeTransport{})
	futureExp := time.Now().UTC().Add(24 * time.Hour).Format(time.RFC3339)
	c.CreateUser("admin", "phase3-exp-create1", CreateUser{
		DisplayName:     "限时用户",
		GroupIDs:        []string{"grp_hk"},
		ExpiresAt:       &futureExp,
		QuotaLimitBytes: "5368709120",
	}, nil)
	w.Step()
	u := Views{c.Settings}.Users()[0]
	uid := str(u["id"])
	if str(u["expires_at"]) == "" || str(u["quota_limit_bytes"]) != "5368709120" {
		t.Fatalf("expected user expires_at and quota_limit_bytes persisted, got %v", u)
	}
	tok := strings.Split(str(c.SubscriptionLink("admin", "phase3-exp-link1", uid)["url"]), "/")[4]
	if len(c.Public.Read(tok, "surge.conf")) == 0 {
		t.Fatal("expected published subscription before expiry")
	}

	// 将到期时间推进至过去并触发 Worker.Reconcile()
	pastExp := time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE user_management SET expires_at=? WHERE user_id=?", pastExp, uid)
	})
	w.Reconcile()
	uAfter := Views{c.Settings}.User(uid)
	if str(uAfter["status"]) != "disabled" || str(uAfter["subscription_state"]) != "revoked" {
		t.Fatalf("expected expired user disabled and revoked: %v", uAfter)
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok, "surge.conf") })

	// 到期状态下禁止直接重新启用
	expectFault(t, "USER_EXPIRED", func() {
		c.EnableUser("admin", "phase3-exp-reenable1", uid, EnableUser{Revision: int64Ptr(integer(uAfter["revision"])), Reason: "尝试启用已过期账号"})
	})

	// 清空到期时间后，还需要可读的账本来核验流量上限。
	ver := integer(uAfter["metadata_version"])
	c.EditUser("admin", "phase3-exp-edit1", uid, UserMetadata{
		Version:         &ver,
		DisplayName:     "限时用户",
		Note:            "续期为永久",
		ExpiresAt:       strPtr(""),
		QuotaLimitBytes: "10737418240",
	})
	expectFault(t, "TRAFFIC_UNAVAILABLE", func() {
		c.EnableUser("admin", "phase3-exp-reenable2", uid, EnableUser{Revision: int64Ptr(integer(uAfter["revision"])), Reason: "续期恢复启用"})
	})
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	c.EnableUser("admin", "phase3-exp-reenable2", uid, EnableUser{Revision: int64Ptr(integer(uAfter["revision"])), Reason: "续期恢复启用"})
	w.Step()
	uEnabled := Views{c.Settings}.User(uid)
	if str(uEnabled["status"]) != "active" || uEnabled["expires_at"] != nil || str(uEnabled["quota_limit_bytes"]) != "10737418240" {
		t.Fatalf("expected re-enabled user with cleared expiry: %v", uEnabled)
	}
}

func TestPhase4GroupManagementRoutesFiveInOneAndContracts(t *testing.T) {
	c := testControl(t)
	c.Register(M{
		"id":            "node_sg",
		"name":          "新加坡",
		"region":        "sg",
		"location":      "新加坡",
		"connection":    M{"address": "100.70.0.3"},
		"endpoints":     []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: "sg.test", Port: 443, SNI: "sg.test"}, {Protocol: "tuic", Tag: "tuic-in", Server: "sg.test", Port: 443, SNI: "sg.test"}},
		"template_hash": strings.Repeat("a", 64),
		"image_digest":  "sha256:" + strings.Repeat("b", 64),
		"group_id":      "grp_sg",
		"group_name":    "新加坡",
	})
	markTestEndpointsVerified(c)
	w := NewWorker(c, &fakeTransport{})

	expAt := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	c.CreateUser("admin", "phase4-u-create1", CreateUser{
		DisplayName:     "全生态用户",
		Note:            "测试五合一与路由",
		GroupIDs:        []string{"grp_hk"},
		ExpiresAt:       &expAt,
		QuotaLimitBytes: "21474836480",
	}, nil)
	w.Step()
	uid := str(Views{c.Settings}.Users()[0]["id"])

	// 1. 多分组 SaveGroup 添加 node_sg 到 grp_hk，自动增发凭据；再移除 node_sg，自动撤销；验证 GROUP_IN_USE 保护
	resAdd := c.SaveGroup("admin", "phase4-grp-add-001", SaveGroupInput{ID: "grp_hk", Name: "香港优选", NodeIDs: []string{"node_hk", "node_sg"}})
	if integer(resAdd["reconciled_users"]) != 1 {
		t.Fatalf("expected 1 reconciled user after adding node_sg to grp_hk: %v", resAdd)
	}
	w.Step()
	if integer((Views{c.Settings}).User(uid)["node_count"]) != 2 {
		t.Fatalf("expected user node_count=2 after SaveGroup add, got %v", (Views{c.Settings}).User(uid))
	}

	resRem := c.SaveGroup("admin", "phase4-grp-rem-001", SaveGroupInput{ID: "grp_hk", Name: "香港优选", NodeIDs: []string{"node_hk"}})
	if integer(resRem["reconciled_users"]) != 1 {
		t.Fatalf("expected 1 reconciled user after removing node_sg from grp_hk: %v", resRem)
	}
	w.Step()
	if integer((Views{c.Settings}).User(uid)["node_count"]) != 1 {
		t.Fatalf("expected user node_count=1 after SaveGroup remove, got %v", (Views{c.Settings}).User(uid))
	}
	expectFault(t, "GROUP_IN_USE", func() { c.DeleteGroup("admin", "grp_hk") })
	c.SaveGroup("admin", "phase4-grp-tmp-001", SaveGroupInput{ID: "grp_tmp", Name: "临时组", NodeIDs: []string{"node_sg"}})
	if del := c.DeleteGroup("admin", "grp_tmp"); del["deleted"] != true {
		t.Fatalf("expected temp group deleted: %v", del)
	}

	// 2. 配置中转路由覆盖并刷新五合一订阅
	routesRes := c.SaveNodeRoutes("admin", "phase4-routes-001", "node_hk", SaveNodeRoutesInput{
		Routes: []NodeRouteItem{{
			InboundID:      "*",
			RouteLabel:     "香港IEPL专线",
			ServerOverride: "hk-iepl.example.net",
			PortOverride:   8443,
		}},
	})
	if len(routesRes["routes"].([]M)) != 1 {
		t.Fatalf("unexpected routes saved: %v", routesRes)
	}
	links := c.SubscriptionLink("admin", "phase4-sub-link1", uid)
	token := strings.Split(str(links["url"]), "/")[4]
	if str(links["adaptive_url"]) != c.Settings.PublicBaseURL+"/s/"+token || !strings.HasSuffix(str(links["singbox_url"]), "/sing-box.json") || !strings.HasSuffix(str(links["v2ray_url"]), "/v2ray.txt") || !strings.HasSuffix(str(links["proxies_url"]), "/proxies.yaml") {
		t.Fatalf("unexpected 5-in-1 subscription links: %v", links)
	}

	// 验证全部 5 个文件内容均生效了中转覆盖域名、端口与节点名
	surgeBody := string(c.Public.Read(token, "surge.conf"))
	if !strings.Contains(surgeBody, "香港IEPL专线") || !strings.Contains(surgeBody, "hk-iepl.example.net, 8443") {
		t.Fatalf("surge route override missing: %s", surgeBody)
	}
	var proxiesDoc M
	check(yaml.Unmarshal(c.Public.Read(token, "proxies.yaml"), &proxiesDoc))
	if len(array(proxiesDoc["proxies"])) != 2 {
		t.Fatalf("expected 2 proxies in proxies.yaml: %v", proxiesDoc)
	}
	var sbDoc M
	check(json.Unmarshal(c.Public.Read(token, "sing-box.json"), &sbDoc))
	if len(array(sbDoc["outbounds"])) != 2 || sbDoc["route"] != nil {
		t.Fatalf("invalid sing-box.json nodelist: %v", sbDoc)
	}
	v2raw, err := base64.StdEncoding.DecodeString(string(c.Public.Read(token, "v2ray.txt")))
	check(err)
	if !strings.Contains(string(v2raw), "hk-iepl.example.net:8443") {
		t.Fatalf("expected overridden host:port in decoded v2ray.txt, got: %s", string(v2raw))
	}

	// 3. 验证 PublicAPI UA 自适应协商、Subscription-Userinfo、爬虫 UA 拦截及访问审计
	pubSrv := httptest.NewServer(PublicAPI(c.Settings.PublicDir))
	defer pubSrv.Close()

	reqSurge, _ := http.NewRequest("GET", pubSrv.URL+"/s/"+token, nil)
	reqSurge.Header.Set("User-Agent", "Surge/3000")
	respSurge, err := http.DefaultClient.Do(reqSurge)
	check(err)
	bodySurge, _ := io.ReadAll(respSurge.Body)
	respSurge.Body.Close()
	if respSurge.StatusCode != 200 || !strings.Contains(string(bodySurge), "= anytls") || strings.Contains(string(bodySurge), "[Proxy Group]") {
		t.Fatalf("UA negotiation for Surge failed: %d %s", respSurge.StatusCode, string(bodySurge))
	}
	if respSurge.Header.Get("Profile-Update-Interval") != "24" {
		t.Fatalf("missing Profile-Update-Interval header: %q", respSurge.Header.Get("Profile-Update-Interval"))
	}
	uiHeader := respSurge.Header.Get("Subscription-Userinfo")
	if !strings.Contains(uiHeader, "total=21474836480") || !strings.Contains(uiHeader, "expire=") {
		t.Fatalf("missing Subscription-Userinfo header: %q", uiHeader)
	}

	reqSB, _ := http.NewRequest("GET", pubSrv.URL+"/s/"+token, nil)
	reqSB.Header.Set("User-Agent", "sing-box 1.11.0")
	respSB, err := http.DefaultClient.Do(reqSB)
	check(err)
	respSB.Body.Close()
	if respSB.StatusCode != 200 || !strings.Contains(respSB.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("UA negotiation for sing-box failed: %d %s", respSB.StatusCode, respSB.Header.Get("Content-Type"))
	}

	reqBot, _ := http.NewRequest("GET", pubSrv.URL+"/s/"+token, nil)
	reqBot.Header.Set("User-Agent", "TelegramBot (like TwitterBot)")
	respBot, err := http.DefaultClient.Do(reqBot)
	check(err)
	respBot.Body.Close()
	if respBot.StatusCode != 403 {
		t.Fatalf("expected 403 for bot UA, got %d", respBot.StatusCode)
	}

	accessReport := c.SubscriptionAccess(uid)
	if integer(accessReport["blocked_count"]) != 1 || integer(accessReport["unique_ips_24h"]) < 1 || len(accessReport["items"].([]M)) != 3 {
		t.Fatalf("unexpected subscription access report: %v", accessReport)
	}

	// 4. OpenAPI jsonschema/v6 全新管理路由契约校验
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	handler := API(c)
	var cookie *http.Cookie
	callAPI := func(method, path string, body any, origin, csrf, idem string) *httptest.ResponseRecorder {
		var data []byte
		if body != nil {
			data = canonical(body)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:4321"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		if idem != "" {
			r.Header.Set("Idempotency-Key", idem)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	loginRec := callAPI("POST", "/api/v1/session", M{"login_name": "admin", "password": "only-a-test-password"}, "https://admin.test", "", "")
	if loginRec.Code != 200 {
		t.Fatalf("login failed: %d", loginRec.Code)
	}
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == CookieName {
			cookie = ck
		}
	}
	csrf := str(object(loginRec.Body.Bytes())["csrf_token"])

	schemaDoc := object(contracts.OpenAPI)
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", schemaDoc))
	validate := func(openapiPath, method string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("%s %s returned %d: %s", method, openapiPath, rec.Code, rec.Body.String())
		}
		ptr := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll(openapiPath, "/", "~1") + "/" + method + "/responses/200/content/application~1json/schema"
		s, err := compiler.Compile(ptr)
		check(err)
		var v any
		check(json.Unmarshal(rec.Body.Bytes(), &v))
		if err := s.Validate(v); err != nil {
			t.Fatalf("schema mismatch for %s %s: %v", method, openapiPath, err)
		}
	}

	validate("/api/v1/nodes/{id}/billing/history", "get", callAPI("GET", "/api/v1/nodes/node_hk/billing/history?cycles=4", nil, "", "", ""))
	validate("/api/v1/nodes/{id}/routes", "get", callAPI("GET", "/api/v1/nodes/node_hk/routes", nil, "", "", ""))
	validate("/api/v1/nodes/{id}/routes", "post", callAPI("POST", "/api/v1/nodes/node_hk/routes", SaveNodeRoutesInput{Routes: []NodeRouteItem{{InboundID: "*", RouteLabel: "香港直连", ServerOverride: "", PortOverride: 0}}}, "https://admin.test", csrf, "api-routes-contract-01"))
	validate("/api/v1/groups", "post", callAPI("POST", "/api/v1/groups", SaveGroupInput{ID: "grp_contract", Name: "契约测试组", NodeIDs: []string{"node_sg"}}, "https://admin.test", csrf, "api-groups-contract-01"))
	validate("/api/v1/groups/{id}", "delete", callAPI("DELETE", "/api/v1/groups/grp_contract", nil, "https://admin.test", csrf, ""))
	validate("/api/v1/users/{id}/subscription-access", "get", callAPI("GET", "/api/v1/users/"+uid+"/subscription-access", nil, "", "", ""))
}

func int64Ptr(v int64) *int64 { return &v }
func strPtr(v string) *string { return &v }
