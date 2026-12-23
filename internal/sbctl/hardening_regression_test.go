package sbctl

import (
	"bytes"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestAgentAPIDirectPeerOnlyRejectsProxyHeaders(t *testing.T) {
	c := testControl(t)
	c.Settings.TrustedProxies = []string{"127.0.0.1", "::1"}
	c.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	reg := c.CreateAgentRegistration("admin", "agent-direct-reg-0001", "node_hk")
	agentHandler := AgentAPI(c)

	// Dedicated Agent listener must not expose admin routes.
	adminReq := httptest.NewRequest("GET", "/api/v1/users", nil)
	adminReq.RemoteAddr = "100.70.0.10:5000"
	adminRec := httptest.NewRecorder()
	agentHandler.ServeHTTP(adminRec, adminReq)
	if adminRec.Code != 404 {
		t.Fatalf("expected 404 for admin route on AgentAPI, got %d", adminRec.Code)
	}

	// AdminOnlyAPI (used when --agent-listen is active) must not expose agent routes.
	adminOnly := AdminOnlyAPI(c)
	agentOnAdmin := httptest.NewRequest("POST", "/api/v1/agent/register", bytes.NewReader([]byte(`{}`)))
	agentOnAdmin.RemoteAddr = "100.70.0.10:5000"
	agentOnAdminRec := httptest.NewRecorder()
	adminOnly.ServeHTTP(agentOnAdminRec, agentOnAdmin)
	if agentOnAdminRec.Code != 404 {
		t.Fatalf("expected 404 for agent route on AdminOnlyAPI, got %d %s", agentOnAdminRec.Code, agentOnAdminRec.Body.String())
	}

	// Reject requests carrying X-Forwarded-For even when peer is in Tailscale CIDR.
	payload := canonical(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        strings.Repeat("k", 40),
		"version":           Version,
	})
	proxied := httptest.NewRequest("POST", "/api/v1/agent/register", bytes.NewReader(payload))
	proxied.RemoteAddr = "100.70.0.10:5000"
	proxied.Header.Set("Content-Type", "application/json")
	proxied.Header.Set("X-Forwarded-For", "100.70.0.10")
	proxiedRec := httptest.NewRecorder()
	agentHandler.ServeHTTP(proxiedRec, proxied)
	if proxiedRec.Code != 403 || str(object(proxiedRec.Body.Bytes())["code"]) != "AGENT_ORIGIN_REJECTED" {
		t.Fatalf("expected 403 AGENT_ORIGIN_REJECTED for proxied AgentAPI call, got %d %s", proxiedRec.Code, proxiedRec.Body.String())
	}

	// Reject public non-tailscale peer directly.
	pub := httptest.NewRequest("POST", "/api/v1/agent/register", bytes.NewReader(payload))
	pub.RemoteAddr = "203.0.113.9:5000"
	pub.Header.Set("Content-Type", "application/json")
	pubRec := httptest.NewRecorder()
	agentHandler.ServeHTTP(pubRec, pub)
	if pubRec.Code != 403 {
		t.Fatalf("expected 403 for public peer on AgentAPI, got %d", pubRec.Code)
	}

	// Direct Tailscale peer succeeds cleanly without XFF.
	direct := httptest.NewRequest("POST", "/api/v1/agent/register", bytes.NewReader(payload))
	direct.RemoteAddr = "100.70.0.10:5000"
	direct.Header.Set("Content-Type", "application/json")
	directRec := httptest.NewRecorder()
	agentHandler.ServeHTTP(directRec, direct)
	if directRec.Code != 201 || str(object(directRec.Body.Bytes())["agent_token"]) == "" {
		t.Fatalf("expected direct Tailscale registration 201, got %d %s", directRec.Code, directRec.Body.String())
	}
}

