package sbctl

import (
	"strings"
)

func (w *Worker) Request(task M) (NodeRequest, NodeConnection) {
	req, link, _ := w.requestWithReceipt(task)
	return req, link
}

func (w *Worker) requestWithReceipt(task M) (NodeRequest, NodeConnection, M) {
	var req NodeRequest
	var link NodeConnection
	var cachedReceipt M

	// Phase 1: Read inputs outside the global SQLite write lock so AES-GCM
	// credential decryption and payload encryption never block concurrent writers.
	var n M
	var credRows []M
	var revRows []M
	var last M
	var retiring M
	var baseRevision int64
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		lease := d.One("SELECT lease_owner,claim_generation FROM outbox WHERE id=? AND lease_until>?", task["id"], timestamp())
		if lease == nil || str(lease["lease_owner"]) != w.Owner || integer(lease["claim_generation"]) != integer(task["claim_generation"]) {
			fail("OUTBOX_LEASE_LOST", "任务领取已失效，由当前执行者处理", 409)
		}
		n = d.One("SELECT * FROM nodes WHERE id=?", task["node_id"])
		if n == nil {
			fail("NODE_UNKNOWN", "节点不存在")
		}
		if state := str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", n["id"])); state == "conflict" || state == "pending_restart" || state == "pending_sync" {
			fail("CONFIG_SYNC_PENDING", "等待节点配置同步或处理配置冲突后继续授权", 409)
		}
		baseRevision = integer(n["revision"])
		credRows = d.Rows("SELECT c.* FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled' ORDER BY c.id", n["id"])
		revRows = d.Rows("SELECT fingerprint FROM revocations WHERE node_id=? ORDER BY fingerprint", n["id"])
		last = d.One("SELECT * FROM node_requests WHERE node_id=? ORDER BY revision DESC LIMIT 1", n["id"])
		retiring = d.One("SELECT inbound_id,job_id FROM inbound_retirements WHERE operation_id=?", task["operation_id"])
	})

	// Phase 2: Perform crypto and canonical diff completely outside SQLite locks.
	buildRequest := func(nodeRow M, cRows, rRows []M, lastRow, retRow M) (NodeRequest, M, string, bool) {
		users := make([]Credential, 0, len(cRows))
		for _, r := range cRows {
			secret := mapping(w.Control.Vault.Decrypt(str(r["secret_ciphertext"])))
			users = append(users, Credential{UserID: str(r["user_id"]), Protocol: str(r["protocol"]), CredentialID: str(r["id"]), Generation: integer(r["generation"]), Password: str(secret["password"]), UUID: nullable(str(secret["uuid"])), ExternalSeq: integer(secret["external_sync_seq"]), InboundID: str(r["inbound_id"])})
		}
		revoked := make([]string, 0, len(rRows))
		for _, r := range rRows {
			revoked = append(revoked, str(r["fingerprint"]))
		}
		built := NodeRequest{SchemaVersion: 1, NodeID: str(nodeRow["id"]), RequestID: identifier("req"), NodeRevision: integer(nodeRow["revision"]) + 1, TemplateHash: str(nodeRow["template_hash"]), EngineBuildID: strings.TrimPrefix(str(nodeRow["image_digest"]), "sha256:"), Users: users, Revoked: revoked}
		if retRow != nil {
			built.Retirement, built.RetirementJob = str(retRow["inbound_id"]), str(retRow["job_id"])
		}
		built.Seal()
		var cached M
		if lastRow != nil {
			old := parseRequest(w.Control.Vault.Decrypt(str(lastRow["payload_ciphertext"])))
			a := objectTrusted(canonical(built))
			delete(a, "request_id")
			delete(a, "node_revision")
			delete(a, "payload_hash")
			b := objectTrusted(canonical(old))
			delete(b, "request_id")
			delete(b, "node_revision")
			delete(b, "payload_hash")
			if integer(lastRow["revision"]) == integer(nodeRow["revision"]) && digest(a) == digest(b) {
				built = old
				if raw := str(lastRow["receipt_json"]); raw != "" {
					cand := objectTrusted([]byte(raw))
					if str(cand["id"]) == built.RequestID && str(cand["payload_hash"]) == built.PayloadHash && integer(cand["revision"]) == built.NodeRevision && str(cand["state"]) == "verified" {
						cached = cand
					}
				}
			}
		}
		needsInsert := lastRow == nil || built.RequestID != str(lastRow["id"])
		var encrypted string
		if needsInsert {
			encrypted = w.Control.Vault.Encrypt(built)
		}
		return built, cached, encrypted, needsInsert
	}

	preReq, preCached, preCipher, preInsert := buildRequest(n, credRows, revRows, last, retiring)
	expectedCredCount := len(credRows)
	var expectedGenSum int64
	var expectedMaxID string
	for _, cr := range credRows {
		expectedGenSum += integer(cr["generation"])
		if id := str(cr["id"]); id > expectedMaxID {
			expectedMaxID = id
		}
	}
	expectedRevCount := len(revRows)

	// Phase 3: Commit under write lock, falling back to in-tx rebuild only if concurrent writes mutated the node inputs.
	transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
		lease := d.One("SELECT lease_owner,claim_generation FROM outbox WHERE id=? AND lease_until>?", task["id"], timestamp())
		if lease == nil || str(lease["lease_owner"]) != w.Owner || integer(lease["claim_generation"]) != integer(task["claim_generation"]) {
			fail("OUTBOX_LEASE_LOST", "任务领取已失效，由当前执行者处理", 409)
		}
		curNode := d.One("SELECT * FROM nodes WHERE id=?", task["node_id"])
		if curNode == nil {
			fail("NODE_UNKNOWN", "节点不存在")
		}
		if state := str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", curNode["id"])); state == "conflict" || state == "pending_restart" || state == "pending_sync" {
			fail("CONFIG_SYNC_PENDING", "等待节点配置同步或处理配置冲突后继续授权", 409)
		}
		credSig := d.One("SELECT count(*) AS cnt,coalesce(sum(c.generation),0) AS gen_sum,coalesce(max(c.id),'') AS max_id FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled'", curNode["id"])
		curRevCount := int(integer(d.Value("SELECT count(*) FROM revocations WHERE node_id=?", curNode["id"])))
		unchanged := integer(curNode["revision"]) == baseRevision &&
			str(curNode["template_hash"]) == str(n["template_hash"]) &&
			str(curNode["image_digest"]) == str(n["image_digest"]) &&
			int(integer(credSig["cnt"])) == expectedCredCount &&
			integer(credSig["gen_sum"]) == expectedGenSum &&
			str(credSig["max_id"]) == expectedMaxID &&
			curRevCount == expectedRevCount
		if unchanged {
			req, cachedReceipt = preReq, preCached
			if preInsert {
				d.Exec("INSERT INTO node_requests(id,node_id,revision,payload_hash,payload_ciphertext,created_at) VALUES (?,?,?,?,?,?)", req.RequestID, curNode["id"], req.NodeRevision, req.PayloadHash, preCipher, now())
				d.Exec("UPDATE nodes SET revision=? WHERE id=?", req.NodeRevision, curNode["id"])
			}
		} else {
			cRows := d.Rows("SELECT c.* FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled' ORDER BY c.id", curNode["id"])
			rRows := d.Rows("SELECT fingerprint FROM revocations WHERE node_id=? ORDER BY fingerprint", curNode["id"])
			lastRow := d.One("SELECT * FROM node_requests WHERE node_id=? ORDER BY revision DESC LIMIT 1", curNode["id"])
			retRow := d.One("SELECT inbound_id,job_id FROM inbound_retirements WHERE operation_id=?", task["operation_id"])
			var cipher string
			var needsInsert bool
			req, cachedReceipt, cipher, needsInsert = buildRequest(curNode, cRows, rRows, lastRow, retRow)
			if needsInsert {
				d.Exec("INSERT INTO node_requests(id,node_id,revision,payload_hash,payload_ciphertext,created_at) VALUES (?,?,?,?,?,?)", req.RequestID, curNode["id"], req.NodeRevision, req.PayloadHash, cipher, now())
				d.Exec("UPDATE nodes SET revision=? WHERE id=?", req.NodeRevision, curNode["id"])
			}
		}
		d.Exec("UPDATE outbox SET request_id=? WHERE id=? AND lease_owner=? AND claim_generation=?", req.RequestID, task["id"], w.Owner, task["claim_generation"])
		d.Exec("UPDATE operation_targets SET request_id=? WHERE operation_id=? AND node_id=?", req.RequestID, task["operation_id"], curNode["id"])
		link = parseConnection(objectTrusted([]byte(str(curNode["connection_json"]))))
	})
	return req, link, cachedReceipt
}
