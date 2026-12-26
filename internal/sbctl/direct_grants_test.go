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

func testNodeEndpointID(t *testing.T, c *Control, nodeID, tag string) string {
	t.Helper()
	var found string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT endpoints_json FROM nodes WHERE id=?", nodeID)
		if row == nil {
			t.Fatalf("node %s not found", nodeID)
		}
		for _, ep := range decodeEndpoints(row["endpoints_json"]) {
			if ep.Tag == tag {
				found = ep.InboundID
				break
			}
		}
	})
	if found == "" {
		t.Fatalf("endpoint %s/%s not found", nodeID, tag)
	}
	return found
}

func TestDirectEndpointGrantCreateUpdateEnableAndRotate(t *testing.T) {
	t.Parallel()
	c, w, f, _ := grantControl(t)
	hkAnytls := testNodeEndpointID(t, c, "node_hk", "anytls-in")
	hkTuic := testNodeEndpointID(t, c, "node_hk", "tuic-in")
	sgAnytls := testNodeEndpointID(t, c, "node_sg", "anytls-in")

	// 1. Create a user directly with a single inbound (no group_ids).
	c.CreateUser("admin", "direct-create-0001", CreateUser{
		DisplayName: "直选协议用户",
		Endpoints:   []EndpointGrant{{NodeID: "node_hk", InboundID: hkAnytls}},
	}, nil)
	for w.Step() {
	}

	var uid string
	for _, u := range (Views{c.Settings}).Users() {
		if str(u["display_name"]) == "直选协议用户" {
			uid = str(u["id"])
			break
		}
	}
	if uid == "" {
		t.Fatal("created direct-grant user not found")
	}

	u := (Views{c.Settings}).User(uid)
	if len(u["group_ids"].([]string)) != 0 {
		t.Fatalf("expected empty group_ids, got %v", u["group_ids"])
	}
	direct := u["direct_grants"].([]EndpointGrant)
	if len(direct) != 1 || direct[0].NodeID != "node_hk" || direct[0].InboundID != hkAnytls {
		t.Fatalf("unexpected direct_grants: %+v", direct)
	}
	activeEps := u["active_endpoints"].([]M)
	if len(activeEps) != 1 || str(activeEps[0]["inbound_id"]) != hkAnytls || !boolean(activeEps[0]["verified"]) {
		t.Fatalf("expected exactly 1 verified active endpoint (hkAnytls), got %+v", activeEps)
	}

	// 2. Preview & apply per-inbound update: keep nothing on hkAnytls, switch to hkTuic + sgAnytls.
	rev := integer(u["revision"])
	sel := GrantSelection{
		Revision: &rev,
		Endpoints: []EndpointGrant{
			{NodeID: "node_hk", InboundID: hkTuic},
			{NodeID: "node_sg", InboundID: sgAnytls},
		},
	}
	preview := c.PreviewGrants(uid, sel)
	if !boolean(preview["changed"]) {
		t.Fatal("expected preview changed=true")
	}
	if len(preview["added_endpoints"].([]M)) != 2 || len(preview["removed_endpoints"].([]M)) != 1 || len(preview["retained_endpoints"].([]M)) != 0 {
		t.Fatalf("unexpected endpoint diff: added=%v retained=%v removed=%v", preview["added_endpoints"], preview["retained_endpoints"], preview["removed_endpoints"])
	}
	op := c.UpdateGrants("admin", "direct-update-0001", uid, UpdateGrants{
		GrantSelection: sel,
		Reason:         "按协议切换入口",
		PreviewHash:    str(preview["preview_hash"]),
	})
	for w.Step() {
	}
	if one((Views{c.Settings}).Operations(), str(op["operation_id"]))["state"] != "completed" {
		t.Fatalf("expected completed direct update_grants op, got %+v", one((Views{c.Settings}).Operations(), str(op["operation_id"])))
	}

	u = (Views{c.Settings}).User(uid)
	activeEps = u["active_endpoints"].([]M)
	if len(activeEps) != 2 {
		t.Fatalf("expected 2 active endpoints after update, got %+v", activeEps)
	}
	gotIDs := map[string]bool{}
	for _, ep := range activeEps {
		gotIDs[str(ep["node_id"])+"/"+str(ep["inbound_id"])] = true
	}
	if !gotIDs["node_hk/"+hkTuic] || !gotIDs["node_sg/"+sgAnytls] || gotIDs["node_hk/"+hkAnytls] {
		t.Fatalf("unexpected active endpoints set: %+v", gotIDs)
	}

	// Check subscription reflects exact endpoints only.
	link := c.SubscriptionLink("admin", "direct-link-00001", uid)
	tok := strings.Split(str(link["url"]), "/")[4]
	surge := c.Public.Read(tok, "surge.conf")
	if !bytes.Contains(surge, []byte("tuic")) || !bytes.Contains(surge, []byte("node_sg")) || bytes.Contains(surge, []byte("node_hk-ANYTLS")) {
		t.Fatalf("unexpected subscription content:\n%s", string(surge))
	}

	// 3. Disable and re-enable must preserve exact direct endpoints (NOT expand to ungranted inbounds).
	rev = integer(u["revision"])
	c.DisableUser("admin", "direct-disable-0001", uid, DisableUser{Revision: &rev, Reason: "暂停测试"})
	for w.Step() {
	}
	rev = integer((Views{c.Settings}).User(uid)["revision"])
	c.EnableUser("admin", "direct-enable-0001", uid, EnableUser{Revision: &rev, Reason: "恢复测试"})
	for w.Step() {
	}
	u = (Views{c.Settings}).User(uid)
	if len(u["active_endpoints"].([]M)) != 2 {
		t.Fatalf("re-enable changed endpoint count: %+v", u["active_endpoints"])
	}

	// 4. Rotate credentials must rotate ONLY the 2 direct endpoints.
	rev = integer(u["revision"])
	c.RotateCredentials("admin", "direct-rotate-0001", uid, RotateCredentials{Revision: &rev, Reason: "轮换直授凭据"})
	for w.Step() {
	}
	u = (Views{c.Settings}).User(uid)
	if len(u["active_endpoints"].([]M)) != 2 {
		t.Fatalf("rotate changed endpoint count: %+v", u["active_endpoints"])
	}
	if len(f.Requests) == 0 {
		t.Fatal("expected node requests")
	}
}

