package sbctl

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"sbctl/contracts"

	"github.com/santhosh-tekuri/jsonschema/v6"
)

func TestProdReadyBatchAckAlertsAndBatchUserMetadataOpenAPI(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")

	c.CreateUser("admin", "batch-user1-000001", CreateUser{DisplayName: "批用户1", GroupIDs: []string{"grp_hk"}}, nil)
	c.CreateUser("admin", "batch-user2-000001", CreateUser{DisplayName: "批用户2", GroupIDs: []string{"grp_hk"}}, nil)
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}
	users := (Views{c.Settings}).Users()
	u1, u2 := str(users[0]["id"]), str(users[1]["id"])

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM alerts")
		ts := now()
		d.Exec("INSERT INTO alerts(id,dedupe_key,title,description,severity,state,node_id,created_at) VALUES ('alert_batch_1','batch-k1','告警1','详情1','high','open',NULL,?)", ts)
		d.Exec("INSERT INTO alerts(id,dedupe_key,title,description,severity,state,node_id,created_at) VALUES ('alert_batch_2','batch-k2','告警2','详情2','medium','open',NULL,?)", ts)
		d.Exec("INSERT INTO alerts(id,dedupe_key,title,description,severity,state,node_id,created_at) VALUES ('alert_batch_3','batch-k3','告警3','详情3','low','open',NULL,?)", ts)
	})

	handler := API(c)
	ck, csrf, _ := loginSessionHTTP(t, handler, "admin", "only-a-test-password", "")

	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", object(contracts.OpenAPI)))
	validate := func(openapiPath, method string, expectedStatus int, rec *httptest.ResponseRecorder) M {
		t.Helper()
		if rec.Code != expectedStatus {
			t.Fatalf("%s %s returned %d (expected %d): %s", method, openapiPath, rec.Code, expectedStatus, rec.Body.String())
		}
		ptr := fmt.Sprintf("https://schema.sbctl.test/openapi.json#/paths/%s/%s/responses/%d/content/application~1json/schema",
			strings.ReplaceAll(openapiPath, "/", "~1"), method, expectedStatus)
		s, err := compiler.Compile(ptr)
		check(err)
		var v any
		check(json.Unmarshal(rec.Body.Bytes(), &v))
		if err := s.Validate(v); err != nil {
			t.Fatalf("OpenAPI schema mismatch for %s %s: %v\nbody=%s", method, openapiPath, err, rec.Body.String())
		}
		return object(rec.Body.Bytes())
	}

	// 1. 批量按 alert_ids 确认及幂等重放
	ackBody := M{"alert_ids": []string{"alert_batch_1", "alert_batch_2"}, "reason": "批量处理"}
	ackRes1 := validate("/api/v1/alerts/ack-batch", "post", 200,
		httpCall(handler, "POST", "/api/v1/alerts/ack-batch", ackBody, "", "", "https://admin.test", csrf, "batch-ack-req-0001", ck))
	if integer(ackRes1["acknowledged"]) != 2 {
		t.Fatalf("expected 2 acknowledged, got %#v", ackRes1)
	}
	ackReplay := validate("/api/v1/alerts/ack-batch", "post", 200,
		httpCall(handler, "POST", "/api/v1/alerts/ack-batch", ackBody, "", "", "https://admin.test", csrf, "batch-ack-req-0001", ck))
	if integer(ackReplay["acknowledged"]) != 2 {
		t.Fatalf("expected replayed 2 acknowledged, got %#v", ackReplay)
	}

	// 2. 一键 ack_all 确认其余 open 告警
	ackAllRes := validate("/api/v1/alerts/ack-batch", "post", 200,
		httpCall(handler, "POST", "/api/v1/alerts/ack-batch", M{"ack_all": true, "reason": "全部确认"}, "", "", "https://admin.test", csrf, "batch-ack-all-0001", ck))
	if integer(ackAllRes["acknowledged"]) != 1 {
		t.Fatalf("expected 1 remaining alert acknowledged, got %#v", ackAllRes)
	}

	// 3. 批量修改用户到期日与流量配额（含清零恢复）及校验 422
	expFuture := "2099-06-01T00:00:00Z"
	metaRes := validate("/api/v1/users/batch-metadata", "post", 200,
		httpCall(handler, "POST", "/api/v1/users/batch-metadata", M{
			"user_ids":          []string{u1, u2},
			"set_expires_at":    true,
			"expires_at":        expFuture,
			"set_quota_limit":   true,
			"quota_limit_bytes": "1073741824",
			"reason":            "统一延保提额",
		}, "", "", "https://admin.test", csrf, "batch-meta-set-0001", ck))
	if integer(metaRes["updated"]) != 2 {
		t.Fatalf("expected updated=2, got %#v", metaRes)
	}

	clearRes := validate("/api/v1/users/batch-metadata", "post", 200,
		httpCall(handler, "POST", "/api/v1/users/batch-metadata", M{
			"user_ids":          []string{u1, u2},
			"set_expires_at":    true,
			"expires_at":        nil,
			"set_quota_limit":   true,
			"quota_limit_bytes": "0",
			"reason":            "恢复无限制",
		}, "", "", "https://admin.test", csrf, "batch-meta-clr-0001", ck))
	if integer(clearRes["updated"]) != 2 {
		t.Fatalf("expected updated=2 on clear, got %#v", clearRes)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, uid := range []string{u1, u2} {
			row := d.One("SELECT expires_at,quota_limit_bytes FROM user_management WHERE user_id=?", uid)
			if row["expires_at"] != nil || str(row["quota_limit_bytes"]) != "0" {
				t.Fatalf("expected cleared user_management for %s, got %#v", uid, row)
			}
		}
	})

	badMeta := httpCall(handler, "POST", "/api/v1/users/batch-metadata", M{
		"user_ids":        []string{},
		"set_quota_limit": true,
	}, "", "", "https://admin.test", csrf, "batch-meta-bad-0001", ck)
	if badMeta.Code != http.StatusUnprocessableEntity {
		t.Fatalf("expected 422 for empty user_ids, got %d: %s", badMeta.Code, badMeta.Body.String())
	}
}

