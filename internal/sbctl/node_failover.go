package sbctl

import (
	"fmt"
	"html"
	"sort"
	"strings"
	"time"
)

const (
	failoverPolicyMetaKey        = "node-failover-policy"
	failoverIsolatedMetaPrefix   = "node-failover-isolated:"
)

type storedFailoverPolicy struct {
	Enabled             bool   `json:"enabled"`
	ProbeFailThreshold  int    `json:"probe_fail_threshold"`
	AgentOfflineMinutes int    `json:"agent_offline_minutes"`
	UpdatedAt           string `json:"updated_at,omitempty"`
}

type NodeFailoverPolicyInput struct {
	Enabled             bool `json:"enabled"`
	ProbeFailThreshold  int  `json:"probe_fail_threshold"`
	AgentOfflineMinutes int  `json:"agent_offline_minutes"`
}

func (p *NodeFailoverPolicyInput) Validate() {
	if p.ProbeFailThreshold < 2 || p.ProbeFailThreshold > 5 {
		fail("INVALID_REQUEST", "连续巡检失败阈值须在 2 至 5 次之间", 422)
	}
	if p.AgentOfflineMinutes < 0 || p.AgentOfflineMinutes > 60 {
		fail("INVALID_REQUEST", "Agent 离线超时时间须为 0（关闭）或 1 至 60 分钟", 422)
	}
}

type storedFailoverIsolation struct {
	IsolatedAt string `json:"isolated_at"`
	Reason     string `json:"reason"`
}

func defaultFailoverPolicy() storedFailoverPolicy {
	return storedFailoverPolicy{
		Enabled:             false,
		ProbeFailThreshold:  2,
		AgentOfflineMinutes: 10,
	}
}

func loadFailoverPolicyTx(d *DB) storedFailoverPolicy {
	p := defaultFailoverPolicy()
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", failoverPolicyMetaKey)); raw != "" {
		_ = Attempt(func() { decode([]byte(raw), &p) })
	}
	if p.ProbeFailThreshold < 2 || p.ProbeFailThreshold > 5 {
		p.ProbeFailThreshold = 2
	}
	if p.AgentOfflineMinutes < 0 || p.AgentOfflineMinutes > 60 {
		p.AgentOfflineMinutes = 10
	}
	return p
}

func loadIsolatedNodesTx(d *DB) map[string]storedFailoverIsolation {
	out := map[string]storedFailoverIsolation{}
	for _, row := range d.Rows("SELECT key,value FROM meta WHERE key >= 'node-failover-isolated:' AND key < 'node-failover-isolated;'") {
		nid := strings.TrimPrefix(str(row["key"]), failoverIsolatedMetaPrefix)
		if nid == "" {
			continue
		}
		var iso storedFailoverIsolation
		if Attempt(func() { decode([]byte(str(row["value"])), &iso) }) == nil {
			out[nid] = iso
		}
	}
	return out
}

func formatFailoverPolicyViewTx(d *DB, p storedFailoverPolicy) M {
	isoMap := loadIsolatedNodesTx(d)
	names := map[string]string{}
	for _, row := range d.Rows("SELECT id,name FROM nodes") {
		names[str(row["id"])] = str(row["name"])
	}
	ids := make([]string, 0, len(isoMap))
	for nid := range isoMap {
		ids = append(ids, nid)
	}
	sort.Strings(ids)
	items := make([]M, 0, len(ids))
	for _, nid := range ids {
		iso := isoMap[nid]
		name := names[nid]
		if name == "" {
			name = nid
		}
		items = append(items, M{
			"node_id":     nid,
			"node_name":   name,
			"isolated_at": iso.IsolatedAt,
			"reason":      iso.Reason,
		})
	}
	var updatedAt any
	if p.UpdatedAt != "" {
		updatedAt = p.UpdatedAt
	}
	return M{
		"enabled":               p.Enabled,
		"probe_fail_threshold":  p.ProbeFailThreshold,
		"agent_offline_minutes": p.AgentOfflineMinutes,
		"isolated_nodes":        items,
		"updated_at":            updatedAt,
	}
}

func (c *Control) NodeFailoverPolicy() M {
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		out = formatFailoverPolicyViewTx(d, loadFailoverPolicyTx(d))
	})
	return out
}

func (c *Control) SaveNodeFailoverPolicy(actor, key string, req NodeFailoverPolicyInput) M {
	req.Validate()
	path := "/settings/failover"
	var out M
	var affectedUsers []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		next := storedFailoverPolicy{
			Enabled:             req.Enabled,
			ProbeFailThreshold:  req.ProbeFailThreshold,
			AgentOfflineMinutes: req.AgentOfflineMinutes,
			UpdatedAt:           now(),
		}
		putMeta(d, failoverPolicyMetaKey, string(canonical(next)))
		if !next.Enabled {
			isolated := loadIsolatedNodesTx(d)
			if len(isolated) > 0 {
				d.Exec("DELETE FROM meta WHERE key >= 'node-failover-isolated:' AND key < 'node-failover-isolated;'")
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key LIKE 'controller-failover:%' AND state<>'resolved'")
				for _, r := range d.Rows("SELECT id FROM users WHERE status<>'disabled'") {
					affectedUsers = append(affectedUsers, str(r["id"]))
				}
			}
		}
		out = formatFailoverPolicyViewTx(d, next)
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "update_failover_policy", "controller", fmt.Sprintf("更新故障节点订阅自愈策略（启用=%v，巡检阈值=%d次，离线超时=%d分钟）", next.Enabled, next.ProbeFailThreshold, next.AgentOfflineMinutes))
	})
	if !replayed {
		if len(affectedUsers) > 0 {
			c.refreshAffectedUsers(affectedUsers)
		} else {
			c.hub().NotifyWork()
		}
	}
	return out
}

