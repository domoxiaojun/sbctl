package sbctl

import (
	"bytes"
	"encoding/base64"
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

func TestAgentJoinDualStackAndMigrationHeal(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	agentHandler := AgentAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, adminHandler)

	enabled := validateOpenAPI("/api/v1/cluster/join-token", "post", callAPI("POST", "/api/v1/cluster/join-token", M{
		"enabled":            true,
		"default_group_id":   "grp_hk",
		"default_group_name": "香港",
		"default_region":     "zz",
		"control_url":        "https://panel.example.com",
	}, "bug1-enable-00000001"))
	joinTok := str(enabled["join_token"])

	joinReq := httptest.NewRequest(http.MethodPost, "/api/v1/agent/join", bytes.NewReader(canonical(M{
		"join_token": joinTok,
		"hostname":   "yxvmhk.local",
		"public_key": "sbctl-singbox-" + strings.Repeat("5", 32),
		"version":    "1.14.4-sbctl.12",
	})))
	joinReq.RemoteAddr = "203.0.113.91:55555"
	joinReq.Header.Set("Content-Type", "application/json")
	joinRec := httptest.NewRecorder()
	agentHandler.ServeHTTP(joinRec, joinReq)
	if joinRec.Code != 201 {
		t.Fatalf("expected 201, got %d: %s", joinRec.Code, joinRec.Body.String())
	}
	nodeID := str(object(joinRec.Body.Bytes())["node_id"])
	if nodeID != "yxvmhk" {
		t.Fatalf("expected .local stripped from node_id, got %q", nodeID)
	}

	// Node detail and config MUST validate cleanly against OpenAPI (subscription_address_mode=dual_stack, not "auto").
	nodeObj := validateOpenAPI("/api/v1/nodes/{node_id}", "get", callAPI("GET", "/api/v1/nodes/"+nodeID, nil, ""))
	if str(nodeObj["subscription_address_mode"]) != "dual_stack" {
		t.Fatalf("expected dual_stack, got %q", str(nodeObj["subscription_address_mode"]))
	}
	if str(nodeObj["region"]) != "hk" {
		t.Fatalf("expected region inferred from hostname yxvmhk -> hk, got %q", str(nodeObj["region"]))
	}
	cfgObj := validateOpenAPI("/api/v1/nodes/{id}/config", "get", callAPI("GET", "/api/v1/nodes/"+nodeID+"/config", nil, ""))
	draft := mapping(cfgObj["draft"])
	if str(draft["subscription_address_mode"]) != "dual_stack" {
		t.Fatalf("expected config draft dual_stack, got %q", str(draft["subscription_address_mode"]))
	}

	// Editing node metadata with empty connection.address must succeed (Bug #7).
	draft["name"] = "YXVM 香港新名"
	conn := mapping(draft["connection"])
	conn["address"] = ""
	draft["connection"] = conn
	saved := validateOpenAPI("/api/v1/nodes/{id}/metadata", "post", callAPI("POST", "/api/v1/nodes/"+nodeID+"/metadata", M{
		"draft":   draft,
		"version": cfgObj["version"],
	}, "bug1-edit-0000000001"))
	if !boolean(saved["saved"]) {
		t.Fatalf("expected metadata save to succeed with empty address, got %#v", saved)
	}

	// Simulate legacy DB row written with invalid "auto" mode -> view & config auto-heal + migration fixes DB.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET subscription_address_mode='auto' WHERE id=?", nodeID)
		d.Exec("DELETE FROM meta WHERE key='migration:fix-auto-sub-addr-mode-v32'")
	})
	if str(Views{c.Settings}.Node(nodeID)["subscription_address_mode"]) != "dual_stack" {
		t.Fatalf("expected read-layer fallback from auto -> dual_stack")
	}
	healedCfg := validateOpenAPI("/api/v1/nodes/{id}/config", "get", callAPI("GET", "/api/v1/nodes/"+nodeID+"/config", nil, ""))
	if str(mapping(healedCfg["draft"])["subscription_address_mode"]) != "dual_stack" {
		t.Fatalf("expected NodeConfig fallback from auto -> dual_stack, got %#v", healedCfg["draft"])
	}
	c.Initialize()
	var dbMode string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		dbMode = str(d.Value("SELECT subscription_address_mode FROM nodes WHERE id=?", nodeID))
	})
	if dbMode != "dual_stack" {
		t.Fatalf("expected migration to rewrite auto -> dual_stack in DB, got %q", dbMode)
	}
}

