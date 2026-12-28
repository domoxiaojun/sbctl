package sbctl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"sbctl/contracts"
)

var v22LoginMu sync.Mutex

func newV22APITestHelper(t *testing.T, c *Control, handler http.Handler) (func(method, path string, body M, key string) *httptest.ResponseRecorder, func(openapiPath, method string, rec *httptest.ResponseRecorder) M) {
	t.Helper()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	v22LoginMu.Lock()
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", bytes.NewReader(canonical(M{"login_name": "admin", "password": "only-a-test-password"})))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://admin.test")
	loginRec := httptest.NewRecorder()
	handler.ServeHTTP(loginRec, loginReq)
	v22LoginMu.Unlock()
	if loginRec.Code != 200 {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	csrf := str(object(loginRec.Body.Bytes())["csrf_token"])
	sessionCookie := loginRec.Result().Cookies()[0]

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
		req.AddCookie(sessionCookie)
		req.Header.Set("Origin", "https://admin.test")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet && method != http.MethodHead {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		return rec
	}
	return callAPI, validateOpenAPI
}

func TestV22InboundUpgradeLocalPasswordsAndCapabilities(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	w := NewWorker(c, &fakeTransport{})
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// Find the pre-registered test node and its managed inbound.
	var nodeID, managedInbID, managedTag string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		n := d.One("SELECT id,endpoints_json FROM nodes ORDER BY id LIMIT 1")
		nodeID = str(n["id"])
		eps := decodeEndpoints(n["endpoints_json"])
		managedInbID = eps[0].InboundID
		managedTag = eps[0].Tag
	})

	// Seed node_catalog + node_config_snapshots with:
	// 1) managed inbound containing named + unnamed local passwords (and 1 panel user usr_existing)
	// 2) unmanaged grantable SS2022 single-password inbound -> auto_join_and_promote
	// 3) unmanaged legacy SS aes-256-gcm single-password inbound -> needs_multiuser_config
	rawConfig := M{
		"inbounds": []any{
			M{
				"type":        "anytls",
				"tag":         managedTag,
				"listen_port": 443,
				"tls":         M{"enabled": true, "server_name": "hk.example.test"},
				"users": []any{
					M{"name": "legacy_alice", "password": "secret-alice-plaintext"},
					M{"name": "", "password": "secret-unnamed-plaintext"},
					M{"name": "usr_already_panel", "password": "secret-panel-user"},
				},
			},
			M{
				"type":        "shadowsocks",
				"tag":         "ss2022-single",
				"listen_port": 8388,
				"method":      "2022-blake3-aes-128-gcm",
				"password":    "AAAAAAAAAAAAAAAAAAAAAA==",
			},
			M{
				"type":        "shadowsocks",
				"tag":         "ss-legacy-single",
				"listen_port": 8389,
				"method":      "aes-256-gcm",
				"password":    "legacy-secret-do-not-leak",
			},
		},
	}
	catalog := M{
		"node_id":    nodeID,
		"hash":       strings.Repeat("a", 64),
		"checked_at": now(),
		"items": []any{
			M{
				"inbound_id":  managedInbID,
				"tag":         managedTag,
				"protocol":    "anytls",
				"listen":      "::",
				"port":        443,
				"tls":         true,
				"user_count":  3,
				"method":      "",
				"target_host": "",
				"target_port": 0,
				"managed":     true,
				"enabled":     true,
			},
			M{
				"inbound_id":  "inb_ss2022_single",
				"tag":         "ss2022-single",
				"protocol":    "shadowsocks",
				"listen":      "::",
				"method":      "2022-blake3-aes-128-gcm",
				"port":        8388,
				"tls":         false,
				"user_count":  0,
				"target_host": "",
				"target_port": 0,
				"managed":     false,
				"enabled":     true,
			},
			M{
				"inbound_id":  "inb_ss_legacy_single",
				"tag":         "ss-legacy-single",
				"protocol":    "shadowsocks",
				"listen":      "::",
				"method":      "aes-256-gcm",
				"port":        8389,
				"tls":         false,
				"user_count":  0,
				"target_host": "",
				"target_port": 0,
				"managed":     false,
				"enabled":     true,
			},
		},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		encCfg := c.Vault.Encrypt(rawConfig)
		tsNow := now()
		d.Exec(`INSERT INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,checked_at,updated_at) VALUES (?,1,?,'epoch-1',?,?,'synced',?,?)
			ON CONFLICT(node_id) DO UPDATE SET config_ciphertext=excluded.config_ciphertext,projection_ciphertext=excluded.projection_ciphertext,state='synced',checked_at=excluded.checked_at,updated_at=excluded.updated_at`,
			nodeID, strings.Repeat("b", 64), encCfg, encCfg, tsNow, tsNow)
		d.Exec(`INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?)
			ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at`,
			nodeID, string(canonical(catalog)), tsNow)
	})

	// 1. Inspect NodeConfig and verify local_entries, upgrade_capability, and zero secret leakage.
	cfgRec := callAPI("GET", "/api/v1/nodes/"+nodeID+"/config", nil, "")
	if strings.Contains(cfgRec.Body.String(), "secret-alice-plaintext") || strings.Contains(cfgRec.Body.String(), "legacy-secret-do-not-leak") {
		t.Fatalf("plaintext local password leaked in NodeConfig response!")
	}
	cfgObj := validateOpenAPI("/api/v1/nodes/{id}/config", "get", cfgRec)
	items := array(mapping(cfgObj["protocol_catalog"])["items"])
	if len(items) != 3 {
		t.Fatalf("expected 3 catalog items, got %d", len(items))
	}
	byTag := map[string]M{}
	for _, raw := range items {
		m := mapping(raw)
		byTag[str(m["tag"])] = m
	}
	managedItem := byTag[managedTag]
	if str(managedItem["upgrade_capability"]) != "ready_to_promote" {
		t.Fatalf("expected ready_to_promote on managed inbound, got %v", managedItem["upgrade_capability"])
	}
	if len(array(managedItem["local_entries"])) != 2 {
		t.Fatalf("expected 2 local_entries (named + unnamed, excluding usr_), got %#v", managedItem["local_entries"])
	}
	if str(byTag["ss2022-single"]["upgrade_capability"]) != "auto_join_and_promote" {
		t.Fatalf("expected auto_join_and_promote on ss2022-single, got %v", byTag["ss2022-single"]["upgrade_capability"])
	}
	if str(byTag["ss-legacy-single"]["upgrade_capability"]) != "needs_multiuser_config" {
		t.Fatalf("expected needs_multiuser_config on ss-legacy-single, got %v", byTag["ss-legacy-single"]["upgrade_capability"])
	}

	// 2. Create an existing panel user (with no direct inbound grant yet) to test attach_user.
	existingOp := c.CreateUser("admin", "v22-pre-existing-user01", CreateUser{
		DisplayName: "老用户Bob",
		GroupIDs:    []string{"grp_hk"},
	}, nil)
	for w.Step() {
	}
	w.Reconcile()
	var existingUID string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		existingUID = str(d.Value("SELECT user_id FROM operations WHERE id=?", existingOp["operation_id"]))
	})

	// 3. Upgrade local entries into panel user-level accounts (1 create_user + 1 attach_user).
	upRec := callAPI("POST", "/api/v1/nodes/"+nodeID+"/inbounds/"+managedInbID+"/upgrade-users", M{
		"items": []M{
			{
				"local_name":        "legacy_alice",
				"action":            "create_user",
				"display_name":      "Alice (升级用户)",
				"quota_limit_bytes": "107374182400",
				"quota_reset_day":   1,
			},
			{
				"local_name":     "未命名 #1",
				"action":         "attach_user",
				"target_user_id": existingUID,
			},
		},
		"reason": "将旧本地密码升级为面板用户级托管",
	}, "v22-upgrade-inbound-0001")
	upObj := validateOpenAPI("/api/v1/nodes/{id}/inbounds/{inboundId}/upgrade-users", "post", upRec)
	createdUsers := array(upObj["created_users"])
	attachedUsers := array(upObj["attached_users"])
	if len(createdUsers) != 1 || len(attachedUsers) != 1 {
		t.Fatalf("expected 1 created + 1 attached user, got %#v", upObj)
	}
	newUID := str(mapping(createdUsers[0])["id"])
	if newUID == "" {
		t.Fatalf("expected non-empty new user id")
	}

	// Run worker -> new user gets active credentials + published subscription!
	for w.Step() {
	}
	w.Reconcile()
	var subState, userStatus string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		userStatus = str(d.Value("SELECT status FROM users WHERE id=?", newUID))
		subState = str(d.Value("SELECT state FROM subscriptions WHERE user_id=?", newUID))
	})
	if userStatus != "active" || subState != "published" {
		t.Fatalf("expected upgraded user active+published, got status=%s sub=%s", userStatus, subState)
	}
}

