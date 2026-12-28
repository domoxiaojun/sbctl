package sbctl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

type rewriteHostTransport struct {
	target *url.URL
	base   http.RoundTripper
}

func (rt *rewriteHostTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	clone := req.Clone(req.Context())
	clone.URL.Scheme = rt.target.Scheme
	clone.URL.Host = rt.target.Host
	clone.Host = rt.target.Host
	return rt.base.RoundTrip(clone)
}

func TestV23TelegramBotTokenRichAlertsAndDailyDigest(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var captured []M
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		mu.Lock()
		captured = append(captured, M{"path": r.URL.Path, "body": object(raw)})
		mu.Unlock()
		jsonResponse(w, 200, M{"ok": true})
	}))
	defer tgSrv.Close()
	tgURL, _ := url.Parse(tgSrv.URL)

	c := testControl(t)
	c.Settings.BackupDir = t.TempDir()
	c.allowPrivateTLSDial = true
	c.alertWebhookTransport = &rewriteHostTransport{target: tgURL, base: tgSrv.Client().Transport}
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// 1. Save Telegram notification using direct bot_token + event preferences + digest settings.
	saved := validateOpenAPI("/api/v1/settings/notifications", "post", callAPI("POST", "/api/v1/settings/notifications", M{
		"enabled":                 true,
		"format":                  "telegram",
		"bot_token":               "123456789:AAH_test_bot_token_1234567890",
		"chat_id":                 "-10099887766",
		"subscription_node_order": "latency",
		"digest_hour":             9,
		"digest_timezone":         "Asia/Shanghai",
		"notify_events": M{
			"alerts":   true,
			"failover": true,
			"backups":  true,
			"upgrades": true,
			"digest":   true,
		},
	}, "v23-save-tg-notif-00001"))
	if !boolean(saved["enabled"]) || str(saved["subscription_node_order"]) != "latency" || integer(saved["digest_hour"]) != 9 {
		t.Fatalf("unexpected saved notification settings: %#v", saved)
	}
	if !strings.Contains(str(saved["url_masked"]), "/bot••••••/sendMessage") {
		t.Fatalf("expected masked Telegram bot URL, got %q", str(saved["url_masked"]))
	}

	// 2. Send Daily Ops Digest immediately -> verify HTML Telegram payload delivered.
	digRes := validateOpenAPI("/api/v1/settings/notifications/digest", "post", callAPI("POST", "/api/v1/settings/notifications/digest", M{}, "v23-send-digest-000001"))
	if !boolean(digRes["delivered"]) {
		t.Fatalf("expected daily digest delivered=true, got %#v", digRes)
	}
	mu.Lock()
	if len(captured) != 1 {
		mu.Unlock()
		t.Fatalf("expected 1 Telegram message for digest, got %d", len(captured))
	}
	digBody := mapping(captured[0]["body"])
	mu.Unlock()
	if str(digBody["parse_mode"]) != "HTML" || str(digBody["chat_id"]) != "-10099887766" || !strings.Contains(str(digBody["text"]), "每日运维简报") {
		t.Fatalf("unexpected digest Telegram payload: %#v", digBody)
	}

	// 3. Trigger a real alert and step alertWebhook -> rich HTML alert with title & description!
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		alert(d, "endpoint-probe:node_hk", "节点代理入口不可达", "连续 2 次巡检均未连上代理端口", "high", "node_hk")
	})
	hook := newControlAlertWebhook(c)
	hook.configure()
	if !hook.step(context.Background()) {
		t.Fatalf("expected alertWebhook.step to deliver alert")
	}
	mu.Lock()
	lastMsg := mapping(captured[len(captured)-1]["body"])
	mu.Unlock()
	if !strings.Contains(str(lastMsg["text"]), "节点代理入口不可达") || !strings.Contains(str(lastMsg["text"]), "连续 2 次巡检") || str(lastMsg["parse_mode"]) != "HTML" {
		t.Fatalf("expected rich HTML Telegram alert with title+description, got %#v", lastMsg)
	}
}

