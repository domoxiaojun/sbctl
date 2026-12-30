package sbctl

import (
	"fmt"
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
	QuotaResetDay   *int    `json:"quota_reset_day,omitempty"`
	MaxOnlineIPs    *int    `json:"max_online_ips,omitempty"`
	IPLimitAction   string  `json:"ip_limit_action,omitempty"`
	AutoReenable    bool    `json:"auto_reenable,omitempty"`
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
		batch := c.Public.NewIndexBatch()
		for _, item := range req.Users {
			if th := str(d.Value("SELECT token_hash FROM subscriptions WHERE user_id=?", item.ID)); th != "" {
				batch.StageRevoke(th)
			}
			// Keep audit, completed operations and revocations.
			// Detach the nullable FK so historical operations never link to a missing user.
			d.Exec("UPDATE operations SET user_id=NULL WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM grants WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM user_inbound_grants WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM credentials WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM subscriptions WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM user_quota_baselines WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM user_management WHERE user_id=?", item.ID)
			d.Exec("DELETE FROM alerts WHERE dedupe_key IN (?,?)", "user-quota:"+item.ID, "user-expiry:"+item.ID)
			d.Exec("DELETE FROM meta WHERE key IN (?,?)", "publication:"+item.ID, "userinfo_sync:"+item.ID)
			d.Exec("DELETE FROM users WHERE id=?", item.ID)
			audit(d, actor, "delete_user", item.ID, "删除已归档用户，保留操作历史与撤销记录")
		}
		out = M{"saved": true, "count": len(req.Users)}
		c.remember(d, actor, key, path, req, out, 200, false)
		batch.Commit()
	})
	for _, item := range req.Users {
		c.hub().invalidatePublish(item.ID)
	}
	return out
}

func userManagement(d *DB, id string) M {
	u := d.One("SELECT u.*,COALESCE(m.version,0) AS metadata_version,m.archived_at,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(m.quota_reset_day,0) AS quota_reset_day,COALESCE(m.quota_reset_cycle,'') AS quota_reset_cycle,COALESCE(m.max_online_ips,0) AS max_online_ips,COALESCE(NULLIF(m.ip_limit_action,''),'alert') AS ip_limit_action FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE u.id=?", id)
	if u == nil {
		fail("NOT_FOUND", "用户不存在", 404)
	}
	return u
}
func (c *Control) EditUser(actor, key, id string, req UserMetadata) M {
	if req.Version == nil || *req.Version < 0 {
		fail("INVALID_REQUEST", "缺少用户资料版本", 422)
	}
	resetDayArg := 0
	if req.QuotaResetDay != nil {
		resetDayArg = *req.QuotaResetDay
	}
	validation := CreateUser{DisplayName: req.DisplayName, Note: req.Note, GroupIDs: []string{"validation"}, ExpiresAt: req.ExpiresAt, QuotaLimitBytes: req.QuotaLimitBytes, QuotaResetDay: resetDayArg}
	validation.Validate()
	req.DisplayName = validation.DisplayName
	req.ExpiresAt = validation.ExpiresAt
	req.QuotaLimitBytes = validation.QuotaLimitBytes
	var expVal any
	if req.ExpiresAt != nil {
		expVal = *req.ExpiresAt
	}
	path := "/users/" + id + "/metadata"
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	var out M
	var status string
	reenabled := false
	replayed := false
	runTx := func() {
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
			nextResetDay := int(integer(u["quota_reset_day"]))
			nextResetCycle := str(u["quota_reset_cycle"])
			if req.QuotaResetDay != nil {
				nextResetDay = *req.QuotaResetDay
				if nextResetDay == 0 {
					nextResetCycle = ""
				} else if nextResetDay != int(integer(u["quota_reset_day"])) || nextResetCycle == "" {
					nextResetCycle = userQuotaCycleKey(time.Now(), nextResetDay)
				}
			}
			nextMaxIPs := int(integer(u["max_online_ips"]))
			if req.MaxOnlineIPs != nil {
				if *req.MaxOnlineIPs < 0 || *req.MaxOnlineIPs > 1000 {
					fail("INVALID_REQUEST", "并发在线 IP 上限须在 0 到 1000 之间", 422)
				}
				nextMaxIPs = *req.MaxOnlineIPs
			}
			nextIPAction := str(u["ip_limit_action"])
			if strings.TrimSpace(req.IPLimitAction) != "" {
				nextIPAction = normalizeIPLimitAction(req.IPLimitAction)
			} else if nextIPAction == "" {
				nextIPAction = "alert"
			}
			d.Exec("UPDATE users SET display_name=?,note=? WHERE id=?", req.DisplayName, req.Note, id)
			d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes,quota_reset_day,quota_reset_cycle,max_online_ips,ip_limit_action) VALUES (?,?,?,?,?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET version=excluded.version,expires_at=excluded.expires_at,quota_limit_bytes=excluded.quota_limit_bytes,quota_reset_day=excluded.quota_reset_day,quota_reset_cycle=excluded.quota_reset_cycle,max_online_ips=excluded.max_online_ips,ip_limit_action=excluded.ip_limit_action", id, *req.Version+1, expVal, req.QuotaLimitBytes, nextResetDay, nextResetCycle, nextMaxIPs, nextIPAction)
			if totalsErr == nil {
				base := loadUserQuotaBaselines(d, id)[id]
				q := computeUserQuotaView(rawTotals[id], base, req.QuotaLimitBytes)
				if status != "disabled" || q.State == "normal" || q.State == "unconfigured" {
					reconcileUserQuotaAlert(d, id, q)
				}
			} else if req.QuotaLimitBytes == "0" {
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "user-quota:"+id)
			}
			expStr := ""
			if req.ExpiresAt != nil {
				expStr = *req.ExpiresAt
			}
			reconcileUserExpiryAlert(d, id, req.DisplayName, status, expStr, time.Now())
			out = M{"saved": true, "version": *req.Version + 1}
			if req.AutoReenable && status == "disabled" {
				if opID, ok := c.tryAutoReenableUserTx(d, actor, id, "更新有效期或配额后自动重新启用", rawTotals, totalsErr); ok {
					reenabled = true
					out["reenabled"] = true
					out["operation_id"] = opID
				} else {
					out["reenabled"] = false
				}
			}
			c.remember(d, actor, key, path, req, out, 200, false)
			audit(d, actor, "edit_user", id, "编辑用户名称、备注与配额有效期")
		})
	}
	if req.AutoReenable {
		unlock := c.Public.Lock()
		runTx()
		unlock()
	} else {
		runTx()
	}
	if !replayed {
		if reenabled {
			c.hub().invalidatePublish(id)
			c.hub().NotifyWork()
		} else if status != "" && status != "disabled" {
			c.RefreshSubscription(id)
		}
	}
	return out
}