func TestV22DynamicAgentAllowlist(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	agentHandler := AgentAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, adminHandler)

	// Initial GET settings.
	initial := validateOpenAPI("/api/v1/settings/agent-access", "get", callAPI("GET", "/api/v1/settings/agent-access", nil, ""))
	if boolean(initial["auto_allow_registered_nodes"]) {
		t.Fatalf("expected auto_allow_registered_nodes default false")
	}

	// Reject 0.0.0.0/0 and ::/0.
	badRec := callAPI("POST", "/api/v1/settings/agent-access", M{
		"auto_allow_registered_nodes": false,
		"extra_cidrs":                 []string{"0.0.0.0/0"},
	}, "v22-allowlist-bad-00001")
	if badRec.Code != 422 {
		t.Fatalf("expected 422 for 0.0.0.0/0, got %d: %s", badRec.Code, badRec.Body.String())
	}

	// Find registered node management IP.
	var nodeIP string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		nodeIP = str(d.Value("SELECT management_address FROM nodes WHERE enabled=1 ORDER BY id LIMIT 1"))
	})
	if nodeIP == "" {
		t.Fatalf("expected a registered test node with management_address")
	}

	// Before enabling dynamic allowlist, AgentAPI rejects both nodeIP and extra CIDR peer.
	probePeer := func(ip string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/poll?wait=0", nil)
		req.RemoteAddr = ip + ":54321"
		req.Header.Set("Authorization", "Bearer invalid-token")
		rec := httptest.NewRecorder()
		agentHandler.ServeHTTP(rec, req)
		return rec.Code
	}
	if code := probePeer("198.51.100.42"); code != 403 {
		t.Fatalf("expected 403 for unknown peer before allowlist update, got %d", code)
	}

	// Enable auto_allow_registered_nodes + extra CIDR 198.51.100.0/24.
	saved := validateOpenAPI("/api/v1/settings/agent-access", "post", callAPI("POST", "/api/v1/settings/agent-access", M{
		"auto_allow_registered_nodes": true,
		"extra_cidrs":                 []string{"198.51.100.0/24"},
	}, "v22-allowlist-save-0001"))
	if !boolean(saved["auto_allow_registered_nodes"]) || len(array(saved["extra_cidrs"])) != 1 {
		t.Fatalf("unexpected saved agent-access: %#v", saved)
	}

	// Now both registered nodeIP and 198.51.100.42 pass peer check (401 invalid token instead of 403 AGENT_ORIGIN_REJECTED)!
	if code := probePeer("198.51.100.42"); code != 401 {
		t.Fatalf("expected peer check pass (401 bad token) for 198.51.100.42, got %d", code)
	}
	if code := probePeer(nodeIP); code != 401 {
		t.Fatalf("expected peer check pass (401 bad token) for registered node IP %s, got %d", nodeIP, code)
	}
}

