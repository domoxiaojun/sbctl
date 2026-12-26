package sbctl

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestAcceptanceRequiresActualInboundTraffic(t *testing.T) {
	t.Parallel()
	baseline := M{"nodes": []M{{"id": "node_hk", "quality": M{"freshness": "current", "integrity_state": "ok", "sampled_at": "2026-01-01T00:00:00Z"}, "inbounds": []M{{"tag": "anytls-in", "protocol": "anytls", "active": true, "upload_bytes": "100", "download_bytes": "200"}}}}}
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
	quality["sampled_at"] = "2026-01-01T08:00:00.015+08:00"
	if !acceptanceTrafficReady(report, baseline, targets) {
		t.Fatal("fresh, bidirectional increments should pass the node sampling check")
	}
	if acceptanceTrafficReady(report, M{}, targets) {
		t.Fatal("lifetime counters with no previous observation are not test increments")
	}
	inbound["inbound_id"] = "replacement"
	if acceptanceTrafficReady(report, baseline, targets) {
		t.Fatal("same tag on a new inbound cannot be used as a matching counter")
	}
	delete(inbound, "inbound_id")
	if acceptanceTargetsCover([]any{M{"node_id": "node_hk", "state": "verified"}}, append(targets, M{"node_id": "node_other"})) {
		t.Fatal("missing a required revoke target must fail")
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
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	initial := time.Now().UTC().Add(-time.Second).Format(time.RFC3339Nano)
	snap := Snapshot{
		SchemaVersion: 1, NodeID: "node_hk", LedgerID: "ledger_acceptance", Seq: 1, StartedAt: initial, SampledAt: &initial,
		Quality:  DataQuality{Integrity: "ok"},
		Inbounds: []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Upload: "0", Download: "0", StartedAt: initial, Active: true}},
	}
	snap.Seal()
	tr.Ingest("node_hk", snap)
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
		w := NewWorker(c, &acceptanceTransport{control: c, started: initial, seq: 1})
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
	t.Parallel()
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
	for _, private := range []string{"node_hk", "香港", "Go 功能验收", "example.test", "100.70.0.10", "only-a-test-password", "management_address", "public_host", "anytls-in", "sbctl_session"} {
		if strings.Contains(raw, private) {
			t.Fatalf("report leaked fixture detail %q", private)
		}
	}
	ops, build := mapping(r["operations"]), mapping(r["build"])
	if !acceptanceID(str(r["run_id"]), "run") || stamp(str(r["started_at"])).After(stamp(str(r["checked_at"]))) ||
		!acceptanceID(str(ops["create"]), "op") || !acceptanceID(str(ops["disable"]), "op") ||
		mapping(array(r["nodes"])[0])["id"] != "node-01" || build["controller_api_version"] != Version ||
		build["controller_source_revision"] != "unknown" || mapping(build["agent_digests"])["node-01"] != "unknown" {
		t.Fatal("must identify the observed API and opaque test operation without guessing runtime builds", r)
	}
}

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