func TestRegionInferenceAutoDetectAndHeartbeatBackfill(t *testing.T) {
	t.Parallel()
	cases := map[string]string{
		"yxvmhk":         "hk",
		"stonehk":        "hk",
		"dmit-lax-01":    "us",
		"vultr-nrt-edge": "jp",
		"fra-de-02":      "de",
		"sg-bgp-01":      "sg",
		"ams-vps":        "nl",
		"tw-hinet":       "tw",
		"my-random-box":  "zz",
	}
	for host, want := range cases {
		reg, _ := inferNodeRegionAndLocation(nil, "", nil, []string{host}, "zz")
		if reg != want {
			t.Errorf("inferNodeRegionAndLocation(%q) = %q, want %q", host, reg, want)
		}
	}

	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	callAPI, validateOpenAPI := newV22APITestHelper(t, c, adminHandler)

	// Insert two legacy unknown-region nodes: one identifiable by hostname ("stonehk"), one unidentifiable ("mystery_01"),
	// plus one disabled node that must be excluded from Overview (Bug #8).
	zeros := strings.Repeat("0", 64)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,enabled,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,1,?)",
			"stonehk", "stonehk", "zz", "自动接入", "198.51.100.11", "", "dual_stack", `{"address":"198.51.100.11"}`, "[]", zeros, "sha256:"+zeros, now())
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,enabled,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,1,?)",
			"mystery_01", "mystery_01", "zz", "自动接入", "198.51.100.12", "", "dual_stack", `{"address":"198.51.100.12"}`, "[]", zeros, "sha256:"+zeros, now())
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,enabled,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,0,?)",
			"disabled_us", "停用节点", "us", "美国", "198.51.100.13", "", "dual_stack", `{"address":"198.51.100.13"}`, "[]", zeros, "sha256:"+zeros, now())
	})

	// Bug #8: Overview must exclude disabled_us (only 3 enabled nodes: node_hk + stonehk + mystery_01).
	ovBefore := Views{c.Settings}.Overview()
	if integer(ovBefore["node_count"]) != 3 {
		t.Fatalf("expected Overview node_count=3 (excluding disabled node), got %v", ovBefore["node_count"])
	}
	for _, r := range ovBefore["regions"].([]M) {
		if str(r["id"]) == "us" {
			t.Fatalf("disabled node region 'us' leaked into Overview regions: %#v", ovBefore["regions"])
		}
	}

	// Bug #3: POST /api/v1/nodes/auto-regions validates against OpenAPI and fills stonehk -> hk while leaving mystery_01.
	res := validateOpenAPI("/api/v1/nodes/auto-regions", "post", callAPI("POST", "/api/v1/nodes/auto-regions", M{}, "auto-regions-0000001"))
	if integer(res["updated_count"]) != 1 || integer(res["remaining_count"]) != 1 {
		t.Fatalf("expected updated=1 remaining=1, got %#v", res)
	}
	if str(Views{c.Settings}.Node("stonehk")["region"]) != "hk" {
		t.Fatalf("expected stonehk region updated to hk")
	}

	// Heartbeat auto-backfill: rename mystery_01 to dmit_jp and send telemetry -> region auto-updated to jp.
	reg := c.CreateAgentRegistration("admin", "hb-backfill-reg-0001", "mystery_01")
	registered := c.AgentRegister(M{
		"node_id":           "mystery_01",
		"registration_code": reg["registration_code"],
		"public_key":        "sbctl-singbox-" + strings.Repeat("7", 32),
		"version":           "1.14.4-sbctl.12",
	}, "198.51.100.12:41000")
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET name='dmit-tokyo-01' WHERE id='mystery_01'")
	})
	c.hub().invalidateAgentAuth("mystery_01")
	c.AgentTelemetryPeer(str(registered["agent_token"]), "198.51.100.12", M{
		"node_id": "mystery_01",
		"version": "1.14.4-sbctl.12",
	})
	if gotReg := str(Views{c.Settings}.Node("mystery_01")["region"]); gotReg != "jp" {
		t.Fatalf("expected heartbeat telemetry to backfill region jp, got %q", gotReg)
	}
}

