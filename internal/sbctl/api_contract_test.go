package sbctl

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAPIContractFlow(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	handler := API(c)
	var cookie *http.Cookie
	csrf := ""
	request := contractRequest(t, handler, &cookie)
	validate := contractValidator(t)
	if w := request("GET", "/api/v1/users", nil, "", "", ""); w.Code != 401 {
		t.Fatal(w.Code)
	}
	if w := request("GET", "/api/v1/users/example/subscription/publications", nil, "", "", ""); w.Code != 401 {
		t.Fatal("unauthenticated publication history", w.Code)
	}
	loginBody := M{"login_name": "admin", "password": "only-a-test-password"}
	if w := request("POST", "/api/v1/session", loginBody, "http://untrusted.test", "", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	w := request("POST", "/api/v1/session", loginBody, "https://admin.test", "", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	validate("/api/v1/session", "post", 200, w.Body.Bytes())
	for _, v := range w.Result().Cookies() {
		if v.Name == CookieName {
			cookie = v
		}
	}
	if cookie == nil || !cookie.Secure || !cookie.HttpOnly || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("cookie flags")
	}
	csrf = str(object(w.Body.Bytes())["csrf_token"])
	body := CreateUser{DisplayName: "验收", GroupIDs: []string{"grp_hk"}}
	if w = request("POST", "/api/v1/users", body, "https://admin.test", "wrong", "test-create-00001"); w.Code != 403 {
		t.Fatal("csrf", w.Code)
	}
	w = request("POST", "/api/v1/users", body, "https://admin.test", csrf, "test-create-00001")
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	validate("/api/v1/users", "post", 202, w.Body.Bytes())
	worker := NewWorker(c, &fakeTransport{})
	worker.Step()
	for _, path := range []string{"/session", "/overview", "/nodes", "/users", "/operations", "/alerts", "/groups"} {
		w = request("GET", "/api/v1"+path, nil, "", "", "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		validate("/api/v1"+path, "get", 200, w.Body.Bytes())
		if strings.Contains(w.Body.String(), "secret_ciphertext") || strings.Contains(w.Body.String(), "password") {
			t.Fatal("secret in response")
		}
	}
	w = request("GET", "/api/v1/users?page_size=51", nil, "", "", "")
	if w.Code != 422 {
		t.Fatal("unbounded page")
	}
	for _, path := range []string{"/node-discovery", "/node-onboarding", "/nodes/node_hk/config", "/traffic"} {
		w = request("GET", "/api/v1"+path, nil, "", "", "")
		if w.Code != 200 {
			t.Fatal(path, w.Code, w.Body.String())
		}
		contractPath := strings.ReplaceAll(path, "node_hk", "{id}")
		validate("/api/v1"+contractPath, "get", 200, w.Body.Bytes())
	}
	u := Views{c.Settings}.Users()[0]
	uid, revision := str(u["id"]), integer(u["revision"])
	historyPath := "/api/v1/users/" + uid + "/subscription/publications"
	for _, tc := range []struct {
		query  string
		status int
	}{{"", 200}, {"?revision=1", 200}, {"?revision=9999", 404}, {"?revision=0", 422}, {"?revision=1&revision=2", 422}} {
		w = request("GET", historyPath+tc.query, nil, "", "", "")
		if w.Code != tc.status {
			t.Fatalf("publication history %s: %d", tc.query, w.Code)
		}
		validate("/api/v1/users/{user_id}/subscription/publications", "get", w.Code, w.Body.Bytes())
	}
	traffic := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	traffic.Initialize()
	for i, sample := range []string{"2026-01-01T10:00:00Z", "2026-01-01T10:00:15Z"} {
		snapshot := historySnapshot(int64(i+1), sample, fmt.Sprint(100+i*100), fmt.Sprint(200+i*200))
		snapshot.Seal()
		traffic.Ingest("node_hk", snapshot)
	}
	w = request("GET", "/api/v1/traffic?from=2026-01-01&to=2026-01-01&node=node_hk&protocol=vmess", nil, "", "", "")
	if w.Code != 200 {
		t.Fatal("traffic date query", w.Code, w.Body.String())
	}
	validate("/api/v1/traffic", "get", 200, w.Body.Bytes())
	report := object(w.Body.Bytes())
	if mapping(array(report["nodes"])[0])["inbound_upload_bytes"] != "100" {
		t.Fatal("traffic HTTP response must contain date deltas for inbounds")
	}
	if w = request("GET", "/api/v1/traffic?from=2026-02-30&to=2026-03-01", nil, "", "", ""); w.Code != 422 {
		t.Fatal("invalid traffic date accepted", w.Code)
	}
	c.DisableUser("admin", "api-disable-request", uid, DisableUser{&revision, "停用"})
	revision++
	enablePath := "/api/v1/users/" + uid + "/enable"
	enableBody := EnableUser{&revision, "重新启用"}
	w = request("POST", enablePath, enableBody, "https://admin.test", "wrong", "api-enable-request")
	if w.Code != 403 {
		t.Fatal("enable csrf", w.Code)
	}
	w = request("POST", enablePath, M{"reason": "missing revision"}, "https://admin.test", csrf, "api-enable-request")
	if w.Code != 422 {
		t.Fatal("enable validation", w.Code)
	}
	w = request("POST", enablePath, enableBody, "https://admin.test", csrf, "api-enable-request")
	if w.Code != 202 {
		t.Fatal("enable", w.Code, w.Body.String())
	}
	validate("/api/v1/users/{user_id}/enable", "post", 202, w.Body.Bytes())
	acceptedEnable := w.Body.String()
	w = request("POST", enablePath, enableBody, "https://admin.test", csrf, "api-enable-request")
	if w.Code != 202 || w.Body.String() != acceptedEnable {
		t.Fatal("enable replay")
	}
	w = request("GET", "/api/v1/requests/api-enable-request", nil, "", "", "")
	if w.Code != 200 || w.Body.String() != acceptedEnable {
		t.Fatal("enable recovery")
	}
	for worker.Step() {
	}
	w = request("GET", "/api/v1/operations", nil, "", "", "")
	validate("/api/v1/operations", "get", 200, w.Body.Bytes())
	revision++
	w = request("POST", enablePath, EnableUser{&revision, "已启用"}, "https://admin.test", csrf, "api-enable-active")
	if w.Code != 409 || object(w.Body.Bytes())["code"] != "NOT_DISABLED" {
		t.Fatal("active enable", w.Code)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO groups VALUES ('grp_overlap','重叠组')")
		d.Exec("INSERT INTO group_nodes VALUES ('grp_overlap','node_hk')")
	})
	grantPath := "/api/v1/users/" + uid + "/grants"
	selection := GrantSelection{Revision: &revision, GroupIDs: []string{"grp_hk", "grp_overlap"}}
	for _, path := range []string{grantPath, grantPath + "/preview"} {
		w = request("POST", path, selection, "https://admin.test", "wrong", "api-grants-request")
		if w.Code != 403 {
			t.Fatal("grant csrf", w.Code)
		}
	}
	beforePreview := readDBWithWAL(c.Settings.ControlDB)
	w = request("POST", grantPath+"/preview", selection, "https://admin.test", csrf, "")
	if w.Code != 200 || !bytes.Equal(beforePreview, readDBWithWAL(c.Settings.ControlDB)) {
		t.Fatal("preview must be read only", w.Code)
	}
	validate("/api/v1/users/{user_id}/grants/preview", "post", 200, w.Body.Bytes())
	grantBody := UpdateGrants{selection, "调整组授权", str(object(w.Body.Bytes())["preview_hash"])}
	w = request("POST", grantPath, grantBody, "https://admin.test", csrf, "api-grants-request")
	if w.Code != 202 {
		t.Fatal("grant update", w.Code, w.Body.String())
	}
	validate("/api/v1/users/{user_id}/grants", "post", 202, w.Body.Bytes())
	acceptedGrant := w.Body.String()
	w = request("POST", grantPath, grantBody, "https://admin.test", csrf, "api-grants-request")
	if w.Code != 202 || w.Body.String() != acceptedGrant {
		t.Fatal("grant replay")
	}
	w = request("GET", "/api/v1/requests/api-grants-request", nil, "", "", "")
	if w.Code != 200 || w.Body.String() != acceptedGrant {
		t.Fatal("grant recovery")
	}
	for worker.Step() {
	}
	w = request("GET", "/api/v1/operations", nil, "", "", "")
	validate("/api/v1/operations", "get", 200, w.Body.Bytes())
	nodeInput := NodeJobInput{Kind: "inspect", Draft: draftFor(c)}
	w = request("POST", "/api/v1/node-jobs", nodeInput, "https://admin.test", "wrong", "node-contract-001")
	if w.Code != 403 {
		t.Fatal("node csrf", w.Code)
	}
	w = request("POST", "/api/v1/node-jobs", nodeInput, "https://admin.test", csrf, "node-contract-001")
	if w.Code != 202 {
		t.Fatal(w.Code, w.Body.String())
	}
	validate("/api/v1/node-jobs", "post", 202, w.Body.Bytes())
	jobID := str(object(w.Body.Bytes())["job_id"])
	NewWorker(c, &managementTransport{}).NodeStep()
	w = request("GET", "/api/v1/node-jobs/"+jobID, nil, "", "", "")
	if w.Code != 200 {
		t.Fatal(w.Code, w.Body.String())
	}
	validate("/api/v1/node-jobs/{id}", "get", 200, w.Body.Bytes())
	w = request("GET", "/api/v1/nodes/node_hk/jobs", nil, "", "", "")
	validate("/api/v1/nodes/{id}/jobs", "get", 200, w.Body.Bytes())
	u = Views{c.Settings}.Users()[0]
	metadataVersion := integer(u["metadata_version"])
	metadata := UserMetadata{Version: &metadataVersion, DisplayName: "管理验收用户", Note: "保留授权和历史"}
	metadataPath := "/api/v1/users/" + uid + "/metadata"
	w = request("POST", metadataPath, metadata, "https://admin.test", "wrong", "api-user-metadata")
	if w.Code != 403 {
		t.Fatal("metadata csrf", w.Code)
	}
	w = request("POST", metadataPath, metadata, "https://admin.test", csrf, "api-user-metadata")
	if w.Code != 200 {
		t.Fatal("metadata", w.Code, w.Body.String())
	}
	validate("/api/v1/users/{id}/metadata", "post", 200, w.Body.Bytes())
	revision = integer(u["revision"])
	generation := integer(u["subscription_generation"])
	resetPath := "/api/v1/users/" + uid + "/subscription-reset"
	reset := ResetSubscription{&revision, &generation, "重新交付链接"}
	w = request("POST", resetPath, reset, "https://admin.test", "wrong", "api-subscription-reset")
	if w.Code != 403 {
		t.Fatal("reset csrf", w.Code)
	}
	w = request("POST", resetPath, reset, "https://admin.test", csrf, "api-subscription-reset")
	if w.Code != 200 {
		t.Fatal("subscription reset", w.Code, w.Body.String())
	}
	validate("/api/v1/users/{id}/subscription-reset", "post", 200, w.Body.Bytes())
	worker.Reconcile()
	c.DisableUser("admin", "api-management-disable", uid, DisableUser{&revision, "归档验收"})
	for worker.Step() {
	}
	archive := ArchiveUsers{[]UserVersion{{uid, metadataVersion + 1, revision + 1}}, true}
	w = request("POST", "/api/v1/users/archive", archive, "https://admin.test", "wrong", "api-user-archive")
	if w.Code != 403 {
		t.Fatal("archive csrf", w.Code)
	}
	w = request("POST", "/api/v1/users/archive", archive, "https://admin.test", csrf, "api-user-archive")
	if w.Code != 200 {
		t.Fatal("archive", w.Code, w.Body.String())
	}
	validate("/api/v1/users/archive", "post", 200, w.Body.Bytes())
	w = request("GET", "/api/v1/users?archived=true", nil, "", "", "")
	validate("/api/v1/users", "get", 200, w.Body.Bytes())
	if integer(object(w.Body.Bytes())["total"]) != 1 {
		t.Fatal("archived user not listed")
	}
	w = request("GET", "/api/v1/users/"+uid+"/audit", nil, "", "", "")
	validate("/api/v1/users/{id}/audit", "get", 200, w.Body.Bytes())
	deletion := DeleteUsers{[]UserVersion{{uid, metadataVersion + 2, revision + 1}}}
	w = request("POST", "/api/v1/users/delete", deletion, "https://admin.test", "wrong", "api-user-delete01")
	if w.Code != 403 {
		t.Fatal("delete csrf", w.Code)
	}
	w = request("POST", "/api/v1/users/delete", deletion, "https://admin.test", csrf, "api-user-delete01")
	if w.Code != 200 {
		t.Fatal("delete", w.Code, w.Body.String())
	}
	validate("/api/v1/users/delete", "post", 200, w.Body.Bytes())
	w = request("POST", "/api/v1/users/delete", deletion, "https://admin.test", csrf, "api-user-delete01")
	if w.Code != 200 {
		t.Fatal("delete replay", w.Code)
	}
	w = request("GET", "/api/v1/users/"+uid, nil, "", "", "")
	if w.Code != 404 {
		t.Fatal("deleted detail still readable", w.Code)
	}
	w = request("GET", "/api/v1/operations", nil, "", "", "")
	validate("/api/v1/operations", "get", 200, w.Body.Bytes())
	w = request("DELETE", "/api/v1/session", nil, "https://admin.test", csrf, "")
	if w.Code != 204 {
		t.Fatal(w.Code)
	}
	w = request("GET", "/api/v1/session", nil, "", "", "")
	if w.Code != 401 {
		t.Fatal("logout")
	}
	public := PublicAPI(c.Settings.PublicDir)
	w = httptest.NewRecorder()
	public.ServeHTTP(w, httptest.NewRequest("GET", "/api/v1/users", nil))
	if w.Code != 404 {
		t.Fatal("public isolation")
	}
}