func (c *Control) ClearNodeFailover(actor, key, nodeID string) M {
	validIdentity(nodeID)
	path := "/nodes/" + nodeID + "/failover/clear"
	reqBody := M{"node_id": nodeID}
	var out M
	var affected []string
	var nodeName string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, reqBody); out != nil {
			replayed = true
			return
		}
		n := d.One("SELECT id,name FROM nodes WHERE id=?", nodeID)
		if n == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		nodeName = str(n["name"])
		d.Exec("DELETE FROM meta WHERE key=?", failoverIsolatedMetaPrefix+nodeID)
		d.Exec("DELETE FROM meta WHERE key=?", "endpoint-probe-fail-streak:"+nodeID)
		putMeta(d, "failover-cleared-at:"+nodeID, now())
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "controller-failover:"+nodeID)
		for _, r := range d.Rows("SELECT DISTINCT c.user_id FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled'", nodeID) {
			affected = append(affected, str(r["user_id"]))
		}
		out = M{
			"cleared":         true,
			"node_id":         nodeID,
			"refreshed_users": len(affected),
		}
		c.remember(d, actor, key, path, reqBody, out, 200, false)
		audit(d, actor, "clear_node_failover", nodeID, fmt.Sprintf("手动解除节点「%s」订阅故障隔离", nodeName))
	})
	if !replayed {
		if len(affected) > 0 {
			c.refreshAffectedUsers(affected)
		}
		c.notifyOpsEventAsync(
			"failover",
			fmt.Sprintf("✅ 已手动恢复节点「%s」订阅发布", nodeName),
			fmt.Sprintf("• 节点：%s (<code>%s</code>)\n• 已刷新受影响用户订阅：%d 位", html.EscapeString(nodeName), html.EscapeString(nodeID), len(affected)),
			fmt.Sprintf("已手动解除节点 %s (%s) 的订阅故障隔离，刷新 %d 位用户订阅。", nodeName, nodeID, len(affected)),
		)
	}
	return out
}

