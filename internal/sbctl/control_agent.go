package sbctl

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"time"
)

type Transport interface {
	Call(NodeConnection, M, bool) M
}

func actionTimeout(body M) time.Duration {
	if contains([]string{"configure", "protocol_change", "config_change", "outbound_change", "restart", "adopt_config"}, str(body["action"])) {
		return 300 * time.Second
	}
	return 20 * time.Second
}

func (c *Control) CreateAgentRegistration(actor, key, nodeID string) M {
	validIdentity(nodeID)
	code := token(32)
	nowUnix := timestamp()
	path := "/nodes/" + nodeID + "/agent-registration"
	reqBody := M{"node_id": nodeID}
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, reqBody); out != nil {
			return
		}
		if d.One("SELECT id FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		d.Exec("DELETE FROM agent_registrations WHERE node_id=? OR expires_at<?", nodeID, nowUnix)
		d.Exec("INSERT INTO agent_registrations(id,node_id,code_hash,expires_at,created_at) VALUES (?,?,?,?,?)", identifier("areg"), nodeID, hashToken(code), nowUnix+agentRegistrationLifetime.Seconds(), now())
		out = M{"node_id": nodeID, "registration_code": code, "expires_at": time.Now().UTC().Add(agentRegistrationLifetime).Format(time.RFC3339Nano)}
		if deploy := bootstrapDeploymentFor(d, nodeID, c.Vault); deploy.Draft.ID == nodeID && deploy.ControlURL != "" {
			out["install_command"] = nodeInstallCommand(deploy.ControlURL, code, deploy.Draft, NodeBootstrapOptions{AnyTLS: deploy.AnyTLS, TrafficInterface: deploy.TrafficInterface, Presets: deploy.Presets}, deploy.Image)
		}
		c.remember(d, actor, key, path, reqBody, out, 201, true)
		audit(d, actor, "create_agent_registration", nodeID, "生成节点单容器注册码")
	})
	return out
}

type agentRegisterInput struct {
	NodeID           string `json:"node_id"`
	RegistrationCode string `json:"registration_code"`
	PublicKey        string `json:"public_key"`
	Version          string `json:"version,omitempty"`
	Capabilities     M      `json:"capabilities,omitempty"`
}

func (c *Control) verifyAgentPeerForNode(peer, expectedAddr string) {
	if peer == "" {
		return
	}
	host := peer
	if h, _, err := net.SplitHostPort(peer); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		fail("AGENT_ORIGIN_REJECTED", "Agent 来源地址无效", 403)
	}
	if c.agentAllowsAnyIP() {
		return
	}
	unmapped := addr.Unmap()
	if !unmapped.IsLoopback() && expectedAddr != "" && unmapped.String() != expectedAddr {
		fail("AGENT_ORIGIN_REJECTED", "Agent 来源地址与节点登记管理地址不符", 403)
	}
}

func expireStaleAgentCommands(d *DB, ts float64) {
	d.Exec("UPDATE agent_commands SET state='failed',error_code='NODE_UNREACHABLE',updated_at=?,lease_until=0 WHERE (state='queued' AND expires_at>0 AND expires_at<?) OR (state='running' AND expires_at>0 AND expires_at<? AND lease_until<?)", now(), ts, ts, ts)
}

