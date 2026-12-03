package sbctl

import (
	"math/big"
	"strings"
	"time"
)

type UserMetadata struct {
	Version         *int64  `json:"version"`
	DisplayName     string  `json:"display_name"`
	Note            string  `json:"note"`
	ExpiresAt       *string `json:"expires_at,omitempty"`
	QuotaLimitBytes string  `json:"quota_limit_bytes,omitempty"`
}

func validateUserMetaFields(expiresAt *string, quotaLimitBytes string) (*string, string) {
	var expOut *string
	if expiresAt != nil {
		trimmed := strings.TrimSpace(*expiresAt)
		if trimmed != "" {
			parsed, err := time.Parse(time.RFC3339Nano, trimmed)
			if err != nil {
				fail("INVALID_REQUEST", "用户到期时间必须为有效 RFC3339 格式", 422)
			}
			norm := parsed.UTC().Format(time.RFC3339)
			expOut = &norm
		}
	}
	quota := strings.TrimSpace(quotaLimitBytes)
	if quota == "" {
		quota = "0"
	}
	if len(quota) > 30 || (len(quota) > 1 && quota[0] == '0') {
		fail("INVALID_REQUEST", "用户流量配额格式无效", 422)
	}
	for _, ch := range quota {
		if ch < '0' || ch > '9' {
			fail("INVALID_REQUEST", "用户流量配额格式无效", 422)
		}
	}
	v, ok := new(big.Int).SetString(quota, 10)
	if !ok || v.Sign() < 0 {
		fail("INVALID_REQUEST", "用户流量配额必须为非负整数", 422)
	}
	return expOut, v.String()
}
type ArchiveUsers struct {
	Users    []UserVersion `json:"users"`
	Archived bool          `json:"archived"`
}
type UserVersion struct {
	ID       string `json:"id"`
	Version  int64  `json:"version"`
	Revision int64  `json:"revision"`
}

type DeleteUsers struct {
	Users []UserVersion `json:"users"`
}

func (c *Control) DeleteUsers(actor, key string, req DeleteUsers) M {
	if len(req.Users) < 1 || len(req.Users) > 50 {
		fail("INVALID_REQUEST", "每次请选择 1 至 50 位用户", 422)
	}
	path := "/users/delete"
	var out M
	unlock := c.Public.Lock()
	defer unlock()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			return
		}
		seen := map[string]bool{}
		for _, item := range req.Users {
			if seen[item.ID] || item.Version < 0 || item.Revision < 0 {
				fail("INVALID_REQUEST", "用户选择重复或版本无效", 422)
			}
			seen[item.ID] = true
			u := userManagement(d, item.ID)
			if integer(u["metadata_version"]) != item.Version || integer(u["revision"]) != item.Revision {
				fail("STALE_REVISION", "用户状态或资料已变化，请刷新后重试", 409)
			}
			if u["archived_at"] == nil || u["status"] != "disabled" || d.Value("SELECT state FROM subscriptions WHERE user_id=?", item.ID) != "revoked" || integer(d.Value("SELECT count(*) FROM credentials WHERE user_id=? AND revoked=0", item.ID)) > 0 {
				fail("DELETE_NOT_READY", "仅可删除已归档、禁用且订阅和凭据已撤销的用户", 409)
			}
			if integer(d.Value("SELECT count(*) FROM operations WHERE user_id=? AND state NOT IN ('completed','superseded')", item.ID)) > 0 || integer(d.Value("SELECT count(*) FROM outbox o JOIN operations p ON p.id=o.operation_id WHERE p.user_id=? AND o.state<>'done'", item.ID)) > 0 {
				fail("DELETE_NOT_READY", "仍有节点任务未完成，暂不能删除", 409)
			}
		}
		for _, item := range req.Users {
			c.Public.Revoke(str(d.Value("SELECT token_hash FROM subscriptions WHERE user_id=?", item.ID)))
			// Keep audit, completed operations and revocations.
			// Detach the nullable FK so historical operations never link to a missing user.
			d.Exec("UPDATE operations SET user_id=NULL WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM grants WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM credentials WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM subscriptions WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM user_quota_baselines WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM user_management WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM alerts WHERE dedupe_key=?", "user-quota:"+item.ID)
			d.Exec("DELETE FROM meta WHERE key IN (?,?)", "publication:"+item.ID, "userinfo_sync:"+item.ID)
			d.Exec("DELETE FROM users WHERE id=?", item.ID)
			audit(d, actor, "delete_user", item.ID, "删除已归档用户，保留操作历史与撤销记录")
		}
		out = M{"saved": true, "count": len(req.Users)}
		c.remember(d, actor, key, path, req, out, 200, false)
	})
	return out
}

