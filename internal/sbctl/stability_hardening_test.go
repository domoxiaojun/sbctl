package sbctl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublicStoreIsolatedReadOnlySubscriptionAndTrustedProxy(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(publicAccessWriter.flushOnce)
	pubRoot := filepath.Join(tmp, "subscriptions")
	accessDir := filepath.Join(tmp, "subscription-access")
	writerStore := PublicStore{Root: pubRoot, AccessDir: accessDir}
	tok := token(48)
	key := hash([]byte(tok))
	writerStore.Publish(key, 1, map[string]string{
		"surge.conf":  "demo = anytls, 1.2.3.4, 443",
		"mihomo.yaml": "proxies:\n  - name: demo\n",
	}, M{"userinfo": "upload=10; download=20; total=100"})

	// Lock subscription root as read-only while keeping AccessDir writable.
	check(os.Chmod(filepath.Join(pubRoot, "data", key, "1"), 0555))
	check(os.Chmod(filepath.Join(pubRoot, "data", key), 0555))
	check(os.Chmod(filepath.Join(pubRoot, "data"), 0555))
	check(os.Chmod(pubRoot, 0555))
	defer func() {
		_ = os.Chmod(pubRoot, 0755)
		_ = os.Chmod(filepath.Join(pubRoot, "data"), 0755)
		_ = os.Chmod(filepath.Join(pubRoot, "data", key), 0755)
		_ = os.Chmod(filepath.Join(pubRoot, "data", key, "1"), 0755)
	}()

	handler := PublicAPIWithOptions(PublicStore{Root: pubRoot, AccessDir: accessDir}, []string{"127.0.0.1", "::1"})
	req := httptest.NewRequest("GET", "/s/"+tok+"/surge.conf", nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("X-Forwarded-For", "198.51.100.77, 127.0.0.1")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 with isolated AccessDir on ro root, got %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Subscription-Userinfo") != "upload=10; download=20; total=100" {
		t.Fatalf("missing userinfo header: %q", w.Header().Get("Subscription-Userinfo"))
	}

	// ReadAccess must read without locking even when Root is read-only.
	acc := PublicStore{Root: pubRoot, AccessDir: accessDir}.ReadAccess(key)
	items := array(acc["items"])
	if len(items) != 1 || str(mapping(items[0])["ip"]) != "198.51.100.77" {
		t.Fatalf("expected trusted proxy IP in access log, got %#v", acc)
	}

	// Access logging failures must degrade safely without breaking subscription delivery.
	brokenFile := filepath.Join(tmp, "not-a-directory")
	atomicWrite(brokenFile, []byte("x"), 0644)
	degraded := PublicAPIWithOptions(PublicStore{Root: pubRoot, AccessDir: brokenFile}, nil)
	req2 := httptest.NewRequest("GET", "/s/"+tok+"/mihomo.yaml", nil)
	req2.RemoteAddr = "203.0.113.10:5555"
	w2 := httptest.NewRecorder()
	degraded.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("subscription download failed when access audit dir unusable: %d %s", w2.Code, w2.Body.String())
	}
}

func TestAgentHubSinglePollSessionAuthGenDisconnectReleaseAndLateReceipt(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	reg := c.CreateAgentRegistration("admin", "stab-agent-reg-001", "node_hk")
	tok := str(c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        strings.Repeat("k", 40),
	}, "100.70.0.10")["agent_token"])

	// Stale authGen cannot re-populate revoked agent token cache.
	staleGen := c.hub().currentAuthGen()
	c.hub().invalidateAgentAuth("node_hk")
	c.hub().storeAgentAuth("revoked-hash", cachedAgentAuth{
		nodeID:  "node_hk",
		expires: time.Now().Add(time.Minute),
	}, staleGen)
	if _, ok := c.hub().lookupAgentAuth("revoked-hash", time.Now()); ok {
		t.Fatal("stale authGen polluted agent auth cache")
	}

	// Bad active item counter is rejected safely by readLiveSample and guarded inside applyLive without panic or deadlock.
	c.hub().updateLive("node_hk", M{
		"sampled_at":         now(),
		"upload_bps":         100,
		"download_bps":       200,
		"active_connections": 1,
		"rate_valid":         true,
		"active_items": []M{{
			"connection_id":  "bad-counter",
			"upload_bytes":   "not-a-number",
			"download_bytes": "500",
		}},
	}, 0, "", false)
	if snap := c.hub().LiveSnapshot([]string{"node_hk"}); integer(snap["fresh_node_count"]) != 0 {
		t.Fatalf("expected invalid counter live sample to be rejected, got: %v", snap)
	}
	tsLive := time.Now().UTC()
	c.hub().applyLive("node_hk", liveSample{
		SampledAt:         tsLive,
		UploadBps:         100,
		DownloadBps:       200,
		ActiveConnections: 1,
		RateValid:         true,
		ActiveItems: []TrafficConnection{{
			ID:       "bad-counter",
			Upload:   "not-a-number",
			Download: "500",
		}},
	}, true, tsLive, 0, "", "", false)
	if snap := c.hub().LiveSnapshot([]string{"node_hk"}); integer(snap["fresh_node_count"]) != 1 {
		t.Fatalf("unexpected live snapshot after applyLive bad item counter: %v", snap)
	}

	// Concurrent poll sessions for the same node cancel the older waiter and wake only the active one.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel1()
	res1 := make(chan M, 1)
	go func() {
		res1 <- c.AgentPollWaitPeer(ctx1, tok, "", 5*time.Second)
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		c.hub().mu.RLock()
		_, waiting := c.hub().pollSessions["node_hk"]
		c.hub().mu.RUnlock()
		if waiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	res2 := make(chan M, 1)
	go func() {
		res2 <- c.AgentPollWaitPeer(ctx2, tok, "", 5*time.Second)
	}()

	select {
	case first := <-res1:
		if first["command"] != nil {
			t.Fatalf("superseded poll session should not claim a command: %v", first)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("older poll session was not cancelled when newer session registered")
	}

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cipher := c.Vault.Encrypt(M{"body": M{"action": "check"}, "stats": false})
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,created_at,updated_at) VALUES (?,?,?,?,?,?)", "acmd_sess", "node_hk", "check", cipher, now(), now())
	})
	c.hub().notifyCommand("node_hk")

	select {
	case second := <-res2:
		if str(mapping(second["command"])["id"]) != "acmd_sess" {
			t.Fatalf("active poll session missed command: %v", second)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("active poll session did not receive command")
	}

	// Simulate response write disconnect: releaseClaimedCommand returns the command to queued.
	c.releaseClaimedCommand("node_hk", "acmd_sess")
	reclaimed := c.AgentPollWaitPeer(context.Background(), tok, "", 0)
	if str(mapping(reclaimed["command"])["id"]) != "acmd_sess" {
		t.Fatalf("released command was not reclaimed immediately: %v", reclaimed)
	}

	// Simulate timeout marking the command as failed(NODE_UNREACHABLE) before late receipt arrives.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE agent_commands SET state='failed',error_code='NODE_UNREACHABLE',lease_until=0 WHERE id='acmd_sess'")
	})
	c.AgentReceiptPeer(tok, "", M{"command_id": "acmd_sess", "result": M{"node_id": "node_hk", "ready": true}})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,error_code,response_ciphertext FROM agent_commands WHERE id='acmd_sess'")
		if str(row["state"]) != "done" || row["error_code"] != nil || str(row["response_ciphertext"]) == "" {
			t.Fatalf("late receipt was not accepted for timed-out command: %v", row)
		}
	})
}
