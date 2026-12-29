package sbctl

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"time"
)

// Acceptance exercises a live deployment using a dedicated, finally-disabled
// identity. Tokens and credentials are never printed or included in the report.
func Acceptance(args []string) {
	f := argsFor("acceptance", args)
	base := f.String("base-url", "http://127.0.0.1:18100", "")
	public := f.String("public-url", "http://127.0.0.1:18101", "")
	originURL := f.String("origin", "https://sbctl.example.com", "")
	passwordFile := f.String("password-file", "/opt/sbctl/config/admin.initial", "")
	group := f.String("group", "grp_hk", "")
	lifecycle := f.Bool("lifecycle", false, "verify re-enablement and grant preview using the same test identity")
	deployment := f.String("deployment-evidence", "", "optional local JSON from operator inspection; never substitutes for proof")
	report := f.String("report", "/tmp/sbctl-go-acceptance.json", "")
	parsed(f, args, 0)
	startedAt, runID := now(), identifier("run")
	var operatorEvidence []byte
	if *deployment != "" {
		// Optional evidence must not make cleanup of the live test depend on a file.
		_ = Attempt(func() {
			handle, err := os.Open(*deployment)
			check(err)
			defer handle.Close()
			data, err := io.ReadAll(io.LimitReader(handle, 16385))
			check(err)
			if len(data) <= 16384 {
				operatorEvidence = data
			}
		})
	}
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error { return http.ErrUseLastResponse },
	}
	session, csrf := "", ""
	callContext := func(ctx context.Context, method, path string, body any, key string) (int, M) {
		var input io.Reader
		if body != nil {
			input = bytes.NewReader(canonical(body))
		}
		req, e := http.NewRequestWithContext(ctx, method, strings.TrimRight(*base, "/")+"/api/v1"+path, input)
		if e != nil {
			fail("ACCEPTANCE_API", "验收管理地址无效", 503)
		}
		req.Header.Set("Origin", *originURL)
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		if session != "" {
			req.AddCookie(&http.Cookie{Name: CookieName, Value: session})
			req.Header.Set("X-CSRF-Token", csrf)
		}
		resp, e := client.Do(req)
		if e != nil {
			fail("ACCEPTANCE_API", "无法访问验收管理接口", 503)
		}
		defer resp.Body.Close()
		for _, c := range resp.Cookies() {
			if c.Name == CookieName {
				session = c.Value
			}
		}
		data, e := io.ReadAll(io.LimitReader(resp.Body, MaxDocument))
		check(e)
		if resp.StatusCode == 204 {
			return 204, M{}
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			fail("ACCEPTANCE_API", fmt.Sprintf("验收管理接口返回 %d", resp.StatusCode), 503)
		}
		return resp.StatusCode, object(data)
	}
	call := func(method, path string, body any, key string) (int, M) {
		return callContext(context.Background(), method, path, body, key)
	}
	_, login := call("POST", "/session", M{"login_name": "admin", "password": strings.TrimSpace(string(read(*passwordFile)))}, "")
	csrf = str(login["csrf_token"])
	defer func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = Attempt(func() { callContext(ctx, "DELETE", "/session", nil, "") })
	}()
	call("GET", "/session", nil, "")
	controllerVersion := func() string {
		info := M{}
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if Attempt(func() { _, info = callContext(ctx, "GET", "/system/health", nil, "") }) != nil {
			return ""
		}
		return acceptanceVersion(str(info["version"]))
	}
	versionBefore := controllerVersion()
	_, baseline := call("GET", "/traffic?scope=inbounds", nil, "")
	mutations := acceptanceMutations{createKey: token(24)}
	defer func() {
		if mutations.revokeVerified {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
		defer cancel()
		if err := mutations.cleanup(ctx, callContext); err != nil {
			fmt.Fprintf(os.Stderr, "ACCEPTANCE_CLEANUP_INCOMPLETE: 未确认验收账号及全部节点撤销回执；请在控制台核对。user_id=%q create_operation=%q revoke_operation=%q\n", mutations.userID, mutations.createOperation, mutations.revokeOperation)
		} else {
			fmt.Fprintln(os.Stderr, "ACCEPTANCE_CLEANUP_VERIFIED: 验收账号及订阅已撤销。")
		}
	}()
	_, created := call("POST", "/users", CreateUser{DisplayName: "Go 功能验收", Note: "验证节点流量后禁用", GroupIDs: []string{*group}}, mutations.createKey)
	mutations.createOperation = acceptanceOperationID(created)
	wait := func(id string) M {
		if !acceptanceID(id, "op") {
			fail("ACCEPTANCE_OPERATION", "验收操作未返回系统生成的编号", 503)
		}
		deadline := time.Now().Add(150 * time.Second)
		for {
			_, op := call("GET", "/operations/"+id, nil, "")
			if op["id"] != id || op["user_id"] != mutations.userID {
				fail("ACCEPTANCE_IDENTITY", "验收操作与本次临时账号不匹配", 503)
			}
			if op["state"] == "completed" {
				return op
			}
			if contains([]string{"failed", "superseded"}, str(op["state"])) || time.Now().After(deadline) {
				fail("ACCEPTANCE_OPERATION", "节点操作未完成验收", 503)
			}
			time.Sleep(time.Second)
		}
	}
	mutations.identify(call)
	userID := mutations.userID
	op := wait(mutations.createOperation)
	if op["kind"] != "create_user" || op["subscription_state"] != "published" || len(array(op["targets"])) == 0 {
		fail("ACCEPTANCE_OPERATION", "本次验收未收到创建或订阅发布的完整回执", 503)
	}
	disable := func(rev int64, reason string, expected []any) M {
		mutations.revokeKey = token(24)
		_, dis := call("POST", "/users/"+userID+"/disable", DisableUser{&rev, reason}, mutations.revokeKey)
		mutations.revokeOperation = acceptanceOperationID(dis)
		revoke := wait(mutations.revokeOperation)
		if !acceptanceRevokeVerified(revoke, userID) || !acceptanceTargetsCover(array(revoke["targets"]), expected) {
			fail("ACCEPTANCE_REVOCATION", "未确认验收账号的节点及订阅撤销回执", 503)
		}
		mutations.revokeVerified = true
		return revoke
	}
	_, u := call("GET", "/users/"+userID, nil, "")
	_, links := call("POST", "/users/"+userID+"/subscription-link", nil, token(24))
	fetch := func(raw string) int { return acceptanceSubscriptionStatus(client, *public, raw) }
	for _, key := range []string{"url", "mihomo_url"} {
		if fetch(str(links[key])) != 200 {
			fail("ACCEPTANCE_SUBSCRIPTION", "订阅下载失败")
		}
	}
	telemetryDeadline := time.Now().Add(60 * time.Second)
	var verifiedTraffic M
	for {
		_, observed := call("GET", "/traffic?scope=inbounds", nil, "")
		_, measured := call("GET", "/users/"+userID, nil, "")
		if evidence := acceptanceTrafficEvidence(observed, baseline, array(op["targets"]), measured, userID); evidence != nil {
			verifiedTraffic = evidence
			break
		}
		if time.Now().After(telemetryDeadline) {
			fail("ACCEPTANCE_TELEMETRY", "未同时观察到各授权节点的新入口采样和本次独立验收账号的双向账本流量", 503)
		}
		time.Sleep(time.Second)
	}
	if u["id"] != userID {
		fail("ACCEPTANCE_IDENTITY", "未核对本次临时账号，拒绝撤销", 503)
	}
	revoke := disable(integer(u["revision"]), "验收结束", array(op["targets"]))
	for _, key := range []string{"url", "mihomo_url"} {
		if fetch(str(links[key])) != 404 {
			fail("ACCEPTANCE_REVOCATION", "禁用后订阅仍可下载")
		}
	}
	lifecycleResult := M{"tested": false}
	if *lifecycle {
		_, beforeEnable := call("GET", "/users/"+userID, nil, "")
		enableRevision := integer(beforeEnable["revision"])
		key := token(24)
		input := EnableUser{&enableRevision, "验收重新启用"}
		// Treat a lost enable response as possibly committed, not as proof that
		// the prior revocation still holds.
		mutations.revokeVerified = false
		mutations.enableKey = key
		mutations.revokeKey, mutations.revokeOperation = "", ""
		_, accepted := call("POST", "/users/"+userID+"/enable", input, key)
		_, replay := call("POST", "/users/"+userID+"/enable", input, key)
		_, recovered := call("GET", "/requests/"+key, nil, "")
		if digest(accepted) != digest(replay) || digest(accepted) != digest(recovered) {
			fail("ACCEPTANCE_IDEMPOTENCY", "重新启用的重试或请求恢复返回不同操作")
		}
		enabled := wait(str(accepted["operation_id"]))
		_, active := call("GET", "/users/"+userID, nil, "")
		if enabled["kind"] != "enable_user" || active["id"] != userID || active["created_at"] != beforeEnable["created_at"] || active["status"] != "active" {
			fail("ACCEPTANCE_IDENTITY", "重新启用未保留身份")
		}
		_, newLinks := call("POST", "/users/"+userID+"/subscription-link", nil, token(24))
		for _, name := range []string{"url", "mihomo_url"} {
			if newLinks[name] == links[name] || fetch(str(links[name])) != 404 || fetch(str(newLinks[name])) != 200 {
				fail("ACCEPTANCE_REENABLE", "重新启用后的新旧订阅状态不正确")
			}
		}
		grantRevision := integer(active["revision"])
		_, preview := call("POST", "/users/"+userID+"/grants/preview", GrantSelection{Revision: &grantRevision, GroupIDs: []string{*group}}, "")
		if boolean(preview["changed"]) || len(array(preview["added"])) != 0 || len(array(preview["removed"])) != 0 || len(array(preview["retained"])) != len(array(enabled["targets"])) {
			fail("ACCEPTANCE_GRANTS", "当前节点组预览与已验证授权不一致")
		}
		final := disable(grantRevision, "验收清理", array(enabled["targets"]))
		for _, name := range []string{"url", "mihomo_url"} {
			if fetch(str(newLinks[name])) != 404 {
				fail("ACCEPTANCE_REVOCATION", "验收清理后新订阅仍可下载")
			}
		}
		lifecycleResult = M{"tested": true, "enable_operation": enabled["id"], "enable_state": enabled["state"], "final_disable_operation": final["id"], "final_disable_state": final["state"], "identity_preserved": true, "history_preserved_tested": false, "idempotent_recovery": true, "old_subscriptions": "404", "new_subscriptions": "200_then_404", "grant_preview": M{"changed": false, "retained_count": len(array(preview["retained"]))}, "cross_node_grant_changes_tested": false}
	}
	ids := map[string]bool{}
	for _, raw := range array(op["targets"]) {
		ids[str(mapping(raw)["node_id"])] = true
	}
	nodeIDs := []string{}
	for id := range ids {
		nodeIDs = append(nodeIDs, id)
	}
	slices.Sort(nodeIDs)
	aliases := map[string]string{}
	for i, id := range nodeIDs {
		aliases[id] = fmt.Sprintf("node-%02d", i+1)
	}
	nodeTargets := []M{}
	for _, raw := range array(revoke["targets"]) {
		if alias := aliases[str(mapping(raw)["node_id"])]; alias != "" {
			nodeTargets = append(nodeTargets, M{"node_id": alias, "state": "verified"})
		}
	}
	for _, node := range verifiedTraffic["nodes"].([]M) {
		node["id"] = aliases[str(node["id"])]
	}
	build, _ := debug.ReadBuildInfo()
	result := M{
		"schema_version": 2, "run_id": runID, "started_at": startedAt, "checked_at": now(),
		"language": "go", "version": Version,
		"login": "passed", "create_operation": "completed", "disable_operation": "completed",
		"operations":    M{"create": str(op["id"]), "disable": str(revoke["id"])},
		"subscriptions": "downloaded_then_404", "node_targets": nodeTargets, "nodes": verifiedTraffic["nodes"],
		"test_user": userID, "verified_traffic": verifiedTraffic, "lifecycle": lifecycleResult,
		"build":                    acceptanceBuildEvidence(build, versionBefore, controllerVersion(), aliases, operatorEvidence),
		"client_transfer_verified": false,
	}
	check(os.MkdirAll(filepath.Dir(*report), 0700))
	atomicWrite(*report, canonical(result), 0600)
	emit(result)
}