func (c *Control) AgentRegister(input M, source string) M {
	var req agentRegisterInput
	decode(canonical(input), &req)
	validIdentity(req.NodeID)
	if len(req.RegistrationCode) < 32 || len(req.RegistrationCode) > 128 || len(req.PublicKey) < 32 || len(req.PublicKey) > 512 || strings.ContainsAny(req.PublicKey, "\r\n\x00") {
		fail("INVALID_REQUEST", "Agent 注册材料无效", 422)
	}
	if req.Version == "" {
		req.Version = "unknown"
	}
	if len(req.Version) > 80 || strings.ContainsAny(req.Version, "\r\n\x00") {
		fail("INVALID_REQUEST", "Agent 版本信息无效", 422)
	}
	if req.Capabilities == nil {
		req.Capabilities = M{}
	}
	subjects := reserveAgentRegisterAttempt(c.Settings, req.NodeID, source)
	agentToken := token(48)
	discoveredIP := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		node := d.One("SELECT id,management_address,public_host,public_ipv4,public_ipv6,connection_json FROM nodes WHERE id=?", req.NodeID)
		if node == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		c.verifyAgentPeerForNode(source, str(node["management_address"]))
		nowTS := timestamp()
		row := d.One("SELECT id,expires_at,used_at FROM agent_registrations WHERE node_id=? AND code_hash=? AND expires_at>=?", req.NodeID, hashToken(req.RegistrationCode), nowTS)
		expires := 0.0
		if row != nil {
			expires = floatVal(row["expires_at"])
		}
		if row == nil || expires < nowTS || row["used_at"] != nil {
			fail("AGENT_REGISTRATION_INVALID", "Agent 注册码无效或已过期", 409)
		}
		// Auto-discover & lock VPS IP on first registration when enrolled without pre-filling IP.
		if str(node["management_address"]) == "" && source != "" {
			host := source
			if h, _, splitErr := net.SplitHostPort(source); splitErr == nil {
				host = h
			}
			if parsed, parseErr := netip.ParseAddr(strings.TrimSpace(host)); parseErr == nil {
				unmapped := parsed.Unmap()
				peerIP := unmapped.String()
				if d.One("SELECT id FROM nodes WHERE management_address=? AND id<>?", peerIP, req.NodeID) == nil {
					var conn NodeConnection
					_ = json.Unmarshal([]byte(str(node["connection_json"])), &conn)
					conn.Address = peerIP
					pubHost := str(node["public_host"])
					pubIPv4 := str(node["public_ipv4"])
					pubIPv6 := str(node["public_ipv6"])
					autoInferred := false
					if !unmapped.IsLoopback() && !unmapped.IsPrivate() && !unmapped.IsLinkLocalUnicast() && !unmapped.IsUnspecified() {
						if unmapped.Is4() && pubIPv4 == "" {
							pubIPv4 = peerIP
						} else if unmapped.Is6() && pubIPv6 == "" {
							pubIPv6 = peerIP
						}
						if pubHost == "" {
							pubHost = peerIP
							autoInferred = true
						}
					}
					d.Exec("UPDATE nodes SET management_address=?,public_host=?,public_ipv4=?,public_ipv6=?,connection_json=? WHERE id=?", peerIP, pubHost, pubIPv4, pubIPv6, string(canonical(conn)), req.NodeID)
					if autoInferred {
						d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,0,?) ON CONFLICT(node_id) DO UPDATE SET binding_json=json_set(CASE WHEN json_valid(binding_json) THEN binding_json ELSE '{}' END,'$.public_host_auto_inferred',json('true'))",
							req.NodeID, string(canonical(M{"public_host_auto_inferred": true})))
					}
					discoveredIP = true
				}
			}
		}
		d.Exec("DELETE FROM login_failures WHERE subject IN (?,?)", subjects...)
		d.Exec("UPDATE agent_registrations SET used_at=? WHERE id=?", now(), row["id"])
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,public_key=excluded.public_key,version=excluded.version,capabilities_json=excluded.capabilities_json,last_seen=excluded.last_seen,state='online'", req.NodeID, hashToken(agentToken), req.PublicKey, req.Version, string(canonical(req.Capabilities)), now(), "online")
		if deploy := bootstrapDeploymentFor(d, req.NodeID, c.Vault); deploy.Draft.ID == req.NodeID && deploy.InspectionID == "" {
			id := identifier("njob")
			input := NodeJobInput{Kind: "inspect", Draft: deploy.Draft}
			d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,'inspect',?,'queued',?,?,?)", id, req.NodeID, encodeNodeInput(c, input), now(), now())
			d.Exec("UPDATE node_management SET binding_json=json_set(binding_json,'$.bootstrap_inspection_id',?) WHERE node_id=?", id, req.NodeID)
		}
		audit(d, "agent", "agent_register", req.NodeID, "节点内置 sing-box 控制通道注册成功")
	})
	c.hub().resetNode(req.NodeID, true)
	if discoveredIP {
		c.invalidateAgentAllowlist()
		NewWorker(c, nil).ExportInventory()
	}
	c.hub().NotifyWork()
	c.hub().NotifyStateChange("overview", "nodes")
	return M{"node_id": req.NodeID, "agent_token": agentToken, "control_path": "/api/v1/agent/poll"}
}

