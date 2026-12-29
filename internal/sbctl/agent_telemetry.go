package sbctl

import (
	"fmt"
	"strings"
	"time"
)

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
	tokenHash := hashToken(tok)
	versionChanged := ver != "" && ver != auth.version && len(ver) <= 80 && !strings.ContainsAny(ver, "\r\n\x00")
	cutoff := nowMinus(agentHeartbeatIntervalSecs)
	if versionChanged || auth.lastSeen <= cutoff {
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
		})
		if versionChanged {
			// Fence in-flight cache fills rather than caching a possibly stale version.
			c.hub().invalidateAgentAuth(nodeID)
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
	if ledgerChangedErr != nil {
		fail("LEDGER_CHANGED", "节点账本身份发生变化，保留历史并等待维护确认", 409)
	}

	subs := c.hub().Subscribers(nodeID)
	nextMs := 5000
	if subs > 0 {
		nextMs = 1500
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
