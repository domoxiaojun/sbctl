package sbctl

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"sbctl/contracts"
)

func TestV21AutomationAutoReenableAlertsAndBackupVerify(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.BackupDir = t.TempDir()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	w := NewWorker(c, &fakeTransport{})

	apiHandler := AdminOnlyAPI(c)
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", bytes.NewReader(canonical(M{"login_name": "admin", "password": "only-a-test-password"})))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://admin.test")
	loginRec := httptest.NewRecorder()
	apiHandler.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != 200 {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	csrf := str(object(loginRec.Body.Bytes())["csrf_token"])
	cookie := loginRec.Result().Cookies()[0]

	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", object(contracts.OpenAPI)))
	validateOpenAPI := func(openapiPath, method string, rec *httptest.ResponseRecorder) M {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("%s %s returned %d: %s", method, openapiPath, rec.Code, rec.Body.String())
		}
		ptr := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll(openapiPath, "/", "~1") + "/" + method + "/responses/200/content/application~1json/schema"
		schema, err := compiler.Compile(ptr)
		check(err)
		var v any
		check(json.Unmarshal(rec.Body.Bytes(), &v))
		if err := schema.Validate(v); err != nil {
			t.Fatalf("OpenAPI schema mismatch for %s %s: %v\nbody=%s", method, openapiPath, err, rec.Body.String())
		}
		return object(rec.Body.Bytes())
	}
	callAPI := func(method, path string, body M, key string) *httptest.ResponseRecorder {
		var r *bytes.Reader
		if body != nil {
			r = bytes.NewReader(canonical(body))
		} else {
			r = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, r)
		req.AddCookie(cookie)
		req.Header.Set("Origin", "https://admin.test")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		apiHandler.ServeHTTP(rec, req)
		return rec
	}

	// 1. Create a user expiring in 48h -> Worker.Reconcile opens user-expiry alert with category & user_id.
	soon := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	created := c.CreateUser("admin", "v21-create-expiring-01", CreateUser{
		DisplayName:   "即将到期用户",
		GroupIDs:      []string{"grp_hk"},
		ExpiresAt:     &soon,
		QuotaResetDay: 5,
	}, nil)
	for w.Step() {
	}
	w.Reconcile()
	var uid string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uid = str(d.Value("SELECT user_id FROM operations WHERE id=?", created["operation_id"]))
	})

	alertsObj := validateOpenAPI("/api/v1/alerts", "get", callAPI("GET", "/api/v1/alerts?status=open", nil, ""))
	foundExpiry := false
	for _, raw := range array(alertsObj["items"]) {
		a := mapping(raw)
		if str(a["category"]) == "user_expiry" && str(a["user_id"]) == uid {
			foundExpiry = true
		}
	}
	if !foundExpiry {
		t.Fatalf("expected open user_expiry alert with user_id=%s, got %#v", uid, alertsObj["items"])
	}

	// 2. Updating quota_reset_day invalidates publish fingerprint and updates live portal metadata.
	later := time.Now().UTC().Add(30 * 24 * time.Hour).Format(time.RFC3339)
	var metaVer int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		metaVer = integer(userManagement(d, uid)["metadata_version"])
	})
	editRes := validateOpenAPI("/api/v1/users/{id}/metadata", "post",
		callAPI("POST", "/api/v1/users/"+uid+"/metadata", M{
			"version":           metaVer,
			"display_name":      "即将到期用户",
			"note":              "已续期",
			"expires_at":        later,
			"quota_limit_bytes": "0",
			"quota_reset_day":   22,
		}, "v21-edit-extend-0001"))
	if !boolean(editRes["saved"]) {
		t.Fatalf("expected saved=true, got %#v", editRes)
	}
	w.Reconcile()

	// Expiry alert must auto-resolve after extending beyond 72h.
	var expiryState string
	var tok string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		expiryState = str(d.Value("SELECT state FROM alerts WHERE dedupe_key=?", "user-expiry:"+uid))
		tok = str(c.Vault.Decrypt(str(d.Value("SELECT token_ciphertext FROM subscriptions WHERE user_id=?", uid))))
	})
	if expiryState != "resolved" {
		t.Fatalf("expected user-expiry alert resolved after extension, got %q", expiryState)
	}
	meta, _ := c.Public.ReadPortalInfo(tok)
	if integer(mapping(meta["portal"])["reset_day"]) != 22 {
		t.Fatalf("expected portal reset_day updated to 22 via fingerprint invalidation, got %#v", meta["portal"])
	}

	// 3. Disable user, then edit metadata with auto_reenable=true -> single-step re-enable!
	var rev int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rev = integer(d.Value("SELECT revision FROM users WHERE id=?", uid))
		metaVer = integer(userManagement(d, uid)["metadata_version"])
	})
	c.DisableUser("admin", "v21-disable-user-0001", uid, DisableUser{Revision: &rev, Reason: "测试停用"})
	for w.Step() {
	}
	editReenable := validateOpenAPI("/api/v1/users/{id}/metadata", "post",
		callAPI("POST", "/api/v1/users/"+uid+"/metadata", M{
			"version":           metaVer,
			"display_name":      "即将到期用户",
			"note":              "续期并恢复",
			"expires_at":        later,
			"quota_limit_bytes": "0",
			"quota_reset_day":   22,
			"auto_reenable":     true,
		}, "v21-edit-reenable-01"))
	if !boolean(editReenable["reenabled"]) || str(editReenable["operation_id"]) == "" {
		t.Fatalf("expected edit auto_reenable to re-enable disabled user, got %#v", editReenable)
	}
	for w.Step() {
	}

	// 4. Disable again, then ResetUserQuota with auto_reenable=true -> single-step re-enable!
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rev = integer(d.Value("SELECT revision FROM users WHERE id=?", uid))
		metaVer = integer(userManagement(d, uid)["metadata_version"])
	})
	c.DisableUser("admin", "v21-disable-user-0002", uid, DisableUser{Revision: &rev, Reason: "测试配额停用"})
	for w.Step() {
	}
	resetRes := validateOpenAPI("/api/v1/users/{id}/quota-reset", "post",
		callAPI("POST", "/api/v1/users/"+uid+"/quota-reset", M{
			"version":       metaVer,
			"reason":        "重置流量并自动恢复",
			"auto_reenable": true,
		}, "v21-reset-reenable-01"))
	if !boolean(resetRes["reenabled"]) || str(resetRes["operation_id"]) == "" {
		t.Fatalf("expected quota-reset auto_reenable to re-enable disabled user, got %#v", resetRes)
	}
	for w.Step() {
	}

	// 5. Disable again, then BatchEditUsers with auto_reenable=true -> single-step re-enable!
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rev = integer(d.Value("SELECT revision FROM users WHERE id=?", uid))
	})
	c.DisableUser("admin", "v21-disable-user-0003", uid, DisableUser{Revision: &rev, Reason: "测试批量停用"})
	for w.Step() {
	}
	batchRes := validateOpenAPI("/api/v1/users/batch-metadata", "post",
		callAPI("POST", "/api/v1/users/batch-metadata", M{
			"user_ids":       []string{uid},
			"set_expires_at": true,
			"expires_at":     later,
			"auto_reenable":  true,
			"reason":         "批量续期并恢复",
		}, "v21-batch-reenable-01"))
	if integer(batchRes["reenabled_count"]) != 1 || len(array(batchRes["reenabled_operation_ids"])) != 1 {
		t.Fatalf("expected batch auto_reenable to re-enable 1 user, got %#v", batchRes)
	}
	for w.Step() {
	}

	// 6. Backup policy + one-click API isolated recovery verification (zero SSH!).
	badPol := callAPI("POST", "/api/v1/system/backup/policy", M{"interval_hours": 5, "keep_count": 7}, "v21-backup-pol-bad-01")
	if badPol.Code != 422 {
		t.Fatalf("expected 422 for invalid interval_hours, got %d", badPol.Code)
	}
	polObj := validateOpenAPI("/api/v1/system/backup/policy", "post",
		callAPI("POST", "/api/v1/system/backup/policy", M{"interval_hours": 24, "keep_count": 7}, "v21-backup-pol-ok-001"))
	if integer(polObj["interval_hours"]) != 24 || integer(polObj["keep_count"]) != 7 {
		t.Fatalf("unexpected backup policy: %#v", polObj)
	}
	if !c.shouldRunScheduledBackup(time.Now()) {
		t.Fatal("expected shouldRunScheduledBackup=true before first scheduled backup")
	}
	c.runScheduledBackup()
	if c.shouldRunScheduledBackup(time.Now()) {
		t.Fatal("expected shouldRunScheduledBackup=false right after scheduled backup")
	}

	verifyObj := validateOpenAPI("/api/v1/system/backup/verify", "post",
		callAPI("POST", "/api/v1/system/backup/verify", M{}, "v21-backup-verify-001"))
	if !boolean(verifyObj["recorded"]) || str(verifyObj["snapshot"]) == "" {
		t.Fatalf("expected recorded=true and snapshot name, got %#v", verifyObj)
	}

	healthObj := validateOpenAPI("/api/v1/system/health", "get",
		callAPI("GET", "/api/v1/system/health", nil, ""))
	if str(mapping(healthObj["operational"])["restore_state"]) != "verified" {
		t.Fatalf("expected operational.restore_state=verified after API verify, got %#v", healthObj["operational"])
	}
	if integer(mapping(healthObj["backup_policy"])["keep_count"]) != 7 {
		t.Fatalf("expected backup_policy.keep_count=7 in health, got %#v", healthObj["backup_policy"])
	}

	// 7. Debounced post-change node health check queue.
	c.hub().QueueNodeHealthCheck("node_hk")
	c.hub().QueueNodeHealthCheck("node_hk")
	queued := c.hub().DrainNodeHealthChecks()
	if len(queued) != 1 || queued[0] != "node_hk" {
		t.Fatalf("expected single debounced queued node_hk, got %v", queued)
	}
	if again := c.hub().DrainNodeHealthChecks(); len(again) != 0 {
		t.Fatalf("expected empty drain after consume, got %v", again)
	}
	// Verify UpdateNodeLabels changing public_host queues node health check.
	c.hub().mu.Lock()
	clear(c.hub().lastHealthQueued)
	c.hub().mu.Unlock()
	var nVer int64
	var draft NodeDraft
	cfg := c.NodeConfig("node_hk")
	nVer = integer(cfg["version"])
	decode(canonical(cfg["draft"]), &draft)
	draft.PublicHost = "hk-new.example.invalid"
	c.UpdateNodeLabels("admin", "v21-node-host-change1", "node_hk", nVer, draft)
	queuedAfterEdit := c.hub().DrainNodeHealthChecks()
	if len(queuedAfterEdit) != 1 || queuedAfterEdit[0] != "node_hk" {
		t.Fatalf("expected UpdateNodeLabels host change to queue node health check, got %v", queuedAfterEdit)
	}
	if !strings.HasPrefix(str(verifyObj["snapshot"]), "sbctl-") {
		t.Fatalf("unexpected snapshot format: %q", verifyObj["snapshot"])
	}
}
