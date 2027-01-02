package sbctl

import (
	"fmt"
	"strings"
	"sync"
	"time"
)

// This document travels only over the authenticated Agent control channel.
// Only the safe synchronization status is exposed through HTTP; the full
// document is encrypted at rest.
type NodeConfigSnapshot struct {
	NodeID       string `json:"node_id"`
	EventSeq     int64  `json:"event_seq"`
	SemanticHash string `json:"semantic_hash"`
	ConfigHash   string `json:"config_hash"`
	RuntimeEpoch string `json:"runtime_epoch"`
	NodeRevision int64  `json:"node_revision"`
	TemplateHash string `json:"template_hash"`
	Applied      bool   `json:"applied"`
	External     bool   `json:"external"`
	Config       M      `json:"config"`
	Projection   M      `json:"projection"`
}

type ConfigAdoption struct {
	EventSeq     int64       `json:"event_seq"`
	SemanticHash string      `json:"semantic_hash"`
	RuntimeEpoch string      `json:"runtime_epoch"`
	Request      NodeRequest `json:"request"`
}

type configSyncPlan struct {
	Adoption  ConfigAdoption `json:"adoption"`
	Endpoints []Endpoint     `json:"endpoints"`
	BaseHash  string         `json:"base_hash"`
	Removed   []string       `json:"removed"`
}

func findInbound(config M, tag string) M {
	for _, i := range array(config["inbounds"]) {
		if mapping(i)["tag"] == tag {
			return mapping(i)
		}
	}
	return nil
}

// Resolve a renamed primary tag only if there is exactly one candidate. An
// unchanged primary tag is preferred when other local entrances share its type.
func projectedEndpoints(endpoints []Endpoint, config M) ([]Endpoint, M, []Credential) {
	template := object(canonical(config))
	byTag := map[string]M{}
	for _, raw := range array(template["inbounds"]) {
		in := mapping(raw)
		tag := str(in["tag"])
		if tag == "" {
			continue
		}
		if byTag[tag] != nil {
			fail("BINDING_CONFLICT", "入口标签重复，暂停此节点授权", 409)
		}
		byTag[tag] = in
	}
	endpoints = normalizeEndpoints(endpoints)
	claimed := map[string]bool{}
	for n := range endpoints {
		e := &endpoints[n]
		in := byTag[e.Tag]
		if in == nil || in["type"] != e.Protocol {
			candidates := []M{}
			for _, candidate := range byTag {
				if candidate["type"] == e.Protocol {
					candidates = append(candidates, candidate)
				}
			}
			if len(candidates) != 1 {
				fail("BINDING_CONFLICT", "受管入口缺失或无法唯一匹配，暂停此节点授权", 409)
			}
			in = candidates[0]
			e.Tag = str(in["tag"])
		}
		if claimed[e.Tag] {
			fail("BINDING_CONFLICT", "多个入口绑定到同一标签", 409)
		}
		claimed[e.Tag] = true
		populateEndpointFromInbound(e, in, false)
		e.Validate()
		kept := []any{}
		for _, rawUser := range array(in["users"]) {
			u := mapping(rawUser)
			name := str(u["name"])
			if !strings.HasPrefix(name, "usr_") && name != "sys_probe" {
				kept = append(kept, rawUser)
			}
		}
		in["users"] = kept
	}
	return endpoints, template, nil
}

func parseNodeSnapshot(v M) NodeConfigSnapshot {
	var s NodeConfigSnapshot
	decode(canonical(v), &s)
	validIdentity(s.NodeID)
	if s.EventSeq < 1 || !hashRE.MatchString(s.SemanticHash) || !hashRE.MatchString(s.ConfigHash) || !hashRE.MatchString(s.TemplateHash) || s.Config == nil || s.SemanticHash != digest(s.Config) || s.RuntimeEpoch == "" {
		fail("NODE_RESPONSE", "配置快照无效", 409)
	}
	return s
}

func (w *Worker) nodeLock(id string) func() {
	return fileLock(w.Control.Settings.ControlDB+".node-"+hash([]byte(id))+".lock", 0)
}
func agentOnline(state, lastSeen string) bool {
	return state == "online" && lastSeen != "" && lastSeen >= nowMinus(agentHeartbeatTimeoutSecs)
}

