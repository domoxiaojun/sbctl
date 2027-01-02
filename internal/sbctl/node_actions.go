package sbctl

import "strings"

// callNewerAction sends an action that older node tools do not know. Their
// generic rejection becomes an instruction the administrator can act on.
func callNewerAction(t Transport, link NodeConnection, body M) (result M) {
	if err := Attempt(func() { result = t.Call(link, body, false) }); err != nil {
		if PublicFault(err).Code == "ACTION_REJECTED" {
			fail("NODE_UPGRADE_REQUIRED", "节点 Agent 版本不支持此操作，请先升级该节点的配套 sing-box 镜像再重试", 409)
		}
		panic(err)
	}
	return result
}
func mutatingNodeJob(kind string) bool {
	return contains([]string{"configure", "auto_adopt", "protocol_change", "config_change", "outbound_change", "restart"}, kind)
}
func (c *Control) NodeJobs(id string) []M {
	result := []M{}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id,kind,node_id,state,result_json,error_code,message,created_at,updated_at FROM node_jobs WHERE node_id=? ORDER BY created_at DESC,id DESC LIMIT 20", id) {
			delete(r, "result_json")
			r["result"] = nil
			result = append(result, r)
		}
	})
	return result
}
func (w *Worker) executeNodeAction(job M, input NodeJobInput) M {
	c := w.Control
	id := input.Draft.ID
	hasAuthorizationWork := false
	var retirement M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		n := d.One("SELECT n.connection_json,COALESCE(m.version,0) AS version FROM nodes n LEFT JOIN node_management m ON m.node_id=n.id WHERE n.id=?", id)
		if n == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		// Use the latest connection info from the database instead of rejecting
		// stale snapshots caused by background heartbeats or metadata edits.
		input.Draft.Connection = parseConnection(object([]byte(str(n["connection_json"]))))
		hasAuthorizationWork = mutatingNodeJob(input.Kind) && integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", id)) > 0
		retirement = d.One("SELECT r.inbound_id,r.template_hash,t.state,q.revision FROM inbound_retirements r JOIN operation_targets t ON t.operation_id=r.operation_id LEFT JOIN node_requests q ON q.id=t.request_id WHERE r.job_id=?", job["id"])
	})
	if retirement != nil {
		if retirement["state"] != "verified" || integer(retirement["revision"]) < 1 {
			fail("AUTHORIZATION_PENDING", "等待目标入口的用户凭据撤销通过验证", 409)
		}
		input.Change.RetireID = str(retirement["inbound_id"])
		input.Change.RevokedAtRevision = integer(retirement["revision"])
		input.Change.TemplateHash = str(retirement["template_hash"])
	}
	// The node derives the same digest from the change it is given.
	inputHash := digest(input.Change)
	if input.Kind == "config_change" {
		inputHash = digest(input.ConfigChange)
	}
	if input.Kind == "outbound_change" {
		inputHash = digest(input.OutboundChange)
	}
	var recovered M
	if hasAuthorizationWork {
		// Authorization normally goes first. The exceptions are a maintenance task
		// the node already finished (its reply was lost) and one it was interrupted
		// in: the node refuses every authorization request while that interrupted
		// plan holds its barrier, so waiting for the queue would never end.
		status := callNewerAction(w.Transport, input.Draft.Connection, M{"action": "maintenance_receipt", "request_id": str(job["id"]), "input_hash": inputHash})
		switch status["state"] {
		case "completed":
			recovered = mapping(status["result"])
		case "pending":
			// Resume the same durable plan below. It ends completed or rolled back,
			// and either outcome releases the barrier for the queued authorization.
		default:
			fail("AUTHORIZATION_PENDING", "节点授权任务尚未完成，维护任务排队等待", 409)
		}
	}
	var discovery protocolDiscovery
	result := recovered
	// Fill missing base_hash automatically from the live node before sending
	// so callers do not need to manage optimistic hashes by hand.
	fetchFreshBaseHash := func(kind string) string {
		if kind == "protocol_change" {
			raw := w.Transport.Call(input.Draft.Connection, M{"action": "protocols"}, false)
			cat := decodeProtocolCatalog(raw)
			if cat.NodeID == id && hashRE.MatchString(cat.Hash) {
				return cat.Hash
			}
			return ""
		}
		raw := callNewerAction(w.Transport, input.Draft.Connection, M{"action": "config"})
		if str(raw["node_id"]) == id && hashRE.MatchString(str(raw["hash"])) {
			return str(raw["hash"])
		}
		return ""
	}
	if result == nil {
		if input.Kind == "protocol_change" && input.Change != nil && retirement == nil && input.Change.BaseHash == "" {
			if fresh := fetchFreshBaseHash("protocol_change"); fresh != "" {
				input.Change.BaseHash = fresh
			}
		}
		if input.Kind == "config_change" && input.ConfigChange != nil && input.ConfigChange.BaseHash == "" {
			if fresh := fetchFreshBaseHash("config_change"); fresh != "" {
				input.ConfigChange.BaseHash = fresh
			}
		}
		if input.Kind == "outbound_change" && input.OutboundChange != nil && input.OutboundChange.BaseHash == "" {
			if fresh := fetchFreshBaseHash("outbound_change"); fresh != "" {
				input.OutboundChange.BaseHash = fresh
			}
		}
	}
	buildBody := func() M {
		b := M{"action": "protocols"}
		if input.Kind == "protocols" {
			b, discovery = c.protocolRequest(id)
		}
		if input.Kind == "protocol_change" {
			b = M{"action": "protocol_change", "request_id": str(job["id"]), "change": input.Change}
		}
		if input.Kind == "config_change" {
			b = M{"action": "config_change", "request_id": str(job["id"]), "change": input.ConfigChange}
		}
		if input.Kind == "outbound_change" {
			b = M{"action": "outbound_change", "request_id": str(job["id"]), "change": input.OutboundChange}
		}
		if input.Kind == "restart" {
			b = M{"action": "restart", "request_id": str(job["id"])}
		}
		return b
	}
	dispatchChange := func(b M) M {
		if input.Kind == "config_change" || input.Kind == "outbound_change" {
			return callNewerAction(w.Transport, input.Draft.Connection, b)
		}
		if input.Kind == "protocol_change" && input.Change != nil && input.Change.Action == "create_raw" {
			var out M
			if err := Attempt(func() { out = w.Transport.Call(input.Draft.Connection, b, false) }); err != nil {
				pf := PublicFault(err)
				if pf.Code == "ACTION_REJECTED" || (pf.Code == "INVALID_REQUEST" && strings.Contains(pf.Message, "未知协议变更动作")) {
					fail("NODE_UPGRADE_REQUIRED", "当前节点 sing-box 镜像尚不支持从零直推新协议，请先升级配套节点镜像，或复制下方 JSON 写入节点后由主控自动发现", 409)
				}
				panic(err)
			}
			return out
		}
		return w.Transport.Call(input.Draft.Connection, b, false)
	}
	body := buildBody()
	if result == nil {
		// Last-Write-Wins auto-rebase: if an existing Agent rejects a stale
		// base_hash with PROTOCOL_CHANGED/CONFIG_CHANGED (before writing any
		// durable plan), fetch the node's latest hash under nodeLock and retry once.
		err := Attempt(func() { result = dispatchChange(body) })
		if err != nil {
			code := PublicFault(err).Code
			retried := false
			if input.Kind == "protocol_change" && input.Change != nil && retirement == nil && code == "PROTOCOL_CHANGED" {
				if fresh := fetchFreshBaseHash("protocol_change"); fresh != "" && fresh != input.Change.BaseHash {
					input.Change.BaseHash = fresh
					result = dispatchChange(buildBody())
					retried = true
				}
			} else if input.Kind == "config_change" && input.ConfigChange != nil && code == "CONFIG_CHANGED" {
				// Never blind-overwrite whole route sections when managed routing or traffic-audit policies
				// changed concurrently, otherwise one policy silently erases the other.
				if input.PendingRoutingApplied == nil && input.PendingAuditApplied == nil && input.ConfigChange.Section != "route" {
					if fresh := fetchFreshBaseHash("config_change"); fresh != "" && fresh != input.ConfigChange.BaseHash {
						input.ConfigChange.BaseHash = fresh
						result = dispatchChange(buildBody())
						retried = true
					}
				}
			} else if input.Kind == "outbound_change" && input.OutboundChange != nil && code == "CONFIG_CHANGED" {
				if fresh := fetchFreshBaseHash("outbound_change"); fresh != "" && fresh != input.OutboundChange.BaseHash {
					input.OutboundChange.BaseHash = fresh
					result = dispatchChange(buildBody())
					retried = true
				}
			}
			if !retried {
				panic(err)
			}
		}
	}
	if str(result["node_id"]) != id {
		fail("NODE_IDENTITY", "节点响应身份不匹配", 409)
	}
	catalog := result["catalog"]
	if input.Kind == "protocols" {
		catalog = result
	}
	typed := decodeProtocolCatalog(catalog)
	if typed.NodeID != id || !hashRE.MatchString(typed.Hash) {
		fail("NODE_RESPONSE", "协议清单回执无效", 409)
	}
	if retirement != nil {
		evidence := mapping(result["retirement"])
		if evidence["inbound_id"] != retirement["inbound_id"] || evidence["tag"] != input.Change.Tag || evidence["action"] != input.Change.Action ||
			evidence["request_id"] != job["id"] || integer(evidence["node_revision"]) < integer(retirement["revision"]) ||
			!hashRE.MatchString(str(evidence["config_hash"])) || str(evidence["runtime_epoch"]) == "" {
			fail("NODE_RESPONSE", "节点未确认目标入口的版本化退役回执", 409)
		}
		for _, item := range typed.Items {
			if item.Tag == input.Change.Tag && (item.Enabled || input.Change.Action == "delete") {
				fail("NODE_RESPONSE", "退役入口仍出现在活动配置中", 409)
			}
		}
	}
	var autoReconciledUsers []string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if d.Value("SELECT lease_owner FROM node_jobs WHERE id=?", job["id"]) != w.Owner {
			fail("LEASE_LOST", "任务已交给另一执行器恢复", 409)
		}
		d.Exec("INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at", id, string(canonical(typed)), now())
		if input.Kind == "protocols" {
			discovery.commit(d, &typed)
		}
		if mutatingNodeJob(input.Kind) {
			endpoints := decodeEndpoints(result["endpoints"])
			if result["endpoints"] == nil || !hashRE.MatchString(str(result["template_hash"])) || !boolean(result["ready"]) {
				fail("NODE_RESPONSE", "配置执行回执无效", 409)
			}
			for _, e := range endpoints {
				if retirement != nil && (e.InboundID == input.Change.RetireID || e.Tag == input.Change.Tag) {
					fail("NODE_RESPONSE", "退役入口仍登记为授权入口", 409)
				}
			}
			nodeRow := d.One("SELECT enabled,endpoints_json FROM nodes WHERE id=?", id)
			beforeIDs := map[string]bool{}
			for _, ep := range decodeEndpoints(nodeRow["endpoints_json"]) {
				beforeIDs[ep.InboundID] = true
			}
			addedManaged := false
			for _, ep := range endpoints {
				if !beforeIDs[ep.InboundID] {
					addedManaged = true
					break
				}
			}
			row := d.One("SELECT version,binding_json FROM node_management WHERE node_id=?", id)
			binding := M{}
			currentVersion := int64(0)
			if row != nil {
				currentVersion = integer(row["version"])
				binding = object([]byte(str(row["binding_json"])))
			}
			nextVersion := currentVersion + 1
			if binding["management_job_id"] == job["id"] && currentVersion > 0 {
				nextVersion = currentVersion
			}
			merge(binding, without(result, "catalog"))
			binding["management_job_id"] = job["id"]
			d.Exec("UPDATE nodes SET template_hash=?,endpoints_json=? WHERE id=?", result["template_hash"], string(canonical(endpoints)), id)
			saveProbeVerification(d, id, result)
			// Authorization work may have been created with the previous template
			// while this maintenance receipt was missing. Retain accepted request
			// revisions so the node's monotonic safety version never goes backward.
			// A later worker claim seals the latest user intent against this template.
			if hasAuthorizationWork {
				for _, r := range d.Rows("SELECT id FROM node_requests WHERE node_id=? AND receipt_json IS NULL", id) {
					d.Exec("UPDATE outbox SET request_id=NULL WHERE node_id=? AND request_id=? AND state<>'done'", id, r["id"])
					d.Exec("UPDATE operation_targets SET request_id=NULL WHERE node_id=? AND request_id=? AND state NOT IN ('verified','superseded')", id, r["id"])
				}
			}
			d.Exec("INSERT INTO node_management(node_id,version,binding_json,checked_at) VALUES (?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET version=excluded.version,binding_json=excluded.binding_json,checked_at=excluded.checked_at", id, nextVersion, string(canonical(binding)), now())
			if input.Kind == "config_change" {
				if input.PendingRoutingApplied != nil {
					applied := *input.PendingRoutingApplied
					applied.AppliedAt = now()
					saveRoutingNodeApplied(d, id, applied)
				}
				if input.PendingAuditApplied != nil {
					applied := *input.PendingAuditApplied
					applied.AppliedAt = now()
					putMeta(d, trafficAuditNodeAppliedPrefix+id, string(canonical(applied)))
				}
			}
			audit(d, "worker", "node_"+input.Kind, id, "节点维护完成，已保存回执与配置版本")
			if addedManaged && input.Kind == "protocol_change" && input.Change != nil && input.Change.PublicHost != "" && integer(nodeRow["enabled"]) == 1 {
				syncState := str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", id))
				if syncState != "conflict" && syncState != "pending_restart" && syncState != "pending_sync" {
					var opIDs []string
					autoReconciledUsers, opIDs = reconcileNodeUsers(d, c, "worker", id, "新增订阅入口自动同步分组用户授权")
					if len(opIDs) > 0 {
						audit(d, "worker", "reconcile_node", id, "新增订阅入口自动同步分组用户授权")
					}
				}
			}
		}
	})
	if len(autoReconciledUsers) > 0 {
		c.refreshAffectedUsers(autoReconciledUsers)
	}
	if input.Kind == "protocol_change" && input.Change != nil && contains([]string{"create", "create_raw", "edit", "enable"}, input.Change.Action) {
		c.hub().QueueNodeHealthCheck(id)
	}
	return result
}
func encodeNodeInput(c *Control, input NodeJobInput) string {
	if input.Change != nil {
		change := *input.Change
		input.Change = &change
		if change.Password != "" {
			change.Password = "enc:" + c.Vault.Encrypt(change.Password)
		}
		if change.UUID != "" {
			change.UUID = "enc:" + c.Vault.Encrypt(change.UUID)
		}
		if change.RawInbound != nil {
			change.RawInboundEnc = "enc:" + c.Vault.Encrypt(change.RawInbound)
			change.RawInbound = nil
		}
	}
	if input.OutboundChange != nil {
		ob := *input.OutboundChange
		input.OutboundChange = &ob
		if ob.Outbound != nil {
			ob.OutboundEnc = "enc:" + c.Vault.Encrypt(ob.Outbound)
			ob.Outbound = nil
		}
	}
	if input.ConfigChange != nil {
		cc := *input.ConfigChange
		input.ConfigChange = &cc
		if cc.Content != nil && contains([]string{"endpoints", "certificate", "dns"}, cc.Section) {
			cc.ContentEnc = "enc:" + c.Vault.Encrypt(cc.Content)
			cc.Content = nil
		}
	}
	return string(canonical(input))
}
func decodeNodeInput(c *Control, raw string) NodeJobInput {
	var input NodeJobInput
	stored := object([]byte(raw))
	draft := mapping(stored["draft"])
	if draft["connection"] != nil {
		// Jobs saved before the embedded Agent may carry retired SSH fields.
		draft["connection"] = parseConnection(draft["connection"])
	}
	decode(canonical(stored), &input)
	if input.Change != nil {
		for _, secret := range []*string{&input.Change.Password, &input.Change.UUID} {
			if strings.HasPrefix(*secret, "enc:") {
				*secret = str(c.Vault.Decrypt(strings.TrimPrefix(*secret, "enc:")))
			}
		}
		if strings.HasPrefix(input.Change.RawInboundEnc, "enc:") {
			input.Change.RawInbound = mapping(c.Vault.Decrypt(strings.TrimPrefix(input.Change.RawInboundEnc, "enc:")))
			input.Change.RawInboundEnc = ""
		}
	}
	if input.OutboundChange != nil && strings.HasPrefix(input.OutboundChange.OutboundEnc, "enc:") {
		input.OutboundChange.Outbound = mapping(c.Vault.Decrypt(strings.TrimPrefix(input.OutboundChange.OutboundEnc, "enc:")))
		input.OutboundChange.OutboundEnc = ""
	}
	if input.ConfigChange != nil && strings.HasPrefix(input.ConfigChange.ContentEnc, "enc:") {
		input.ConfigChange.Content = c.Vault.Decrypt(strings.TrimPrefix(input.ConfigChange.ContentEnc, "enc:"))
		input.ConfigChange.ContentEnc = ""
	}
	return input
}
