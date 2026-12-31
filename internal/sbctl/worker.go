package sbctl

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type Worker struct {
	Control         *Control
	Transport       Transport
	Owner           string
	tlsCheckRunning atomic.Bool
	probeRunning    atomic.Bool
	backupRunning      atomic.Bool
	upgradeRunning     atomic.Bool
	ipGeoUpdateRunning atomic.Bool
	digestRunning      atomic.Bool
	inFlightMu         sync.Mutex
	inFlightNodeJobs   map[string]bool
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
	const claimSQL = "SELECT o.* FROM outbox o WHERE o.state<>'done' AND o.next_attempt_at<=? AND o.lease_until<? AND NOT EXISTS(SELECT 1 FROM outbox busy WHERE busy.node_id=o.node_id AND busy.lease_until>=?) AND NOT EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=o.node_id AND j.kind IN ('configure','protocol_change','config_change','outbound_change','restart','verify_inbounds') AND j.state='running' AND j.lease_until>=?) ORDER BY o.priority DESC,o.next_attempt_at,o.id LIMIT 1"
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
func (w *Worker) Request(task M) (NodeRequest, NodeConnection) {
	req, link, _ := w.requestWithReceipt(task)
	return req, link
}

func (w *Worker) requestWithReceipt(task M) (NodeRequest, NodeConnection, M) {
	var req NodeRequest
	var link NodeConnection
	var cachedReceipt M
	transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
		lease := d.One("SELECT lease_owner,claim_generation FROM outbox WHERE id=? AND lease_until>?", task["id"], timestamp())
		if lease == nil || str(lease["lease_owner"]) != w.Owner || integer(lease["claim_generation"]) != integer(task["claim_generation"]) {
			fail("OUTBOX_LEASE_LOST", "任务领取已失效，由当前执行者处理", 409)
		}
		n := d.One("SELECT * FROM nodes WHERE id=?", task["node_id"])
		if n == nil {
			fail("NODE_UNKNOWN", "节点不存在")
		}
		if state := str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", n["id"])); state == "conflict" || state == "pending_restart" || state == "pending_sync" {
			fail("CONFIG_SYNC_PENDING", "等待节点配置同步或处理配置冲突后继续授权", 409)
		}
		users := []Credential{}
		for _, r := range d.Rows("SELECT c.* FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled' ORDER BY c.id", n["id"]) {
			secret := mapping(w.Control.Vault.Decrypt(str(r["secret_ciphertext"])))
			users = append(users, Credential{UserID: str(r["user_id"]), Protocol: str(r["protocol"]), CredentialID: str(r["id"]), Generation: integer(r["generation"]), Password: str(secret["password"]), UUID: nullable(str(secret["uuid"])), ExternalSeq: integer(secret["external_sync_seq"]), InboundID: str(r["inbound_id"])})
		}
		revoked := []string{}
		for _, r := range d.Rows("SELECT fingerprint FROM revocations WHERE node_id=? ORDER BY fingerprint", n["id"]) {
			revoked = append(revoked, str(r["fingerprint"]))
		}
		last := d.One("SELECT * FROM node_requests WHERE node_id=? ORDER BY revision DESC LIMIT 1", n["id"])
		req = NodeRequest{SchemaVersion: 1, NodeID: str(n["id"]), RequestID: identifier("req"), NodeRevision: integer(n["revision"]) + 1, TemplateHash: str(n["template_hash"]), EngineBuildID: strings.TrimPrefix(str(n["image_digest"]), "sha256:"), Users: users, Revoked: revoked}
		if retiring := d.One("SELECT inbound_id,job_id FROM inbound_retirements WHERE operation_id=?", task["operation_id"]); retiring != nil {
			req.Retirement, req.RetirementJob = str(retiring["inbound_id"]), str(retiring["job_id"])
		}
		req.Seal()
		if last != nil {
			old := parseRequest(w.Control.Vault.Decrypt(str(last["payload_ciphertext"])))
			a := objectTrusted(canonical(req))
			delete(a, "request_id")
			delete(a, "node_revision")
			delete(a, "payload_hash")
			b := objectTrusted(canonical(old))
			delete(b, "request_id")
			delete(b, "node_revision")
			delete(b, "payload_hash")
			if integer(last["revision"]) == integer(n["revision"]) && digest(a) == digest(b) {
				req = old
				if raw := str(last["receipt_json"]); raw != "" {
					cand := objectTrusted([]byte(raw))
					if str(cand["id"]) == req.RequestID && str(cand["payload_hash"]) == req.PayloadHash && integer(cand["revision"]) == req.NodeRevision && str(cand["state"]) == "verified" {
						cachedReceipt = cand
					}
				}
			}
		}
		if last == nil || req.RequestID != str(last["id"]) {
			d.Exec("INSERT INTO node_requests(id,node_id,revision,payload_hash,payload_ciphertext,created_at) VALUES (?,?,?,?,?,?)", req.RequestID, n["id"], req.NodeRevision, req.PayloadHash, w.Control.Vault.Encrypt(req), now())
			d.Exec("UPDATE nodes SET revision=? WHERE id=?", req.NodeRevision, n["id"])
		}
		d.Exec("UPDATE outbox SET request_id=? WHERE id=? AND lease_owner=? AND claim_generation=?", req.RequestID, task["id"], w.Owner, task["claim_generation"])
		d.Exec("UPDATE operation_targets SET request_id=? WHERE operation_id=? AND node_id=?", req.RequestID, task["operation_id"], n["id"])
		link = parseConnection(objectTrusted([]byte(str(n["connection_json"]))))
	})
	return req, link, cachedReceipt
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
func (w *Worker) Deliver(task M) {
	state, message, done, delay := "queued", "节点已持久接收，等待执行", false, 0.5
	err := Attempt(func() {
		unlock := w.nodeLock(str(task["node_id"]))
		defer unlock()
		req, link, receipt := w.requestWithReceipt(task)
		if req.Retirement != "" {
			var users []M
			transaction(w.Control.Settings.ControlDB, false, func(d *DB) { users = retirementUsers(d, req.NodeID, req.Retirement) })
			for _, user := range users {
				w.Control.RefreshSubscription(str(user["user_id"]))
			}
		}
		if receipt == nil {
			value := w.Transport.Call(link, M{"action": "submit", "request": req}, false)
			if str(value["node_id"]) != req.NodeID {
				fail("NODE_IDENTITY", "节点响应身份不匹配")
			}
			receipt = mapping(value["latest"])
			if str(receipt["id"]) != req.RequestID || str(receipt["payload_hash"]) != req.PayloadHash || integer(receipt["revision"]) != req.NodeRevision {
				fail("RECEIPT_MISMATCH", "节点回执与持久请求不匹配")
			}
		}
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			lease := d.One("SELECT lease_owner,claim_generation FROM outbox WHERE id=? AND lease_until>?", task["id"], timestamp())
			if lease == nil || str(lease["lease_owner"]) != w.Owner || integer(lease["claim_generation"]) != integer(task["claim_generation"]) {
				return
			}
			d.Exec("UPDATE node_requests SET receipt_json=? WHERE id=?", string(canonical(receipt)), req.RequestID)
			newest := integer(d.Value("SELECT revision FROM nodes WHERE id=?", req.NodeID))
			if receipt["state"] == "verified" && newest == req.NodeRevision {
				d.Exec("UPDATE nodes SET applied_revision=? WHERE id=?", req.NodeRevision, req.NodeID)
				for start := 0; start < len(req.Users); start += 200 {
					end := min(start+200, len(req.Users))
					args := make([]any, 0, 1+end-start)
					args = append(args, req.NodeRevision)
					marks := make([]string, 0, end-start)
					for _, c := range req.Users[start:end] {
						args = append(args, c.CredentialID)
						marks = append(marks, "?")
					}
					d.Exec("UPDATE credentials SET verified_revision=? WHERE id IN ("+strings.Join(marks, ",")+") AND revoked=0 AND user_id IN (SELECT id FROM users WHERE status<>'disabled')", args...)
				}
				op := d.One("SELECT id,kind,user_id FROM operations WHERE id=?", task["operation_id"])
				presentSet := map[string]bool{}
				for _, c := range req.Users {
					presentSet[c.UserID] = true
				}
				var goal bool
				var present bool
				if op["kind"] == "batch_create_users" {
					var batchUIDs []string
					if raw := str(d.Value("SELECT value FROM meta WHERE key=?", "batch-users:"+str(op["id"]))); raw != "" {
						decode([]byte(raw), &batchUIDs)
					}
					goal = len(batchUIDs) > 0
					for _, uid := range batchUIDs {
						if str(d.Value("SELECT status FROM users WHERE id=?", uid)) == "disabled" {
							continue
						}
						if d.One("SELECT 1 FROM credentials WHERE user_id=? AND node_id=? AND revoked=0 LIMIT 1", uid, req.NodeID) != nil && !presentSet[uid] {
							goal = false
							break
						}
					}
				} else {
					disabled := str(d.Value("SELECT status FROM users WHERE id=?", op["user_id"])) == "disabled"
					present = presentSet[str(op["user_id"])]
					goal = !disabled && present
					if op["kind"] == "disable_user" {
						goal = disabled && !present
					}
					if op["kind"] == "update_grants" || op["kind"] == "rotate_credentials" {
						reqCreds := map[string]bool{}
						for _, cr := range req.Users {
							if cr.UserID == str(op["user_id"]) {
								reqCreds[cr.CredentialID] = true
							}
						}
						dbRows := d.Rows("SELECT id FROM credentials WHERE user_id=? AND node_id=? AND revoked=0", op["user_id"], req.NodeID)
						goal = !disabled && len(reqCreds) == len(dbRows)
						if goal {
							for _, row := range dbRows {
								if !reqCreds[str(row["id"])] {
									goal = false
									break
								}
							}
						}
					}
					if op["kind"] == "retire_inbound" {
						goal = req.Retirement != ""
						for _, credential := range req.Users {
							goal = goal && credential.InboundID != req.Retirement
						}
						if goal {
							d.Exec("UPDATE operations SET state='completed' WHERE id=?", task["operation_id"])
						}
					}
					if op["kind"] == "retire_node" {
						goal = len(req.Users) == 0 && integer(d.Value("SELECT enabled FROM nodes WHERE id=?", req.NodeID)) == 0
						nextOpState := "superseded"
						if goal {
							nextOpState = "completed"
						}
						d.Exec("UPDATE operations SET state=? WHERE id=?", nextOpState, task["operation_id"])
					}
				}
				goal = goal && operationCurrent(d, op)
				state, message, done = "superseded", "用户后续变更已替代本次授权目标", true
				if goal {
					state, message = "verified", "实际协议请求及当前配置绑定验证通过"
					if op["kind"] == "update_grants" && !present {
						message = "该用户的节点访问权限已撤销并验证"
					} else if op["kind"] == "retire_node" {
						message = "节点凭据已排空并验证"
					}
				}
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "node-operation:"+req.NodeID)
			} else if contains([]string{"failed", "revoke_blocked"}, str(receipt["state"])) {
				state, delay = str(receipt["state"]), 10
				message = "节点预检或启动失败，需维护处理"
				if state == "revoke_blocked" {
					message = "节点撤销受阻，需维护处理"
				}
				alert(d, "node-operation:"+req.NodeID, "节点操作未完成", message, "high", req.NodeID)
			} else if receipt["state"] == "applied" {
				state, message, delay = "applied", "配置已应用，等待实际协议验证", 2
			}
		})
	})
	lockBusy := false
	if err != nil {
		f := PublicFault(err)
		if f.Code == "LOCK_BUSY" {
			lockBusy, delay = true, 1
		} else {
			state, message, delay = "unreachable", "管理通道或回执暂不可用，保留任务并重试", float64(int64(1)<<min(integer(task["attempts"]), 4))
			if f.Code != "NODE_UNREACHABLE" {
				message = f.Message
			}
			if f.Code == "CONFIG_SYNC_PENDING" {
				// The next idle dispatcher pass observes the external node edit
				// before this task is sealed and delivered again.
				delay = 1
			}
		}
	}
	if dbErr := Attempt(func() {
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			outState := "queued"
			if done {
				outState = "done"
			}
			changed := d.Exec("UPDATE outbox SET state=?,next_attempt_at=?,lease_owner=NULL,lease_until=0 WHERE id=? AND lease_owner=? AND claim_generation=?", outState, timestamp()+delay, task["id"], w.Owner, task["claim_generation"])
			if changed > 0 && !lockBusy {
				d.Exec("UPDATE operation_targets SET state=?,message=? WHERE operation_id=? AND node_id=?", state, message, task["operation_id"], task["node_id"])
			}
		})
	}); dbErr != nil {
		logInternalError("outbox_finish", dbErr, "task_id", str(task["id"]))
	}
}