func TestV22BackupDownloadDeleteAndProtection(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.BackupDir = t.TempDir()
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// Create 2 backups and verify the second one.
	b1Dir := controllerBackup(c.Settings, c.Settings.BackupDir, 10)
	time.Sleep(15 * time.Millisecond)
	b2Dir := controllerBackup(c.Settings, c.Settings.BackupDir, 10)
	b1Name := filepath.Base(b1Dir)
	b2Name := filepath.Base(b2Dir)

	validateOpenAPI("/api/v1/system/backup/verify", "post", callAPI("POST", "/api/v1/system/backup/verify", M{
		"snapshot": b2Name,
	}, "v22-verify-b2-00000001"))

	// 1. Download b2 as .tar.gz and verify all 3 files exist inside archive.
	dlRec := callAPI("GET", "/api/v1/system/backup/"+b2Name+"/download", nil, "")
	if dlRec.Code != 200 {
		t.Fatalf("backup download failed: %d %s", dlRec.Code, dlRec.Body.String())
	}
	if !strings.Contains(dlRec.Header().Get("Content-Type"), "application/gzip") {
		t.Fatalf("expected application/gzip content-type, got %q", dlRec.Header().Get("Content-Type"))
	}
	gz, err := gzip.NewReader(bytes.NewReader(dlRec.Body.Bytes()))
	if err != nil {
		t.Fatalf("invalid gzip archive: %v", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	seen := map[string]bool{}
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("tar read error: %v", err)
		}
		seen[hdr.Name] = true
	}
	for _, want := range []string{b2Name + "/manifest.enc", b2Name + "/control.db", b2Name + "/traffic.db"} {
		if !seen[want] {
			t.Fatalf("archive missing %s (got %#v)", want, seen)
		}
	}

	// 2. Attempting to delete the active verified recovery point must return 409 BACKUP_PROTECTED.
	delProtected := callAPI("DELETE", "/api/v1/system/backup/"+b2Name, nil, "")
	if delProtected.Code != 409 || str(object(delProtected.Body.Bytes())["code"]) != "BACKUP_PROTECTED" {
		t.Fatalf("expected 409 BACKUP_PROTECTED for verified recovery point, got %d: %s", delProtected.Code, delProtected.Body.String())
	}

	// 3. Deleting the older unverified backup b1 succeeds and removes it from disk.
	delOK := validateOpenAPI("/api/v1/system/backup/{name}", "delete", callAPI("DELETE", "/api/v1/system/backup/"+b1Name, nil, ""))
	if !boolean(delOK["deleted"]) || str(delOK["name"]) != b1Name {
		t.Fatalf("unexpected delete backup response: %#v", delOK)
	}
	if exists(b1Dir) {
		t.Fatalf("expected deleted backup dir %s to be removed", b1Dir)
	}
}

