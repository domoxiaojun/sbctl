package sbctl

import (
	"encoding/json"
	"math/big"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type NodeDisableInput struct {
	Version *int64 `json:"version"`
	Reason  string `json:"reason"`
}

type NodeEnableInput struct {
	Version         *int64 `json:"version"`
	Reason          string `json:"reason"`
	ReconcileGrants bool   `json:"reconcile_grants,omitempty"`
}

type NodeDeleteInput struct {
	Version      *int64 `json:"version"`
	Reason       string `json:"reason"`
	ForceOffline bool   `json:"force_offline,omitempty"`
}

type NodeReconcileInput struct {
	Reason string `json:"reason"`
}

func validateLifecycleReason(reason, fallback string) string {
	trimmed := strings.TrimSpace(reason)
	if trimmed == "" && fallback != "" {
		trimmed = fallback
	}
	if utf8.RuneCountInString(trimmed) < 1 || utf8.RuneCountInString(trimmed) > 160 {
		fail("INVALID_REQUEST", "原因必填且最多 160 字", 422)
	}
	for _, r := range trimmed {
		if r < 32 || r == 127 {
			fail("INVALID_REQUEST", "原因不能包含控制字符", 422)
		}
	}
	return trimmed
}

func validateLifecycleVersion(version *int64, reason string) string {
	if version == nil || *version < 0 {
		fail("INVALID_REQUEST", "缺少节点管理版本", 422)
	}
	return validateLifecycleReason(reason, "")
}

func hasMutatingNodeJob(d *DB, nodeID string) bool {
	return integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND ((kind IN ('configure','protocol_change','config_change','outbound_change','restart') AND state IN ('queued','running')) OR (kind='auto_adopt' AND state='running'))", nodeID)) > 0
}

// reconcileNodeUsers issues missing active credentials on an enabled node for all
// non-disabled users whose granted groups or direct node/inbound grants cover this node.
func reconcileNodeUsers(d *DB, c *Control, actor, nodeID, reason string) ([]string, []string) {
	node := d.One("SELECT * FROM nodes WHERE id=? AND enabled=1", nodeID)
	if node == nil {
		return nil, []string{}
	}
	endpoints := grantableEndpoints(d, node)
	if len(endpoints) == 0 {
		return nil, []string{}
	}
	byInbound := map[string]Endpoint{}
	for _, ep := range endpoints {
		byInbound[ep.InboundID] = ep
	}
	userNames := map[string]string{}
	userWanted := map[string]map[string]Endpoint{}
	addAll := func(uid, name string) {
		userNames[uid] = name
		if userWanted[uid] == nil {
			userWanted[uid] = map[string]Endpoint{}
		}
		for _, ep := range endpoints {
			userWanted[uid][ep.InboundID] = ep
		}
	}
	for _, u := range d.Rows(`SELECT DISTINCT u.id,u.display_name
		FROM users u
		JOIN grants g ON g.user_id=u.id
		JOIN group_nodes gn ON gn.group_id=g.group_id
		WHERE gn.node_id=? AND u.status<>'disabled'
		ORDER BY u.id`, nodeID) {
		addAll(str(u["id"]), str(u["display_name"]))
	}
	for _, r := range d.Rows(`SELECT u.id,u.display_name,ug.inbound_id
		FROM user_inbound_grants ug
		JOIN users u ON u.id=ug.user_id
		WHERE ug.node_id=? AND u.status<>'disabled'
		ORDER BY u.id,ug.inbound_id`, nodeID) {
		uid := str(r["id"])
		iid := str(r["inbound_id"])
		if iid == "*" {
			addAll(uid, str(r["display_name"]))
			continue
		}
		if ep, ok := byInbound[iid]; ok {
			userNames[uid] = str(r["display_name"])
			if userWanted[uid] == nil {
				userWanted[uid] = map[string]Endpoint{}
			}
			userWanted[uid][iid] = ep
		}
	}
	for _, r := range d.Rows("SELECT user_id,inbound_id FROM inbound_grant_exclusions WHERE node_id=?", nodeID) {
		delete(userWanted[str(r["user_id"])], str(r["inbound_id"]))
	}
	orderedUIDs := make([]string, 0, len(userWanted))
	for uid := range userWanted {
		orderedUIDs = append(orderedUIDs, uid)
	}
	sort.Strings(orderedUIDs)

	affected := make([]string, 0, len(orderedUIDs))
	opIDs := make([]string, 0, len(orderedUIDs))
	for _, uid := range orderedUIDs {
		assigned := map[string]bool{}
		for _, row := range d.Rows("SELECT inbound_id FROM credentials WHERE user_id=? AND node_id=? AND revoked=0", uid, nodeID) {
			assigned[str(row["inbound_id"])] = true
		}
		var missing []Endpoint
		for _, ep := range sortedEndpointSlice(userWanted[uid]) {
			if !assigned[ep.InboundID] {
				missing = append(missing, ep)
			}
		}
		if len(missing) == 0 {
			continue
		}
		for _, ep := range missing {
			c.credential(d, uid, node, ep, nil)
		}
		d.Exec("UPDATE users SET revision=revision+1,status='provisioning' WHERE id=?", uid)
		d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
		opID := operation(d, "update_grants", uid, userNames[uid], []string{nodeID}, 10)
		audit(d, actor, "reconcile_grants", uid, reason)
		affected = append(affected, uid)
		opIDs = append(opIDs, opID)
	}
	return affected, opIDs
}

// drainNodeCredentials revokes all active credentials on a node, marks it disabled,
// and queues a retire_node task when needed.
func drainNodeCredentials(d *DB, id, name string, revision int64) ([]string, []string) {
	activeCreds := d.Rows("SELECT id,user_id,fingerprint FROM credentials WHERE node_id=? AND revoked=0", id)
	var affected []string
	seenUsers := map[string]bool{}
	for _, row := range activeCreds {
		d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", id, row["fingerprint"], row["id"], now())
		uid := str(row["user_id"])
		if !seenUsers[uid] {
			seenUsers[uid] = true
			affected = append(affected, uid)
		}
	}
	d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE node_id=? AND revoked=0", id)
	d.Exec("UPDATE nodes SET enabled=0 WHERE id=?", id)
	opIDs := []string{}
	if len(activeCreds) > 0 || revision > 0 {
		opID := identifier("op")
		d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES (?,'retire_node',NULL,?,'queued',100,?)", opID, name, now())
		d.Exec("INSERT INTO operation_targets VALUES (?,?,'queued','等待排空节点凭据',NULL)", opID, id)
		d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,100,'queued',?)", identifier("task"), opID, id, timestamp())
		opIDs = append(opIDs, opID)
	}
	return affected, opIDs
}

