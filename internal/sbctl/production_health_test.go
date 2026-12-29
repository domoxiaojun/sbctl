package sbctl

import (
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"sbctl/contracts"
)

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
	doc := NewControl(restoredSettings).Doctor()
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
