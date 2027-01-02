package sbctl

import (
	"fmt"
	"math/big"
	"sbctl/internal/user"
	"time"
)

type ResetUserQuota = user.ResetQuota
type rawManagedTraffic = user.RawManagedTraffic
type userQuotaBaseline = user.QuotaBaseline
type UserQuotaView = user.QuotaView

func nonNegativeBigInt(v *big.Int) *big.Int                     { return user.NonNegativeBigInt(v) }
func parseManagedUsersDoc(doc string) map[string]rawManagedTraffic { return user.ParseManagedUsersDoc(doc) }
func mergeManagedUserTotals(into, src map[string]rawManagedTraffic) {
	user.MergeManagedUserTotals(into, src)
}

var managedUserTotalsCache = user.NewManagedUserTotalsCache()

func loadManagedUserTotals(trafficDB string) (map[string]rawManagedTraffic, error) {
	return managedUserTotalsCache.Load(trafficDB, readTrafficDB)
}

func loadUserQuotaBaselines(d *DB, filterID string) map[string]userQuotaBaseline {
	out := map[string]userQuotaBaseline{}
	var rows []M
	if filterID != "" {
		rows = d.Rows("SELECT user_id,upload_offset,download_offset,reset_at FROM user_quota_baselines WHERE user_id=?", filterID)
	} else {
		rows = d.Rows("SELECT user_id,upload_offset,download_offset,reset_at FROM user_quota_baselines")
	}
	for _, r := range rows {
		out[str(r["user_id"])] = userQuotaBaseline{
			UploadOffset:   bytesInt(r["upload_offset"]),
			DownloadOffset: bytesInt(r["download_offset"]),
			ResetAt:        str(r["reset_at"]),
		}
	}
	return out
}

func computeUserQuotaView(raw rawManagedTraffic, base userQuotaBaseline, quotaLimitBytes string) UserQuotaView {
	return user.ComputeQuotaView(raw, base, quotaLimitBytes)
}

func formatQuotaBytes(v *big.Int) string { return user.FormatQuotaBytes(v) }

func reconcileUserQuotaAlert(d *DB, userID string, q UserQuotaView) {
	dedupeKey := "user-quota:" + userID
	switch q.State {
	case "exceeded":
		alert(d, dedupeKey, "用户流量配额已耗尽", fmt.Sprintf("用户已用流量 %s（%.2f%%），已达配额上限 %s，系统已禁用并吊销订阅", formatQuotaBytes(q.Used), q.UsedPercent, formatQuotaBytes(q.Limit)), "high", nil)
	case "warning":
		alert(d, dedupeKey, "用户流量配额接近上限", fmt.Sprintf("用户已用流量 %s（%.2f%%），已达 80%% 预警阈值（配额 %s）", formatQuotaBytes(q.Used), q.UsedPercent, formatQuotaBytes(q.Limit)), "medium", nil)
	default:
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", dedupeKey)
	}
}

func parseSubscriptionUserinfo(raw string) (up, down, total, expire string) {
	return user.ParseSubscriptionUserinfo(raw)
}

func buildSubscriptionUserinfo(q UserQuotaView, mgmt M) string {
	return user.BuildSubscriptionUserinfo(q, mgmt)
}

func shouldSyncUserinfoWithLast(lastSync, liveUserinfo, nextUserinfo string) bool {
	return user.ShouldSyncUserinfoWithLast(lastSync, liveUserinfo, nextUserinfo)
}

func shouldSyncUserinfo(d *DB, userID, liveUserinfo, nextUserinfo string) bool {
	if liveUserinfo == nextUserinfo {
		return false
	}
	if liveUserinfo == "" {
		return true
	}
	return shouldSyncUserinfoWithLast(str(d.Value("SELECT value FROM meta WHERE key=?", "userinfo_sync:"+userID)), liveUserinfo, nextUserinfo)
}

