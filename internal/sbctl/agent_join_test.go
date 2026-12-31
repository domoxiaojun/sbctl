package sbctl

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type funcTransport func(NodeConnection, M, bool) M

func (f funcTransport) Call(n NodeConnection, body M, stats bool) M { return f(n, body, stats) }

func TestAgentDefaultAllowAnyIPAndStrictToggle(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	agentHandler := AgentAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, adminHandler)

	// Without an explicit static allowlist in server.toml, allow_any_ip defaults to true.
	initial := validateOpenAPI("/api/v1/settings/agent-access", "get", callAPI("GET", "/api/v1/settings/agent-access", nil, ""))
	if !boolean(initial["allow_any_ip"]) {
		t.Fatalf("expected allow_any_ip default true when AgentAllowedCIDRs is unset, got %#v", initial)
	}

	probePeer := func(ip string) int {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/agent/poll?wait=0", nil)
		req.RemoteAddr = ip + ":54321"
		req.Header.Set("Authorization", "Bearer invalid-token")
		rec := httptest.NewRecorder()
		agentHandler.ServeHTTP(rec, req)
		return rec.Code
	}
	// Any valid public IP reaches token auth (401) rather than 403 AGENT_ORIGIN_REJECTED.
	if code := probePeer("198.51.100.42"); code != 401 {
		t.Fatalf("expected 401 (peer allowed, invalid token) under default allow_any_ip=true, got %d", code)
	}

	// Register a node and verify a changed egress IP (e.g. dual-stack or dynamic IP) is not rejected.
	reg := c.CreateAgentRegistration("admin", "relax-reg-0000000001", "node_hk")
	registered := c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        "sbctl-singbox-" + strings.Repeat("a", 32),
		"version":           "1.14.4-sbctl.12",
	}, "203.0.113.55:44321")
	tok := str(registered["agent_token"])
	poll := c.AgentPollWaitPeer(t.Context(), tok, "2001:db8::99", 0)
	if str(poll["node_id"]) != "node_hk" {
		t.Fatalf("expected poll from changed egress IP to succeed under allow_any_ip=true, got %#v", poll)
	}

	// Switching allow_any_ip=false immediately restores strict allowlist enforcement.
	strict := validateOpenAPI("/api/v1/settings/agent-access", "post", callAPI("POST", "/api/v1/settings/agent-access", M{
		"allow_any_ip":                false,
		"auto_allow_registered_nodes": false,
		"extra_cidrs":                 []string{},
	}, "relax-strict-0000001"))
	if boolean(strict["allow_any_ip"]) {
		t.Fatalf("expected allow_any_ip=false after save, got %#v", strict)
	}
	if code := probePeer("198.51.100.42"); code != 403 {
		t.Fatalf("expected 403 in strict mode for unlisted peer, got %d", code)
	}
}

func TestAgentRollingUpgradeRefreshesBuildIDWithoutStallingGrants(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	reg := c.CreateAgentRegistration("admin", "upgrade-reg-00000001", "node_hk")
	registered := c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        "sbctl-singbox-" + strings.Repeat("c", 32),
		"version":           "1.14.4-sbctl.10",
	}, "127.0.0.1:40000")
	tok := str(registered["agent_token"])

	// Simulate node container upgraded to a brand new binary build hash.
	newBuild := strings.Repeat("f", 64)
	res := c.AgentTelemetryPeer(tok, "127.0.0.1", M{
		"node_id":         "node_hk",
		"version":         "1.14.4-sbctl.12",
		"engine_build_id": newBuild,
	})
	if !boolean(res["accepted"]) {
		t.Fatalf("expected telemetry accepted, got %#v", res)
	}
	var storedDigest, storedVer string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		storedDigest = str(d.Value("SELECT image_digest FROM nodes WHERE id='node_hk'"))
		storedVer = str(d.Value("SELECT version FROM agents WHERE node_id='node_hk'"))
	})
	if storedDigest != "sha256:"+newBuild || storedVer != "1.14.4-sbctl.12" {
		t.Fatalf("expected auto-refreshed digest and version, got digest=%q version=%q", storedDigest, storedVer)
	}

	// Verify grant delivery produces EngineBuildID="" so even un-upgraded agents never stall on NODE_BINDING.
	u := c.CreateUser("admin", "upgrade-user-0000001", CreateUser{DisplayName: "Upgrade Test", GroupIDs: []string{"grp_hk"}}, nil)
	if str(u["operation_id"]) == "" {
		t.Fatalf("expected created user operation, got %#v", u)
	}
	w := NewWorker(c, nil)
	task := w.Claim()
	if task == nil {
		t.Fatal("expected queued outbox task")
	}
	req, _, _ := w.requestWithReceipt(task)
	if req.EngineBuildID != "" {
		t.Fatalf("expected EngineBuildID omitted from grant request to avoid rolling-upgrade deadlock, got %q", req.EngineBuildID)
	}
}

