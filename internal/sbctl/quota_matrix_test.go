package sbctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"

	"sbctl/contracts"
)

func TestAuthorizedUserQuotaClosureEndToEnd(t *testing.T) {
	c := testControl(t)
	c.Register(M{
		"id":            "node_sg",
		"name":          "新加坡",
		"region":        "sg",
		"location":      "新加坡",
		"connection":    M{"address": "100.70.0.50"},
		"endpoints":     []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: "sg.test", Port: 443, SNI: "sg.test"}},
		"template_hash": strings.Repeat("a", 64),
		"image_digest":  "sha256:" + strings.Repeat("b", 64),
		"group_id":      "grp_hk",
		"group_name":    "香港",
	})
	markTestEndpointsVerified(c)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})

	const mib = int64(1024 * 1024)
	quotaLimit := fmt.Sprint(100 * mib) // 100 MiB
	c.CreateUser("admin", "quota-user-create-01", CreateUser{
		DisplayName:     "配额闭环用户",
		GroupIDs:        []string{"grp_hk"},
		QuotaLimitBytes: quotaLimit,
	}, nil)
	w.Step()
	uid := str(Views{c.Settings}.Users()[0]["id"])
	tok := strings.Split(str(c.SubscriptionLink("admin", "quota-sub-link-01", uid)["url"]), "/")[4]

	baseStartedAt := time.Now().UTC().Add(-10 * time.Minute)
	makeManagedSnap := func(nodeID, ledger string, seq int64, managedUp, managedDown, localUp int64) Snapshot {
		t0 := baseStartedAt.Format(time.RFC3339Nano)
		sampled := baseStartedAt.Add(time.Duration(seq) * time.Minute).Format(time.RFC3339Nano)
		cfg := hash([]byte("cfg"))
		ep := "epoch-1"
		s := Snapshot{
			SchemaVersion: 1,
			NodeID:        nodeID,
			LedgerID:      ledger,
			Seq:           seq,
			StartedAt:     t0,
			SampledAt:     &sampled,
			SourceEpoch:   &ep,
			ConfigHash:    &cfg,
			Inbounds: []LedgerInbound{{
				Protocol: "anytls", Tag: "anytls-in", InboundID: legacyInboundID(Endpoint{Protocol: "anytls", Tag: "anytls-in"}),
				StartedAt: t0, Active: true, Upload: fmt.Sprint(managedUp + localUp), Download: fmt.Sprint(managedDown),
			}},
			LocalUsers: []LedgerLocalUser{{
				Name: "local-ops", StartedAt: t0, Active: true, Upload: fmt.Sprint(localUp), Download: "0",
			}},
			ManagedUsers: []LedgerLocalUser{{
				Name: uid, StartedAt: t0, Active: true, Upload: fmt.Sprint(managedUp), Download: fmt.Sprint(managedDown),
			}},
			Quality: DataQuality{Integrity: "ok"},
		}
		s.Seal()
		return s
	}

	// Phase A: multi-node + ledger replacement aggregation (total = 60 MiB, ignoring 900 MiB local user)
	tr.Ingest("node_hk", makeManagedSnap("node_hk", "ledger_hk_1", 1, 5*mib, 5*mib, 900*mib))
	tr.RegisterReplacement("node_hk", "ledger_hk_1", makeManagedSnap("node_hk", "ledger_hk_2", 1, 10*mib, 10*mib, 1*mib))
	tr.Ingest("node_sg", makeManagedSnap("node_sg", "ledger_sg_1", 1, 20*mib, 10*mib, 50*mib))
	w.Reconcile()

	uView := Views{c.Settings}.User(uid)
	if str(uView["quota_upload_bytes"]) != fmt.Sprint(35*mib) || str(uView["quota_download_bytes"]) != fmt.Sprint(25*mib) || str(uView["quota_used_bytes"]) != fmt.Sprint(60*mib) || str(uView["quota_state"]) != "normal" {
		t.Fatalf("unexpected multi-node quota aggregation: %v", uView)
	}
	pubSrv := httptest.NewServer(PublicAPI(c.Settings.PublicDir))
	defer pubSrv.Close()
	fetchHeader := func(token string) string {
		req, _ := http.NewRequest("GET", pubSrv.URL+"/s/"+token+"/mihomo.yaml", nil)
		resp, err := http.DefaultClient.Do(req)
		check(err)
		resp.Body.Close()
		return resp.Header.Get("Subscription-Userinfo")
	}
	ui := fetchHeader(tok)
	expectedUI := fmt.Sprintf("upload=%d; download=%d; total=%s", 35*mib, 25*mib, quotaLimit)
	if ui != expectedUI {
		t.Fatalf("unexpected Subscription-Userinfo: got %q want %q", ui, expectedUI)
	}
	if rev := integer(c.SubscriptionPublications(uid, 0)["live_revision"]); rev != 1 {
		t.Fatalf("quota traffic update must not bump publish_revision, got %d", rev)
	}

	// Small 1 MiB increment stays throttled without changing Subscription-Userinfo or live_revision
	tr.Ingest("node_sg", makeManagedSnap("node_sg", "ledger_sg_1", 2, 21*mib, 10*mib, 50*mib))
	w.Reconcile()
	if got := fetchHeader(tok); got != expectedUI {
		t.Fatalf("expected small traffic delta to remain throttled at %q, got %q", expectedUI, got)
	}

	// Phase B: >= 80% warning alert & large > 10 MiB delta Subscription-Userinfo sync without revision bump
	tr.Ingest("node_sg", makeManagedSnap("node_sg", "ledger_sg_1", 3, 35*mib, 20*mib, 50*mib)) // 85 MiB total (50 up, 35 down)
	w.Reconcile()
	uWarn := Views{c.Settings}.User(uid)
	if str(uWarn["quota_state"]) != "warning" || str(uWarn["status"]) != "active" {
		t.Fatalf("expected active warning state at 85%%, got %v", uWarn)
	}
	if ui85 := fetchHeader(tok); ui85 != fmt.Sprintf("upload=%d; download=%d; total=%s", 50*mib, 35*mib, quotaLimit) {
		t.Fatalf("expected Subscription-Userinfo updated after >=10 MiB delta, got %q", ui85)
	}
	if rev := integer(c.SubscriptionPublications(uid, 0)["live_revision"]); rev != 1 {
		t.Fatalf("Subscription-Userinfo sync must not bump publish_revision, got %d", rev)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		a := d.One("SELECT severity,state FROM alerts WHERE dedupe_key=?", "user-quota:"+uid)
		if a == nil || str(a["severity"]) != "medium" || str(a["state"]) != "open" {
			t.Fatalf("expected open medium user-quota alert, got %v", a)
		}
	})

	// Phase C: >= 100% auto-disable & USER_QUOTA_EXCEEDED guard
	tr.Ingest("node_sg", makeManagedSnap("node_sg", "ledger_sg_1", 4, 45*mib, 30*mib, 50*mib)) // 105 MiB total
	w.Reconcile()
	uEx := Views{c.Settings}.User(uid)
	if str(uEx["status"]) != "disabled" || str(uEx["subscription_state"]) != "revoked" || str(uEx["quota_state"]) != "exceeded" {
		t.Fatalf("expected auto-disabled revoked exceeded user, got %v", uEx)
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok, "surge.conf") })
	expectFault(t, "USER_QUOTA_EXCEEDED", func() {
		rev := integer(uEx["revision"])
		c.EnableUser("admin", "quota-blocked-enable-01", uid, EnableUser{Revision: &rev, Reason: "超额后直接启用应被拒绝"})
	})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		a := d.One("SELECT severity,state FROM alerts WHERE dedupe_key=?", "user-quota:"+uid)
		if a == nil || str(a["severity"]) != "high" || str(a["state"]) != "open" {
			t.Fatalf("expected open high user-quota alert after auto-disable, got %v", a)
		}
	})

	// Phase D: HTTP API OpenAPI contract validation for GET /users/{id} and POST /users/{id}/quota-reset + re-enable
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	handler := API(c)
	var cookie *http.Cookie
	callAPI := func(method, path string, body any, origin, csrf, idem string) *httptest.ResponseRecorder {
		var data []byte
		if body != nil {
			data = canonical(body)
		}
		r := httptest.NewRequest(method, path, bytes.NewReader(data))
		r.RemoteAddr = "127.0.0.1:4321"
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		if idem != "" {
			r.Header.Set("Idempotency-Key", idem)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, r)
		return rec
	}
	loginRec := callAPI("POST", "/api/v1/session", M{"login_name": "admin", "password": "only-a-test-password"}, "https://admin.test", "", "")
	if loginRec.Code != 200 {
		t.Fatalf("login failed: %d", loginRec.Code)
	}
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == CookieName {
			cookie = ck
		}
	}
	csrf := str(object(loginRec.Body.Bytes())["csrf_token"])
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

	validate("/api/v1/users/{user_id}", "get", callAPI("GET", "/api/v1/users/"+uid, nil, "", "", ""))
	mVer := integer(uEx["metadata_version"])
	validate("/api/v1/users/{id}/quota-reset", "post", callAPI("POST", "/api/v1/users/"+uid+"/quota-reset", ResetUserQuota{Version: &mVer, Reason: "清零已用流量"}, "https://admin.test", csrf, "quota-api-reset-0001"))

	uReset := Views{c.Settings}.User(uid)
	if str(uReset["quota_used_bytes"]) != "0" || str(uReset["quota_state"]) != "normal" {
		t.Fatalf("expected zeroed quota after reset, got %v", uReset)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		a := d.One("SELECT state FROM alerts WHERE dedupe_key=?", "user-quota:"+uid)
		if a == nil || str(a["state"]) != "resolved" {
			t.Fatalf("expected resolved user-quota alert after reset, got %v", a)
		}
	})

	revReset := integer(uReset["revision"])
	c.EnableUser("admin", "quota-reenable-ok-01", uid, EnableUser{Revision: &revReset, Reason: "重置配额后恢复启用"})
	w.Step()
	uActive := Views{c.Settings}.User(uid)
	if str(uActive["status"]) != "active" || str(uActive["subscription_state"]) != "published" {
		t.Fatalf("expected active published user after quota reset & enable, got %v", uActive)
	}
	newTok := strings.Split(str(c.SubscriptionLink("admin", "quota-sub-link-02", uid)["url"]), "/")[4]
	if uiAfter := fetchHeader(newTok); uiAfter != "upload=0; download=0; total="+quotaLimit {
		t.Fatalf("expected zeroed Subscription-Userinfo after reset, got %q", uiAfter)
	}
}