func TestTOTPAntiReplayRateLimitAndEphemeralIdempotency(t *testing.T) {
	c := testControl(t)
	pass := "strong-admin-password-2026"
	CreateAdmin(c.Settings, "admin", "管理员", pass)
	handler := API(c)

	ck, csrf, r := loginSessionHTTP(t, handler, "admin", pass, "")
	if r.Code != 200 {
		t.Fatalf("login failed: %d", r.Code)
	}

	// Setup TOTP: identical key within 60s returns cached secret, NOT persisted in SQLite idempotency table.
	setupKey := "totp-setup-ephemeral-1"
	s1 := httpCall(handler, "POST", "/api/v1/session/totp/setup", M{"current_password": pass}, "", "", "https://admin.test", csrf, setupKey, ck)
	if s1.Code != 200 {
		t.Fatalf("setup 1 failed: %d %s", s1.Code, s1.Body.String())
	}
	secret := str(object(s1.Body.Bytes())["secret"])
	s2 := httpCall(handler, "POST", "/api/v1/session/totp/setup", M{"current_password": pass}, "", "", "https://admin.test", csrf, setupKey, ck)
	if s2.Code != 200 || str(object(s2.Body.Bytes())["secret"]) != secret {
		t.Fatalf("expected ephemeral idempotent replay of setup, got %d %s", s2.Code, s2.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM idempotency WHERE key=?", setupKey)) != 0 {
			t.Fatal("TOTP setup secret must not be persisted in 7-day SQLite idempotency table")
		}
	})

	// Enable with step T, then verify step T AND step T-1 are both rejected as replays.
	baseStep := time.Now().Unix() / totpPeriod
	codeCur := totpCodeAt(secret, baseStep)
	codePrev := totpCodeAt(secret, baseStep-1)
	codeNext := totpCodeAt(secret, baseStep+1)
	enableKey := "totp-enable-ephemeral-1"
	e1 := httpCall(handler, "POST", "/api/v1/session/totp/enable", M{"code": codeCur}, "", "", "https://admin.test", csrf, enableKey, ck)
	if e1.Code != 200 {
		t.Fatalf("enable failed: %d %s", e1.Code, e1.Body.String())
	}
	e2 := httpCall(handler, "POST", "/api/v1/session/totp/enable", M{"code": codeCur}, "", "", "https://admin.test", csrf, enableKey, ck)
	if e2.Code != 200 || string(canonical(object(e1.Body.Bytes())["recovery_codes"])) != string(canonical(object(e2.Body.Bytes())["recovery_codes"])) {
		t.Fatalf("expected short-lived ephemeral replay of recovery codes, got %d %s", e2.Code, e2.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM idempotency WHERE key=?", enableKey)) != 0 {
			t.Fatal("TOTP recovery codes must not be persisted in 7-day SQLite idempotency table")
		}
	})

	// Replaying same step T or earlier step T-1 must fail!
	if _, _, repSame := loginSessionHTTP(t, handler, "admin", pass, codeCur); repSame.Code != 401 {
		t.Fatalf("expected replay of used TOTP step T to fail with 401, got %d %s", repSame.Code, repSame.Body.String())
	}
	if _, _, repOlder := loginSessionHTTP(t, handler, "admin", pass, codePrev); repOlder.Code != 401 {
		t.Fatalf("expected replay of older TOTP step T-1 after T to fail with 401, got %d %s", repOlder.Code, repOlder.Body.String())
	}
	// Strictly newer step T+1 succeeds!
	if _, _, okNext := loginSessionHTTP(t, handler, "admin", pass, codeNext); okNext.Code != 200 {
		t.Fatalf("expected newer TOTP step T+1 to succeed, got %d %s", okNext.Code, okNext.Body.String())
	}

	// Rate-limiting on authenticated /session/password across rotating source IPs (account-wide budget).
	c.Settings.TrustedProxies = []string{"127.0.0.1"}
	handler = API(c)
	hit429 := false
	for i := 0; i < 25; i++ {
		req := httptest.NewRequest("POST", "/api/v1/session/password", bytes.NewReader(canonical(M{
			"current_password": "wrong-current-password",
			"new_password":     "another-strong-password-999",
		})))
		req.RemoteAddr = "127.0.0.1:41000"
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://admin.test")
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Idempotency-Key", fmt.Sprintf("pwd-brute-key-%06d", i))
		req.Header.Set("X-Forwarded-For", fmt.Sprintf("198.51.100.%d", (i%200)+1))
		req.AddCookie(ck)
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code == 429 {
			hit429 = true
			break
		}
	}
	if !hit429 {
		t.Fatal("expected account-wide rate limit 429 on /api/v1/session/password across rotating IPs")
	}
}

