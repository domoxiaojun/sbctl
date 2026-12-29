package sbctl

import (
	"sort"
)

func endpointSummary(nodeID, nodeName string, ep Endpoint) M {
	return M{
		"node_id":    nodeID,
		"node_name":  nodeName,
		"inbound_id": ep.InboundID,
		"tag":        ep.Tag,
		"protocol":   ep.Protocol,
		"port":       ep.Port,
	}
}

func sortedEndpointSlice(eps map[string]Endpoint) []Endpoint {
	out := make([]Endpoint, 0, len(eps))
	for _, ep := range eps {
		out = append(out, ep)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].InboundID < out[j].InboundID })
	return out
}

// The preview is derived from actual credentials, not the previous group union:
// group membership may have changed since those credentials were issued.
func grantPreview(d *DB, user string, selection GrantSelection) M {
	u := d.One("SELECT * FROM users WHERE id=?", user)
	if u == nil {
		fail("NOT_FOUND", "用户不存在", 404)
	}
	if integer(u["revision"]) != *selection.Revision {
		fail("STALE_REVISION", "用户状态已变化，请刷新后重试", 409)
	}
	if u["status"] == "disabled" {
		fail("USER_DISABLED", "请先重新启用用户，再调整授权", 409)
	}
	nodeRows, wantedByNode, orderedNodeIDs := resolveSelectionTargets(d, selection.GroupIDs, selection.Endpoints, true)
	activeNodes, pending := map[string]bool{}, map[string]bool{}
	assigned := map[string]bool{}
	credentials := d.Rows("SELECT id,node_id,inbound_id,protocol,generation FROM credentials WHERE user_id=? AND revoked=0 ORDER BY id", user)
	for _, r := range credentials {
		nid := str(r["node_id"])
		activeNodes[nid] = true
		assigned[nid+"/"+str(r["inbound_id"])] = true
	}
	for _, r := range d.Rows("SELECT DISTINCT b.node_id FROM outbox b JOIN operations o ON o.id=b.operation_id WHERE o.user_id=? AND b.state<>'done'", user) {
		pending[str(r["node_id"])] = true
	}

	allNodes := map[string]M{}
	allEndpointsByNode := map[string]map[string]Endpoint{}
	orderedAllNodes := []string{}
	for _, n := range d.Rows("SELECT id,name,endpoints_json FROM nodes ORDER BY id") {
		id := str(n["id"])
		allNodes[id] = n
		orderedAllNodes = append(orderedAllNodes, id)
		epMap := map[string]Endpoint{}
		for _, ep := range decodeEndpoints(n["endpoints_json"]) {
			epMap[ep.InboundID] = ep
		}
		allEndpointsByNode[id] = epMap
	}

	added, retained, removed := []M{}, []M{}, []M{}
	addedEndpoints, retainedEndpoints, removedEndpoints := []M{}, []M{}, []M{}
	bindings := []M{}
	for _, id := range orderedNodeIDs {
		n := nodeRows[id]
		nodeName := str(n["name"])
		item := pick(n, "id", "name")
		wantedEps := sortedEndpointSlice(wantedByNode[id])
		hasAdded := false
		hasRetained := false
		for _, ep := range wantedEps {
			if !assigned[id+"/"+ep.InboundID] {
				hasAdded = true
				addedEndpoints = append(addedEndpoints, endpointSummary(id, nodeName, ep))
			} else {
				hasRetained = true
				retainedEndpoints = append(retainedEndpoints, endpointSummary(id, nodeName, ep))
			}
		}
		if hasAdded {
			added = append(added, item)
		} else if hasRetained {
			retained = append(retained, item)
		}
		binding := pick(n, "id", "endpoints_json", "template_hash", "image_digest")
		binding["eligible"] = wantedEps
		bindings = append(bindings, binding)
	}

	removedNodeSet := map[string]bool{}
	for _, r := range credentials {
		nid := str(r["node_id"])
		iid := str(r["inbound_id"])
		if _, ok := wantedByNode[nid][iid]; !ok {
			removedNodeSet[nid] = true
			nodeName := str(allNodes[nid]["name"])
			ep, ok := allEndpointsByNode[nid][iid]
			if !ok {
				ep = Endpoint{InboundID: iid, Protocol: str(r["protocol"]), Tag: iid}
			}
			removedEndpoints = append(removedEndpoints, endpointSummary(nid, nodeName, ep))
		}
	}
	for _, id := range orderedAllNodes {
		hasWanted := len(wantedByNode[id]) > 0
		if removedNodeSet[id] || (!hasWanted && (activeNodes[id] || pending[id])) {
			removed = append(removed, pick(allNodes[id], "id", "name"))
		}
	}

	groups := []string{}
	for _, r := range d.Rows("SELECT group_id FROM grants WHERE user_id=? ORDER BY group_id", user) {
		groups = append(groups, str(r["group_id"]))
	}
	oldDirect := loadUserDirectGrants(d, user)
	out := M{
		"revision":           u["revision"],
		"group_ids":          selection.GroupIDs,
		"endpoints":          selection.Endpoints,
		"added":              added,
		"retained":           retained,
		"removed":            removed,
		"added_endpoints":    addedEndpoints,
		"retained_endpoints": retainedEndpoints,
		"removed_endpoints":  removedEndpoints,
		"changed":            digest(groups) != digest(selection.GroupIDs) || digest(oldDirect) != digest(selection.Endpoints) || len(added) > 0 || len(removed) > 0 || len(addedEndpoints) > 0 || len(removedEndpoints) > 0,
	}
	out["preview_hash"] = digest(M{"user_id": user, "preview": out, "credentials": credentials, "bindings": bindings})
	return out
}

