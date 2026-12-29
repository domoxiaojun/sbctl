package sbctl

import (
	"fmt"
	"strings"
	"time"
)

type BatchUserMetadataInput struct {
	UserIDs          []string `json:"user_ids"`
	SetExpiresAt     bool     `json:"set_expires_at"`
	ExpiresAt        *string  `json:"expires_at,omitempty"`
	SetQuotaLimit    bool     `json:"set_quota_limit"`
	QuotaLimitBytes  string   `json:"quota_limit_bytes,omitempty"`
	SetQuotaResetDay bool     `json:"set_quota_reset_day"`
	QuotaResetDay    int      `json:"quota_reset_day,omitempty"`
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
	replayed := false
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
					resetCycleVal = userQuotaCycleKey(time.Now(), resetDayVal)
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
			if status != "" && status != "disabled" {
				activeIDs = append(activeIDs, uid)
			}
		}
		summary := req.Reason
		if summary == "" {
			summary = fmt.Sprintf("批量更新 %d 位用户到期时间或流量配额", len(req.UserIDs))
		}
		out = M{"updated": len(req.UserIDs), "user_ids": req.UserIDs}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "batch_edit_users", fmt.Sprintf("batch(%d)", len(req.UserIDs)), summary)
	})
	if !replayed {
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