func TestV22GlobalAuditOperationRetryAndUserPlans(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// 1. User Plans CRUD.
	planSaved := validateOpenAPI("/api/v1/user-plans", "post", callAPI("POST", "/api/v1/user-plans", M{
		"name":              "月付 200GB 标准",
		"description":       "测试套餐",
		"group_ids":         []string{"grp_hk"},
		"duration_days":     30,
		"quota_limit_bytes": "214748364800",
		"quota_reset_day":   1,
		"note_template":     "标准月付",
	}, "v22-plan-create-000001"))
	planID := str(planSaved["id"])
	if planID == "" || str(planSaved["name"]) != "月付 200GB 标准" {
		t.Fatalf("unexpected saved plan: %#v", planSaved)
	}
	plansListRec := callAPI("GET", "/api/v1/user-plans", nil, "")
	if plansListRec.Code != 200 {
		t.Fatalf("GET /api/v1/user-plans failed: %d %s", plansListRec.Code, plansListRec.Body.String())
	}
	var plans []M
	check(json.Unmarshal(plansListRec.Body.Bytes(), &plans))
	if len(plans) != 1 || str(plans[0]["id"]) != planID {
		t.Fatalf("expected 1 plan in list, got %#v", plans)
	}

	delPlan := validateOpenAPI("/api/v1/user-plans/{id}", "delete", callAPI("DELETE", "/api/v1/user-plans/"+planID, nil, ""))
	if !boolean(delPlan["deleted"]) {
		t.Fatalf("expected plan deleted=true, got %#v", delPlan)
	}

	// 2. Global Audit Log with search & pagination.
	auditPage := validateOpenAPI("/api/v1/audit", "get", callAPI("GET", "/api/v1/audit?q=plan&page=1&page_size=10", nil, ""))
	if integer(auditPage["total"]) < 2 {
		t.Fatalf("expected >= 2 audit rows matching 'plan', got %#v", auditPage)
	}

	// 3. Operation Retry: create user, force outbox backoff in future & target failed, then retry.
	created := c.CreateUser("admin", "v22-op-retry-user-0001", CreateUser{
		DisplayName: "重试测试用户",
		GroupIDs:    []string{"grp_hk"},
	}, nil)
	opID := str(created["operation_id"])
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE outbox SET next_attempt_at=?,state='queued' WHERE operation_id=?", timestamp()+3600, opID)
		d.Exec("UPDATE operation_targets SET state='failed',message='模拟失败' WHERE operation_id=?", opID)
		d.Exec("UPDATE operations SET state='failed' WHERE id=?", opID)
	})
	retryRes := validateOpenAPI("/api/v1/operations/{id}/retry", "post", callAPI("POST", "/api/v1/operations/"+opID+"/retry", M{}, "v22-op-retry-call-0001"))
	if integer(retryRes["retried_targets"]) < 1 || !boolean(retryRes["subscription_refreshed"]) {
		t.Fatalf("unexpected retry result: %#v", retryRes)
	}
	w := NewWorker(c, &fakeTransport{})
	if !w.Step() {
		t.Fatalf("expected retried operation task to be immediately claimable")
	}
	for w.Step() {
	}
	w.Reconcile()
	var opState string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		opState = str(d.Value("SELECT state FROM operations WHERE id=?", opID))
	})
	if opState != "completed" {
		t.Fatalf("expected retried operation to complete, got %q", opState)
	}
}

