package sbctl

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"sbctl/contracts"
)

func TestReviewBootstrapInstallScriptAllowsEmptyManagementAddress(t *testing.T) {
	t.Parallel()
	raw, err := os.ReadFile(filepath.Join("bootstrap", "install.sh"))
	if err != nil {
		t.Fatalf("read install.sh: %v", err)
	}
	content := string(raw)
	if strings.Contains(content, "${management_address:?}") {
		t.Fatalf("install.sh must not require non-empty management_address")
	}
	// Verify syntax via bash -n and test the parameter guard with empty management_address when a working bash is installed.
	if exec.Command("bash", "-c", "true").Run() == nil {
		cmd := exec.Command("bash", "-n", filepath.Join("bootstrap", "install.sh"))
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("bash -n install.sh failed: %v\n%s", err, out)
		}
		probe := exec.Command("bash", "-ceu", `management_address=""; : "${management_address+x}"; printf ok`)
		out, err := probe.CombinedOutput()
		if err != nil || string(out) != "ok" {
			t.Fatalf("empty management_address guard failed: %v (%q)", err, out)
		}
	}
}

func TestReviewSanitizeExternalErrorAndSubscriptionMetrics(t *testing.T) {
	t.Parallel()
	err := errors.New(`Post "https://api.telegram.org/bot123456789:AAH_SECRET_TOKEN_XYZ/sendMessage": dial tcp https://alice:s3cr3t@dav.example.com/path failed`)
	sanitized := sanitizeExternalError(err)
	if strings.Contains(sanitized, "AAH_SECRET_TOKEN_XYZ") || strings.Contains(sanitized, "s3cr3t") {
		t.Fatalf("expected credentials to be redacted, got %q", sanitized)
	}
	if !strings.Contains(sanitized, "/bot[redacted]/") || !strings.Contains(sanitized, "://[redacted]@") {
		t.Fatalf("expected redaction placeholders, got %q", sanitized)
	}

	c := testControl(t)
	if err := os.MkdirAll(c.Public.EffectiveAccessDir(), 0700); err != nil {
		t.Fatalf("mkdir accessDir: %v", err)
	}
	metricsPayload, _ := json.Marshal(subscriptionMetrics{
		At: time.Now().Unix(),
		Requests: map[string]uint64{
			"portal\x00delivered": 3,
		},
	})
	if err := os.WriteFile(filepath.Join(c.Public.EffectiveAccessDir(), ".metrics.json"), metricsPayload, 0600); err != nil {
		t.Fatalf("write .metrics.json: %v", err)
	}
	sm, ok := readSubscriptionMetrics(c.Public)
	if !ok {
		t.Fatalf("expected subscription metrics readable with portal format")
	}
	if sm.Requests["portal\x00delivered"] != 3 {
		t.Fatalf("expected portal metric count 3, got %#v", sm.Requests)
	}

	prom := renderPrometheus(c)
	if strings.Contains(prom, `\\"`) {
		t.Fatalf("renderPrometheus must not double-escape quotes: %s", prom)
	}
}

func TestReviewDecodeLimitedRejectsCaseInsensitiveDuplicateKeys(t *testing.T) {
	t.Parallel()
	type payload struct {
		Name string `json:"name"`
	}
	var out payload
	expectFault(t, "INVALID_JSON", func() {
		decodeLimited([]byte(`{"name":"a","NAME":"b"}`), &out, 4096)
	})
	var okOut payload
	decodeLimited([]byte(`{"name":"ok"}`), &okOut, 4096)
	if okOut.Name != "ok" {
		t.Fatalf("unexpected decoded value: %+v", okOut)
	}
}

func TestReviewAnyTLSNoH3ALPNAndIPNotSNI(t *testing.T) {
	t.Parallel()
	ep := Endpoint{
		Protocol: "anytls",
		Tag:      "anytls-in",
		Server:   "198.51.100.25",
		Port:     8443,
	}
	populateEndpointFromInbound(&ep, M{
		"type":        "anytls",
		"tag":         "anytls-in",
		"listen":      "::",
		"listen_port": 8443,
		"tls":         M{"enabled": true},
	}, false)
	for _, a := range ep.ALPN {
		if a == "h3" {
			t.Fatalf("anytls must not default ALPN to h3, got %v", ep.ALPN)
		}
	}
	if ep.SNI == "198.51.100.25" {
		t.Fatalf("IP literal server must not fall back to TLS SNI, got %q", ep.SNI)
	}
}

