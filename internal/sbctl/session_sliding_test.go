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

func TestSessionDefault90DaysSlidingRenewalAndPolicyContract(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")

	if c.Settings.SessionSeconds != 90*24*3600 {
		t.Fatalf("want default SessionSeconds=90d (%d), got %d", 90*24*3600, c.Settings.SessionSeconds)
	}

	h := API(c)
	login := func() (*http.Cookie, string) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/api/v1/session", bytes.NewReader(canonical(M{
			"login_name": "admin",
			"password":   "only-a-test-password",
		})))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", "https://admin.test")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
		}
		var ck *http.Cookie
		for _, item := range rec.Result().Cookies() {
			if item.Name == CookieName {
				ck = item
				break
			}
		}
		if ck == nil {
			t.Fatal("missing session cookie")
		}
		return ck, str(object(rec.Body.Bytes())["csrf_token"])
	}

	findSessionCookie := func(rec *httptest.ResponseRecorder) *http.Cookie {
		for _, item := range rec.Result().Cookies() {
			if item.Name == CookieName {
				return item
			}
		}
		return nil
	}

	ck, csrf := login()
	if ck.MaxAge != 90*24*3600 {
		t.Fatalf("want login cookie MaxAge=90d (%d), got %d", 90*24*3600, ck.MaxAge)
	}

	// Second login represents another device (for verifying policy clamp behavior).
	otherCk, _ := login()

	// Freshly issued session should NOT trigger redundant Set-Cookie or DB writes within the renewal threshold.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	req.AddCookie(ck)
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/session failed: %d", rec.Code)
	}
	if refreshed := findSessionCookie(rec); refreshed != nil {
		t.Fatalf("fresh session should not re-issue cookie immediately: %+v", refreshed)
	}

	// Age the session by 13 hours (> 12h renewal interval for 90d TTL) and verify sliding renewal.
	tokHash := hash([]byte(ck.Value))
	agedExp := timestamp() + float64(90*24*3600-13*3600)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE sessions SET expires_at=? WHERE token_hash=?", agedExp, tokHash)
	})
	invalidateSessionCacheForDB(c.Settings.ControlDB)

	recRenew := httptest.NewRecorder()
	reqRenew := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	reqRenew.AddCookie(ck)
	h.ServeHTTP(recRenew, reqRenew)
	if recRenew.Code != http.StatusOK {
		t.Fatalf("aged GET /api/v1/session failed: %d", recRenew.Code)
	}
	renewedCk := findSessionCookie(recRenew)
	if renewedCk == nil || renewedCk.MaxAge != 90*24*3600 {
		t.Fatalf("expected sliding Set-Cookie with 90d MaxAge, got %+v", renewedCk)
	}
	var dbExp float64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		dbExp = floatVal(d.Value("SELECT expires_at FROM sessions WHERE token_hash=?", tokHash))
	})
	if dbExp <= agedExp+12*3600 {
		t.Fatalf("expected DB expires_at extended beyond %f, got %f", agedExp+12*3600, dbExp)
	}

	// Subsequent request right after renewal must be throttled (no duplicate Set-Cookie).
	recAfter := httptest.NewRecorder()
	reqAfter := httptest.NewRequest(http.MethodGet, "/api/v1/session", nil)
	reqAfter.AddCookie(ck)
	h.ServeHTTP(recAfter, reqAfter)
	if recAfter.Code != http.StatusOK || findSessionCookie(recAfter) != nil {
		t.Fatalf("post-renewal request should not re-issue cookie: code=%d ck=%+v", recAfter.Code, findSessionCookie(recAfter))
	}

	// OpenAPI validation for GET /api/v1/session/security and POST /api/v1/session/policy.
	schemaDoc := object(contracts.OpenAPI)
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", schemaDoc))
	validate := func(openapiPath, method string, rec *httptest.ResponseRecorder) M {
		t.Helper()
		if rec.Code != http.StatusOK {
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
		return object(rec.Body.Bytes())
	}

	secRec := httptest.NewRecorder()
	secReq := httptest.NewRequest(http.MethodGet, "/api/v1/session/security", nil)
	secReq.AddCookie(ck)
	h.ServeHTTP(secRec, secReq)
	sec := validate("/api/v1/session/security", "get", secRec)
	if integer(sec["session_seconds"]) != 90*24*3600 || !boolean(sec["sliding_expiration"]) || str(sec["session_expires_at"]) == "" {
		t.Fatalf("unexpected security policy fields: %#v", sec)
	}

	// Shorten policy to 30 days via POST /api/v1/session/policy and verify immediate cookie update + other session clamp.
	polReq := httptest.NewRequest(http.MethodPost, "/api/v1/session/policy", bytes.NewReader(canonical(M{"session_seconds": 30 * 24 * 3600})))
	polReq.AddCookie(ck)
	polReq.Header.Set("Content-Type", "application/json")
	polReq.Header.Set("Origin", "https://admin.test")
	polReq.Header.Set("X-CSRF-Token", csrf)
	polReq.Header.Set("Idempotency-Key", "session-policy-30d-test-key")
	polRec := httptest.NewRecorder()
	h.ServeHTTP(polRec, polReq)
	pol := validate("/api/v1/session/policy", "post", polRec)
	if integer(pol["session_seconds"]) != 30*24*3600 {
		t.Fatalf("unexpected policy result: %#v", pol)
	}
	polCk := findSessionCookie(polRec)
	if polCk == nil || polCk.MaxAge != 30*24*3600 {
		t.Fatalf("expected policy cookie MaxAge=30d, got %+v", polCk)
	}
	var otherExp float64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		otherExp = floatVal(d.Value("SELECT expires_at FROM sessions WHERE token_hash=?", hash([]byte(otherCk.Value))))
	})
	if otherExp > timestamp()+float64(30*24*3600+60) {
		t.Fatalf("expected other session clamped to 30d, got %f", otherExp)
	}

	// Out-of-range session_seconds rejected with 422.
	for _, invalid := range []int{60, 366 * 24 * 3600} {
		badReq := httptest.NewRequest(http.MethodPost, "/api/v1/session/policy", bytes.NewReader(canonical(M{"session_seconds": invalid})))
		badReq.AddCookie(ck)
		badReq.Header.Set("Content-Type", "application/json")
		badReq.Header.Set("Origin", "https://admin.test")
		badReq.Header.Set("X-CSRF-Token", csrf)
		badReq.Header.Set("Idempotency-Key", "session-policy-invalid-key-01")
		badRec := httptest.NewRecorder()
		h.ServeHTTP(badRec, badReq)
		if badRec.Code != http.StatusUnprocessableEntity {
			t.Fatalf("invalid session_seconds=%d want 422, got %d: %s", invalid, badRec.Code, badRec.Body.String())
		}
	}
}
