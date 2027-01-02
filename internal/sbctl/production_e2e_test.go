package sbctl

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/pelletier/go-toml/v2"
	"github.com/santhosh-tekuri/jsonschema/v6"

	"sbctl/contracts"
)

func httpCall(handler http.Handler, method, path string, body any, peer, bearerTok, origin, csrf, key string, cookie *http.Cookie) *httptest.ResponseRecorder {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, path, bytes.NewReader(canonical(body)))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if peer != "" {
		r.RemoteAddr = peer
	} else {
		r.RemoteAddr = "127.0.0.1:41000"
	}
	if bearerTok != "" {
		r.Header.Set("Authorization", "Bearer "+bearerTok)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func loginSessionHTTP(t *testing.T, handler http.Handler, loginName, password, totpCode string) (*http.Cookie, string, *httptest.ResponseRecorder) {
	t.Helper()
	payload := M{"login_name": loginName, "password": password}
	if totpCode != "" {
		payload["totp_code"] = totpCode
	}
	rec := httpCall(handler, "POST", "/api/v1/session", payload, "", "", "https://admin.test", "", "", nil)
	var ck *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == CookieName {
			ck = c
		}
	}
	var csrf string
	if rec.Code == 200 {
		csrf = str(object(rec.Body.Bytes())["csrf_token"])
	}
	return ck, csrf, rec
}