type BatchUserMetadataInput struct {
	UserIDs          []string `json:"user_ids"`
	SetExpiresAt     bool     `json:"set_expires_at"`
	ExpiresAt        *string  `json:"expires_at,omitempty"`
	SetQuotaLimit    bool     `json:"set_quota_limit"`
	QuotaLimitBytes  string   `json:"quota_limit_bytes,omitempty"`
	SetQuotaResetDay bool     `json:"set_quota_reset_day"`
	QuotaResetDay    int      `json:"quota_reset_day,omitempty"`
	AutoReenable     bool     `json:"auto_reenable,omitempty"`
	Reason           string   `json:"reason"`
}

func (b *BatchUserMetadataInput) Validate() {
	b.Reason = strings.TrimSpace(b.Reason)
	if len(b.Reason) > 256 {
		fail("INVALID_REQUEST", "批量调整原因不能超过 256 个字符", 422)
	}
	if !b.SetExpiresAt && !b.SetQuotaLimit && !b.SetQuotaResetDay {
		fail("INVALID_REQUEST", "请至少选择批量修改到期时间、流量配额或重置日之一", 422)
	}
	if len(b.UserIDs) < 1 || len(b.UserIDs) > 100 {
		fail("INVALID_REQUEST", "每次批量修改请选择 1 至 100 位用户", 422)
	}
	for i := range b.UserIDs {
		b.UserIDs[i] = strings.TrimSpace(b.UserIDs[i])
		validIdentity(b.UserIDs[i])
	}
	b.UserIDs = unique(b.UserIDs)
	if b.SetExpiresAt {
		expNorm, _ := validateUserMetaFields(b.ExpiresAt, "")
		b.ExpiresAt = expNorm
	}
	if b.SetQuotaLimit {
		_, qNorm := validateUserMetaFields(nil, b.QuotaLimitBytes)
		b.QuotaLimitBytes = qNorm
	}
	if b.SetQuotaResetDay && (b.QuotaResetDay < 0 || b.QuotaResetDay > 31) {
		fail("INVALID_REQUEST", "每月自动重置日须在 0 至 31 之间（0 表示关闭）", 422)
	}
}

