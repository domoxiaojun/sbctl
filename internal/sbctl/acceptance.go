package sbctl

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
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
	report := f.String("report", "/tmp/sbctl-go-acceptance.json", "")
	parsed(f, args, 0)
	client := &http.Client{Timeout: 15 * time.Second}
	session, csrf := "", ""
	callContext := func(ctx context.Context, method, path string, body any, key string) (int, M) {
		var input io.Reader
		if body != nil {
			input = bytes.NewReader(canonical(body))
		}
		req, e := http.NewRequestWithContext(ctx, method, strings.TrimRight(*base, "/")+"/api/v1"+path, input)
		check(e)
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
		check(e)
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
			fail("ACCEPTANCE_API", fmt.Sprintf("验收接口 %s 返回 %d", path, resp.StatusCode), 503)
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
		deadline := time.Now().Add(150 * time.Second)
		for {
			_, op := call("GET", "/operations/"+id, nil, "")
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
	disable := func(rev int64, reason string) M {
		mutations.revokeKey = token(24)
		_, dis := call("POST", "/users/"+userID+"/disable", DisableUser{&rev, reason}, mutations.revokeKey)
		mutations.revokeOperation = acceptanceOperationID(dis)
		revoke := wait(mutations.revokeOperation)
		if !acceptanceRevokeVerified(revoke, userID) {
			fail("ACCEPTANCE_REVOCATION", "未确认验收账号的节点及订阅撤销回执", 503)
		}
		mutations.revokeVerified = true
		return revoke
	}
	_, u := call("GET", "/users/"+userID, nil, "")
	_, links := call("POST", "/users/"+userID+"/subscription-link", nil, token(24))
	fetch := func(raw string) int {
		parsed, e := url.Parse(raw)
		check(e)
		resp, e := client.Get(strings.TrimRight(*public, "/") + parsed.EscapedPath())
		check(e)
		defer resp.Body.Close()
		_, e = io.Copy(io.Discard, io.LimitReader(resp.Body, MaxDocument))
		check(e)
		return resp.StatusCode
	}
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
	revoke := disable(integer(u["revision"]), "验收结束")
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
		if active["id"] != userID || active["created_at"] != beforeEnable["created_at"] || active["status"] != "active" {
			fail("ACCEPTANCE_IDENTITY", "重新启用未保留身份")
		}
		_, newLinks := call("POST", "/users/"+userID+"/subscription-link", nil, token(24))
		for _, name := range []string{"url", "mihomo_url"} {
			if newLinks[name] == links[name] || fetch(str(links[name])) != 404 || fetch(str(newLinks[name])) != 200 {
				fail("ACCEPTANCE_REENABLE", "重新启用后的新旧订阅状态不正确")
			}
		}
		grantRevision := integer(active["revision"])
		_, preview := call("POST", "/users/"+userID+"/grants/preview", GrantSelection{&grantRevision, []string{*group}}, "")
		if boolean(preview["changed"]) || len(array(preview["added"])) != 0 || len(array(preview["removed"])) != 0 || len(array(preview["retained"])) != len(array(enabled["targets"])) {
			fail("ACCEPTANCE_GRANTS", "当前节点组预览与已验证授权不一致")
		}
		final := disable(grantRevision, "验收清理")
		for _, name := range []string{"url", "mihomo_url"} {
			if fetch(str(newLinks[name])) != 404 {
				fail("ACCEPTANCE_REVOCATION", "验收清理后新订阅仍可下载")
			}
		}
		lifecycleResult = M{"tested": true, "enable_operation": enabled["id"], "enable_state": enabled["state"], "final_disable_operation": final["id"], "final_disable_state": final["state"], "identity_preserved": true, "history_preserved_tested": false, "idempotent_recovery": true, "old_subscriptions": "404", "new_subscriptions": "200_then_404", "grant_preview": M{"changed": preview["changed"], "retained_count": len(array(preview["retained"]))}, "cross_node_grant_changes_tested": false}
	}
	nodeTargets := []M{}
	for _, raw := range array(revoke["targets"]) {
		nodeTargets = append(nodeTargets, pick(mapping(raw), "node_id", "state"))
	}
	result := M{"checked_at": now(), "language": "go", "version": Version, "login": "passed", "create_operation": op["state"], "disable_operation": revoke["state"], "subscriptions": "downloaded_then_404", "node_targets": nodeTargets, "nodes": verifiedTraffic["nodes"], "test_user": userID, "verified_traffic": verifiedTraffic, "lifecycle": lifecycleResult}
	check(os.MkdirAll(filepath.Dir(*report), 0700))
	atomicWrite(*report, canonical(result), 0600)
	emit(result)
}