func makeSelfSignedTLSCert(t *testing.T, notBefore, notAfter time.Time) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	check(err)
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	check(err)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	check(err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestProductionMultiProtocolBootstrapAndMountDir(t *testing.T) {
	c := testControl(t)
	dir := t.TempDir()
	project, cfg, state := filepath.Join(dir, "project"), filepath.Join(dir, "config"), filepath.Join(dir, "state")
	check(os.Mkdir(project, 0700))

	draft := draftFor(c)
	draft.ID = "node_multi"
	draft.ConfigDir = "/etc/sing-box"
	draft.Connection.Address = "100.70.0.123"
	draft.PublicHost = "multi.example.test"

	// 端口冲突应直接返回 422 INVALID_REQUEST
	expectFault(t, "INVALID_REQUEST", func() {
		c.EnrollNode("owner", "enroll-conflict-0001", draft, nil, "https://admin.test", NodeBootstrapOptions{
			Presets: []BootstrapInboundPreset{
				{Protocol: "vless_reality", Port: 443},
				{Protocol: "shadowsocks_2022", Port: 443},
			},
		})
	})

	opts := NodeBootstrapOptions{
		AnyTLS: &BootstrapAnyTLS{
			Port:            0,
			CertificatePath: "/etc/letsencrypt/live/multi.example.test/fullchain.pem",
			KeyPath:         "/etc/letsencrypt/live/multi.example.test/privkey.pem",
			MountDir:        true,
		},
		Presets: []BootstrapInboundPreset{
			{Protocol: "vless_reality", Port: 443, HandshakeServer: "www.microsoft.com"},
			{Protocol: "shadowsocks_2022", Port: 8388, Method: "2022-blake3-aes-128-gcm"},
			{Protocol: "tuic", Port: 8443},
		},
	}
	enrolled := c.EnrollNode("owner", "enroll-multi-000001", draft, nil, "https://admin.test", opts)

	// 验证 render 出的 compose_yaml 挂载 /etc/letsencrypt 目录
	composeStr := str(enrolled["compose_yaml"])
	if !strings.Contains(composeStr, "/etc/letsencrypt") {
		t.Fatalf("expected /etc/letsencrypt directory mount in compose_yaml:\n%s", composeStr)
	}

	if _, shErr := exec.LookPath("sh"); shErr == nil {
		// 运行 install_command 的 prepare_files 阶段检查实际落盘的 compose.yaml 与 config.json
		source := str(enrolled["install_command"])
		source = strings.Replace(source, "project_dir=/opt/sbctl/node-deployment\nstate_dir=/var/lib/sing-box/sbctl", "project_dir=$TEST_PROJECT\nstate_dir=$TEST_STATE", 1)
		source = strings.ReplaceAll(source, "/etc/sing-box", filepath.ToSlash(cfg))
		source = strings.Replace(source, "\nrun_bootstrap\nSBCTL_NODE_INSTALL\n", "\nprepare_files\nSBCTL_NODE_INSTALL\n", 1)
		cmd := exec.Command("sh")
		cmd.Stdin = strings.NewReader(source)
		cmd.Env = append(os.Environ(), "TEST_PROJECT="+filepath.ToSlash(project), "TEST_STATE="+filepath.ToSlash(state))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("prepare_files failed: %v\n%s", err, string(out))
		}

		rawCfg, err := os.ReadFile(filepath.Join(cfg, "config.json"))
		check(err)
		parsedCfg := object(rawCfg)
		inbounds := array(parsedCfg["inbounds"])
		if len(inbounds) != 3 {
			t.Fatalf("expected 3 preset inbounds (Port=0 AnyTLS omitted), got %d: %s", len(inbounds), string(rawCfg))
		}
		if !strings.Contains(string(rawCfg), "\n  \"inbounds\": [\n") {
			t.Fatalf("expected pretty-printed multiline config.json, got:\n%s", string(rawCfg))
		}
		foundTypes := map[string]bool{}
		for _, rawIn := range inbounds {
			foundTypes[str(mapping(rawIn)["type"])] = true
		}
		if !foundTypes["vless"] || !foundTypes["shadowsocks"] || !foundTypes["tuic"] {
			t.Fatalf("missing expected preset inbound types in config.json: %s", string(rawCfg))
		}
		if !strings.Contains(string(rawCfg), `/etc/letsencrypt/live/multi.example.test/fullchain.pem`) {
			t.Fatalf("expected letsencrypt symlink target preserved in TUIC TLS config: %s", string(rawCfg))
		}
	}

	// NodeConfig 对敏感预设密钥脱敏，且续期注册码保持预设一致
	nodeCfg := c.NodeConfig("node_multi")
	nodeCfgJSON := string(canonical(nodeCfg))
	if strings.Contains(nodeCfgJSON, "server_password") || strings.Contains(nodeCfgJSON, "private_key") {
		t.Fatalf("expected NodeConfig to redact preset secrets: %s", nodeCfgJSON)
	}
	renewed := c.CreateAgentRegistration("owner", "renew-multi-0000001", "node_multi")
	if !strings.Contains(str(renewed["install_command"]), `"type": "vless"`) {
		t.Fatal("renewed registration did not preserve multi-protocol presets")
	}

	// 测试 AllowedAgentImagePrefixes 自定义前缀镜像策略
	cfgPath := filepath.Join(t.TempDir(), "server.toml")
	customSettings := c.Settings
	customSettings.AgentImage = "registry.internal.test/team/sing-box@sha256:" + strings.Repeat("c", 64)
	customSettings.AllowedAgentImagePrefixes = []string{"registry.internal.test/team/sing-box"}
	cfgBytes, err := toml.Marshal(customSettings)
	check(err)
	atomicWrite(cfgPath, cfgBytes, 0600)
	t.Setenv("SBCTL_CONFIG", cfgPath)
	loaded := LoadSettings()
	if pinnedNodeImageWithPrefixes(loaded.AgentImage, loaded.AllowedAgentImagePrefixes) != loaded.AgentImage {
		t.Fatal("expected custom allowed agent image prefix to validate")
	}
	expectFault(t, "CONFIG_INVALID", func() {
		pinnedNodeImageWithPrefixes("evil.registry.test/sing-box@sha256:"+strings.Repeat("d", 64), loaded.AllowedAgentImagePrefixes)
	})
}