func TestCheckNodeTLSSSRFProtectionAndConcurrentBackupIdempotency(t *testing.T) {
	c := testControl(t)
	c.Settings.BackupDir = filepath.Join(t.TempDir(), "backups")
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()

	// Production default (allowPrivateTLSDial=false) must block loopback/private/CGNAT targets.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		eps := []Endpoint{
			{InboundID: "inb_lo", Protocol: "anytls", Tag: "lo", Server: "127.0.0.1", Port: 443, SNI: "localhost"},
			{InboundID: "inb_ts", Protocol: "anytls", Tag: "ts", Server: "100.64.0.1", Port: 443, SNI: "ts.invalid"},
		}
		d.Exec("UPDATE nodes SET endpoints_json=?,public_host='127.0.0.1' WHERE id='node_hk'", string(canonical(eps)))
	})
	res := c.CheckNodeTLS("admin", "ssrf-check-key-00001", "node_hk")
	if str(res["status"]) != "error" {
		t.Fatalf("expected error status for private TLS probe, got %v", res)
	}
	for _, raw := range array(res["entries"]) {
		entry := mapping(raw)
		if !strings.Contains(str(entry["error"]), "禁止对本机或内网保留地址发起 TLS 证书探测") {
			t.Fatalf("expected SSRF rejection message, got %v", entry)
		}
	}

	// Concurrent TriggerBackup with the same Idempotency-Key must produce exactly one backup.
	const workers = 4
	dirs := make([]string, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			out := c.TriggerBackup("admin", "concurrent-backup-key-1")
			dirs[idx] = str(out["directory"])
		}(i)
	}
	wg.Wait()
	for i := 1; i < workers; i++ {
		if dirs[i] == "" || dirs[i] != dirs[0] {
			t.Fatalf("expected concurrent same-key TriggerBackup to return identical directory, got %v", dirs)
		}
	}
	entries, err := os.ReadDir(c.Settings.BackupDir)
	check(err)
	backupCount := 0
	for _, e := range entries {
		if e.IsDir() {
			backupCount++
		}
	}
	if backupCount != 1 {
		t.Fatalf("expected exactly 1 backup directory on disk, got %d", backupCount)
	}
}

func TestCrawlerAccessLogSanitizationAndNoUnknownTokenWrite(t *testing.T) {
	pubDir := filepath.Join(t.TempDir(), "subs")
	accessDir := filepath.Join(t.TempDir(), "access")
	store := PublicStore{Root: pubDir, AccessDir: accessDir}
	tok := strings.Repeat("a", 48)
	key := hash([]byte(tok))
	store.Publish(key, 1, map[string]string{"surge.conf": "[Proxy]\n", "mihomo.yaml": "proxies: []\n"})

	handler := PublicAPIWithOptions(store, nil)
	t.Cleanup(publicAccessWriter.flushOnce)

	// 1) Unknown token with crawler UA must return 403 and write ZERO files.
	unknownReq := httptest.NewRequest("GET", "/s/"+strings.Repeat("b", 48)+"/mihomo.yaml", nil)
	unknownReq.Header.Set("User-Agent", "Googlebot/2.1")
	unknownRec := httptest.NewRecorder()
	handler.ServeHTTP(unknownRec, unknownReq)
	if unknownRec.Code != 403 {
		t.Fatalf("expected 403 for crawler, got %d", unknownRec.Code)
	}
	if entries, err := os.ReadDir(accessDir); err == nil && len(entries) != 0 {
		t.Fatalf("expected no access files written for unknown token, got %d", len(entries))
	}

	// 2) Valid token with crawler UA + bogus filename + huge UA must sanitize format & clip UA.
	hugeUA := "Googlebot/2.1 " + strings.Repeat("x", 1000)
	validReq := httptest.NewRequest("GET", "/s/"+tok+"/evil-arbitrary-format-name", nil)
	validReq.Header.Set("User-Agent", hugeUA)
	validRec := httptest.NewRecorder()
	handler.ServeHTTP(validRec, validReq)
	if validRec.Code != 403 {
		t.Fatalf("expected 403 for crawler on valid token, got %d", validRec.Code)
	}
	acc := store.ReadAccess(hash([]byte(tok)))
	items := array(acc["items"])
	if len(items) != 1 {
		t.Fatalf("expected 1 blocked access record, got %d", len(items))
	}
	item := mapping(items[0])
	if str(item["format"]) != "invalid" {
		t.Fatalf("expected sanitized format 'invalid', got %q", str(item["format"]))
	}
	if len([]rune(str(item["user_agent"]))) > 256 {
		t.Fatalf("expected user_agent clipped to <=256 runes, got %d", len([]rune(str(item["user_agent"]))))
	}
}

