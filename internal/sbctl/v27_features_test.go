package sbctl

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestV27RawInboundOutboundEncryptionAndValidation(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	h := AdminOnlyAPI(c)
	callAPI, _ := newV22APITestHelper(t, c, h)

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT OR REPLACE INTO node_management(node_id,version,binding_json,checked_at) VALUES('node_hk',1,?,?)",
			string(canonical(M{"container": "sing-box", "config_dir": "/etc/sing-box"})), now())
	})
	cfg := c.NodeConfig("node_hk")
	var draft NodeDraft
	decode(canonical(cfg["draft"]), &draft)

	// 1. Submit protocol_change create_raw and verify secret private_key is encrypted at rest in node_jobs
	rawInbound := M{
		"type":        "vless",
		"tag":         "vless-reality-new",
		"listen":      "::",
		"listen_port": 8443,
		"users":       []any{M{"name": "local_user", "uuid": "11111111-2222-3333-4444-555555555555", "flow": "xtls-rprx-vision"}},
		"tls": M{
			"enabled":     true,
			"server_name": "www.microsoft.com",
			"reality": M{
				"enabled":     true,
				"private_key": "SUPER_SECRET_REALITY_PRIVKEY_DO_NOT_STORE_PLAIN",
				"short_id":    []string{"0102030405060708"},
			},
		},
	}
	res := callAPI("POST", "/api/v1/node-jobs", M{
		"kind":             "protocol_change",
		"draft":            draft,
		"expected_version": 1,
		"inspection_id":    "",
		"protocol_change": M{
			"action":            "create_raw",
			"base_hash":         strings.Repeat("a", 64),
			"tag":               "vless-reality-new",
			"subscription_host": "hk.example.com",
			"raw_inbound":       rawInbound,
		},
	}, "v27-create-raw-001")
	if res.Code != 202 {
		t.Fatalf("create_raw submit failed: %d %s", res.Code, res.Body.String())
	}
	jobID := str(object(res.Body.Bytes())["job_id"])
	var storedInput string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		storedInput = str(d.Value("SELECT input_json FROM node_jobs WHERE id=?", jobID))
		// Mark completed so subsequent outbound_change doesn't hit NODE_BUSY
		d.Exec("UPDATE node_jobs SET state='completed' WHERE id=?", jobID)
	})
	if strings.Contains(storedInput, "SUPER_SECRET_REALITY_PRIVKEY_DO_NOT_STORE_PLAIN") {
		t.Fatalf("raw_inbound secret must be encrypted at rest in node_jobs")
	}
	decoded := decodeNodeInput(c, storedInput)
	if decoded.Change == nil || str(mapping(mapping(decoded.Change.RawInbound["tls"])["reality"])["private_key"]) != "SUPER_SECRET_REALITY_PRIVKEY_DO_NOT_STORE_PLAIN" {
		t.Fatalf("failed to decrypt raw_inbound from node_jobs: %#v", decoded.Change)
	}

	// 2. Submit outbound_change upsert and verify encryption at rest + delete protection on direct/block
	obRes := callAPI("POST", "/api/v1/node-jobs", M{
		"kind":             "outbound_change",
		"draft":            draft,
		"expected_version": 1,
		"inspection_id":    "",
		"outbound_change": M{
			"action":    "upsert",
			"base_hash": strings.Repeat("b", 64),
			"tag":       "warp-out",
			"outbound": M{
				"type":        "wireguard",
				"tag":         "warp-out",
				"server":      "engage.cloudflareclient.com",
				"server_port": 2408,
				"private_key": "SUPER_SECRET_WG_PRIVKEY",
			},
		},
	}, "v27-outbound-upsert-001")
	if obRes.Code != 202 {
		t.Fatalf("outbound_change upsert failed: %d %s", obRes.Code, obRes.Body.String())
	}
	obJobID := str(object(obRes.Body.Bytes())["job_id"])
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		storedInput = str(d.Value("SELECT input_json FROM node_jobs WHERE id=?", obJobID))
		d.Exec("UPDATE node_jobs SET state='completed' WHERE id=?", obJobID)
	})
	if strings.Contains(storedInput, "SUPER_SECRET_WG_PRIVKEY") {
		t.Fatalf("outbound secret must be encrypted at rest in node_jobs")
	}
	decodedOb := decodeNodeInput(c, storedInput)
	if decodedOb.OutboundChange == nil || str(decodedOb.OutboundChange.Outbound["private_key"]) != "SUPER_SECRET_WG_PRIVKEY" {
		t.Fatalf("failed to decrypt outbound_change: %#v", decodedOb.OutboundChange)
	}

	// Deleting built-in direct outbound must be rejected with 422
	badDel := callAPI("POST", "/api/v1/node-jobs", M{
		"kind":             "outbound_change",
		"draft":            draft,
		"expected_version": 1,
		"inspection_id":    "",
		"outbound_change": M{
			"action":    "delete",
			"base_hash": strings.Repeat("b", 64),
			"tag":       "direct",
		},
	}, "v27-outbound-del-direct")
	if badDel.Code != 422 {
		t.Fatalf("expected 422 when deleting direct outbound, got %d %s", badDel.Code, badDel.Body.String())
	}
}