func (c *Control) BatchEditUsers(actor, key string, req BatchUserMetadataInput) M {
	req.Validate()
	path := "/users/batch-metadata"
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	var out M
	var activeIDs []string
	var reenabledIDs []string
	var reenabledOpIDs []string
	replayed := false
	runTx := func() {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if out = c.replay(d, actor, key, path, req); out != nil {
				replayed = true
				return
			}
			usersByID := make(map[string]M, len(req.UserIDs))
			for _, uid := range req.UserIDs {
				u := userManagement(d, uid)
				usersByID[uid] = u
			}
			nowTime := time.Now()
			for _, uid := range req.UserIDs {
				u := usersByID[uid]
				expVal := u["expires_at"]
				if req.SetExpiresAt {
					if req.ExpiresAt != nil {
						expVal = *req.ExpiresAt
					} else {
						expVal = nil
					}
				}
				quotaVal := str(u["quota_limit_bytes"])
				if quotaVal == "" {
					quotaVal = "0"
				}
				if req.SetQuotaLimit {
					quotaVal = req.QuotaLimitBytes
				}
				resetDayVal := int(integer(u["quota_reset_day"]))
				resetCycleVal := str(u["quota_reset_cycle"])
				if req.SetQuotaResetDay {
					resetDayVal = req.QuotaResetDay
					if resetDayVal == 0 {
						resetCycleVal = ""
					} else if resetDayVal != int(integer(u["quota_reset_day"])) || resetCycleVal == "" {
						resetCycleVal = userQuotaCycleKey(nowTime, resetDayVal)
					}
				}
				nextVer := integer(u["metadata_version"]) + 1
				d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes,quota_reset_day,quota_reset_cycle) VALUES (?,?,?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET version=excluded.version,expires_at=excluded.expires_at,quota_limit_bytes=excluded.quota_limit_bytes,quota_reset_day=excluded.quota_reset_day,quota_reset_cycle=excluded.quota_reset_cycle",
					uid, nextVer, expVal, quotaVal, resetDayVal, resetCycleVal)
				status := str(u["status"])
				if req.SetQuotaLimit {
					if totalsErr == nil {
						base := loadUserQuotaBaselines(d, uid)[uid]
						q := computeUserQuotaView(rawTotals[uid], base, quotaVal)
						if status != "disabled" || q.State == "normal" || q.State == "unconfigured" {
							reconcileUserQuotaAlert(d, uid, q)
						}
					} else if quotaVal == "0" {
						d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "user-quota:"+uid)
					}
				}
				if req.SetExpiresAt {
					reconcileUserExpiryAlert(d, uid, str(u["display_name"]), status, str(expVal), nowTime)
				}
				if req.AutoReenable && status == "disabled" {
					if opID, ok := c.tryAutoReenableUserTx(d, actor, uid, "批量续期或扩容后自动重新启用", rawTotals, totalsErr); ok {
						reenabledIDs = append(reenabledIDs, uid)
						reenabledOpIDs = append(reenabledOpIDs, opID)
						continue
					}
				}
				if status != "" && status != "disabled" {
					activeIDs = append(activeIDs, uid)
				}
			}
			summary := req.Reason
			if summary == "" {
				summary = fmt.Sprintf("批量更新 %d 位用户到期时间或流量配额", len(req.UserIDs))
			}
			out = M{"updated": len(req.UserIDs), "user_ids": req.UserIDs}
			if req.AutoReenable {
				out["reenabled_count"] = len(reenabledOpIDs)
				if reenabledOpIDs == nil {
					reenabledOpIDs = []string{}
				}
				out["reenabled_operation_ids"] = reenabledOpIDs
			}
			c.remember(d, actor, key, path, req, out, 200, false)
			audit(d, actor, "batch_edit_users", fmt.Sprintf("batch(%d)", len(req.UserIDs)), summary)
		})
	}
	if req.AutoReenable {
		unlock := c.Public.Lock()
		runTx()
		unlock()
	} else {
		runTx()
	}
	if !replayed {
		for _, uid := range reenabledIDs {
			c.hub().invalidatePublish(uid)
		}
		if len(reenabledIDs) > 0 {
			c.hub().NotifyWork()
		}
		c.refreshAffectedUsers(activeIDs)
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

type BatchUserItem struct {
	DisplayName string `json:"display_name"`
	Note        string `json:"note"`
}

type BatchCreateUsersInput struct {
	Users           []BatchUserItem `json:"users"`
	GroupIDs        []string        `json:"group_ids,omitempty"`
	Endpoints       []EndpointGrant `json:"endpoints,omitempty"`
	ExpiresAt       *string         `json:"expires_at,omitempty"`
	QuotaLimitBytes string          `json:"quota_limit_bytes,omitempty"`
	QuotaResetDay   int             `json:"quota_reset_day,omitempty"`
}

func (b *BatchCreateUsersInput) Validate() {
	if len(b.Users) < 1 || len(b.Users) > 50 {
		fail("INVALID_REQUEST", "每次批量创建请填写 1 至 50 位用户", 422)
	}
	base := CreateUser{DisplayName: "validate", GroupIDs: b.GroupIDs, Endpoints: b.Endpoints, ExpiresAt: b.ExpiresAt, QuotaLimitBytes: b.QuotaLimitBytes, QuotaResetDay: b.QuotaResetDay}
	base.Validate()
	b.GroupIDs = base.GroupIDs
	b.Endpoints = base.Endpoints
	b.ExpiresAt = base.ExpiresAt
	b.QuotaLimitBytes = base.QuotaLimitBytes
	b.QuotaResetDay = base.QuotaResetDay
	for i := range b.Users {
		item := CreateUser{DisplayName: b.Users[i].DisplayName, Note: b.Users[i].Note, GroupIDs: b.GroupIDs, Endpoints: b.Endpoints}
		item.Validate()
		b.Users[i].DisplayName = item.DisplayName
		b.Users[i].Note = item.Note
	}
}

func (c *Control) BatchCreateUsers(actor, key string, req BatchCreateUsersInput) M {
	req.Validate()
	path := "/users/batch"
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, req); result != nil {
			return
		}
		activeCount := integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'"))
		if activeCount+int64(len(req.Users)) > int64(c.Settings.MaxUsers) {
			fail("USER_LIMIT", "批量新增后将超过当前用户容量上限", 409)
		}
		nodeRows, wantedByNode, orderedNodeIDs := resolveSelectionTargets(d, req.GroupIDs, req.Endpoints, true)
		uniqueNodes := make([]string, 0, len(orderedNodeIDs))
		nodes := make([]M, 0, len(orderedNodeIDs))
		nodeEndpoints := make([][]Endpoint, 0, len(orderedNodeIDs))
		for _, nid := range orderedNodeIDs {
			eps := sortedEndpointSlice(wantedByNode[nid])
			if len(eps) == 0 {
				continue
			}
			if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", nid)) > 0 {
				fail("NODE_BUSY", "所选节点正在更新管理配置，请稍后添加用户", 409)
			}
			uniqueNodes = append(uniqueNodes, nid)
			nodes = append(nodes, nodeRows[nid])
			nodeEndpoints = append(nodeEndpoints, eps)
		}
		if len(nodes) == 0 {
			fail("GRANT_EMPTY", "所选节点或分组没有通过当前配置验证的授权入口")
		}
		createdIDs := make([]string, 0, len(req.Users))
		createdAt := now()
		for _, item := range req.Users {
			uid := identifier("usr")
			createdIDs = append(createdIDs, uid)
			d.Exec("INSERT INTO users VALUES (?,?,?,?,?,?)", uid, item.DisplayName, item.Note, "provisioning", 1, createdAt)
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
			for i, n := range nodes {
				for _, ep := range nodeEndpoints[i] {
					c.credential(d, uid, n, ep, nil)
				}
			}
			t := token(48)
			d.Exec("INSERT INTO subscriptions VALUES (?,?,?,?,?,0)", uid, hash([]byte(t)), c.Vault.Encrypt(t), 1, "pending")
		}
		opID := identifier("op")
		subject := fmt.Sprintf("批量创建 %d 位用户", len(createdIDs))
		d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES (?,'batch_create_users',NULL,?,'queued',10,?)", opID, subject, createdAt)
		putMeta(d, "batch-users:"+opID, string(canonical(createdIDs)))
		for _, nid := range unique(uniqueNodes) {
			d.Exec("INSERT INTO operation_targets VALUES (?,?,?,?,NULL)", opID, nid, "queued", "等待执行")
			d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,?,?,?)", identifier("task"), opID, nid, 10, "queued", timestamp())
		}
		result = M{"operation_id": opID, "user_ids": createdIDs, "count": len(createdIDs)}
		c.remember(d, actor, key, path, req, result, 202, false)
		audit(d, actor, "batch_create_users", opID, fmt.Sprintf("批量创建 %d 位用户并提交 %d 台节点聚合下发", len(createdIDs), len(unique(uniqueNodes))))
	})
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
