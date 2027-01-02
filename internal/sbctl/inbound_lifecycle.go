package sbctl

func beginInboundRetirement(d *DB, vault *Vault, jobID, nodeID string, change ProtocolChange) []string {
	node := d.One("SELECT endpoints_json,template_hash FROM nodes WHERE id=?", nodeID)
	var endpoint Endpoint
	for _, candidate := range decodeEndpoints(node["endpoints_json"]) {
		if candidate.Tag == change.Tag {
			endpoint = candidate
			break
		}
	}
	if endpoint.InboundID == "" {
		return nil
	}
	rawCatalog := str(d.Value("SELECT catalog_json FROM node_catalog WHERE node_id=?", nodeID))
	if rawCatalog != "" {
		catalog := object([]byte(rawCatalog))
		for _, item := range array(catalog["items"]) {
			if entry := mapping(item); entry["tag"] == change.Tag && boolean(entry["referenced"]) {
				fail("PROTOCOL_REFERENCED", "路由或其他配置引用此入口，请先处理关联规则", 409)
			}
		}
	}
	// Cross-check the latest encrypted config snapshot so stale node_catalog cannot miss route inbound references.
	if vault != nil {
		if snapCipher := str(d.Value("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", nodeID)); snapCipher != "" {
			var snapCfg M
			if Attempt(func() { snapCfg = mapping(vault.Decrypt(snapCipher)) }) == nil && snapCfg != nil {
				for _, rawRule := range array(mapping(snapCfg["route"])["rules"]) {
					rm := mapping(rawRule)
					if str(rm["inbound"]) == change.Tag || contains(stringsOf(rm["inbound"]), change.Tag) {
						fail("PROTOCOL_REFERENCED", "路由规则仍引用此入口，请先移除相关路由引用再退役入口", 409)
					}
				}
			}
		}
	}
	opID := identifier("op")
	d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES (?,'retire_inbound',NULL,?,'queued',100,?)", opID, change.Tag, now())
	d.Exec("INSERT INTO operation_targets VALUES (?,?, 'queued', '等待撤销入口凭据',NULL)", opID, nodeID)
	d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,100,'queued',?)", identifier("task"), opID, nodeID, timestamp())
	d.Exec("INSERT INTO inbound_retirements VALUES (?,?,?,?)", jobID, opID, endpoint.InboundID, node["template_hash"])
	affected := []string{}
	for _, row := range d.Rows("SELECT id,user_id,fingerprint FROM credentials WHERE node_id=? AND inbound_id=? AND revoked=0", nodeID, endpoint.InboundID) {
		d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", nodeID, row["fingerprint"], row["id"], now())
		affected = append(affected, str(row["user_id"]))
	}
	d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE node_id=? AND inbound_id=?", nodeID, endpoint.InboundID)
	d.Exec("DELETE FROM user_inbound_grants WHERE node_id=? AND inbound_id=?", nodeID, endpoint.InboundID)
	d.Exec("DELETE FROM inbound_grant_exclusions WHERE node_id=? AND inbound_id=?", nodeID, endpoint.InboundID)
	d.Exec("DELETE FROM node_subscription_routes WHERE node_id=? AND inbound_id=?", nodeID, endpoint.InboundID)
	uniqAffected := unique(affected)
	for _, uid := range uniqAffected {
		d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=? AND state='published'", uid)
	}
	return uniqAffected
}

func retirementUsers(d *DB, nodeID, inboundID string) []M {
	return d.Rows("SELECT DISTINCT user_id FROM credentials WHERE node_id=? AND inbound_id=?", nodeID, inboundID)
}

func saveProbeVerification(d *DB, node string, result M) bool {
	protoStatus := str(result["protocol_status"])
	proof := mapping(result["probe_verification"])
	status := str(proof["status"])
	if status == "" {
		status = protoStatus
	}
	if status == "not_run" || status == "failed" || protoStatus == "failed" {
		return false
	}
	if len(proof) == 0 && protoStatus != "passed" && protoStatus != "not_applicable" {
		return false
	}
	saved := M{}
	merge(saved, proof)
	if str(saved["status"]) == "" {
		if protoStatus != "" {
			saved["status"] = protoStatus
		} else {
			saved["status"] = "passed"
		}
	}
	if str(saved["checked_at"]) == "" {
		saved["checked_at"] = now()
	}
	putMeta(d, "inbound-probe:"+node, string(canonical(saved)))
	return true
}

func probeVerified(d *DB, node M) bool {
	raw := str(d.Value("SELECT value FROM meta WHERE key=?", "inbound-probe:"+str(node["id"])))
	if raw == "" {
		return false
	}
	proof := object([]byte(raw))
	status := str(proof["status"])
	if status == "not_applicable" || status == "not_run" || status == "failed" {
		return false
	}
	return str(proof["checked_at"]) != "" || status == "passed" || boolean(proof["ok"])
}

func grantableEndpoints(d *DB, node M) []Endpoint {
	state := str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", node["id"]))
	if contains([]string{"pending_restart", "pending_sync", "conflict"}, state) {
		return nil
	}
	eps := []Endpoint{}
	for _, endpoint := range decodeEndpoints(node["endpoints_json"]) {
		if !retiringInbound(d, str(node["id"]), endpoint.InboundID) {
			eps = append(eps, endpoint)
		}
	}
	return eps
}

func retiringInbound(d *DB, nodeID, inboundID string) bool {
	return d.One("SELECT 1 FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id WHERE j.node_id=? AND r.inbound_id=? AND j.state<>'completed'", nodeID, inboundID) != nil
}