func TestAgentJoinSameIPReconnectReusesNodeAndAutoAdoptFallbackHost(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	agentHandler := AgentAPI(c)
	callAPI, _ := newV22APITestHelper(t, c, adminHandler)

	enabled := object(callAPI("POST", "/api/v1/cluster/join-token", M{
		"enabled":            true,
		"default_group_id":   "grp_hk",
		"default_group_name": "香港",
		"default_region":     "zz",
	}, "bug4-enable-00000001").Body.Bytes())
	joinTok := str(enabled["join_token"])

	postJoin := func(body M, ip string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/join", bytes.NewReader(canonical(body)))
		req.RemoteAddr = ip + ":52222"
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		agentHandler.ServeHTTP(rec, req)
		return rec
	}

	r1 := postJoin(M{
		"join_token": joinTok,
		"hostname":   "rejoin-jp-01",
		"public_key": "sbctl-singbox-" + strings.Repeat("8", 32),
		"version":    "1.14.4-sbctl.12",
	}, "198.51.100.77")
	if r1.Code != 201 {
		t.Fatalf("first join failed: %d %s", r1.Code, r1.Body.String())
	}
	id1 := str(object(r1.Body.Bytes())["node_id"])

	// Simulate stateless container restart: mark previous agent offline, join again from same IP & hostname.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE agents SET state='offline', last_seen='2020-01-01T00:00:00Z' WHERE node_id=?", id1)
	})
	r2 := postJoin(M{
		"join_token": joinTok,
		"hostname":   "rejoin-jp-01",
		"public_key": "sbctl-singbox-" + strings.Repeat("9", 32),
		"version":    "1.14.4-sbctl.12",
	}, "198.51.100.77")
	if r2.Code != 201 {
		t.Fatalf("reconnect join failed: %d %s", r2.Code, r2.Body.String())
	}
	id2 := str(object(r2.Body.Bytes())["node_id"])
	if id2 != id1 {
		t.Fatalf("expected same-IP offline reconnect to reuse node_id %q, got duplicate %q", id1, id2)
	}

	// Bug #9: auto_adopt backfills empty public_host (e.g. when node joined via private/proxy IP) from discovered endpoint Server/SNI.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET public_host='' WHERE id=?", id1)
	})
	ft := funcTransport(func(_ NodeConnection, body M, stats bool) M {
		if stats {
			return M{"ready": true}
		}
		switch str(body["action"]) {
		case "inspect":
			return M{"node_id": id1, "can_adopt": true, "endpoints": []Endpoint{{Protocol: "vless", Tag: "vless-in", Server: "jp.example.com", SNI: "jp.example.com", Port: 443}}}
		case "configure":
			return M{
				"node_id":         id1,
				"ready":           true,
				"template_hash":   strings.Repeat("a", 64),
				"engine_build_id": strings.Repeat("b", 64),
				"version":         "sing-box version 1.14.4-sbctl.12",
				"endpoints":       []Endpoint{{InboundID: "inb_jp_1", Protocol: "vless", Tag: "vless-in", Server: "jp.example.com", SNI: "jp.example.com", Port: 443}},
			}
		case "protocols":
			return M{"node_id": id1, "inbounds": []M{}}
		default:
			return M{"node_id": id1}
		}
	})
	w := NewWorker(c, ft)
	for {
		job := w.ClaimNodeJob()
		if job == nil {
			break
		}
		w.RunNodeJob(job)
	}
	var gotHost string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		gotHost = str(d.Value("SELECT public_host FROM nodes WHERE id=?", id1))
	})
	if gotHost != "jp.example.com" {
		t.Fatalf("expected auto_adopt to backfill empty public_host from endpoint SNI/Server, got %q", gotHost)
	}
}