func (c *Control) PreviewGrants(user string, req GrantSelection) M {
	req.Validate()
	var result M
	transaction(c.Settings.ControlDB, false, func(d *DB) { result = grantPreview(d, user, req) })
	return result
}

func (c *Control) UpdateGrants(actor, key, user string, req UpdateGrants) M {
	req.GrantSelection.Validate()
	reason := EnableUser{req.Revision, req.Reason}
	reason.Validate()
	req.Reason = reason.Reason
	if !hashRE.MatchString(req.PreviewHash) {
		fail("INVALID_REQUEST", "请先预览授权影响，再确认提交", 422)
	}
	path := "/users/" + user + "/grants"
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, req); result != nil {
			return
		}
		preview := grantPreview(d, user, req.GrantSelection)
		if preview["preview_hash"] != req.PreviewHash {
			fail("GRANT_PREVIEW_CHANGED", "节点组或授权状态已变化，请重新预览并确认", 409)
		}
		if preview["changed"] != true {
			fail("GRANT_UNCHANGED", "授权范围没有变化", 409)
		}
		nodeIDs := []string{}
		for _, kind := range []string{"added", "retained", "removed"} {
			for _, n := range preview[kind].([]M) {
				nodeIDs = append(nodeIDs, str(n["id"]))
				if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", n["id"])) > 0 {
					fail("NODE_BUSY", "目标节点正在更新管理配置，请稍后重新预览", 409)
				}
			}
		}
		nodeRows, wantedByNode, orderedNodeIDs := resolveSelectionTargets(d, req.GroupIDs, req.Endpoints, true)
		revokedNodes := map[string]bool{}
		for _, r := range d.Rows("SELECT id,node_id,inbound_id,fingerprint FROM credentials WHERE user_id=? AND revoked=0", user) {
			nid := str(r["node_id"])
			iid := str(r["inbound_id"])
			if _, keep := wantedByNode[nid][iid]; !keep {
				d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", nid, r["fingerprint"], r["id"], now())
				d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE id=?", r["id"])
				revokedNodes[nid] = true
				nodeIDs = append(nodeIDs, nid)
			}
		}
		for _, n := range preview["removed"].([]M) {
			revokedNodes[str(n["id"])] = true
		}
		for _, nid := range orderedNodeIDs {
			node := nodeRows[nid]
			for _, ep := range sortedEndpointSlice(wantedByNode[nid]) {
				if d.One("SELECT 1 FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=? AND revoked=0", user, nid, ep.InboundID) == nil {
					c.credential(d, user, node, ep, nil)
					nodeIDs = append(nodeIDs, nid)
				}
			}
		}
		// The confirmed preview includes all endpoints covered by the new selection.
		d.Exec("DELETE FROM inbound_grant_exclusions WHERE user_id=?", user)
		d.Exec("DELETE FROM grants WHERE user_id=?", user)
		for _, g := range req.GroupIDs {
			d.Exec("INSERT INTO grants VALUES (?,?)", user, g)
		}
		d.Exec("DELETE FROM user_inbound_grants WHERE user_id=?", user)
		for _, ep := range req.Endpoints {
			d.Exec("INSERT INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", user, ep.NodeID, ep.InboundID)
		}
		d.Exec("UPDATE users SET revision=revision+1,status='provisioning' WHERE id=?", user)
		d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", user)
		id := operation(d, "update_grants", user, str(d.Value("SELECT display_name FROM users WHERE id=?", user)), unique(nodeIDs), 10)
		// Removals are scheduled ahead of additions, including across operations.
		for nid := range revokedNodes {
			d.Exec("UPDATE outbox SET priority=100 WHERE operation_id=? AND node_id=?", id, nid)
			msg := "等待撤销访问权限"
			if len(wantedByNode[nid]) > 0 {
				msg = "等待更新节点入口权限"
			}
			d.Exec("UPDATE operation_targets SET message=? WHERE operation_id=? AND node_id=?", msg, id, nid)
		}
		result = M{"operation_id": id}
		c.remember(d, actor, key, path, req, result, 202, false)
		audit(d, actor, "update_grants", user, req.Reason)
	})
	// Publication failure must not roll back or block already durable revocations.
	c.hub().invalidatePublish(user)
	c.RefreshSubscription(user)
	c.hub().NotifyWork()
	return result
}