func (c *Control) authenticateAgentPeer(tok, peer string) cachedAgentAuth {
	if tok == "" || len(tok) > 256 {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据缺失", 401)
	}
	tokHash := hashToken(tok)
	nowTime := time.Now()
	if cached, ok := c.hub().lookupAgentAuth(tokHash, nowTime); ok {
		c.verifyAgentPeerForNode(peer, cached.managementAddress)
		return cached
	}
	gen := c.hub().currentAuthGen()
	var row M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row = d.One("SELECT a.node_id,a.last_seen,a.version,n.name,n.region,n.management_address,n.image_digest FROM agents a JOIN nodes n ON n.id=a.node_id WHERE a.token_hash=?", tokHash)
	})
	if row == nil || str(row["node_id"]) == "" {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据无效", 401)
	}
	entry := cachedAgentAuth{
		nodeID:            str(row["node_id"]),
		nodeName:          str(row["name"]),
		region:            str(row["region"]),
		managementAddress: str(row["management_address"]),
		lastSeen:          str(row["last_seen"]),
		version:           str(row["version"]),
		imageDigest:       str(row["image_digest"]),
		expires:           nowTime.Add(10 * time.Second),
	}
	c.hub().storeAgentAuth(tokHash, entry, gen)
	c.verifyAgentPeerForNode(peer, entry.managementAddress)
	return entry
}

