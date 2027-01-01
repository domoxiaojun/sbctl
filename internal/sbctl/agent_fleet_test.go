package sbctl

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func registerFleetAgent(c *Control, id, peer, key string) string {
	reg := c.CreateAgentRegistration("admin", key, id)
	return str(c.AgentRegister(M{"node_id": id, "registration_code": reg["registration_code"], "public_key": strings.Repeat(id, 6)}, peer)["agent_token"])
}

func TestAgentTelemetryThrottlesUnchangedVersions(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	token := registerFleetAgent(c, "node_hk", "100.70.0.10", "fleet-test-versions")
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("CREATE TABLE writes(version TEXT)")
		d.Exec("CREATE TRIGGER track_writes AFTER UPDATE ON agents BEGIN INSERT INTO writes VALUES(new.version); END")
	})
	send := func(version string) { c.AgentTelemetry(token, M{"version": version}) }
	assertWrites := func(count int64, version string) {
		t.Helper()
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			if got := integer(d.Value("SELECT count(*) FROM writes")); got != count || d.Value("SELECT version FROM agents") != version {
				t.Fatalf("expected %d writes, version %s; got %v", count, version, d.Rows("SELECT * FROM writes"))
			}
		})
	}
	send("v1")
	for range 4 {
		send("v1")
	}
	send("bad\nversion")
	assertWrites(1, "v1")
	var wg sync.WaitGroup
	for range 5 {
		wg.Go(func() { send("v2") })
	}
	wg.Wait()
	send("v2")
	assertWrites(2, "v2")
	transaction(c.Settings.ControlDB, true, func(d *DB) { d.Exec("UPDATE agents SET last_seen=?", nowMinus(agentHeartbeatIntervalSecs+5)) })
	c.hub().invalidateAgentAuth("node_hk")
	send("v2")
	send("v2")
	assertWrites(4, "v2") // Includes the manual timestamp update.
}