func TestReviewProtocolTemplateAcceptsDigitUUIDIdempotencyKey(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	digitUUID := "01234567-89ab-4cde-8f01-23456789abcd"
	res := c.SaveProtocolTemplate("adm_test", digitUUID, SaveProtocolTemplateInput{
		Name:        "自定义测试入站",
		Category:    "inbound",
		Protocol:    "anytls",
		Description: "digit-uuid test",
		Config: M{
			"type":        "anytls",
			"tag":         "anytls-tpl",
			"listen":      "::",
			"listen_port": 8443,
		},
	})
	item1, ok := res["item"].(ProtocolTemplate)
	if !ok || item1.ID == "" {
		t.Fatalf("expected saved protocol template item.id, got %#v", res)
	}
	// Idempotent replay with the same digit-leading UUID key must return identical template id.
	res2 := c.SaveProtocolTemplate("adm_test", digitUUID, SaveProtocolTemplateInput{
		Name:        "自定义测试入站",
		Category:    "inbound",
		Protocol:    "anytls",
		Description: "digit-uuid test",
		Config: M{
			"type":        "anytls",
			"tag":         "anytls-tpl",
			"listen":      "::",
			"listen_port": 8443,
		},
	})
	var id2 string
	switch it := res2["item"].(type) {
	case ProtocolTemplate:
		id2 = it.ID
	default:
		id2 = str(mapping(it)["id"])
	}
	if id2 != item1.ID {
		t.Fatalf("expected idempotent replay %q, got %#v", item1.ID, res2)
	}
}

func TestReviewRoutingRevisionSetCountTagAndDeferredSync(t *testing.T) {
	t.Parallel()
	rev := RoutingTemplateRevision{
		RevisionID: "rev_1",
		TemplateID: "tpl_1",
		SavedAt:    now(),
		SavedBy:    "adm_test",
		RuleCount:  2,
		SetCount:   1,
	}
	raw, err := json.Marshal(rev)
	if err != nil {
		t.Fatalf("marshal revision: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal revision: %v", err)
	}
	if _, ok := m["set_count"]; !ok {
		t.Fatalf("expected set_count key in JSON, got %s", raw)
	}
	if _, bad := m["rule_set_count"]; bad {
		t.Fatalf("unexpected legacy rule_set_count key in JSON: %s", raw)
	}

	c := testControl(t)
	c.SaveRoutingTemplate(RoutingTemplate{
		ID:          "tpl-sync-check",
		Name:        "Sync Check",
		Description: "test",
		Rules: []RoutingTemplateRule{
			{ID: "r1", Name: "Block test", Enabled: true, MatchType: "domain", Values: []string{"ads.example.test"}, Action: "reject"},
		},
	}, "adm_test")
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		snapCfg := M{
			"log":   M{"level": "info"},
			"dns":   M{},
			"ntp":   M{},
			"route": M{"final": "direct", "rules": []any{}},
		}
		d.Exec("INSERT OR REPLACE INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,checked_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?)",
			"node_hk", 1, "hash_hk_1", "ep1", c.Vault.Encrypt(snapCfg), c.Vault.Encrypt(M{}), "ok", now(), now())
		d.Exec("INSERT OR REPLACE INTO agents(node_id,token_hash,public_key,version,last_seen,state) VALUES (?,?,?,?,?,'online')",
			"node_hk", hash([]byte("tok_hk_sync")), "pk_hk", "1.14.4-sbctl.10", now())
	})
	c.UpdateNodeRoutingBinding("node_hk", NodeRoutingBindingInput{TemplateIDs: []string{"tpl-sync-check"}}, "adm_test")
	synced := c.SyncRoutingTemplates(RoutingSyncInput{NodeIDs: []string{"node_hk"}}, "adm_test")
	jobs, _ := synced["sync_results"].([]M)
	if len(jobs) != 1 || str(jobs[0]["status"]) != "queued" || str(jobs[0]["job_id"]) == "" {
		t.Fatalf("expected queued job with non-empty job_id, got %#v", synced["sync_results"])
	}
	// Before the node executes config_change, binding must NOT be prematurely marked synced.
	overview := c.RoutingTemplatesOverview()
	nodeRows, _ := overview["node_bindings"].([]M)
	for _, nr := range nodeRows {
		if str(nr["node_id"]) == "node_hk" && str(nr["sync_state"]) == "synced" {
			t.Fatalf("node_hk must not be marked synced before config_change completes: %#v", nr)
		}
	}
}