type acceptanceCall func(method, path string, body any, key string) (int, M)

type acceptanceMutations struct {
	createKey, createOperation, userID    string
	enableKey, revokeKey, revokeOperation string
	revokeVerified                        bool
}

func acceptanceOperationID(response M) string {
	id := str(response["operation_id"])
	if !strings.HasPrefix(id, "op_") || !identityRE.MatchString(id) {
		fail("ACCEPTANCE_OPERATION", "验收操作未返回可核对的编号", 503)
	}
	return id
}

func (m *acceptanceMutations) identify(call acceptanceCall) {
	if m.userID != "" {
		return
	}
	if m.createOperation == "" {
		_, ack := call("GET", "/requests/"+m.createKey, nil, "")
		m.createOperation = acceptanceOperationID(ack)
	}
	_, op := call("GET", "/operations/"+m.createOperation, nil, "")
	uid := str(op["user_id"])
	if op["id"] != m.createOperation || op["kind"] != "create_user" || !strings.HasPrefix(uid, "usr_") || !identityRE.MatchString(uid) {
		fail("ACCEPTANCE_IDENTITY", "无法确认操作属于本次验收，未修改其他账号", 503)
	}
	m.userID = uid
}

// A timed-out mutation might still commit just after the client loses its
// response. Retry only reads of the same saved key/operation, within the
// shared cleanup deadline. Never create a second identity during cleanup.
func retryAcceptanceLookup(ctx context.Context, fn func()) error {
	var err error
	for i := 0; i < 4; i++ {
		if err = Attempt(fn); err == nil {
			return nil
		}
		if i == 3 || stopped(ctx, 250*time.Millisecond) {
			break
		}
	}
	return err
}

func (m *acceptanceMutations) cleanup(ctx context.Context, callContext func(context.Context, string, string, any, string) (int, M)) error {
	call := func(method, path string, body any, key string) (int, M) {
		return callContext(ctx, method, path, body, key)
	}
	return Attempt(func() {
		check(retryAcceptanceLookup(ctx, func() { m.identify(call) }))
		if m.revokeOperation == "" {
			if m.revokeKey == "" {
				_, u := call("GET", "/users/"+m.userID, nil, "")
				if u["status"] == "disabled" && m.enableKey != "" {
					// The last enable may have committed after its response
					// was lost. Confirm its receipt before re-reading status.
					check(retryAcceptanceLookup(ctx, func() {
						_, ack := call("GET", "/requests/"+m.enableKey, nil, "")
						_ = acceptanceOperationID(ack)
					}))
					_, u = call("GET", "/users/"+m.userID, nil, "")
				}
				rev, err := strconv.ParseInt(str(u["revision"]), 10, 64)
				if u["id"] != m.userID || u["status"] == "disabled" || err != nil || rev < 0 {
					fail("ACCEPTANCE_REVOCATION", "未找到本次验收对应的撤销操作", 503)
				}
				m.revokeKey = token(24)
				// If the disable was accepted but its response was lost, recover
				// the operation by its exact key rather than issuing a new write.
				_ = Attempt(func() {
					_, ack := call("POST", "/users/"+m.userID+"/disable", DisableUser{&rev, "验收清理"}, m.revokeKey)
					m.revokeOperation = acceptanceOperationID(ack)
				})
			}
			if m.revokeOperation == "" {
				check(retryAcceptanceLookup(ctx, func() {
					_, ack := call("GET", "/requests/"+m.revokeKey, nil, "")
					m.revokeOperation = acceptanceOperationID(ack)
				}))
			}
		}
		for {
			_, revoke := call("GET", "/operations/"+m.revokeOperation, nil, "")
			if revoke["id"] != m.revokeOperation || revoke["user_id"] != m.userID || revoke["kind"] != "disable_user" ||
				contains([]string{"failed", "superseded", "partial"}, str(revoke["state"])) {
				break
			}
			if acceptanceRevokeVerified(revoke, m.userID) {
				m.revokeVerified = true
				return
			}
			if stopped(ctx, 250*time.Millisecond) {
				break
			}
		}
		fail("ACCEPTANCE_REVOCATION", "尚未确认全部撤销回执", 503)
	})
}

