package sbctl

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestAgentRegistrationPollAndReceipt(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	registration := c.CreateAgentRegistration("admin", "agent-reg-key-0001", "node_hk")
	replay := c.CreateAgentRegistration("admin", "agent-reg-key-0001", "node_hk")
	if digest(registration) != digest(replay) {
		t.Fatal("agent registration creation was not idempotent")
	}
	if bytes.Contains(readDBWithWAL(c.Settings.ControlDB), []byte(str(registration["registration_code"]))) {
		t.Fatal("plaintext registration code stored in database")
	}
	expectFault(t, "INVALID_REQUEST", func() {
		c.AgentRegister(M{"node_id": "node_hk", "registration_code": registration["registration_code"], "public_key": "too-short"}, "100.70.0.10")
	})
	pubKey := "sbctl-ed25519-AAAAC3NzaC1lZDI1NTE5AAAAIAgentTestKeyMaterial0123456789"
	registered := c.AgentRegister(M{"node_id": "node_hk", "registration_code": registration["registration_code"], "public_key": pubKey, "version": Version, "capabilities": M{"stats": true, "hot_reload": true}}, "100.70.0.10")
	tok := str(registered["agent_token"])
	if tok == "" {
		t.Fatal("agent token missing")
	}
	expectFault(t, "AGENT_REGISTRATION_INVALID", func() {
		c.AgentRegister(M{"node_id": "node_hk", "registration_code": registration["registration_code"], "public_key": pubKey}, "100.70.0.10")
	})
	expectFault(t, "AGENT_UNAUTHORIZED", func() { c.AgentPoll("invalid-agent-token") })

	// Expired code is rejected.
	expired := c.CreateAgentRegistration("admin", "agent-reg-key-0002", "node_hk")
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE agent_registrations SET expires_at=0 WHERE node_id='node_hk'")
	})
	expectFault(t, "AGENT_REGISTRATION_INVALID", func() {
		c.AgentRegister(M{"node_id": "node_hk", "registration_code": expired["registration_code"], "public_key": pubKey}, "100.70.0.10")
	})

	// Enqueue an encrypted sensitive command with a long-action lease.
	secretReq := "super-secret-password-value"
	secretRes := "super-secret-receipt-value"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cipher := c.Vault.Encrypt(M{"body": M{"action": "configure", "secret": secretReq}, "stats": false})
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,created_at,updated_at) VALUES (?,?,?,?,?,?)", "acmd_test", "node_hk", "configure", cipher, now(), now())
	})
	if bytes.Contains(readDBWithWAL(c.Settings.ControlDB), []byte(secretReq)) {
		t.Fatal("plaintext command body stored in database")
	}
	poll := c.AgentPoll(tok)
	command := mapping(poll["command"])
	if command["id"] != "acmd_test" || command["action"] != "configure" {
		t.Fatalf("unexpected agent command: %v", poll)
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		lease := str(d.Value("SELECT lease_until FROM agent_commands WHERE id='acmd_test'"))
		var val float64
		if _, err := fmt.Sscan(lease, &val); err != nil || val < timestamp()+250 {
			t.Fatalf("long action did not receive extended lease: %v", lease)
		}
	})
	c.AgentReceipt(tok, M{"command_id": "acmd_test", "result": M{"node_id": "node_hk", "ready": true, "secret": secretRes}})
	if bytes.Contains(readDBWithWAL(c.Settings.ControlDB), []byte(secretRes)) {
		t.Fatal("plaintext command receipt stored in database")
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,response_ciphertext FROM agent_commands WHERE id=?", "acmd_test")
		if row["state"] != "done" || str(row["response_ciphertext"]) == "" {
			t.Fatalf("receipt not committed: %v", row)
		}
	})
}

