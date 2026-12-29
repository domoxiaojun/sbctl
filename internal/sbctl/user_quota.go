package sbctl

import (
	"fmt"
	"math"
	"math/big"
	"strings"
)

func loadUserQuotaBaselines(d *DB, filterID string) map[string]userQuotaBaseline {
	out := map[string]userQuotaBaseline{}
	for _, r := range d.Rows("SELECT user_id,upload_offset,download_offset,reset_at FROM user_quota_baselines WHERE (?='' OR user_id=?)", filterID, filterID) {
		out[str(r["user_id"])] = userQuotaBaseline{
			UploadOffset:   bytesInt(r["upload_offset"]),
			DownloadOffset: bytesInt(r["download_offset"]),
			ResetAt:        str(r["reset_at"]),
		}
	}
	return out
}

func computeUserQuotaView(raw rawManagedTraffic, base userQuotaBaseline, quotaLimitBytes string) UserQuotaView {
	rawUp := nonNegativeBigInt(raw.Upload)
	rawDown := nonNegativeBigInt(raw.Download)
	up := new(big.Int).Sub(rawUp, nonNegativeBigInt(base.UploadOffset))
	if up.Sign() < 0 {
		up.SetInt64(0)
	}
	down := new(big.Int).Sub(rawDown, nonNegativeBigInt(base.DownloadOffset))
	if down.Sign() < 0 {
		down.SetInt64(0)
	}
	used := new(big.Int).Add(up, down)
	quotaLimitBytes = strings.TrimSpace(quotaLimitBytes)
	if quotaLimitBytes == "" {
		quotaLimitBytes = "0"
	}
	limit := bytesInt(quotaLimitBytes)
	state := "unconfigured"
	percent := 0.0
	if limit.Sign() > 0 {
		scaled := new(big.Int).Mul(used, big.NewInt(10000))
		scaled.Div(scaled, limit)
		if scaled.IsInt64() {
			percent = math.Round(float64(scaled.Int64())) / 100.0
		} else {
			percent = 9999.99
		}
		state = "normal"
		if used.Cmp(limit) >= 0 {
			state = "exceeded"
		} else if new(big.Int).Mul(used, big.NewInt(100)).Cmp(new(big.Int).Mul(limit, big.NewInt(80))) >= 0 {
			state = "warning"
		}
	}
	return UserQuotaView{
		RawUpload:   rawUp,
		RawDownload: rawDown,
		Upload:      up,
		Download:    down,
		Used:        used,
		Limit:       limit,
		UsedPercent: percent,
		State:       state,
	}
}

func formatQuotaBytes(v *big.Int) string {
	if v == nil || v.Sign() <= 0 {
		return "0 B"
	}
	f, _ := new(big.Float).SetInt(v).Float64()
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	idx := 0
	for f >= 1024 && idx < len(units)-1 {
		f /= 1024
		idx++
	}
	if idx == 0 {
		return fmt.Sprintf("%s B", v.String())
	}
	return fmt.Sprintf("%.2f %s", f, units[idx])
}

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

func (c *Control) ResetUserQuota(actor, key, id string, req ResetUserQuota) M {
	req.Validate()
	rawTotals, err := loadManagedUserTotals(c.Settings.TrafficDB)
	path := "/users/" + id + "/quota-reset"
	var out M
	var status string
	replayed := false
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
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "reset_user_quota", id, req.Reason)
	})
	if !replayed && status != "" && status != "disabled" {
		c.RefreshSubscription(id)
	}
	return out
}
