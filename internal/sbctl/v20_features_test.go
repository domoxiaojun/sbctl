package sbctl

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"sbctl/contracts"
)

func TestV20CustomRulesPortalAndStorageContracts(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	w := NewWorker(c, &fakeTransport{})

	// 1. Custom subscription rules parsing, validation, and compilation into both Clash & sing-box.
	customText := strings.Join([]string{
		"# AI & private overrides",
		"DOMAIN-SUFFIX,openai.com,PROXY",
		"DOMAIN-KEYWORD,claude,PROXY",
		"DOMAIN,corp.internal,DIRECT",
		"IP-CIDR,198.51.100.0/24,DIRECT,no-resolve",
		"DOMAIN-SUFFIX,ads.example,REJECT",
	}, "\n")
	parsed, normalized := parseCustomSubscriptionRules(customText)
	if len(parsed) != 5 || !strings.Contains(normalized, "DOMAIN-SUFFIX,openai.com,PROXY") {
		t.Fatalf("unexpected parsed custom rules: len=%d norm=%q", len(parsed), normalized)
	}
	if err := Attempt(func() { parseCustomSubscriptionRules("INVALID-RULE,foo,PROXY") }); err == nil {
		t.Fatal("expected invalid custom rule kind to fail")
	}
	if err := Attempt(func() { parseCustomSubscriptionRules("IP-CIDR,not-a-cidr,DIRECT") }); err == nil {
		t.Fatal("expected invalid CIDR to fail")
	}

	endpoints := []M{
		{
			"node_id": "node_hk", "node_name": "香港 01", "region": "hk", "inbound_id": "inb_anytls",
			"tag": "anytls-in", "protocol": "anytls", "server": "hk.example.invalid", "port": 5443,
			"sni": "hk.example.invalid", "password": "secret-anytls-password-1234", "alpn": []string{"h2"},
			"naming_mode": "node_name",
		},
	}
	files, _ := renderSubscriptions(endpoints, "balanced", customText)
	var clashDoc M
	if err := yaml.Unmarshal([]byte(files["clash.yaml"]), &clashDoc); err != nil {
		t.Fatalf("clash.yaml unmarshal failed: %v", err)
	}
	clashRules := stringsOf(clashDoc["rules"])
	if !contains(clashRules, "DOMAIN-SUFFIX,openai.com,🚀 节点选择") || !contains(clashRules, "DOMAIN-SUFFIX,ads.example,REJECT") {
		t.Fatalf("expected custom rules in clash.yaml, got %v", clashRules)
	}
	var sbDoc M
	if err := json.Unmarshal([]byte(files["sing-box-profile.json"]), &sbDoc); err != nil {
		t.Fatalf("sing-box-profile.json unmarshal failed: %v", err)
	}
	sbJSON := files["sing-box-profile.json"]
	if !strings.Contains(sbJSON, `"openai.com"`) || !strings.Contains(sbJSON, `"action": "reject"`) || !strings.Contains(sbJSON, `"198.51.100.0/24"`) {
		t.Fatalf("expected custom rules in sing-box-profile.json, got %s", sbJSON)
	}

	// 2. Provision user and validate OpenAPI responses for v0.20.0 routes.
	created := c.CreateUser("admin", "v20-create-user-0001", CreateUser{DisplayName: "门户测试<用户>", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "10737418240", QuotaResetDay: 15}, nil)
	for w.Step() {
	}
	var userID string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		userID = str(d.Value("SELECT user_id FROM operations WHERE id=?", created["operation_id"]))
	})

	apiHandler := AdminOnlyAPI(c)
	loginReq := httptest.NewRequest(http.MethodPost, "/api/v1/session", bytes.NewReader(canonical(M{"login_name": "admin", "password": "only-a-test-password"})))
	loginReq.Header.Set("Content-Type", "application/json")
	loginReq.Header.Set("Origin", "https://admin.test")
	loginRec := httptest.NewRecorder()
	apiHandler.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != 200 {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	csrf := str(object(loginRec.Body.Bytes())["csrf_token"])
	cookie := loginRec.Result().Cookies()[0]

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
		req.AddCookie(cookie)
		req.Header.Set("Origin", "https://admin.test")
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if method != http.MethodGet {
			req.Header.Set("X-CSRF-Token", csrf)
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		rec := httptest.NewRecorder()
		apiHandler.ServeHTTP(rec, req)
		return rec
	}

	// Save custom rules via notification settings API
	notifObj := validateOpenAPI("/api/v1/settings/notifications", "post",
		callAPI("POST", "/api/v1/settings/notifications", M{"subscription_custom_rules": customText}, "v20-save-rules-0001"))
	if !strings.Contains(str(notifObj["subscription_custom_rules"]), "DOMAIN-SUFFIX,openai.com,PROXY") {
		t.Fatalf("expected persisted subscription_custom_rules, got %#v", notifObj)
	}

	// SubscriptionLink exposes portal_url
	linkObj := validateOpenAPI("/api/v1/users/{user_id}/subscription-link", "post",
		callAPI("POST", "/api/v1/users/"+userID+"/subscription-link", nil, "v20-sub-link-0001"))
	portalURL := str(linkObj["portal_url"])
	if !strings.HasSuffix(portalURL, "/portal") {
		t.Fatalf("expected portal_url ending in /portal, got %q", portalURL)
	}

	// Public portal endpoint returns XSS-escaped HTML, blocks crawlers, 404s on invalid token
	var tok string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		tok = str(c.Vault.Decrypt(str(d.Value("SELECT token_ciphertext FROM subscriptions WHERE user_id=?", userID))))
	})
	pubHandler := PublicAPIWithOptions(c.Public, nil)

	pReq := httptest.NewRequest("GET", "/s/"+tok+"/portal", nil)
	pReq.Host = "sub.example.invalid"
	pRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(pRec, pReq)
	if pRec.Code != 200 || !strings.Contains(pRec.Header().Get("Content-Type"), "text/html") {
		t.Fatalf("expected 200 text/html for portal, got %d %q", pRec.Code, pRec.Header().Get("Content-Type"))
	}
	bodyHTML := pRec.Body.String()
	if !strings.Contains(bodyHTML, "门户测试&lt;用户&gt;") || !strings.Contains(bodyHTML, "每月 15 日重置") {
		t.Fatalf("expected escaped user name and reset day in portal HTML, got len=%d", len(bodyHTML))
	}

	botReq := httptest.NewRequest("GET", "/s/"+tok+"/portal", nil)
	botReq.Header.Set("User-Agent", "TelegramBot (like TwitterBot)")
	botRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(botRec, botReq)
	if botRec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for crawler on portal, got %d", botRec.Code)
	}

	missReq := httptest.NewRequest("GET", "/s/"+strings.Repeat("z", 48)+"/portal", nil)
	missRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown portal token, got %d", missRec.Code)
	}

	// System health + storage retention + storage compact
	healthObj := validateOpenAPI("/api/v1/system/health", "get",
		callAPI("GET", "/api/v1/system/health", nil, ""))
	storageObj := mapping(healthObj["storage"])
	if integer(storageObj["connection_retention_days"]) != int64(DefaultSettings().ConnectionRetentionDays) {
		t.Fatalf("expected default connection_retention_days=%d, got %#v", DefaultSettings().ConnectionRetentionDays, storageObj)
	}

	retObj := validateOpenAPI("/api/v1/system/storage/retention", "post",
		callAPI("POST", "/api/v1/system/storage/retention", M{"connection_retention_days": 30}, "v20-storage-ret-0001"))
	if integer(retObj["connection_retention_days"]) != 30 {
		t.Fatalf("expected connection_retention_days=30, got %#v", retObj)
	}

	badRet := callAPI("POST", "/api/v1/system/storage/retention", M{"connection_retention_days": 3}, "v20-storage-ret-bad1")
	if badRet.Code != 422 {
		t.Fatalf("expected 422 for retention < 7, got %d", badRet.Code)
	}

	compObj := validateOpenAPI("/api/v1/system/storage/compact", "post",
		callAPI("POST", "/api/v1/system/storage/compact", nil, "v20-storage-comp-0001"))
	if integer(compObj["connection_retention_days"]) != 30 {
		t.Fatalf("expected compact result to reflect retention=30, got %#v", compObj)
	}
}
