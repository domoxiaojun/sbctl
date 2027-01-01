package sbctl

import (
	"context"
	"testing"
	"time"
)

func TestPreflightAgentHandoffRejectsCachedSession(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	old := registerFleetAgent(c, "node_hk", "100.70.0.10", "handoff-registration-old")
	c.AgentPoll(old) // Warm the original process's identity cache.
	handoff := &Control{Settings: c.Settings, Vault: c.Vault, Hub: NewAgentHub()}
	current := registerFleetAgent(handoff, "node_hk", "100.70.0.10", "handoff-registration-new")
	ctx, _, cleanup := c.hub().registerPollSession("node_hk", context.Background())
	defer cleanup()

	t.Run("idle poll", func(t *testing.T) {
		expectFault(t, "AGENT_UNAUTHORIZED", func() { c.AgentPollWait(context.Background(), old, time.Millisecond) })
	})
	t.Run("config only", func(t *testing.T) {
		expectFault(t, "AGENT_UNAUTHORIZED", func() { c.AgentTelemetry(old, M{"config_event_seq": 2, "runtime_epoch": "previous"}) })
	})
	report := M{
		"snapshot":         historySnapshot(1, now(), "100", "10"),
		"live":             M{"sampled_at": now(), "upload_bps": 5, "download_bps": 2, "active_connections": 1},
		"config_event_seq": 2, "runtime_epoch": "previous",
	}
	t.Run("same-version telemetry", func(t *testing.T) {
		expectFault(t, "AGENT_UNAUTHORIZED", func() { c.AgentTelemetry(old, report) })
	})
	if seq, _, _, _ := c.hub().ObservedConfigEvent("node_hk"); ctx.Err() != nil || seq != 0 {
		t.Fatal("previous registration displaced poll or runtime evidence")
	}
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		if d.Value("SELECT 1 FROM snapshots") != nil || d.Value("SELECT 1 FROM live_minutes") != nil {
			t.Fatal("previous registration wrote durable traffic after handoff")
		}
	})
	report["runtime_epoch"] = "current"
	if c.AgentTelemetry(current, report)["accepted"] != true {
		t.Fatal("new registration could not report")
	}
}

func TestPreflightAgentAcknowledgesReplayedPageWithoutRewinding(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	token := registerFleetAgent(c, "node_hk", "100.70.0.10", "page-ack-registration")
	at := now()
	snap := historySnapshot(1, at, "100", "20")
	snap.ConnectionFeed, snap.ConnectionSeq = true, 2
	snap.Seal()
	for _, page := range []struct {
		after, next int
		id          string
	}{{0, 1, "a"}, {1, 2, "b"}, {0, 1, "a"}} {
		reply := c.AgentTelemetry(token, M{
			"snapshot": snap, "connection_after": page.after, "connection_next": page.next,
			"connections": []TrafficConnection{{ID: page.id, StartedAt: at, Upload: "1", Download: "2"}},
		})
		if got := integer(reply["acked_connection_seq"]); got != int64(page.next) {
			t.Errorf("Agent requires exact page ack %d, got %d", page.next, got)
		}
	}
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		if integer(d.Value("SELECT seq FROM connection_cursors WHERE node_id='node_hk'")) != 2 ||
			integer(d.Value("SELECT count(*) FROM connections")) != 2 {
			t.Fatal("replay moved the cursor or duplicated connections")
		}
	})
}

type preflightSnapshot M

func (s preflightSnapshot) Call(_ NodeConnection, body M, _ bool) M {
	if body["action"] != "config_snapshot" {
		fail("UNEXPECTED_ACTION", "unexpected transport call")
	}
	return M(s)
}

func TestPreflightConfigRejectsUnappliedAndAutoHealsSequenceDrift(t *testing.T) {
	t.Parallel()
	t.Run("not applied", func(t *testing.T) {
		c, w, bridge, _ := syncFixture(t)
		snap := object(canonical(snapshotConfig(bridge.a.Settings, bridge.e)))
		snap["event_seq"] = 3
		w.Transport = preflightSnapshot(snap)
		w.SyncConfigSnapshots()
		// A legacy omission is not a negative acknowledgement of an
		// already verified event in the same runtime.
		w.Transport = preflightSnapshot(without(snap, "applied"))
		w.SyncConfigSnapshots()
		if syncState(c) != "synced" {
			t.Fatal("legacy snapshot invalidated existing proof")
		}
		c.CreateUser("admin", "preflight-queued-user-01", CreateUser{DisplayName: "待下发", GroupIDs: []string{"grp_hk"}}, nil)
		task := w.Claim()
		if task == nil {
			t.Fatal("missing queued authorization")
		}
		unapplied := object(canonical(snap))
		unapplied["applied"] = false
		w.Transport = preflightSnapshot(unapplied)
		w.SyncConfigSnapshots()
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			row := d.One("SELECT state,error_code,event_seq,semantic_hash FROM node_config_snapshots WHERE node_id='node_hk'")
			if row["state"] != "pending_restart" || str(row["error_code"]) != "" || integer(row["event_seq"]) != 3 || row["semantic_hash"] != snap["semantic_hash"] {
				t.Errorf("unapplied snapshot state mismatch: %v", row)
			}
			if len(grantableEndpoints(d, d.One("SELECT * FROM nodes WHERE id='node_hk'"))) != 0 {
				t.Error("node remained grantable while pending_restart")
			}
		})
		expectFault(t, "CONFIG_SYNC_PENDING", func() { w.Request(task) })
		w.Transport = preflightSnapshot(snap)
		w.SyncConfigSnapshots()
		if syncState(c) != "synced" {
			t.Fatal("trusted snapshot did not restore authorization")
		}
		w.Request(task)
	})

	for _, tc := range []struct {
		name   string
		change func(M)
	}{
		{"rollback", func(s M) { s["event_seq"] = 1 }},
		{"divergent", func(s M) {
			config := M{"log": M{"level": "warn"}}
			s["config"], s["semantic_hash"], s["config_hash"] = config, digest(config), digest(config)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, w, bridge, _ := syncFixture(t)
			snap := object(canonical(snapshotConfig(bridge.a.Settings, bridge.e)))
			snap["event_seq"] = 3
			w.Transport = preflightSnapshot(snap)
			w.SyncConfigSnapshots()
			if syncState(c) != "synced" {
				t.Fatal("initial snapshot not synced")
			}
			rebased := object(canonical(snap))
			tc.change(rebased)
			w.Transport = preflightSnapshot(rebased)
			w.SyncConfigSnapshots()
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				row := d.One("SELECT state,error_code,event_seq,semantic_hash FROM node_config_snapshots WHERE node_id='node_hk'")
				if row["state"] != "synced" || str(row["error_code"]) != "" || integer(row["event_seq"]) != integer(rebased["event_seq"]) || row["semantic_hash"] != rebased["semantic_hash"] {
					t.Fatalf("expected auto-healed synced snapshot, got %v", row)
				}
				if len(grantableEndpoints(d, d.One("SELECT * FROM nodes WHERE id='node_hk'"))) == 0 {
					t.Fatal("auto-healed node should remain grantable")
				}
				if integer(d.Value("SELECT count(*) FROM audit WHERE action='config_rebased' AND target_id='node_hk'")) == 0 {
					t.Fatal("expected config_rebased audit log")
				}
			})
		})
	}
}
