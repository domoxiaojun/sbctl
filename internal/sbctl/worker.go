package sbctl

import (
	"context"
	"fmt"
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
	const claimSQL = "SELECT o.* FROM outbox o WHERE o.state<>'done' AND o.next_attempt_at<=? AND o.lease_until<? AND NOT EXISTS(SELECT 1 FROM outbox busy WHERE busy.node_id=o.node_id AND busy.lease_until>0 AND busy.lease_until>=?) AND NOT EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=o.node_id AND j.kind IN ('configure','protocol_change','config_change','outbound_change','restart','verify_inbounds','auto_adopt') AND j.state='running' AND j.lease_until>=?) ORDER BY o.priority DESC,o.next_attempt_at,o.id LIMIT 1"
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
		// Do not pin EngineBuildID in grant requests so rolling node image upgrades
		// seamlessly continue syncing without forcing manual rebind.
		req = NodeRequest{SchemaVersion: 1, NodeID: str(n["id"]), RequestID: identifier("req"), NodeRevision: integer(n["revision"]) + 1, TemplateHash: str(n["template_hash"]), EngineBuildID: "", Users: users, Revoked: revoked}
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
					if op["kind"] == "reconcile_config" {
						goal = true
						d.Exec("UPDATE operations SET state='completed' WHERE id=?", task["operation_id"])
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
			attempts := min(integer(task["attempts"]), 7)
			backoff := float64(min(int64(120), int64(1)<<attempts))
			state, message, delay = "unreachable", "管理通道或回执暂不可用，保留任务并重试", backoff
			if f.Code != "NODE_UNREACHABLE" {
				message = f.Message
			}
			if f.Code == "CONFIG_SYNC_PENDING" {
				var snapState string
				_ = Attempt(func() {
					transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
						snapState = str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", task["node_id"]))
					})
				})
				if snapState == "pending_sync" {
					delay = 2
				} else {
					// conflict / pending_restart need operator intervention; avoid 1s busy-looping SQLite.
					delay = max(10.0, backoff)
				}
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
	var bgWG sync.WaitGroup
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
			if settled || time.Since(last) > 30*time.Second {
				wasSettled := settled
				w.Reconcile()
				settled, last = false, time.Now()
				if wasSettled {
					hub.NotifyStateChange("overview", "nodes", "users", "operations", "alerts")
				}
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
					bgWG.Add(1)
					go func() {
						defer bgWG.Done()
						w.runAutoTLSCheck(ctx)
					}()
				}
			}
			if !time.Now().Before(nextEndpointProbeAt) {
				nextEndpointProbeAt = time.Now().Add(15 * time.Minute)
				if !w.probeRunning.Swap(true) {
					bgWG.Add(1)
					go func() {
						defer bgWG.Done()
						w.runAutoEndpointProbe(ctx)
					}()
				}
			}
			if !time.Now().Before(nextLeakCheckAt) {
				nextLeakCheckAt = time.Now().Add(2 * time.Minute)
				w.checkSubscriptionLeaks()
			}
			if !time.Now().Before(nextBackupCheckAt) {
				nextBackupCheckAt = time.Now().Add(5 * time.Minute)
				if w.Control.shouldRunScheduledBackup(time.Now()) && !w.backupRunning.Swap(true) {
					bgWG.Add(1)
					go func() {
						defer bgWG.Done()
						defer w.backupRunning.Store(false)
						defer recoverRuntimePanic("worker_auto_backup")
						if err := Attempt(func() { w.Control.runScheduledBackup() }); err != nil {
							logInternalError("worker_auto_backup", err)
						}
					}()
				}
			}
			if !time.Now().Before(nextUpgradeCheckAt) {
				nextUpgradeCheckAt = time.Now().Add(15 * time.Minute)
				if !w.upgradeRunning.Swap(true) {
					bgWG.Add(1)
					go func() {
						defer bgWG.Done()
						defer w.upgradeRunning.Store(false)
						defer recoverRuntimePanic("worker_auto_upgrade")
						if err := Attempt(func() { w.Control.maybeRunScheduledUpgrade() }); err != nil {
							logInternalError("worker_auto_upgrade", err)
						}
					}()
				}
			}
			if !time.Now().Before(nextDigestCheckAt) {
				nextDigestCheckAt = time.Now().Add(5 * time.Minute)
				if !w.digestRunning.Swap(true) {
					bgWG.Add(1)
					go func() {
						defer bgWG.Done()
						defer w.digestRunning.Store(false)
						defer recoverRuntimePanic("worker_daily_digest")
						if err := Attempt(func() { w.Control.maybeSendScheduledDigest(time.Now()) }); err != nil {
							logInternalError("worker_daily_digest", err)
						}
					}()
				}
			}
			if !time.Now().Before(nextIPGeoCheckAt) {
				nextIPGeoCheckAt = time.Now().Add(30 * time.Minute)
				if w.Control.shouldRunScheduledIPGeoUpdate(time.Now()) && !w.ipGeoUpdateRunning.Swap(true) {
					bgWG.Add(1)
					go func() {
						defer bgWG.Done()
						defer w.ipGeoUpdateRunning.Store(false)
						defer recoverRuntimePanic("worker_ip_geo_update")
						if err := Attempt(func() { w.Control.runScheduledIPGeoUpdate() }); err != nil {
							logInternalError("worker_ip_geo_update", err)
						}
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
			bgDone := make(chan struct{})
			go func() {
				bgWG.Wait()
				close(bgDone)
			}()
			select {
			case <-bgDone:
			case <-grace:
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
			rows := d.Rows(`SELECT n.id,n.endpoints_json,n.public_host,n.public_ipv4,n.public_ipv6,n.subscription_address_mode,n.management_address,a.last_seen,COALESCE(nc.catalog_json,'') AS catalog_json FROM nodes n JOIN agents a ON a.node_id=n.id LEFT JOIN node_catalog nc ON nc.node_id=n.id WHERE n.enabled=1`)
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
				targets := applyNodeProbeAddressMode(mergeCatalogProbeTargets(decodeEndpoints(row["endpoints_json"]), str(row["catalog_json"]), fallbackHost), row, fallbackHost)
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
			rows := d.Rows(`SELECT n.id,n.endpoints_json,n.public_host,n.public_ipv4,n.public_ipv6,n.subscription_address_mode,n.management_address,a.last_seen,COALESCE(nc.catalog_json,'') AS catalog_json FROM nodes n JOIN agents a ON a.node_id=n.id LEFT JOIN node_catalog nc ON nc.node_id=n.id WHERE n.enabled=1 AND a.state='online'`)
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
				targets := applyNodeProbeAddressMode(mergeCatalogProbeTargets(decodeEndpoints(row["endpoints_json"]), str(row["catalog_json"]), fallbackHost), row, fallbackHost)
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