// Run drives the outbox and the node job queue until ctx ends, keeping up to
// parallel tasks in flight. The claim queries never hand out two authorization
// tasks or two node jobs for one node, nor an authorization task next to a job
// that changes that node, so a slow or unreachable node no longer delays
// authorization and revocation elsewhere.
func (w *Worker) Run(ctx context.Context, parallel int) {
	w.run(ctx, parallel, newControlAlertWebhook(w.Control))
}

func (w *Worker) run(ctx context.Context, parallel int, hook *alertWebhook) {
	setupErr := Attempt(hook.configure)
	if hook.ctrl != nil || hook.url != "" || setupErr != nil {
		done := make(chan struct{})
		noticeCtx, cancel := context.WithCancel(ctx)
		go func() {
			defer close(done)
			defer recoverRuntimePanic("alert_webhook")
			for setupErr != nil {
				logInternalError("alert_webhook", setupErr)
				if stopped(noticeCtx, time.Second) {
					return
				}
				setupErr = Attempt(hook.configure)
			}
			if hook.ctrl != nil || hook.url != "" {
				hook.run(noticeCtx)
			}
		}()
		defer func() { cancel(); <-done }()
	}
	botCtx, botCancel := context.WithCancel(ctx)
	botDone := make(chan struct{})
	go func() {
		defer close(botDone)
		w.Control.runTelegramBotLoop(botCtx)
	}()
	defer func() { botCancel(); <-botDone }()
	if parallel < 1 {
		parallel = 1
	}
	// Node jobs can run for minutes. Keep one slot they cannot take, so a
	// revocation never waits behind a full set of maintenance tasks.
	jobLimit := max(1, parallel-1)
	finished := make(chan bool, parallel)
	running, jobs, settled := 0, 0, false
	syncing := false
	syncDone := make(chan struct{}, 1)
	settle := func(job bool) {
		running--
		if job {
			jobs--
		}
		settled = true
	}
	start := func(job bool, fn func()) {
		running++
		if job {
			jobs++
		}
		go func() {
			defer func() { finished <- job }()
			defer recoverRuntimePanic("control_worker")
			if err := Attempt(fn); err != nil {
				logInternalError("control_worker", err)
			}
		}()
	}
	last := time.Time{}
	lastConfigSync := time.Time{}
	lastPrune := time.Time{}
	var nextTLSCheckAt time.Time
	if w.Control.Settings.TLSAutoCheckHours > 0 {
		nextTLSCheckAt = time.Now().Add(2 * time.Minute)
	}
	nextEndpointProbeAt := time.Now().Add(3 * time.Minute)
	nextLeakCheckAt := time.Now().Add(2 * time.Minute)
	nextBackupCheckAt := time.Now().Add(1 * time.Minute)
	nextUpgradeCheckAt := time.Now().Add(3 * time.Minute)
	nextDigestCheckAt := time.Now().Add(2 * time.Minute)
	nextIPGeoCheckAt := time.Now().Add(4 * time.Minute)
	nextAuditAlertAt := time.Now().Add(3 * time.Minute)
	hub := w.Control.hub()
	hub.startWorker()
	defer hub.stopWorker()
	for {
		hub.beatWorker()
		claimed := false
		err := Attempt(func() {
			for running < parallel {
				task := w.Claim()
				if task == nil {
					break
				}
				claimed = true
				start(false, func() { w.Deliver(task) })
			}
			for running < parallel && jobs < jobLimit {
				job := w.ClaimNodeJob()
				if job == nil {
					break
				}
				claimed = true
				start(true, func() { w.RunNodeJob(job) })
			}
			if settled || time.Since(last) > 5*time.Second {
				w.Reconcile()
				settled, last = false, time.Now()
			}
			if !syncing && time.Since(lastConfigSync) > 5*time.Second {
				syncing = true
				lastConfigSync = time.Now()
				go func() {
					defer func() { syncDone <- struct{}{} }()
					defer recoverRuntimePanic("config_sync")
					var unreachable map[string]bool
					if err := Attempt(func() { unreachable = w.syncConfigSnapshots() }); err != nil {
						logInternalError("config_sync", err)
					}
					if err := Attempt(func() { w.syncProtocolCatalogs(unreachable) }); err != nil {
						logInternalError("protocol_catalog_sync", err)
					}
				}()
			}
			if lastPrune.IsZero() || time.Since(lastPrune) >= 10*time.Minute {
				w.pruneControlHistory()
				lastPrune = time.Now()
			}
			if !nextTLSCheckAt.IsZero() && !time.Now().Before(nextTLSCheckAt) {
				nextTLSCheckAt = time.Now().Add(time.Duration(w.Control.Settings.TLSAutoCheckHours) * time.Hour)
				if !w.tlsCheckRunning.Swap(true) {
					go w.runAutoTLSCheck(ctx)
				}
			}
			if !time.Now().Before(nextEndpointProbeAt) {
				nextEndpointProbeAt = time.Now().Add(15 * time.Minute)
				if !w.probeRunning.Swap(true) {
					go w.runAutoEndpointProbe(ctx)
				}
			}
			if !time.Now().Before(nextLeakCheckAt) {
				nextLeakCheckAt = time.Now().Add(2 * time.Minute)
				w.checkSubscriptionLeaks()
			}
			if !time.Now().Before(nextBackupCheckAt) {
				nextBackupCheckAt = time.Now().Add(5 * time.Minute)
				if w.Control.shouldRunScheduledBackup(time.Now()) && !w.backupRunning.Swap(true) {
					go func() {
						defer w.backupRunning.Store(false)
						defer recoverRuntimePanic("worker_auto_backup")
						w.Control.runScheduledBackup()
					}()
				}
			}
			if !time.Now().Before(nextUpgradeCheckAt) {
				nextUpgradeCheckAt = time.Now().Add(15 * time.Minute)
				if !w.upgradeRunning.Swap(true) {
					go func() {
						defer w.upgradeRunning.Store(false)
						defer recoverRuntimePanic("worker_auto_upgrade")
						w.Control.maybeRunScheduledUpgrade()
					}()
				}
			}
			if !time.Now().Before(nextDigestCheckAt) {
				nextDigestCheckAt = time.Now().Add(5 * time.Minute)
				if !w.digestRunning.Swap(true) {
					go func() {
						defer w.digestRunning.Store(false)
						defer recoverRuntimePanic("worker_daily_digest")
						w.Control.maybeSendScheduledDigest(time.Now())
					}()
				}
			}
			if !time.Now().Before(nextIPGeoCheckAt) {
				nextIPGeoCheckAt = time.Now().Add(30 * time.Minute)
				if w.Control.shouldRunScheduledIPGeoUpdate(time.Now()) && !w.ipGeoUpdateRunning.Swap(true) {
					go func() {
						defer w.ipGeoUpdateRunning.Store(false)
						defer recoverRuntimePanic("worker_ip_geo_update")
						w.Control.runScheduledIPGeoUpdate()
					}()
				}
			}
			if !time.Now().Before(nextAuditAlertAt) {
				nextAuditAlertAt = time.Now().Add(5 * time.Minute)
				w.checkAuditViolationAlerts()
				w.checkNodeResourceAndRenewalAlerts()
			}
			if running < parallel {
				if queuedNodes := hub.DrainNodeHealthChecks(); len(queuedNodes) > 0 {
					start(false, func() {
						w.runTargetedNodeHealthChecks(ctx, queuedNodes)
					})
				}
			}
		})
		delay := time.Second
		if claimed {
			delay = 50 * time.Millisecond
		}
		if err != nil {
			logInternalError("control_worker", err)
			delay = time.Second
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			// Give short calls a moment to finish. A lease that is still held when
			// the process exits simply expires and the task is claimed again.
			grace := time.After(8 * time.Second)
			for running > 0 || syncing {
				select {
				case job := <-finished:
					settle(job)
				case <-syncDone:
					syncing = false
				case <-grace:
					return
				}
			}
			return
		case <-w.Control.hub().WorkSignal():
			timer.Stop()
		case job := <-finished:
			timer.Stop()
			settle(job)
		case <-syncDone:
			timer.Stop()
			syncing = false
			lastConfigSync = time.Now()
		case <-timer.C:
		}
		for more := true; more; {
			select {
			case job := <-finished:
				settle(job)
			case <-syncDone:
				syncing = false
				lastConfigSync = time.Now()
			default:
				more = false
			}
		}
	}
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
	c.reconcileNodeFailover()
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	if totalsErr != nil {
		logInternalError("reconcile_user_quota", totalsErr)
	} else {
		c.reconcileMonthlyUserQuotas(time.Now(), rawTotals)
	}
	var expiredUsers []string
	var expiryUsers []struct {
		id          string
		displayName string
		status      string
		expiresAt   string
		soon        bool
	}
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
	nowTime := time.Now()
	nowISO := now()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		var baselines map[string]userQuotaBaseline
		if totalsErr == nil {
			baselines = loadUserQuotaBaselines(d, "")
		}
		for _, r := range d.Rows("SELECT u.id,u.display_name,u.status,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes FROM users u LEFT JOIN user_management m ON m.user_id=u.id") {
			uid := str(r["id"])
			status := str(r["status"])
			expRaw := str(r["expires_at"])
			var q UserQuotaView
			if totalsErr == nil {
				q = computeUserQuotaView(rawTotals[uid], baselines[uid], str(r["quota_limit_bytes"]))
				quotaViews[uid] = q
			}
			if status == "disabled" {
				expiryUsers = append(expiryUsers, struct {
					id          string
					displayName string
					status      string
					expiresAt   string
					soon        bool
				}{uid, str(r["display_name"]), status, expRaw, false})
				continue
			}
			expired := false
			expiringSoon := false
			if expRaw != "" {
				if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil {
					if !stamp(nowISO).Before(exp) {
						expiredUsers = append(expiredUsers, uid)
						expired = true
					} else if exp.Sub(nowTime.UTC()) <= userExpiryWarningWindow {
						expiringSoon = true
					}
				}
			}
			expiryUsers = append(expiryUsers, struct {
				id          string
				displayName string
				status      string
				expiresAt   string
				soon        bool
			}{uid, str(r["display_name"]), status, expRaw, expiringSoon})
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
	var toDrain []M
	var toResume []string
	var openQuotaAlerts map[string]bool
	var openExpiryAlerts map[string]bool
	needQuotaSync := false
	needExpirySync := false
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
		openExpiryAlerts = map[string]bool{}
		for _, a := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key >= 'user-expiry:' AND dedupe_key < 'user-expiry;' AND state<>'resolved'") {
			openExpiryAlerts[str(a["dedupe_key"])] = true
		}
		for _, item := range expiryUsers {
			if item.soon || openExpiryAlerts["user-expiry:"+item.id] {
				needExpirySync = true
				break
			}
		}
	})
	if needQuotaSync || needExpirySync {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if needQuotaSync {
				for _, item := range quotaAlerts {
					if item.view.State == "warning" || openQuotaAlerts["user-quota:"+item.id] {
						reconcileSampledQuotaNotice(d, item.id, rawTotals[item.id])
					}
				}
			}
			if needExpirySync {
				for _, item := range expiryUsers {
					if item.soon || openExpiryAlerts["user-expiry:"+item.id] {
						row := d.One("SELECT u.display_name,u.status,m.expires_at FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE u.id=?", item.id)
						if row != nil {
							reconcileUserExpiryAlert(d, item.id, str(row["display_name"]), str(row["status"]), str(row["expires_at"]), nowTime)
						}
					}
				}
			}
		})
	}
	func() {
		unlock := c.Public.Lock()
		defer unlock()
		var batch *PublicIndexBatch
		indexErr := Attempt(func() { batch = c.Public.NewIndexBatch() })
		var usersToPublish []M
		var staleRevocations []string
		var globalPubSig string
		credsByUser := map[string][]M{}
		grantsByUser := map[string][]string{}
		directGrantsByUser := map[string][]string{}
		openSubAlerts := map[string]bool{}
		mgmtByUser := map[string]M{}
		lastSyncByUser := map[string]string{}
		var sharedPubCtx *publishSharedContext
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			usersToPublish = d.Rows("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.status<>'disabled'")
			// Older versions could mark a disable complete before switching
			// the public index. Repair leftover links without duplicating history.
			if indexErr == nil && len(batch.idx) > 0 {
				for _, row := range d.Rows("SELECT s.user_id,s.token_hash FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE u.status='disabled' AND s.state='revoked'") {
					key := str(row["token_hash"])
					if batch.idx[key] != nil {
						batch.StageRevoke(key)
						staleRevocations = append(staleRevocations, str(row["user_id"]))
					}
				}
			}
			if indexErr == nil && len(usersToPublish) > 0 {
				sharedPubCtx = loadPublishSharedContext(d)
				globalPubSig = digest(M{
					"nodes":        d.Rows("SELECT id,name,region,location,enabled,public_host,public_ipv4,public_ipv6,subscription_address_mode,endpoints_json,applied_revision FROM nodes ORDER BY id"),
					"group_nodes":  d.Rows("SELECT group_id,node_id FROM group_nodes ORDER BY group_id,node_id"),
					"routes":       d.Rows("SELECT node_id,inbound_id,route_label,server_override,port_override,updated_at FROM node_subscription_routes ORDER BY node_id,inbound_id"),
					"probes":       d.Rows("SELECT key,value FROM meta WHERE key >= 'inbound-probe:' AND key < 'inbound-probe;' ORDER BY key"),
					"isolated":     sharedPubCtx.isolatedNodes,
					"node_order":   sharedPubCtx.nodeOrder,
					"naming_mode":  sharedPubCtx.namingMode,
					"rule_preset":  sharedPubCtx.rulePreset,
					"custom_rules": sharedPubCtx.customRules,
				})
				for _, cr := range d.Rows("SELECT id,user_id,node_id,inbound_id,protocol,generation,verified_revision FROM credentials WHERE revoked=0 ORDER BY id") {
					uid := str(cr["user_id"])
					credsByUser[uid] = append(credsByUser[uid], cr)
				}
				for _, gr := range d.Rows("SELECT user_id,group_id FROM grants ORDER BY user_id,group_id") {
					uid := str(gr["user_id"])
					grantsByUser[uid] = append(grantsByUser[uid], str(gr["group_id"]))
				}
				for _, dg := range d.Rows("SELECT user_id,node_id,inbound_id FROM user_inbound_grants ORDER BY user_id,node_id,inbound_id") {
					uid := str(dg["user_id"])
					directGrantsByUser[uid] = append(directGrantsByUser[uid], str(dg["node_id"])+"/"+str(dg["inbound_id"]))
				}
				for _, a := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key >= 'subscription:' AND dedupe_key < 'subscription;' AND state<>'resolved'") {
					openSubAlerts[str(a["dedupe_key"])] = true
				}
				for _, m := range d.Rows("SELECT user_id,expires_at,COALESCE(quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(quota_reset_day,0) AS quota_reset_day FROM user_management") {
					mgmtByUser[str(m["user_id"])] = m
				}
				for _, r := range d.Rows("SELECT key,value FROM meta WHERE key >= 'userinfo_sync:' AND key < 'userinfo_sync;'") {
					lastSyncByUser[strings.TrimPrefix(str(r["key"]), "userinfo_sync:")] = str(r["value"])
				}
			}
		})
		hub := c.hub()
		type candidate struct {
			uid         string
			fingerprint string
			revision    int64
			pubRev      int64
			state       string
		}
		type userinfoCandidate struct {
			uid       string
			tokenHash string
			userinfo  string
		}
		var pending []candidate
		var userinfoOnly []userinfoCandidate
		for i, u := range usersToPublish {
			if i > 0 && i%50 == 0 {
				hub.beatWorker()
			}
			uid := str(u["id"])
			fp := ""
			if indexErr == nil {
				tokenHash := str(u["token_hash"])
				pubRev := integer(u["publish_revision"])
				liveEntry := batch.CurrentEntry(tokenHash)
				liveRev := integer(liveEntry["revision"])
				// Content fingerprint intentionally excludes live byte counters so minor
				// traffic increments never defeat caching or trigger YAML re-renders.
				fp = digest(M{
					"global":        globalPubSig,
					"display_name":  u["display_name"],
					"status":        u["status"],
					"revision":      u["revision"],
					"sub_state":     u["state"],
					"generation":    u["generation"],
					"token_hash":    tokenHash,
					"pub_rev":       pubRev,
					"mgmt":          mgmtByUser[uid],
					"grants":        grantsByUser[uid],
					"direct_grants": directGrantsByUser[uid],
					"creds":         credsByUser[uid],
					"live_rev":      liveRev,
					"live_files":    liveEntry["files"],
				})
				if str(u["state"]) == "published" && !openSubAlerts["subscription:"+uid] && hub.shouldSkipPublish(uid, fp) &&
					liveRev > 0 && exists(filepath.Join(c.Public.Root, "data", tokenHash, fmt.Sprint(liveRev))) {
					if quotaViews != nil {
						if qv, ok := quotaViews[uid]; ok {
							nextUI := buildSubscriptionUserinfo(qv, mgmtByUser[uid])
							if shouldSyncUserinfoWithLast(lastSyncByUser[uid], str(liveEntry["userinfo"]), nextUI) {
								userinfoOnly = append(userinfoOnly, userinfoCandidate{uid: uid, tokenHash: tokenHash, userinfo: nextUI})
							}
						}
					}
					continue
				}
			}
			pending = append(pending, candidate{
				uid:         uid,
				fingerprint: fp,
				revision:    integer(u["revision"]),
				pubRev:      integer(u["publish_revision"]),
				state:       str(u["state"]),
			})
		}
		// Fast path: update Subscription-Userinfo headers without decrypting credentials or rendering YAML.
		for len(userinfoOnly) > 0 {
			hub.beatWorker()
			chunk := userinfoOnly[:min(100, len(userinfoOnly))]
			userinfoOnly = userinfoOnly[len(chunk):]
			if err := Attempt(func() {
				transaction(c.Settings.ControlDB, true, func(d *DB) {
					for _, item := range chunk {
						row := d.One("SELECT u.status,s.token_hash FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", item.uid)
						if row == nil || str(row["token_hash"]) != item.tokenHash {
							continue
						}
						putMeta(d, "userinfo_sync:"+item.uid, now())
						batch.StageUserinfo(item.tokenHash, item.userinfo)
					}
					batch.Commit()
				})
			}); err != nil {
				hub.invalidatePublish("")
				logInternalError("public_index_userinfo_commit", err)
				break
			}
		}
		// Keep writes bounded. Pre-render and fsync immutable revision files OUTSIDE
		// the control.db write lock so admin/agent writes are never blocked by disk I/O.
		for len(pending) > 0 || len(staleRevocations) > 0 {
			hub.beatWorker()
			chunk := pending[:min(50, len(pending))]
			pending = pending[len(chunk):]
			preRendered := map[string]*preRenderedPublication{}
			if indexErr == nil && len(chunk) > 0 {
				transaction(c.Settings.ControlDB, false, func(d *DB) {
					for _, item := range chunk {
						row := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", item.uid)
						if row == nil {
							continue
						}
						var pre *preRenderedPublication
						if err := Attempt(func() {
							pre = c.preparePublishUserOutsideTx(d, row, batch.CurrentEntry(str(row["token_hash"])), sharedPubCtx)
						}); err == nil && pre != nil {
							preRendered[item.uid] = pre
						}
					}
				})
				for uid, pre := range preRendered {
					if pre.needsWrite {
						if err := Attempt(func() {
							c.Public.PreparePublishFiles(pre.tokenHash, pre.rev, pre.files)
						}); err != nil {
							delete(preRendered, uid)
						}
					}
				}
			}
			if err := Attempt(func() {
				transaction(c.Settings.ControlDB, true, func(d *DB) {
					for _, item := range chunk {
						uid := item.uid
						row := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", uid)
						if row == nil {
							continue
						}
						pre := preRendered[uid]
						if pre != nil && (integer(row["revision"]) != item.revision || integer(row["publish_revision"]) != item.pubRev || str(row["state"]) != item.state) {
							pre = nil
						}
						d.Exec("SAVEPOINT publish_user")
						var stage func()
						if err := Attempt(func() {
							check(indexErr)
							stage = c.publishUserWithBatchContext(d, row, batch, sharedPubCtx, pre, quotaViews)
						}); err != nil {
							d.Exec("ROLLBACK TO publish_user")
							alert(d, "subscription:"+uid, "订阅更新待重试", "授权意图已保存，订阅更新失败；旧内容可能仍可读取，节点撤销独立执行", "high", nil)
							hub.invalidatePublish(uid)
						} else {
							if stage != nil {
								stage()
							}
							if str(row["state"]) == "published" && item.fingerprint != "" {
								liveEntry := batch.CurrentEntry(str(row["token_hash"]))
								if integer(liveEntry["revision"]) == item.pubRev && item.state == "published" {
									hub.rememberPublish(uid, item.fingerprint)
								} else if integer(liveEntry["revision"]) > 0 {
									hub.invalidatePublish(uid)
								}
							}
						}
						d.Exec("RELEASE publish_user")
					}
					if batch != nil {
						batch.Commit()
						for _, uid := range staleRevocations {
							d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+uid)
						}
						staleRevocations = nil
						d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key='subscription:index' AND state<>'resolved'")
					}
				})
			}); err != nil {
				hub.invalidatePublish("")
				logInternalError("public_index_batch_commit", err)
				transaction(c.Settings.ControlDB, true, func(d *DB) {
					alert(d, "subscription:index", "订阅索引写入待重试", "公开索引更新未完成，等待下轮重试", "high", nil)
				})
				break
			}
		}
	}()
	// Read-only pre-check: avoid opening a BEGIN IMMEDIATE write transaction every 5s when idle.
	needsOpsOrAlertsWrite := false
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.One("SELECT 1 FROM operations WHERE state NOT IN ('completed','superseded') AND kind NOT IN ('retire_inbound','retire_node') LIMIT 1") != nil {
			needsOpsOrAlertsWrite = true
			return
		}
		openAlerts := map[string]string{}
		for _, a := range d.Rows("SELECT dedupe_key,severity FROM alerts WHERE (dedupe_key >= 'telemetry:' AND dedupe_key < 'telemetry;' OR dedupe_key >= 'billing:' AND dedupe_key < 'billing;') AND state<>'resolved'") {
			openAlerts[str(a["dedupe_key"])] = str(a["severity"])
		}
		billingBases := map[string]string{}
		for _, m := range d.Rows("SELECT key,value FROM meta WHERE key >= 'billing-basis:' AND key < 'billing-basis;'") {
			billingBases[strings.TrimPrefix(str(m["key"]), "billing-basis:")] = str(m["value"])
		}
		for _, n := range nodeViews {
			id := str(n["id"])
			b := mapping(n["billing"])
			pct := integer(b["auto_drain_percent"])
			quota := bytesInt(b["quota_bytes"])
			used := bytesInt(b["used_bytes"])
			belowDrain := belowDrainLimit(used, quota, pct)
			if !boolean(n["enabled"]) {
				if openAlerts["telemetry:"+id] != "" {
					needsOpsOrAlertsWrite = true
					return
				}
				if boolean(b["auto_drained"]) && belowDrain && canResumeBilling(b, str(d.Value("SELECT value FROM meta WHERE key=?", "auto-drain:"+id))) {
					toResume = append(toResume, id)
				}
				continue
			}
			q := mapping(n["quality"])
			if q["freshness"] != "current" || q["integrity_state"] != "ok" {
				if str(mapping(telemetryNodes[id])["error_code"]) != "LEDGER_CHANGED" && openAlerts["telemetry:"+id] != "medium" {
					needsOpsOrAlertsWrite = true
					return
				}
			} else if openAlerts["telemetry:"+id] != "" {
				needsOpsOrAlertsWrite = true
				return
			}
			basis, _ := billingBasisHash(b)
			if basis != "" && billingBases[id] != basis {
				needsOpsOrAlertsWrite = true
				return
			}
			curBillingSev := openAlerts["billing:"+id]
			switch str(b["state"]) {
			case "exceeded":
				if curBillingSev != "high" {
					needsOpsOrAlertsWrite = true
					return
				}
			case "warning":
				if curBillingSev == "" {
					needsOpsOrAlertsWrite = true
					return
				}
				if curBillingSev == "high" && b["completeness"] != "partial" {
					needsOpsOrAlertsWrite = true
					return
				}
			case "normal", "unconfigured":
				if curBillingSev != "" {
					needsOpsOrAlertsWrite = true
					return
				}
			}
			if pct >= 50 && !belowDrain {
				toDrain = append(toDrain, M{"id": id, "percent": b["used_percent"], "threshold": pct})
			}
		}
	})
	if needsOpsOrAlertsWrite {
		toDrain = nil
		toResume = nil
		transaction(c.Settings.ControlDB, true, func(d *DB) {
		for _, op := range d.Rows("SELECT o.*,COALESCE(s.state,'') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.state NOT IN ('completed','superseded') AND o.kind NOT IN ('retire_inbound','retire_node')") {
			states := []string{}
			for _, r := range d.Rows("SELECT state FROM operation_targets WHERE operation_id=?", op["id"]) {
				states = append(states, str(r["state"]))
			}
			all := func(allowed ...string) bool {
				if len(states) == 0 {
					return false
				}
				for _, v := range states {
					if !contains(allowed, v) {
						return false
					}
				}
				return true
			}
			subsReady := false
			if op["kind"] == "batch_create_users" {
				var batchUIDs []string
				if raw := str(d.Value("SELECT value FROM meta WHERE key=?", "batch-users:"+str(op["id"]))); raw != "" {
					decode([]byte(raw), &batchUIDs)
				}
				subsReady = len(batchUIDs) > 0
				for _, uid := range batchUIDs {
					uRow := d.One("SELECT u.status,s.state AS sub_state FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=?", uid)
					if uRow == nil || str(uRow["status"]) == "disabled" {
						continue
					}
					wanted := "published"
					if d.One("SELECT 1 FROM credentials WHERE user_id=? AND revoked=0 LIMIT 1", uid) == nil {
						wanted = "revoked"
					}
					if str(uRow["sub_state"]) != wanted {
						subsReady = false
						break
					}
				}
			} else {
				expected := "published"
				if op["kind"] == "disable_user" || d.One("SELECT 1 FROM credentials WHERE user_id=? AND revoked=0 LIMIT 1", op["user_id"]) == nil {
					expected = "revoked"
				}
				subsReady = op["subscription_state"] == expected
			}
			state := "running"
			switch {
			case (all("verified", "superseded") || len(states) == 0) && (contains(states, "superseded") || (op["kind"] != "batch_create_users" && !operationCurrent(d, op))):
				state = "superseded"
			case (all("verified") || len(states) == 0) && subsReady:
				state = "completed"
			case contains(states, "failed") || contains(states, "revoke_blocked"):
				state = "failed"
			case contains(states, "verified"):
				state = "partial"
			}
			d.Exec("UPDATE operations SET state=? WHERE id=?", state, op["id"])
		}
		for _, n := range nodeViews {
			id := str(n["id"])
			b := mapping(n["billing"])
			pct := integer(b["auto_drain_percent"])
			quota := bytesInt(b["quota_bytes"])
			used := bytesInt(b["used_bytes"])
			belowDrain := belowDrainLimit(used, quota, pct)
			if !boolean(n["enabled"]) {
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "telemetry:"+id)
				if boolean(b["auto_drained"]) && belowDrain && canResumeBilling(b, str(d.Value("SELECT value FROM meta WHERE key=?", "auto-drain:"+id))) {
					toResume = append(toResume, id)
				}
				continue
			}
			q := mapping(n["quality"])
			if q["freshness"] != "current" || q["integrity_state"] != "ok" {
				if str(mapping(telemetryNodes[id])["error_code"]) != "LEDGER_CHANGED" {
					alert(d, "telemetry:"+id, "节点统计需关注", "统计尚未就绪、过期或累计异常；已记录历史保留", "medium", id)
				}
			} else {
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "telemetry:"+id)
			}
			billingKey := "billing:" + id
			allowDowngrade := reconcileBillingBasis(d, id, b)
			sourceLabel := "代理入口"
			if str(b["source"]) == "host_interface" {
				sourceLabel = "宿主机网卡"
			}
			switch str(b["state"]) {
			case "exceeded":
				alert(d, billingKey, sourceLabel+"用量已达月配额", "本周期已记录的"+sourceLabel+"用量已达到或超过设定配额", "high", id)
			case "warning":
				if allowDowngrade || b["completeness"] != "partial" || d.One("SELECT 1 FROM alerts WHERE dedupe_key=? AND severity='high' AND state<>'resolved'", billingKey) == nil {
					alert(d, billingKey, sourceLabel+"用量接近月配额", "本周期已记录的"+sourceLabel+"用量已达到预警阈值", "medium", id)
				}
			case "normal", "unconfigured":
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", billingKey)
			}
			if pct >= 50 && !belowDrain {
				toDrain = append(toDrain, M{"id": id, "percent": b["used_percent"], "threshold": pct})
			}
		}
		})
	}
	for _, item := range toDrain {
		autoDrainNode(c, str(item["id"]), fmt.Sprintf("本周期用量已达 %v%%（熔断阈值 %d%%），系统自动暂停并排空节点凭据", item["percent"], integer(item["threshold"])))
	}
	for _, nid := range toResume {
		autoResumeDrainedNode(c, nid, "进入新计费周期或配额阈值调整，自动恢复已熔断节点并补发用户凭据")
	}
}

