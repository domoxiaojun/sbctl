package sbctl

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"go.yaml.in/yaml/v3"

	"sbctl/contracts"
)

func TestPhase4GroupManagementRoutesFiveInOneAndContracts(t *testing.T) {
	c := testControl(t)
	c.Register(M{
		"id":            "node_sg",
		"name":          "新加坡",
		"region":        "sg",
		"location":      "新加坡",
		"connection":    M{"address": "100.70.0.3"},
		"endpoints":     []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: "sg.test", Port: 443, SNI: "sg.test"}, {Protocol: "tuic", Tag: "tuic-in", Server: "sg.test", Port: 443, SNI: "sg.test"}},
		"template_hash": strings.Repeat("a", 64),
		"image_digest":  "sha256:" + strings.Repeat("b", 64),
		"group_id":      "grp_sg",
		"group_name":    "新加坡",
	})
	markTestEndpointsVerified(c)
	w := NewWorker(c, &fakeTransport{})

	expAt := time.Now().UTC().Add(48 * time.Hour).Format(time.RFC3339)
	c.CreateUser("admin", "phase4-u-create1", CreateUser{
		DisplayName:     "全生态用户",
		Note:            "测试五合一与路由",
		GroupIDs:        []string{"grp_hk"},
		ExpiresAt:       &expAt,
		QuotaLimitBytes: "21474836480",
	}, nil)
	w.Step()
	uid := str(Views{c.Settings}.Users()[0]["id"])

	// 1. 多分组 SaveGroup 添加 node_sg 到 grp_hk，自动增发凭据；再移除 node_sg，自动撤销；验证 GROUP_IN_USE 保护
	resAdd := c.SaveGroup("admin", "phase4-grp-add-001", SaveGroupInput{ID: "grp_hk", Name: "香港优选", NodeIDs: []string{"node_hk", "node_sg"}})
	if integer(resAdd["reconciled_users"]) != 1 {
		t.Fatalf("expected 1 reconciled user after adding node_sg to grp_hk: %v", resAdd)
	}
	w.Step()
	if integer((Views{c.Settings}).User(uid)["node_count"]) != 2 {
		t.Fatalf("expected user node_count=2 after SaveGroup add, got %v", (Views{c.Settings}).User(uid))
	}

	resRem := c.SaveGroup("admin", "phase4-grp-rem-001", SaveGroupInput{ID: "grp_hk", Name: "香港优选", NodeIDs: []string{"node_hk"}})
	if integer(resRem["reconciled_users"]) != 1 {
		t.Fatalf("expected 1 reconciled user after removing node_sg from grp_hk: %v", resRem)
	}
	w.Step()
	if integer((Views{c.Settings}).User(uid)["node_count"]) != 1 {
		t.Fatalf("expected user node_count=1 after SaveGroup remove, got %v", (Views{c.Settings}).User(uid))
	}
	expectFault(t, "GROUP_IN_USE", func() { c.DeleteGroup("admin", "grp_hk") })
	c.SaveGroup("admin", "phase4-grp-tmp-001", SaveGroupInput{ID: "grp_tmp", Name: "临时组", NodeIDs: []string{"node_sg"}})
	if del := c.DeleteGroup("admin", "grp_tmp"); del["deleted"] != true {
		t.Fatalf("expected temp group deleted: %v", del)
	}

	// 2. 配置中转路由覆盖并刷新五合一订阅
	routesRes := c.SaveNodeRoutes("admin", "phase4-routes-001", "node_hk", SaveNodeRoutesInput{
		Routes: []NodeRouteItem{{
			InboundID:      "*",
			RouteLabel:     "香港IEPL专线",
			ServerOverride: "hk-iepl.example.net",
			PortOverride:   8443,
		}},
	})
	if len(routesRes["routes"].([]M)) != 1 {
		t.Fatalf("unexpected routes saved: %v", routesRes)
	}
	links := c.SubscriptionLink("admin", "phase4-sub-link1", uid)
	token := strings.Split(str(links["url"]), "/")[4]
	if str(links["adaptive_url"]) != c.Settings.PublicBaseURL+"/s/"+token || !strings.HasSuffix(str(links["singbox_url"]), "/sing-box.json") || !strings.HasSuffix(str(links["v2ray_url"]), "/v2ray.txt") || !strings.HasSuffix(str(links["proxies_url"]), "/proxies.yaml") {
		t.Fatalf("unexpected 5-in-1 subscription links: %v", links)
	}

	// 验证全部 5 个文件内容均生效了中转覆盖域名、端口与节点名
	surgeBody := string(c.Public.Read(token, "surge.conf"))
	if !strings.Contains(surgeBody, "香港IEPL专线") || !strings.Contains(surgeBody, "hk-iepl.example.net, 8443") {
		t.Fatalf("surge route override missing: %s", surgeBody)
	}
	var proxiesDoc M
	check(yaml.Unmarshal(c.Public.Read(token, "proxies.yaml"), &proxiesDoc))
	if len(array(proxiesDoc["proxies"])) != 2 {
		t.Fatalf("expected 2 proxies in proxies.yaml: %v", proxiesDoc)
	}
	var sbDoc M
	check(json.Unmarshal(c.Public.Read(token, "sing-box.json"), &sbDoc))
	if len(array(sbDoc["outbounds"])) != 2 || sbDoc["route"] != nil {
		t.Fatalf("invalid sing-box.json nodelist: %v", sbDoc)
	}
	v2raw, err := base64.StdEncoding.DecodeString(string(c.Public.Read(token, "v2ray.txt")))
	check(err)
	if !strings.Contains(string(v2raw), "hk-iepl.example.net:8443") {
		t.Fatalf("expected overridden host:port in decoded v2ray.txt, got: %s", string(v2raw))
	}

	// 3. 验证 PublicAPI UA 自适应协商、Subscription-Userinfo、爬虫 UA 拦截及访问审计
	pubSrv := httptest.NewServer(PublicAPI(c.Settings.PublicDir))
	defer pubSrv.Close()

	reqSurge, _ := http.NewRequest("GET", pubSrv.URL+"/s/"+token, nil)
	reqSurge.Header.Set("User-Agent", "Surge/3000")
	respSurge, err := http.DefaultClient.Do(reqSurge)
	check(err)
	bodySurge, _ := io.ReadAll(respSurge.Body)
	respSurge.Body.Close()
	if respSurge.StatusCode != 200 || !strings.Contains(string(bodySurge), "= anytls") || strings.Contains(string(bodySurge), "[Proxy Group]") {
		t.Fatalf("UA negotiation for Surge failed: %d %s", respSurge.StatusCode, string(bodySurge))
	}
	if respSurge.Header.Get("Profile-Update-Interval") != "24" {
		t.Fatalf("missing Profile-Update-Interval header: %q", respSurge.Header.Get("Profile-Update-Interval"))
	}
	uiHeader := respSurge.Header.Get("Subscription-Userinfo")
	if !strings.Contains(uiHeader, "total=21474836480") || !strings.Contains(uiHeader, "expire=") {
		t.Fatalf("missing Subscription-Userinfo header: %q", uiHeader)
	}

	reqSB, _ := http.NewRequest("GET", pubSrv.URL+"/s/"+token, nil)
	reqSB.Header.Set("User-Agent", "sing-box 1.11.0")
	respSB, err := http.DefaultClient.Do(reqSB)
	check(err)
	respSB.Body.Close()
	if respSB.StatusCode != 200 || !strings.Contains(respSB.Header.Get("Content-Type"), "application/json") {
		t.Fatalf("UA negotiation for sing-box failed: %d %s", respSB.StatusCode, respSB.Header.Get("Content-Type"))
	}

	reqBot, _ := http.NewRequest("GET", pubSrv.URL+"/s/"+token, nil)
	reqBot.Header.Set("User-Agent", "TelegramBot (like TwitterBot)")
	respBot, err := http.DefaultClient.Do(reqBot)
	check(err)
	respBot.Body.Close()
	if respBot.StatusCode != 403 {
		t.Fatalf("expected 403 for bot UA, got %d", respBot.StatusCode)
	}

	accessReport := c.SubscriptionAccess(uid)
	if integer(accessReport["blocked_count"]) != 1 || integer(accessReport["unique_ips_24h"]) < 1 || len(accessReport["items"].([]M)) != 3 {
		t.Fatalf("unexpected subscription access report: %v", accessReport)
	}

	// 4. OpenAPI jsonschema/v6 全新管理路由契约校验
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

	validate("/api/v1/nodes/{id}/billing/history", "get", callAPI("GET", "/api/v1/nodes/node_hk/billing/history?cycles=4", nil, "", "", ""))
	validate("/api/v1/nodes/{id}/routes", "get", callAPI("GET", "/api/v1/nodes/node_hk/routes", nil, "", "", ""))
	validate("/api/v1/nodes/{id}/routes", "post", callAPI("POST", "/api/v1/nodes/node_hk/routes", SaveNodeRoutesInput{Routes: []NodeRouteItem{{InboundID: "*", RouteLabel: "香港直连", ServerOverride: "", PortOverride: 0}}}, "https://admin.test", csrf, "api-routes-contract-01"))
	validate("/api/v1/groups", "post", callAPI("POST", "/api/v1/groups", SaveGroupInput{ID: "grp_contract", Name: "契约测试组", NodeIDs: []string{"node_sg"}}, "https://admin.test", csrf, "api-groups-contract-01"))
	validate("/api/v1/groups/{id}", "delete", callAPI("DELETE", "/api/v1/groups/grp_contract", nil, "https://admin.test", csrf, ""))
	validate("/api/v1/users/{id}/subscription-access", "get", callAPI("GET", "/api/v1/users/"+uid+"/subscription-access", nil, "", "", ""))
}

func int64Ptr(v int64) *int64 { return &v }
func strPtr(v string) *string { return &v }
