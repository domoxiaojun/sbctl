package sbctl

import (
	"context"
	"time"
)

func (c *Control) releaseClaimedCommand(nodeID, cmdID string) {
	if nodeID == "" || cmdID == "" {
		return
	}
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			d.Exec("UPDATE agent_commands SET state='queued',lease_until=0,updated_at=? WHERE id=? AND node_id=? AND state='running' AND response_ciphertext IS NULL", now(), cmdID, nodeID)
		})
		c.hub().notifyCommand(nodeID)
	})
}

func (c *Control) AgentPoll(tok string) M {
	return c.AgentPollWait(context.Background(), tok, 0)
}

func (c *Control) AgentPollWait(ctx context.Context, tok string, wait time.Duration) M {
	return c.AgentPollWaitPeer(ctx, tok, "", wait)
}

func (c *Control) AgentPollWaitPeer(ctx context.Context, tok, peer string, wait time.Duration) M {
	auth := c.authenticateAgentPeer(tok, peer)
	nodeID, lastSeen := auth.nodeID, auth.lastSeen
	tokHash := hashToken(tok)
	if wait < 0 {
		wait = 0
	}
	if wait > 25*time.Second {
		wait = 25 * time.Second
	}
	var lastHeartbeat time.Time
	if lastSeen != "" {
		_ = Attempt(func() {
			lastHeartbeat = stamp(lastSeen)
		})
	}
	claim := func(pollCtx context.Context) M {
		if pollCtx.Err() != nil {
			return nil
		}
		if cached, ok := c.hub().lookupAgentAuth(tokHash, time.Now()); ok && cached.lastSeen != "" {
			_ = Attempt(func() {
				if t := stamp(cached.lastSeen); t.After(lastHeartbeat) {
					lastHeartbeat = t
				}
			})
		}
		needsHeartbeat := lastHeartbeat.IsZero() || time.Since(lastHeartbeat) >= agentHeartbeatIntervalSecs*time.Second
		var ready bool
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			// An idle poll can replace the active long-poll session even when
			// there is nothing to claim. Do not rely on a pre-handoff cache.
			requireCurrentAgent(d, nodeID, tokHash)
			ts := timestamp()
			ready = d.One("SELECT id FROM agent_commands WHERE node_id=? AND ((state='queued' AND (expires_at=0 OR expires_at>=?)) OR (state='running' AND lease_until<? AND (expires_at=0 OR expires_at>=?))) ORDER BY created_at,id LIMIT 1", nodeID, ts, ts, ts) != nil
		})
		if !ready && !needsHeartbeat {
			return nil
		}
		var cmd M
		var stamped string
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if pollCtx.Err() != nil {
				return
			}
			ts := timestamp()
			expireStaleAgentCommands(d, ts)
			requireCurrentAgent(d, nodeID, tokHash)
			stamped = now()
			d.Exec("UPDATE agents SET last_seen=?,state='online' WHERE node_id=?", stamped, nodeID)
			lastHeartbeat = time.Now()
			row := d.One("SELECT id,action,body_ciphertext FROM agent_commands WHERE node_id=? AND ((state='queued' AND (expires_at=0 OR expires_at>=?)) OR (state='running' AND lease_until<? AND (expires_at=0 OR expires_at>=?))) ORDER BY created_at,id LIMIT 1", nodeID, ts, ts, ts)
			if row == nil {
				return
			}
			payload := mapping(c.Vault.Decrypt(str(row["body_ciphertext"])))
			timeout := actionTimeout(mapping(payload["body"]))
			lease := ts + timeout.Seconds() + 30
			d.Exec("UPDATE agent_commands SET state='running',lease_until=?,updated_at=? WHERE id=?", lease, stamped, row["id"])
			cmd = M{"id": row["id"], "action": row["action"], "request": payload}
		})
		if stamped != "" {
			c.hub().touchAgentAuthLastSeen(tokHash, stamped)
		}
		return cmd
	}

	if cmd := claim(ctx); cmd != nil {
		return M{"node_id": nodeID, "poll_after_seconds": 1, "command": cmd}
	}
	if wait <= 0 {
		return M{"node_id": nodeID, "poll_after_seconds": 2, "command": nil}
	}

	pollCtx, notifyCh, cleanup := c.hub().registerPollSession(nodeID, ctx)
	defer cleanup()
	if cmd := claim(pollCtx); cmd != nil {
		return M{"node_id": nodeID, "poll_after_seconds": 1, "command": cmd}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	// Standalone workers and CLI commands share SQLite, but not this hub.
	// When the embedded worker runs in this process, commands wake notifyCh directly.
	fallbackInterval := 4 * time.Second
	if c.hub().workerRunning.Load() {
		fallbackInterval = 15 * time.Second
	}
	fallback := time.NewTicker(fallbackInterval)
	defer fallback.Stop()
	for {
		select {
		case <-notifyCh:
		case <-fallback.C:
		case <-pollCtx.Done():
			return M{"node_id": nodeID, "poll_after_seconds": 2, "command": nil}
		case <-timer.C:
			return M{"node_id": nodeID, "poll_after_seconds": 2, "command": nil}
		}
		if cmd := claim(pollCtx); cmd != nil {
			return M{"node_id": nodeID, "poll_after_seconds": 1, "command": cmd}
		}
	}
}

type agentReceiptInput struct {
	CommandID string `json:"command_id"`
	Result    M      `json:"result,omitempty"`
	Error     M      `json:"error,omitempty"`
}

func (c *Control) AgentReceipt(tok string, input M) M {
	return c.AgentReceiptPeer(tok, "", input)
}

func (c *Control) AgentReceiptPeer(tok, peer string, input M) M {
	nodeID := c.authenticateAgentPeer(tok, peer).nodeID
	var req agentReceiptInput
	decode(canonical(input), &req)
	if req.CommandID == "" || len(req.CommandID) > 128 {
		fail("INVALID_REQUEST", "缺少 Agent 命令 ID", 422)
	}
	tokenHash := hashToken(tok)
	var stamped string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		// Authentication may have raced a replacement registration. Validate
		// against the same durable state in which we settle this command.
		requireCurrentAgent(d, nodeID, tokenHash)
		row := d.One("SELECT state,error_code,response_ciphertext FROM agent_commands WHERE id=? AND node_id=?", req.CommandID, nodeID)
		if row == nil {
			fail("NOT_FOUND", "Agent 命令不存在", 404)
		}
		state := str(row["state"])
		if state != "running" && !(state == "failed" && str(row["error_code"]) == "NODE_UNREACHABLE" && row["response_ciphertext"] == nil) {
			return
		}
		stamped = now()
		if req.Error != nil {
			d.Exec("UPDATE agent_commands SET state='failed',error_code=?,response_ciphertext=?,updated_at=?,lease_until=0 WHERE id=?", str(req.Error["code"]), c.Vault.Encrypt(req.Error), stamped, req.CommandID)
		} else {
			res := req.Result
			if res == nil {
				res = M{}
			}
			d.Exec("UPDATE agent_commands SET state='done',error_code=NULL,response_ciphertext=?,updated_at=?,lease_until=0 WHERE id=?", c.Vault.Encrypt(res), stamped, req.CommandID)
		}
		d.Exec("UPDATE agents SET last_seen=?,state='online' WHERE node_id=?", stamped, nodeID)
	})
	if stamped != "" {
		c.hub().touchAgentAuthLastSeen(tokenHash, stamped)
	}
	c.hub().notifyReceipt(req.CommandID)
	return M{"accepted": true, "command_id": req.CommandID}
}