func TestDeleteNodePurgesRuntimeTrafficAndPreservesUserQuota(t *testing.T) {
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})
	c.CreateUser("admin", "del-node-quota-u1-0001", CreateUser{DisplayName: "配额保留用户", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "10000"}, nil)
	w.Step()

	var uid string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uid = str(d.Value("SELECT id FROM users WHERE display_name='配额保留用户'"))
	})

	ts := now()
	epoch := "ctr@1"
	cfgHash := strings.Repeat("c", 64)
	snap := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_hk",
		Seq:           1,
		StartedAt:     ts,
		SampledAt:     &ts,
		SourceEpoch:   &epoch,
		ConfigHash:    &cfgHash,
		Inbounds: []LedgerInbound{{
			InboundID: "inb_any", Tag: "anytls-in", Protocol: "anytls",
			Upload: "1000", Download: "2000", Port: 443, StartedAt: ts, Active: true,
		}},
		ManagedUsers:  []LedgerLocalUser{{Name: uid, Upload: "1000", Download: "2000", StartedAt: ts, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
	}
	snap.Seal()
	tr.Ingest("node_hk", snap)

	// Seed ephemeral runtime rows + tls-check/ledger-pending meta.
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT INTO connections(node_id,connection_id,started_at,observed_at) VALUES ('node_hk','conn_1',?,?)", ts, ts)
		d.Exec("INSERT INTO live_minutes(node_id,minute,last_ns,samples,upload_sum,download_sum,active_sum,upload_peak,download_peak) VALUES ('node_hk',1,1,1,1,1,1,1,1)")
	})
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		putMeta(d, "tls-check:node_hk", `{"status":"ok"}`)
		putMeta(d, "ledger-pending:node_hk", `{"new_ledger_id":"x"}`)
	})

	// Disable + drain + delete node_hk.
	var ver int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		ver = integer(d.Value("SELECT COALESCE(version,0) FROM node_management WHERE node_id='node_hk'"))
	})
	c.DisableNode("admin", "del-node-disable-0001", "node_hk", NodeDisableInput{Version: &ver, Reason: "下线"})
	w.Step()
	nextVer := ver + 1
	c.DeleteNode("admin", "del-node-remove-00001", "node_hk", NodeDeleteInput{Version: &nextVer, Reason: "清理", ForceOffline: true})

	// Meta keys & ephemeral traffic tables must be cleaned, while snapshots (user quota) remain intact!
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.Value("SELECT value FROM meta WHERE key='tls-check:node_hk'") != nil || d.Value("SELECT value FROM meta WHERE key='ledger-pending:node_hk'") != nil {
			t.Fatal("expected DeleteNode to remove tls-check and ledger-pending meta keys")
		}
	})
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM connections WHERE node_id='node_hk'")) != 0 {
			t.Fatal("expected deleted node connections purged")
		}
		if integer(d.Value("SELECT count(*) FROM live_minutes WHERE node_id='node_hk'")) != 0 {
			t.Fatal("expected deleted node live_minutes purged")
		}
		if integer(d.Value("SELECT count(*) FROM observations WHERE node_id='node_hk'")) != 0 {
			t.Fatal("expected deleted node observations purged")
		}
		if integer(d.Value("SELECT count(*) FROM snapshots WHERE node_id='node_hk'")) != 1 {
			t.Fatal("expected deleted node snapshot preserved for historical user quota accounting")
		}
	})
	totals, err := loadManagedUserTotals(c.Settings.TrafficDB)
	if err != nil {
		t.Fatalf("loadManagedUserTotals failed: %v", err)
	}
	if totals[uid].Upload.String() != "1000" || totals[uid].Download.String() != "2000" {
		t.Fatalf("expected managed user lifetime quota preserved after DeleteNode, got %+v", totals[uid])
	}
}

