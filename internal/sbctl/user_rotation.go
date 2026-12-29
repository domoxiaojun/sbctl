package sbctl

import (
	"strings"
)

type ResetSubscription struct {
	Revision   *int64 `json:"revision"`
	Generation *int64 `json:"generation"`
	Reason     string `json:"reason"`
}

type RotateCredentials struct {
	Revision          *int64 `json:"revision"`
	Reason            string `json:"reason"`
	ResetSubscription *bool  `json:"reset_subscription,omitempty"`
}

func (c *Control) RotateCredentials(actor, key, user string, req RotateCredentials) M {
	validation := EnableUser{req.Revision, req.Reason}
	validation.Validate()
	req.Reason = validation.Reason
	resetSub := req.ResetSubscription == nil || *req.ResetSubscription
	path := "/users/" + user + "/rotate-credentials"
	var result M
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
		if userManagement(d, user)["archived_at"] != nil {
			fail("USER_ARCHIVED", "请先恢复归档用户，再轮换凭证", 409)
		}
		if u["status"] == "disabled" {
			fail("USER_DISABLED", "已禁用用户请使用重新启用", 409)
		}
		nodeRows, wantedByNode, orderedNodeIDs := resolveUserSavedTargets(d, user, false)
		nodeIDs := make([]string, 0, len(orderedNodeIDs))
		for _, nid := range orderedNodeIDs {
			nodeIDs = append(nodeIDs, nid)
			if hasMutatingNodeJob(d, nid) {
				fail("NODE_BUSY", "所选节点正在更新管理配置，请稍后轮换凭证", 409)
			}
		}
		for _, r := range d.Rows("SELECT id,node_id,fingerprint,revoked FROM credentials WHERE user_id=?", user) {
			d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", r["node_id"], r["fingerprint"], r["id"], now())
			if integer(r["revoked"]) == 0 {
				nodeIDs = append(nodeIDs, str(r["node_id"]))
			}
		}
		d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE user_id=?", user)
		for _, nid := range orderedNodeIDs {
			n := nodeRows[nid]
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
			fail("SUBSCRIPTION_REVOKE_PENDING", "旧订阅内容暂时无法撤回，轮换凭证未提交，请稍后重试", 409)
		}
		if resetSub {
			t := token(48)
			d.Exec("UPDATE subscriptions SET token_hash=?,token_ciphertext=?,generation=generation+1,state='pending' WHERE user_id=?", hash([]byte(t)), c.Vault.Encrypt(t), user)
		} else {
			d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", user)
		}
		d.Exec("UPDATE users SET status='provisioning',revision=revision+1 WHERE id=?", user)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+user)
		id := operation(d, "rotate_credentials", user, str(u["display_name"]), unique(nodeIDs), 100)
		result = M{"operation_id": id}
		c.remember(d, actor, key, path, req, result, 202, false)
		audit(d, actor, "rotate_credentials", user, req.Reason)
	})
	c.hub().invalidatePublish(user)
	c.hub().NotifyWork()
	return result
}

func (c *Control) ResetSubscription(actor, key, id string, req ResetSubscription) M {
	validation := EnableUser{req.Revision, req.Reason}
	validation.Validate()
	if req.Generation == nil || *req.Generation < 1 {
		fail("INVALID_REQUEST", "缺少订阅版本", 422)
	}
	path := "/users/" + id + "/subscription-reset"
	var out M
	replayed := false
	func() {
		unlock := c.Public.Lock()
		defer unlock()
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if out = c.replay(d, actor, key, path, req); out != nil {
				replayed = true
				return
			}
			u := d.One("SELECT u.*,s.token_hash,s.generation,s.state FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=?", id)
			if u == nil {
				fail("NOT_FOUND", "用户不存在", 404)
			}
			if integer(u["revision"]) != *req.Revision {
				fail("STALE_REVISION", "用户状态已变化，请刷新后重试", 409)
			}
			if integer(u["generation"]) != *req.Generation {
				fail("STALE_REVISION", "订阅已经重置，请刷新获取新链接", 409)
			}
			if u["status"] != "active" || u["state"] != "published" {
				fail("NOT_READY", "仅可重置已启用且已发布的订阅", 409)
			}
			if err := Attempt(func() { c.Public.Revoke(str(u["token_hash"])) }); err != nil {
				fail("SUBSCRIPTION_REVOKE_PENDING", "旧链接暂时无法吊销，请稍后重试", 409)
			}
			t := token(48)
			d.Exec("UPDATE subscriptions SET token_hash=?,token_ciphertext=?,generation=generation+1,state='pending' WHERE user_id=?", hash([]byte(t)), c.Vault.Encrypt(t), id)
			// Preserve user authorization revision: resetting a URL must not supersede grants.
			out = M{"saved": true, "generation": integer(u["generation"]) + 1}
			c.remember(d, actor, key, path, req, out, 200, false)
			audit(d, actor, "reset_subscription", id, strings.TrimSpace(req.Reason))
		})
	}()
	if !replayed {
		c.hub().invalidatePublish(id)
		c.RefreshSubscription(id)
		c.hub().NotifyWork()
	}
	return out
}
