package sbctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"sbctl/contracts"
)

func TestUserRotateCredentialsWithAndWithoutSubscriptionReset(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	f := &fakeTransport{}
	w := NewWorker(c, f)

	c.CreateUser("admin", "p2-rot-create-00001", CreateUser{DisplayName: "轮换用户", GroupIDs: []string{"grp_hk"}}, nil)
	for w.Step() {
	}
	v := Views{c.Settings}
	u := v.Users()[0]
	uid, rev := str(u["id"]), integer(u["revision"])
	gen1Creds := f.Requests[len(f.Requests)-1].Users
	tok1 := strings.Split(str(c.SubscriptionLink("admin", "p2-rot-link1-00001", uid)["url"]), "/")[4]

	// 1. Rotate with ResetSubscription=true (default).
	rot1 := c.RotateCredentials("admin", "p2-rot-do-00000001", uid, RotateCredentials{Revision: &rev, Reason: "疑似密码泄漏"})
	if digest(rot1) != digest(c.RotateCredentials("admin", "p2-rot-do-00000001", uid, RotateCredentials{Revision: &rev, Reason: "疑似密码泄漏"})) {
		t.Fatal("rotate replay returned different op")
	}
	// Old public link must be revoked immediately before worker even completes.
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok1, "surge.conf") })
	for w.Step() {
	}
	req2 := f.Requests[len(f.Requests)-1]
	if len(req2.Revoked) != 2 || len(req2.Users) != 2 {
		t.Fatalf("expected 2 revoked + 2 new credentials, got %+v", req2)
	}
	for _, cred := range req2.Users {
		if cred.Generation != 2 {
			t.Fatalf("expected generation 2, got %d", cred.Generation)
		}
		for _, old := range gen1Creds {
			if cred.Password == old.Password || cred.Fingerprint() == old.Fingerprint() {
				t.Fatal("old password reused after rotation")
			}
		}
	}
	tok2 := strings.Split(str(c.SubscriptionLink("admin", "p2-rot-link2-00001", uid)["url"]), "/")[4]
	if tok2 == tok1 {
		t.Fatal("subscription token did not rotate")
	}
	if body := c.Public.Read(tok2, "surge.conf"); bytes.Contains(body, []byte(gen1Creds[0].Password)) {
		t.Fatal("old password leaked into rotated subscription")
	}

	// 2. Rotate with ResetSubscription=false: keep token, replace secrets cleanly.
	rev2 := integer(v.User(uid)["revision"])
	keepSub := false
	rot2 := c.RotateCredentials("admin", "p2-rot-do-00000002", uid, RotateCredentials{Revision: &rev2, Reason: "仅刷新凭据", ResetSubscription: &keepSub})
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok2, "surge.conf") })
	for w.Step() {
	}
	if str(v.Operation(str(rot2["operation_id"]))["state"]) != "completed" {
		t.Fatal("rotate without link reset did not complete")
	}
	tok3 := strings.Split(str(c.SubscriptionLink("admin", "p2-rot-link3-00001", uid)["url"]), "/")[4]
	if tok3 != tok2 {
		t.Fatalf("expected token preserved when reset_subscription=false, got %s != %s", tok3, tok2)
	}
	req3 := f.Requests[len(f.Requests)-1]
	if body := c.Public.Read(tok3, "surge.conf"); !bytes.Contains(body, []byte(req3.Users[0].Password)) {
		t.Fatal("updated credential missing from preserved-token subscription")
	}
}