func requireCurrentAgent(d *DB, nodeID, tokenHash string) {
	if d.Value("SELECT node_id FROM agents WHERE node_id=? AND token_hash=?", nodeID, tokenHash) == nil {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据已变更", 401)
	}
}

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
		if cmd != nil && pollCtx.Err() != nil {
			c.releaseClaimedCommand(nodeID, str(cmd["id"]))
			return nil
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
	fallback := time.NewTicker(4 * time.Second)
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

// AgentTelemetry ingests pushed durable ledger snapshots, closed connection
// batches, config event sequence metadata and real-time throughput metrics.
func (c *Control) AgentTelemetry(tok string, input M) M {
	return c.AgentTelemetryPeer(tok, "", input)
}

func (c *Control) AgentTelemetryPeer(tok, peer string, input M) M {
	received := time.Now().UTC()
	auth := c.authenticateAgentPeer(tok, peer)
	nodeID := auth.nodeID
	if str(input["node_id"]) != "" && str(input["node_id"]) != nodeID {
		fail("NODE_IDENTITY", "遥测节点身份不匹配", 409)
	}
	ver := strings.TrimSpace(str(input["version"]))
	buildID := strings.TrimSpace(str(input["engine_build_id"]))
	newDigest := ""
	if hashRE.MatchString(buildID) {
		newDigest = "sha256:" + buildID
	}
	tokenHash := hashToken(tok)
	versionChanged := ver != "" && ver != auth.version && len(ver) <= 80 && !strings.ContainsAny(ver, "\r\n\x00")
	digestChanged := newDigest != "" && newDigest != auth.imageDigest
	var inferredRegion, inferredLocation string
	if isUnknownRegion(auth.region) {
		peerHost := strings.TrimSpace(peer)
		if h, _, splitErr := net.SplitHostPort(peerHost); splitErr == nil {
			peerHost = h
		}
		g, releaseGeo := c.acquireGeo()
		reg, loc := inferNodeRegionAndLocation(g, "", []string{peerHost, auth.managementAddress}, []string{auth.nodeName, nodeID}, "zz")
		releaseGeo()
		if !isUnknownRegion(reg) {
			inferredRegion, inferredLocation = reg, loc
		}
	}
	regionChanged := inferredRegion != ""
	cutoff := nowMinus(agentHeartbeatIntervalSecs)
	if versionChanged || digestChanged || regionChanged || auth.lastSeen <= cutoff {
		var stamped string
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			requireCurrentAgent(d, nodeID, tokenHash)
			stamped = now()
			// Recheck under the write lock so concurrent reports cannot duplicate
			// an update or overwrite a replacement registration's version.
			if versionChanged {
				d.Exec("UPDATE agents SET last_seen=?,version=?,state='online' WHERE node_id=? AND token_hash=? AND (version<>? OR last_seen<=?)", stamped, ver, nodeID, tokenHash, ver, cutoff)
			} else {
				d.Exec("UPDATE agents SET last_seen=?,state='online' WHERE node_id=? AND token_hash=? AND last_seen<=?", stamped, nodeID, tokenHash, cutoff)
			}
			if digestChanged {
				d.Exec("UPDATE nodes SET image_digest=? WHERE id=? AND image_digest<>?", newDigest, nodeID, newDigest)
			}
			if regionChanged {
				d.Exec(
					"UPDATE nodes SET region=?,location=CASE WHEN lower(trim(location)) IN ('','自动接入','待设置','zz','unassigned') THEN ? ELSE location END WHERE id=? AND lower(trim(region)) IN ('','zz','unassigned','unknown')",
					inferredRegion, inferredLocation, nodeID,
				)
			}
		})
		if versionChanged || digestChanged || regionChanged {
			// Fence in-flight cache fills rather than caching a possibly stale version/digest/region.
			c.hub().invalidateAgentAuth(nodeID)
			c.hub().NotifyStateChange("overview", "nodes")
			if digestChanged {
				c.hub().NotifyWork()
			}
		} else {
			c.hub().touchAgentAuthLastSeen(tokenHash, stamped)
		}
	}

	t := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	if !exists(t.Path) {
		fail("DATABASE_MISSING", "流量库缺失，请核对数据卷或恢复备份", 503)
	}
	sample, valid := readLiveSample(mapping(input["live"]), received)
	var measured *liveSample
	if valid {
		measured = &sample
	}
	var ackedSeq int64
	var ackMinute string
	minuteField, ackField := "minute_history", "acked_minute"
	if input["minute_history_v2"] != nil {
		minuteField, ackField = "minute_history_v2", "acked_minute_v2"
	}
	completeMinutes := finishedMinutes(input[minuteField], received)
	hasSnap := input["snapshot"] != nil
	if len(completeMinutes) > 0 && !hasSnap {
		fail("MINUTE_HISTORY_INVALID", "补报分钟需要对应的节点账本快照", 422)
	}
	var snap Snapshot
	var items []TrafficConnection
	var afterSeq, nextSeq int64
	var connGap, hasConns bool
	if hasSnap {
		decode(canonical(input["snapshot"]), &snap)
		validateSnapshotForNode(nodeID, snap)
		if rawConns := input["connections"]; rawConns != nil {
			hasConns = true
			decode(canonical(rawConns), &items)
			if len(items) > maxConnectionBatchItems {
				fail("STATS_PROTOCOL", fmt.Sprintf("单次上报连接明细条数超过 %d 条上限", maxConnectionBatchItems), 422)
			}
			nextSeq = integer(input["connection_next"])
			afterSeq = integer(input["connection_after"])
			connGap = boolean(input["connection_gap"])
			if afterSeq < 0 || nextSeq < afterSeq || nextSeq-afterSeq < int64(len(items)) {
				fail("STATS_PROTOCOL", "连接明细游标范围无效", 422)
			}
		}
	}
	rawIface := input["host_interface"]
	hasIface := rawIface != nil
	var ifaceSample hostInterfaceSample
	var ifaceRX, ifaceTX uint64
	var ifaceValid bool
	if hasIface {
		ifaceSample, ifaceRX, ifaceTX, ifaceValid = parseHostInterfaceSample(rawIface, received)
	}

	ifaceStatus := ""
	var ledgerChangedErr error
	// A report can wait behind another writer while the node is replaced
	// (including by a separate controller process during handoff). Always verify
	// against control.db's WAL read pool rather than only the local hub cache.
	checkRegistration := func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) { requireCurrentAgent(d, nodeID, tokenHash) })
	}
	if !hasSnap && !hasIface && valid && c.hub().liveMinuteFlushActive.Load() {
		checkRegistration()
		bufferLiveMinute(t.Path, nodeID, measured, received)
	} else if hasSnap || valid || hasIface {
		ingestErr := Attempt(func() {
			transaction(t.Path, true, func(d *DB) {
				checkRegistration()
				flushNodePendingLiveMinutesTx(d, t.Path, nodeID)
				if hasSnap {
					t.ingestSampleTx(d, nodeID, snap, "", measured, received)
					ackMinute = receiveFinishedMinutesTx(d, nodeID, snap.LedgerID, completeMinutes, received)
					if hasConns {
						// A replay can be behind the durable cursor. The Agent
						// requires an exact acknowledgement of this page only.
						cursor := ingestConnectionBatchTx(d, nodeID, snap.LedgerID, afterSeq, nextSeq, connGap, items)
						ackedSeq = min(cursor, nextSeq)
					}
				} else if valid {
					recordLiveMinute(d, nodeID, measured, received)
				}
				if hasIface {
					if !ifaceValid {
						ifaceStatus = "invalid"
					} else {
						d.Exec("SAVEPOINT host_iface")
						if err := Attempt(func() {
							ifaceStatus = receiveHostInterfaceTx(d, nodeID, ifaceSample, ifaceRX, ifaceTX, received)
						}); err != nil {
							d.Exec("ROLLBACK TO host_iface")
							d.Exec("RELEASE host_iface")
							ifaceStatus = "storage_error"
						} else {
							d.Exec("RELEASE host_iface")
						}
					}
				}
			})
		})
		if ingestErr != nil {
			if hasSnap && PublicFault(ingestErr).Code == "LEDGER_CHANGED" {
				var oldLedger string
				transaction(t.Path, false, func(d *DB) {
					oldLedger = str(d.Value("SELECT ledger_id FROM snapshots WHERE node_id=?", nodeID))
				})
				if oldLedger != "" && oldLedger != snap.LedgerID {
					t.RecordPendingLedger(nodeID, oldLedger, snap)
				}
				t.failed(nodeID, "LEDGER_CHANGED", true)
				transaction(c.Settings.ControlDB, true, func(d *DB) {
					alert(d, "telemetry:"+nodeID, "节点账本已更换，等待确认续接", fmt.Sprintf("检测到新账本 %s（原 %s），请在节点详情确认换代以继续累计统计", snap.LedgerID, oldLedger), "high", nodeID)
				})
				// Keep live metrics and NIC telemetry flowing while waiting for ledger confirmation.
				if valid || hasIface {
					_ = Attempt(func() {
						transaction(t.Path, true, func(d *DB) {
							if valid {
								recordLiveMinute(d, nodeID, measured, received)
							}
							if hasIface {
								if !ifaceValid {
									ifaceStatus = "invalid"
								} else {
									ifaceStatus = receiveHostInterfaceTx(d, nodeID, ifaceSample, ifaceRX, ifaceTX, received)
								}
							}
						})
					})
				}
				ledgerChangedErr = ingestErr
			} else {
				panic(ingestErr)
			}
		} else if hasSnap {
			bumpTrafficTelemetryMem(t.Path)
			c.hub().publishTelemetry(t)
		}
	} else {
		// Config-only reports can also change the worker's fast path.
		checkRegistration()
	}

	c.hub().applyLive(
		nodeID, sample, valid, received,
		integer(input["config_event_seq"]),
		str(input["semantic_hash"]),
		strings.TrimSpace(str(input["runtime_epoch"])),
		boolean(input["config_external"]),
	)
	if rawMetrics := mapping(input["host_metrics"]); len(rawMetrics) > 0 {
		if mSample, ok := parseHostMetricsSample(rawMetrics, received); ok {
			c.hub().RecordHostMetrics(nodeID, mSample, received)
		}
	}
	if ledgerChangedErr != nil {
		fail("LEDGER_CHANGED", "节点账本身份发生变化，保留历史并等待维护确认", 409)
	}

	subs := c.hub().Subscribers(nodeID)
	hasConnBacklog := hasConns && (len(items) >= connectionPageSize || (snap.ConnectionSeq > 0 && uint64(max(ackedSeq, 0)) < snap.ConnectionSeq))
	nextMs := 5000
	if subs > 0 {
		nextMs = 1500
	}
	if hasConnBacklog && nextMs > 1000 {
		nextMs = 1000
	}
	reply := M{
		"accepted":               true,
		"acked_connection_seq":   ackedSeq,
		"minute_history_version": 2,
		"live_subscribers":       subs,
		"next_interval_ms":       nextMs,
	}
	if ackMinute != "" {
		reply[ackField] = ackMinute
	}
	if hasIface {
		reply["host_interface_status"] = ifaceStatus
	}
	return reply
}

type AgentTransport struct {
	Control *Control
	Timeout time.Duration
	Ctx     context.Context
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
			if contains([]string{"LOCK_BUSY", "CONFIG_SYNC_PENDING", "AUTHORIZATION_PENDING", "LEASE_LOST"}, code) {
				code = "AGENT_REMOTE_" + code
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
	var doneCh <-chan struct{}
	if t.Ctx != nil {
		doneCh = t.Ctx.Done()
	}
	for {
		select {
		case <-doneCh:
			fail("NODE_UNREACHABLE", "主控正在退出，节点控制通道调用已取消", 503)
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