func TestV27RouteSimulateHistoryRollbackLogsMetricsAndCosts(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	h := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, h)

	auditBlockRule := M{"domain": []string{"blocked.example.com"}, "action": "reject"}
	seedCfg := M{
		"log": M{"level": "info"},
		"dns": M{"servers": []any{M{"tag": "local", "type": "local"}}},
		"ntp": M{},
		"route": M{
			"final": "direct",
			"rules": []any{
				M{"action": "sniff"},
				auditBlockRule,
				M{"domain_suffix": []string{".openai.com"}, "outbound": "warp-out"},
				M{"ip_cidr": []string{"198.51.100.0/24"}, "outbound": "relay-jp"},
			},
		},
		"outbounds": []any{
			M{"tag": "direct", "type": "direct"},
			M{"tag": "warp-out", "type": "wireguard"},
			M{"tag": "relay-jp", "type": "vless"},
		},
	}
	oldHistCfg := M{
		"log":   M{"level": "warn"},
		"dns":   M{},
		"ntp":   M{},
		"route": M{"final": "direct", "rules": []any{M{"action": "sniff"}}},
	}
	var historyID int64
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT OR REPLACE INTO node_management(node_id,version,binding_json,checked_at) VALUES('node_hk',2,?,?)",
			string(canonical(M{"container": "sing-box", "config_dir": "/etc/sing-box"})), now())
		d.Exec("INSERT OR REPLACE INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,checked_at,updated_at) VALUES('node_hk',5,?,'epoch-5',?,?,'synced',?,?)",
			digest(seedCfg), c.Vault.Encrypt(seedCfg), c.Vault.Encrypt(M{}), now(), now())
		putMeta(d, "traffic-audit-applied:node_hk", string(canonical([]string{digest(auditBlockRule)})))
		recordNodeConfigHistory(d, c.Vault, "node_hk", 4, digest(oldHistCfg), "controller", "synced", "旧路由快照", oldHistCfg)
		historyID = integer(d.Value("SELECT id FROM node_config_history WHERE node_id='node_hk' ORDER BY id DESC LIMIT 1"))
		// Save node billing with cost & upcoming renewal (in 3 days)
		renewDate := time.Now().In(trafficZone).AddDate(0, 0, 3).Format(time.DateOnly)
		b := defaultNodeBilling()
		b.MonthlyCost = 30.0
		b.Currency = "USD"
		b.BillingCycle = "quarterly"
		b.RenewAt = renewDate
		b.RenewRemindDays = 7
		saveNodeBilling(d, "node_hk", &b)
	})

	// 1. Route simulator: hits global audit block rule
	sim1 := validateOpenAPI("/api/v1/nodes/{id}/route/simulate", "post", callAPI("POST", "/api/v1/nodes/node_hk/route/simulate", M{
		"domain": "blocked.example.com", "port": 443, "network": "tcp",
	}, ""))
	if !boolean(sim1["matched"]) || str(sim1["action"]) != "reject" || !boolean(sim1["audit_blocked"]) {
		t.Fatalf("expected audit reject hit, got %#v", sim1)
	}

	// 2. Route simulator: hits domain_suffix -> warp-out
	sim2 := validateOpenAPI("/api/v1/nodes/{id}/route/simulate", "post", callAPI("POST", "/api/v1/nodes/node_hk/route/simulate", M{
		"domain": "api.openai.com", "port": 443,
	}, ""))
	if !boolean(sim2["matched"]) || str(sim2["outbound"]) != "warp-out" || str(sim2["outbound_type"]) != "wireguard" {
		t.Fatalf("expected warp-out match, got %#v", sim2)
	}

	// 3. Route simulator: hits ip_cidr -> relay-jp
	sim3 := validateOpenAPI("/api/v1/nodes/{id}/route/simulate", "post", callAPI("POST", "/api/v1/nodes/node_hk/route/simulate", M{
		"ip": "198.51.100.42", "port": 443,
	}, ""))
	if !boolean(sim3["matched"]) || str(sim3["outbound"]) != "relay-jp" {
		t.Fatalf("expected relay-jp match, got %#v", sim3)
	}

	// 4. Config history rollback API -> 202
	rbResp := callAPI("POST", fmt.Sprintf("/api/v1/nodes/node_hk/config/history/%d/rollback", historyID), M{"section": "route"}, "v27-rollback-0001")
	if rbResp.Code != 202 {
		t.Fatalf("rollback failed: %d %s", rbResp.Code, rbResp.Body.String())
	}
	rbObj := object(rbResp.Body.Bytes())
	if str(rbObj["section"]) != "route" || str(rbObj["job_id"]) == "" {
		t.Fatalf("unexpected rollback response: %#v", rbObj)
	}

	// 5. Host metrics ingestion + GET /api/v1/nodes/{id}/metrics + resource overload alert
	sample, ok := parseHostMetricsSample(M{
		"cpu_percent":       42.5,
		"load_avg_1":        0.85,
		"mem_used_bytes":    int64(950 * 1024 * 1024),
		"mem_total_bytes":   int64(1000 * 1024 * 1024),
		"disk_used_bytes":   int64(10 * 1024 * 1024 * 1024),
		"disk_total_bytes":  int64(40 * 1024 * 1024 * 1024),
		"process_rss_bytes": int64(52 * 1024 * 1024),
		"open_fds":          128,
		"fd_limit":          65536,
		"goroutines":        88,
		"uptime_sec":        3600,
	}, time.Now().UTC())
	if !ok {
		t.Fatalf("expected valid host metrics sample")
	}
	c.hub().RecordHostMetrics("node_hk", sample, time.Now().UTC())
	metricsObj := validateOpenAPI("/api/v1/nodes/{id}/metrics", "get", callAPI("GET", "/api/v1/nodes/node_hk/metrics", nil, ""))
	if !boolean(metricsObj["available"]) || floatVal(mapping(metricsObj["latest"])["mem_percent"]) != 95.0 {
		t.Fatalf("unexpected metrics payload: %#v", metricsObj)
	}

	// Worker alert sweep opens both node-resource (95% mem) and node-renewal (3 days <= 7 days)
	w := NewWorker(c, nil)
	w.checkNodeResourceAndRenewalAlerts()
	var resAlert, renAlert string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		resAlert = str(d.Value("SELECT state FROM alerts WHERE dedupe_key='node-resource:node_hk'"))
		renAlert = str(d.Value("SELECT state FROM alerts WHERE dedupe_key='node-renewal:node_hk'"))
	})
	if resAlert != "open" || renAlert != "open" {
		t.Fatalf("expected both node-resource and node-renewal alerts open, got resource=%q renewal=%q", resAlert, renAlert)
	}

	// 6. Overview costs API + OpenAPI contract validation
	costsObj := validateOpenAPI("/api/v1/overview/costs", "get", callAPI("GET", "/api/v1/overview/costs", nil, ""))
	if !boolean(costsObj["has_configured"]) {
		t.Fatalf("expected has_configured=true in costs summary: %#v", costsObj)
	}
	totals := array(costsObj["totals_by_currency"])
	if len(totals) != 1 || floatVal(mapping(totals[0])["monthly_total"]) != 10.0 {
		t.Fatalf("expected 30 USD/quarterly == 10.0 USD/month, got %#v", totals)
	}
	if len(array(costsObj["upcoming_renewals"])) != 1 {
		t.Fatalf("expected 1 upcoming renewal, got %#v", costsObj["upcoming_renewals"])
	}

	// 7. Pure Nodelist Portal HTML check: must expose mihomo.yaml / sing-box.json / surge.conf / v2ray.txt and NOT clash.yaml full profile
	portalHTML := string(renderSubscriptionPortalHTML(httptest.NewRequest("GET", "https://sub.test/s/tok/portal", nil), strings.Repeat("a", 48), M{"portal": M{"name": "Alice"}}, []M{{"name": "HK-01", "region": "hk", "protocol": "anytls"}}))
	if strings.Contains(portalHTML, "Clash / Mihomo 完整配置") || strings.Contains(portalHTML, "/clash.yaml") || strings.Contains(portalHTML, "/sing-box-profile.json") {
		t.Fatalf("portal HTML must only expose pure nodelist links")
	}
	if !strings.Contains(portalHTML, "/mihomo.yaml") || !strings.Contains(portalHTML, "/sing-box.json") || !strings.Contains(portalHTML, "/surge.conf") {
		t.Fatalf("portal HTML missing expected nodelist endpoints")
	}
}