func TestV23RemoteBackupTelegramWebDAVAndS3SigV4(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	var tgDocBytes []byte
	var tgCaption string
	var webdavPuts []string
	var webdavDeletes []string
	var s3PutAuth, s3PutHash, s3PutPath string
	var s3PutBody []byte

	remoteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/sendDocument"):
			mr, err := r.MultipartReader()
			if err != nil {
				w.WriteHeader(400)
				return
			}
			for {
				p, err := mr.NextPart()
				if err == io.EOF {
					break
				}
				data, _ := io.ReadAll(p)
				if p.FormName() == "document" {
					tgDocBytes = data
				} else if p.FormName() == "caption" {
					tgCaption = string(data)
				}
			}
			jsonResponse(w, 200, M{"ok": true})
		case strings.Contains(r.URL.Path, "/sendMessage"):
			_, _ = io.ReadAll(r.Body)
			jsonResponse(w, 200, M{"ok": true})
		case strings.HasPrefix(r.URL.Path, "/dav/"):
			if r.Method == http.MethodPut {
				u, p, ok := r.BasicAuth()
				if !ok || u != "davuser" || p != "davpass" {
					w.WriteHeader(401)
					return
				}
				_, _ = io.ReadAll(r.Body)
				webdavPuts = append(webdavPuts, r.URL.Path)
				w.WriteHeader(201)
			} else if r.Method == http.MethodDelete {
				webdavDeletes = append(webdavDeletes, r.URL.Path)
				w.WriteHeader(204)
			}
		case strings.HasPrefix(r.URL.Path, "/my-bucket/"):
			if r.Method == http.MethodPut {
				s3PutAuth = r.Header.Get("Authorization")
				s3PutHash = r.Header.Get("x-amz-content-sha256")
				s3PutPath = r.URL.Path
				s3PutBody, _ = io.ReadAll(r.Body)
				w.WriteHeader(200)
			} else {
				w.WriteHeader(204)
			}
		default:
			w.WriteHeader(404)
		}
	}))
	defer remoteSrv.Close()
	srvURL, _ := url.Parse(remoteSrv.URL)

	c := testControl(t)
	c.Settings.BackupDir = t.TempDir()
	c.allowPrivateTLSDial = true
	c.alertWebhookTransport = &rewriteHostTransport{target: srvURL, base: remoteSrv.Client().Transport}
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// Create 2 backups for testing upload & retention rotation.
	b1 := controllerBackup(c.Settings, c.Settings.BackupDir, 10)
	time.Sleep(15 * time.Millisecond)
	b2 := controllerBackup(c.Settings, c.Settings.BackupDir, 10)
	_ = b1
	_ = b2

	// Configure notification Telegram first so remote backup can reuse it!
	validateOpenAPI("/api/v1/settings/notifications", "post", callAPI("POST", "/api/v1/settings/notifications", M{
		"enabled":   true,
		"format":    "telegram",
		"bot_token": "987654321:AAH_remote_tg_token_1234567890",
		"chat_id":   "-1005555555",
	}, "v23-tg-for-remote-0001"))

	// 1. Remote backup via Telegram (reusing notification bot).
	validateOpenAPI("/api/v1/system/backup/remote", "post", callAPI("POST", "/api/v1/system/backup/remote", M{
		"enabled":                   true,
		"provider":                  "telegram",
		"auto_push":                 true,
		"use_notification_telegram": true,
	}, "v23-remote-tg-save-0001"))
	tgSync := validateOpenAPI("/api/v1/system/backup/remote/sync", "post", callAPI("POST", "/api/v1/system/backup/remote/sync", M{}, "v23-remote-tg-sync-0001"))
	if !boolean(tgSync["synced"]) || str(tgSync["provider"]) != "telegram" {
		t.Fatalf("unexpected telegram remote sync result: %#v", tgSync)
	}
	mu.Lock()
	docCopy := append([]byte(nil), tgDocBytes...)
	capCopy := tgCaption
	mu.Unlock()
	if len(docCopy) == 0 || !strings.Contains(capCopy, "sbctl 加密备份") {
		t.Fatalf("expected Telegram sendDocument payload + caption, got len=%d caption=%q", len(docCopy), capCopy)
	}
	// Verify uploaded Telegram file is a genuine .tar.gz containing manifest.enc, control.db, traffic.db.
	gz, err := gzip.NewReader(bytes.NewReader(docCopy))
	check(err)
	tr := tar.NewReader(gz)
	fileCount := 0
	for {
		_, err := tr.Next()
		if err == io.EOF {
			break
		}
		check(err)
		fileCount++
	}
	gz.Close()
	if fileCount != 3 {
		t.Fatalf("expected 3 files inside Telegram backup archive, got %d", fileCount)
	}

	// 2. Remote backup via WebDAV + keep_remote=1 rotation!
	validateOpenAPI("/api/v1/system/backup/remote", "post", callAPI("POST", "/api/v1/system/backup/remote", M{
		"enabled":         true,
		"provider":        "webdav",
		"auto_push":       true,
		"webdav_url":      "https://dav.example.test/dav",
		"webdav_username": "davuser",
		"webdav_password": "davpass",
		"keep_remote":     1,
	}, "v23-remote-dav-save-001"))
	b1Name := b1[strings.LastIndex(b1, "/")+1:]
	b2Name := b2[strings.LastIndex(b2, "/")+1:]
	validateOpenAPI("/api/v1/system/backup/remote/sync", "post", callAPI("POST", "/api/v1/system/backup/remote/sync", M{"snapshot": b1Name}, "v23-remote-dav-sync-001"))
	validateOpenAPI("/api/v1/system/backup/remote/sync", "post", callAPI("POST", "/api/v1/system/backup/remote/sync", M{"snapshot": b2Name}, "v23-remote-dav-sync-002"))
	mu.Lock()
	putsCount, delsCount := len(webdavPuts), len(webdavDeletes)
	mu.Unlock()
	if putsCount != 2 || delsCount != 1 {
		t.Fatalf("expected 2 WebDAV PUTs and 1 retention DELETE, got puts=%d deletes=%d", putsCount, delsCount)
	}

	// 3. Remote backup via S3 / Cloudflare R2 with AWS SigV4 verification!
	validateOpenAPI("/api/v1/system/backup/remote", "post", callAPI("POST", "/api/v1/system/backup/remote", M{
		"enabled":       true,
		"provider":      "s3",
		"auto_push":     true,
		"s3_endpoint":   "https://r2.example.test",
		"s3_region":     "auto",
		"s3_bucket":     "my-bucket",
		"s3_prefix":     "prod/backups",
		"s3_access_key": "AKIA_TEST_KEY",
		"s3_secret_key": "SECRET_TEST_KEY_12345",
		"keep_remote":   5,
	}, "v23-remote-s3-save-0001"))
	s3Sync := validateOpenAPI("/api/v1/system/backup/remote/sync", "post", callAPI("POST", "/api/v1/system/backup/remote/sync", M{}, "v23-remote-s3-sync-0001"))
	if !boolean(s3Sync["synced"]) || str(s3Sync["provider"]) != "s3" {
		t.Fatalf("unexpected s3 sync result: %#v", s3Sync)
	}
	mu.Lock()
	gotAuth, gotHash, gotPath := s3PutAuth, s3PutHash, s3PutPath
	gotBody := append([]byte(nil), s3PutBody...)
	mu.Unlock()
	wantSum := sha256.Sum256(gotBody)
	if !strings.HasPrefix(gotAuth, "AWS4-HMAC-SHA256 Credential=AKIA_TEST_KEY/") || !strings.Contains(gotAuth, "/auto/s3/aws4_request") {
		t.Fatalf("invalid S3 SigV4 Authorization header: %q", gotAuth)
	}
	if gotHash != hex.EncodeToString(wantSum[:]) || !strings.HasPrefix(gotPath, "/my-bucket/prod/backups/sbctl-") {
		t.Fatalf("S3 payload hash or path mismatch: path=%q hash=%q", gotPath, gotHash)
	}
	// GET remote settings never leaks secret keys.
	getRem := validateOpenAPI("/api/v1/system/backup/remote", "get", callAPI("GET", "/api/v1/system/backup/remote", nil, ""))
	if !boolean(getRem["has_s3_secret_key"]) || str(getRem["last_sync_status"]) != "ok" {
		t.Fatalf("unexpected GET remote backup settings: %#v", getRem)
	}
}