func TestV22SystemReleaseRadarAutoUpgradeAndUpdaterRollback(t *testing.T) {
	t.Parallel()
	pinnedCtrl := "ghcr.io/domoxiaojun/sbctl@sha256:" + strings.Repeat("1", 64)
	pinnedAgent := "ghcr.io/domoxiaojun/sing-box@sha256:" + strings.Repeat("2", 64)

	mockGitHub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, []M{
			{
				"tag_name":     "v9.9.9",
				"draft":        false,
				"prerelease":   false,
				"html_url":     "https://github.com/domoxiaojun/sbctl/releases/tag/v9.9.9",
				"published_at": "2026-12-28T00:00:00Z",
				"body":         "Release notes:\nController: " + pinnedCtrl + "\nAgent: " + pinnedAgent,
			},
		})
	}))
	defer mockGitHub.Close()

	secret := "test-updater-hmac-secret-at-least-24-chars"
	var receivedTarget atomic.Value
	updaterSrv := httptest.NewServer(NewUpdaterHandler(UpdaterDaemonConfig{
		Secret: secret,
	}, func(ctx context.Context, targetImage, targetVersion string) error {
		receivedTarget.Store(targetVersion + "|" + targetImage)
		return nil
	}))
	defer updaterSrv.Close()

	c := testControl(t)
	c.Settings.BackupDir = t.TempDir()
	c.Settings.ReleaseAPIURL = mockGitHub.URL
	c.Settings.UpdaterURL = updaterSrv.URL
	c.Settings.UpdaterSecret = secret
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	handler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, handler)

	// 1. Release radar detects 9.9.9 + pinned digests.
	rel := validateOpenAPI("/api/v1/system/releases", "get", callAPI("GET", "/api/v1/system/releases?refresh=1", nil, ""))
	if !boolean(rel["update_available"]) || str(rel["latest_version"]) != "9.9.9" || str(rel["controller_image"]) != pinnedCtrl || str(rel["agent_image"]) != pinnedAgent || !boolean(rel["updater_configured"]) {
		t.Fatalf("unexpected release status: %#v", rel)
	}

	// 2. Save auto-upgrade policy.
	pol := validateOpenAPI("/api/v1/system/upgrade/policy", "post", callAPI("POST", "/api/v1/system/upgrade/policy", M{
		"enabled":              true,
		"check_interval_hours": 12,
		"auto_verify_backup":   true,
	}, "v22-upgrade-policy-0001"))
	if !boolean(pol["enabled"]) || integer(pol["check_interval_hours"]) != 12 {
		t.Fatalf("unexpected upgrade policy: %#v", pol)
	}

	// 3. Trigger one-click upgrade -> creates & verifies pre-upgrade backup + calls updater with valid HMAC.
	upRes := validateOpenAPI("/api/v1/system/upgrade", "post", callAPI("POST", "/api/v1/system/upgrade", M{}, "v22-trigger-upgrade-001"))
	if !boolean(upRes["accepted"]) || !boolean(upRes["verified"]) || str(upRes["target_image"]) != pinnedCtrl || str(upRes["backup_snapshot"]) == "" {
		t.Fatalf("unexpected trigger upgrade result: %#v", upRes)
	}
	deadline := time.Now().Add(2 * time.Second)
	for receivedTarget.Load() == nil && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if got := receivedTarget.Load(); got != "9.9.9|"+pinnedCtrl {
		t.Fatalf("updater did not receive expected target: got %v", got)
	}

	// 4. Direct security tests on UpdaterHandler: bad HMAC, stale timestamp, unpinned image, and .env rollback!
	body := canonical(M{"target_image": pinnedCtrl, "target_version": "v9.9.9", "backup_snapshot": "sbctl-20261228T000000Z-1", "requested_by": "admin"})
	tsNow := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	reqBadSig, _ := http.NewRequest(http.MethodPost, updaterSrv.URL+"/upgrade?sync=1", bytes.NewReader(body))
	reqBadSig.Header.Set("X-Sbctl-Updater-Timestamp", tsNow)
	reqBadSig.Header.Set("X-Sbctl-Updater-Signature", "deadbeef")
	respBadSig, err := http.DefaultClient.Do(reqBadSig)
	check(err)
	respBadSig.Body.Close()
	if respBadSig.StatusCode != 403 {
		t.Fatalf("expected 403 for bad HMAC signature, got %d", respBadSig.StatusCode)
	}

	tsOld := strconv.FormatInt(time.Now().UTC().Unix()-600, 10)
	reqStale, _ := http.NewRequest(http.MethodPost, updaterSrv.URL+"/upgrade?sync=1", bytes.NewReader(body))
	reqStale.Header.Set("X-Sbctl-Updater-Timestamp", tsOld)
	reqStale.Header.Set("X-Sbctl-Updater-Signature", signUpdaterPayload(secret, tsOld, body))
	respStale, err := http.DefaultClient.Do(reqStale)
	check(err)
	respStale.Body.Close()
	if respStale.StatusCode != 401 {
		t.Fatalf("expected 401 for stale timestamp, got %d", respStale.StatusCode)
	}

	unpinnedBody := canonical(M{"target_image": "evil.registry/sbctl:latest", "target_version": "v9.9.9"})
	reqUnpinned, _ := http.NewRequest(http.MethodPost, updaterSrv.URL+"/upgrade?sync=1", bytes.NewReader(unpinnedBody))
	reqUnpinned.Header.Set("X-Sbctl-Updater-Timestamp", tsNow)
	reqUnpinned.Header.Set("X-Sbctl-Updater-Signature", signUpdaterPayload(secret, tsNow, unpinnedBody))
	respUnpinned, err := http.DefaultClient.Do(reqUnpinned)
	check(err)
	respUnpinned.Body.Close()
	if respUnpinned.StatusCode != 422 {
		t.Fatalf("expected 422 for unpinned image, got %d", respUnpinned.StatusCode)
	}

	// Verify updateEnvFileImage & rollback when execUpgrade fails.
	updatedEnv := updateEnvFileImage("FOO=bar\nSBCTL_IMAGE=ghcr.io/domoxiaojun/sbctl@sha256:old\nBAZ=1\n", pinnedCtrl)
	if !strings.Contains(updatedEnv, "SBCTL_IMAGE="+pinnedCtrl) || !strings.Contains(updatedEnv, "FOO=bar") || !strings.Contains(updatedEnv, "BAZ=1") {
		t.Fatalf("updateEnvFileImage broke unrelated keys: %q", updatedEnv)
	}
	envPath := filepath.Join(t.TempDir(), ".env")
	origEnv := "SBCTL_IMAGE=ghcr.io/domoxiaojun/sbctl@sha256:" + strings.Repeat("0", 64) + "\n"
	check(os.WriteFile(envPath, []byte(origEnv), 0600))
	failUpdater := NewUpdaterHandler(UpdaterDaemonConfig{Secret: secret, EnvFile: envPath}, func(ctx context.Context, targetImage, targetVersion string) error {
		return errors.New("simulated compose failure")
	})
	recFail := httptest.NewRecorder()
	reqFail := httptest.NewRequest(http.MethodPost, "/upgrade?sync=1", bytes.NewReader(body))
	reqFail.Header.Set("X-Sbctl-Updater-Timestamp", tsNow)
	reqFail.Header.Set("X-Sbctl-Updater-Signature", signUpdaterPayload(secret, tsNow, body))
	failUpdater.ServeHTTP(recFail, reqFail)
	if recFail.Code != 500 {
		t.Fatalf("expected 500 on simulated upgrade failure, got %d", recFail.Code)
	}
	if string(read(envPath)) != origEnv {
		t.Fatalf("expected .env unchanged after failed upgrade")
	}
}