func (w *Worker) backgroundTransport() Transport {
	if at, ok := w.Transport.(AgentTransport); ok && at.Timeout <= 0 {
		at.Timeout = 5 * time.Second
		return at
	}
	return w.Transport
}

func (w *Worker) refreshNodeCatalog(id string, link NodeConnection) {
	_ = Attempt(func() {
		body, discovery := w.Control.protocolRequest(id)
		raw := w.backgroundTransport().Call(link, body, false)
		if str(raw["node_id"]) != id {
			return
		}
		typed := decodeProtocolCatalog(raw)
		if typed.NodeID != id || !hashRE.MatchString(typed.Hash) {
			return
		}
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			if d.One("SELECT 1 FROM nodes WHERE id=?", id) == nil {
				return
			}
			d.Exec("INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at", id, string(canonical(typed)), now())
			discovery.commit(d, &typed)
		})
	})
}

func (w *Worker) SyncProtocolCatalogs() {
	w.syncProtocolCatalogs(nil)
}

func (w *Worker) syncProtocolCatalogs(skip map[string]bool) {
	var nodes []M
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		nodes = d.Rows(`SELECT n.id,n.connection_json,cs.updated_at AS snapshot_updated_at,cs.state AS sync_state,nc.checked_at AS catalog_checked_at,a.state AS agent_state,a.last_seen AS agent_last_seen,
EXISTS(SELECT 1 FROM outbox o WHERE o.node_id=n.id AND o.state<>'done') AS has_pending_outbox,
EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=n.id AND j.state IN ('queued','running')) AS has_active_job
FROM nodes n
LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id
LEFT JOIN node_catalog nc ON nc.node_id=n.id
LEFT JOIN agents a ON a.node_id=n.id
ORDER BY n.id`)
	})
	_, isAgent := w.Transport.(AgentTransport)
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, n := range nodes {
		id := str(n["id"])
		if skip[id] || integer(n["has_pending_outbox"]) > 0 || integer(n["has_active_job"]) > 0 {
			continue
		}
		if isAgent && !agentOnline(str(n["agent_state"]), str(n["agent_last_seen"])) {
			continue
		}
		syncState := str(n["sync_state"])
		if syncState == "conflict" || syncState == "pending_restart" || syncState == "pending_sync" {
			continue
		}
		catalogChecked := str(n["catalog_checked_at"])
		snapshotUpdated := str(n["snapshot_updated_at"])
		if isAgent && snapshotUpdated == "" {
			continue
		}
		if catalogChecked != "" && (snapshotUpdated == "" || catalogChecked >= snapshotUpdated) {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(nodeID, rawConnection string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("protocol_catalog_sync_node")
			_ = Attempt(func() {
				link := parseConnection(object([]byte(rawConnection)))
				unlock := w.nodeLock(nodeID)
				defer unlock()
				w.refreshNodeCatalog(nodeID, link)
			})
		}(id, str(n["connection_json"]))
	}
	wg.Wait()
}

func (w *Worker) SyncConfigSnapshots() {
	w.syncConfigSnapshots()
}

