package sbctl

import (
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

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