func TestV23NodeFailoverAutoExcludeHealAndSubSorting(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	// Register a second node node_jp in the same group grp_hk so the user spans both nodes.
	c.Register(M{
		"id":            "node_jp",
		"name":          "东京",
		"region":        "jp",
		"location":      "东京",
		"group_id":      "grp_hk",
		"group_name":    "香港",
		"public_host":   "jp.example.test",
		"connection":    M{"address": "100.70.0.20", "version": "1.14.4-sbctl.6"},
		"endpoints":     []M{{"inbound_id": "inb_jp_anytls", "tag": "anytls-in", "protocol": "anytls", "port": 443, "server": "jp.example.test", "sni": "jp.example.test"}},
		"template_hash": strings.Repeat("c", 64),
		"image_digest":  "sha256:" + strings.Repeat("d", 64),
	})
	w := NewWorker(c, &fakeTransport{})
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	created := c.CreateUser("admin", "v23-failover-user-0001", CreateUser{
		DisplayName: "高可用用户",
		GroupIDs:    []string{"grp_hk"},
	}, nil)
	for w.Step() {
	}
	w.Reconcile()
	var uid, tok string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uid = str(d.Value("SELECT user_id FROM operations WHERE id=?", created["operation_id"]))
		tok = str(c.Vault.Decrypt(str(d.Value("SELECT token_ciphertext FROM subscriptions WHERE user_id=?", uid))))
	})

	// 1. Enable failover policy (probe_fail_threshold=2, agent_offline_minutes=0).
	pol := validateOpenAPI("/api/v1/settings/failover", "post", callAPI("POST", "/api/v1/settings/failover", M{
		"enabled":               true,
		"probe_fail_threshold":  2,
		"agent_offline_minutes": 0,
	}, "v23-failover-pol-00001"))
	if !boolean(pol["enabled"]) || integer(pol["probe_fail_threshold"]) != 2 {
		t.Fatalf("unexpected failover policy: %#v", pol)
	}

	// 2. Simulate 2 consecutive probe failures on node_hk -> reconcile isolates node_hk!
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		putMeta(d, "endpoint-probe-fail-streak:node_hk", "2")
	})
	w.Reconcile()

	// Node view marks node_hk as failover_isolated=true.
	nodeView := validateOpenAPI("/api/v1/nodes/{node_id}", "get", callAPI("GET", "/api/v1/nodes/node_hk", nil, ""))
	if !boolean(nodeView["failover_isolated"]) || str(nodeView["failover_reason"]) == "" {
		t.Fatalf("expected node_hk failover_isolated=true, got %#v", nodeView)
	}
	// User's live published subscription excludes node_hk and retains node_jp, while node_hk credential is NOT revoked!
	subYAML := string(c.Public.Read(tok, "proxies.yaml"))
	if strings.Contains(subYAML, "node_hk") || !strings.Contains(subYAML, "node_jp") {
		t.Fatalf("expected isolated node_hk excluded from proxies.yaml while keeping node_jp, got:\n%s", subYAML)
	}
	var activeHKCreds int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		activeHKCreds = integer(d.Value("SELECT count(*) FROM credentials WHERE user_id=? AND node_id='node_hk' AND revoked=0", uid))
	})
	if activeHKCreds == 0 {
		t.Fatalf("failover isolation must NOT revoke user credentials on node_hk")
	}

	// 3. Manual clear re-includes node_hk immediately!
	cleared := validateOpenAPI("/api/v1/nodes/{id}/failover/clear", "post", callAPI("POST", "/api/v1/nodes/node_hk/failover/clear", M{}, "v23-failover-clear-001"))
	if !boolean(cleared["cleared"]) || integer(cleared["refreshed_users"]) < 1 {
		t.Fatalf("unexpected clear failover result: %#v", cleared)
	}
	subAfter := string(c.Public.Read(tok, "proxies.yaml"))
	if !strings.Contains(subAfter, "node_hk") || !strings.Contains(subAfter, "node_jp") {
		t.Fatalf("expected node_hk restored in proxies.yaml after clear, got:\n%s", subAfter)
	}

	// 4. Latency-based subscription ordering + portal latency badge!
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		putMeta(d, "endpoint-probe:node_hk", string(canonical(M{"status": "ok", "entries": []M{{"reachable": true, "latency_ms": 185}}})))
		putMeta(d, "endpoint-probe:node_jp", string(canonical(M{"status": "ok", "entries": []M{{"reachable": true, "latency_ms": 24}}})))
	})
	validateOpenAPI("/api/v1/settings/notifications", "post", callAPI("POST", "/api/v1/settings/notifications", M{
		"subscription_node_order": "latency",
	}, "v23-sub-order-latency-1"))
	w.Reconcile()
	sortedYAML := string(c.Public.Read(tok, "proxies.yaml"))
	if strings.Index(sortedYAML, "node_jp") < 0 || strings.Index(sortedYAML, "node_hk") < 0 || strings.Index(sortedYAML, "node_jp") > strings.Index(sortedYAML, "node_hk") {
		t.Fatalf("expected lower-latency node_jp (24ms) before node_hk (185ms) in proxies.yaml, got:\n%s", sortedYAML)
	}
	pub := PublicAPIWithOptions(c.Public, nil)
	portalRec := httptest.NewRecorder()
	pub.ServeHTTP(portalRec, httptest.NewRequest(http.MethodGet, "https://sub.example.test/s/"+tok+"/portal", nil))
	if !strings.Contains(portalRec.Body.String(), `"latency_ms":24`) {
		t.Fatalf("expected portal HTML payload to include reference latency_ms:24")
	}
}

