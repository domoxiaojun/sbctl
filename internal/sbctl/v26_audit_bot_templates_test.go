package sbctl

import (
	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

type testRoundTripFunc func(*http.Request) (*http.Response, error)

func (f testRoundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestV26AuditRulesMergeAndASNFiltering(t *testing.T) {
	t.Parallel()

	// 1. Verify managed audit rules always insert AFTER sniff/hijack-dns and preserve custom rules
	initialRoute := M{
		"final": "direct",
		"rules": []any{
			M{"action": "sniff"},
			M{"protocol": "dns", "action": "hijack-dns"},
			M{"domain_suffix": []string{".openai.com"}, "outbound": "warp-out"},
		},
	}
	p1 := TrafficAuditPolicy{
		BlockBitTorrent: true,
		BlockSMTP:       true,
		BlockedDomains:  []string{"bad.example.com"},
	}
	rules1 := compileTrafficAuditRules(p1)
	merged1, hashes1 := mergeManagedAuditRulesIntoRoute(initialRoute, nil, rules1)
	list1 := array(merged1["rules"])
	if len(list1) != 3+len(rules1) {
		t.Fatalf("expected %d rules, got %d: %v", 3+len(rules1), len(list1), list1)
	}
	if str(mapping(list1[0])["action"]) != "sniff" || str(mapping(list1[1])["action"]) != "hijack-dns" {
		t.Fatalf("leading sniff/hijack-dns rules must remain at top: %v", list1[:2])
	}
	if str(mapping(list1[len(list1)-1])["outbound"]) != "warp-out" {
		t.Fatalf("operator custom rule must be preserved at tail: %v", list1[len(list1)-1])
	}

	// Updating policy replaces only previous managed rules cleanly without duplicating
	p2 := TrafficAuditPolicy{
		BlockBitTorrent: false,
		BlockPrivateIP:  true,
		BlockedIPCIDRs:  []string{"203.0.113.10/32"},
	}
	rules2 := compileTrafficAuditRules(p2)
	merged2, _ := mergeManagedAuditRulesIntoRoute(merged1, hashes1, rules2)
	list2 := array(merged2["rules"])
	if len(list2) != 3+len(rules2) {
		t.Fatalf("expected old managed rules replaced cleanly (len=%d), got %d: %v", 3+len(rules2), len(list2), list2)
	}
	for _, r := range list2 {
		if str(mapping(r)["domain"]) == "bad.example.com" {
			t.Fatalf("stale audit rule should have been removed: %v", list2)
		}
	}

	// 2. Full HTTP API + OpenAPI contract test for audit-policy & quick block
	c := testControl(t)
	seedNodeConfig := M{
		"log":       M{"level": "info"},
		"dns":       M{},
		"ntp":       M{},
		"route":     initialRoute,
		"inbounds":  []any{},
		"outbounds": []any{M{"type": "direct", "tag": "direct"}},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT OR REPLACE INTO node_management(node_id,version,binding_json,checked_at) VALUES('node_hk',1,?,?)",
			string(canonical(M{"container": "sing-box", "config_dir": "/etc/sing-box"})), now())
		d.Exec("INSERT OR REPLACE INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,checked_at,updated_at) VALUES('node_hk',1,?,'epoch-1',?,?,'synced',?,?)",
			digest(seedNodeConfig), c.Vault.Encrypt(seedNodeConfig), c.Vault.Encrypt(M{}), now(), now())
	})

	h := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, h)

	// GET /api/v1/settings/audit-policy
	view := validateOpenAPI("/api/v1/settings/audit-policy", "get", callAPI("GET", "/api/v1/settings/audit-policy", nil, ""))
	if integer(view["managed_rules_count"]) != 0 {
		t.Fatalf("expected 0 initial audit rules, got %v", view)
	}

	// POST /api/v1/settings/audit-policy with apply_scope=all
	saved := validateOpenAPI("/api/v1/settings/audit-policy", "post", callAPI("POST", "/api/v1/settings/audit-policy", M{
		"block_bittorrent":        true,
		"block_smtp":              true,
		"blocked_domain_suffixes": []string{"ads.example.com"},
		"alert_blocked_threshold": 2,
		"apply_scope":             "all",
	}, "v26-audit-policy-save-0001"))
	if integer(saved["managed_rules_count"]) != 3 {
		t.Fatalf("expected 3 compiled rules, got %v", saved)
	}
	jobs := array(saved["submitted_jobs"])
	if len(jobs) != 1 || str(mapping(jobs[0])["status"]) != "queued" {
		t.Fatalf("expected queued config_change job for node_hk, got %v", jobs)
	}

	// POST /api/v1/traffic/connections/block (policy_only to avoid node_busy while first job queued)
	blk := validateOpenAPI("/api/v1/traffic/connections/block", "post", callAPI("POST", "/api/v1/traffic/connections/block", M{
		"kind":  "ip_cidr",
		"value": "198.51.100.77",
		"scope": "policy_only",
	}, "v26-quick-block-0001"))
	if str(blk["blocked_value"]) != "198.51.100.77/32" {
		t.Fatalf("expected normalized CIDR, got %v", blk)
	}

	// Verify violation spike alert check
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	s := historySnapshot(1, time.Now().UTC().Format(time.RFC3339Nano), "100", "200")
	s.Connections = []TrafficConnection{
		{ID: "blk1", InboundID: "in1", Inbound: "in", InboundType: "vless", Network: "tcp", Destination: "bad.example.com:443", Outbound: "block", OutboundType: "block", Upload: "10", Download: "20", StartedAt: time.Now().UTC().Add(-5 * time.Minute).Format(time.RFC3339Nano), ClosedAt: time.Now().UTC().Add(-4 * time.Minute).Format(time.RFC3339Nano)},
		{ID: "blk2", InboundID: "in1", Inbound: "in", InboundType: "vless", Network: "tcp", Destination: "bad2.example.com:443", Outbound: "reject", OutboundType: "reject", Upload: "10", Download: "20", StartedAt: time.Now().UTC().Add(-3 * time.Minute).Format(time.RFC3339Nano), ClosedAt: time.Now().UTC().Add(-2 * time.Minute).Format(time.RFC3339Nano)},
	}
	s.Seal()
	tr.Ingest("node_hk", s)
	NewWorker(c, nil).checkAuditViolationAlerts()
	var alertCnt int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		alertCnt = integer(d.Value("SELECT count(*) FROM alerts WHERE dedupe_key='audit-policy:blocked-spike' AND state='open'"))
	})
	if alertCnt != 1 {
		t.Fatalf("expected blocked-spike alert raised, got count=%d", alertCnt)
	}

	// Verify ASN summary dimensions exist in /api/v1/traffic/connections OpenAPI response
	connReport := validateOpenAPI("/api/v1/traffic/connections", "get", callAPI("GET", "/api/v1/traffic/connections?summary_by=destination_asns,source_asns", nil, ""))
	summary := mapping(connReport["summary"])
	if summary["destination_asns"] == nil || summary["source_asns"] == nil {
		t.Fatalf("expected source_asns and destination_asns in summary, got %v", summary)
	}
}