func TestInboundUsersAddAndRemoveWithGroupMaterialization(t *testing.T) {
	t.Parallel()
	c, w, _, domoID := grantControl(t)
	// Grant domo grp_both (node_hk + node_sg).
	reqBoth, _ := grantChange(t, c, domoID, "grp_both")
	c.UpdateGrants("admin", "inb-users-domo-both", domoID, reqBoth)
	// Create alice with grp_sg only (not on node_hk).
	c.CreateUser("admin", "inb-users-alice-crt", CreateUser{DisplayName: "Alice", GroupIDs: []string{"grp_sg"}}, nil)
	for w.Step() {
	}
	var aliceID string
	for _, u := range (Views{c.Settings}).Users() {
		if str(u["display_name"]) == "Alice" {
			aliceID = str(u["id"])
			break
		}
	}
	if aliceID == "" {
		t.Fatal("alice not found")
	}

	hkAnytls := testNodeEndpointID(t, c, "node_hk", "anytls-in")
	hkTuic := testNodeEndpointID(t, c, "node_hk", "tuic-in")

	// Capture domo's existing hkTuic credential ID to verify it is NOT disrupted.
	var domoTuicCredBefore string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		domoTuicCredBefore = str(d.Value("SELECT id FROM credentials WHERE user_id=? AND node_id='node_hk' AND inbound_id=? AND revoked=0", domoID, hkTuic))
	})
	if domoTuicCredBefore == "" {
		t.Fatal("expected domo hkTuic credential before update")
	}

	// On node_hk/anytls-in: add Alice, remove domo!
	res := c.UpdateInboundUsers("admin", "inb-users-update-01", "node_hk", hkAnytls, UpdateInboundUsersInput{
		AddUserIDs:    []string{aliceID},
		RemoveUserIDs: []string{domoID},
		Reason:        "在协议入口直接调整用户",
	})
	// Replay idempotency check.
	resReplay := c.UpdateInboundUsers("admin", "inb-users-update-01", "node_hk", hkAnytls, UpdateInboundUsersInput{
		AddUserIDs:    []string{aliceID},
		RemoveUserIDs: []string{domoID},
		Reason:        "在协议入口直接调整用户",
	})
	if digest(res) != digest(resReplay) {
		t.Fatalf("idempotent replay diverged: %+v vs %+v", res, resReplay)
	}
	if integer(res["added_users"]) != 1 || integer(res["removed_users"]) != 1 {
		t.Fatalf("expected added=1 removed=1, got %+v", res)
	}
	for w.Step() {
	}

	// Verify Alice gained node_hk/anytls-in AND kept grp_sg (2 endpoints on node_sg).
	alice := (Views{c.Settings}).User(aliceID)
	if len(alice["group_ids"].([]string)) != 1 || alice["group_ids"].([]string)[0] != "grp_sg" {
		t.Fatalf("alice group_ids unexpectedly changed: %+v", alice["group_ids"])
	}
	if len(alice["active_endpoints"].([]M)) != 3 {
		t.Fatalf("expected alice to have 3 active endpoints (sg*2 + hk/anytls), got %+v", alice["active_endpoints"])
	}

	// Verify domo lost ONLY node_hk/anytls-in, kept node_hk/tuic-in (same cred!) and both node_sg inbounds.
	domo := (Views{c.Settings}).User(domoID)
	if len(domo["group_ids"].([]string)) != 0 {
		t.Fatalf("expected domo covering group to be materialized into direct grants, got %+v", domo["group_ids"])
	}
	if len(domo["active_endpoints"].([]M)) != 3 {
		t.Fatalf("expected domo to keep 3 active endpoints, got %+v", domo["active_endpoints"])
	}
	var domoTuicCredAfter string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		domoTuicCredAfter = str(d.Value("SELECT id FROM credentials WHERE user_id=? AND node_id='node_hk' AND inbound_id=? AND revoked=0", domoID, hkTuic))
	})
	if domoTuicCredBefore != domoTuicCredAfter {
		t.Fatalf("domo retained hkTuic credential was disrupted: %s -> %s", domoTuicCredBefore, domoTuicCredAfter)
	}
}