func TestAutoAdoptSanitizesLegacyAgentDirtyEndpointsAndIPv6AnyTLS(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	agentHandler := AgentAPI(c)
	callAPI, _ := newV22APITestHelper(t, c, adminHandler)

	enabled := object(callAPI("POST", "/api/v1/cluster/join-token", M{
		"enabled":            true,
		"default_group_id":   "grp_hk",
		"default_group_name": "香港",
		"default_region":     "hk",
	}, "dirty-ep-enable-0001").Body.Bytes())
	joinTok := str(enabled["join_token"])

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/join", bytes.NewReader(canonical(M{
		"join_token": joinTok,
		"hostname":   "edge-v6-legacy",
		"region":     "hk",
		"public_key": "sbctl-singbox-" + strings.Repeat("d", 32),
		"version":    "1.14.4-sbctl.12",
	})))
	req.RemoteAddr = "[2400:6180:0:d0::123:4567]:50000"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	agentHandler.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("join failed: %d %s", rec.Code, rec.Body.String())
	}
	nodeID := str(object(rec.Body.Bytes())["node_id"])

	tlsTrue := true
	ft := funcTransport(func(_ NodeConnection, body M, stats bool) M {
		if stats {
			return M{"ready": true}
		}
		switch str(body["action"]) {
		case "inspect":
			return M{"node_id": nodeID, "can_adopt": true, "endpoints": []M{}}
		case "configure":
			// Simulate an un-upgraded v1.14.4-sbctl.12 agent returning empty tag, socks/http/shadowtls, and IPv6 as AnyTLS SNI.
			return M{
				"node_id":         nodeID,
				"ready":           true,
				"template_hash":   strings.Repeat("5", 64),
				"engine_build_id": strings.Repeat("6", 64),
				"version":         "sing-box version 1.14.4-sbctl.12",
				"endpoints": []Endpoint{
					{Protocol: "socks", Tag: "local-socks", Server: "2400:6180:0:d0::123:4567", Port: 1080},
					{Protocol: "http", Tag: "local-http", Server: "2400:6180:0:d0::123:4567", Port: 8080},
					{Protocol: "shadowtls", Tag: "stls-in", Server: "2400:6180:0:d0::123:4567", Port: 9443},
					{Protocol: "anytls", Tag: "", Server: "2400:6180:0:d0::123:4567", Port: 443, SNI: "2400:6180:0:d0::123:4567"},
					{Protocol: "anytls", Tag: "anytls-v6", Server: "2400:6180:0:d0::123:4567", Port: 4443, SNI: "2400:6180:0:d0::123:4567"},
					{Protocol: "vless", Tag: "vless-ok", Server: "2400:6180:0:d0::123:4567", Port: 443, SNI: "www.microsoft.com", TLS: &tlsTrue, RealityPublicKey: "pubKey123456"},
				},
			}
		case "protocols":
			return M{"node_id": nodeID, "inbounds": []M{}}
		default:
			return M{"node_id": nodeID}
		}
	})
	w := NewWorker(c, ft)
	job := w.ClaimNodeJob()
	if job == nil {
		t.Fatal("expected queued auto_adopt job")
	}
	w.RunNodeJob(job)

	var jobState, epsRaw string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		jobState = str(d.Value("SELECT state FROM node_jobs WHERE id=?", job["id"]))
		epsRaw = str(d.Value("SELECT endpoints_json FROM nodes WHERE id=?", nodeID))
	})
	if jobState != "completed" {
		t.Fatalf("expected auto_adopt to succeed after sanitizing dirty legacy endpoints, got job state=%q", jobState)
	}
	eps := decodeEndpoints(epsRaw)
	if len(eps) != 2 {
		t.Fatalf("expected 2 valid endpoints retained (anytls-v6 + vless-ok), got %d: %+v", len(eps), eps)
	}
	var anyEp Endpoint
	for _, ep := range eps {
		if ep.Tag == "anytls-v6" {
			anyEp = ep
		}
	}
	if anyEp.Tag != "anytls-v6" || anyEp.SNI != "" {
		t.Fatalf("expected anytls-v6 retained with IPv6 SNI cleared, got %+v", anyEp)
	}

	// Verify subscription rendering handles empty-SNI IPv6 AnyTLS cleanly without emitting "sni=" or invalid YAML.
	artifacts, _ := renderSubscriptions([]M{{
		"node_id":               nodeID,
		"node_name":             "Edge V6",
		"inbound_id":            anyEp.InboundID,
		"tag":                   anyEp.Tag,
		"protocol":              "anytls",
		"server":                "2400:6180:0:d0::123:4567",
		"port":                  4443,
		"sni":                   "",
		"password":              "pass123",
		"credential_generation": 1,
	}})
	if strings.Contains(artifacts["surge.conf"], "sni=,") {
		t.Fatalf("Surge output must omit empty sni, got: %s", artifacts["surge.conf"])
	}
	rawURIs, err := base64.StdEncoding.DecodeString(artifacts["v2ray.txt"])
	if err != nil {
		t.Fatalf("decode v2ray.txt: %v", err)
	}
	if strings.Contains(string(rawURIs), "sni=") {
		t.Fatalf("URI output must omit empty sni query param, got: %s", string(rawURIs))
	}
	if strings.Contains(artifacts["mihomo.yaml"], "sni:") {
		t.Fatalf("Mihomo YAML must omit empty sni, got: %s", artifacts["mihomo.yaml"])
	}
}