func TestProdReadyBackupPaginatedExportAndRestorePathRewrite(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()

	srcRoot := filepath.Dir(filepath.Dir(c.Settings.ControlDB))
	c.Settings.PublicAccessDir = filepath.Join(srcRoot, "public-access")
	c.Settings.BackupDir = filepath.Join(srcRoot, "backups")
	check(os.MkdirAll(c.Settings.PublicAccessDir, 0700))

	for i := 1; i <= 25; i++ {
		c.CreateUser("admin", fmt.Sprintf("backup-u-%03d-00001", i), CreateUser{DisplayName: fmt.Sprintf("备份用户%d", i), GroupIDs: []string{"grp_hk"}}, nil)
	}
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}

	backupDir := controllerBackup(c.Settings, c.Settings.BackupDir, 2)
	destDir := filepath.Join(t.TempDir(), "restored-ctrl")
	restored := restoreController(backupDir, destDir, c.Settings.KeyFile)

	for name, p := range map[string]string{
		"ControlDB":       restored.ControlDB,
		"TrafficDB":       restored.TrafficDB,
		"TrafficSnapshot": restored.TrafficSnapshot,
		"PublicDir":       restored.PublicDir,
		"PublicAccessDir": restored.PublicAccessDir,
		"BackupDir":       restored.BackupDir,
	} {
		if !strings.HasPrefix(p, destDir+string(filepath.Separator)) {
			t.Fatalf("expected restored %s rewritten under %s, got %q", name, destDir, p)
		}
	}

	restoredCtrl := NewControl(restored)
	if str(restoredCtrl.Doctor()["language"]) != "go" {
		t.Fatalf("unexpected restored Doctor output: %#v", restoredCtrl.Doctor())
	}
	if got := len((Views{restored}).Users()); got != 25 {
		t.Fatalf("expected 25 restored users, got %d", got)
	}
}

func TestProdReadyTLSProbeUDPSkipComposeBaselineAndCLIHealthcheckUsage(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		eps := []Endpoint{{InboundID: "inb_tuic_only", Tag: "tuic-in", Protocol: "tuic", Server: "tuic.example.test", Port: 8443, SNI: "tuic.example.test"}}
		d.Exec("UPDATE nodes SET endpoints_json=? WHERE id='node_hk'", string(canonical(eps)))
	})

	tlsRes := c.probeNodeTLS("node_hk")
	items := array(tlsRes["entries"])
	if tlsRes["status"] != "udp_skipped" || c.probeEndpoints("node_hk")["status"] != "udp_skipped" {
		t.Fatal("UDP-only probes must be unmeasured")
	}
	if len(items) != 1 || str(mapping(items[0])["status"]) != "udp_skipped" {
		t.Fatalf("expected udp_skipped TLS probe result without TCP dial, got %#v", tlsRes)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.Value("SELECT value FROM meta WHERE key='tls-check:node_hk'") == nil {
			t.Fatal("expected tls-check:node_hk persisted in meta")
		}
	})

	pinnedImg := "ghcr.io/domoxiaojun/sing-box@sha256:" + strings.Repeat("a", 64)
	composeYAML := renderSingleContainerCompose("https://ctrl.example.com", "node_sec", "regcode", draftFor(c), NodeBootstrapOptions{
		AnyTLS: &BootstrapAnyTLS{Port: 443, CertificatePath: "/etc/ssl/cert.pem", KeyPath: "/etc/ssl/key.pem"},
	}, pinnedImg)
	for _, needle := range []string{"no-new-privileges:true", "cap_drop:", "- ALL", "NET_BIND_SERVICE", "mem_limit:", "pids_limit:"} {
		if !strings.Contains(composeYAML, needle) {
			t.Fatalf("expected security hardening %q in compose yaml:\n%s", needle, composeYAML)
		}
	}
	if cnt := strings.Count(composeYAML, "read_only: true"); cnt != 2 {
		t.Fatalf("expected read_only: true count == 2, got %d", cnt)
	}

	if code := ControllerMain([]string{"healthcheck", "ftp://invalid"}); code == 0 {
		t.Fatal("expected non-zero exit code for invalid healthcheck URL scheme")
	}
}
