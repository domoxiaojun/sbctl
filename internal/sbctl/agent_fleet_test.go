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
	transaction(c.Settings.ControlDB, true, func(d *DB) { d.Exec("UPDATE agents SET last_seen=?", nowMinus(20)) })
	c.hub().invalidateAgentAuth("node_hk")
	send("v2")
	send("v2")
	assertWrites(4, "v2") // Includes the manual timestamp update.
}

func TestAgentFleetConfigAndReconnect(t *testing.T) {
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
}