func acceptanceRevokeVerified(op M, userID string) bool {
	if op["kind"] != "disable_user" || op["user_id"] != userID || op["state"] != "completed" || op["subscription_state"] != "revoked" {
		return false
	}
	for _, raw := range array(op["targets"]) {
		if mapping(raw)["state"] != "verified" {
			return false
		}
	}
	return true
}

func acceptanceTrafficEvidence(report, baseline M, targets []any, measured M, userID string) M {
	// Inbound counters can rise due to unrelated traffic. The fresh, never
	// reused test UID must also have an actual managed-user ledger increment.
	up, down := str(measured["quota_upload_bytes"]), str(measured["quota_download_bytes"])
	state := str(measured["quota_state"])
	if measured["id"] != userID || state == "" || state == "unknown" ||
		bytesInt(up).Sign() <= 0 || bytesInt(down).Sign() <= 0 ||
		!acceptanceTrafficReady(report, baseline, targets) {
		return nil
	}
	nodes := []M{}
	for _, raw := range targets {
		id := str(mapping(raw)["node_id"])
		for _, item := range array(report["nodes"]) {
			n := mapping(item)
			if n["id"] == id {
				nodes = append(nodes, M{"id": id, "quality": pick(mapping(n["quality"]), "freshness", "sampled_at")})
				break
			}
		}
	}
	return M{
		"nodes":               nodes,
		"node_evidence_scope": "managed_inbound_aggregate",
		"test_user_evidence":  M{"scope": "fleet_aggregate", "upload_bytes": up, "download_bytes": down},
	}
}

func acceptanceTrafficReady(report, baseline M, targets []any) bool {
	if len(targets) == 0 {
		return false
	}
	findNode := func(doc M, id string) M {
		for _, raw := range array(doc["nodes"]) {
			if node := mapping(raw); str(node["id"]) == id {
				return node
			}
		}
		return M{}
	}
	for _, raw := range targets {
		id := str(mapping(raw)["node_id"])
		node, old := findNode(report, id), findNode(baseline, id)
		quality := mapping(node["quality"])
		if quality["freshness"] != "current" || quality["sampled_at"] == nil || str(quality["sampled_at"]) <= str(mapping(old["quality"])["sampled_at"]) {
			return false
		}
		ready := false
		for _, value := range array(node["inbounds"]) {
			inbound := mapping(value)
			if !boolean(inbound["active"]) || !isManagedProtocol(str(inbound["protocol"])) {
				continue
			}
			prior := M{}
			for _, previous := range array(old["inbounds"]) {
				if mapping(previous)["tag"] == inbound["tag"] {
					prior = mapping(previous)
				}
			}
			ready = ready || bytesInt(inbound["upload_bytes"]).Cmp(bytesInt(prior["upload_bytes"])) > 0 && bytesInt(inbound["download_bytes"]).Cmp(bytesInt(prior["download_bytes"])) > 0
		}
		if !ready {
			return false
		}
	}
	return true
}
