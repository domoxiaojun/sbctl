package sbctl

import (
	"sync/atomic"
	"time"
)

type Worker struct {
	Control         *Control
	Transport       Transport
	Owner           string
	tlsCheckRunning atomic.Bool
	probeRunning    atomic.Bool
}

func NewWorker(c *Control, t Transport) *Worker {
	if t == nil {
		t = AgentTransport{Control: c}
	}
	return &Worker{Control: c, Transport: t, Owner: identifier("worker")}
}
func (w *Worker) Claim() M {
	var out M
	ts := timestamp()
	const claimSQL = "SELECT o.* FROM outbox o WHERE o.state<>'done' AND o.next_attempt_at<=? AND o.lease_until<? AND NOT EXISTS(SELECT 1 FROM outbox busy WHERE busy.node_id=o.node_id AND busy.lease_until>=?) AND NOT EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=o.node_id AND j.kind IN ('configure','protocol_change','config_change','restart','verify_inbounds') AND j.state='running' AND j.lease_until>=?) ORDER BY o.priority DESC,o.next_attempt_at,o.id LIMIT 1"
	hasCandidate := false
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		hasCandidate = d.One(claimSQL, ts, ts, ts, ts) != nil
	})
	if !hasCandidate {
		return nil
	}
	transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
		r := d.One(claimSQL, ts, ts, ts, ts)
		if r == nil {
			return
		}
		d.Exec("UPDATE outbox SET lease_owner=?,lease_until=?,claim_generation=claim_generation+1,attempts=attempts+1 WHERE id=?", w.Owner, ts+60, r["id"])
		out = d.One("SELECT * FROM outbox WHERE id=?", r["id"])
	})
	return out
}

// Step claims and delivers a single outbox task. Run does the same for several
// nodes at once.
func (w *Worker) Step() bool {
	task := w.Claim()
	if task == nil {
		return false
	}
	w.Deliver(task)
	w.Reconcile()
	return true
}

// A scheduled warning must not reopen an alert after a quota reset or edit.
// Only carry the sampled counters across the gap between read and write.
func reconcileSampledQuotaNotice(d *DB, user string, raw rawManagedTraffic) {
	row := d.One("SELECT u.status,m.quota_limit_bytes FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE u.id=?", user)
	if row == nil || row["status"] == "disabled" {
		return
	}
	current := computeUserQuotaView(raw, loadUserQuotaBaselines(d, user)[user], str(row["quota_limit_bytes"]))
	if current.State != "exceeded" {
		reconcileUserQuotaAlert(d, user, current)
	}
	// An updated limit can make this sample exceed quota; the existing
	// auto-disable path, not a warning write, owns that transition.
}
func (w *Worker) Reconcile() {
	c := w.Control
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	if totalsErr != nil {
		logInternalError("reconcile_user_quota", totalsErr)
	} else {
		c.reconcileMonthlyUserQuotas(time.Now(), rawTotals)
	}
	var expiredUsers []string
	var quotaExceeded []struct {
		id   string
		view UserQuotaView
	}
	var quotaAlerts []struct {
		id   string
		view UserQuotaView
	}
	var quotaViews map[string]UserQuotaView
	if totalsErr == nil {
		quotaViews = map[string]UserQuotaView{}
	}
	nowISO := now()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		var baselines map[string]userQuotaBaseline
		if totalsErr == nil {
			baselines = loadUserQuotaBaselines(d, "")
		}
		for _, r := range d.Rows("SELECT u.id,u.status,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes FROM users u LEFT JOIN user_management m ON m.user_id=u.id") {
			uid := str(r["id"])
			var q UserQuotaView
			if totalsErr == nil {
				q = computeUserQuotaView(rawTotals[uid], baselines[uid], str(r["quota_limit_bytes"]))
				quotaViews[uid] = q
			}
			if str(r["status"]) == "disabled" {
				continue
			}
			expired := false
			if expRaw := str(r["expires_at"]); expRaw != "" {
				if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil && !stamp(nowISO).Before(exp) {
					expiredUsers = append(expiredUsers, uid)
					expired = true
				}
			}
			if totalsErr != nil {
				continue
			}
			if !expired && q.State == "exceeded" {
				quotaExceeded = append(quotaExceeded, struct {
					id   string
					view UserQuotaView
				}{uid, q})
				continue
			}
			quotaAlerts = append(quotaAlerts, struct {
				id   string
				view UserQuotaView
			}{uid, q})
		}
	})
	for _, uid := range expiredUsers {
		c.autoDisableExpiredUser(uid, "已到达设定到期时间，系统自动禁用并吊销订阅")
	}
	for _, item := range quotaExceeded {
		c.autoDisableQuotaUser(item.id, item.view)
	}
	var pending []M
	transaction(c.Settings.ControlDB, false, func(d *DB) { pending = d.Rows("SELECT user_id FROM subscriptions WHERE state='revoke_pending'") })
	for _, r := range pending {
		c.RevokeSubscription(str(r["user_id"]))
	}
	v := Views{c.Settings}
	telemetryNodes := v.Telemetry()
	nodeViews := v.Nodes()
	var openQuotaAlerts map[string]bool
	needQuotaSync := false
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		openQuotaAlerts = map[string]bool{}
		for _, a := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key >= 'user-quota:' AND dedupe_key < 'user-quota;' AND state<>'resolved'") {
			openQuotaAlerts[str(a["dedupe_key"])] = true
		}
		for _, item := range quotaAlerts {
			if item.view.State == "warning" || openQuotaAlerts["user-quota:"+item.id] {
				needQuotaSync = true
				break
			}
		}
	})
	if needQuotaSync {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			for _, item := range quotaAlerts {
				if item.view.State == "warning" || openQuotaAlerts["user-quota:"+item.id] {
					reconcileSampledQuotaNotice(d, item.id, rawTotals[item.id])
				}
			}
		})
	}
	c.reconcilePublications(quotaViews)
	c.reconcileOperations(nodeViews, telemetryNodes)
}