func TestProductionAdminSecurityPasswordSessionAndTOTP(t *testing.T) {
	c := testControl(t)
	initPass := "initial-strong-password-123"
	newPass := "rotated-strong-password-456"
	CreateAdmin(c.Settings, "admin", "管理员", initPass)
	handler := API(c)

	ck1, csrf1, r1 := loginSessionHTTP(t, handler, "admin", initPass, "")
	if r1.Code != 200 {
		t.Fatalf("first login failed: %d %s", r1.Code, r1.Body.String())
	}
	ck2, _, r2 := loginSessionHTTP(t, handler, "admin", initPass, "")
	if r2.Code != 200 {
		t.Fatalf("second login failed: %d", r2.Code)
	}

	secRec := httpCall(handler, "GET", "/api/v1/session/security", nil, "", "", "", "", "", ck1)
	if secRec.Code != 200 {
		t.Fatalf("security status failed: %d", secRec.Code)
	}
	sec := object(secRec.Body.Bytes())
	if integer(sec["active_sessions"]) != 2 || integer(sec["other_sessions"]) != 1 || sec["totp_enabled"] != false {
		t.Fatalf("unexpected initial security state: %v", sec)
	}

	// 修改密码：应使其它会话立即失效，但保持当前会话有效
	pwdRec := httpCall(handler, "POST", "/api/v1/session/password", M{
		"current_password": initPass,
		"new_password":     newPass,
	}, "", "", "https://admin.test", csrf1, "e2e-change-pwd-00001", ck1)
	if pwdRec.Code != 200 || integer(object(pwdRec.Body.Bytes())["revoked_other_sessions"]) != 1 {
		t.Fatalf("change password failed: %d %s", pwdRec.Code, pwdRec.Body.String())
	}
	if checkOldSess := httpCall(handler, "GET", "/api/v1/session/security", nil, "", "", "", "", "", ck2); checkOldSess.Code != 401 {
		t.Fatalf("expected revoked session to return 401, got %d", checkOldSess.Code)
	}
	if checkCurSess := httpCall(handler, "GET", "/api/v1/session/security", nil, "", "", "", "", "", ck1); checkCurSess.Code != 200 {
		t.Fatalf("expected current session to remain valid, got %d", checkCurSess.Code)
	}

	// 再次登录会话并测试 revoke-others
	ck3, _, r3 := loginSessionHTTP(t, handler, "admin", newPass, "")
	if r3.Code != 200 {
		t.Fatalf("login with new password failed: %d %s", r3.Code, r3.Body.String())
	}
	revRec := httpCall(handler, "POST", "/api/v1/session/revoke-others", nil, "", "", "https://admin.test", csrf1, "e2e-revoke-oth-00001", ck1)
	if revRec.Code != 200 || integer(object(revRec.Body.Bytes())["revoked_sessions"]) != 1 {
		t.Fatalf("revoke-others failed: %d %s", revRec.Code, revRec.Body.String())
	}
	if checkCk3 := httpCall(handler, "GET", "/api/v1/session/security", nil, "", "", "", "", "", ck3); checkCk3.Code != 401 {
		t.Fatalf("expected ck3 revoked, got %d", checkCk3.Code)
	}

	// TOTP setup -> enable -> TOTP/recovery login -> disable -> CLI ResetAdminTOTP
	setupRec := httpCall(handler, "POST", "/api/v1/session/totp/setup", M{"current_password": newPass}, "", "", "https://admin.test", csrf1, "e2e-totp-setup-00001", ck1)
	if setupRec.Code != 200 {
		t.Fatalf("totp setup failed: %d %s", setupRec.Code, setupRec.Body.String())
	}
	setup := object(setupRec.Body.Bytes())
	secret := str(setup["secret"])
	if secret == "" || !strings.HasPrefix(str(setup["otpauth_url"]), "otpauth://totp/") {
		t.Fatalf("unexpected setup response: %v", setup)
	}

	baseStep := time.Now().Unix() / totpPeriod
	validCode := totpCodeAt(secret, baseStep-1)
	enableRec := httpCall(handler, "POST", "/api/v1/session/totp/enable", M{"code": validCode}, "", "", "https://admin.test", csrf1, "e2e-totp-enable-0001", ck1)
	if enableRec.Code != 200 {
		t.Fatalf("totp enable failed: %d %s", enableRec.Code, enableRec.Body.String())
	}
	recovery := array(object(enableRec.Body.Bytes())["recovery_codes"])
	if len(recovery) != 8 {
		t.Fatalf("expected 8 recovery codes, got %d", len(recovery))
	}

	_, _, needTotp := loginSessionHTTP(t, handler, "admin", newPass, "")
	if needTotp.Code != 401 || str(object(needTotp.Body.Bytes())["code"]) != "TOTP_REQUIRED" {
		t.Fatalf("expected 401 TOTP_REQUIRED, got %d %s", needTotp.Code, needTotp.Body.String())
	}

	badCode := "000000"
	if validCode == badCode {
		badCode = "000001"
	}
	_, _, badTotp := loginSessionHTTP(t, handler, "admin", newPass, badCode)
	if badTotp.Code != 401 || str(object(badTotp.Body.Bytes())["code"]) != "TOTP_INVALID" {
		t.Fatalf("expected 401 TOTP_INVALID, got %d %s", badTotp.Code, badTotp.Body.String())
	}

	_, _, okTotp := loginSessionHTTP(t, handler, "admin", newPass, totpCodeAt(secret, baseStep))
	if okTotp.Code != 200 {
		t.Fatalf("expected login with valid TOTP to succeed, got %d %s", okTotp.Code, okTotp.Body.String())
	}

	recCode := str(recovery[0])
	_, _, okRecovery := loginSessionHTTP(t, handler, "admin", newPass, recCode)
	if okRecovery.Code != 200 {
		t.Fatalf("expected login with recovery code to succeed, got %d %s", okRecovery.Code, okRecovery.Body.String())
	}
	secAfterRec := object(httpCall(handler, "GET", "/api/v1/session/security", nil, "", "", "", "", "", ck1).Body.Bytes())
	if integer(secAfterRec["recovery_remaining"]) != 7 {
		t.Fatalf("expected 7 remaining recovery codes, got %v", secAfterRec["recovery_remaining"])
	}
	_, _, reuseRec := loginSessionHTTP(t, handler, "admin", newPass, recCode)
	if reuseRec.Code != 401 {
		t.Fatalf("expected consumed recovery code to be rejected, got %d", reuseRec.Code)
	}

	disRec := httpCall(handler, "POST", "/api/v1/session/totp/disable", M{
		"current_password": newPass,
		"code":             totpCodeAt(secret, baseStep+1),
	}, "", "", "https://admin.test", csrf1, "e2e-totp-dis-0000001", ck1)
	if disRec.Code != 200 || object(disRec.Body.Bytes())["enabled"] != false {
		t.Fatalf("totp disable failed: %d %s", disRec.Code, disRec.Body.String())
	}

	// 验证 ResetAdminTOTP 维护 CLI 逃生通道
	setup2 := object(httpCall(handler, "POST", "/api/v1/session/totp/setup", M{"current_password": newPass}, "", "", "https://admin.test", csrf1, "e2e-totp-setup-00002", ck1).Body.Bytes())
	_ = httpCall(handler, "POST", "/api/v1/session/totp/enable", M{"code": totpCodeAt(str(setup2["secret"]), time.Now().Unix()/totpPeriod)}, "", "", "https://admin.test", csrf1, "e2e-totp-enable-0002", ck1)
	if !ResetAdminTOTP(c.Settings, "admin") {
		t.Fatal("expected ResetAdminTOTP to return true")
	}
	_, _, okAfterCLI := loginSessionHTTP(t, handler, "admin", newPass, "")
	if okAfterCLI.Code != 200 {
		t.Fatalf("expected login without TOTP after CLI reset, got %d %s", okAfterCLI.Code, okAfterCLI.Body.String())
	}
}