func (c *Control) ResetUserQuota(actor, key, id string, req ResetUserQuota) M {
	req.Validate()
	rawTotals, err := loadManagedUserTotals(c.Settings.TrafficDB)
	path := "/users/" + id + "/quota-reset"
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
			if err != nil {
				fail("TRAFFIC_UNAVAILABLE", "流量统计库暂不可用，无法安全重置用户配额，请稍后重试", 503)
			}
			u := userManagement(d, id)
			if integer(u["metadata_version"]) != *req.Version {
				fail("STALE_REVISION", "用户资料已变化，请重新打开操作", 409)
			}
			status = str(u["status"])
			raw := rawTotals[id]
			rawUp := nonNegativeBigInt(raw.Upload)
			rawDown := nonNegativeBigInt(raw.Download)
			d.Exec("INSERT INTO user_quota_baselines(user_id,upload_offset,download_offset,reset_at) VALUES (?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET upload_offset=excluded.upload_offset,download_offset=excluded.download_offset,reset_at=excluded.reset_at", id, rawUp.String(), rawDown.String(), now())
			nextVer := *req.Version + 1
			quota := str(u["quota_limit_bytes"])
			if quota == "" {
				quota = "0"
			}
			d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes) VALUES (?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET version=excluded.version", id, nextVer, u["expires_at"], quota)
			d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "user-quota:"+id)
			out = M{"saved": true, "version": nextVer, "quota_used_bytes": "0"}
			if req.AutoReenable && status == "disabled" {
				if opID, ok := c.tryAutoReenableUserTx(d, actor, id, "重置已用流量后自动重新启用", rawTotals, err); ok {
					reenabled = true
					out["reenabled"] = true
					out["operation_id"] = opID
				} else {
					out["reenabled"] = false
				}
			}
			c.remember(d, actor, key, path, req, out, 200, false)
			audit(d, actor, "reset_user_quota", id, req.Reason)
		})
	}
	if req.AutoReenable {
		func() {
			unlock := c.Public.Lock()
			defer unlock()
			runTx()
		}()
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

func userQuotaTimezone() *time.Location {
	loc, err := time.LoadLocation("Asia/Singapore")
	if err != nil {
		return time.FixedZone("UTC+8", 8*3600)
	}
	return loc
}

// userQuotaCycleKey returns the YYYY-MM billing cycle key for a user's monthly
// reset day (1-31) in UTC+8. Months shorter than resetDay clamp to month end.
func userQuotaCycleKey(nowTime time.Time, resetDay int) string {
	if resetDay < 1 || resetDay > 31 {
		return ""
	}
	loc := userQuotaTimezone()
	local := nowTime.In(loc)
	daysInMonth := time.Date(local.Year(), local.Month()+1, 0, 0, 0, 0, 0, loc).Day()
	clamped := min(resetDay, daysInMonth)
	if local.Day() >= clamped {
		return fmt.Sprintf("%04d-%02d", local.Year(), int(local.Month()))
	}
	prev := time.Date(local.Year(), local.Month()-1, 1, 0, 0, 0, 0, loc)
	return fmt.Sprintf("%04d-%02d", prev.Year(), int(prev.Month()))
}

func (c *Control) reconcileMonthlyUserQuotas(nowTime time.Time, rawTotals map[string]rawManagedTraffic) {
	if rawTotals == nil {
		return
	}
	type resetCandidate struct {
		uid          string
		resetDay     int
		storedCycle  string
		currentCycle string
	}
	var initCycles []resetCandidate
	var dueResets []resetCandidate
	var retryAutoEnable []struct {
		uid      string
		cycle    string
		resetDay int
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rows := d.Rows("SELECT u.id,u.status,m.expires_at,m.quota_reset_day,COALESCE(m.quota_reset_cycle,'') AS quota_reset_cycle FROM users u JOIN user_management m ON m.user_id=u.id WHERE m.quota_reset_day>0 AND m.archived_at IS NULL")
		for _, r := range rows {
			uid := str(r["id"])
			day := int(integer(r["quota_reset_day"]))
			stored := str(r["quota_reset_cycle"])
			current := userQuotaCycleKey(nowTime, day)
			if current == "" {
				continue
			}
			if stored == "" {
				initCycles = append(initCycles, resetCandidate{uid: uid, resetDay: day, storedCycle: stored, currentCycle: current})
			} else if current > stored {
				dueResets = append(dueResets, resetCandidate{uid: uid, resetDay: day, storedCycle: stored, currentCycle: current})
			} else if stored == current && str(r["status"]) == "disabled" {
				expired := false
				if expRaw := str(r["expires_at"]); expRaw != "" {
					if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil && !nowTime.UTC().Before(exp) {
						expired = true
					}
				}
				if !expired {
					lastRow := d.One("SELECT id,action FROM audit WHERE target_id=? AND action IN ('disable_user','expire_user','quota_exceeded_user','enable_user','auto_enable_quota_user') ORDER BY id DESC LIMIT 1", uid)
					if lastRow != nil && str(lastRow["action"]) == "quota_exceeded_user" &&
						d.One("SELECT 1 FROM audit WHERE target_id=? AND action='auto_reset_user_quota' AND id>? LIMIT 1", uid, integer(lastRow["id"])) != nil {
						retryAutoEnable = append(retryAutoEnable, struct {
							uid      string
							cycle    string
							resetDay int
						}{uid: uid, cycle: current, resetDay: day})
					}
				}
			}
		}
	})
	if len(initCycles) > 0 {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			for _, item := range initCycles {
				d.Exec("UPDATE user_management SET quota_reset_cycle=? WHERE user_id=? AND COALESCE(quota_reset_cycle,'')='' AND quota_reset_day=?", item.currentCycle, item.uid, item.resetDay)
			}
		})
	}
	if len(dueResets) == 0 && len(retryAutoEnable) == 0 {
		return
	}
	var toRefresh []string
	toAutoEnable := append([]struct {
		uid      string
		cycle    string
		resetDay int
	}{}, retryAutoEnable...)
	if len(dueResets) > 0 {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			for _, item := range dueResets {
				row := d.One("SELECT u.status,m.version,m.archived_at,m.expires_at,COALESCE(m.quota_reset_day,0) AS quota_reset_day,COALESCE(m.quota_reset_cycle,'') AS quota_reset_cycle FROM users u JOIN user_management m ON m.user_id=u.id WHERE u.id=?", item.uid)
				if row == nil || row["archived_at"] != nil {
					continue
				}
				day := int(integer(row["quota_reset_day"]))
				stored := str(row["quota_reset_cycle"])
				current := userQuotaCycleKey(nowTime, day)
				if day < 1 || current == "" || stored == "" || !(current > stored) {
					continue
				}
				raw := rawTotals[item.uid]
				rawUp := nonNegativeBigInt(raw.Upload)
				rawDown := nonNegativeBigInt(raw.Download)
				d.Exec("INSERT INTO user_quota_baselines(user_id,upload_offset,download_offset,reset_at) VALUES (?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET upload_offset=excluded.upload_offset,download_offset=excluded.download_offset,reset_at=excluded.reset_at", item.uid, rawUp.String(), rawDown.String(), now())
				d.Exec("UPDATE user_management SET version=version+1,quota_reset_cycle=? WHERE user_id=?", current, item.uid)
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "user-quota:"+item.uid)
				audit(d, "system", "auto_reset_user_quota", item.uid, fmt.Sprintf("到达每月 %d 日配额重置周期（%s），系统已自动清零已用流量", day, current))
				status := str(row["status"])
				if status != "" && status != "disabled" {
					toRefresh = append(toRefresh, item.uid)
					continue
				}
				if status == "disabled" {
					expired := false
					if expRaw := str(row["expires_at"]); expRaw != "" {
						if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil && !nowTime.UTC().Before(exp) {
							expired = true
						}
					}
					if !expired {
						lastAction := str(d.Value("SELECT action FROM audit WHERE target_id=? AND action IN ('disable_user','expire_user','quota_exceeded_user','enable_user','auto_enable_quota_user') ORDER BY id DESC LIMIT 1", item.uid))
						if lastAction == "quota_exceeded_user" {
							toAutoEnable = append(toAutoEnable, struct {
								uid      string
								cycle    string
								resetDay int
							}{uid: item.uid, cycle: current, resetDay: day})
						}
					}
				}
			}
		})
	}
	if len(toRefresh) > 0 {
		c.refreshAffectedUsers(toRefresh)
	}
	for _, item := range toAutoEnable {
		c.autoReenableQuotaUser(item.uid, item.cycle, item.resetDay, nowTime)
	}
}