func userManagement(d *DB, id string) M {
	u := d.One("SELECT u.*,COALESCE(m.version,0) AS metadata_version,m.archived_at,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE u.id=?", id)
	if u == nil {
		fail("NOT_FOUND", "用户不存在", 404)
	}
	return u
}
func (c *Control) EditUser(actor, key, id string, req UserMetadata) M {
	if req.Version == nil || *req.Version < 0 {
		fail("INVALID_REQUEST", "缺少用户资料版本", 422)
	}
	validation := CreateUser{DisplayName: req.DisplayName, Note: req.Note, GroupIDs: []string{"validation"}, ExpiresAt: req.ExpiresAt, QuotaLimitBytes: req.QuotaLimitBytes}
	validation.Validate()
	req.DisplayName = validation.DisplayName
	req.ExpiresAt = validation.ExpiresAt
	req.QuotaLimitBytes = validation.QuotaLimitBytes
	var expVal any
	if req.ExpiresAt != nil {
		expVal = *req.ExpiresAt
	}
	path := "/users/" + id + "/metadata"
	rawTotals := rawManagedUserTotals(c.Settings.TrafficDB)
	var out M
	var status string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		u := userManagement(d, id)
		if integer(u["metadata_version"]) != *req.Version {
			fail("STALE_REVISION", "用户资料已变化，请重新打开编辑", 409)
		}
		status = str(u["status"])
		d.Exec("UPDATE users SET display_name=?,note=? WHERE id=?", req.DisplayName, req.Note, id)
		d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes) VALUES (?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET version=excluded.version,expires_at=excluded.expires_at,quota_limit_bytes=excluded.quota_limit_bytes", id, *req.Version+1, expVal, req.QuotaLimitBytes)
		base := loadUserQuotaBaselines(d, id)[id]
		q := computeUserQuotaView(rawTotals[id], base, req.QuotaLimitBytes)
		if status != "disabled" || q.State == "normal" || q.State == "unconfigured" {
			reconcileUserQuotaAlert(d, id, q)
		}
		out = M{"saved": true, "version": *req.Version + 1}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "edit_user", id, "编辑用户名称、备注与配额有效期")
	})
	if !replayed && status != "" && status != "disabled" {
		c.RefreshSubscription(id)
	}
	return out
}
func (c *Control) ArchiveUsers(actor, key string, req ArchiveUsers) M {
	if len(req.Users) < 1 || len(req.Users) > 50 {
		fail("INVALID_REQUEST", "每次请选择 1 至 50 位用户", 422)
	}
	path := "/users/archive"
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			return
		}
		seen := map[string]bool{}
		for _, item := range req.Users {
			if seen[item.ID] || item.Version < 0 || item.Revision < 0 {
				fail("INVALID_REQUEST", "用户选择重复或版本无效", 422)
			}
			seen[item.ID] = true
			u := userManagement(d, item.ID)
			if integer(u["metadata_version"]) != item.Version || integer(u["revision"]) != item.Revision {
				fail("STALE_REVISION", "用户状态或资料已变化，请刷新后重试", 409)
			}
			if req.Archived {
				if u["status"] != "disabled" || d.Value("SELECT state FROM subscriptions WHERE user_id=?", item.ID) != "revoked" || integer(d.Value("SELECT count(*) FROM credentials WHERE user_id=? AND revoked=0", item.ID)) > 0 {
					fail("ARCHIVE_NOT_READY", "请先禁用用户并完成订阅吊销后归档", 409)
				}
				if integer(d.Value("SELECT count(*) FROM outbox o JOIN operations p ON p.id=o.operation_id WHERE p.user_id=? AND o.state<>'done'", item.ID)) > 0 {
					fail("ARCHIVE_NOT_READY", "仍有节点撤销任务未完成，暂不能归档", 409)
				}
			}
		}
		for _, item := range req.Users {
			var archived any
			if req.Archived {
				archived = now()
			}
			d.Exec("INSERT INTO user_management(user_id,version,archived_at) VALUES (?,?,?) ON CONFLICT(user_id) DO UPDATE SET version=excluded.version,archived_at=excluded.archived_at", item.ID, item.Version+1, archived)
			action := "restore_user"
			if req.Archived {
				action = "archive_user"
			}
			audit(d, actor, action, item.ID, "更新用户归档状态，保留身份、授权历史和流量")
		}
		out = M{"saved": true, "count": len(req.Users)}
		c.remember(d, actor, key, path, req, out, 200, false)
	})
	return out
}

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
		groups := []string{}
		for _, g := range d.Rows("SELECT group_id FROM grants WHERE user_id=?", user) {
			groups = append(groups, str(g["group_id"]))
		}
		nodes := targets(d, groups)
		nodeIDs := make([]string, 0, len(nodes))
		for _, n := range nodes {
			nid := str(n["id"])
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
		for _, n := range nodes {
			for _, ep := range grantableEndpoints(d, n) {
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
	unlock := c.Public.Lock()
	defer unlock()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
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
	return out
}