func TestAutoAdoptUpgradesInferredIPv6ToTLSDomainAndKeepsPublicIPv6(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	agentHandler := AgentAPI(c)
	callAPI, _ := newV22APITestHelper(t, c, adminHandler)

	enabled := object(callAPI("POST", "/api/v1/cluster/join-token", M{
		"enabled":            true,
		"default_group_id":   "grp_au",
		"default_group_name": "澳大利亚",
		"default_region":     "au",
	}, "v6-upgrade-enable-0001").Body.Bytes())
	joinTok := str(enabled["join_token"])

	req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/join", bytes.NewReader(canonical(M{
		"join_token": joinTok,
		"hostname":   "edge-au-v6",
		"region":     "au",
		"public_key": "sbctl-singbox-" + strings.Repeat("e", 32),
		"version":    "1.14.4-sbctl.13",
	})))
	req.RemoteAddr = "[2001:db8:100::1bd]:51234"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	agentHandler.ServeHTTP(rec, req)
	if rec.Code != 201 {
		t.Fatalf("join failed: %d %s", rec.Code, rec.Body.String())
	}
	nodeID := str(object(rec.Body.Bytes())["node_id"])

	var joinHost, joinV4, joinV6 string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT public_host,public_ipv4,public_ipv6 FROM nodes WHERE id=?", nodeID)
		joinHost, joinV4, joinV6 = str(row["public_host"]), str(row["public_ipv4"]), str(row["public_ipv6"])
	})
	if joinHost != "2001:db8:100::1bd" || joinV4 != "" || joinV6 != "2001:db8:100::1bd" {
		t.Fatalf("expected inferred IPv6 archived on join, got host=%q v4=%q v6=%q", joinHost, joinV4, joinV6)
	}

	tlsTrue := true
	ft := funcTransport(func(_ NodeConnection, body M, stats bool) M {
		if stats {
			return M{"ready": true}
		}
		switch str(body["action"]) {
		case "inspect":
			return M{"node_id": nodeID, "can_adopt": true, "endpoints": []M{}}
		case "configure":
			return M{
				"node_id":         nodeID,
				"ready":           true,
				"template_hash":   strings.Repeat("7", 64),
				"engine_build_id": strings.Repeat("8", 64),
				"version":         "sing-box version 1.14.4-sbctl.13",
				"endpoints": []Endpoint{
					{InboundID: "inb_anytls", Protocol: "anytls", Tag: "anytls-in", Server: "2001:db8:100::1bd", Port: 5443, SNI: "au.example.com"},
					{InboundID: "inb_tuic", Protocol: "tuic", Tag: "tuic-in", Server: "2001:db8:100::1bd", Port: 4443, SNI: "au.example.com"},
					{InboundID: "inb_reality", Protocol: "vless", Tag: "reality-in", Server: "2001:db8:100::1bd", Port: 15319, SNI: "www.microsoft.com", TLS: &tlsTrue, RealityPublicKey: "pubKeyReality01"},
					{InboundID: "inb_ss", Protocol: "shadowsocks", Tag: "ss-in", Server: "2001:db8:100::1bd", Port: 15313, Method: "2022-blake3-aes-128-gcm", ServerPassword: "c2VydmVyS2V5MTIzNDU2Nw=="},
				},
			}
		case "protocols":
			return M{"node_id": nodeID, "inbounds": []M{}}
		default:
			return M{"node_id": nodeID}
		}
	})
	w := NewWorker(c, ft)
	job := w.ClaimNodeJob()
	if job == nil {
		t.Fatal("expected queued auto_adopt job")
	}
	w.RunNodeJob(job)

	var gotHost, gotV6, epsRaw, bindingRaw string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT n.public_host,n.public_ipv6,n.endpoints_json,m.binding_json FROM nodes n LEFT JOIN node_management m ON m.node_id=n.id WHERE n.id=?", nodeID)
		gotHost, gotV6, epsRaw, bindingRaw = str(row["public_host"]), str(row["public_ipv6"]), str(row["endpoints_json"]), str(row["binding_json"])
	})
	if gotHost != "au.example.com" {
		t.Fatalf("expected auto_adopt to upgrade inferred IPv6 public_host to au.example.com, got %q", gotHost)
	}
	if gotV6 != "2001:db8:100::1bd" {
		t.Fatalf("expected public_ipv6 to retain original IPv6, got %q", gotV6)
	}
	if boolean(object([]byte(bindingRaw))["public_host_auto_inferred"]) {
		t.Fatalf("expected public_host_auto_inferred cleared after upgrade, got %s", bindingRaw)
	}
	eps := decodeEndpoints(epsRaw)
	if len(eps) != 4 {
		t.Fatalf("expected 4 endpoints, got %d", len(eps))
	}
	for _, ep := range eps {
		if ep.Server != "au.example.com" {
			t.Fatalf("expected endpoint %s server upgraded to au.example.com, got %q", ep.Tag, ep.Server)
		}
		if ep.Tag == "reality-in" && ep.SNI != "www.microsoft.com" {
			t.Fatalf("expected reality SNI preserved, got %q", ep.SNI)
		}
	}
}