func (c *Control) autoReenableQuotaUser(user, cycle string, resetDay int, nowTime time.Time) {
	enabled := false
	err := Attempt(func() {
		unlock := c.Public.Lock()
		defer unlock()
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			u := d.One("SELECT * FROM users WHERE id=?", user)
			if u == nil || str(u["status"]) != "disabled" {
				return
			}
			mgmt := userManagement(d, user)
			if mgmt["archived_at"] != nil {
				return
			}
			if expRaw := str(mgmt["expires_at"]); expRaw != "" {
				if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil && !nowTime.UTC().Before(exp) {
					return
				}
			}
			lastAction := str(d.Value("SELECT action FROM audit WHERE target_id=? AND action IN ('disable_user','expire_user','quota_exceeded_user','enable_user','auto_enable_quota_user') ORDER BY id DESC LIMIT 1", user))
			if lastAction != "quota_exceeded_user" {
				return
			}
			if integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'")) >= int64(c.Settings.MaxUsers) {
				return
			}
			var nodeRows map[string]M
			var wantedByNode map[string]map[string]Endpoint
			var orderedNodeIDs []string
			if err := Attempt(func() { nodeRows, wantedByNode, orderedNodeIDs = resolveUserSavedTargets(d, user, false) }); err != nil || len(orderedNodeIDs) == 0 {
				return
			}
			for _, nid := range orderedNodeIDs {
				if hasMutatingNodeJob(d, nid) {
					return
				}
			}
			sub := d.One("SELECT token_hash,generation,publish_revision FROM subscriptions WHERE user_id=?", user)
			oldToken := str(sub["token_hash"])
			if oldToken == "" {
				return
			}
			// Withdraw old public entry BEFORE mutating credentials so any failure aborts cleanly without partial commits.
			if err := Attempt(func() { c.withdrawPublication(d, user, sub, mapping(c.Public.Current()[oldToken])) }); err != nil {
				return
			}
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
			t := token(48)
			d.Exec("UPDATE subscriptions SET token_hash=?,token_ciphertext=?,generation=generation+1,state='pending' WHERE user_id=?", hash([]byte(t)), c.Vault.Encrypt(t), user)
			d.Exec("UPDATE users SET status='provisioning',revision=revision+1 WHERE id=?", user)
			d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+user)
			operation(d, "enable_user", user, str(u["display_name"]), nodeIDs, 10)
			audit(d, "system", "auto_enable_quota_user", user, fmt.Sprintf("每月 %d 日配额自动重置（%s）后系统自动恢复启用", resetDay, cycle))
			enabled = true
		})
	})
	if err != nil {
		logInternalError("auto_reenable_quota_user", err, "user_id", user)
		return
	}
	if enabled {
		c.hub().invalidatePublish(user)
		c.hub().NotifyWork()
	}
}