func TestV22PortalQRCodeSVGAndSpecCompliance(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	w := NewWorker(c, &fakeTransport{})

	created := c.CreateUser("admin", "v22-qr-portal-user-0001", CreateUser{
		DisplayName: "扫码用户",
		GroupIDs:    []string{"grp_hk"},
	}, nil)
	for w.Step() {
	}
	w.Reconcile()
	var tok string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		uid := str(d.Value("SELECT user_id FROM operations WHERE id=?", created["operation_id"]))
		tok = str(c.Vault.Decrypt(str(d.Value("SELECT token_ciphertext FROM subscriptions WHERE user_id=?", uid))))
	})

	pub := PublicAPIWithOptions(c.Public, nil)

	// 1. Portal HTML includes QR toggle and img-src 'self' CSP.
	portalReq := httptest.NewRequest(http.MethodGet, "https://sub.example.test/s/"+tok+"/portal", nil)
	portalRec := httptest.NewRecorder()
	pub.ServeHTTP(portalRec, portalReq)
	if portalRec.Code != 200 {
		t.Fatalf("portal failed: %d %s", portalRec.Code, portalRec.Body.String())
	}
	if !strings.Contains(portalRec.Body.String(), "/qr.svg?") {
		t.Fatalf("expected portal HTML to reference /qr.svg")
	}
	if !strings.Contains(portalRec.Header().Get("Content-Security-Policy"), "img-src 'self' data:") {
		t.Fatalf("expected portal CSP to allow img-src 'self' data:, got %q", portalRec.Header().Get("Content-Security-Policy"))
	}

	// 2. GET /s/{token}/qr.svg returns crisp SVG with quiet zone.
	qrReq := httptest.NewRequest(http.MethodGet, "https://sub.example.test/s/"+tok+"/qr.svg?format=clash.yaml&region=hk", nil)
	qrRec := httptest.NewRecorder()
	pub.ServeHTTP(qrRec, qrReq)
	if qrRec.Code != 200 || !strings.Contains(qrRec.Header().Get("Content-Type"), "image/svg+xml") {
		t.Fatalf("qr.svg failed: %d ct=%q body=%s", qrRec.Code, qrRec.Header().Get("Content-Type"), qrRec.Body.String())
	}
	if !strings.Contains(qrRec.Body.String(), "<svg ") || !strings.Contains(qrRec.Body.String(), "<path d=") {
		t.Fatalf("invalid QR SVG output: %s", qrRec.Body.String())
	}

	// 3. Crawler blocked & invalid format rejected.
	botReq := httptest.NewRequest(http.MethodGet, "https://sub.example.test/s/"+tok+"/qr.svg", nil)
	botReq.Header.Set("User-Agent", "TelegramBot (like TwitterBot)")
	botRec := httptest.NewRecorder()
	pub.ServeHTTP(botRec, botReq)
	if botRec.Code != 403 {
		t.Fatalf("expected 403 for crawler on qr.svg, got %d", botRec.Code)
	}

	badFmtReq := httptest.NewRequest(http.MethodGet, "https://sub.example.test/s/"+tok+"/qr.svg?format=evil.sh", nil)
	badFmtRec := httptest.NewRecorder()
	pub.ServeHTTP(badFmtRec, badFmtReq)
	if badFmtRec.Code != 422 {
		t.Fatalf("expected 422 for invalid qr format, got %d", badFmtRec.Code)
	}

	// 4. Verify QR matrices bit-for-bit against Nayuki ISO/IEC 18004 reference (qrcode.react ECC-L)
	// across Version 1 (21x21), Version 5 (37x37), Version 9 (53x53, multi-block + version info),
	// and Version 11 (61x61, 16-bit byte length + 4 RS blocks).
	golden := []struct {
		text   string
		size   int
		sha256 string
	}{
		{"https://a.co/x", 21, "c99f88a3363d8c05d1ace140f2a5bcfbac0e5a1f21478faf41765a6c31536100"},
		{"https://sub.example.com/s/1234567890abcdef1234567890abcdef1234567890abcdef/clash.yaml", 37, "019b94bc1c50c6527dffd062553cf6c71c070c7b54a46b8c80835e0a2aa08702"},
		{"https://sub.example.com/s/" + strings.Repeat("a", 120) + "/sing-box-profile.json?region=hk&protocol=anytls", 53, "cd37cd660c814fb6e4c583ecf568242f3b229335048df92e92eb0e202ce4fe23"},
		{"https://sub.example.com/s/" + strings.Repeat("b", 220) + "/clash.yaml?region=jp&stack=dual", 61, "d9550f62c485e2ee1b8948690b5f1eefbe60049fdd1e452f41f527e17e638ded"},
	}
	for _, g := range golden {
		m := qrEncodeMatrix(g.text)
		if len(m) != g.size {
			t.Fatalf("QR matrix size mismatch for len=%d: got %d want %d", len(g.text), len(m), g.size)
		}
		var rows []string
		for _, row := range m {
			var b strings.Builder
			for _, bit := range row {
				if bit {
					b.WriteByte('1')
				} else {
					b.WriteByte('0')
				}
			}
			rows = append(rows, b.String())
		}
		gotHash := hash([]byte(strings.Join(rows, "\n")))
		if gotHash != g.sha256 {
			t.Fatalf("QR bit-matrix mismatch for len=%d (size=%d): got %s want %s", len(g.text), g.size, gotHash, g.sha256)
		}
	}
}
