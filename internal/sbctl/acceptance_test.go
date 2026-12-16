package sbctl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAcceptanceRequiresActualInboundTraffic(t *testing.T) {
	baseline := M{"nodes": []M{{"id": "node_hk", "quality": M{"freshness": "current", "sampled_at": "2026-01-01T00:00:00Z"}, "inbounds": []M{{"tag": "anytls-in", "protocol": "anytls", "active": true, "upload_bytes": "100", "download_bytes": "200"}}}}}
	targets := []any{M{"node_id": "node_hk"}}
	if acceptanceTrafficReady(baseline, baseline, targets) {
		t.Fatal("old cumulative traffic cannot pass a new acceptance")
	}
	report := object(canonical(baseline))
	node := mapping(array(report["nodes"])[0])
	quality := mapping(node["quality"])
	quality["sampled_at"] = "2026-01-01T00:00:15Z"
	inbound := mapping(array(node["inbounds"])[0])
	inbound["upload_bytes"], inbound["download_bytes"] = "854", "3713"
	if !acceptanceTrafficReady(report, baseline, targets) {
		t.Fatal("fresh, bidirectional increments should pass the node sampling check")
	}
	const uid = "usr_acceptance"
	measured := M{"id": uid, "quota_state": "unconfigured", "quota_upload_bytes": "0", "quota_download_bytes": "0"}
	if acceptanceTrafficEvidence(report, baseline, targets, measured, uid) != nil {
		t.Fatal("background-only traffic must not pass user acceptance")
	}
	measured["quota_upload_bytes"], measured["quota_download_bytes"] = "10", "20"
	if acceptanceTrafficEvidence(report, baseline, targets, measured, "usr_other") != nil {
		t.Fatal("another user's traffic must not pass user acceptance")
	}
	if ev := acceptanceTrafficEvidence(report, baseline, targets, measured, uid); mapping(ev["test_user_evidence"])["scope"] != "fleet_aggregate" || ev["node_evidence_scope"] != "managed_inbound_aggregate" {
		t.Fatalf("want separate fleet-wide user and node-level evidence; got %+v", ev)
	}
	measured["quota_state"] = "unknown"
	if acceptanceTrafficEvidence(report, baseline, targets, measured, uid) != nil {
		t.Fatal("unknown storage quality must not pass")
	}
	if acceptanceTrafficReady(report, baseline, append(targets, M{"node_id": "node_missing"})) {
		t.Fatal("every authorized node must provide traffic evidence")
	}
	quality["freshness"] = "stale"
	if acceptanceTrafficReady(report, baseline, targets) {
		t.Fatal("stale history is not live traffic evidence")
	}
}

type acceptanceTransport struct {
	control *Control
	started string
	seq     int64
}

func (f *acceptanceTransport) Call(n NodeConnection, body M, stats bool) M {
	r := parseRequest(body["request"])
	if len(r.Users) > 0 {
		f.seq++
		at := now()
		managed := []LedgerLocalUser{}
		seen := map[string]bool{}
		for _, user := range r.Users {
			if !seen[user.UserID] {
				managed = append(managed, LedgerLocalUser{Name: user.UserID, StartedAt: f.started, Active: true, Upload: "1024", Download: "4096"})
				seen[user.UserID] = true
			}
		}
		snap := Snapshot{
			SchemaVersion: 1, NodeID: r.NodeID, LedgerID: "ledger_acceptance", Seq: f.seq,
			StartedAt: f.started, SampledAt: &at, Quality: DataQuality{Integrity: "ok"},
			Inbounds:     []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Upload: strconv.FormatInt(f.seq*1024, 10), Download: strconv.FormatInt(f.seq*4096, 10), StartedAt: f.started, Active: true}},
			ManagedUsers: managed,
		}
		snap.Seal()
		Traffic{f.control.Settings.TrafficDB, f.control.Settings.TrafficSnapshot}.Ingest(r.NodeID, snap)
	}
	return (&fakeTransport{}).Call(n, body, stats)
}

func acceptanceAPI(t *testing.T, wrap func(http.Handler) http.Handler) (*Control, []string, string) {
	t.Helper()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")
	handler := API(c)
	if wrap != nil {
		handler = wrap(handler)
	}
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	public := httptest.NewServer(PublicAPI(c.Settings.PublicDir))
	t.Cleanup(public.Close)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		w := NewWorker(c, &acceptanceTransport{control: c, started: now()})
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				_ = Attempt(func() { w.Step() })
			}
		}
	}()
	t.Cleanup(func() { close(stop); <-done })
	dir := t.TempDir()
	password, report := filepath.Join(dir, "password"), filepath.Join(dir, "report.json")
	atomicWrite(password, []byte("only-a-test-password"), 0600)
	return c, []string{"--base-url", server.URL, "--public-url", public.URL, "--origin", "https://admin.test", "--password-file", password, "--group", "grp_hk", "--report", report}, report
}

func TestAcceptanceLifecycleAgainstActualAPI(t *testing.T) {
	c, args, report := acceptanceAPI(t, nil)
	if err := Attempt(func() { Acceptance(append(args, "--lifecycle")) }); err != nil {
		t.Fatal(PublicFault(err))
	}
	r := object(read(report))
	if mapping(r["lifecycle"])["final_disable_state"] != "completed" || (Views{c.Settings}).Users()[0]["status"] != "disabled" {
		t.Fatal("lifecycle acceptance did not finish with access revoked")
	}
	ev := mapping(r["verified_traffic"])
	if mapping(ev["test_user_evidence"])["scope"] != "fleet_aggregate" {
		t.Fatalf("test did not preserve its managed-user evidence: %+v", ev)
	}
	raw := string(read(report))
	for _, private := range []string{"example.test", "100.70.0.10", "only-a-test-password", "management_address", "public_host", "anytls-in", "sbctl_session"} {
		if strings.Contains(raw, private) {
			t.Fatalf("report leaked fixture detail %q", private)
		}
	}
}

func TestAcceptanceCleanupAfterCreateAckOrOperationReadLost(t *testing.T) {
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
			return 200, M{"operation_id": "op_acceptance"}
		case "/operations/op_acceptance":
			return 200, M{"id": "op_acceptance", "user_id": "usr_acceptance", "kind": "disable_user", "state": "partial", "subscription_state": "revoked", "targets": []M{{"node_id": "node_a", "state": "verified"}, {"node_id": "node_b", "state": "unreachable"}}}
		default:
			t.Fatalf("unexpected read: %s", path)
			return 0, nil
		}
	})
	if err == nil || state.revokeVerified || state.revokeOperation != "op_acceptance" || calls != 2 {
		t.Fatalf("expected an explicit incomplete result with exact operation ID, calls=%d state=%+v err=%v", calls, state, err)
	}
}