func (w *Worker) syncConfigSnapshots() map[string]bool {
	var nodes []M
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		nodes = d.Rows(`SELECT n.id,n.connection_json,cs.event_seq,cs.semantic_hash,cs.runtime_epoch,cs.checked_at,cs.state,cs.error_code,a.state AS agent_state,a.last_seen AS agent_last_seen,
EXISTS(SELECT 1 FROM outbox o WHERE o.node_id=n.id AND o.state<>'done') AS has_pending_outbox,
EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=n.id AND j.state IN ('queued','running')) AS has_active_job
FROM nodes n LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id LEFT JOIN agents a ON a.node_id=n.id ORDER BY n.id`)
	})
	_, isAgent := w.Transport.(AgentTransport)
	// Older agents omit runtime_epoch. Bound reuse of their last verified
	// snapshot instead of either trusting it forever or polling on every tick.
	legacyCutoff := nowMinus(5 * 60)
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var unreachableMu sync.Mutex
	unreachable := map[string]bool{}
	for _, n := range nodes {
		id := str(n["id"])
		if isAgent && !agentOnline(str(n["agent_state"]), str(n["agent_last_seen"])) {
			continue
		}
		state := str(n["state"])
		// Do not contend for nodeLock with active node jobs or live credential
		// deliveries unless a prior config conflict/pending state actually needs
		// a fresh snapshot to unblock authorization.
		if isAgent && (integer(n["has_active_job"]) > 0 || (integer(n["has_pending_outbox"]) > 0 && state != "conflict" && state != "pending_restart" && state != "pending_sync")) {
			continue
		}
		obsSeq, obsHash, epoch, obsExt := w.Control.hub().ObservedConfigEvent(id)
		sameRuntime := epoch != "" && epoch == str(n["runtime_epoch"])
		if epoch == "" {
			sameRuntime = str(n["checked_at"]) >= legacyCutoff
		}
		sameObserved := sameRuntime && obsSeq > 0 && integer(n["event_seq"]) == obsSeq && str(n["semantic_hash"]) == obsHash
		if sameObserved && !obsExt && state == "synced" && str(n["error_code"]) == "" {
			continue
		}
		// Nodes waiting for a restart or conflict resolution do not need a full
		// config_snapshot every 5s while runtime_epoch and event digest stay unchanged.
		if sameObserved && (state == "pending_restart" || state == "conflict") && str(n["checked_at"]) >= legacyCutoff {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(nodeID, rawConnection string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("config_sync_node")
			if err := Attempt(func() {
				// A malformed saved connection must not abort the rest of the fleet.
				link := parseConnection(object([]byte(rawConnection)))
				w.syncNodeConfig(nodeID, link)
			}); err != nil {
				code := PublicFault(err).Code
				if code == "NODE_UNREACHABLE" || code == "LOCK_BUSY" || code == "NODE_BUSY" {
					unreachableMu.Lock()
					unreachable[nodeID] = true
					unreachableMu.Unlock()
				}
				if code != "LOCK_BUSY" && code != "NODE_BUSY" && code != "NODE_UNREACHABLE" {
					if dbErr := Attempt(func() {
						transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
							// Keep the cause of a conflict until a trusted snapshot resolves it.
							d.Exec("UPDATE node_config_snapshots SET error_code=? WHERE node_id=? AND state<>'conflict'", code, nodeID)
						})
					}); dbErr != nil {
						logInternalError("config_sync_error_write", dbErr, "node_id", nodeID)
					}
				}
			}
		}(id, str(n["connection_json"]))
	}
	wg.Wait()
	return unreachable
}
func syncContext(d *DB, id string) string {
	return digest(M{"users": d.Rows("SELECT c.id,c.generation,c.fingerprint,c.revoked,u.status,u.revision FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? ORDER BY c.id", id), "template": d.Value("SELECT template_hash FROM nodes WHERE id=?", id)})
}
func (w *Worker) syncNodeConfig(id string, link NodeConnection) {
	unlock := w.nodeLock(id)
	defer unlock()
	var base string
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) { base = syncContext(d, id) })
	response := w.backgroundTransport().Call(link, M{"action": "config_snapshot", "node_id": id}, false)
	snap := parseNodeSnapshot(response)
	_, reportsApplied := response["applied"]
	if snap.NodeID != id {
		fail("NODE_IDENTITY", "配置快照节点不一致", 409)
	}
	c := w.Control
	var plan configSyncPlan
	work := false
	rebasedNotify := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		old := d.One("SELECT * FROM node_config_snapshots WHERE node_id=?", id)
		seqDrifted := old != nil && (snap.EventSeq < integer(old["event_seq"]) || (snap.EventSeq == integer(old["event_seq"]) && snap.SemanticHash != str(old["semantic_hash"])))
		sequenceConflict := old != nil && old["state"] == "conflict" && (old["error_code"] == "CONFIG_SEQUENCE_OLD" || old["error_code"] == "CONFIG_SEQUENCE_CONFLICT")
		sameEvent := old != nil && !seqDrifted && snap.EventSeq == integer(old["event_seq"])
		sameRuntime := sameEvent && snap.RuntimeEpoch == str(old["runtime_epoch"])
		if sameRuntime && old["state"] == "synced" && (snap.Applied || !reportsApplied) {
			d.Exec("UPDATE node_config_snapshots SET checked_at=?,error_code=NULL WHERE node_id=?", now(), id)
			return
		}
		retry := sameEvent && old["state"] == "pending_sync"
		if (retry && !snap.Applied) || (sameRuntime && ((old["state"] == "conflict" && !sequenceConflict) || (old["state"] == "pending_restart" && !snap.Applied))) {
			d.Exec("UPDATE node_config_snapshots SET checked_at=? WHERE node_id=?", now(), id)
			return
		}
		// Never allow a node restart that cleared snap.External on the same event_seq to bypass an active conflict gate
		// (sequence rollback/divergence conflicts may still recover once a matching verified snapshot returns).
		if old != nil && old["state"] == "conflict" && !sequenceConflict && !snap.External && sameEvent {
			d.Exec("UPDATE node_config_snapshots SET checked_at=? WHERE node_id=?", now(), id)
			return
		}
		state, code := "pending_restart", ""
		if snap.Applied {
			if retry {
				// A node may have committed before its receipt was lost, then
				// restarted and cleared External. Keep the sealed request and
				// credential IDs; only bind it to the re-verified runtime.
				saved := mapping(c.Vault.Decrypt(str(old["projection_ciphertext"])))
				decode(canonical(saved["plan"]), &plan)
				if snap.NodeRevision > plan.Adoption.Request.NodeRevision {
					fail("CONFIG_CHANGED", "节点配置版本已更新，暂停重放旧接管请求", 409)
				}
				plan.Adoption.RuntimeEpoch = snap.RuntimeEpoch
				work = true
				state = "pending_sync"
			} else if !snap.External {
				// Auto-heal on sequence reset/rollback when sing-box is already running
				// a valid non-external config, and force an authoritative credential/revocation
				// reconciliation so revoked users can never be resurrected.
				if !seqDrifted && snap.TemplateHash != str(d.Value("SELECT template_hash FROM nodes WHERE id=?", id)) && base != syncContext(d, id) {
					fail("CONFIG_CHANGED", "同步期间中心授权已变化，重新读取", 409)
				}
				state = "synced"
				d.Exec("UPDATE nodes SET template_hash=? WHERE id=?", snap.TemplateHash, id)
				if seqDrifted || sequenceConflict {
					d.Exec("UPDATE nodes SET revision=max(revision,?)+1 WHERE id=?", snap.NodeRevision, id)
					d.Exec("UPDATE outbox SET request_id=NULL WHERE node_id=? AND state<>'done'", id)
					d.Exec("UPDATE operation_targets SET request_id=NULL WHERE node_id=? AND state NOT IN ('verified','superseded')", id)
					d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "config-sync:"+id)
					if seqDrifted {
						enqueueNodeConfigReconcile(d, id)
						rebasedNotify = true
						audit(d, "worker", "config_rebased", id, fmt.Sprintf("检测到节点配置序号重置或变更（#%d → #%d），已自动按当前运行配置续接并校验授权", integer(old["event_seq"]), snap.EventSeq))
					}
				}
			} else if seqDrifted && snapshotHasRevokedOrDisabledUser(d, id, snap.Config) {
				// Never skip adopt_config and mark synced while node is still in external state,
				// otherwise reconcile_config deadlocks with CONFIG_SYNC_PENDING and keeps revoked users alive.
				code = "REVOKED_USER_IN_EXTERNAL_CONFIG"
				state = "conflict"
				alert(d, "config-sync:"+id, "节点外部配置包含已撤销或已禁用用户", "检测到节点配置序号回退且外部配置仍含已撤销/禁用用户，已暂停自动同步，请先清理节点配置或重新接管", "high", id)
			} else if base != syncContext(d, id) {
				fail("CONFIG_CHANGED", "同步期间中心授权已变化，重新读取", 409)
			} else {
				prepareErr := Attempt(func() { plan = prepareConfigSync(d, c, snap, base) })
				if prepareErr != nil {
					code = PublicFault(prepareErr).Code
					state = "conflict"
					if code == "BINDING_CONFLICT" {
						revokeNodeCredentials(d, id)
						d.Exec("UPDATE nodes SET enabled=0 WHERE id=?", id)
					}
					alert(d, "config-sync:"+id, "节点配置同步冲突", "配置快照已加密保存；受管入口或身份无法对应，暂停自动写入", "high", id)
				} else {
					state = "pending_sync"
					work = true
					if seqDrifted {
						audit(d, "worker", "config_rebased", id, fmt.Sprintf("检测到节点配置序号重置或变更（#%d → #%d），已自动接纳当前运行配置", integer(old["event_seq"]), snap.EventSeq))
					}
				}
			}
		}
		projection := M{"projection": snap.Projection}
		if work {
			projection["plan"] = plan
		}
		d.Exec("INSERT INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,error_code,checked_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET event_seq=excluded.event_seq,semantic_hash=excluded.semantic_hash,runtime_epoch=excluded.runtime_epoch,config_ciphertext=excluded.config_ciphertext,projection_ciphertext=excluded.projection_ciphertext,state=excluded.state,error_code=excluded.error_code,checked_at=excluded.checked_at,updated_at=excluded.updated_at", id, snap.EventSeq, snap.SemanticHash, snap.RuntimeEpoch, c.Vault.Encrypt(snap.Config), c.Vault.Encrypt(projection), state, code, now(), now())
		histSource := "controller"
		histSummary := "主控下发配置快照（事件 #" + str(snap.EventSeq) + "）"
		if snap.External {
			histSource = "external"
			histSummary = "检测到节点外部修改（事件 #" + str(snap.EventSeq) + "）"
		} else if seqDrifted && snap.Applied {
			histSource = "controller"
			histSummary = "节点配置序号重置，已自动续接同步（事件 #" + str(snap.EventSeq) + "）"
		}
		recordNodeConfigHistory(d, c.Vault, id, snap.EventSeq, snap.SemanticHash, histSource, state, histSummary, snap.Config)
		audit(d, "worker", "config_observed", id, "配置事件 "+str(snap.EventSeq)+"，状态 "+state)
	})
	if rebasedNotify {
		c.hub().NotifyWork()
	}
	if !work {
		return
	}
	result := w.Transport.Call(link, M{"action": "adopt_config", "node_id": id, "adoption": plan.Adoption}, false)
	proof := mapping(result["probe_verification"])
	if result["node_id"] != id || str(result["request_id"]) != plan.Adoption.Request.RequestID ||
		integer(result["node_revision"]) != plan.Adoption.Request.NodeRevision || integer(result["event_seq"]) != snap.EventSeq ||
		result["semantic_hash"] != snap.SemanticHash || result["template_hash"] != plan.Adoption.Request.TemplateHash ||
		proof["runtime_epoch"] != snap.RuntimeEpoch || proof["config_hash"] != snap.ConfigHash {
		fail("NODE_RESPONSE", "配置接管回执不一致", 409)
	}
	affected := []string{}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		row := d.One("SELECT event_seq,semantic_hash,runtime_epoch,state FROM node_config_snapshots WHERE node_id=?", id)
		if integer(row["event_seq"]) != snap.EventSeq || row["semantic_hash"] != snap.SemanticHash || row["runtime_epoch"] != snap.RuntimeEpoch {
			fail("CONFIG_CHANGED", "配置同步已被新事件替代", 409)
		}
		if row["state"] == "synced" {
			return
		}
		if syncContext(d, id) == plan.BaseHash {
			affected = commitConfigSync(d, c, plan)
		}
		// If a newer center intent arrived during RPC, preserve it and re-seal its
		// queued request against this new template/revision instead of importing
		// an older credential snapshot over it.
		r := plan.Adoption.Request
		d.Exec("UPDATE nodes SET template_hash=?,endpoints_json=?,revision=max(revision,?),applied_revision=max(applied_revision,?) WHERE id=?", r.TemplateHash, string(canonical(plan.Endpoints)), r.NodeRevision, r.NodeRevision, id)
		saveProbeVerification(d, id, result)
		d.Exec("UPDATE outbox SET request_id=NULL WHERE node_id=? AND state<>'done'", id)
		d.Exec("UPDATE operation_targets SET request_id=NULL WHERE node_id=? AND state NOT IN ('verified','superseded')", id)
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,1,'{}') ON CONFLICT(node_id) DO UPDATE SET version=version+1", id)
		d.Exec("UPDATE node_config_snapshots SET state='synced',error_code=NULL,updated_at=? WHERE node_id=?", now(), id)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "config-sync:"+id)
		audit(d, "worker", "config_sync", id, "已吸收配置事件 "+str(snap.EventSeq)+"，入口、节点授权及订阅同步更新")
	})
	for _, user := range unique(affected) {
		c.RefreshSubscription(user)
	}
}