func TestClusterJoinTokenAndAutoAdopt(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	agentHandler := AgentAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, adminHandler)

	// 1. Disabled by default.
	initial := validateOpenAPI("/api/v1/cluster/join-token", "get", callAPI("GET", "/api/v1/cluster/join-token", nil, ""))
	if boolean(initial["enabled"]) || str(initial["join_token"]) != "" {
		t.Fatalf("expected cluster join disabled by default, got %#v", initial)
	}

	// 2. Enable and generate shared token.
	enabled := validateOpenAPI("/api/v1/cluster/join-token", "post", callAPI("POST", "/api/v1/cluster/join-token", M{
		"enabled":            true,
		"default_group_id":   "grp_hk",
		"default_group_name": "香港",
		"default_region":     "hk",
		"control_url":        "https://panel.example.com",
	}, "cluster-join-enable-01"))
	joinTok := str(enabled["join_token"])
	if !boolean(enabled["enabled"]) || len(joinTok) < 32 {
		t.Fatalf("expected generated join token, got %#v", enabled)
	}
	if !strings.Contains(str(enabled["compose_env_snippet"]), joinTok) {
		t.Fatalf("expected compose_env_snippet to contain join token")
	}

	// 3. Invalid join token rejected with 409.
	postJoin := func(body M, ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/join", bytes.NewReader(canonical(body)))
		req.RemoteAddr = ip + ":51234"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		agentHandler.ServeHTTP(rec, req)
		return rec
	}
	bad := postJoin(M{
		"join_token": strings.Repeat("x", 40),
		"hostname":   "vps-auto-01",
		"public_key": "sbctl-singbox-" + strings.Repeat("1", 32),
	}, "203.0.113.80")
	if bad.Code != 409 {
		t.Fatalf("expected 409 for invalid join token, got %d: %s", bad.Code, bad.Body.String())
	}

	// 4. First machine joins with hostname only -> unique node_id + auto_adopt job queued.
	ok1 := postJoin(M{
		"join_token":      joinTok,
		"hostname":        "VPS-Tokyo-01",
		"region":          "jp",
		"public_key":      "sbctl-singbox-" + strings.Repeat("2", 32),
		"version":         "1.14.4-sbctl.12",
		"engine_build_id": strings.Repeat("e", 64),
	}, "198.51.100.81")
	if ok1.Code != 201 {
		t.Fatalf("expected 201 on first join, got %d: %s", ok1.Code, ok1.Body.String())
	}
	res1 := object(ok1.Body.Bytes())
	nodeID1 := str(res1["node_id"])
	if nodeID1 != "vps_tokyo_01" || len(str(res1["agent_token"])) < 32 {
		t.Fatalf("unexpected join response: %#v", res1)
	}

	// 5. Second machine with identical hostname gets a non-colliding node_id.
	ok2 := postJoin(M{
		"join_token": joinTok,
		"hostname":   "VPS-Tokyo-01",
		"public_key": "sbctl-singbox-" + strings.Repeat("3", 32),
	}, "198.51.100.82")
	if ok2.Code != 201 {
		t.Fatalf("expected 201 on second join, got %d: %s", ok2.Code, ok2.Body.String())
	}
	res2 := object(ok2.Body.Bytes())
	nodeID2 := str(res2["node_id"])
	if nodeID2 == nodeID1 || !strings.HasPrefix(nodeID2, "vps_tokyo_01_") {
		t.Fatalf("expected suffixed unique node_id, got %q (first=%q)", nodeID2, nodeID1)
	}

	// 6. Run worker auto_adopt against a fake transport that returns inspect + configure.
	tplHash := strings.Repeat("7", 64)
	buildHash := strings.Repeat("8", 64)
	ft := funcTransport(func(_ NodeConnection, body M, stats bool) M {
		if stats {
			return M{"ready": true}
		}
		switch str(body["action"]) {
		case "inspect":
			return M{"node_id": nodeID1, "can_adopt": true, "endpoints": []Endpoint{{Protocol: "vless", Tag: "vless-in", Server: "198.51.100.81", Port: 443}}}
		case "configure":
			return M{
				"node_id":         nodeID1,
				"ready":           true,
				"template_hash":   tplHash,
				"engine_build_id": buildHash,
				"version":         "sing-box version 1.14.4-sbctl.12",
				"endpoints":       []Endpoint{{InboundID: "inb_vless_auto", Protocol: "vless", Tag: "vless-in", Server: "198.51.100.81", Port: 443}},
			}
		case "protocols":
			return M{"node_id": nodeID1, "inbounds": []M{}}
		default:
			return M{"node_id": nodeID1}
		}
	})
	// Run only nodeID1's auto_adopt job by removing nodeID2's queued job first.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM node_jobs WHERE node_id=?", nodeID2)
	})
	w := NewWorker(c, ft)
	job := w.ClaimNodeJob()
	if job == nil {
		t.Fatal("expected queued auto_adopt job to be claimed")
	}
	w.RunNodeJob(job)
	var gotTpl, gotDigest, gotEps string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT template_hash,image_digest,endpoints_json FROM nodes WHERE id=?", nodeID1)
		gotTpl, gotDigest, gotEps = str(row["template_hash"]), str(row["image_digest"]), str(row["endpoints_json"])
	})
	if gotTpl != tplHash || gotDigest != "sha256:"+buildHash || !strings.Contains(gotEps, "inb_vless_auto") {
		t.Fatalf("expected auto_adopt to populate template/digest/endpoints, got tpl=%q digest=%q eps=%s", gotTpl, gotDigest, gotEps)
	}

	// 7. Rotate invalidates old join token while existing node_id1 stays authenticated.
	rotated := validateOpenAPI("/api/v1/cluster/join-token", "post", callAPI("POST", "/api/v1/cluster/join-token", M{
		"enabled": true,
		"rotate":  true,
	}, "cluster-join-rotate-01"))
	if str(rotated["join_token"]) == joinTok || len(str(rotated["join_token"])) < 32 {
		t.Fatalf("expected rotated join token to differ from old token")
	}
	if rec := postJoin(M{"join_token": joinTok, "hostname": "old-tok", "public_key": "sbctl-singbox-" + strings.Repeat("4", 32)}, "198.51.100.83"); rec.Code != 409 {
		t.Fatalf("expected 409 for rotated-out join token, got %d", rec.Code)
	}
	poll := c.AgentPollWaitPeer(t.Context(), str(res1["agent_token"]), "198.51.100.81", 0)
	if str(poll["node_id"]) != nodeID1 {
		t.Fatalf("expected already-joined node to stay connected after join token rotation")
	}
}
