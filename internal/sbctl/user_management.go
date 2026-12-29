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
	QuotaResetDay   *int    `json:"quota_reset_day,omitempty"`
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
			d.Exec("DELETE FROM alerts WHERE dedupe_key=?", "user-quota:"+item.ID)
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
	u := d.One("SELECT u.*,COALESCE(m.version,0) AS metadata_version,m.archived_at,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(m.quota_reset_day,0) AS quota_reset_day,COALESCE(m.quota_reset_cycle,'') AS quota_reset_cycle FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE u.id=?", id)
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
		d.Exec("UPDATE users SET display_name=?,note=? WHERE id=?", req.DisplayName, req.Note, id)
		d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes,quota_reset_day,quota_reset_cycle) VALUES (?,?,?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET version=excluded.version,expires_at=excluded.expires_at,quota_limit_bytes=excluded.quota_limit_bytes,quota_reset_day=excluded.quota_reset_day,quota_reset_cycle=excluded.quota_reset_cycle", id, *req.Version+1, expVal, req.QuotaLimitBytes, nextResetDay, nextResetCycle)
		if totalsErr == nil {
			base := loadUserQuotaBaselines(d, id)[id]
			q := computeUserQuotaView(rawTotals[id], base, req.QuotaLimitBytes)
			if status != "disabled" || q.State == "normal" || q.State == "unconfigured" {
				reconcileUserQuotaAlert(d, id, q)
			}
		} else if req.QuotaLimitBytes == "0" {
			d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "user-quota:"+id)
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