func (w *Worker) runTargetedNodeHealthChecks(ctx context.Context, nodeIDs []string) {
	defer recoverRuntimePanic("worker_targeted_health_check")
	for _, id := range nodeIDs {
		if ctx.Err() != nil {
			return
		}
		enabled := false
		_ = Attempt(func() {
			transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
				enabled = integer(d.Value("SELECT enabled FROM nodes WHERE id=?", id)) == 1
			})
		})
		if !enabled {
			continue
		}
		if err := Attempt(func() { _ = w.Control.autoProbeNodeEndpoints(id) }); err != nil {
			logInternalError("targeted_endpoint_probe", err, "node_id", id)
		}
		if ctx.Err() != nil {
			return
		}
		if err := Attempt(func() { _ = w.Control.probeNodeTLS(id) }); err != nil {
			logInternalError("targeted_tls_check", err, "node_id", id)
		}
	}
}

func (w *Worker) runAutoTLSCheck(ctx context.Context) {
	defer w.tlsCheckRunning.Store(false)
	defer recoverRuntimePanic("worker_tls_check")
	var candidateIDs []string
	cutoff := time.Now().Add(-5 * time.Minute)
	if err := Attempt(func() {
		transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
			rows := d.Rows(`SELECT n.id,n.endpoints_json,n.public_host,n.public_ipv4,n.public_ipv6,n.management_address,a.last_seen,COALESCE(nc.catalog_json,'') AS catalog_json FROM nodes n JOIN agents a ON a.node_id=n.id LEFT JOIN node_catalog nc ON nc.node_id=n.id WHERE n.enabled=1`)
			for _, row := range rows {
				seenRaw := str(row["last_seen"])
				if seenRaw == "" {
					continue
				}
				var seenAt time.Time
				if err := Attempt(func() { seenAt = stamp(seenRaw) }); err != nil || seenAt.Before(cutoff) {
					continue
				}
				fallbackHost := nodeFallbackHost(row)
				targets := mergeCatalogProbeTargets(decodeEndpoints(row["endpoints_json"]), str(row["catalog_json"]), fallbackHost)
				hasTLS := false
				for _, ep := range targets {
					tlsActive := ep.Protocol == "anytls" || ep.Protocol == "tuic" || ep.Protocol == "hysteria2" || (ep.TLS != nil && *ep.TLS)
					dialHost := ep.Server
					if dialHost == "" {
						dialHost = fallbackHost
					}
					if tlsActive && ep.RealityPublicKey == "" && dialHost != "" && ep.Port >= 1 && ep.Port <= 65535 {
						hasTLS = true
						break
					}
				}
				if hasTLS {
					candidateIDs = append(candidateIDs, str(row["id"]))
				}
			}
		})
	}); err != nil {
		logInternalError("auto_tls_check_query", err)
		return
	}
	for i, id := range candidateIDs {
		if ctx.Err() != nil {
			return
		}
		if err := Attempt(func() { _ = w.Control.probeNodeTLS(id) }); err != nil {
			logInternalError("auto_tls_check", err, "node_id", id)
		}
		if i+1 < len(candidateIDs) && stopped(ctx, 200*time.Millisecond) {
			return
		}
	}
}

