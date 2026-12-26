package sbctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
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

// net/http wraps I/O errors with the request URL. Do not propagate such an
// error when the URL itself is a credential.
func acceptanceSubscriptionStatus(client *http.Client, public, raw string) int {
	parsed, err := url.Parse(raw)
	if err != nil || !strings.HasPrefix(parsed.EscapedPath(), "/") {
		fail("ACCEPTANCE_SUBSCRIPTION", "验收订阅路径无效", 503)
	}
	resp, err := client.Get(strings.TrimRight(public, "/") + parsed.EscapedPath())
	if err != nil {
		fail("ACCEPTANCE_SUBSCRIPTION", "验收订阅不可访问", 503)
	}
	defer resp.Body.Close()
	if _, err := io.Copy(io.Discard, io.LimitReader(resp.Body, MaxDocument)); err != nil {
		fail("ACCEPTANCE_SUBSCRIPTION", "验收订阅无法读取", 503)
	}
	return resp.StatusCode
}

type acceptanceCall func(method, path string, body any, key string) (int, M)

type acceptanceMutations struct {
	createKey, createOperation, userID    string
	enableKey, revokeKey, revokeOperation string
	revokeVerified                        bool
}

func acceptanceID(id, prefix string) bool {
	return match("^"+prefix+"_[0-9a-f]{32}$", id)
}

func acceptanceOperationID(response M) string {
	id := str(response["operation_id"])
	if !acceptanceID(id, "op") {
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
	if op["id"] != m.createOperation || op["kind"] != "create_user" || !acceptanceID(uid, "usr") {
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

func acceptanceTargetsCover(actual, expected []any) bool {
	verified := map[string]bool{}
	for _, raw := range actual {
		row := mapping(raw)
		if id := str(row["node_id"]); identityRE.MatchString(id) && row["state"] == "verified" {
			verified[id] = true
		}
	}
	for _, raw := range expected {
		if !verified[str(mapping(raw)["node_id"])] {
			return false
		}
	}
	return true
}

func acceptanceVersion(s string) string {
	s = strings.TrimPrefix(s, "v")
	if match(`^[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}(-rc\.[1-9][0-9]{0,5})?$`, s) {
		return s
	}
	return ""
}

type acceptanceOperatorEvidence struct {
	ControllerVersion     string            `json:"controller_version"`
	ControllerRevision    string            `json:"controller_source_revision"`
	ControllerImageID     string            `json:"controller_image_id"`
	ControllerIndexDigest string            `json:"controller_index_digest"`
	AgentDigests          map[string]string `json:"agent_digests"`
}

func acceptanceBuildEvidence(info *debug.BuildInfo, before, after string, aliases map[string]string, raw []byte) M {
	out := M{
		"cli_source_revision": "unknown", "controller_api_version": "unknown",
		"controller_source_revision": "unknown", "controller_image_id": "unknown",
		"controller_index_digest": "unknown", "deployment_evidence": "unknown",
	}
	nodes := M{}
	for _, alias := range aliases {
		nodes[alias] = "unknown"
	}
	out["agent_digests"] = nodes
	gitSHA := func(s string) bool { return match(`^[a-f0-9]{40}$`, s) }
	imageSHA := func(s string) bool {
		return strings.HasPrefix(s, "sha256:") && hashRE.MatchString(strings.TrimPrefix(s, "sha256:"))
	}
	if info != nil {
		settings := map[string]string{}
		for _, setting := range info.Settings {
			settings[setting.Key] = setting.Value
		}
		if settings["vcs"] == "git" && settings["vcs.modified"] == "false" && gitSHA(settings["vcs.revision"]) {
			out["cli_source_revision"] = settings["vcs.revision"]
		}
	}
	version := acceptanceVersion(before)
	if version == "" || version != acceptanceVersion(after) {
		return out
	}
	out["controller_api_version"] = version
	var observed acceptanceOperatorEvidence
	reader := json.NewDecoder(bytes.NewReader(raw))
	reader.DisallowUnknownFields()
	if reader.Decode(&observed) != nil || reader.Decode(new(any)) != io.EOF ||
		acceptanceVersion(observed.ControllerVersion) != version ||
		(out["cli_source_revision"] != "unknown" && out["cli_source_revision"] != observed.ControllerRevision) ||
		!gitSHA(observed.ControllerRevision) || !imageSHA(observed.ControllerImageID) || !imageSHA(observed.ControllerIndexDigest) ||
		len(observed.AgentDigests) != len(aliases) {
		return out
	}
	for node := range aliases {
		if !imageSHA(observed.AgentDigests[node]) {
			return out
		}
	}
	for node, alias := range aliases {
		nodes[alias] = observed.AgentDigests[node]
	}
	out["controller_source_revision"] = observed.ControllerRevision
	out["controller_image_id"] = observed.ControllerImageID
	out["controller_index_digest"] = observed.ControllerIndexDigest
	out["deployment_evidence"] = "operator_inspection_not_attested"
	return out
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
				sampled, _ := time.Parse(time.RFC3339Nano, str(mapping(n["quality"])["sampled_at"]))
				before, _ := time.Parse(time.RFC3339Nano, str(mapping(acceptanceNode(baseline, id)["quality"])["sampled_at"]))
				nodes = append(nodes, M{"id": id, "quality": M{
					"freshness": "current", "sampled_at": sampled.UTC().Format(time.RFC3339Nano),
					"baseline_sampled_at": before.UTC().Format(time.RFC3339Nano), "ledger_generation": "unknown",
				}})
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

func acceptanceNode(doc M, id string) M {
	for _, raw := range array(doc["nodes"]) {
		if node := mapping(raw); node["id"] == id {
			return node
		}
	}
	return nil
}

func acceptanceTrafficReady(report, baseline M, targets []any) bool {
	if len(targets) == 0 {
		return false
	}
	seen := map[string]bool{}
	for _, raw := range targets {
		id := str(mapping(raw)["node_id"])
		if !identityRE.MatchString(id) || seen[id] {
			return false
		}
		seen[id] = true
		node, old := acceptanceNode(report, id), acceptanceNode(baseline, id)
		quality := mapping(node["quality"])
		sampled, err := time.Parse(time.RFC3339Nano, str(quality["sampled_at"]))
		baselineQuality := mapping(old["quality"])
		before, oldErr := time.Parse(time.RFC3339Nano, str(baselineQuality["sampled_at"]))
		if quality["freshness"] != "current" || quality["integrity_state"] != "ok" || baselineQuality["integrity_state"] != "ok" ||
			err != nil || oldErr != nil || !sampled.After(before) {
			return false
		}
		ready := false
		for _, value := range array(node["inbounds"]) {
			inbound := mapping(value)
			if !boolean(inbound["active"]) || !isManagedProtocol(str(inbound["protocol"])) {
				continue
			}
			var prior M
			for _, previous := range array(old["inbounds"]) {
				p := mapping(previous)
				if inbound["protocol"] == p["protocol"] && str(inbound["inbound_id"]) == str(p["inbound_id"]) &&
					(str(p["inbound_id"]) != "" || inbound["tag"] == p["tag"]) {
					prior = p
					break
				}
			}
			ready = ready || prior != nil && bytesInt(inbound["upload_bytes"]).Cmp(bytesInt(prior["upload_bytes"])) > 0 && bytesInt(inbound["download_bytes"]).Cmp(bytesInt(prior["download_bytes"])) > 0
		}
		if !ready {
			return false
		}
	}
	return true
}