func TestReviewRestoreDisablesExternalTriggers(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		putMeta(d, alertWebhookMetaKey, "enc:"+c.Vault.Encrypt(M{"enabled": true, "url": "https://example.com/hook", "format": "generic"}))
		prefsRaw, _ := json.Marshal(M{"telegram_bot_enabled": true, "events": M{"digest": true}})
		putMeta(d, notifyPrefsMetaKey, string(prefsRaw))
		putMeta(d, remoteBackupConfigMetaKey, "enc:"+c.Vault.Encrypt(M{"enabled": true, "auto_push": true, "provider": "webdav"}))
		putMeta(d, backupPolicyMetaKey, `{"interval_hours":24,"keep_count":7}`)
	})
	backupDir := filepath.Join(t.TempDir(), "backups")
	snapDir := controllerBackup(c.Settings, backupDir, 5)

	rtDir := filepath.Join(t.TempDir(), "restored")
	manifest, _ := readBackupManifest(snapDir, c.Vault)
	target := restoreControllerFromManifest(snapDir, rtDir, c.Settings.KeyFile, c.Vault, manifest)
	t.Cleanup(func() {
		invalidatePooledDB(target.ControlDB)
		invalidatePooledDB(target.TrafficDB)
	})

	transaction(target.ControlDB, false, func(d *DB) {
		rawHook := str(d.Value("SELECT value FROM meta WHERE key=?", alertWebhookMetaKey))
		if rawHook != "" {
			var hook map[string]any
			if strings.HasPrefix(rawHook, "enc:") {
				hook = mapping(c.Vault.Decrypt(strings.TrimPrefix(rawHook, "enc:")))
			} else {
				_ = json.Unmarshal([]byte(rawHook), &hook)
			}
			if boolean(hook["enabled"]) {
				t.Fatalf("restored DB must have alert-webhook disabled, got %#v", hook)
			}
		}
		rawPrefs := str(d.Value("SELECT value FROM meta WHERE key=?", notifyPrefsMetaKey))
		if rawPrefs != "" {
			var prefs map[string]any
			_ = json.Unmarshal([]byte(rawPrefs), &prefs)
			if boolean(prefs["telegram_bot_enabled"]) {
				t.Fatalf("restored DB must have telegram_bot_enabled=false, got %#v", prefs)
			}
		}
		rawPolicy := str(d.Value("SELECT value FROM meta WHERE key=?", backupPolicyMetaKey))
		if rawPolicy != "" {
			var pol map[string]any
			_ = json.Unmarshal([]byte(rawPolicy), &pol)
			if integer(pol["interval_hours"]) != 0 {
				t.Fatalf("restored DB must have backup auto interval=0, got %#v", pol)
			}
		}
	})
}

func TestReviewTelegramBotCommandsAndGroupWriteGuard(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	c.Settings.BackupDir = filepath.Join(t.TempDir(), "backups")

	// /backup must succeed without requiring non-existent method or panicking.
	backupReply := c.handleTelegramBotCommand("/backup", "")
	if !strings.Contains(backupReply, "主控双库加密快照已创建") {
		t.Fatalf("unexpected /backup reply: %s", backupReply)
	}
	// /users must read total/items cleanly.
	usersReply := c.handleTelegramBotCommand("/users", "")
	if !strings.Contains(usersReply, "用户概览") {
		t.Fatalf("unexpected /users reply: %s", usersReply)
	}
	// cb:status callback must succeed.
	toast, cbReply := c.handleTelegramBotCallback("cb:status")
	if toast == "" || cbReply.HTML == "" {
		t.Fatalf("expected non-empty status callback reply, got toast=%q reply=%+v", toast, cbReply)
	}
	// Group chat write guard helper must classify mutating commands & callbacks.
	if !isTelegramWriteCommand("/backup") || !isTelegramWriteCommand("/disable") || isTelegramWriteCommand("/status") {
		t.Fatalf("unexpected isTelegramWriteCommand classification")
	}
	if !isTelegramWriteCallback("cb:u_reset:usr_1") || !isTelegramWriteCallback("cb:backup") || isTelegramWriteCallback("cb:status") {
		t.Fatalf("unexpected isTelegramWriteCallback classification")
	}
}