func (w *Worker) runAutoEndpointProbe(ctx context.Context) {
	defer w.probeRunning.Store(false)
	defer recoverRuntimePanic("worker_endpoint_probe")
	var candidateIDs []string
	cutoff := time.Now().Add(-5 * time.Minute)
	if err := Attempt(func() {
		transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
			rows := d.Rows(`SELECT n.id,n.endpoints_json,n.public_host,n.public_ipv4,n.public_ipv6,n.management_address,a.last_seen,COALESCE(nc.catalog_json,'') AS catalog_json FROM nodes n JOIN agents a ON a.node_id=n.id LEFT JOIN node_catalog nc ON nc.node_id=n.id WHERE n.enabled=1 AND a.state='online'`)
			for _, row := range rows {
				seenRaw := str(row["last_seen"])
				if seenRaw == "" {
					continue
				}
				var seenAt time.Time
				if err := Attempt(func() { seenAt = stamp(seenRaw) }); err != nil || seenAt.Before(cutoff) {
					continue
				}
				targets := mergeCatalogProbeTargets(decodeEndpoints(row["endpoints_json"]), str(row["catalog_json"]), nodeFallbackHost(row))
				if len(targets) > 0 {
					candidateIDs = append(candidateIDs, str(row["id"]))
				}
			}
		})
	}); err != nil {
		logInternalError("auto_endpoint_probe_query", err)
		return
	}
	for i, id := range candidateIDs {
		if ctx.Err() != nil {
			return
		}
		if err := Attempt(func() { _ = w.Control.autoProbeNodeEndpoints(id) }); err != nil {
			logInternalError("auto_endpoint_probe", err, "node_id", id)
		}
		if i+1 < len(candidateIDs) && stopped(ctx, 250*time.Millisecond) {
			return
		}
	}
}

