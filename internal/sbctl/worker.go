package sbctl

import (
	"context"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"
)

type Worker struct {
	Control   *Control
	Transport Transport
	Owner     string
}

func NewWorker(c *Control, t Transport) *Worker {
	if t == nil {
		t = AgentTransport{Control: c}
	}
	return &Worker{c, t, identifier("worker")}
}
func (w *Worker) Claim() M {
	var out M
	ts := timestamp()
	transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
		r := d.One("SELECT o.* FROM outbox o WHERE o.state<>'done' AND o.next_attempt_at<=? AND o.lease_until<? AND NOT EXISTS(SELECT 1 FROM outbox busy WHERE busy.node_id=o.node_id AND busy.lease_until>=?) AND NOT EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=o.node_id AND j.kind IN ('configure','protocol_change','config_change','restart','verify_inbounds') AND j.state='running' AND j.lease_until>=?) ORDER BY o.priority DESC,o.next_attempt_at,o.id LIMIT 1", ts, ts, ts, ts)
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
			a := without(object(canonical(req)), "request_id", "node_revision", "payload_hash")
			b := without(object(canonical(old)), "request_id", "node_revision", "payload_hash")
			if integer(last["revision"]) == integer(n["revision"]) && digest(a) == digest(b) {
				req = old
				if raw := str(last["receipt_json"]); raw != "" {
					cand := object([]byte(raw))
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
		link = parseConnection(object([]byte(str(n["connection_json"]))))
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
				for _, c := range req.Users {
					d.Exec("UPDATE credentials SET verified_revision=? WHERE id=? AND revoked=0 AND user_id IN (SELECT id FROM users WHERE status<>'disabled')", req.NodeRevision, c.CredentialID)
				}
				op := d.One("SELECT id,kind,user_id FROM operations WHERE id=?", task["operation_id"])
				disabled := str(d.Value("SELECT status FROM users WHERE id=?", op["user_id"])) == "disabled"
				present := false
				for _, c := range req.Users {
					present = present || c.UserID == str(op["user_id"])
				}
				goal := !disabled && present
				if op["kind"] == "disable_user" {
					goal = disabled && !present
				}
				if op["kind"] == "update_grants" || op["kind"] == "rotate_credentials" {
					wanted := integer(d.Value("SELECT count(*) FROM credentials WHERE user_id=? AND node_id=? AND revoked=0", op["user_id"], req.NodeID)) > 0
					goal = !disabled && present == wanted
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
		fmt.Fprintln(os.Stderr, "outbox_finish:", PublicFault(dbErr).Code)
	}
}

// Run drives the outbox and the node job queue until ctx ends, keeping up to
// parallel tasks in flight. The claim queries never hand out two authorization
// tasks or two node jobs for one node, nor an authorization task next to a job
// that changes that node, so a slow or unreachable node no longer delays
// authorization and revocation elsewhere.
func (w *Worker) Run(ctx context.Context, parallel int) {
	w.run(ctx, parallel, newAlertWebhook(w.Control.Settings))
}

func (w *Worker) run(ctx context.Context, parallel int, hook *alertWebhook) {
	setupErr := Attempt(hook.configure)
	if hook.url != "" || setupErr != nil {
		done := make(chan struct{})
		noticeCtx, cancel := context.WithCancel(ctx)
		go func() {
			defer close(done)
			for setupErr != nil {
				fmt.Fprintln(os.Stderr, "alert_webhook:", PublicFault(setupErr).Code)
				if stopped(noticeCtx, time.Second) {
					return
				}
				setupErr = Attempt(hook.configure)
			}
			if hook.url != "" {
				hook.run(noticeCtx)
			}
		}()
		defer func() { cancel(); <-done }()
	}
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
			if err := Attempt(fn); err != nil {
				fmt.Fprintln(os.Stderr, "control_worker:", PublicFault(err).Code)
			}
		}()
	}
	last := time.Time{}
	lastConfigSync := time.Time{}
	lastPrune := time.Time{}
	for {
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
					if err := Attempt(w.SyncConfigSnapshots); err != nil {
						fmt.Fprintln(os.Stderr, "config_sync:", PublicFault(err).Code)
					}
				}()
			}
			if lastPrune.IsZero() || time.Since(lastPrune) >= 10*time.Minute {
				w.pruneControlHistory()
				lastPrune = time.Now()
			}
		})
		delay := 250 * time.Millisecond
		if claimed {
			delay = 50 * time.Millisecond
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "control_worker:", PublicFault(err).Code)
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
		case job := <-finished:
			timer.Stop()
			settle(job)
		case <-syncDone:
			timer.Stop()
			syncing = false
		case <-timer.C:
		}
		for more := true; more; {
			select {
			case job := <-finished:
				settle(job)
			case <-syncDone:
				syncing = false
			default:
				more = false
			}
		}
	}
}
func (w *Worker) Reconcile() {
	c := w.Control
	rawTotals := rawManagedUserTotals(c.Settings.TrafficDB)
	var expiredUsers []string
	var quotaExceeded []struct {
		id   string
		view UserQuotaView
	}
	var quotaAlerts []struct {
		id   string
		view UserQuotaView
	}
	quotaViews := map[string]UserQuotaView{}
	nowISO := now()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		baselines := loadUserQuotaBaselines(d, "")
		for _, r := range d.Rows("SELECT u.id,u.status,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes FROM users u LEFT JOIN user_management m ON m.user_id=u.id") {
			uid := str(r["id"])
			q := computeUserQuotaView(rawTotals[uid], baselines[uid], str(r["quota_limit_bytes"]))
			quotaViews[uid] = q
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
	nodeViews := Views{c.Settings}.Nodes()
	var toDrain []M
	var toResume []string
	var openQuotaAlerts map[string]bool
	needQuotaSync := false
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		openQuotaAlerts = map[string]bool{}
		for _, a := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key LIKE 'user-quota:%' AND state<>'resolved'") {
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
					reconcileUserQuotaAlert(d, item.id, item.view)
				}
			}
		})
	}
	func() {
		unlock := c.Public.Lock()
		defer unlock()
		var index M
		indexErr := Attempt(func() { index = c.Public.Current() })
		var usersToPublish []M
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			usersToPublish = d.Rows("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.status<>'disabled'")
		})
		for _, u := range usersToPublish {
			uid := str(u["id"])
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				row := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", uid)
				if row == nil {
					return
				}
				d.Exec("SAVEPOINT publish_user")
				if err := Attempt(func() { check(indexErr); c.publishUser(d, row, index, quotaViews) }); err != nil {
					d.Exec("ROLLBACK TO publish_user")
					alert(d, "subscription:"+uid, "订阅更新待重试", "授权意图已保存，订阅更新失败；旧内容可能仍可读取，节点撤销独立执行", "high", nil)
				}
				d.Exec("RELEASE publish_user")
			})
		}
	}()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for _, op := range d.Rows("SELECT o.*,s.state AS subscription_state FROM operations o JOIN subscriptions s ON s.user_id=o.user_id WHERE o.state NOT IN ('completed','superseded')") {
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
			expected := "published"
			if op["kind"] == "disable_user" || d.One("SELECT 1 FROM credentials WHERE user_id=? AND revoked=0 LIMIT 1", op["user_id"]) == nil {
				expected = "revoked"
			}
			state := "running"
			switch {
			case (all("verified", "superseded") || len(states) == 0) && (contains(states, "superseded") || !operationCurrent(d, op)):
				state = "superseded"
			case (all("verified") || len(states) == 0) && op["subscription_state"] == expected:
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
			belowDrain := pct == 0 || quota.Sign() == 0 || new(big.Int).Mul(used, big.NewInt(100)).Cmp(new(big.Int).Mul(quota, big.NewInt(pct))) < 0
			if !boolean(n["enabled"]) {
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "telemetry:"+id)
				if boolean(b["auto_drained"]) && belowDrain {
					toResume = append(toResume, id)
				}
				continue
			}
			q := mapping(n["quality"])
			if q["freshness"] != "current" || q["integrity_state"] != "ok" {
				alert(d, "telemetry:"+id, "节点统计需关注", "统计尚未就绪、过期或累计异常；已记录历史保留", "medium", id)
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
				if !allowDowngrade && b["completeness"] == "partial" && d.One("SELECT 1 FROM alerts WHERE dedupe_key=? AND severity='high' AND state<>'resolved'", billingKey) != nil {
					continue
				}
				alert(d, billingKey, sourceLabel+"用量接近月配额", "本周期已记录的"+sourceLabel+"用量已达到预警阈值", "medium", id)
			case "normal", "unconfigured":
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", billingKey)
			}
			if pct >= 50 && !belowDrain {
				toDrain = append(toDrain, M{"id": id, "percent": b["used_percent"], "threshold": pct})
			}
		}
	})
	for _, item := range toDrain {
		autoDrainNode(c, str(item["id"]), fmt.Sprintf("本周期用量已达 %v%%（熔断阈值 %d%%），系统自动暂停并排空节点凭据", item["percent"], integer(item["threshold"])))
	}
	for _, nid := range toResume {
		autoResumeDrainedNode(c, nid, "进入新计费周期或配额阈值调整，自动恢复已熔断节点并补发用户凭据")
	}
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
		})
	}); err != nil {
		fmt.Fprintln(os.Stderr, "prune_control_history:", PublicFault(err).Code)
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