func TestPhase2APIContractsAndDirectLookup(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "phase2-admin-pass")
	registerSecondHKNode(c, "node_hk2", "100.70.0.11")
	c.CreateUser("admin", "p2-api-create-0001", CreateUser{DisplayName: "契约测试用户", GroupIDs: []string{"grp_hk"}}, nil)
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}

	handler := API(c)
	var cookie *http.Cookie
	req := func(method, path string, body any, csrf, key string) *httptest.ResponseRecorder {
		var data []byte
		if body != nil {
			data = canonical(body)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:1234"
		if method != "GET" {
			r.Header.Set("Origin", "https://admin.test")
		}
		r.Header.Set("X-CSRF-Token", csrf)
		r.Header.Set("Idempotency-Key", key)
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}

	login := req("POST", "/api/v1/session", M{"login_name": "admin", "password": "phase2-admin-pass"}, "", "")
	if login.Code != 200 {
		t.Fatalf("login failed: %d", login.Code)
	}
	for _, ck := range login.Result().Cookies() {
		if ck.Name == CookieName {
			cookie = ck
		}
	}
	csrf := str(object(login.Body.Bytes())["csrf_token"])

	schemaDoc := object(contracts.OpenAPI)
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", schemaDoc))
	validate := func(openapiPath, method string, status int, raw []byte) {
		t.Helper()
		ref := fmt.Sprintf("https://schema.sbctl.test/openapi.json#/paths/%s/%s/responses/%d/content/application~1json/schema",
			strings.ReplaceAll(openapiPath, "/", "~1"), method, status)
		if status >= 400 && strings.HasSuffix(openapiPath, "}") {
			ref = "https://schema.sbctl.test/openapi.json#/components/schemas/Error"
		}
		schema, err := compiler.Compile(ref)
		if err != nil {
			t.Fatalf("compile %s %s %d: %v", method, openapiPath, status, err)
		}
		var payload any
		check(json.Unmarshal(raw, &payload))
		if err := schema.Validate(payload); err != nil {
			t.Fatalf("schema mismatch for %s %s %d: %v\nbody=%s", method, openapiPath, status, err, string(raw))
		}
	}

	v := Views{c.Settings}
	uid := str(v.Users()[0]["id"])
	urev := integer(v.Users()[0]["revision"])
	opID := str(v.Operations()[0]["id"])

	// Direct single-resource lookups
	for _, tc := range []struct {
		url, spec string
		code      int
	}{
		{"/api/v1/nodes/node_hk", "/api/v1/nodes/{node_id}", 200},
		{"/api/v1/users/" + uid, "/api/v1/users/{user_id}", 200},
		{"/api/v1/operations/" + opID, "/api/v1/operations/{operation_id}", 200},
		{"/api/v1/nodes/missing_node_id", "/api/v1/nodes/{node_id}", 404},
	} {
		rec := req("GET", tc.url, nil, "", "")
		if rec.Code != tc.code {
			t.Fatalf("GET %s: expected %d, got %d (%s)", tc.url, tc.code, rec.Code, rec.Body.String())
		}
		validate(tc.spec, "get", tc.code, rec.Body.Bytes())
	}

	// Reconcile node grants
	rec := req("POST", "/api/v1/nodes/node_hk2/reconcile", M{"reason": "API对账"}, csrf, "p2-http-rec-000001")
	if rec.Code != 200 {
		t.Fatalf("reconcile status %d: %s", rec.Code, rec.Body.String())
	}
	validate("/api/v1/nodes/{id}/reconcile", "post", 200, rec.Body.Bytes())
	for w.Step() {
	}

	// Rotate credentials
	rec = req("POST", "/api/v1/users/"+uid+"/rotate-credentials", M{"revision": urev, "reason": "API轮换"}, csrf, "p2-http-rot-000001")
	if rec.Code != 202 {
		t.Fatalf("rotate status %d: %s", rec.Code, rec.Body.String())
	}
	validate("/api/v1/users/{id}/rotate-credentials", "post", 202, rec.Body.Bytes())
	for w.Step() {
	}

	// Disable node -> Enable node -> Disable node -> Delete node
	ver := integer(c.NodeConfig("node_hk2")["version"])
	rec = req("POST", "/api/v1/nodes/node_hk2/disable", M{"version": ver, "reason": "API暂停"}, csrf, "p2-http-dis1-00001")
	if rec.Code != 200 {
		t.Fatalf("disable status %d: %s", rec.Code, rec.Body.String())
	}
	validate("/api/v1/nodes/{id}/disable", "post", 200, rec.Body.Bytes())
	ver++

	rec = req("POST", "/api/v1/nodes/node_hk2/enable", M{"version": ver, "reason": "API恢复", "reconcile_grants": false}, csrf, "p2-http-ena1-00001")
	if rec.Code != 200 {
		t.Fatalf("enable status %d: %s", rec.Code, rec.Body.String())
	}
	validate("/api/v1/nodes/{id}/enable", "post", 200, rec.Body.Bytes())
	ver++

	rec = req("POST", "/api/v1/nodes/node_hk2/disable", M{"version": ver, "reason": "准备删除"}, csrf, "p2-http-dis2-00001")
	if rec.Code != 200 {
		t.Fatalf("second disable status %d: %s", rec.Code, rec.Body.String())
	}
	validate("/api/v1/nodes/{id}/disable", "post", 200, rec.Body.Bytes())
	ver++

	for w.Step() {
	}
	rec = req("POST", "/api/v1/nodes/node_hk2/delete", M{"version": ver, "reason": "API下线移除", "force_offline": false}, csrf, "p2-http-del1-00001")
	if rec.Code != 200 {
		t.Fatalf("delete status %d: %s", rec.Code, rec.Body.String())
	}
	validate("/api/v1/nodes/{id}/delete", "post", 200, rec.Body.Bytes())
}