func TestV26TelegramBotCommandsAndPolling(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.IPGeoWorldMMDB = testCityMMDB
	c.connectionGeo = loadConnectionGeo(c.Settings)
	defer c.connectionGeo.Close()

	// Seed an open alert so /alerts & /ackall have real data
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		alert(d, "test:bot-alert", "测试节点告警", "测试 Telegram 机器人响应", "high", nil)
	})

	if cmd, arg, ok := parseTelegramCommand("/ip@sbctl_ops_bot 81.2.69.142"); !ok || cmd != "/ip" || arg != "81.2.69.142" {
		t.Fatalf("parseTelegramCommand failed: %q %q %v", cmd, arg, ok)
	}

	if out := c.handleTelegramBotCommand("/help", ""); !strings.Contains(out, "/status") || !strings.Contains(out, "/ip") {
		t.Fatalf("unexpected /help output: %s", out)
	}
	if out := c.handleTelegramBotCommand("/status", ""); !strings.Contains(out, "舰队实时状态") {
		t.Fatalf("unexpected /status output: %s", out)
	}
	if out := c.handleTelegramBotCommand("/ip", "100.64.10.12"); !strings.Contains(out, "CGNAT") {
		t.Fatalf("unexpected /ip CGNAT output: %s", out)
	}
	if out := c.handleTelegramBotCommand("/ip", "81.2.69.142"); !strings.Contains(out, "81.2.69.142") || !strings.Contains(out, "maxmind") {
		t.Fatalf("unexpected /ip public output: %s", out)
	}
	if out := c.handleTelegramBotCommand("/alerts", ""); !strings.Contains(out, "测试节点告警") {
		t.Fatalf("unexpected /alerts output: %s", out)
	}
	if out := c.handleTelegramBotCommand("/ackall", ""); !strings.Contains(out, "已确认全部") {
		t.Fatalf("unexpected /ackall output: %s", out)
	}
	if out := c.handleTelegramBotCommand("/alerts", ""); !strings.Contains(out, "无未处理告警") {
		t.Fatalf("expected 0 open alerts after /ackall, got: %s", out)
	}

	// End-to-end long-polling loop auth check against mock Telegram API
	var mu sync.Mutex
	var sentTexts []string
	var polled int
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	tgSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/getUpdates") {
			mu.Lock()
			polled++
			turn := polled
			mu.Unlock()
			nowSec := time.Now().Unix()
			if turn == 1 {
				// Return one unauthorized chat_id (must be ignored) and one authorized /status
				_ = json.NewEncoder(w).Encode(M{
					"ok": true,
					"result": []M{
						{"update_id": 100, "message": M{"date": nowSec, "text": "/status", "chat": M{"id": 999999}}},
						{"update_id": 101, "message": M{"date": nowSec, "text": "/status", "chat": M{"id": 123456}}},
					},
				})
				return
			}
			cancel()
			_ = json.NewEncoder(w).Encode(M{"ok": true, "result": []M{}})
			return
		}
		if strings.HasSuffix(r.URL.Path, "/sendMessage") {
			var body M
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			sentTexts = append(sentTexts, str(body["text"]))
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(M{"ok": true})
			return
		}
		w.WriteHeader(404)
	}))
	defer tgSrv.Close()
	baseTransport := tgSrv.Client().Transport
	c.alertWebhookTransport = testRoundTripFunc(func(req *http.Request) (*http.Response, error) {
		cloned := req.Clone(req.Context())
		cloned.URL.Scheme = "https"
		cloned.URL.Host = strings.TrimPrefix(tgSrv.URL, "https://")
		return baseTransport.RoundTrip(cloned)
	})

	h := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, h)
	notif := validateOpenAPI("/api/v1/settings/notifications", "post", callAPI("POST", "/api/v1/settings/notifications", M{
		"enabled":              true,
		"format":               "telegram",
		"bot_token":            "123456:TESTTOKEN_abcdefghijklmnop",
		"chat_id":              "123456",
		"telegram_bot_enabled": true,
	}, "v26-tg-bot-enable-0001"))
	if !boolean(notif["telegram_bot_enabled"]) {
		t.Fatalf("expected telegram_bot_enabled=true, got %v", notif)
	}

	c.runTelegramBotLoop(ctx)
	mu.Lock()
	defer mu.Unlock()
	if len(sentTexts) != 1 || !strings.Contains(sentTexts[0], "舰队实时状态") {
		t.Fatalf("expected exactly 1 authorized reply, got %d: %v", len(sentTexts), sentTexts)
	}
}

