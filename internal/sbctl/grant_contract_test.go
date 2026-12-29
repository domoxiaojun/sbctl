package sbctl

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"sbctl/contracts"
)

func TestBidirectionalGrantsAPIContract(t *testing.T) {
	c, w, _, uid := grantControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	h := API(c)

	// Sign in to get session cookie & CSRF.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", bytes.NewReader(canonical(M{"login_name": "admin", "password": "only-a-test-password"})))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://admin.test")
	loginW := httptest.NewRecorder()
	h.ServeHTTP(loginW, loginReq)
	if loginW.Code != 200 {
		t.Fatalf("login failed: %d %s", loginW.Code, loginW.Body.String())
	}
	csrf := str(object(loginW.Body.Bytes())["csrf_token"])
	cookie := loginW.Result().Cookies()[0]

	schemaDoc := object(contracts.OpenAPI)
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", schemaDoc))
	validate := func(openapiPath, method string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if rec.Code != 200 {
			t.Fatalf("%s %s returned %d: %s", method, openapiPath, rec.Code, rec.Body.String())
		}
		ptr := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll(openapiPath, "/", "~1") + "/" + method + "/responses/200/content/application~1json/schema"
		s, err := compiler.Compile(ptr)
		check(err)
		var v any
		check(json.Unmarshal(rec.Body.Bytes(), &v))
		if err := s.Validate(v); err != nil {
			t.Fatalf("schema mismatch for %s %s: %v", method, openapiPath, err)
		}
	}

	call := func(method, path string, body any, key string) *httptest.ResponseRecorder {
		var rdr *bytes.Reader
		if body != nil {
			rdr = bytes.NewReader(canonical(body))
		} else {
			rdr = bytes.NewReader(nil)
		}
		req := httptest.NewRequest(method, path, rdr)
		req.AddCookie(cookie)
		req.Header.Set("Origin", "https://admin.test")
		if method != http.MethodGet {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Verify GET /api/v1/nodes includes managed_endpoints and matches OpenAPI schema.
	nodesW := call(http.MethodGet, "/api/v1/nodes", nil, "")
	validate("/api/v1/nodes", "get", nodesW)
	nodeItems := array(object(nodesW.Body.Bytes())["items"])
	if len(nodeItems) == 0 || len(array(mapping(nodeItems[0])["managed_endpoints"])) == 0 {
		t.Fatalf("expected managed_endpoints on node item, got %s", nodesW.Body.String())
	}

	// Verify POST /api/v1/nodes/{id}/inbounds/{inboundId}/users endpoint & OpenAPI schema.
	sgAnytls := testNodeEndpointID(t, c, "node_sg", "anytls-in")
	inbW := call(http.MethodPost, "/api/v1/nodes/node_sg/inbounds/"+sgAnytls+"/users", M{
		"add_user_ids": []string{uid},
		"reason":       "HTTP API 添加协议用户",
	}, "api-inb-users-add-001")
	validate("/api/v1/nodes/{id}/inbounds/{inboundId}/users", "post", inbW)
	for w.Step() {
	}

	// Verify GET /api/v1/users/{user_id} returns active_endpoints including node_sg/anytls-in & matches OpenAPI schema.
	userW := call(http.MethodGet, "/api/v1/users/"+uid, nil, "")
	validate("/api/v1/users/{user_id}", "get", userW)
	userObj := object(userW.Body.Bytes())
	if len(array(userObj["active_endpoints"])) != 3 {
		t.Fatalf("expected 3 active endpoints (hk*2 + sg/anytls), got %s", userW.Body.String())
	}

	// Verify POST /api/v1/users/{user_id}/grants/preview with direct endpoints matches OpenAPI schema.
	rev := integer(userObj["revision"])
	prevW := call(http.MethodPost, "/api/v1/users/"+uid+"/grants/preview", M{
		"revision":  rev,
		"endpoints": []M{{"node_id": "node_sg", "inbound_id": sgAnytls}},
	}, "")
	validate("/api/v1/users/{user_id}/grants/preview", "post", prevW)
}