func prepareConfigSync(d *DB, c *Control, snap NodeConfigSnapshot, base string) configSyncPlan {
	eps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id=?", snap.NodeID))
	nextEndpoints, template, _ := projectedEndpoints(eps, snap.Config)
	type managedInbound struct {
		endpoint Endpoint
		inbound  M
	}
	managed := []managedInbound{}
	for _, e := range nextEndpoints {
		managed = append(managed, managedInbound{e, findInbound(snap.Config, e.Tag)})
	}
	users := []Credential{}
	seen := map[string]bool{}
	rawPrints := map[string]bool{}
	for _, item := range managed {
		protocol, in := item.endpoint.Protocol, item.inbound
		for _, raw := range array(in["users"]) {
			u := mapping(raw)
			name := str(u["name"])
			if !strings.HasPrefix(name, "usr_") {
				continue
			}
			if d.One("SELECT id FROM users WHERE id=?", name) == nil {
				fail("CONFIG_IDENTITY_CONFLICT", "节点存在未知受管身份", 409)
			}
			if retiringInbound(d, snap.NodeID, item.endpoint.InboundID) {
				fail("CONFIG_IDENTITY_CONFLICT", "退役中的入口不能重新导入用户凭据", 409)
			}
			key := name + ":" + item.endpoint.InboundID
			if seen[key] {
				fail("CONFIG_IDENTITY_CONFLICT", "受管用户有多组凭据，无法唯一匹配", 409)
			}
			seen[key] = true
			cred := Credential{UserID: name, Protocol: protocol, InboundID: item.endpoint.InboundID, CredentialID: identifier("cred"), Generation: integer(d.Value("SELECT COALESCE(MAX(generation),0)+1 FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=?", name, snap.NodeID, item.endpoint.InboundID)), Password: str(u["password"]), UUID: nullable(str(u["uuid"])), ExternalSeq: snap.EventSeq}
			cred.Validate()
			rawFP := cred.authenticationFingerprint()
			if rawPrints[rawFP] {
				fail("CONFIG_IDENTITY_CONFLICT", "入口认证秘密重复", 409)
			}
			rawPrints[rawFP] = true
			current := d.One("SELECT * FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=? AND revoked=0 ORDER BY generation DESC LIMIT 1", name, snap.NodeID, item.endpoint.InboundID)
			if current != nil {
				secret := mapping(c.Vault.Decrypt(str(current["secret_ciphertext"])))
				if str(secret["password"]) == cred.Password && str(secret["uuid"]) == str(u["uuid"]) {
					cred.CredentialID = str(current["id"])
					cred.Generation = integer(current["generation"])
					cred.ExternalSeq = integer(secret["external_sync_seq"])
				}
			}
			users = append(users, cred)
		}
	}
	removed := []string{}
	revoked := []string{}
	for _, row := range d.Rows("SELECT fingerprint FROM revocations WHERE node_id=?", snap.NodeID) {
		revoked = append(revoked, str(row["fingerprint"]))
	}
	activeIDs := map[string]bool{}
	for _, u := range users {
		activeIDs[u.CredentialID] = true
	}
	for _, row := range d.Rows("SELECT id,fingerprint FROM credentials WHERE node_id=? AND revoked=0", snap.NodeID) {
		if !activeIDs[str(row["id"])] {
			removed = append(removed, str(row["id"]))
			revoked = append(revoked, str(row["fingerprint"]))
		}
	}
	revision := max(integer(d.Value("SELECT revision FROM nodes WHERE id=?", snap.NodeID)), snap.NodeRevision) + 1
	r := NodeRequest{SchemaVersion: 1, NodeID: snap.NodeID, RequestID: identifier("sync"), NodeRevision: revision, TemplateHash: hash(append(canonical(template), '\n')), EngineBuildID: "", Users: users, Revoked: unique(revoked)}
	r.Seal()
	return configSyncPlan{ConfigAdoption{snap.EventSeq, snap.SemanticHash, snap.RuntimeEpoch, r}, nextEndpoints, base, removed}
}

