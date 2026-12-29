package sbctl

import (
	"strings"
	"time"
)

func (w *Worker) ClaimNodeJob() M {
	var job M
	ts := timestamp()
	const claimJobSQL = "SELECT j.* FROM node_jobs j WHERE j.state IN ('queued','running') AND j.lease_until<? AND NOT EXISTS(SELECT 1 FROM node_jobs other WHERE other.id<>j.id AND other.node_id=j.node_id AND j.node_id<>'' AND other.state='running' AND other.lease_until>=?) AND (j.kind NOT IN ('configure','protocol_change','config_change','restart') OR NOT EXISTS(SELECT 1 FROM outbox o WHERE o.node_id=j.node_id AND o.state<>'done' AND o.lease_until>=?)) ORDER BY j.created_at,j.id LIMIT 1"
	hasCandidate := false
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		hasCandidate = d.One(claimJobSQL, ts, ts, ts) != nil
	})
	if !hasCandidate {
		return nil
	}
	transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
		job = d.One(claimJobSQL, ts, ts, ts)
		if job != nil {
			d.Exec("UPDATE node_jobs SET state='running',lease_owner=?,lease_until=?,updated_at=? WHERE id=?", w.Owner, ts+360, now(), job["id"])
		}
	})
	return job
}

// NodeStep claims and runs a single node job.
func (w *Worker) NodeStep() bool {
	job := w.ClaimNodeJob()
	if job == nil {
		return false
	}
	w.RunNodeJob(job)
	return true
}
func (w *Worker) RunNodeJob(job M) {
	c := w.Control
	var input NodeJobInput
	var result M
	err := Attempt(func() {
		input = decodeNodeInput(c, str(job["input_json"]))
		draft := input.Draft
		if mutatingNodeJob(input.Kind) || input.Kind == "protocols" {
			unlock := w.nodeLock(draft.ID)
			defer unlock()
		}
		switch input.Kind {
		case "protocols", "protocol_change", "config_change", "restart":
			result = w.executeNodeAction(job, input)
		case "config":
			result = callNewerAction(w.Transport, draft.Connection, M{"action": "config"})
			if str(result["node_id"]) != draft.ID || !hashRE.MatchString(str(result["hash"])) {
				fail("NODE_RESPONSE", "配置读取回执无效", 409)
			}
		case "verify_inbounds":
			unlock := w.nodeLock(draft.ID)
			defer unlock()
			result = callNewerAction(w.Transport, draft.Connection, M{"action": "verify_inbounds"})
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				n := d.One("SELECT template_hash,endpoints_json FROM nodes WHERE id=?", draft.ID)
				if d.Value("SELECT lease_owner FROM node_jobs WHERE id=?", job["id"]) != w.Owner ||
					result["node_id"] != draft.ID || result["template_hash"] != n["template_hash"] ||
					digest(decodeEndpoints(result["endpoints"])) != digest(decodeEndpoints(n["endpoints_json"])) ||
					!saveProbeVerification(d, draft.ID, result) {
					fail("STALE_REVISION", "节点拨测结果与当前配置版本不符", 409)
				}
			})
		case "inspect":
			result = w.Transport.Call(draft.Connection, M{"action": "inspect", "container": draft.Container, "config_dir": draft.ConfigDir, "public_host": protocolHost(M{"public_host": draft.PublicHost, "public_ipv4": draft.PublicIPv4, "public_ipv6": draft.PublicIPv6}), "server_name": draft.ServerName}, false)
			stats := w.Transport.Call(draft.Connection, M{"action": "inspect"}, true)
			if !boolean(stats["ready"]) {
				fail("STATS_SETUP", "节点 Agent 统计接口未就绪，请核对配套镜像和配置", 409)
			}
		case "check":
			var node M
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				node = d.One("SELECT endpoints_json,template_hash FROM nodes WHERE id=?", draft.ID)
			})
			connectError := Attempt(func() {
				result = w.Transport.Call(draft.Connection, M{"action": "diagnose"}, false)
				if result["node_id"] != draft.ID {
					fail("NODE_IDENTITY", "节点检查回执身份不匹配", 409)
				}
			})
			if connectError != nil {
				result = M{"node_id": draft.ID, "ready": false, "checked_at": now(), "checks": []M{
					{"name": "管理通道", "status": "failed", "ok": false, "message": PublicFault(connectError).Message},
					{"name": "运行绑定", "status": "not_run", "message": "等待管理通道恢复"},
				}}
			}
			statsError := Attempt(func() {
				snapshot := w.Transport.Call(draft.Connection, nil, true)
				if snapshot["node_id"] != draft.ID || snapshot["sampled_at"] == nil || time.Since(stamp(str(snapshot["sampled_at"]))) > 30*time.Second {
					fail("STATS_STALE", "统计快照未更新，请检查采集服务", 409)
				}
			})
			checks := array(result["checks"])
			if statsError != nil {
				result["ready"] = false
				checks = append(checks, M{"name": "统计通道", "status": "failed", "ok": false, "message": PublicFault(statsError).Message})
			} else {
				checks = append(checks, M{"name": "统计通道", "status": "passed", "ok": true, "message": "节点 Agent 已返回 30 秒内的采样"})
			}
			protocolStatus := "not_run"
			if len(decodeEndpoints(node["endpoints_json"])) == 0 {
				protocolStatus = "not_applicable"
			}
			checks = append(checks,
				M{"name": "节点协议拨测", "status": protocolStatus, "message": "节点检查仅读取管理和运行状态"},
				M{"name": "订阅下载", "status": "not_run", "message": "需针对具体用户订阅验证"},
				M{"name": "客户端互通", "status": "not_run", "message": "需在目标客户端和网络验证"},
			)
			result["template_hash"] = node["template_hash"]
			result["checks"] = checks
		case "configure":
			var observation M
			recovered := false
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				n := d.One("SELECT version,binding_json FROM node_management WHERE node_id=?", draft.ID)
				if n != nil && object([]byte(str(n["binding_json"])))["management_job_id"] == job["id"] {
					result = object([]byte(str(n["binding_json"])))
					recovered = true
					return
				}
				if n != nil && integer(n["version"]) > input.ExpectedVersion {
					fail("STALE_REVISION", "节点配置已由其他操作更新，请重新检查", 409)
				}
				if integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", draft.ID)) > 0 {
					fail("AUTHORIZATION_PENDING", "节点正在处理授权任务，维护任务排队等待", 409)
				}
				r := d.One("SELECT result_json FROM node_jobs WHERE id=?", input.InspectionID)
				observation = object([]byte(str(r["result_json"])))
			})
			if recovered {
				w.ExportInventory()
				break
			}
			rejectComposeChange(input) // Also check queued jobs persisted by previous releases.
			if !boolean(observation["can_adopt"]) {
				fail("NODE_NOT_READY", "检查结果尚不满足接管条件", 409)
			}
			result = w.Transport.Call(draft.Connection, M{"action": "configure", "node_id": draft.ID, "inspection": observation, "request_id": str(job["id"])}, false)
			if str(result["node_id"]) != draft.ID {
				fail("NODE_IDENTITY", "节点响应身份不匹配")
			}
			eps := decodeEndpoints(result["endpoints"])
			if !hashRE.MatchString(str(result["template_hash"])) || !hashRE.MatchString(str(result["engine_build_id"])) || !boolean(result["ready"]) {
				fail("NODE_RESPONSE", "节点接管回执无效")
			}
			result["management_job_id"] = job["id"]
			if version := strings.TrimPrefix(str(result["version"]), "sing-box version "); version != "" {
				draft.Connection.Version = version
			}
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				if d.Value("SELECT lease_owner FROM node_jobs WHERE id=?", job["id"]) != w.Owner {
					fail("LEASE_LOST", "节点任务由另一个执行器恢复", 409)
				}
				n := d.One("SELECT id FROM nodes WHERE id=?", draft.ID)
				normalizeAndValidateNodeAddresses(&draft)
				publicHost := str(draft.PublicHost)
				if publicHost == "" && len(eps) > 0 {
					publicHost = eps[0].Server
				}
				preserveGroups := false
				if n != nil {
					preserveGroups = checkGroupChange(d, draft.ID, draft.GroupID)
				}
				if n == nil {
					d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,public_ipv6,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)", draft.ID, draft.Name, draft.Region, draft.Location, draft.Connection.Address, publicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, string(canonical(draft.Connection)), string(canonical(eps)), result["template_hash"], "sha256:"+str(result["engine_build_id"]), now())
				} else {
					d.Exec("UPDATE nodes SET name=?,region=?,location=?,management_address=?,public_host=?,public_ipv4=?,public_ipv6=?,subscription_address_mode=?,connection_json=?,endpoints_json=?,template_hash=?,image_digest=? WHERE id=?", draft.Name, draft.Region, draft.Location, draft.Connection.Address, publicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, string(canonical(draft.Connection)), string(canonical(eps)), result["template_hash"], "sha256:"+str(result["engine_build_id"]), draft.ID)
				}
				if !preserveGroups {
					d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", draft.GroupID, draft.GroupName)
					d.Exec("DELETE FROM group_nodes WHERE node_id=?", draft.ID)
					d.Exec("INSERT INTO group_nodes VALUES (?,?)", draft.GroupID, draft.ID)
				}
				d.Exec("INSERT INTO node_management(node_id,version,binding_json,checked_at,check_json) VALUES (?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET version=excluded.version,binding_json=excluded.binding_json,checked_at=excluded.checked_at,check_json=excluded.check_json", draft.ID, input.ExpectedVersion+1, string(canonical(result)), now(), string(canonical(result)))
				if input.Billing != nil {
					saveNodeBilling(d, draft.ID, input.Billing)
				}
				saveProbeVerification(d, draft.ID, result)
				audit(d, "worker", "configure_node", draft.ID, "节点绑定已确认并保存")
			})
			c.hub().invalidateAgentAuth(draft.ID)
			w.ExportInventory()
			w.refreshNodeCatalog(draft.ID, draft.Connection)
		}
		if result["error"] != nil {
			e := mapping(result["error"])
			fail(str(e["code"]), str(e["message"]), 409)
		}
		if input.Kind == "check" {
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				d.Exec("INSERT INTO node_management(node_id,version,binding_json,checked_at,check_json) VALUES (?,0,'{}',?,?) ON CONFLICT(node_id) DO UPDATE SET checked_at=excluded.checked_at,check_json=excluded.check_json", draft.ID, now(), string(canonical(result)))
			})
		}
	})
	state, message, code := "completed", "操作已完成", ""
	if input.Kind == "verify_inbounds" {
		message = "当前配置的节点侧入口检查通过"
		if result["protocol_status"] == "not_applicable" {
			message = "没有订阅入口，入口检查不适用"
		}
	}
	nextAttempt := float64(0)
	var output any
	if err != nil {
		state = "failed"
		f := PublicFault(err)
		code, message = f.Code, f.Message
		if code == "AUTHORIZATION_PENDING" || code == "LOCK_BUSY" || code == "CONFIG_SYNC_PENDING" {
			state, code, nextAttempt = "queued", "", timestamp()+2
		} else if input.Change != nil && contains([]string{"disable", "delete"}, input.Change.Action) && code == "NODE_UNREACHABLE" {
			state, code, nextAttempt = "queued", "", timestamp()+10
		}
	} else {
		output = string(canonical(result))
	}
	if dbErr := Attempt(func() {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			d.Exec("UPDATE node_jobs SET state=?,result_json=?,error_code=?,message=?,updated_at=?,lease_owner=NULL,lease_until=? WHERE id=? AND lease_owner=?", state, output, code, message, now(), nextAttempt, job["id"], w.Owner)
		})
	}); dbErr != nil {
		logInternalError("node_job_finish", dbErr, "job_id", str(job["id"]))
	}
}