func TestProductionBatchCreateUsersAndPublish(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	handler := API(c)
	ck, csrf, _ := loginSessionHTTP(t, handler, "admin", "only-a-test-password", "")

	items := make([]M, 5)
	for i := range 5 {
		items[i] = M{"display_name": fmt.Sprintf("批量用户%d", i+1), "note": "e2e"}
	}
	batchRec := httpCall(handler, "POST", "/api/v1/users/batch", M{
		"users":             items,
		"group_ids":         []string{"grp_hk"},
		"quota_limit_bytes": "1073741824",
	}, "", "", "https://admin.test", csrf, "e2e-batch-users-0001", ck)
	if batchRec.Code != 202 {
		t.Fatalf("batch create failed: %d %s", batchRec.Code, batchRec.Body.String())
	}
	res := object(batchRec.Body.Bytes())
	opID := str(res["operation_id"])
	if integer(res["count"]) != 5 || opID == "" {
		t.Fatalf("unexpected batch result: %v", res)
	}

	var outboxCount int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		outboxCount = integer(d.Value("SELECT count(*) FROM outbox WHERE operation_id=?", opID))
	})
	if outboxCount != 1 {
		t.Fatalf("expected exactly 1 aggregated outbox task for node_hk, got %d", outboxCount)
	}

	tr := &fakeTransport{}
	w := NewWorker(c, tr)
	if !w.Step() {
		t.Fatal("expected worker step to process batch task")
	}
	if w.Step() {
		t.Fatal("expected only one task per node for 5 batched users")
	}

	pubHandler := PublicAPI(c.Settings.PublicDir)
	var firstToken string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		active := integer(d.Value("SELECT count(*) FROM users WHERE status='active'"))
		published := integer(d.Value("SELECT count(*) FROM subscriptions WHERE state='published'"))
		if active != 5 || published != 5 {
			t.Fatalf("expected 5 active & published users, got active=%d published=%d", active, published)
		}
		opState := str(d.Value("SELECT state FROM operations WHERE id=?", opID))
		if opState != "completed" {
			t.Fatalf("expected operation completed, got %s", opState)
		}
		cipher := str(d.Value("SELECT token_ciphertext FROM subscriptions LIMIT 1"))
		firstToken = str(c.Vault.Decrypt(cipher))
	})

	subReq := httptest.NewRequest("GET", "/s/"+firstToken+"/surge.conf", nil)
	subReq.Header.Set("User-Agent", "Surge/5")
	subRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(subRec, subReq)
	if subRec.Code != 200 || subRec.Body.Len() == 0 {
		t.Fatalf("expected published subscription for batch user, got %d %s", subRec.Code, subRec.Body.String())
	}
}