func commitConfigSync(d *DB, c *Control, plan configSyncPlan) []string {
	r := plan.Adoption.Request
	affected := []string{}
	for _, id := range plan.Removed {
		row := d.One("SELECT user_id,fingerprint FROM credentials WHERE id=?", id)
		d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", r.NodeID, row["fingerprint"], id, now())
		d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE id=?", id)
		affected = append(affected, str(row["user_id"]))
	}
	for _, u := range r.Users {
		if d.One("SELECT id FROM credentials WHERE id=?", u.CredentialID) == nil {
			d.Exec("INSERT INTO credentials(id,user_id,node_id,inbound_id,protocol,generation,secret_ciphertext,fingerprint,verified_revision) VALUES (?,?,?,?,?,?,?,?,?)", u.CredentialID, u.UserID, r.NodeID, u.InboundID, u.Protocol, u.Generation, c.Vault.Encrypt(M{"password": u.Password, "uuid": u.UUID, "external_sync_seq": u.ExternalSeq}), u.Fingerprint(), r.NodeRevision)
		} else {
			d.Exec("UPDATE credentials SET verified_revision=? WHERE id=?", r.NodeRevision, u.CredentialID)
		}
		// Explicit local reactivation affects non-archived users on this node only.
		d.Exec("UPDATE users SET status='active' WHERE id=? AND status='disabled' AND id NOT IN (SELECT user_id FROM user_management WHERE archived_at IS NOT NULL)", u.UserID)
		affected = append(affected, u.UserID)
	}
	for _, user := range unique(affected) {
		d.Exec("UPDATE users SET revision=revision+1 WHERE id=?", user)
		d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", user)
	}
	return affected
}
func revokeNodeCredentials(d *DB, id string) {
	for _, row := range d.Rows("SELECT id,fingerprint,user_id FROM credentials WHERE node_id=? AND revoked=0", id) {
		d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", id, row["fingerprint"], row["id"], now())
		d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE id=?", row["id"])
		d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", row["user_id"])
	}
}