func TestReviewUpdaterDaemonReplayProtectionAndStatus(t *testing.T) {
	t.Parallel()
	secret := "test-updater-secret-1234567890"
	called := 0
	h := NewUpdaterHandler(UpdaterDaemonConfig{Secret: secret}, func(ctx context.Context, targetImage, targetVersion string) error {
		called++
		return nil
	})
	srv := httptest.NewServer(h)
	defer srv.Close()

	// GET /status works when idle
	resp, err := http.Get(srv.URL + "/status")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("GET /status failed: err=%v resp=%v", err, resp)
	}
	_ = resp.Body.Close()

	body := []byte(`{"target_image":"ghcr.io/domoxiaojun/sbctl@sha256:` + strings.Repeat("a", 64) + `","target_version":"0.29.0","backup_snapshot":"snap1","requested_by":"adm_1"}`)
	ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
	sig := signUpdaterPayload(secret, ts, body)

	send := func() *http.Response {
		req, _ := http.NewRequest("POST", srv.URL+"/upgrade?sync=1", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Sbctl-Updater-Timestamp", ts)
		req.Header.Set("X-Sbctl-Updater-Signature", sig)
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("POST /upgrade failed: %v", err)
		}
		return r
	}
	r1 := send()
	_ = r1.Body.Close()
	if r1.StatusCode != 200 {
		t.Fatalf("expected first sync upgrade 200, got %d", r1.StatusCode)
	}
	// Replaying the exact same timestamp + signature must be rejected with 409 REPLAY_REJECTED.
	r2 := send()
	_ = r2.Body.Close()
	if r2.StatusCode != 409 {
		t.Fatalf("expected replay 409, got %d", r2.StatusCode)
	}
	if called != 1 {
		t.Fatalf("expected execUpgrade called once, got %d", called)
	}
}

func TestReviewOpenAPIIdempotencyKeyParity(t *testing.T) {
	t.Parallel()
	routeFiles, err := filepath.Glob("api*.go")
	if err != nil {
		t.Fatalf("glob api*.go: %v", err)
	}
	var apiSources strings.Builder
	for _, name := range routeFiles {
		if strings.HasSuffix(name, "_test.go") {
			continue
		}
		raw, readErr := os.ReadFile(name)
		if readErr != nil {
			t.Fatalf("read %s: %v", name, readErr)
		}
		apiSources.Write(raw)
		apiSources.WriteByte('\n')
	}
	var spec struct {
		Paths map[string]map[string]struct {
			Parameters []struct {
				Name string `json:"name"`
				In   string `json:"in"`
			} `json:"parameters"`
		} `json:"paths"`
	}
	if err := json.Unmarshal(contracts.OpenAPI, &spec); err != nil {
		t.Fatalf("unmarshal contracts.OpenAPI: %v", err)
	}
	// Build normalized path lookup so {user_id} vs {id} param names match cleanly.
	normPath := func(p string) string {
		return regexp.MustCompile(`\{[^}]+\}`).ReplaceAllString(p, "{}")
	}
	specLookup := map[string]bool{}
	for path, methods := range spec.Paths {
		for method, op := range methods {
			hasIdem := false
			for _, p := range op.Parameters {
				if strings.EqualFold(p.Name, "Idempotency-Key") && p.In == "header" {
					hasIdem = true
					break
				}
			}
			specLookup[strings.ToUpper(method)+" "+normPath(path)] = hasIdem
		}
	}

	routeRE := regexp.MustCompile(`"((?:POST|PUT|PATCH|DELETE)\s+/api/v1/[^"]+)"`)
	curRoute := ""
	checked := 0
	for _, line := range strings.Split(apiSources.String(), "\n") {
		if m := routeRE.FindStringSubmatch(line); len(m) == 2 {
			curRoute = m[1]
		}
		if curRoute != "" && strings.Contains(line, `"Idempotency-Key"`) {
			parts := strings.SplitN(curRoute, " ", 2)
			key := parts[0] + " " + normPath(parts[1])
			hasIdem, exists := specLookup[key]
			if !exists {
				t.Errorf("route %q reads Idempotency-Key but is missing from contracts/openapi.json", curRoute)
			} else if !hasIdem {
				t.Errorf("route %q reads Idempotency-Key but contracts/openapi.json lacks Idempotency-Key header parameter", curRoute)
			}
			checked++
			curRoute = ""
		}
	}
	if checked < 40 {
		t.Fatalf("expected to verify at least 40 idempotent routes, only checked %d", checked)
	}
}
