package sbctl

import (
	"fmt"
	"time"
)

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
				if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", nid)) > 0 {
					return
				}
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
			sub := d.One("SELECT token_hash,generation,publish_revision FROM subscriptions WHERE user_id=?", user)
			oldToken := str(sub["token_hash"])
			if oldToken == "" {
				return
			}
			if err := Attempt(func() { c.withdrawPublication(d, user, sub, mapping(c.Public.Current()[oldToken])) }); err != nil {
				return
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
