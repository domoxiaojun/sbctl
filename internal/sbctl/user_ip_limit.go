package sbctl

import (
	"fmt"
	"html"
	"sort"
	"strings"
	"time"
)

func isSnapshotFresh(sampledAt string, staleSeconds int) bool {
	if strings.TrimSpace(sampledAt) == "" {
		return false
	}
	if staleSeconds <= 0 {
		staleSeconds = 90
	}
	ok := false
	_ = Attempt(func() {
		ok = time.Since(stamp(sampledAt)) <= time.Duration(staleSeconds)*time.Second
	})
	return ok
}

func normalizeIPLimitAction(action string) string {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "", "alert":
		return "alert"
	case "disable":
		return "disable"
	default:
		fail("INVALID_REQUEST", "超限动作仅支持 alert 或 disable", 422)
		return "alert"
	}
}

// ActiveUserOnlineIPs aggregates deduplicated live source IPs per user_id across
// live in-memory AgentHub telemetry and fresh open connections in traffic.db.
func ActiveUserOnlineIPs(s Settings) map[string][]string {
	return ActiveUserOnlineIPsFor(s, "")
}

// ActiveUserOnlineIPsFor scopes the active connection lookup to a single user when
// filterUserID is non-empty, using the partial index on (user_id, observed_at) WHERE closed_at='' AND user_id<>''.
func ActiveUserOnlineIPsFor(s Settings, filterUserID string) map[string][]string {
	out := map[string][]string{}
	perUser := map[string]map[string]struct{}{}
	addIP := func(uid, srcIP string) {
		uid = strings.TrimSpace(uid)
		if !strings.HasPrefix(uid, "usr_") {
			return
		}
		if filterUserID != "" && uid != filterUserID {
			return
		}
		srcIP = strings.TrimSpace(srcIP)
		if srcIP == "" {
			return
		}
		set := perUser[uid]
		if set == nil {
			set = map[string]struct{}{}
			perUser[uid] = set
		}
		set[srcIP] = struct{}{}
	}
	if hub := hubFor(s.ControlDB); hub != nil {
		cutoff := time.Now().UTC().Add(-liveFreshnessWindow)
		hub.mu.RLock()
		for _, st := range hub.liveNodes {
			if st == nil || st.SampledAt.Before(cutoff) || st.ReceivedAt.Before(cutoff) {
				continue
			}
			for _, it := range st.ActiveItems {
				addIP(it.User, observedSourceIP(it.Source))
			}
		}
		hub.mu.RUnlock()
	}
	if exists(s.TrafficDB) {
		staleSec := s.StaleSeconds
		if staleSec <= 0 {
			staleSec = 90
		}
		obsCutoff := connectionTime(time.Now().UTC().Add(-time.Duration(staleSec) * time.Second))
		_ = Attempt(func() {
			transaction(s.TrafficDB, false, func(d *DB) {
				var rows []M
				if filterUserID != "" {
					rows = d.Rows("SELECT user_id,source_ip,source,observed_at FROM connections WHERE closed_at='' AND user_id<>'' AND user_id=? AND observed_at>=?", filterUserID, obsCutoff)
				} else {
					rows = d.Rows("SELECT user_id,source_ip,source,observed_at FROM connections WHERE closed_at='' AND user_id<>'' AND observed_at>=?", obsCutoff)
				}
				for _, r := range rows {
					if !isSnapshotFresh(str(r["observed_at"]), s.StaleSeconds) {
						continue
					}
					srcIP := strings.TrimSpace(str(r["source_ip"]))
					if srcIP == "" {
						srcIP = observedSourceIP(str(r["source"]))
					}
					addIP(str(r["user_id"]), srcIP)
				}
			})
		})
	}
	for uid, set := range perUser {
		ips := make([]string, 0, len(set))
		for ip := range set {
			ips = append(ips, ip)
		}
		sort.Strings(ips)
		out[uid] = ips
	}
	return out
}

// reconcileUserOnlineIPLimits evaluates configured max_online_ips limits against
// real-time active connections across the fleet, emitting alerts and optionally
// disabling accounts that exceed their concurrent IP threshold.
func reconcileUserOnlineIPLimits(c *Control) {
	if c == nil {
		return
	}
	onlineMap := ActiveUserOnlineIPs(c.Settings)
	type breach struct {
		uid      string
		name     string
		revision int64
		limit    int
		action   string
		ips      []string
	}
	var breaches []breach
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		rows := d.Rows(`SELECT u.id,u.display_name,u.status,u.revision,COALESCE(m.max_online_ips,0) AS max_online_ips,COALESCE(NULLIF(m.ip_limit_action,''),'alert') AS ip_limit_action
			FROM users u JOIN user_management m ON m.user_id=u.id WHERE m.archived_at IS NULL`)
		for _, r := range rows {
			uid := str(r["id"])
			limit := int(integer(r["max_online_ips"]))
			key := "user-ip-limit:" + uid
			if limit <= 0 || str(r["status"]) != "active" {
				resolveAlert(d, key)
				continue
			}
			ips := onlineMap[uid]
			if len(ips) <= limit {
				resolveAlert(d, key)
				continue
			}
			name := str(r["display_name"])
			if name == "" {
				name = uid
			}
			act := normalizeIPLimitAction(str(r["ip_limit_action"]))
			desc := fmt.Sprintf("用户 %s 当前同时在线 %d 个不同来源 IP（上限 %d）：%s", name, len(ips), limit, strings.Join(ips, ", "))
			severity := "medium"
			if act == "disable" {
				severity = "high"
			}
			alert(d, key, fmt.Sprintf("用户 %s 并发在线 IP 超限", name), desc, severity, nil)
			breaches = append(breaches, breach{uid: uid, name: name, revision: integer(r["revision"]), limit: limit, action: act, ips: ips})
		}
	})
	for _, b := range breaches {
		if b.action == "disable" {
			rev := b.revision
			disableErr := Attempt(func() {
				c.DisableUser("system-ip-limit", fmt.Sprintf("ip-limit-%s-r%d-%s", b.uid, rev, now()[:13]), b.uid, DisableUser{
					Revision: &rev,
					Reason:   fmt.Sprintf("并发在线 IP 达到 %d（上限 %d），自动停用", len(b.ips), b.limit),
				})
			})
			if disableErr == nil {
				plain := fmt.Sprintf("用户 %s 并发在线 IP 达到 %d（上限 %d），已自动停用并吊销订阅", b.name, len(b.ips), b.limit)
				htmlMsg := fmt.Sprintf("• 用户：<b>%s</b>\n• 在线 IP：%d / 上限 %d (<code>%s</code>)\n• 处置：已自动停用并吊销", html.EscapeString(b.name), len(b.ips), b.limit, html.EscapeString(strings.Join(b.ips, ", ")))
				c.notifyOpsEventAsync("alerts", "🚨 用户并发 IP 超限已自动停用", htmlMsg, plain)
			}
		}
	}
}