func TestWorkerReconcileSkipsUnchangedAndPrunesExpiredControlRows(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	w := NewWorker(c, &fakeTransport{})
	c.CreateUser("admin", "reconcile-skip-u1-0001", CreateUser{DisplayName: "稳定用户", GroupIDs: []string{"grp_hk"}}, nil)
	w.Step()

	var uid, tokenHash string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uid = str(d.Value("SELECT id FROM users WHERE display_name='稳定用户'"))
		tokenHash = str(d.Value("SELECT token_hash FROM subscriptions WHERE user_id=?", uid))
	})

	// First Reconcile publishes/caches fingerprint; second Reconcile hits skip cache.
	w.Reconcile()
	if !c.hub().shouldSkipPublish(uid, c.hub().publishFingerprints[uid]) || c.hub().publishFingerprints[uid] == "" {
		t.Fatal("expected Reconcile to populate in-memory publish fingerprint")
	}

	// If published files are removed on disk, Reconcile must detect missing dir and re-publish.
	pubDir := filepath.Join(c.Public.Root, "data", tokenHash)
	check(os.RemoveAll(pubDir))
	w.Reconcile()
	if !exists(pubDir) {
		t.Fatal("expected Reconcile to heal missing publication directory on disk")
	}

	// Verify pruneControlHistory removes expired sessions, registrations, idempotency, login_failures, and old terminal agent_commands.
	oldISO := nowMinus(48 * 3600)
	oldUnix := timestamp() - 3600
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO admins(id,login_name,display_name,password_hash) VALUES ('adm_prune','prune','Prune','x')")
		d.Exec("INSERT INTO sessions(token_hash,admin_id,expires_at,created_at) VALUES ('sess_old','adm_prune',?,?)", oldUnix, oldISO)
		d.Exec("INSERT INTO sessions(token_hash,admin_id,expires_at,created_at) VALUES ('sess_live','adm_prune',?,?)", timestamp()+3600, now())
		d.Exec("INSERT INTO login_failures(subject,attempted_at) VALUES ('sub_old',?)", oldUnix)
		d.Exec("INSERT INTO agent_registrations(id,node_id,code_hash,expires_at,created_at) VALUES ('areg_old','node_hk','ch_old',?,?)", oldUnix, oldISO)
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at) VALUES ('acmd_old','node_hk','check','{}','completed',?,?)", oldISO, oldISO)
	})
	w.pruneControlHistory()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM sessions WHERE token_hash='sess_old'")) != 0 {
			t.Fatal("expected expired session pruned")
		}
		if integer(d.Value("SELECT count(*) FROM sessions WHERE token_hash='sess_live'")) != 1 {
			t.Fatal("expected active session kept")
		}
		if integer(d.Value("SELECT count(*) FROM login_failures WHERE subject='sub_old'")) != 0 {
			t.Fatal("expected expired login_failures pruned")
		}
		if integer(d.Value("SELECT count(*) FROM agent_registrations WHERE id='areg_old'")) != 0 {
			t.Fatal("expected expired agent_registrations pruned")
		}
		if integer(d.Value("SELECT count(*) FROM agent_commands WHERE id='acmd_old'")) != 0 {
			t.Fatal("expected old completed agent_commands pruned")
		}
	})
}