func (w *Worker) checkSubscriptionLeaks() {
	_ = Attempt(func() {
		var rows []M
		transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
			rows = d.Rows("SELECT s.user_id,s.token_hash,u.display_name FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE s.state='published' AND u.status='active'")
		})
		if len(rows) == 0 {
			return
		}
		flagged := map[string]M{}
		for _, r := range rows {
			uid := str(r["user_id"])
			acc := w.Control.Public.ReadAccess(str(r["token_hash"]))
			if boolean(acc["leak_warning"]) {
				flagged[uid] = M{"display_name": str(r["display_name"]), "unique_ips_24h": integer(acc["unique_ips_24h"])}
			}
		}
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			for uid, info := range flagged {
				alert(d, "subscription-leak:"+uid, "用户订阅疑似多端泄露", fmt.Sprintf("用户「%s」过去 24 小时出现 %d 个独立拉取 IP，请核对或重置订阅链接", info["display_name"], info["unique_ips_24h"]), "medium", nil)
			}
			for _, open := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key LIKE 'subscription-leak:%' AND state<>'resolved'") {
				dk := str(open["dedupe_key"])
				uid := strings.TrimPrefix(dk, "subscription-leak:")
				if flagged[uid] == nil {
					d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", dk)
				}
			}
		})
	})
}