func TestV27TelegramBotPalmConsoleAndCallbacks(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	initialize(c.Settings.TrafficDB, "traffic")

	// Create a user and configure node cost so /user, /reset, /costs, /block all work end-to-end
	var grpID string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		grpID = str(d.Value("SELECT id FROM groups LIMIT 1"))
	})
	_ = c.CreateUser("admin", "v27-tg-user-00001", CreateUser{DisplayName: "AliceBot", GroupIDs: []string{grpID}}, nil)
	var uid string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		uid = str(d.Value("SELECT id FROM users WHERE display_name='AliceBot' LIMIT 1"))
		b := defaultNodeBilling()
		b.MonthlyCost = 15
		b.Currency = "USD"
		b.RenewAt = time.Now().In(trafficZone).AddDate(0, 0, 5).Format(time.DateOnly)
		saveNodeBilling(d, "node_hk", &b)
		d.Exec("INSERT OR REPLACE INTO node_management(node_id,version,binding_json,checked_at) VALUES('node_hk',1,?,?)",
			string(canonical(M{"container": "sing-box", "config_dir": "/etc/sing-box"})), now())
		d.Exec("INSERT OR REPLACE INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,checked_at,updated_at) VALUES('node_hk',1,?,'ep1',?,?,'synced',?,?)",
			digest(M{"route": M{"final": "direct"}}), c.Vault.Encrypt(M{"route": M{"final": "direct", "rules": []any{}}}), c.Vault.Encrypt(M{}), now(), now())
	})

	// 1. /user returns details + inline keyboard buttons
	userReply := c.handleTelegramBotCommandRich("/user", "AliceBot")
	if !strings.Contains(userReply.HTML, "AliceBot") || len(userReply.Buttons) == 0 {
		t.Fatalf("expected rich /user reply with inline buttons, got %#v", userReply)
	}

	// 2. /costs returns monthly summary
	costsReply := c.handleTelegramBotCommandRich("/costs", "")
	if !strings.Contains(costsReply.HTML, "15.00 USD") {
		t.Fatalf("expected /costs summary with 15.00 USD, got %s", costsReply.HTML)
	}

	// 3. /block smart-infers domain & blocks across fleet
	blkReply := c.handleTelegramBotCommandRich("/block", "tracker.bad.test")
	if !strings.Contains(blkReply.HTML, "domain = tracker.bad.test") {
		t.Fatalf("expected /block confirmation, got %s", blkReply.HTML)
	}
	if kind, val := inferQuickBlockKindAndValue("203.0.113.5"); kind != "ip_cidr" || val != "203.0.113.5/32" {
		t.Fatalf("unexpected IP inference: %s %s", kind, val)
	}
	if kind, val := inferQuickBlockKindAndValue("25"); kind != "port" || val != "25" {
		t.Fatalf("unexpected port inference: %s %s", kind, val)
	}
	if kind, val := inferQuickBlockKindAndValue("*.ads.test"); kind != "domain_suffix" || val != "ads.test" {
		t.Fatalf("unexpected suffix inference: %s %s", kind, val)
	}

	// 4. /reset resets user quota cleanly
	resetReply := c.handleTelegramBotCommandRich("/reset", uid)
	if !strings.Contains(resetReply.HTML, "已重置用户") {
		t.Fatalf("expected /reset success, got %s", resetReply.HTML)
	}

	// 5. Callback query polling loop authenticates chat_id and answers callback
	var mu sync.Mutex
	var answered, sentMessages int
	var gotReplyMarkup bool
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/getUpdates"):
			mu.Lock()
			first := answered == 0
			mu.Unlock()
			if first {
				_ = json.NewEncoder(w).Encode(M{
					"ok": true,
					"result": []M{
						// Unauthorized chat_id must be ignored
						{"update_id": 100, "callback_query": M{"id": "cb-bad", "data": "cb:costs", "message": M{"date": time.Now().Unix(), "chat": M{"id": 999999}}}},
						// Authorized chat_id triggers callback
						{"update_id": 101, "callback_query": M{"id": "cb-ok", "data": "cb:costs", "message": M{"date": time.Now().Unix(), "chat": M{"id": 123456}}}},
						// Authorized /status sends reply_markup inline keyboard
						{"update_id": 102, "message": M{"date": time.Now().Unix(), "text": "/status", "chat": M{"id": 123456}}},
					},
				})
				return
			}
			_ = json.NewEncoder(w).Encode(M{"ok": true, "result": []M{}})
		case strings.Contains(r.URL.Path, "/answerCallbackQuery"):
			mu.Lock()
			answered++
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(M{"ok": true})
		case strings.Contains(r.URL.Path, "/sendMessage"):
			var body M
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sentMessages++
			if body["reply_markup"] != nil {
				gotReplyMarkup = true
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(M{"ok": true})
		}
	}))
	defer tgSrv.Close()

	c.alertWebhookTransport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		clone := req.Clone(req.Context())
		clone.URL.Scheme = "http"
		clone.URL.Host = strings.TrimPrefix(tgSrv.URL, "http://")
		return tgSrv.Client().Transport.RoundTrip(clone)
	})
	enabled := true
	botOn := true
	chatID := "123456"
	c.SaveNotificationSettings("admin", "v27-tg-bot-cfg-0001", NotificationSettingsInput{
		Enabled:            &enabled,
		Format:             "telegram",
		BotToken:           "123456789:AAHtestToken1234567890abcdefgh",
		ChatID:             &chatID,
		TelegramBotEnabled: &botOn,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		c.runTelegramBotLoop(ctx)
		close(done)
	}()
	deadline := time.Now().Add(1500 * time.Millisecond)
	for time.Now().Before(deadline) {
		mu.Lock()
		ok := answered == 1 && sentMessages >= 2 && gotReplyMarkup
		mu.Unlock()
		if ok {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	cancel()
	<-done

	mu.Lock()
	defer mu.Unlock()
	if answered != 1 {
		t.Fatalf("expected exactly 1 authorized callback answered, got %d", answered)
	}
	if sentMessages < 2 || !gotReplyMarkup {
		t.Fatalf("expected >=2 sent messages with inline keyboard markup, got sent=%d markup=%v", sentMessages, gotReplyMarkup)
	}
}