func TestAgentFleetConfigAndReconnect(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	registerSecondHKNode(c, "node_hk2", "100.70.0.11")
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, AgentTransport{Control: c, Timeout: 3 * time.Second})
	type agent struct{ id, peer, token, epoch string }
	a := &agent{id: "node_hk", peer: "100.70.0.10", epoch: "a@1"}
	b := &agent{id: "node_hk2", peer: "100.70.0.11", epoch: "b@1"}
	for _, n := range []*agent{a, b} {
		n.token = registerFleetAgent(c, n.id, n.peer, "fleet-registration-"+n.id)
	}
	config := M{"log": M{"level": "info"}}
	sem := digest(config)
	report := func(n *agent, epoch string) {
		c.AgentTelemetryPeer(n.token, n.peer, M{"node_id": n.id, "version": "build-" + n.id, "config_event_seq": 1, "semantic_hash": sem, "runtime_epoch": epoch})
	}
	var wg sync.WaitGroup
	for _, n := range []*agent{a, b} {
		wg.Go(func() { report(n, n.epoch) })
	}
	wg.Wait()
	expectFault(t, "NODE_IDENTITY", func() { c.AgentTelemetryPeer(a.token, a.peer, M{"node_id": b.id}) })
	// Run the real controller queue, long poll, receipt and snapshot paths.
	var commands int64
	reconcile := func(expected ...*agent) {
		t.Helper()
		for _, n := range expected {
			wg.Go(func() {
				cmd := mapping(c.AgentPollWaitPeer(context.Background(), n.token, n.peer, 3*time.Second)["command"])
				if cmd["action"] != "config_snapshot" {
					t.Errorf("%s: expected snapshot, got %v", n.id, cmd["action"])
					return
				}
				snap := M{"node_id": n.id, "event_seq": 1, "semantic_hash": sem, "runtime_epoch": n.epoch, "config": config, "config_hash": sem, "template_hash": sem, "applied": true}
				c.AgentReceiptPeer(n.token, n.peer, M{"command_id": cmd["id"], "result": snap})
			})
		}
		w.SyncConfigSnapshots()
		wg.Wait()
		commands += int64(len(expected))
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			if got := integer(d.Value("SELECT COUNT(*) FROM agent_commands")); got != commands {
				t.Fatalf("got %d commands, want %d", got, commands)
			}
			for _, n := range []*agent{a, b} {
				row := d.One("SELECT runtime_epoch,state FROM node_config_snapshots WHERE node_id=?", n.id)
				if row["runtime_epoch"] != n.epoch || row["state"] != "synced" || d.Value("SELECT version FROM agents WHERE node_id=?", n.id) != "build-"+n.id {
					t.Fatalf("unexpected snapshot or version for %s: %v", n.id, row)
				}
			}
		})
	}
	reconcile(a, b)
	reconcile()
	// With A offline, B can restart and reconcile using its existing credentials.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE agents SET last_seen=? WHERE node_id=?", nowMinus(120), a.id)
	})
	b.epoch = "b@2"
	report(b, b.epoch)
	reconcile(b)
	old := a.token
	a.token = registerFleetAgent(c, a.id, a.peer, "fleet-reconnect-node-hk")
	expectFault(t, "AGENT_UNAUTHORIZED", func() { c.AgentPoll(old) })
	a.epoch = "a@2"
	report(a, a.epoch)
	report(b, b.epoch)
	reconcile(a)
	reconcile()
	// A legacy reporter does not provide an epoch: bound the fast path's age.
	report(b, "")
	reconcile()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE node_config_snapshots SET checked_at=? WHERE node_id=?", nowMinus(601), b.id)
	})
	reconcile(b)
	reconcile()

	// A bad saved connection must not prevent later nodes from reconciling.
	var saved string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		saved = str(d.Value("SELECT connection_json FROM nodes WHERE id=?", a.id))
		d.Exec("UPDATE nodes SET connection_json='{}' WHERE id=?", a.id)
	})
	report(a, "unconfirmed")
	b.epoch = "b@3"
	report(b, b.epoch)
	reconcile(b)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if d.Value("SELECT error_code FROM node_config_snapshots WHERE node_id=?", a.id) != "CONNECTION_INVALID" {
			t.Fatal("missing per-node sync error")
		}
		d.Exec("UPDATE nodes SET connection_json=? WHERE id=?", saved, a.id)
	})
	// Matching telemetry is not proof that the failed sync recovered.
	report(a, a.epoch)
	reconcile(a)
	reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM node_config_snapshots WHERE error_code<>''")) != 0 {
			t.Fatal("a valid snapshot did not clear the transient sync error")
		}
	})
}

func TestAgentRegistrationResetsOnlyReplacedRuntime(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	registerSecondHKNode(c, "node_hk2", "100.70.0.11")
	registerFleetAgent(c, "node_hk", "100.70.0.10", "fleet-registration-first")
	registerFleetAgent(c, "node_hk2", "100.70.0.11", "fleet-registration-other")
	h := c.hub()
	ctx, _, cleanup := h.registerPollSession("node_hk", context.Background())
	defer cleanup()
	ids := []string{"node_hk", "node_hk2"}
	for _, id := range ids {
		h.updateLive(id, M{"sampled_at": now(), "upload_bps": 1, "download_bps": 2, "active_connections": 1}, 7, "hash", false)
	}
	started := time.Now().UTC()
	registerFleetAgent(c, "node_hk", "100.70.0.10", "fleet-registration-replacement")
	// A report which began before rotation but completed afterwards.
	h.applyLive("node_hk", liveSample{SampledAt: started}, true, started, 8, "hash", "prior", false)
	a, _, _, _ := h.ObservedConfigEvent("node_hk")
	b, _, _, _ := h.ObservedConfigEvent("node_hk2")
	if a != 0 || b != 7 || ctx.Err() == nil || integer(h.LiveSnapshot(ids)["fresh_node_count"]) != 1 {
		t.Fatal("replacement must discard only its own old runtime, metrics, and poll session")
	}
}