func TestV23LocalPasswordActivityObservation(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	nowUTC := time.Now().UTC()
	hourKey := nowUTC.Add(-2 * time.Hour).Format("2006-01-02T15")
	dayKey := nowUTC.Format(time.DateOnly)

	// Seed traffic.db history with traffic for legacy_active, and 0 for legacy_silent.
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		doc := string(canonical(M{
			"inbounds":    M{"inbound>>>anytls-in": M{"upload_bytes": "5000", "download_bytes": "15000"}},
			"outbounds":   M{},
			"local_users": M{"legacy_active": M{"upload_bytes": "1024", "download_bytes": "4096"}},
		}))
		d.Exec("INSERT OR REPLACE INTO history_hours(node_id,hour,document,dirty) VALUES ('node_hk',?,?,0)", hourKey, doc)
		d.Exec("INSERT OR REPLACE INTO history_days(node_id,day,document,dirty) VALUES ('node_hk',?,?,0)", dayKey, doc)
	})

	// Seed node_config_snapshots & node_catalog with 2 local entries.
	rawCfg := M{
		"inbounds": []any{
			M{
				"type": "anytls", "tag": "anytls-in", "listen_port": 443,
				"tls": M{"enabled": true},
				"users": []any{
					M{"name": "legacy_active", "password": "p1"},
					M{"name": "legacy_silent", "password": "p2"},
				},
			},
		},
	}
	catalog := M{
		"node_id": "node_hk", "hash": strings.Repeat("e", 64), "checked_at": now(),
		"items": []any{
			M{
				"inbound_id": "inb_hk_anytls", "tag": "anytls-in", "protocol": "anytls",
				"listen": "::", "port": 443, "tls": true, "user_count": 2,
				"method": "", "target_host": "", "target_port": 0, "managed": true, "enabled": true,
			},
		},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		enc := c.Vault.Encrypt(rawCfg)
		ts := now()
		d.Exec(`INSERT OR REPLACE INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,checked_at,updated_at) VALUES ('node_hk',1,?,'ep1',?,?,'synced',?,?)`, strings.Repeat("f", 64), enc, enc, ts, ts)
		d.Exec(`INSERT OR REPLACE INTO node_catalog(node_id,catalog_json,checked_at) VALUES ('node_hk',?,?)`, string(canonical(catalog)), ts)
	})

	cfgObj := validateOpenAPI("/api/v1/nodes/{id}/config", "get", callAPI("GET", "/api/v1/nodes/node_hk/config", nil, ""))
	entries := array(mapping(array(mapping(cfgObj["protocol_catalog"])["items"])[0])["local_entries"])
	if len(entries) != 2 {
		t.Fatalf("expected 2 local_entries, got %#v", entries)
	}
	byName := map[string]M{}
	for _, raw := range entries {
		m := mapping(raw)
		byName[str(m["name"])] = m
	}
	if str(byName["legacy_active"]["activity_state"]) != "active" || str(byName["legacy_active"]["bytes_24h"]) != "5120" || byName["legacy_active"]["last_seen_at"] == nil {
		t.Fatalf("unexpected activity for legacy_active: %#v", byName["legacy_active"])
	}
	if str(byName["legacy_silent"]["activity_state"]) != "idle" || str(byName["legacy_silent"]["bytes_7d"]) != "0" {
		t.Fatalf("unexpected activity for legacy_silent: %#v", byName["legacy_silent"])
	}
}