func snapshotHasRevokedOrDisabledUser(d *DB, nodeID string, config M) bool {
	revokedSet := map[string]bool{}
	for _, r := range d.Rows("SELECT fingerprint FROM revocations WHERE node_id=?", nodeID) {
		revokedSet[str(r["fingerprint"])] = true
	}
	// Also index revoked credential IDs/fingerprints from credentials table (covers ExternalSeq > 0 revocations).
	for _, r := range d.Rows("SELECT fingerprint FROM credentials WHERE node_id=? AND revoked=1", nodeID) {
		revokedSet[str(r["fingerprint"])] = true
	}
	disabledSet := map[string]bool{}
	for _, r := range d.Rows("SELECT id FROM users WHERE status='disabled'") {
		disabledSet[str(r["id"])] = true
	}
	eps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id=?", nodeID))
	epByTag := map[string]Endpoint{}
	for _, ep := range eps {
		epByTag[ep.Tag] = ep
	}
	for _, rawIn := range array(config["inbounds"]) {
		in := mapping(rawIn)
		ep, managed := epByTag[str(in["tag"])]
		if !managed {
			continue
		}
		for _, rawU := range array(in["users"]) {
			u := mapping(rawU)
			name := str(u["name"])
			if !strings.HasPrefix(name, "usr_") {
				continue
			}
			if disabledSet[name] {
				return true
			}
			cred := Credential{UserID: name, Protocol: ep.Protocol, InboundID: ep.InboundID, Password: str(u["password"]), UUID: nullable(str(u["uuid"]))}
			if revokedSet[cred.Fingerprint()] || revokedSet[cred.authenticationFingerprint()] {
				return true
			}
		}
	}
	return false
}

func enqueueNodeConfigReconcile(d *DB, nodeID string) {
	if integer(d.Value("SELECT enabled FROM nodes WHERE id=?", nodeID)) == 0 {
		return
	}
	if d.One("SELECT 1 FROM outbox WHERE node_id=? AND state<>'done' LIMIT 1", nodeID) != nil {
		return
	}
	hasAuth := d.One("SELECT 1 FROM credentials WHERE node_id=? AND revoked=0 LIMIT 1", nodeID) != nil ||
		d.One("SELECT 1 FROM revocations WHERE node_id=? LIMIT 1", nodeID) != nil
	if !hasAuth {
		return
	}
	opID := identifier("op")
	d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES (?,'reconcile_config',NULL,?,'queued',20,?)", opID, nodeID, now())
	d.Exec("INSERT INTO operation_targets VALUES (?,?,'queued','等待对账节点授权与撤销状态',NULL)", opID, nodeID)
	d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,20,'queued',?)", identifier("task"), opID, nodeID, timestamp())
}
