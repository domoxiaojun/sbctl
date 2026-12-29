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
	t.Parallel()
	c := testControl(t)
	c.Settings.TrustedProxies = []string{"127.0.0.1", "::1"}
	c.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	reg := c.CreateAgentRegistration("admin", "agent-direct-reg-0001", "node_hk")
	agentHandler := AgentAPI(c)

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
	t.Parallel()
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
