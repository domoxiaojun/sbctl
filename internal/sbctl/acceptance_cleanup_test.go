package sbctl

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"runtime/debug"
	"strings"
	"testing"
	"time"
)

func TestAcceptanceCleanupAfterCreateAckOrOperationReadLost(t *testing.T) {
	t.Parallel()
	for _, scenario := range []string{"create_ack", "operation_read"} {
		t.Run(scenario, func(t *testing.T) {
			c, args, _ := acceptanceAPI(t, func(next http.Handler) http.Handler {
				createKey, interrupted, retried := "", false, false
				return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.Method == "POST" && r.URL.Path == "/api/v1/users" {
						if createKey != "" {
							t.Error("cleanup attempted another create")
						}
						createKey = r.Header.Get("Idempotency-Key")
						if scenario == "create_ack" {
							recorded := httptest.NewRecorder()
							next.ServeHTTP(recorded, r)
							if recorded.Code != 202 {
								t.Errorf("fixture accepted create: HTTP %d", recorded.Code)
							}
							http.Error(w, "simulated lost acknowledgement", 503)
							return
						}
					}
					if scenario == "operation_read" && !interrupted && strings.HasPrefix(r.URL.Path, "/api/v1/operations/") {
						interrupted = true
						http.Error(w, "simulated unreadable operation response", 503)
						return
					}
					if strings.HasPrefix(r.URL.Path, "/api/v1/requests/") {
						if r.URL.Path != "/api/v1/requests/"+createKey {
							t.Error("cleanup used an unexpected recovery key")
						}
						if scenario == "create_ack" && !retried {
							retried = true
							http.Error(w, "first read raced the commit", 404)
							return
						}
					}
					next.ServeHTTP(w, r)
				})
			})
			err := Attempt(func() { Acceptance(args) })
			if err == nil || PublicFault(err).Code != "ACCEPTANCE_API" {
				t.Fatalf("lifecycle must report its original interruption; got %v", err)
			}
			users := (Views{c.Settings}).Users()
			if len(users) != 1 || users[0]["status"] != "disabled" || users[0]["subscription_state"] != "revoked" {
				t.Fatalf("cleanup did not revoke exactly the identity created by this run: %+v", users)
			}
			revoke, create := 0, 0
			for _, op := range (Views{c.Settings}).Operations() {
				switch op["kind"] {
				case "disable_user":
					revoke++
					if !acceptanceRevokeVerified(op, str(users[0]["id"])) {
						t.Fatalf("cleanup did not wait for node and subscription verification: %+v", op)
					}
				case "create_user":
					create++
				}
			}
			if create != 1 || revoke != 1 {
				t.Fatalf("want one create and one revoke, got creates=%d revokes=%d", create, revoke)
			}
		})
	}
}

func TestAcceptanceCleanupDoesNotAcceptPartialRevocation(t *testing.T) {
	t.Parallel()
	const opID = "op_11111111111111111111111111111111"
	state := acceptanceMutations{userID: "usr_acceptance", revokeKey: "only-the-revoke-key"}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	calls := 0
	err := state.cleanup(ctx, func(_ context.Context, method, path string, body any, key string) (int, M) {
		calls++
		if method != "GET" {
			t.Fatalf("a lost revoke acknowledgement must not issue another write: %s %s", method, path)
		}
		switch path {
		case "/requests/only-the-revoke-key":
			return 200, M{"operation_id": opID}
		case "/operations/" + opID:
			return 200, M{"id": opID, "user_id": "usr_acceptance", "kind": "disable_user", "state": "partial", "subscription_state": "revoked", "targets": []M{{"node_id": "node_a", "state": "verified"}, {"node_id": "node_b", "state": "unreachable"}}}
		default:
			t.Fatalf("unexpected read: %s", path)
			return 0, nil
		}
	})
	if err == nil || state.revokeVerified || state.revokeOperation != opID || calls != 2 {
		t.Fatalf("expected an explicit incomplete result with exact operation ID, calls=%d state=%+v err=%v", calls, state, err)
	}
}

func TestAcceptanceBuildEvidenceIsBoundAndAllowlisted(t *testing.T) {
	t.Parallel()
	const version = "1.2.3"
	revision := strings.Repeat("a", 40)
	image := "sha256:" + strings.Repeat("b", 64)
	build := &debug.BuildInfo{Settings: []debug.BuildSetting{{Key: "vcs", Value: "git"}, {Key: "vcs.modified", Value: "false"}, {Key: "vcs.revision", Value: revision}}}
	aliases := map[string]string{"private-host-a": "node-01", "private-host-b": "node-02"}
	data := M{
		"controller_version": version, "controller_source_revision": revision, "controller_image_id": image,
		"controller_index_digest": image, "agent_digests": M{"private-host-a": image, "private-host-b": image},
	}
	got := acceptanceBuildEvidence(build, version, version, aliases, canonical(data))
	if got["controller_api_version"] != version || got["cli_source_revision"] != revision ||
		got["controller_source_revision"] != revision || got["controller_image_id"] != image ||
		got["deployment_evidence"] != "operator_inspection_not_attested" || mapping(got["agent_digests"])["node-02"] != image ||
		strings.Contains(string(canonical(got)), "private-host") {
		t.Fatal(got)
	}
	for _, tc := range []struct {
		name, after string
		edit        func(M)
	}{
		{"Changed server version", "1.2.4", func(M) {}},
		{"Different clean CLI revision", version, func(m M) { m["controller_source_revision"] = strings.Repeat("c", 40) }},
		{"Unrelated agent", version, func(m M) { m["agent_digests"] = M{"private-host-a": image, "private-host-c": image} }},
		{"Unmanifested agent", version, func(m M) { mapping(m["agent_digests"])["private-host-b"] = "private-token" }},
		{"Unexpected field", version, func(m M) { m["secret"] = "private-token" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			candidate := object(canonical(data))
			tc.edit(candidate)
			got := acceptanceBuildEvidence(build, version, tc.after, aliases, canonical(candidate))
			if got["deployment_evidence"] != "unknown" || got["controller_image_id"] != "unknown" || mapping(got["agent_digests"])["node-01"] != "unknown" ||
				strings.Contains(string(canonical(got)), "private-token") {
				t.Fatal(got)
			}
		})
	}
	build.Settings[1].Value = "true"
	if got := acceptanceBuildEvidence(build, version, version, aliases, nil); got["cli_source_revision"] != "unknown" {
		t.Fatal("dirty tree claimed a clean CLI revision", got)
	}
}

type acceptanceBrokenTransport struct{}

func (acceptanceBrokenTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("fixture network unavailable")
}

func TestAcceptanceSubscriptionErrorsDoNotExposeCredentialPath(t *testing.T) {
	t.Parallel()
	client := &http.Client{Transport: acceptanceBrokenTransport{}}
	for _, raw := range []string{"/s/private-token/surge.conf", "/s/private-token/%zz"} {
		err := Attempt(func() {
			acceptanceSubscriptionStatus(client, "http://127.0.0.1:1", raw)
		})
		if err == nil || PublicFault(err).Code != "ACCEPTANCE_SUBSCRIPTION" || strings.Contains(err.Error(), "private-token") {
			t.Fatal("subscription error did not safely redact its URL")
		}
	}
}