func TestProductionLedgerReplacementAndTLSCheck(t *testing.T) {
	c := testControl(t)
	c.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	reg := c.CreateAgentRegistration("admin", "e2e-ledger-agent-reg1", "node_hk")
	tok := str(c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        strings.Repeat("k", 40),
		"version":           Version,
	}, "100.70.0.10")["agent_token"])

	handler := API(c)
	ck, csrf, _ := loginSessionHTTP(t, handler, "admin", "only-a-test-password", "")

	ts := now()
	epoch := "ctr@1"
	cfgHash := strings.Repeat("c", 64)
	mkSnap := func(ledgerID string, seq int64) Snapshot {
		s := Snapshot{
			SchemaVersion: 1,
			NodeID:        "node_hk",
			LedgerID:      ledgerID,
			Seq:           seq,
			StartedAt:     ts,
			SampledAt:     &ts,
			SourceEpoch:   &epoch,
			ConfigHash:    &cfgHash,
			Inbounds: []LedgerInbound{{
				InboundID: "inb_any",
				Tag:       "anytls-in",
				Protocol:  "anytls",
				Upload:    "100",
				Download:  "200",
				Port:      443,
				StartedAt: ts,
				Active:    true,
			}},
			TotalInbounds: 1,
			Quality:       DataQuality{Integrity: "ok"},
		}
		s.Seal()
		return s
	}

	// 1) 初始账本上报
	okTel := httpCall(handler, "POST", "/api/v1/agent/telemetry", M{"node_id": "node_hk", "snapshot": mkSnap("ledger_hk_v1", 1)}, "100.70.0.10:5000", tok, "", "", "", nil)
	if okTel.Code != 200 {
		t.Fatalf("initial telemetry failed: %d %s", okTel.Code, okTel.Body.String())
	}

	// 2) 新账本上报触发 409 LEDGER_CHANGED 并保存 pending_replacement 与高优告警
	chgTel := httpCall(handler, "POST", "/api/v1/agent/telemetry", M{"node_id": "node_hk", "snapshot": mkSnap("ledger_hk_v2", 1)}, "100.70.0.10:5000", tok, "", "", "", nil)
	if chgTel.Code != 409 || str(object(chgTel.Body.Bytes())["code"]) != "LEDGER_CHANGED" {
		t.Fatalf("expected 409 LEDGER_CHANGED, got %d %s", chgTel.Code, chgTel.Body.String())
	}

	ledgerRec := httpCall(handler, "GET", "/api/v1/nodes/node_hk/ledger", nil, "", "", "", "", "", ck)
	if ledgerRec.Code != 200 {
		t.Fatalf("get ledger failed: %d", ledgerRec.Code)
	}
	ledger := object(ledgerRec.Body.Bytes())
	pending := mapping(ledger["pending_replacement"])
	if str(pending["previous_ledger_id"]) != "ledger_hk_v1" || str(pending["new_ledger_id"]) != "ledger_hk_v2" {
		t.Fatalf("unexpected pending replacement: %v", ledger)
	}

	// 3) Reconcile 不得把 LEDGER_CHANGED 降级成 medium
	w := NewWorker(c, &fakeTransport{})
	w.Reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		sev := str(d.Value("SELECT severity FROM alerts WHERE dedupe_key='telemetry:node_hk'"))
		if sev != "high" {
			t.Fatalf("expected Reconcile to preserve high LEDGER_CHANGED alert, got %s", sev)
		}
	})

	// 4) Web API 确认账本换代
	repRec := httpCall(handler, "POST", "/api/v1/nodes/node_hk/ledger/replace", M{
		"previous_ledger_id": "ledger_hk_v1",
		"ledger_id":          "ledger_hk_v2",
	}, "", "", "https://admin.test", csrf, "e2e-ledger-replace-1", ck)
	if repRec.Code != 200 || object(repRec.Body.Bytes())["replaced"] != true {
		t.Fatalf("replace ledger failed: %d %s", repRec.Code, repRec.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		st := str(d.Value("SELECT state FROM alerts WHERE dedupe_key='telemetry:node_hk'"))
		if st != "resolved" {
			t.Fatalf("expected telemetry alert resolved after replacement, got %s", st)
		}
	})
	okNext := httpCall(handler, "POST", "/api/v1/agent/telemetry", M{"node_id": "node_hk", "snapshot": mkSnap("ledger_hk_v2", 2)}, "100.70.0.10:5000", tok, "", "", "", nil)
	if okNext.Code != 200 {
		t.Fatalf("telemetry after replacement failed: %d %s", okNext.Code, okNext.Body.String())
	}

	// 5) TLS 证书到期检测（本地自签 TLS server + QUIC 跳过）
	c.allowPrivateTLSDial = true
	startTLS := func(cert tls.Certificate) (int, func()) {
		srv := httptest.NewUnstartedServer(http.NewServeMux())
		srv.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
		srv.StartTLS()
		_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
		check(err)
		port, err := strconv.Atoi(portStr)
		check(err)
		return port, srv.Close
	}

	nowT := time.Now().UTC()
	validPort, closeValid := startTLS(makeSelfSignedTLSCert(t, nowT.Add(-24*time.Hour), nowT.Add(90*24*time.Hour)))
	defer closeValid()
	expiringPort, closeExpiring := startTLS(makeSelfSignedTLSCert(t, nowT.Add(-24*time.Hour), nowT.Add(5*24*time.Hour)))
	defer closeExpiring()
	expiredPort, closeExpired := startTLS(makeSelfSignedTLSCert(t, nowT.Add(-60*24*time.Hour), nowT.Add(-2*24*time.Hour)))
	defer closeExpired()

	setNodeEndpoints := func(eps []Endpoint) {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			d.Exec("UPDATE nodes SET endpoints_json=?,public_host='127.0.0.1' WHERE id='node_hk'", string(canonical(eps)))
		})
	}

	setNodeEndpoints([]Endpoint{
		{InboundID: "inb_ok", Protocol: "anytls", Tag: "anytls-ok", Server: "127.0.0.1", Port: validPort, SNI: "localhost"},
		{InboundID: "inb_tuic", Protocol: "tuic", Tag: "tuic-udp", Server: "127.0.0.1", Port: 8443, SNI: "localhost"},
	})
	chkOK := httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-tls-ok-000000001", ck)
	if chkOK.Code != 200 || str(object(chkOK.Body.Bytes())["status"]) != "ok" {
		t.Fatalf("expected ok TLS check, got %d %s", chkOK.Code, chkOK.Body.String())
	}

	setNodeEndpoints([]Endpoint{
		{InboundID: "inb_ok", Protocol: "anytls", Tag: "anytls-ok", Server: "127.0.0.1", Port: validPort, SNI: "localhost"},
		{InboundID: "inb_exp", Protocol: "trojan", Tag: "trojan-soon", Server: "127.0.0.1", Port: expiringPort, SNI: "localhost", TLS: boolPtr(true)},
	})
	chkExp := httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-tls-exp-00000001", ck)
	if chkExp.Code != 200 || str(object(chkExp.Body.Bytes())["status"]) != "expiring" {
		t.Fatalf("expected expiring TLS check, got %d %s", chkExp.Code, chkExp.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,severity FROM alerts WHERE dedupe_key='tls-expiry:node_hk'")
		if row == nil || str(row["state"]) != "open" || str(row["severity"]) != "medium" {
			t.Fatalf("expected medium open tls-expiry alert, got %v", row)
		}
	})

	setNodeEndpoints([]Endpoint{
		{InboundID: "inb_dead", Protocol: "anytls", Tag: "anytls-dead", Server: "127.0.0.1", Port: expiredPort, SNI: "localhost"},
	})
	chkDead := httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-tls-dead-0000001", ck)
	if chkDead.Code != 200 || str(object(chkDead.Body.Bytes())["status"]) != "expired" {
		t.Fatalf("expected expired TLS check, got %d %s", chkDead.Code, chkDead.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,severity FROM alerts WHERE dedupe_key='tls-expiry:node_hk'")
		if row == nil || str(row["state"]) != "open" || str(row["severity"]) != "high" {
			t.Fatalf("expected high open tls-expiry alert, got %v", row)
		}
	})

	// 恢复有效证书后自动解决告警
	setNodeEndpoints([]Endpoint{
		{InboundID: "inb_ok", Protocol: "anytls", Tag: "anytls-ok", Server: "127.0.0.1", Port: validPort, SNI: "localhost"},
	})
	chkRecovered := httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-tls-rec-00000001", ck)
	if chkRecovered.Code != 200 || str(object(chkRecovered.Body.Bytes())["status"]) != "ok" {
		t.Fatalf("expected recovered TLS check ok, got %d %s", chkRecovered.Code, chkRecovered.Body.String())
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if st := str(d.Value("SELECT state FROM alerts WHERE dedupe_key='tls-expiry:node_hk'")); st != "resolved" {
			t.Fatalf("expected tls-expiry alert resolved, got %s", st)
		}
	})
}