func TestAutoAdoptDoesNotOverrideExplicitIPOrRealityOnlyNode(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	adminHandler := AdminOnlyAPI(c)
	agentHandler := AgentAPI(c)
	callAPI, _ := newV22APITestHelper(t, c, adminHandler)

	enabled := object(callAPI("POST", "/api/v1/cluster/join-token", M{
		"enabled":            true,
		"default_group_id":   "grp_hk",
		"default_group_name": "香港",
		"default_region":     "hk",
	}, "v6-no-override-enable-01").Body.Bytes())
	joinTok := str(enabled["join_token"])

	postJoin := func(body M, addr string) string {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/agent/join", bytes.NewReader(canonical(body)))
		req.RemoteAddr = addr
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		agentHandler.ServeHTTP(rec, req)
		if rec.Code != 201 {
			t.Fatalf("join failed: %d %s", rec.Code, rec.Body.String())
		}
		return str(object(rec.Body.Bytes())["node_id"])
	}

	// Case A: explicit IP public_host must NOT be overwritten even when TLS domain exists.
	explicitID := postJoin(M{
		"join_token":  joinTok,
		"hostname":    "explicit-ip-node",
		"public_host": "2001:db8:200::1",
		"public_key":  "sbctl-singbox-" + strings.Repeat("f", 32),
		"version":     "1.14.4-sbctl.13",
	}, "[2001:db8:200::1]:51234")

	// Case B: inferred IPv6 with Reality-only endpoint must NOT pick camouflage domain www.microsoft.com.
	realityID := postJoin(M{
		"join_token": joinTok,
		"hostname":   "reality-only-node",
		"public_key": "sbctl-singbox-" + strings.Repeat("a", 32),
		"version":    "1.14.4-sbctl.13",
	}, "[2001:db8:200::2]:51235")

	tlsTrue := true
	ft := funcTransport(func(_ NodeConnection, body M, stats bool) M {
		if stats {
			return M{"ready": true}
		}
		nid := str(body["node_id"])
		switch str(body["action"]) {
		case "inspect":
			return M{"node_id": nid, "can_adopt": true, "endpoints": []M{}}
		case "configure":
			if nid == explicitID {
				return M{
					"node_id":         nid,
					"ready":           true,
					"template_hash":   strings.Repeat("1", 64),
					"engine_build_id": strings.Repeat("2", 64),
					"version":         "sing-box version 1.14.4-sbctl.13",
					"endpoints":       []Endpoint{{InboundID: "inb_exp", Protocol: "anytls", Tag: "anytls-in", Server: "2001:db8:200::1", Port: 5443, SNI: "hk.example.com"}},
				}
			}
			return M{
				"node_id":         nid,
				"ready":           true,
				"template_hash":   strings.Repeat("3", 64),
				"engine_build_id": strings.Repeat("4", 64),
				"version":         "sing-box version 1.14.4-sbctl.13",
				"endpoints":       []Endpoint{{InboundID: "inb_real", Protocol: "vless", Tag: "reality-in", Server: "2001:db8:200::2", Port: 443, SNI: "www.microsoft.com", TLS: &tlsTrue, RealityPublicKey: "pubKeyReality02"}},
			}
		case "protocols":
			return M{"node_id": nid, "inbounds": []M{}}
		default:
			return M{"node_id": nid}
		}
	})
	w := NewWorker(c, ft)
	for {
		job := w.ClaimNodeJob()
		if job == nil {
			break
		}
		w.RunNodeJob(job)
	}

	var explicitHost, realityHost, realityV6 string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		explicitHost = str(d.Value("SELECT public_host FROM nodes WHERE id=?", explicitID))
		r := d.One("SELECT public_host,public_ipv6 FROM nodes WHERE id=?", realityID)
		realityHost, realityV6 = str(r["public_host"]), str(r["public_ipv6"])
	})
	if explicitHost != "2001:db8:200::1" {
		t.Fatalf("expected explicit IP public_host preserved, got %q", explicitHost)
	}
	if realityHost != "2001:db8:200::2" || realityV6 != "2001:db8:200::2" {
		t.Fatalf("expected reality-only node to keep IPv6 and ignore camouflage SNI, got host=%q v6=%q", realityHost, realityV6)
	}
}