func TestAgentTransportZeroPollingWakeupAndOfflineReject(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	reg := c.CreateAgentRegistration("admin", "agent-tr-reg-0001", "node_hk")
	tok := str(c.AgentRegister(M{"node_id": "node_hk", "registration_code": reg["registration_code"], "public_key": strings.Repeat("k", 40), "version": Version}, "100.70.0.10")["agent_token"])
	tr := AgentTransport{Control: c, Timeout: 2 * time.Second}
	link := parseConnection(M{"address": "100.70.0.10"})

	done := make(chan struct{})
	go func() {
		defer close(done)
		p1 := c.AgentPollWait(context.Background(), tok, 2*time.Second)
		cmd1 := mapping(p1["command"])
		if cmd1["id"] != "" {
			c.AgentReceipt(tok, M{"command_id": cmd1["id"], "result": M{"via": "embedded-sing-box"}})
		}
		p2 := c.AgentPollWait(context.Background(), tok, 2*time.Second)
		cmd2 := mapping(p2["command"])
		if cmd2["id"] != "" {
			c.AgentReceipt(tok, M{"command_id": cmd2["id"], "error": M{"code": "ACTION_REJECTED", "message": "unsupported"}})
		}
	}()
	started := time.Now()
	res := tr.Call(link, M{"action": "diagnose"}, false)
	if res["via"] != "embedded-sing-box" {
		t.Fatalf("expected embedded agent transport, got %v", res)
	}
	if elapsed := time.Since(started); elapsed > 180*time.Millisecond {
		t.Fatalf("expected instant channel wakeup, took %v", elapsed)
	}
	expectFault(t, "ACTION_REJECTED", func() { tr.Call(link, M{"action": "config"}, false) })
	<-done

	// Timeout cancels the queued command so it cannot replay later.
	short := AgentTransport{Control: c, Timeout: 120 * time.Millisecond}
	expectFault(t, "NODE_UNREACHABLE", func() { short.Call(link, M{"action": "diagnose"}, false) })
	if p := c.AgentPoll(tok); p["command"] != nil {
		t.Fatalf("timed-out command remained claimable: %v", p)
	}

	// Offline agent returns NODE_UNREACHABLE directly (zero SSH fallback).
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE agents SET last_seen=? WHERE node_id='node_hk'", nowMinus(120))
	})
	expectFault(t, "NODE_UNREACHABLE", func() { tr.Call(link, M{"action": "diagnose"}, false) })
}
func TestStandaloneAgentCommandUsesSharedDatabase(t *testing.T) {
	t.Parallel()
	api := testControl(t)
	reg := api.CreateAgentRegistration("admin", "standalone-test-key", "node_hk")
	tok := str(api.AgentRegister(M{"node_id": "node_hk", "registration_code": reg["registration_code"], "public_key": strings.Repeat("k", 40)}, "100.70.0.10")["agent_token"])
	cli := *api
	cli.Hub = NewAgentHub()
	tr := AgentTransport{Control: &cli, Timeout: 10 * time.Second}
	link := parseConnection(M{"address": "100.70.0.10"})
	if got := tr.resolveNodeID(link, M{"node_id": "node_other"}); got != "" {
		t.Fatalf("offline target resolved to %q", got)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		cmd := mapping(api.AgentPollWait(context.Background(), tok, 8*time.Second)["command"])
		if cmd["id"] != nil {
			api.AgentReceipt(tok, M{"command_id": cmd["id"], "result": M{"node_id": "node_hk"}})
		}
	}()
	if got := tr.Call(link, nil, true); got["node_id"] != "node_hk" {
		t.Fatalf("standalone command receipt: %v", got)
	}
	<-done
}

func TestLegacyNodeJobConnection(t *testing.T) {
	t.Parallel()
	job := decodeNodeInput(nil, `{"kind":"inspect","draft":{"connection":{"address":"100.70.0.10","port":22,"publish_user":"sbctl-publish","stats_user":"sbctl-stats","version":"1.12.9"}}}`)
	if job.Draft.Connection.Address != "100.70.0.10" || job.Draft.Connection.Version != "1.12.9" {
		t.Fatalf("lost stored connection: %+v", job.Draft.Connection)
	}
}