func TestProductionReadinessHealthBackupAndOpenAPIContracts(t *testing.T) {
	c := testControl(t)
	c.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	c.Settings.BackupDir = filepath.Join(t.TempDir(), "backups")
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")

	// 模拟 Worker 在线心跳
	c.hub().startWorker()
	defer c.hub().stopWorker()

	handler := API(c)

	// 1) /readyz 正常返回 200，模拟心跳超期返回 503
	readyOK := httpCall(handler, "GET", "/readyz", nil, "", "", "", "", "", nil)
	if readyOK.Code != 200 || str(object(readyOK.Body.Bytes())["status"]) != "ready" {
		t.Fatalf("expected 200 ready, got %d %s", readyOK.Code, readyOK.Body.String())
	}
	c.hub().workerHeartbeatUnix.Store(time.Now().Add(-5 * time.Minute).Unix())
	readyStale := httpCall(handler, "GET", "/readyz", nil, "", "", "", "", "", nil)
	if readyStale.Code != 503 || str(object(readyStale.Body.Bytes())["status"]) != "degraded" {
		t.Fatalf("expected 503 degraded when worker stale, got %d %s", readyStale.Code, readyStale.Body.String())
	}
	c.hub().beatWorker()

	ck, csrf, _ := loginSessionHTTP(t, handler, "admin", "only-a-test-password", "")
	ckOther, _, _ := loginSessionHTTP(t, handler, "admin", "only-a-test-password", "")
	_ = ckOther

	// 加载 OpenAPI JSON Schema 编译器，严格校验全部 12 个新增端点的响应体
	schemaDoc := object(contracts.OpenAPI)
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", schemaDoc))
	validate := func(openapiPath, method string, expectedStatus int, rec *httptest.ResponseRecorder) M {
		t.Helper()
		if rec.Code != expectedStatus {
			t.Fatalf("%s %s returned %d (expected %d): %s", method, openapiPath, rec.Code, expectedStatus, rec.Body.String())
		}
		ptr := fmt.Sprintf("https://schema.sbctl.test/openapi.json#/paths/%s/%s/responses/%d/content/application~1json/schema",
			strings.ReplaceAll(openapiPath, "/", "~1"), method, expectedStatus)
		s, err := compiler.Compile(ptr)
		if err != nil {
			t.Fatalf("compile schema %s: %v", ptr, err)
		}
		var v any
		check(json.Unmarshal(rec.Body.Bytes(), &v))
		if err := s.Validate(v); err != nil {
			t.Fatalf("OpenAPI schema mismatch for %s %s: %v\nbody=%s", method, openapiPath, err, rec.Body.String())
		}
		return object(rec.Body.Bytes())
	}

	validate("/api/v1/system/health", "get", 200,
		httpCall(handler, "GET", "/api/v1/system/health", nil, "", "", "", "", "", ck))

	backupRes := validate("/api/v1/system/backup", "post", 201,
		httpCall(handler, "POST", "/api/v1/system/backup", nil, "", "", "https://admin.test", csrf, "e2e-contract-backup1", ck))
	backupDir := str(backupRes["directory"])
	restoredSettings := restoreController(backupDir, filepath.Join(t.TempDir(), "restored"), c.Settings.KeyFile)
	restoredCtrl := NewControl(restoredSettings)
	t.Cleanup(restoredCtrl.Close)
	doc := restoredCtrl.Doctor()
	if str(doc["language"]) != "go" {
		t.Fatalf("unexpected doctor after restore: %v", doc)
	}

	validate("/api/v1/session/security", "get", 200,
		httpCall(handler, "GET", "/api/v1/session/security", nil, "", "", "", "", "", ck))
	setupRes := validate("/api/v1/session/totp/setup", "post", 200,
		httpCall(handler, "POST", "/api/v1/session/totp/setup", M{"current_password": "only-a-test-password"}, "", "", "https://admin.test", csrf, "e2e-contract-setup-1", ck))
	secret := str(setupRes["secret"])
	contractStep := time.Now().Unix() / totpPeriod
	validate("/api/v1/session/totp/enable", "post", 200,
		httpCall(handler, "POST", "/api/v1/session/totp/enable", M{"code": totpCodeAt(secret, contractStep-1)}, "", "", "https://admin.test", csrf, "e2e-contract-enable1", ck))
	validate("/api/v1/session/totp/disable", "post", 200,
		httpCall(handler, "POST", "/api/v1/session/totp/disable", M{"current_password": "only-a-test-password", "code": totpCodeAt(secret, contractStep)}, "", "", "https://admin.test", csrf, "e2e-contract-disabl1", ck))
	validate("/api/v1/session/password", "post", 200,
		httpCall(handler, "POST", "/api/v1/session/password", M{"current_password": "only-a-test-password", "new_password": "only-a-new-test-password"}, "", "", "https://admin.test", csrf, "e2e-contract-pass-01", ck))
	validate("/api/v1/session/revoke-others", "post", 200,
		httpCall(handler, "POST", "/api/v1/session/revoke-others", nil, "", "", "https://admin.test", csrf, "e2e-contract-revoke1", ck))

	// 准备 LEDGER_CHANGED 后验证 ledger GET & replace 与 tls-check
	reg := c.CreateAgentRegistration("admin", "e2e-contract-reg-001", "node_hk")
	tok := str(c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        strings.Repeat("k", 40),
		"version":           Version,
	}, "100.70.0.10")["agent_token"])
	ts := now()
	epoch := "ctr@1"
	cfgHash := strings.Repeat("c", 64)
	mk := func(id string) Snapshot {
		s := Snapshot{
			SchemaVersion: 1,
			NodeID:        "node_hk",
			LedgerID:      id,
			Seq:           1,
			StartedAt:     ts,
			SampledAt:     &ts,
			SourceEpoch:   &epoch,
			ConfigHash:    &cfgHash,
			Inbounds:      []LedgerInbound{{InboundID: "inb_a", Tag: "tuic-in", Protocol: "tuic", Upload: "10", Download: "20", Port: 443, StartedAt: ts, Active: true}},
			TotalInbounds: 1,
			Quality:       DataQuality{Integrity: "ok"},
		}
		s.Seal()
		return s
	}
	_ = httpCall(handler, "POST", "/api/v1/agent/telemetry", M{"node_id": "node_hk", "snapshot": mk("led_1")}, "100.70.0.10:5000", tok, "", "", "", nil)
	_ = httpCall(handler, "POST", "/api/v1/agent/telemetry", M{"node_id": "node_hk", "snapshot": mk("led_2")}, "100.70.0.10:5000", tok, "", "", "", nil)

	validate("/api/v1/nodes/{id}/ledger", "get", 200,
		httpCall(handler, "GET", "/api/v1/nodes/node_hk/ledger", nil, "", "", "", "", "", ck))
	validate("/api/v1/nodes/{id}/ledger/replace", "post", 200,
		httpCall(handler, "POST", "/api/v1/nodes/node_hk/ledger/replace", M{"previous_ledger_id": "led_1", "ledger_id": "led_2"}, "", "", "https://admin.test", csrf, "e2e-contract-rep-001", ck))
	validate("/api/v1/nodes/{id}/tls-check", "post", 200,
		httpCall(handler, "POST", "/api/v1/nodes/node_hk/tls-check", nil, "", "", "https://admin.test", csrf, "e2e-contract-tls-001", ck))
	validate("/api/v1/users/batch", "post", 202,
		httpCall(handler, "POST", "/api/v1/users/batch", M{"users": []M{{"display_name": "契约批量一"}}, "group_ids": []string{"grp_hk"}}, "", "", "https://admin.test", csrf, "e2e-contract-batch-1", ck))
}
