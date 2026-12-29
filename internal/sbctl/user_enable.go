package sbctl

import (
	"strings"
	"time"
)

func (c *Control) RevokeSubscription(user string) {
	err := Attempt(func() {
		unlock := c.Public.Lock()
		defer unlock()
		batch := c.Public.NewIndexBatch()
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			r := d.One("SELECT s.token_hash,s.publish_revision,s.generation,u.status FROM subscriptions s JOIN users u ON s.user_id=u.id WHERE user_id=?", user)
			if r != nil && str(r["status"]) == "disabled" {
				c.withdrawPublicationWithBatch(d, user, r, batch.CurrentEntry(str(r["token_hash"])), batch)
				d.Exec("UPDATE subscriptions SET state='revoked' WHERE user_id=?", user)
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+user)
			}
			batch.Commit()
		})
	})
	if err != nil {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			alert(d, "subscription:"+user, "订阅撤销待重试", "用户已禁用，公开订阅索引更新失败，等待重试", "high", nil)
		})
	} else {
		c.hub().invalidatePublish(user)
	}
}
func (c *Control) EnableUser(actor, key, user string, req EnableUser) M {
	req.Validate()
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	path := "/users/" + user + "/enable"
	var result M
	// Use the same lock order as publication. Remove the old public entry before
	// committing a new token, so a crash can never make the old link live again.
	unlock := c.Public.Lock()
	defer unlock()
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
		mgmt := userManagement(d, user)
		if mgmt["archived_at"] != nil {
			fail("USER_ARCHIVED", "请先恢复归档用户，再重新启用", 409)
		}
		if mgmt["expires_at"] != nil && str(mgmt["expires_at"]) != "" {
			if exp, err := time.Parse(time.RFC3339Nano, str(mgmt["expires_at"])); err == nil && !time.Now().UTC().Before(exp) {
				fail("USER_EXPIRED", "用户有效期已届满，请先修改或清空到期时间再重新启用", 409)
			}
		}
		quotaLimit := strings.TrimSpace(str(mgmt["quota_limit_bytes"]))
		if totalsErr != nil && quotaLimit != "" && quotaLimit != "0" {
			fail("TRAFFIC_UNAVAILABLE", "流量统计库暂不可用，无法校验用户配额状态，请稍后重试", 503)
		}
		if totalsErr == nil {
			base := loadUserQuotaBaselines(d, user)[user]
			q := computeUserQuotaView(rawTotals[user], base, quotaLimit)
			if q.State == "exceeded" {
				fail("USER_QUOTA_EXCEEDED", "用户流量配额已用尽，请先重置已用流量或提高配额上限后再重新启用", 409)
			}
			reconcileUserQuotaAlert(d, user, q)
		}
		if u["status"] != "disabled" {
			fail("NOT_DISABLED", "只能重新启用已禁用的用户", 409)
		}
		if integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'")) >= int64(c.Settings.MaxUsers) {
			fail("USER_LIMIT", "已达到当前用户容量上限", 409)
		}
		nodeRows, wantedByNode, orderedNodeIDs := resolveUserSavedTargets(d, user, false)
		for _, nid := range orderedNodeIDs {
			if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", nid)) > 0 {
				fail("NODE_BUSY", "所选节点正在更新管理配置，请稍后重新启用", 409)
			}
		}
		// A disabled identity must never regain any previous credential, including
		// when a node has not yet acknowledged the preceding revocation.
		for _, r := range d.Rows("SELECT * FROM credentials WHERE user_id=?", user) {
			d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", r["node_id"], r["fingerprint"], r["id"], now())
		}
		d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE user_id=?", user)
		nodeIDs := []string{}
		for _, nid := range orderedNodeIDs {
			n := nodeRows[nid]
			nodeIDs = append(nodeIDs, nid)
			for _, ep := range sortedEndpointSlice(wantedByNode[nid]) {
				c.credential(d, user, n, ep, nil)
			}
		}
		sub := d.One("SELECT token_hash,generation,publish_revision FROM subscriptions WHERE user_id=?", user)
		oldToken := str(sub["token_hash"])
		if oldToken == "" {
			fail("SUBSCRIPTION_MISSING", "用户订阅记录缺失，需维护处理", 409)
		}
		if err := Attempt(func() { c.withdrawPublication(d, user, sub, mapping(c.Public.Current()[oldToken])) }); err != nil {
			fail("SUBSCRIPTION_REVOKE_PENDING", "旧订阅链接暂时无法吊销，重新启用未提交，请稍后重试", 409)
		}
		t := token(48)
		d.Exec("UPDATE subscriptions SET token_hash=?,token_ciphertext=?,generation=generation+1,state='pending' WHERE user_id=?", hash([]byte(t)), c.Vault.Encrypt(t), user)
		d.Exec("UPDATE users SET status='provisioning',revision=revision+1 WHERE id=?", user)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+user)
		id := operation(d, "enable_user", user, str(u["display_name"]), nodeIDs, 10)
		result = M{"operation_id": id}
		c.remember(d, actor, key, path, req, result, 202, false)
		audit(d, actor, "enable_user", user, req.Reason)
	})
	c.hub().invalidatePublish(user)
	c.hub().NotifyWork()
	return result
}