func TestV26ProtocolKeygenAndTemplateLibrary(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	h := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, h)

	// 1. Real X25519 Reality keypair derivation verification
	realRes := validateOpenAPI("/api/v1/tools/protocol-keygen", "post", callAPI("POST", "/api/v1/tools/protocol-keygen", M{"kind": "reality"}, ""))
	privBytes, err := base64.RawURLEncoding.DecodeString(str(realRes["private_key"]))
	if err != nil || len(privBytes) != 32 {
		t.Fatalf("invalid Reality private key: %v (%v)", realRes, err)
	}
	key, err := ecdh.X25519().NewPrivateKey(privBytes)
	if err != nil {
		t.Fatalf("failed to parse X25519 private key: %v", err)
	}
	wantPub := base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes())
	if str(realRes["public_key"]) != wantPub || len(str(realRes["short_id"])) != 16 || len(str(realRes["uuid"])) < 32 {
		t.Fatalf("Reality keypair mismatch: got=%v wantPub=%s", realRes, wantPub)
	}

	// 2. WireGuard & SS2022 keygen
	wgRes := validateOpenAPI("/api/v1/tools/protocol-keygen", "post", callAPI("POST", "/api/v1/tools/protocol-keygen", M{"kind": "wireguard"}, ""))
	wgPriv, err := base64.StdEncoding.DecodeString(str(wgRes["private_key"]))
	if err != nil || len(wgPriv) != 32 {
		t.Fatalf("invalid WireGuard private key: %v", wgRes)
	}
	ssRes := validateOpenAPI("/api/v1/tools/protocol-keygen", "post", callAPI("POST", "/api/v1/tools/protocol-keygen", M{"kind": "ss2022_128"}, ""))
	ssBytes, err := base64.StdEncoding.DecodeString(str(ssRes["password"]))
	if err != nil || len(ssBytes) != 16 {
		t.Fatalf("invalid SS2022-128 PSK: %v", ssRes)
	}

	// 3. Protocol template CRUD
	listBefore := validateOpenAPI("/api/v1/protocol-templates", "get", callAPI("GET", "/api/v1/protocol-templates", nil, ""))
	if len(array(listBefore["items"])) < 4 {
		t.Fatalf("expected built-in curated templates, got %v", listBefore)
	}
	created := validateOpenAPI("/api/v1/protocol-templates", "post", callAPI("POST", "/api/v1/protocol-templates", M{
		"name":        "自定义香港落地",
		"category":    "outbound",
		"protocol":    "socks",
		"description": "测试自定义模板",
		"config":      M{"type": "socks", "tag": "hk-socks", "server": "1.2.3.4", "server_port": 1080},
	}, "v26-tpl-save-0001"))
	tplID := str(mapping(created["item"])["id"])
	if tplID == "" {
		t.Fatalf("missing saved template id: %v", created)
	}
	delRes := validateOpenAPI("/api/v1/protocol-templates/{id}", "delete", callAPI("DELETE", "/api/v1/protocol-templates/"+tplID, nil, ""))
	if !boolean(delRes["deleted"]) {
		t.Fatalf("expected deleted=true, got %v", delRes)
	}
	// Built-in templates cannot be deleted
	if rec := callAPI("DELETE", "/api/v1/protocol-templates/builtin-vless-reality", nil, ""); rec.Code != 422 {
		t.Fatalf("expected 422 when deleting built-in template, got %d", rec.Code)
	}
}