func TestDirectWildcardGrantSurvivesGroupTrimAndReconciles(t *testing.T) {
	t.Parallel()
	c, w, _, uid := grantControl(t)
	// Add whole-node wildcard direct grant for node_hk alongside grp_hk.
	rev := integer((Views{c.Settings}).User(uid)["revision"])
	sel := GrantSelection{
		Revision:  &rev,
		GroupIDs:  []string{"grp_hk"},
		Endpoints: []EndpointGrant{{NodeID: "node_hk", InboundID: "*"}},
	}
	prev := c.PreviewGrants(uid, sel)
	c.UpdateGrants("admin", "wild-grant-000001", uid, UpdateGrants{GrantSelection: sel, Reason: "同时直授 node_hk", PreviewHash: str(prev["preview_hash"])})
	for w.Step() {
	}

	// Now remove node_hk from grp_hk via SaveGroup. Because user has direct wildcard on node_hk, credentials stay!
	c.SaveGroup("admin", "wild-trim-grp-0001", SaveGroupInput{ID: "grp_hk", Name: "香港", NodeIDs: []string{"node_sg"}})
	for w.Step() {
	}

	u := (Views{c.Settings}).User(uid)
	if len(u["active_endpoints"].([]M)) != 4 {
		t.Fatalf("expected user to keep node_hk (2) via direct grant and gain node_sg (2) via grp_hk, got %+v", u["active_endpoints"])
	}
}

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
