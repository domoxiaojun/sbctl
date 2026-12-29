package sbctl

import (
	"time"
)

type AgentTransport struct {
	Control *Control
	Timeout time.Duration
}

func (t AgentTransport) resolveNodeID(link NodeConnection, body M) string {
	targetID := str(body["node_id"])
	if targetID == "" && body["request"] != nil {
		targetID = str(mapping(object(canonical(body["request"])))["node_id"])
	}
	var nodeID string
	lastSeenAfter := nowMinus(agentHeartbeatTimeoutSecs)
	transaction(t.Control.Settings.ControlDB, false, func(d *DB) {
		if targetID != "" {
			nodeID = str(d.Value("SELECT node_id FROM agents WHERE node_id=? AND state='online' AND last_seen>?", targetID, lastSeenAfter))
		}
		if targetID == "" && link.Address != "" {
			rows := d.Rows("SELECT n.id,a.state,a.last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id WHERE n.management_address=? LIMIT 2", link.Address)
			if len(rows) > 1 {
				fail("NODE_IDENTITY", "管理地址对应多个节点，请先核对节点登记", 409)
			}
			if len(rows) == 1 && agentOnline(str(rows[0]["state"]), str(rows[0]["last_seen"])) {
				nodeID = str(rows[0]["id"])
			}
		}
	})
	return nodeID
}

func (t AgentTransport) Call(link NodeConnection, body M, stats bool) M {
	nodeID := t.resolveNodeID(link, body)
	if nodeID == "" {
		fail("NODE_UNREACHABLE", "节点控制连接未在线，请确认自研 sing-box 容器已启动并连接主控", 503)
	}
	commandID := identifier("acmd")
	action := str(body["action"])
	if action == "" && stats {
		action = "stats"
	}
	payload := M{"body": body, "stats": stats}
	cipher := t.Control.Vault.Encrypt(payload)
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = actionTimeout(body)
	}
	expiresAt := timestamp() + timeout.Seconds()
	waitCh, cancelWait := t.Control.hub().registerReceiptWaiter(commandID)
	defer cancelWait()

	transaction(t.Control.Settings.ControlDB, true, func(d *DB) {
		expireStaleAgentCommands(d, timestamp())
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,created_at,updated_at,expires_at) VALUES (?,?,?,?,?,?,?)", commandID, nodeID, action, cipher, now(), now(), expiresAt)
	})
	t.Control.hub().notifyCommand(nodeID)

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	checkDone := func() (M, bool) {
		var row M
		transaction(t.Control.Settings.ControlDB, false, func(d *DB) {
			row = d.One("SELECT state,response_ciphertext,error_code FROM agent_commands WHERE id=?", commandID)
		})
		if row == nil || (row["state"] != "done" && row["state"] != "failed") {
			return nil, false
		}
		var res M
		if raw := str(row["response_ciphertext"]); raw != "" {
			res = mapping(t.Control.Vault.Decrypt(raw))
		}
		if row["state"] == "failed" {
			code := str(res["code"])
			if code == "" {
				code = str(row["error_code"])
			}
			if code == "" {
				code = "AGENT_EXECUTION_FAILED"
			}
			if code == "NODE_UNREACHABLE" && res["message"] == nil {
				fail(code, "节点控制通道响应超时", 503)
			}
			msg := str(res["message"])
			if msg == "" {
				msg = "节点执行操作失败"
			}
			fail(code, msg, 409)
		}
		if str(row["response_ciphertext"]) != "" {
			// Release large encrypted payloads once the synchronous caller has consumed them.
			_ = Attempt(func() {
				transaction(t.Control.Settings.ControlDB, true, func(d *DB) {
					d.Exec("UPDATE agent_commands SET response_ciphertext=NULL WHERE id=? AND state='done'", commandID)
				})
			})
		}
		return res, true
	}

	if res, ok := checkDone(); ok {
		return res
	}
	fallback := time.NewTicker(time.Second)
	defer fallback.Stop()
	for {
		select {
		case <-waitCh:
		case <-fallback.C:
		case <-timer.C:
			transaction(t.Control.Settings.ControlDB, true, func(d *DB) {
				d.Exec("UPDATE agent_commands SET state='failed',error_code='NODE_UNREACHABLE',updated_at=?,lease_until=0 WHERE id=? AND state IN ('queued','running')", now(), commandID)
			})
			if res, ok := checkDone(); ok {
				return res
			}
			fail("NODE_UNREACHABLE", "节点控制通道响应超时", 503)
		}
		if res, ok := checkDone(); ok {
			return res
		}
	}
}

func nowMinus(seconds int) string {
	return time.Now().UTC().Add(-time.Duration(seconds) * time.Second).Format("2006-01-02T15:04:05.000000Z")
}

// Inventory and overview only need node totals. Building per-connection maps here
// would make those cheap reads sort the fleet's active connections on every refresh.
func (h *AgentHub) nodeRates(nodes []M, at time.Time) map[string]M {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make(map[string]M, len(nodes))
	cutoff := at.Add(-liveFreshnessWindow)
	for _, n := range nodes {
		id := str(n["id"])
		st := h.liveNodes[id]
		if st == nil || st.SampledAt.IsZero() {
			continue
		}
		fresh := !st.SampledAt.Before(cutoff) && !st.ReceivedAt.Before(cutoff)
		r := M{"fresh": fresh, "rate_valid": fresh && st.RateValid, "sampled_at": st.SampledAt.UTC().Format(time.RFC3339Nano), "received_at": st.ReceivedAt.Format(time.RFC3339Nano)}
		if fresh {
			r["upload_bps"], r["download_bps"], r["active_connections"] = st.UploadBps, st.DownloadBps, st.ActiveConnections
		}
		result[id] = r
	}
	return result
}
