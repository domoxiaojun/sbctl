package sbctl

import (
	"strings"
)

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
