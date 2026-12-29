package sbctl

import (
	"time"
)

func (c *Control) NodeJob(id string) M {
	var r M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		r = d.One("SELECT id,kind,node_id,state,result_json,error_code,message,created_at,updated_at FROM node_jobs WHERE id=?", id)
	})
	if r == nil {
		fail("NOT_FOUND", "节点任务不存在", 404)
	}
	var result any
	if r["result_json"] != nil {
		result = object([]byte(str(r["result_json"])))
	}
	delete(r, "result_json")
	r["result"] = result
	return r
}
func (c *Control) RetryNodeJob(actor, key, id string) M {
	validIdentity(id)
	path := "/node-jobs/" + id + "/retry"
	reqBody := M{"job_id": id}
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, reqBody); out != nil {
			return
		}
		row := d.One("SELECT state FROM node_jobs WHERE id=?", id)
		if row == nil {
			fail("NOT_FOUND", "节点任务不存在", 404)
		}
		if str(row["state"]) != "failed" {
			fail("JOB_NOT_FAILED", "仅可重试失败状态的节点任务", 409)
		}
		d.Exec("UPDATE node_jobs SET state='queued',lease_until=0,error_code=NULL,message=NULL,updated_at=? WHERE id=?", now(), id)
		out = M{"job_id": id}
		c.remember(d, actor, key, path, reqBody, out, 202, false)
		audit(d, actor, "retry_node_job", id, "重试原节点任务")
	})
	c.hub().NotifyWork()
	return out
}
func (c *Control) SubmitNodeJob(actor, key string, input NodeJobInput) M {
	input.Draft.Validate()

	if !contains([]string{"inspect", "configure", "check", "verify_inbounds", "protocols", "protocol_change", "config", "config_change", "restart"}, input.Kind) {
		fail("INVALID_REQUEST", "未知节点操作", 422)
	}
	if input.Kind != "inspect" {
		validateNodeLabels(input.Draft)
	}
	if input.Kind == "protocol_change" {
		if input.Change == nil {
			fail("INVALID_REQUEST", "缺少协议变更", 422)
		}
		input.Change.Validate()
		if input.Change.RetireID != "" || input.Change.RevokedAtRevision != 0 || input.Change.TemplateHash != "" {
			fail("INVALID_REQUEST", "退役回执参数由主控生成", 422)
		}
	} else if input.Change != nil {
		fail("INVALID_REQUEST", "该操作不接受协议变更", 422)
	}
	if input.Kind == "config_change" {
		if input.ConfigChange == nil {
			fail("INVALID_REQUEST", "缺少配置变更", 422)
		}
		input.ConfigChange.Validate()
	} else if input.ConfigChange != nil {
		fail("INVALID_REQUEST", "该操作不接受配置变更", 422)
	}
	var out M
	affected := []string{}
	path := "/node-jobs"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, input); out != nil {
			return
		}
		rejectComposeChange(input)
		if integer(d.Value("SELECT count(*) FROM node_jobs WHERE state IN ('queued','running')")) >= 20 {
			fail("QUEUE_BUSY", "节点检查队列繁忙，请稍后重试", 429)
		}
		if mutatingNodeJob(input.Kind) && d.One("SELECT 1 FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id WHERE j.node_id=? AND j.state='failed' LIMIT 1", input.Draft.ID) != nil {
			fail("RETIREMENT_PENDING", "请先从节点管理任务重试未完成的入口退役", 409)
		}
		if input.Kind == "configure" {
			checkGroupChange(d, input.Draft.ID, input.Draft.GroupID)
			i := d.One("SELECT * FROM node_jobs WHERE id=? AND kind='inspect' AND state='completed'", input.InspectionID)
			if i == nil || time.Since(stamp(str(i["updated_at"]))) > 15*time.Minute {
				fail("INSPECTION_EXPIRED", "请重新检查节点后确认", 409)
			}
			old := decodeNodeInput(c, str(i["input_json"]))
			if digest(old.Draft.Connection) != digest(input.Draft.Connection) || old.Draft.Container != input.Draft.Container || old.Draft.ConfigDir != input.Draft.ConfigDir || old.Draft.PublicHost != input.Draft.PublicHost || old.Draft.PublicIPv4 != input.Draft.PublicIPv4 || old.Draft.PublicIPv6 != input.Draft.PublicIPv6 || old.Draft.ServerName != input.Draft.ServerName {
				fail("INSPECTION_CHANGED", "连接或容器参数已变化，请重新检查", 409)
			}
			n := d.One("SELECT n.id,COALESCE(m.version,0) AS version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", input.Draft.ID)
			if n != nil && integer(n["version"]) != input.ExpectedVersion {
				fail("STALE_REVISION", "节点配置已变化，请重新打开编辑", 409)
			}
			if n == nil && input.ExpectedVersion != 0 {
				fail("STALE_REVISION", "节点登记状态已变化", 409)
			}
			if other := d.One("SELECT id FROM nodes WHERE management_address=? AND id<>?", input.Draft.Connection.Address, input.Draft.ID); other != nil {
				fail("NODE_EXISTS", "该主机已经登记，请编辑现有节点", 409)
			}
			if integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", input.Draft.ID)) > 0 {
				fail("NODE_BUSY", "节点仍有授权任务，请等待处理完成", 409)
			}
			if integer(d.Value("SELECT count(*) FROM node_jobs WHERE (node_id=? OR json_extract(input_json,'$.draft.connection.address')=?) AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", input.Draft.ID, input.Draft.Connection.Address)) > 0 {
				fail("NODE_BUSY", "节点配置任务正在执行", 409)
			}
		}
		if contains([]string{"protocol_change", "config_change", "restart"}, input.Kind) {
			node := d.One("SELECT COALESCE(m.version,0) AS version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", input.Draft.ID)
			if node == nil {
				fail("NOT_FOUND", "节点不存在", 404)
			}
			if integer(node["version"]) != input.ExpectedVersion {
				fail("STALE_REVISION", "节点管理版本已变化，请重新读取", 409)
			}
			if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", input.Draft.ID)) > 0 || integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", input.Draft.ID)) > 0 {
				fail("NODE_BUSY", "节点仍有配置或授权任务，请完成后操作", 409)
			}
		}
		if contains([]string{"check", "verify_inbounds", "protocols", "protocol_change", "config", "config_change", "restart"}, input.Kind) {
			node := d.One("SELECT connection_json FROM nodes WHERE id=?", input.Draft.ID)
			if node == nil {
				fail("NOT_FOUND", "节点不存在", 404)
			}
			if digest(parseConnection(object([]byte(str(node["connection_json"]))))) != digest(input.Draft.Connection) {
				fail("STALE_REVISION", "节点连接信息已变化，请刷新", 409)
			}
		}
		if input.Change != nil && input.Change.Preset != nil && integer(d.Value("SELECT json_extract(catalog_json,'$.supports_presets') FROM node_catalog WHERE node_id=?", input.Draft.ID)) != 1 {
			fail("NODE_UPGRADE_REQUIRED", "请升级节点并刷新协议清单后创建新协议", 409)
		}
		id := identifier("njob")
		// Seal the default address in the job, keeping the original input for idempotency.
		job := input
		if input.Change != nil && input.Change.PublicHost == "" && contains([]string{"create", "edit"}, input.Change.Action) {
			change := *input.Change
			if change.Action == "create" || d.One("SELECT 1 FROM nodes n,json_each(n.endpoints_json) e WHERE n.id=? AND json_extract(e.value,'$.tag')=?", input.Draft.ID, change.Tag) == nil {
				change.PublicHost = protocolHost(d.One("SELECT public_host,public_ipv4,public_ipv6 FROM nodes WHERE id=?", input.Draft.ID))
			}
			job.Change = &change
		}
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,?,?,'queued',?,?,?)", id, input.Kind, input.Draft.ID, encodeNodeInput(c, job), now(), now())
		if input.Change != nil && contains([]string{"disable", "delete"}, input.Change.Action) {
			affected = beginInboundRetirement(d, id, input.Draft.ID, *input.Change)
		}
		out = M{"job_id": id}
		c.remember(d, actor, key, path, input, out, 202, false)
		audit(d, actor, "node_"+input.Kind, input.Draft.ID, "提交节点管理任务")
	})
	for _, user := range affected {
		c.RefreshSubscription(user)
	}
	c.hub().NotifyWork()
	return out
}