func (c *Control) DisableNode(actor, key, id string, req NodeDisableInput) M {
	validIdentity(id)
	req.Reason = validateLifecycleVersion(req.Version, req.Reason)
	path := "/nodes/" + id + "/disable"
	var out M
	var affected []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		n := d.One("SELECT n.*,COALESCE(m.version,0) AS mgmt_version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", id)
		if n == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		if integer(n["mgmt_version"]) != *req.Version {
			fail("STALE_REVISION", "节点信息已变化，请刷新后重试", 409)
		}
		if integer(n["enabled"]) == 0 {
			fail("ALREADY_DISABLED", "节点已处于暂停排空状态", 409)
		}
		if hasMutatingNodeJob(d, id) {
			fail("NODE_BUSY", "节点仍有配置或维护任务正在执行", 409)
		}
		var opIDs []string
		affected, opIDs = drainNodeCredentials(d, id, str(n["name"]), integer(n["revision"]))
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key IN (?,?,?)", "telemetry:"+id, "endpoint-probe:"+id, "controller-failover:"+id)
		d.Exec("DELETE FROM meta WHERE key IN (?,?)", "endpoint-probe-fail-streak:"+id, failoverIsolatedMetaPrefix+id)
		nextVer := *req.Version + 1
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,?,'{}') ON CONFLICT(node_id) DO UPDATE SET version=excluded.version", id, nextVer)
		out = M{"saved": true, "version": nextVer, "revoked_users": len(affected), "reconciled_users": 0, "operation_ids": opIDs}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "disable_node", id, req.Reason)
	})
	if !replayed {
		c.hub().invalidateAgentAuth(id)
		c.invalidateAgentAllowlist()
		c.refreshAffectedUsers(affected)
		NewWorker(c, nil).ExportInventory()
	}
	return out
}

