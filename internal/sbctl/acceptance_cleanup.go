package sbctl

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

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