func TestPublicAllowlistProxyAndHTTPSControlURL(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()

	// Default settings must deny non-loopback peers (including CGNAT/Tailscale and public IPs).
	if c.Settings.allowsAgentPeer("100.70.0.10") || c.Settings.allowsAgentPeer("198.51.100.10") {
		t.Fatal("expected default AgentAllowedCIDRs to deny non-loopback peers")
	}

	// Public control URL must use HTTPS; private/loopback HTTP remains allowed.
	pubDraft := NodeDraft{
		ID:         "node_pub",
		Name:       "公网节点",
		Region:     "sg",
		Location:   "新加坡",
		GroupID:    "grp_sg",
		GroupName:  "新加坡",
		Connection: NodeConnection{Address: "198.51.100.10"},
		Container:  "sing-box",
		ConfigDir:  "/etc/sing-box",
		PublicHost: "sg.example.test",
	}
	expectFault(t, "INVALID_REQUEST", func() {
		c.EnrollNode("admin", "pub-enroll-http-deny", pubDraft, nil, "http://panel.example.com", NodeBootstrapOptions{})
	})
	enrolled := c.EnrollNode("admin", "pub-enroll-https-ok", pubDraft, nil, "https://panel.example.com", NodeBootstrapOptions{})
	code := str(enrolled["registration_code"])
	if !strings.Contains(str(enrolled["compose_yaml"]), `SBCTL_CONTROL_URL: "https://panel.example.com"`) {
		t.Fatalf("expected https control url in compose_yaml, got %s", enrolled["compose_yaml"])
	}
	if strings.Contains(str(enrolled["install_command"]), "未找到 tailscale0") {
		t.Fatalf("install_command must not hard-require tailscale0")
	}

	// Proxied behind 1Panel/OpenResty on loopback with explicit public IP allowlist.
	c.Settings.TrustedProxies = []string{"127.0.0.1", "::1"}
	c.Settings.AgentAllowedCIDRs = []string{"198.51.100.10/32", "198.51.100.11/32"}
	handler := API(c)

	send := func(remoteAddr, xff, tok string, body any) *httptest.ResponseRecorder {
		req := httptest.NewRequest("POST", "/api/v1/agent/register", bytes.NewReader(canonical(body)))
		req.RemoteAddr = remoteAddr
		req.Header.Set("Content-Type", "application/json")
		if xff != "" {
			req.Header.Set("X-Forwarded-For", xff)
		}
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}

	payload := M{"node_id": "node_pub", "registration_code": code, "public_key": strings.Repeat("p", 40), "version": Version}

	// Missing XFF from trusted proxy must be rejected (cannot fall back to 127.0.0.1).
	if rec := send("127.0.0.1:40000", "", "", payload); rec.Code != 403 {
		t.Fatalf("expected 403 for missing XFF via trusted proxy, got %d %s", rec.Code, rec.Body.String())
	}
	// Non-allowlisted public IP rejected.
	if rec := send("127.0.0.1:40000", "203.0.113.55", "", payload); rec.Code != 403 {
		t.Fatalf("expected 403 for non-allowlisted public IP, got %d %s", rec.Code, rec.Body.String())
	}
	// Spoofed left-hand XFF rejected because clientAddress walks right-to-left.
	if rec := send("127.0.0.1:40000", "198.51.100.10, 203.0.113.55", "", payload); rec.Code != 403 {
		t.Fatalf("expected 403 for spoofed left-hand XFF, got %d %s", rec.Code, rec.Body.String())
	}
	// Another allowlisted public IP that does not match node_pub's management_address is rejected.
	if rec := send("127.0.0.1:40000", "198.51.100.11", "", payload); rec.Code != 403 {
		t.Fatalf("expected 403 for allowlisted but wrong node IP, got %d %s", rec.Code, rec.Body.String())
	}
	// Exact allowlisted public IP matching management_address succeeds.
	okRec := send("127.0.0.1:40000", "198.51.100.10", "", payload)
	if okRec.Code != 201 || str(object(okRec.Body.Bytes())["agent_token"]) == "" {
		t.Fatalf("expected 201 for allowlisted public IP via trusted proxy, got %d %s", okRec.Code, okRec.Body.String())
	}
	tok := str(object(okRec.Body.Bytes())["agent_token"])

	// Subsequent telemetry with valid token from another allowlisted IP is still rejected.
	telReq := httptest.NewRequest("POST", "/api/v1/agent/telemetry", bytes.NewReader(canonical(M{"live": M{"upload_bps": 1, "download_bps": 2, "active_connections": 0, "sampled_at": now()}})))
	telReq.RemoteAddr = "127.0.0.1:40001"
	telReq.Header.Set("Content-Type", "application/json")
	telReq.Header.Set("X-Forwarded-For", "198.51.100.11")
	telReq.Header.Set("Authorization", "Bearer "+tok)
	telRec := httptest.NewRecorder()
	handler.ServeHTTP(telRec, telReq)
	if telRec.Code != 403 {
		t.Fatalf("expected 403 for telemetry from wrong allowlisted IP, got %d %s", telRec.Code, telRec.Body.String())
	}

	// Updating node's public management_address via UpdateNodeLabels invalidates cached peer IP immediately.
	pubDraft.Connection.Address = "198.51.100.11"
	c.UpdateNodeLabels("admin", "pub-update-ip-0001", "node_pub", 0, pubDraft)
	telOld := httptest.NewRequest("POST", "/api/v1/agent/telemetry", bytes.NewReader(canonical(M{"live": M{"upload_bps": 1, "download_bps": 2, "active_connections": 0, "sampled_at": now()}})))
	telOld.RemoteAddr = "127.0.0.1:40002"
	telOld.Header.Set("Content-Type", "application/json")
	telOld.Header.Set("X-Forwarded-For", "198.51.100.10")
	telOld.Header.Set("Authorization", "Bearer "+tok)
	telOldRec := httptest.NewRecorder()
	handler.ServeHTTP(telOldRec, telOld)
	if telOldRec.Code != 403 {
		t.Fatalf("expected 403 for old IP after management_address update, got %d %s", telOldRec.Code, telOldRec.Body.String())
	}
	telNew := httptest.NewRequest("POST", "/api/v1/agent/telemetry", bytes.NewReader(canonical(M{"live": M{"upload_bps": 1, "download_bps": 2, "active_connections": 0, "sampled_at": now()}})))
	telNew.RemoteAddr = "127.0.0.1:40003"
	telNew.Header.Set("Content-Type", "application/json")
	telNew.Header.Set("X-Forwarded-For", "198.51.100.11")
	telNew.Header.Set("Authorization", "Bearer "+tok)
	telNewRec := httptest.NewRecorder()
	handler.ServeHTTP(telNewRec, telNew)
	if telNewRec.Code != 200 {
		t.Fatalf("expected 200 for new IP after management_address update, got %d %s", telNewRec.Code, telNewRec.Body.String())
	}

	// LoadSettings rejects wildcard /0 CIDRs and honors explicit empty allowlist [].
	writeTOML := func(extra string) string {
		p := filepath.Join(t.TempDir(), "server.toml")
		content := "public_base_url = \"https://sub.example.com\"\nallowed_origins = [\"https://panel.example.com\"]\n" + extra
		check(os.WriteFile(p, []byte(content), 0600))
		return p
	}
	for _, bad := range []string{
		"agent_allowed_cidrs = [\"0.0.0.0/0\"]\n",
		"agent_allowed_cidrs = [\"::/0\"]\n",
		"trusted_proxies = [\"0.0.0.0/0\"]\n",
		"trusted_proxies = [\"::/0\"]\n",
	} {
		t.Setenv("SBCTL_CONFIG", writeTOML(bad))
		expectFault(t, "CONFIG_INVALID", func() { LoadSettings() })
	}
	t.Setenv("SBCTL_CONFIG", writeTOML("agent_allowed_cidrs = []\n"))
	loaded := LoadSettings()
	if loaded.allowsAgentPeer("127.0.0.1") || loaded.allowsAgentPeer("100.70.0.10") || loaded.allowsAgentPeer("198.51.100.10") {
		t.Fatalf("expected explicit empty agent_allowed_cidrs=[] to deny all peers, got %v", loaded.AgentAllowedCIDRs)
	}
}