func (c *Control) EnableNode(actor, key, id string, req NodeEnableInput) M {
	validIdentity(id)
	req.Reason = validateLifecycleVersion(req.Version, req.Reason)
	path := "/nodes/" + id + "/enable"
	var out M
	var affected []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		n := d.One("SELECT n.*,COALESCE(m.version,0) AS mgmt_version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", id)
		if n == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		if integer(n["mgmt_version"]) != *req.Version {
			fail("STALE_REVISION", "节点信息已变化，请刷新后重试", 409)
		}
		if integer(n["enabled"]) != 0 {
			fail("NOT_DISABLED", "节点当前已处于启用状态", 409)
		}
		if hasMutatingNodeJob(d, id) {
			fail("NODE_BUSY", "节点仍有配置或维护任务正在执行", 409)
		}
		if str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", id)) == "conflict" {
			fail("CONFIG_CONFLICT", "请先处理节点配置冲突后再恢复启用", 409)
		}
		d.Exec("UPDATE nodes SET enabled=1 WHERE id=?", id)
		d.Exec("UPDATE node_billing SET auto_drained=0 WHERE node_id=?", id)
		d.Exec("DELETE FROM meta WHERE key=?", "auto-drain:"+id)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "auto-drain:"+id)
		opIDs := []string{}
		if req.ReconcileGrants {
			affected, opIDs = reconcileNodeUsers(d, c, actor, id, req.Reason)
		}
		nextVer := *req.Version + 1
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,?,'{}') ON CONFLICT(node_id) DO UPDATE SET version=excluded.version", id, nextVer)
		out = M{"saved": true, "version": nextVer, "revoked_users": 0, "reconciled_users": len(opIDs), "operation_ids": opIDs}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "enable_node", id, req.Reason)
	})
	if !replayed {
		c.hub().invalidateAgentAuth(id)
		c.invalidateAgentAllowlist()
		c.refreshAffectedUsers(affected)
		c.hub().QueueNodeHealthCheck(id)
		NewWorker(c, nil).ExportInventory()
	}
	return out
}

func (c *Control) ReconcileNodeGrants(actor, key, id string, req NodeReconcileInput) M {
	validIdentity(id)
	req.Reason = validateLifecycleReason(req.Reason, "同步分组用户节点授权")
	path := "/nodes/" + id + "/reconcile"
	var out M
	var affected []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		n := d.One("SELECT * FROM nodes WHERE id=?", id)
		if n == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		if integer(n["enabled"]) == 0 {
			fail("NODE_DISABLED", "节点已暂停，请先恢复启用后再同步授权", 409)
		}
		if hasMutatingNodeJob(d, id) {
			fail("NODE_BUSY", "节点仍有配置或维护任务正在执行", 409)
		}
		if state := str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", id)); state == "conflict" || state == "pending_restart" || state == "pending_sync" {
			fail("CONFIG_SYNC_PENDING", "请先等待节点配置同步或处理配置冲突后继续授权", 409)
		}
		if len(grantableEndpoints(d, n)) == 0 {
			fail("GRANT_EMPTY", "当前节点尚无通过验证的可授权入口，请先完成节点检查或入口拨测", 409)
		}
		var opIDs []string
		affected, opIDs = reconcileNodeUsers(d, c, actor, id, req.Reason)
		out = M{"saved": true, "node_id": id, "reconciled_users": len(opIDs), "operation_ids": opIDs}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "reconcile_node", id, req.Reason)
	})
	if !replayed {
		c.refreshAffectedUsers(affected)
	}
	return out
}