func TestAgentClaimAndReceiptAcrossRegistrationChange(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	old := registerFleetAgent(c, "node_hk", "100.70.0.10", "fleet-claim-original")
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("CREATE TABLE touches(node_id TEXT)")
		d.Exec("CREATE TRIGGER track_touches AFTER UPDATE ON agents BEGIN INSERT INTO touches VALUES(new.node_id); END")
		payload := c.Vault.Encrypt(M{"body": M{"action": "check"}})
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,created_at,updated_at) VALUES ('cmd_first','node_hk','check',?,?,?)", payload, now(), now())
	})
	if mapping(c.AgentPoll(old)["command"])["id"] != "cmd_first" {
		t.Fatal("expected a claimed command")
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if got := integer(d.Value("SELECT count(*) FROM touches")); got != 1 {
			t.Errorf("one command claim wrote %d heartbeats", got)
		}
	})
	// Separate API and worker caches share SQLite. A late delivery must be
	// checked against the durable registration, not only the cached identity.
	other := &Control{Settings: c.Settings, Vault: c.Vault, Hub: NewAgentHub()}
	current := registerFleetAgent(other, "node_hk", "100.70.0.10", "fleet-claim-replaced")
	receipt := M{"command_id": "cmd_first", "result": M{"node_id": "node_hk"}}
	expectFault(t, "AGENT_UNAUTHORIZED", func() { c.AgentReceipt(old, receipt) })
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.Value("SELECT state FROM agent_commands WHERE id='cmd_first'") != "running" {
			t.Fatal("superseded receipt changed command state")
		}
	})
	c.releaseClaimedCommand("node_hk", "cmd_first")
	if mapping(c.AgentPoll(current)["command"])["id"] != "cmd_first" {
		t.Fatal("replacement could not resume released command")
	}
	c.AgentReceipt(current, receipt)
	c.AgentReceipt(current, receipt)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.Value("SELECT state FROM agent_commands WHERE id='cmd_first'") != "done" {
			t.Fatal("valid repeated receipt did not settle the command")
		}
	})
}

func TestAgentConfigEvidenceExpiresAndDoesNotRegress(t *testing.T) {
	t.Parallel()
	h := NewAgentHub()
	at := time.Now().UTC()
	h.applyLive("node_hk", liveSample{}, false, at.Add(-2*time.Minute), 1, "same", "expired", false)
	if seq, _, _, _ := h.ObservedConfigEvent("node_hk"); seq != 0 {
		t.Fatal("stale telemetry cannot justify skipping a config snapshot")
	}
	h.applyLive("node_hk", liveSample{}, false, at, 1, "same", "current", false)
	h.applyLive("node_hk", liveSample{}, false, at.Add(-time.Second), 1, "same", "older", false)
	if _, _, epoch, _ := h.ObservedConfigEvent("node_hk"); epoch != "current" {
		t.Fatal("a late report replaced newer runtime evidence")
	}
}

func TestAgentRoutingRejectsAmbiguousAddress(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	expectFault(t, "NODE_EXISTS", func() { registerSecondHKNode(c, "node_hk2", "100.70.0.10") })
	registerSecondHKNode(c, "node_hk2", "100.70.0.11")
	registerFleetAgent(c, "node_hk", "100.70.0.10", "fleet-address-node-hk")
	registerFleetAgent(c, "node_hk2", "100.70.0.11", "fleet-address-node-hk2")
	// Legacy CLI imports could bind two node IDs to one address.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET management_address='100.70.0.10' WHERE id='node_hk2'")
	})
	link := NodeConnection{Address: "100.70.0.10"}
	tr := AgentTransport{Control: c}
	expectFault(t, "NODE_IDENTITY", func() { tr.resolveNodeID(link, M{"action": "diagnose"}) })
	if tr.resolveNodeID(link, M{"action": "config_snapshot", "node_id": "node_hk2"}) != "node_hk2" {
		t.Fatal("explicit node identity must not be guessed from address")
	}
}
