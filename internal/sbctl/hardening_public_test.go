package sbctl

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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

func TestWorkerReconcileSkipsUnchangedAndPrunesExpiredControlRows(t *testing.T) {
	t.Parallel()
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