func (c *Control) DeleteNode(actor, key, id string, req NodeDeleteInput) M {
	validIdentity(id)
	req.Reason = validateLifecycleVersion(req.Version, req.Reason)
	path := "/nodes/" + id + "/delete"
	var out M
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		n := d.One("SELECT n.enabled,COALESCE(m.version,0) AS mgmt_version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", id)
		if n == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		if integer(n["mgmt_version"]) != *req.Version {
			fail("STALE_REVISION", "节点信息已变化，请刷新后重试", 409)
		}
		if integer(n["enabled"]) != 0 || integer(d.Value("SELECT count(*) FROM credentials WHERE node_id=? AND revoked=0", id)) > 0 {
			fail("DELETE_NOT_READY", "请先暂停并排空节点，再移除节点", 409)
		}
		if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND state IN ('queued','running')", id)) > 0 {
			fail("NODE_BUSY", "节点仍有管理任务正在执行，请完成后重试", 409)
		}
		if !req.ForceOffline && integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", id)) > 0 {
			fail("NODE_REVOKE_PENDING", "节点仍有未确认的凭据撤销任务；若 VPS 已永久销毁，请勾选强制移除离线节点", 409)
		}
		d.Exec("DELETE FROM inbound_retirements WHERE job_id IN (SELECT id FROM node_jobs WHERE node_id=?) OR operation_id IN (SELECT operation_id FROM operation_targets WHERE node_id=?)", id, id)
		d.Exec("DELETE FROM node_jobs WHERE node_id=?", id)
		d.Exec("DELETE FROM outbox WHERE node_id=?", id)
		d.Exec("DELETE FROM operation_targets WHERE node_id=?", id)
		d.Exec("DELETE FROM operations WHERE kind IN ('retire_inbound','retire_node','reconcile_config') AND NOT EXISTS (SELECT 1 FROM operation_targets t WHERE t.operation_id=operations.id)")
		d.Exec("DELETE FROM revocations WHERE node_id=?", id)
		d.Exec("DELETE FROM credentials WHERE node_id=?", id)
		d.Exec("DELETE FROM user_inbound_grants WHERE node_id=?", id)
		d.Exec("DELETE FROM node_requests WHERE node_id=?", id)
		d.Exec("DELETE FROM group_nodes WHERE node_id=?", id)
		d.Exec("DELETE FROM node_catalog WHERE node_id=?", id)
		d.Exec("DELETE FROM node_config_snapshots WHERE node_id=?", id)
		d.Exec("DELETE FROM node_config_history WHERE node_id=?", id)
		d.Exec("DELETE FROM node_probe_history WHERE node_id=?", id)
		d.Exec("DELETE FROM node_management WHERE node_id=?", id)
		d.Exec("DELETE FROM node_subscription_routes WHERE node_id=?", id)
		d.Exec("DELETE FROM node_billing WHERE node_id=?", id)
		d.Exec("DELETE FROM agent_commands WHERE node_id=?", id)
		d.Exec("DELETE FROM agent_registrations WHERE node_id=?", id)
		d.Exec("DELETE FROM agents WHERE node_id=?", id)
		d.Exec("UPDATE alerts SET state='resolved' WHERE node_id=? AND state<>'resolved'", id)
		d.Exec("UPDATE alerts SET node_id=NULL WHERE node_id=?", id)
		d.Exec("DELETE FROM meta WHERE key IN (?,?,?,?,?,?,?,?,?,?)", "auto-drain:"+id, "inbound-probe:"+id, "billing-basis:"+id, "tls-check:"+id, "endpoint-probe:"+id, "endpoint-probe-fail-streak:"+id, failoverIsolatedMetaPrefix+id, "failover-cleared-at:"+id, routingNodeAppliedMetaPrefix+id, trafficAuditNodeAppliedPrefix+id)
		bindings := loadNodeRoutingBindings(d)
		if _, existsBinding := bindings[id]; existsBinding {
			delete(bindings, id)
			saveNodeRoutingBindings(d, bindings)
		}
		d.Exec("DELETE FROM nodes WHERE id=?", id)
		out = M{"deleted": true, "node_id": id}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "delete_node", id, req.Reason)
	})
	if !replayed {
		c.hub().removeNode(id)
		deleteNodeACMEStatusCache(id)
		dropBufferedLiveMinutes(c.Settings.TrafficDB, id)
		c.invalidateAgentAllowlist()
		c.hub().invalidatePublish("")
		_ = os.Remove(c.Settings.ControlDB + ".node-" + hash([]byte(id)) + ".lock")
		Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.PurgeNodeRuntime(id)
		w := NewWorker(c, nil)
		w.ExportInventory()
		w.Reconcile()
	}
	return out
}

// Store one proof alongside the pause, not a growing history. A lower
// partial reading can result from a missing export or an interface change;
// it is not evidence of a new billing cycle or a larger quota.
type autoDrainEvidence struct {
	Cycle  string `json:"cycle"`
	Policy string `json:"policy"`
	Used   string `json:"used"`
}

func drainEvidence(view M) autoDrainEvidence {
	return autoDrainEvidence{
		Cycle:  str(view["cycle_from"]),
		Policy: digest(pick(view, "cycle_timezone", "reset_day", "source", "accounting_mode")),
		Used:   str(view["used_bytes"]),
	}
}

func belowDrainLimit(used, quota *big.Int, pct int64) bool {
	return pct == 0 || quota.Sign() == 0 || new(big.Int).Mul(used, big.NewInt(100)).Cmp(new(big.Int).Mul(quota, big.NewInt(pct))) < 0
}

func canResumeBilling(view M, evidence string) bool {
	pct := integer(view["auto_drain_percent"])
	quota := bytesInt(view["quota_bytes"])
	// Explicitly removing either control is an operator decision, not a measurement.
	if pct == 0 || quota.Sign() == 0 {
		return true
	}
	if (view["completeness"] != "complete" && view["completeness"] != "partial") || !belowDrainLimit(bytesInt(view["used_bytes"]), quota, pct) {
		return false
	}
	var prior autoDrainEvidence
	if json.Unmarshal([]byte(evidence), &prior) != nil {
		return false // A legacy pause can still be released manually.
	}
	current := drainEvidence(view)
	previous, err := time.Parse(time.DateOnly, prior.Cycle)
	used, ok := new(big.Int).SetString(prior.Used, 10)
	if err != nil || !ok || used.Sign() <= 0 || prior.Policy != current.Policy {
		return false
	}
	return current.Cycle > previous.Format(time.DateOnly) ||
		(current.Cycle == prior.Cycle && belowDrainLimit(used, quota, pct))
}