func TestResolveNodeProbeTargetsRespectsSubscriptionAddressMode(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	zeros := strings.Repeat("0", 64)
	eps := []Endpoint{{InboundID: "inb_anytls", Protocol: "anytls", Tag: "anytls-in", Server: "2001:db8:300::1", Port: 5443, SNI: "au.example.com"}}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec(
			"INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,public_ipv6,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,enabled,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,1,?)",
			"node_mode_probe", "Mode Probe", "au", "澳大利亚", "2001:db8:300::1", "au.example.com", "198.51.100.29", "2001:db8:300::1", "ipv4_only", "{}", string(canonical(eps)), zeros, "sha256:"+zeros, now(),
		)
	})
	var got []Endpoint
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		got, _ = resolveNodeProbeTargets(d, "node_mode_probe")
	})
	if len(got) != 1 || got[0].Server != "198.51.100.29" || got[0].SNI != "au.example.com" {
		t.Fatalf("expected ipv4_only probe target to dial public_ipv4 with SNI preserved, got %+v", got)
	}

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET subscription_address_mode='ipv6_only' WHERE id='node_mode_probe'")
	})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		got, _ = resolveNodeProbeTargets(d, "node_mode_probe")
	})
	if len(got) != 1 || got[0].Server != "2001:db8:300::1" || got[0].SNI != "au.example.com" {
		t.Fatalf("expected ipv6_only probe target to dial public_ipv6 with SNI preserved, got %+v", got)
	}
}
