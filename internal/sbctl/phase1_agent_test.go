package sbctl

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestOrphanedQueuedAgentCommandsExpireAcrossRestart(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	reg := c.CreateAgentRegistration("admin", "orphan-cmd-reg-0001", "node_hk")
	tok := str(c.AgentRegister(M{"node_id": "node_hk", "registration_code": reg["registration_code"], "public_key": strings.Repeat("k", 40)}, "100.70.0.10")["agent_token"])

	link := parseConnection(M{"address": "100.70.0.10"})
	short := AgentTransport{Control: c, Timeout: 80 * time.Millisecond}
	expectFault(t, "NODE_UNREACHABLE", func() { short.Call(link, M{"action": "restart"}, false) })

	// Simulate an in-flight command orphaned in queued state when the controller restarts.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cipher := c.Vault.Encrypt(M{"body": M{"action": "restart"}, "stats": false})
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at,expires_at) VALUES (?,?,?,?,?,?,?,?)", "acmd_orphan", "node_hk", "restart", cipher, "queued", now(), now(), timestamp()-10)
	})

	c2 := NewControl(c.Settings)
	c2.Initialize()

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,error_code FROM agent_commands WHERE id='acmd_orphan'")
		if row == nil || row["state"] != "failed" || row["error_code"] != "NODE_UNREACHABLE" {
			t.Fatalf("orphaned queued command did not expire on restart: %v", row)
		}
	})
	if poll := c2.AgentPoll(tok); poll["command"] != nil {
		t.Fatalf("expired orphaned command was delivered on poll: %v", poll)
	}
}

func TestAgentPeerAddressBindingRejectsLateralSpoofing(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	handler := API(c)

	reg := c.CreateAgentRegistration("admin", "lateral-bind-reg-001", "node_hk")
	code := str(reg["registration_code"])

	call := func(method, path string, body any, peer, tok string) *httptest.ResponseRecorder {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, path, bytes.NewReader(canonical(body)))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		r.RemoteAddr = peer
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	pubKey := strings.Repeat("p", 40)
	// Another Tailnet peer attempting to register as node_hk must be rejected without consuming the code.
	spoofReg := call("POST", "/api/v1/agent/register", M{"node_id": "node_hk", "registration_code": code, "public_key": pubKey}, "100.70.0.99:5000", "")
	if spoofReg.Code != http.StatusForbidden || str(object(spoofReg.Body.Bytes())["code"]) != "AGENT_ORIGIN_REJECTED" {
		t.Fatalf("expected 403 AGENT_ORIGIN_REJECTED for spoofed register, got %d %s", spoofReg.Code, spoofReg.Body.String())
	}

	realReg := call("POST", "/api/v1/agent/register", M{"node_id": "node_hk", "registration_code": code, "public_key": pubKey}, "100.70.0.10:5000", "")
	if realReg.Code != http.StatusCreated {
		t.Fatalf("expected real peer register 201, got %d %s", realReg.Code, realReg.Body.String())
	}
	tok := str(object(realReg.Body.Bytes())["agent_token"])

	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/agent/poll?wait=0", nil},
		{"POST", "/api/v1/agent/receipt", M{"command_id": "acmd_none", "result": M{}}},
		{"POST", "/api/v1/agent/telemetry", M{"live": M{"upload_bps": 1, "download_bps": 2, "active_connections": 0, "sampled_at": now()}}},
	} {
		w := call(tc.method, tc.path, tc.body, "100.70.0.99:5001", tok)
		if w.Code != http.StatusForbidden || str(object(w.Body.Bytes())["code"]) != "AGENT_ORIGIN_REJECTED" {
			t.Fatalf("expected 403 AGENT_ORIGIN_REJECTED on %s from wrong tailnet peer, got %d %s", tc.path, w.Code, w.Body.String())
		}
	}

	for _, peer := range []string{"100.70.0.10:5001", "127.0.0.1:5001"} {
		if w := call("GET", "/api/v1/agent/poll?wait=0", nil, peer, tok); w.Code != http.StatusOK {
			t.Fatalf("expected poll 200 for %s, got %d %s", peer, w.Code, w.Body.String())
		}
		if w := call("POST", "/api/v1/agent/telemetry", M{"live": M{"upload_bps": 1, "download_bps": 2, "active_connections": 0, "sampled_at": now()}}, peer, tok); w.Code != http.StatusOK {
			t.Fatalf("expected telemetry 200 for %s, got %d %s", peer, w.Code, w.Body.String())
		}
	}
}

func TestVLESSClonePreservesVisionFlowAndSubscriptionCleanup(t *testing.T) {
	t.Parallel()
	s := NodeSettings{
		NodeID:       "node_vless",
		StateDir:     t.TempDir(),
		ConfigDir:    t.TempDir(),
		TemplateHash: strings.Repeat("a", 64),
	}
	config := M{
		"inbounds": []any{
			M{
				"type":        "vless",
				"tag":         "vless-in",
				"listen":      "::",
				"listen_port": 443,
				"users": []any{
					M{"name": "seed", "uuid": uuid.NewString(), "flow": "xtls-rprx-vision"},
				},
			},
		},
		"outbounds": []any{M{"type": "direct", "tag": "direct"}},
	}
	template := object(canonical(config))
	disabled := M{"inbounds": []any{}}
	p := ProtocolChange{
		Action:    "create",
		BaseHash:  catalogFor(s, config, disabled).Hash,
		Tag:       "vless-2",
		SourceTag: "vless-in",
		Listen:    "0.0.0.0",
		Port:      20443,
		Username:  "local_vless",
		UUID:      uuid.NewString(),
	}
	_, nextConfig, _, _ := planProtocol(s, config, template, disabled, p)
	cloned := findInbound(nextConfig, "vless-2")
	users := array(cloned["users"])
	if len(users) != 1 || str(mapping(users[0])["flow"]) != "xtls-rprx-vision" {
		t.Fatalf("cloned VLESS inbound lost flow attribute: %v", cloned)
	}

	store := PublicStore{Root: t.TempDir()}
	rawToken := token(48)
	key := hash([]byte(rawToken))
	for rev := int64(1); rev <= 4; rev++ {
		files := map[string]string{
			"surge.conf":  fmt.Sprintf("[General]\n# rev %d\n", rev),
			"mihomo.yaml": fmt.Sprintf("mixed-port: %d\n", 7890+rev),
		}
		store.Publish(key, rev, files)
	}
	for _, stale := range []string{"1", "2"} {
		if exists(filepath.Join(store.Root, "data", key, stale)) {
			t.Fatalf("stale subscription revision %s was not pruned", stale)
		}
	}
	for _, kept := range []string{"3", "4"} {
		if !exists(filepath.Join(store.Root, "data", key, kept)) {
			t.Fatalf("expected subscription revision %s to remain", kept)
		}
	}
	if !bytes.Contains(store.Read(rawToken, "surge.conf"), []byte("rev 4")) {
		t.Fatal("latest published subscription unreadable")
	}

	store.Revoke(key)
	if exists(filepath.Join(store.Root, "data", key)) {
		t.Fatal("revoked subscription files remained on disk")
	}
	expectFault(t, "NOT_FOUND", func() { store.Read(rawToken, "surge.conf") })
}