func drainConfig(d *DB, id string) NodeBilling {
	return nodeBillingFromRow(d.One("SELECT * FROM node_billing WHERE node_id=?", id))
}

func billingWindowCurrent(view M, cfg NodeBilling) bool {
	loc, err := time.LoadLocation(cfg.CycleTimezone)
	if err != nil {
		return false
	}
	start, _ := billingCycleWindowIn(time.Now(), cfg.ResetDay, loc)
	return start.Format(time.DateOnly) == view["cycle_from"]
}

func autoDrainNode(c *Control, id, reason string) {
	var cfg NodeBilling
	transaction(c.Settings.ControlDB, false, func(d *DB) { cfg = drainConfig(d, id) })
	if cfg.AutoDrainPercent < 50 || cfg.AutoDrained {
		return
	}
	view := computeNodeBillingView(c.Settings, id, cfg, time.Now())
	quotaPre := bytesInt(view["quota_bytes"])
	usedPre := bytesInt(view["used_bytes"])
	if belowDrainLimit(usedPre, quotaPre, int64(cfg.AutoDrainPercent)) {
		return
	}
	var affected []string
	drained := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		n := d.One("SELECT name,revision,enabled FROM nodes WHERE id=?", id)
		if n == nil || integer(n["enabled"]) == 0 || hasMutatingNodeJob(d, id) || drainConfig(d, id) != cfg || !billingWindowCurrent(view, cfg) {
			return
		}
		putMeta(d, "auto-drain:"+id, string(canonical(drainEvidence(view))))
		affected, _ = drainNodeCredentials(d, id, str(n["name"]), integer(n["revision"]))
		d.Exec("UPDATE node_billing SET auto_drained=1,updated_at=? WHERE node_id=?", now(), id)
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,1,'{}') ON CONFLICT(node_id) DO UPDATE SET version=node_management.version+1", id)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "telemetry:"+id)
		alert(d, "auto-drain:"+id, "节点流量触发自动熔断", reason, "high", id)
		audit(d, "system", "auto_drain_node", id, reason)
		drained = true
	})
	if drained {
		c.hub().invalidateAgentAuth(id)
		c.refreshAffectedUsers(affected)
		NewWorker(c, nil).ExportInventory()
	}
}

func autoResumeDrainedNode(c *Control, id, reason string) {
	var cfg NodeBilling
	transaction(c.Settings.ControlDB, false, func(d *DB) { cfg = drainConfig(d, id) })
	if !cfg.AutoDrained {
		return
	}
	// Read telemetry outside the control write transaction; bind the decision
	// to the same policy, cycle and atomic pause evidence before reissuing.
	view := computeNodeBillingView(c.Settings, id, cfg, time.Now())
	var affected []string
	resumed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		n := d.One("SELECT enabled FROM nodes WHERE id=?", id)
		if n == nil || integer(n["enabled"]) != 0 || hasMutatingNodeJob(d, id) || drainConfig(d, id) != cfg || !billingWindowCurrent(view, cfg) {
			return
		}
		if !canResumeBilling(view, str(d.Value("SELECT value FROM meta WHERE key=?", "auto-drain:"+id))) {
			return
		}
		if str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", id)) == "conflict" {
			return
		}
		d.Exec("UPDATE nodes SET enabled=1 WHERE id=?", id)
		d.Exec("UPDATE node_billing SET auto_drained=0,updated_at=? WHERE node_id=?", now(), id)
		d.Exec("DELETE FROM meta WHERE key=?", "auto-drain:"+id)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key IN (?,?)", "billing:"+id, "auto-drain:"+id)
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,1,'{}') ON CONFLICT(node_id) DO UPDATE SET version=node_management.version+1", id)
		affected, _ = reconcileNodeUsers(d, c, "system", id, reason)
		audit(d, "system", "auto_resume_node", id, reason)
		resumed = true
	})
	if resumed {
		c.hub().invalidateAgentAuth(id)
		c.refreshAffectedUsers(affected)
		NewWorker(c, nil).ExportInventory()
	}
}