func (w *Worker) checkNodeResourceAndRenewalAlerts() {
	_ = Attempt(func() {
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			evaluateNodeResourceAlertsTx(d, w.Control.hub())
			reconcileNodeRenewalAlertsTx(d, time.Now())
		})
	})
	_ = Attempt(func() {
		reconcileUserOnlineIPLimits(w.Control)
	})
}

func (w *Worker) pruneControlHistory() {
	w.pruneControlHistoryWithLimits(5000, 50, 20, 10000)
}

func (w *Worker) pruneControlHistoryWithLimits(maxRevocations, maxNodeJobs, maxNodeRequests, maxAudit int) {
	if err := Attempt(func() {
		jobCutoff := nowMinus(14 * 86400)
		outboxCutoff := nowMinus(30 * 86400)
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			d.Exec("DELETE FROM outbox WHERE state='done' AND operation_id IN (SELECT id FROM operations WHERE state IN ('completed','superseded') AND created_at<?)", outboxCutoff)
			for _, n := range d.Rows("SELECT id,revision,applied_revision FROM nodes") {
				nid := str(n["id"])
				d.Exec(`DELETE FROM node_jobs WHERE node_id=? AND state IN ('completed','failed') AND updated_at<? AND id NOT IN (SELECT job_id FROM inbound_retirements) AND id NOT IN (SELECT id FROM node_jobs WHERE node_id=? ORDER BY updated_at DESC, id DESC LIMIT ?)`, nid, jobCutoff, nid, maxNodeJobs)
				d.Exec(`DELETE FROM node_requests WHERE node_id=? AND created_at<? AND id NOT IN (SELECT request_id FROM outbox WHERE request_id IS NOT NULL AND state<>'done') AND id NOT IN (SELECT request_id FROM operation_targets WHERE request_id IS NOT NULL AND state NOT IN ('verified','superseded')) AND revision NOT IN (SELECT revision FROM node_requests WHERE node_id=? ORDER BY revision DESC LIMIT ?)`, nid, jobCutoff, nid, maxNodeRequests)
				if integer(n["applied_revision"]) == integer(n["revision"]) && integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", nid)) == 0 {
					if integer(d.Value("SELECT count(*) FROM revocations WHERE node_id=?", nid)) > int64(maxRevocations) {
						d.Exec(`DELETE FROM revocations WHERE node_id=? AND fingerprint NOT IN (SELECT fingerprint FROM revocations WHERE node_id=? ORDER BY created_at DESC, fingerprint DESC LIMIT ?)`, nid, nid, maxRevocations)
					}
				}
			}
			d.Exec("DELETE FROM audit WHERE id <= (SELECT COALESCE(MAX(id),0)-? FROM audit)", maxAudit)
			ts := timestamp()
			d.Exec("DELETE FROM sessions WHERE expires_at<?", ts)
			d.Exec("DELETE FROM login_failures WHERE attempted_at<?", ts-loginWindow)
			d.Exec("DELETE FROM idempotency WHERE created_at<?", nowMinus(7*86400))
			d.Exec("DELETE FROM agent_registrations WHERE expires_at<? OR (used_at IS NOT NULL AND used_at<?)", ts, nowMinus(86400))
			d.Exec("DELETE FROM agent_commands WHERE state IN ('done','completed','failed','expired') AND (updated_at<? OR (action IN ('config_snapshot','protocols') AND updated_at<?))", nowMinus(86400), nowMinus(3600))
			d.Exec(`DELETE FROM subscription_publications WHERE revision < COALESCE((SELECT publish_revision FROM subscriptions s WHERE s.user_id=subscription_publications.user_id), 0) AND revision NOT IN (SELECT sp2.revision FROM subscription_publications sp2 WHERE sp2.user_id=subscription_publications.user_id ORDER BY sp2.revision DESC LIMIT 20)`)
			historyCutoff := nowMinus(90 * 86400)
			d.Exec("DELETE FROM meta WHERE key LIKE 'operation-revision:%' AND substr(key,20) IN (SELECT id FROM operations WHERE state IN ('completed','superseded','failed') AND created_at<? AND id NOT IN (SELECT operation_id FROM outbox WHERE state<>'done') AND id NOT IN (SELECT operation_id FROM inbound_retirements))", historyCutoff)
			d.Exec("DELETE FROM meta WHERE key LIKE 'batch-users:%' AND substr(key,13) IN (SELECT id FROM operations WHERE state IN ('completed','superseded','failed') AND created_at<? AND id NOT IN (SELECT operation_id FROM outbox WHERE state<>'done') AND id NOT IN (SELECT operation_id FROM inbound_retirements))", historyCutoff)
			d.Exec("DELETE FROM operation_targets WHERE operation_id IN (SELECT id FROM operations WHERE state IN ('completed','superseded','failed') AND created_at<? AND id NOT IN (SELECT operation_id FROM outbox WHERE state<>'done') AND id NOT IN (SELECT operation_id FROM inbound_retirements))", historyCutoff)
			d.Exec("DELETE FROM operations WHERE state IN ('completed','superseded','failed') AND created_at<? AND id NOT IN (SELECT operation_id FROM outbox WHERE state<>'done') AND id NOT IN (SELECT operation_id FROM inbound_retirements) AND id NOT IN (SELECT operation_id FROM operation_targets)", historyCutoff)
			d.Exec("DELETE FROM alerts WHERE state='resolved' AND created_at<? AND id NOT IN (SELECT alert_id FROM alert_webhook_events)", historyCutoff)
		})
		incrementalVacuum(w.Control.Settings.ControlDB, 2048)
	}); err != nil {
		logInternalError("prune_control_history", err)
	}
}
func (w *Worker) ExportInventory() {
	// Different node jobs and CLI processes publish the same file. Serialize
	// the database read as well as the rename so an older snapshot cannot win.
	unlock := fileLock(w.Control.Settings.InventoryFile+".lock", 5*time.Second)
	defer unlock()
	nodes := []M{}
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id,connection_json FROM nodes WHERE enabled=1") {
			nodes = append(nodes, M{"id": r["id"], "connection": object([]byte(str(r["connection_json"])))})
		}
	})
	atomicWrite(w.Control.Settings.InventoryFile, canonical(M{"nodes": nodes}), 0644)
}