func (c *Control) reconcileNodeFailover() {
	type failoverEvent struct {
		nodeID   string
		nodeName string
		isolated bool
		reason   string
	}
	var events []failoverEvent
	var affectedUsers []string
	nowTime := time.Now().UTC()

	_ = Attempt(func() {
		// Read-only pre-check first to preserve zero write-lock overhead when failover is disabled or idle.
		var policy storedFailoverPolicy
		needsWrite := false
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			policy = loadFailoverPolicyTx(d)
			if !policy.Enabled {
				return
			}
			isolated := loadIsolatedNodesTx(d)
			rows := d.Rows(`SELECT n.id,n.enabled,COALESCE(a.state,'') AS agent_state,a.last_seen
				FROM nodes n LEFT JOIN agents a ON a.node_id=n.id`)
			for _, r := range rows {
				nid := str(r["id"])
				_, wasIso := isolated[nid]
				if integer(r["enabled"]) == 0 {
					if wasIso {
						needsWrite = true
						return
					}
					continue
				}
				streak := integer(d.Value("SELECT value FROM meta WHERE key=?", "endpoint-probe-fail-streak:"+nid))
				hasFail := streak >= int64(policy.ProbeFailThreshold)
				if !hasFail && policy.AgentOfflineMinutes > 0 && str(r["agent_state"]) != "" {
					seenRaw := str(r["last_seen"])
					if seenRaw != "" {
						if seenAt, err := time.Parse(time.RFC3339Nano, seenRaw); err == nil {
							baseTime := seenAt
							if clrRaw := str(d.Value("SELECT value FROM meta WHERE key=?", "failover-cleared-at:"+nid)); clrRaw != "" {
								if clrAt, err := time.Parse(time.RFC3339Nano, clrRaw); err == nil && clrAt.After(baseTime) {
									baseTime = clrAt
								}
							}
							if nowTime.Sub(baseTime) >= time.Duration(policy.AgentOfflineMinutes)*time.Minute {
								hasFail = true
							}
						}
					}
				}
				if hasFail != wasIso {
					needsWrite = true
					return
				}
			}
		})
		if !policy.Enabled || !needsWrite {
			return
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			policy := loadFailoverPolicyTx(d)
			if !policy.Enabled {
				return
			}
			isolated := loadIsolatedNodesTx(d)
			rows := d.Rows(`SELECT n.id,n.name,n.enabled,COALESCE(a.state,'') AS agent_state,a.last_seen
				FROM nodes n LEFT JOIN agents a ON a.node_id=n.id ORDER BY n.id`)
			changedNodes := map[string]bool{}
			for _, r := range rows {
				nid := str(r["id"])
				name := str(r["name"])
				if name == "" {
					name = nid
				}
				if integer(r["enabled"]) == 0 {
					if _, wasIso := isolated[nid]; wasIso {
						d.Exec("DELETE FROM meta WHERE key=?", failoverIsolatedMetaPrefix+nid)
						d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "controller-failover:"+nid)
					}
					continue
				}

				failReason := ""
				streak := integer(d.Value("SELECT value FROM meta WHERE key=?", "endpoint-probe-fail-streak:"+nid))
				if streak >= int64(policy.ProbeFailThreshold) {
					failReason = fmt.Sprintf("连续 %d 次代理入口巡检不可达（阈值 %d 次）", streak, policy.ProbeFailThreshold)
				} else if policy.AgentOfflineMinutes > 0 && str(r["agent_state"]) != "" {
					seenRaw := str(r["agent_last_seen"])
					if seenRaw == "" {
						seenRaw = str(r["last_seen"])
					}
					if seenRaw != "" {
						if seenAt, err := time.Parse(time.RFC3339Nano, seenRaw); err == nil {
							baseTime := seenAt
							if clrRaw := str(d.Value("SELECT value FROM meta WHERE key=?", "failover-cleared-at:"+nid)); clrRaw != "" {
								if clrAt, err := time.Parse(time.RFC3339Nano, clrRaw); err == nil && clrAt.After(baseTime) {
									baseTime = clrAt
								}
							}
							offlineDur := nowTime.Sub(baseTime)
							if offlineDur >= time.Duration(policy.AgentOfflineMinutes)*time.Minute {
								failReason = fmt.Sprintf("节点 Agent 心跳已中断 %d 分钟（阈值 %d 分钟）", int(offlineDur.Minutes()), policy.AgentOfflineMinutes)
							}
						}
					}
				}

				_, wasIsolated := isolated[nid]
				if failReason != "" && !wasIsolated {
					iso := storedFailoverIsolation{IsolatedAt: now(), Reason: failReason}
					putMeta(d, failoverIsolatedMetaPrefix+nid, string(canonical(iso)))
					alert(d, "controller-failover:"+nid, "故障节点已自动从订阅摘除", fmt.Sprintf("节点「%s」因「%s」已暂时从用户订阅隐藏，恢复后将自动放回", name, failReason), "high", nid)
					audit(d, "system", "node_failover_isolate", nid, "自动从订阅摘除故障节点："+failReason)
					changedNodes[nid] = true
					events = append(events, failoverEvent{nodeID: nid, nodeName: name, isolated: true, reason: failReason})
				} else if failReason == "" && wasIsolated {
					d.Exec("DELETE FROM meta WHERE key=?", failoverIsolatedMetaPrefix+nid)
					d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "controller-failover:"+nid)
					audit(d, "system", "node_failover_recover", nid, "故障节点已恢复健康，自动放回用户订阅")
					changedNodes[nid] = true
					events = append(events, failoverEvent{nodeID: nid, nodeName: name, isolated: false, reason: "节点巡检与心跳已恢复正常"})
				}
			}
			if len(changedNodes) > 0 {
				userSet := map[string]bool{}
				for nid := range changedNodes {
					for _, u := range d.Rows("SELECT DISTINCT c.user_id FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled'", nid) {
						userSet[str(u["user_id"])] = true
					}
				}
				for uid := range userSet {
					affectedUsers = append(affectedUsers, uid)
				}
			}
		})
	})

	if len(affectedUsers) > 0 {
		c.refreshAffectedUsers(affectedUsers)
	}
	for _, ev := range events {
		if ev.isolated {
			c.notifyOpsEventAsync(
				"failover",
				fmt.Sprintf("⚠️ 已自动摘除故障节点「%s」", ev.nodeName),
				fmt.Sprintf("• 节点：%s (<code>%s</code>)\n• 触发原因：%s\n• 处理动作：已暂时从用户订阅中隐藏，保留原凭据不吊销；恢复后将自动放回。", html.EscapeString(ev.nodeName), html.EscapeString(ev.nodeID), html.EscapeString(ev.reason)),
				fmt.Sprintf("故障节点 %s (%s) 因「%s」已自动从用户订阅摘除，恢复后自动放回。", ev.nodeName, ev.nodeID, ev.reason),
			)
		} else {
			c.notifyOpsEventAsync(
				"failover",
				fmt.Sprintf("✅ 节点「%s」已恢复并放回订阅", ev.nodeName),
				fmt.Sprintf("• 节点：%s (<code>%s</code>)\n• 状态：%s，已自动刷新受影响用户订阅。", html.EscapeString(ev.nodeName), html.EscapeString(ev.nodeID), html.EscapeString(ev.reason)),
				fmt.Sprintf("节点 %s (%s) 已恢复健康并自动重新放回用户订阅。", ev.nodeName, ev.nodeID),
			)
		}
	}
}
