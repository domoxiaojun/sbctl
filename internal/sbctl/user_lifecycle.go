package sbctl

import (
	"fmt"
	"time"
)

func (c *Control) CreateUser(actor, key string, req CreateUser, imported M) M {
	req.Validate()
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, "/users", req); result != nil {
			return
		}
		if integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'")) >= int64(c.Settings.MaxUsers) {
			fail("USER_LIMIT", "已达到当前用户容量上限", 409)
		}
		nodeRows, wantedByNode, orderedNodeIDs := resolveSelectionTargets(d, req.GroupIDs, req.Endpoints, true)
		nodes := []M{}
		for _, nid := range orderedNodeIDs {
			if len(wantedByNode[nid]) > 0 {
				nodes = append(nodes, nodeRows[nid])
			}
		}
		if len(nodes) == 0 {
			fail("GRANT_EMPTY", "所选节点或分组没有通过当前配置验证的授权入口")
		}
		for _, n := range nodes {
			if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", n["id"])) > 0 {
				fail("NODE_BUSY", "所选节点正在更新管理配置，请稍后添加用户", 409)
			}
		}
		uid := identifier("usr")
		d.Exec("INSERT INTO users VALUES (?,?,?,?,?,?)", uid, req.DisplayName, req.Note, "provisioning", 1, now())
		if req.ExpiresAt != nil || (req.QuotaLimitBytes != "" && req.QuotaLimitBytes != "0") || req.QuotaResetDay > 0 {
			var expVal any
			if req.ExpiresAt != nil {
				expVal = *req.ExpiresAt
			}
			cycle := userQuotaCycleKey(time.Now(), req.QuotaResetDay)
			d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes,quota_reset_day,quota_reset_cycle) VALUES (?,0,?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET expires_at=excluded.expires_at,quota_limit_bytes=excluded.quota_limit_bytes,quota_reset_day=excluded.quota_reset_day,quota_reset_cycle=excluded.quota_reset_cycle", uid, expVal, req.QuotaLimitBytes, req.QuotaResetDay, cycle)
		}
		for _, g := range unique(req.GroupIDs) {
			d.Exec("INSERT INTO grants VALUES (?,?)", uid, g)
		}
		for _, ep := range req.Endpoints {
			d.Exec("INSERT INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, ep.NodeID, ep.InboundID)
		}
		nodeIDs := []string{}
		for _, n := range nodes {
			nid := str(n["id"])
			nodeIDs = append(nodeIDs, nid)
			endpoints := sortedEndpointSlice(wantedByNode[nid])
			for _, ep := range endpoints {
				var old M
				if imported != nil {
					v := mapping(imported[nid])[ep.InboundID]
					protocolCount := 0
					for _, candidate := range endpoints {
						if candidate.Protocol == ep.Protocol {
							protocolCount++
						}
					}
					if v == nil && protocolCount == 1 {
						v = mapping(imported[nid])[ep.Protocol]
					}
					if v == nil {
						fail("IMPORT_INCOMPLETE", "导入缺少节点协议凭据")
					}
					old = mapping(v)
				}
				c.credential(d, uid, n, ep, old)
			}
		}
		t := token(48)
		d.Exec("INSERT INTO subscriptions VALUES (?,?,?,?,?,0)", uid, hash([]byte(t)), c.Vault.Encrypt(t), 1, "pending")
		id := operation(d, "create_user", uid, req.DisplayName, nodeIDs, 10)
		result = M{"operation_id": id}
		c.remember(d, actor, key, "/users", req, result, 202, false)
		audit(d, actor, "create_user", uid, "创建独立身份并提交节点授权")
	})
	c.hub().NotifyWork()
	return result
}
func disableUserCredentials(d *DB, user, displayName string) string {
	nodes := []string{}
	for _, r := range d.Rows("SELECT * FROM credentials WHERE user_id=?", user) {
		nodes = append(nodes, str(r["node_id"]))
		d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", r["node_id"], r["fingerprint"], r["id"], now())
	}
	d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE user_id=?", user)
	d.Exec("UPDATE users SET status='disabled',revision=revision+1 WHERE id=?", user)
	d.Exec("UPDATE subscriptions SET state='revoke_pending' WHERE user_id=?", user)
	return operation(d, "disable_user", user, displayName, nodes, 100)
}

func (c *Control) DisableUser(actor, key, user string, req DisableUser) M {
	req.Validate()
	path := "/users/" + user + "/disable"
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, req); result != nil {
			return
		}
		u := d.One("SELECT * FROM users WHERE id=?", user)
		if u == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		if integer(u["revision"]) != *req.Revision {
			fail("STALE_REVISION", "用户状态已变化，请刷新后重试", 409)
		}
		if str(u["status"]) == "disabled" {
			fail("ALREADY_DISABLED", "用户已经禁用", 409)
		}
		id := disableUserCredentials(d, user, str(u["display_name"]))
		result = M{"operation_id": id}
		c.remember(d, actor, key, path, req, result, 202, false)
		audit(d, actor, "disable_user", user, req.Reason)
	})
	c.RevokeSubscription(user)
	c.hub().NotifyWork()
	return result
}

func (c *Control) autoDisableUser(user, auditAction, reason string, beforeDisable func(*DB) (bool, string)) {
	disabled := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		u := d.One("SELECT * FROM users WHERE id=?", user)
		if u == nil || str(u["status"]) == "disabled" {
			return
		}
		finalReason := reason
		if beforeDisable != nil {
			ok, overrideReason := beforeDisable(d)
			if !ok {
				return
			}
			if overrideReason != "" {
				finalReason = overrideReason
			}
		}
		disableUserCredentials(d, user, str(u["display_name"]))
		audit(d, "system", auditAction, user, finalReason)
		disabled = true
	})
	if disabled {
		c.RevokeSubscription(user)
		c.hub().NotifyWork()
	}
}

func (c *Control) autoDisableExpiredUser(user, reason string) {
	c.autoDisableUser(user, "expire_user", reason, func(d *DB) (bool, string) {
		expRaw := str(d.Value("SELECT expires_at FROM user_management WHERE user_id=?", user))
		if expRaw == "" {
			return false, ""
		}
		exp, err := time.Parse(time.RFC3339Nano, expRaw)
		return err == nil && !time.Now().UTC().Before(exp), ""
	})
}

func (c *Control) autoDisableQuotaUser(user string, q UserQuotaView) {
	freshTotals, err := loadManagedUserTotals(c.Settings.TrafficDB)
	if err != nil {
		return
	}
	c.autoDisableUser(user, "quota_exceeded_user", "", func(d *DB) (bool, string) {
		limitStr := str(d.Value("SELECT COALESCE(quota_limit_bytes,'0') FROM user_management WHERE user_id=?", user))
		if limitStr == "" {
			limitStr = "0"
		}
		baselines := loadUserQuotaBaselines(d, user)
		latest := computeUserQuotaView(freshTotals[user], baselines[user], limitStr)
		if latest.State != "exceeded" {
			return false, ""
		}
		reconcileUserQuotaAlert(d, user, latest)
		return true, fmt.Sprintf("已用流量 %s 达到或超过配额上限 %s，系统自动禁用并吊销订阅", formatQuotaBytes(latest.Used), formatQuotaBytes(latest.Limit))
	})
}
