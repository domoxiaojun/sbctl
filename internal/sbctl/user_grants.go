package sbctl

import (
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

type GrantSelection struct {
	Revision  *int64          `json:"revision"`
	GroupIDs  []string        `json:"group_ids,omitempty"`
	Endpoints []EndpointGrant `json:"endpoints,omitempty"`
}

func normalizeEndpointGrants(in []EndpointGrant) []EndpointGrant {
	if len(in) == 0 {
		return []EndpointGrant{}
	}
	wildcards := map[string]bool{}
	cleaned := make([]EndpointGrant, 0, len(in))
	for _, item := range in {
		nid := strings.TrimSpace(item.NodeID)
		iid := strings.TrimSpace(item.InboundID)
		if iid == "" {
			iid = "*"
		}
		validIdentity(nid)
		if iid != "*" {
			validIdentity(iid)
		} else {
			wildcards[nid] = true
		}
		cleaned = append(cleaned, EndpointGrant{NodeID: nid, InboundID: iid})
	}
	seen := map[string]bool{}
	out := make([]EndpointGrant, 0, len(cleaned))
	for _, item := range cleaned {
		if wildcards[item.NodeID] && item.InboundID != "*" {
			continue
		}
		k := item.NodeID + "\x00" + item.InboundID
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NodeID != out[j].NodeID {
			return out[i].NodeID < out[j].NodeID
		}
		return out[i].InboundID < out[j].InboundID
	})
	return out
}

func (g *GrantSelection) Validate() {
	if g.Revision == nil || *g.Revision < 0 || len(g.GroupIDs)+len(g.Endpoints) < 1 || len(g.GroupIDs) > 100 || len(g.Endpoints) > 2000 {
		fail("INVALID_REQUEST", "请选择节点组或节点协议并提供当前用户版本；停止全部访问请使用禁用用户", 422)
	}
	for _, id := range g.GroupIDs {
		validIdentity(id)
	}
	g.GroupIDs = unique(g.GroupIDs)
	g.Endpoints = normalizeEndpointGrants(g.Endpoints)
}

type UpdateGrants struct {
	GrantSelection
	Reason      string `json:"reason"`
	PreviewHash string `json:"preview_hash"`
}

func loadUserDirectGrants(d *DB, user string) []EndpointGrant {
	rows := d.Rows("SELECT node_id,inbound_id FROM user_inbound_grants WHERE user_id=? ORDER BY node_id,inbound_id", user)
	out := make([]EndpointGrant, 0, len(rows))
	for _, r := range rows {
		out = append(out, EndpointGrant{NodeID: str(r["node_id"]), InboundID: str(r["inbound_id"])})
	}
	return out
}

func resolveSelectionTargets(d *DB, groupIDs []string, direct []EndpointGrant, strict bool) (map[string]M, map[string]map[string]Endpoint, []string) {
	nodeRows := map[string]M{}
	wantedByNode := map[string]map[string]Endpoint{}
	grantableCache := map[string][]Endpoint{}
	getGrantable := func(nid string, n M) []Endpoint {
		if eps, ok := grantableCache[nid]; ok {
			return eps
		}
		eps := grantableEndpoints(d, n)
		grantableCache[nid] = eps
		return eps
	}
	if len(groupIDs) > 0 {
		for _, n := range groupNodes(d, groupIDs) {
			id := str(n["id"])
			nodeRows[id] = n
			if wantedByNode[id] == nil {
				wantedByNode[id] = map[string]Endpoint{}
			}
			for _, ep := range getGrantable(id, n) {
				wantedByNode[id][ep.InboundID] = ep
			}
		}
	}
	for _, g := range direct {
		n := nodeRows[g.NodeID]
		if n == nil {
			n = d.One("SELECT * FROM nodes WHERE id=?", g.NodeID)
			if n == nil {
				if strict {
					fail("NODE_UNKNOWN", "所选节点不存在: "+g.NodeID, 404)
				}
				continue
			}
			if integer(n["enabled"]) == 0 {
				if strict {
					fail("NODE_DISABLED", "所选节点已暂停，无法授权: "+str(n["name"]), 409)
				}
				continue
			}
			nodeRows[g.NodeID] = n
		}
		if wantedByNode[g.NodeID] == nil {
			wantedByNode[g.NodeID] = map[string]Endpoint{}
		}
		eligible := getGrantable(g.NodeID, n)
		if g.InboundID == "*" {
			if strict && len(eligible) == 0 {
				fail("GRANT_EMPTY", "所选节点暂无可用代理协议入口: "+str(n["name"]), 409)
			}
			for _, ep := range eligible {
				wantedByNode[g.NodeID][ep.InboundID] = ep
			}
			continue
		}
		found := false
		for _, ep := range eligible {
			if ep.InboundID == g.InboundID {
				wantedByNode[g.NodeID][ep.InboundID] = ep
				found = true
				break
			}
		}
		if !found && strict {
			fail("INBOUND_UNKNOWN", "所选协议入口不存在或正在退役: "+g.InboundID, 409)
		}
	}
	ordered := make([]string, 0, len(nodeRows))
	for id := range nodeRows {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	return nodeRows, wantedByNode, ordered
}

func resolveUserSavedTargets(d *DB, user string, strict bool) (map[string]M, map[string]map[string]Endpoint, []string) {
	groups := []string{}
	for _, g := range d.Rows("SELECT group_id FROM grants WHERE user_id=? ORDER BY group_id", user) {
		groups = append(groups, str(g["group_id"]))
	}
	direct := loadUserDirectGrants(d, user)
	if len(groups) == 0 && len(direct) == 0 {
		fail("GRANT_EMPTY", "用户暂无可用节点组或直授节点")
	}
	nodeRows, wantedByNode, ordered := resolveSelectionTargets(d, groups, direct, strict)
	omitDiscoveredGrants(d, user, wantedByNode)
	filtered := make([]string, 0, len(ordered))
	for _, id := range ordered {
		if len(wantedByNode[id]) > 0 {
			filtered = append(filtered, id)
		} else {
			delete(nodeRows, id)
			delete(wantedByNode, id)
		}
	}
	if len(filtered) == 0 {
		fail("GRANT_EMPTY", "所选节点或分组没有通过当前配置验证的授权入口")
	}
	return nodeRows, wantedByNode, filtered
}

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
	}
	nodeEndpoints := func(nid string) map[string]Endpoint {
		if epMap, ok := allEndpointsByNode[nid]; ok {
			return epMap
		}
		epMap := map[string]Endpoint{}
		if n := allNodes[nid]; n != nil {
			for _, ep := range decodeEndpoints(n["endpoints_json"]) {
				epMap[ep.InboundID] = ep
			}
		}
		allEndpointsByNode[nid] = epMap
		return epMap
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
			ep, ok := nodeEndpoints(nid)[iid]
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
	hasRevocation := false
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
				if hasMutatingNodeJob(d, str(n["id"])) {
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
		hasRevocation = len(revokedNodes) > 0
		for _, nid := range orderedNodeIDs {
			node := nodeRows[nid]
			for _, ep := range sortedEndpointSlice(wantedByNode[nid]) {
				if d.One("SELECT 1 FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=? AND revoked=0", user, nid, ep.InboundID) == nil {
					c.credential(d, user, node, ep, nil)
					nodeIDs = append(nodeIDs, nid)
				}
			}
		}
		d.Exec("DELETE FROM grants WHERE user_id=?", user)
		for _, g := range req.GroupIDs {
			d.Exec("INSERT INTO grants VALUES (?,?)", user, g)
		}
		d.Exec("DELETE FROM user_inbound_grants WHERE user_id=?", user)
		d.Exec("DELETE FROM inbound_grant_exclusions WHERE user_id=?", user)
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
	// When only adding unverified grants, the published subscription cannot include them
	// until nodes acknowledge the credentials, so defer subscription refresh to the worker.
	c.hub().invalidatePublish(user)
	if hasRevocation {
		c.RefreshSubscription(user)
	}
	c.hub().NotifyWork()
	return result
}

type UpdateInboundUsersInput struct {
	AddUserIDs    []string `json:"add_user_ids,omitempty"`
	RemoveUserIDs []string `json:"remove_user_ids,omitempty"`
	Reason        string   `json:"reason,omitempty"`
}

func (u *UpdateInboundUsersInput) Validate() {
	if len(u.AddUserIDs)+len(u.RemoveUserIDs) < 1 || len(u.AddUserIDs) > 200 || len(u.RemoveUserIDs) > 200 {
		fail("INVALID_REQUEST", "请至少选择一位需要添加或移除的用户（单次最多 200 位）", 422)
	}
	for _, id := range u.AddUserIDs {
		validIdentity(id)
	}
	for _, id := range u.RemoveUserIDs {
		validIdentity(id)
	}
	u.AddUserIDs = unique(u.AddUserIDs)
	u.RemoveUserIDs = unique(u.RemoveUserIDs)
	addSet := map[string]bool{}
	for _, id := range u.AddUserIDs {
		addSet[id] = true
	}
	for _, id := range u.RemoveUserIDs {
		if addSet[id] {
			fail("INVALID_REQUEST", "同一用户不能同时出现在添加和移除列表中", 422)
		}
	}
	u.Reason = validateLifecycleReason(u.Reason, "在协议入口调整授权用户")
}

// UpdateInboundUsers directly adds or removes users on a specific managed
// inbound of a node. When removing a user whose access to the inbound came from
// a group or whole-node grant, the user's remaining access from that group or
// node is materialized into explicit per-inbound grants so unrelated protocols
// and nodes remain undisturbed.
func (c *Control) UpdateInboundUsers(actor, key, nodeID, inboundID string, req UpdateInboundUsersInput) M {
	validIdentity(nodeID)
	validIdentity(inboundID)
	req.Validate()
	path := "/nodes/" + nodeID + "/inbounds/" + inboundID + "/users"
	var out M
	var affected []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		node := d.One("SELECT * FROM nodes WHERE id=?", nodeID)
		if node == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		if integer(node["enabled"]) == 0 {
			fail("NODE_DISABLED", "节点已暂停，请先恢复启用再管理协议用户", 409)
		}
		if hasMutatingNodeJob(d, nodeID) {
			fail("NODE_BUSY", "目标节点正在更新管理配置，请稍后再试", 409)
		}
		var targetEndpoint *Endpoint
		for _, ep := range grantableEndpoints(d, node) {
			if ep.InboundID == inboundID {
				copyEp := ep
				targetEndpoint = &copyEp
				break
			}
		}
		if targetEndpoint == nil {
			fail("INBOUND_NOT_GRANTABLE", "该协议入口暂不可授权、不存在或正在退役", 409)
		}

		opIDs := []string{}
		addedCount := 0
		removedCount := 0

		for _, uid := range req.AddUserIDs {
			u := d.One("SELECT u.*,m.archived_at FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE u.id=?", uid)
			if u == nil {
				fail("NOT_FOUND", "用户不存在: "+uid, 404)
			}
			if u["archived_at"] != nil {
				fail("USER_ARCHIVED", "用户已归档，无法授权: "+str(u["display_name"]), 409)
			}
			if str(u["status"]) == "disabled" {
				fail("USER_DISABLED", "用户已禁用，请先重新启用后再授权: "+str(u["display_name"]), 409)
			}
			// Record direct grant unless already covered by a whole-node wildcard.
			d.Exec("DELETE FROM inbound_grant_exclusions WHERE user_id=? AND node_id=? AND inbound_id=?", uid, nodeID, inboundID)
			if d.One("SELECT 1 FROM user_inbound_grants WHERE user_id=? AND node_id=? AND inbound_id='*'", uid, nodeID) == nil {
				d.Exec("INSERT OR IGNORE INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, nodeID, inboundID)
			}
			if d.One("SELECT 1 FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=? AND revoked=0", uid, nodeID, inboundID) == nil {
				c.credential(d, uid, node, *targetEndpoint, nil)
				d.Exec("UPDATE users SET revision=revision+1,status='provisioning' WHERE id=?", uid)
				d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
				opID := operation(d, "update_grants", uid, str(u["display_name"]), []string{nodeID}, 10)
				opIDs = append(opIDs, opID)
				affected = append(affected, uid)
				addedCount++
				audit(d, actor, "update_grants", uid, fmt.Sprintf("%s（新增 %s / %s）", req.Reason, str(node["name"]), targetEndpoint.Tag))
			}
		}

		for _, uid := range req.RemoveUserIDs {
			u := d.One("SELECT * FROM users WHERE id=?", uid)
			if u == nil {
				fail("NOT_FOUND", "用户不存在: "+uid, 404)
			}
			coveringGroups := d.Rows("SELECT g.group_id FROM grants g JOIN group_nodes gn ON gn.group_id=g.group_id WHERE g.user_id=? AND gn.node_id=?", uid, nodeID)
			hasWildcard := d.One("SELECT 1 FROM user_inbound_grants WHERE user_id=? AND node_id=? AND inbound_id='*'", uid, nodeID) != nil
			if len(coveringGroups) > 0 || hasWildcard {
				// Materialize covering group / wildcard grants into explicit direct grants for all
				// other nodes in those groups (including paused/syncing nodes) and all other active
				// inbounds on this node, while dropping only the target inbound.
				for _, cg := range coveringGroups {
					gid := str(cg["group_id"])
					for _, gn := range d.Rows("SELECT node_id FROM group_nodes WHERE group_id=?", gid) {
						otherNode := str(gn["node_id"])
						if otherNode == "" || otherNode == nodeID {
							continue
						}
						d.Exec("INSERT OR IGNORE INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,'*')", uid, otherNode)
					}
					d.Exec("DELETE FROM grants WHERE user_id=? AND group_id=?", uid, gid)
				}
				if hasWildcard {
					d.Exec("DELETE FROM user_inbound_grants WHERE user_id=? AND node_id=? AND inbound_id='*'", uid, nodeID)
				}
				for _, ep := range decodeEndpoints(node["endpoints_json"]) {
					if ep.InboundID == "" || ep.InboundID == inboundID {
						continue
					}
					if d.One("SELECT 1 FROM inbound_grant_exclusions WHERE node_id=? AND user_id=? AND inbound_id=?", nodeID, uid, ep.InboundID) != nil {
						continue
					}
					d.Exec("INSERT OR IGNORE INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, nodeID, ep.InboundID)
				}
			}
			d.Exec("DELETE FROM user_inbound_grants WHERE user_id=? AND node_id=? AND inbound_id=?", uid, nodeID, inboundID)

			creds := d.Rows("SELECT id,fingerprint FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=? AND revoked=0", uid, nodeID, inboundID)
			if len(creds) > 0 {
				for _, cr := range creds {
					d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", nodeID, cr["fingerprint"], cr["id"], now())
					d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE id=?", cr["id"])
				}
				if str(u["status"]) != "disabled" {
					d.Exec("UPDATE users SET revision=revision+1,status='provisioning' WHERE id=?", uid)
					d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
				}
				opID := operation(d, "update_grants", uid, str(u["display_name"]), []string{nodeID}, 100)
				d.Exec("UPDATE operation_targets SET message='等待撤销该协议入口权限' WHERE operation_id=? AND node_id=?", opID, nodeID)
				opIDs = append(opIDs, opID)
				affected = append(affected, uid)
				removedCount++
				audit(d, actor, "update_grants", uid, fmt.Sprintf("%s（移除 %s / %s）", req.Reason, str(node["name"]), targetEndpoint.Tag))
			}
		}

		out = M{
			"node_id":       nodeID,
			"inbound_id":    inboundID,
			"added_users":   addedCount,
			"removed_users": removedCount,
			"operation_ids": opIDs,
		}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "update_inbound_users", nodeID, fmt.Sprintf("入口 %s 新增 %d 位、移除 %d 位用户", targetEndpoint.Tag, addedCount, removedCount))
	})
	if !replayed {
		c.refreshAffectedUsers(unique(affected))
	}
	return out
}

type publishSharedContext struct {
	routes        map[string]M
	namingMode    string
	rulePreset    string
	customRules   string
	nodeOrder     string
	isolatedNodes map[string]bool
	nodeLatencies map[string]int64
	nodeEndpoints map[string][]M
}

type preRenderedPublication struct {
	tokenHash   string
	stateSig    string
	rev         int64
	filesDigest string
	files       map[string]string
	entries     []M
	needsWrite  bool
}

func publishStateSigFromRows(rows []M, ctx *publishSharedContext) string {
	creds := make([]M, 0, len(rows))
	for _, r := range rows {
		creds = append(creds, M{
			"id":          r["id"],
			"node_id":     r["node_id"],
			"inbound_id":  r["inbound_id"],
			"verified":    r["verified_revision"],
			"secret":      r["secret_ciphertext"],
			"node_name":   r["node_name"],
			"node_region": r["node_region"],
			"public_host": r["public_host"],
			"public_ipv4": r["public_ipv4"],
			"public_ipv6": r["public_ipv6"],
			"addr_mode":   r["subscription_address_mode"],
			"endpoints":   r["endpoints_json"],
		})
	}
	return digest(M{
		"creds":     creds,
		"naming":    ctx.namingMode,
		"preset":    ctx.rulePreset,
		"rules":     ctx.customRules,
		"order":     ctx.nodeOrder,
		"isolated":  ctx.isolatedNodes,
		"routes":    ctx.routes,
		"latencies": ctx.nodeLatencies,
	})
}

func loadVerifiedPublishCredRows(d *DB, uid any) []M {
	return d.Rows("SELECT c.*,n.name AS node_name,n.region AS node_region,n.public_host,n.public_ipv4,n.public_ipv6,n.subscription_address_mode,n.endpoints_json FROM credentials c JOIN nodes n ON n.id=c.node_id WHERE c.user_id=? AND c.revoked=0 AND c.verified_revision IS NOT NULL ORDER BY c.node_id,c.inbound_id", uid)
}

func loadNodeMinLatenciesTx(d *DB) map[string]int64 {
	out := map[string]int64{}
	for _, pr := range d.Rows("SELECT key,value FROM meta WHERE key >= 'endpoint-probe:' AND key < 'endpoint-probe;'") {
		nid := strings.TrimPrefix(str(pr["key"]), "endpoint-probe:")
		if nid == "" {
			continue
		}
		_ = Attempt(func() {
			doc := objectTrusted([]byte(str(pr["value"])))
			var best int64 = -1
			for _, raw := range array(doc["entries"]) {
				e := mapping(raw)
				if boolean(e["reachable"]) && e["latency_ms"] != nil {
					ms := integer(e["latency_ms"])
					if ms >= 0 && (best < 0 || ms < best) {
						best = ms
					}
				}
			}
			if best >= 0 {
				out[nid] = best
			}
		})
	}
	return out
}

func sortSubscriptionEndpoints(eps []M, order string, latencies map[string]int64) {
	if order == "" || order == "default" || len(eps) <= 1 {
		return
	}
	sort.SliceStable(eps, func(i, j int) bool {
		a, b := eps[i], eps[j]
		if order == "latency" {
			la, okA := latencies[str(a["node_id"])]
			lb, okB := latencies[str(b["node_id"])]
			if okA != okB {
				return okA
			}
			if okA && la != lb {
				return la < lb
			}
		}
		ra, rb := strings.ToLower(str(a["region"])), strings.ToLower(str(b["region"]))
		if ra != rb {
			return ra < rb
		}
		na, nb := strings.ToLower(str(a["node_name"])), strings.ToLower(str(b["node_name"]))
		if na != nb {
			return na < nb
		}
		return str(a["inbound_id"]) < str(b["inbound_id"])
	})
}

func loadPublishSharedContext(d *DB) *publishSharedContext {
	routes := map[string]M{}
	for _, rt := range d.Rows("SELECT node_id,inbound_id,route_label,server_override,port_override FROM node_subscription_routes") {
		routes[str(rt["node_id"])+"\x00"+str(rt["inbound_id"])] = rt
	}
	isolated := map[string]bool{}
	if loadFailoverPolicyTx(d).Enabled {
		for nid := range loadIsolatedNodesTx(d) {
			isolated[nid] = true
		}
	}
	return &publishSharedContext{
		routes:        routes,
		namingMode:    subscriptionNamingMode(d),
		rulePreset:    subscriptionRulePreset(d),
		customRules:   subscriptionCustomRules(d),
		nodeOrder:     subscriptionNodeOrder(d),
		isolatedNodes: isolated,
		nodeLatencies: loadNodeMinLatenciesTx(d),
		nodeEndpoints: map[string][]M{},
	}
}

func (c *Control) preparePublishUserOutsideTx(d *DB, u M, live M, ctx *publishSharedContext) *preRenderedPublication {
	if ctx == nil {
		ctx = loadPublishSharedContext(d)
	}
	tokenHash := str(u["token_hash"])
	rows := loadVerifiedPublishCredRows(d, u["id"])
	stateSig := publishStateSigFromRows(rows, ctx)
	eps := []M{}
	for _, r := range rows {
		if ctx.isolatedNodes[str(r["node_id"])] {
			continue
		}
		if e := subscriptionEndpointWithCache(r, ctx.nodeEndpoints); e != nil {
			secret := mapping(c.Vault.Decrypt(str(r["secret_ciphertext"])))
			ep := merge(e, pick(secret, "password", "uuid"))
			ep["naming_mode"] = ctx.namingMode
			ep["region"] = str(r["node_region"])
			if ms, ok := ctx.nodeLatencies[str(r["node_id"])]; ok {
				ep["latency_ms"] = ms
			}
			nid, iid := str(ep["node_id"]), str(ep["inbound_id"])
			rt := ctx.routes[nid+"\x00"+iid]
			if rt == nil {
				rt = ctx.routes[nid+"\x00*"]
			}
			if rt == nil {
				rt = ctx.routes[nid+"\x00"]
			}
			eps = append(eps, expandSubscriptionEndpoints(ep, r, rt)...)
		}
	}
	if len(eps) == 0 {
		return nil
	}
	sortSubscriptionEndpoints(eps, ctx.nodeOrder, ctx.nodeLatencies)
	files, entries := renderSubscriptions(eps, ctx.rulePreset, ctx.customRules)
	filesDigest := digest(M{"files": files})
	rev := integer(u["publish_revision"])
	liveRev := integer(live["revision"])
	liveFilesMatch := digest(live["files"]) == digest(publicationManifest(files))
	pubDirOK := liveRev > 0 && exists(filepath.Join(c.Public.Root, "data", tokenHash, fmt.Sprint(liveRev)))
	needsPublish := u["state"] != "published" || liveRev != rev || !liveFilesMatch || !pubDirOK
	if !needsPublish && d.Value("SELECT 1 FROM subscription_publications WHERE user_id=? AND revision=?", str(u["id"]), rev) == nil {
		needsPublish = !liveFilesMatch
	}
	nextRev := rev
	if needsPublish {
		nextRev = max(rev, liveRev) + 1
	}
	return &preRenderedPublication{
		tokenHash:   tokenHash,
		stateSig:    stateSig,
		rev:         nextRev,
		filesDigest: filesDigest,
		files:       files,
		entries:     entries,
		needsWrite:  needsPublish,
	}
}

// Stage index mutations only after the user's SQL changes have succeeded.
// The caller must flush the index before committing the enclosing transaction.
func (c *Control) publishUserWithBatch(d *DB, u M, batch *PublicIndexBatch, usage ...map[string]UserQuotaView) func() {
	return c.publishUserWithBatchContext(d, u, batch, nil, nil, usage...)
}

func (c *Control) publishUserWithBatchContext(d *DB, u M, batch *PublicIndexBatch, ctx *publishSharedContext, pre *preRenderedPublication, usage ...map[string]UserQuotaView) func() {
	tokenHash := str(u["token_hash"])
	live := batch.CurrentEntry(tokenHash)
	uid := str(u["id"])
	var files map[string]string
	var entries []M
	var filesDigest string
	preWritten := false
	if ctx == nil {
		ctx = loadPublishSharedContext(d)
	}
	rows := loadVerifiedPublishCredRows(d, u["id"])
	if pre != nil && pre.tokenHash == tokenHash && pre.stateSig != "" && pre.stateSig == publishStateSigFromRows(rows, ctx) {
		files = pre.files
		entries = pre.entries
		filesDigest = pre.filesDigest
		preWritten = pre.needsWrite
	} else {
		eps := []M{}
		for _, r := range rows {
			if ctx.isolatedNodes[str(r["node_id"])] {
				continue
			}
			if e := subscriptionEndpointWithCache(r, ctx.nodeEndpoints); e != nil {
				secret := mapping(c.Vault.Decrypt(str(r["secret_ciphertext"])))
				ep := merge(e, pick(secret, "password", "uuid"))
				ep["naming_mode"] = ctx.namingMode
				ep["region"] = str(r["node_region"])
				if ms, ok := ctx.nodeLatencies[str(r["node_id"])]; ok {
					ep["latency_ms"] = ms
				}
				nid, iid := str(ep["node_id"]), str(ep["inbound_id"])
				rt := ctx.routes[nid+"\x00"+iid]
				if rt == nil {
					rt = ctx.routes[nid+"\x00*"]
				}
				if rt == nil {
					rt = ctx.routes[nid+"\x00"]
				}
				eps = append(eps, expandSubscriptionEndpoints(ep, r, rt)...)
			}
		}
		if len(eps) == 0 {
			if d.One("SELECT 1 FROM credentials WHERE user_id=? AND revoked=0 LIMIT 1", uid) == nil {
				d.Exec("UPDATE subscriptions SET state='revoked' WHERE user_id=?", uid)
				d.Exec("UPDATE users SET status='active' WHERE id=? AND status='provisioning'", uid)
			} else {
				d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
			}
			c.withdrawPublicationWithBatch(d, uid, u, live, batch)
			return nil
		}
		sortSubscriptionEndpoints(eps, ctx.nodeOrder, ctx.nodeLatencies)
		files, entries = renderSubscriptions(eps, ctx.rulePreset, ctx.customRules)
		filesDigest = digest(M{"files": files})
	}
	mgmt := d.One("SELECT expires_at,quota_limit_bytes,quota_reset_day FROM user_management WHERE user_id=?", uid)
	pendingNodes := integer(d.Value("SELECT COUNT(DISTINCT node_id) FROM credentials WHERE user_id=? AND revoked=0 AND verified_revision IS NULL", uid))
	portalMeta := M{
		"name":          str(u["display_name"]),
		"reset_day":     integer(mgmt["quota_reset_day"]),
		"pending_nodes": pendingNodes,
	}
	var qView UserQuotaView
	totalsOK := false
	if len(usage) > 0 && usage[0] != nil {
		prefetched := usage[0][uid]
		// Only raw monotonic counters survive the wait for publication. A quota
		// reset or edit may have committed since the cached view was computed.
		raw := rawManagedTraffic{Upload: prefetched.RawUpload, Download: prefetched.RawDownload}
		qView = computeUserQuotaView(raw, loadUserQuotaBaselines(d, uid)[uid], str(mgmt["quota_limit_bytes"]))
		totalsOK = true
	} else {
		rawTotals, err := loadManagedUserTotals(c.Settings.TrafficDB)
		if err == nil {
			qView = computeUserQuotaView(rawTotals[uid], loadUserQuotaBaselines(d, uid)[uid], str(mgmt["quota_limit_bytes"]))
			totalsOK = true
		}
	}
	var userinfo string
	if totalsOK {
		userinfo = buildSubscriptionUserinfo(qView, mgmt)
	} else {
		// Preserve previously published upload/download counters if traffic.db is temporarily unreadable.
		prevUp, prevDown, _, _ := parseSubscriptionUserinfo(str(live["userinfo"]))
		var preserved rawManagedTraffic
		if prevUp != "" || prevDown != "" {
			_ = Attempt(func() {
				preserved = rawManagedTraffic{Upload: bytesInt(prevUp), Download: bytesInt(prevDown)}
			})
		}
		userinfo = buildSubscriptionUserinfo(computeUserQuotaView(preserved, userQuotaBaseline{}, str(mgmt["quota_limit_bytes"])), mgmt)
	}

	prev := d.Value("SELECT value FROM meta WHERE key=?", "publication:"+uid)
	rev := integer(u["publish_revision"])
	liveRev := integer(live["revision"])
	liveFilesMatch := digest(live["files"]) == digest(publicationManifest(files))
	pubDirOK := liveRev > 0 && exists(filepath.Join(c.Public.Root, "data", tokenHash, fmt.Sprint(liveRev)))
	needsPublish := u["state"] != "published" || liveRev != rev || !liveFilesMatch || !pubDirOK
	if !needsPublish && d.Value("SELECT 1 FROM subscription_publications WHERE user_id=? AND revision=?", uid, rev) == nil {
		// Adopt a legacy release only if all public file digests match. A mismatch needs a new release.
		needsPublish = !liveFilesMatch
		if !needsPublish {
			recordPublication(d, uid, rev, u["generation"], "published", nil, entries)
		}
	}
	var stage func()
	if needsPublish {
		rev = max(rev, liveRev) + 1
		// Prepare immutable files without changing the live index. Skip disk
		// rewrite when already prepared outside the write transaction for the same rev.
		if !preWritten || pre.rev != rev {
			c.Public.PreparePublishFiles(tokenHash, rev, files)
		}
		recordPublication(d, uid, rev, u["generation"], "published", now(), entries)
		d.Exec("UPDATE subscriptions SET state='published',publish_revision=? WHERE user_id=?", rev, uid)
		putMeta(d, "publication:"+uid, filesDigest)
		putMeta(d, "userinfo_sync:"+uid, now())
		stage = func() { batch.StageSet(tokenHash, rev, files, userinfo, portalMeta) }
	} else {
		if str(prev) != filesDigest {
			putMeta(d, "publication:"+uid, filesDigest)
		}
		syncUI := shouldSyncUserinfo(d, uid, str(live["userinfo"]), userinfo)
		syncPortal := digest(live["portal"]) != digest(portalMeta)
		if syncUI {
			putMeta(d, "userinfo_sync:"+uid, now())
		}
		if syncUI || syncPortal {
			stage = func() {
				if syncUI {
					batch.StageUserinfo(tokenHash, userinfo)
				}
				if syncPortal {
					batch.StagePortal(tokenHash, portalMeta)
				}
			}
		}
	}
	d.Exec("UPDATE users SET status='active' WHERE id=? AND status='provisioning'", uid)
	d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+uid)
	return stage
}

func (c *Control) RefreshSubscription(user string) {
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	err := Attempt(func() {
		unlock := c.Public.Lock()
		defer unlock()
		batch := c.Public.NewIndexBatch()
		// Pre-render and write immutable subscription files outside the control.db write
		// transaction to keep SQLite write lock hold time minimal.
		var sharedCtx *publishSharedContext
		var pre *preRenderedPublication
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			u := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", user)
			if u != nil {
				sharedCtx = loadPublishSharedContext(d)
				pre = c.preparePublishUserOutsideTx(d, u, batch.CurrentEntry(str(u["token_hash"])), sharedCtx)
			}
		})
		if pre != nil && pre.needsWrite {
			c.Public.PreparePublishFiles(pre.tokenHash, pre.rev, pre.files)
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			u := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", user)
			if u != nil {
				var usage map[string]UserQuotaView
				if totalsErr == nil {
					mgmt := d.One("SELECT expires_at,quota_limit_bytes FROM user_management WHERE user_id=?", user)
					base := loadUserQuotaBaselines(d, user)[user]
					usage = map[string]UserQuotaView{user: computeUserQuotaView(rawTotals[user], base, str(mgmt["quota_limit_bytes"]))}
				}
				if stage := c.publishUserWithBatchContext(d, u, batch, nil, pre, usage); stage != nil {
					stage()
				}
				batch.Commit()
			}
		})
	})
	if err != nil {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			alert(d, "subscription:"+user, "订阅更新待重试", "授权意图已保存，订阅更新失败；旧内容可能仍可读取，节点撤销独立执行", "high", nil)
		})
	}
}

func (c *Control) refreshAffectedUsers(affected []string) {
	if len(affected) > 0 {
		if len(affected) <= 10 {
			for _, uid := range affected {
				c.hub().invalidatePublish(uid)
				c.RefreshSubscription(uid)
			}
		} else {
			c.hub().invalidatePublish("")
		}
	}
	c.hub().NotifyWork()
}

func parseGrantGroups(value string) []string { return strings.Split(value, ",") }

type BatchUserGrantsInput struct {
	UserIDs   []string        `json:"user_ids"`
	Mode      string          `json:"mode"`
	GroupIDs  []string        `json:"group_ids,omitempty"`
	Endpoints []EndpointGrant `json:"endpoints,omitempty"`
	Reason    string          `json:"reason,omitempty"`
}

func (b *BatchUserGrantsInput) Validate() {
	if len(b.UserIDs) < 1 || len(b.UserIDs) > 100 {
		fail("INVALID_REQUEST", "每次批量调整授权请选择 1 至 100 位用户", 422)
	}
	for _, id := range b.UserIDs {
		validIdentity(id)
	}
	b.UserIDs = unique(b.UserIDs)
	b.Mode = strings.TrimSpace(b.Mode)
	if !contains([]string{"add", "remove", "replace"}, b.Mode) {
		fail("INVALID_REQUEST", "批量授权模式必须为 add、remove 或 replace", 422)
	}
	if len(b.GroupIDs)+len(b.Endpoints) < 1 || len(b.GroupIDs) > 100 || len(b.Endpoints) > 2000 {
		fail("INVALID_REQUEST", "请至少选择一个节点组或具体节点/协议", 422)
	}
	for _, id := range b.GroupIDs {
		validIdentity(id)
	}
	b.GroupIDs = unique(b.GroupIDs)
	b.Endpoints = normalizeEndpointGrants(b.Endpoints)
	b.Reason = validateLifecycleReason(b.Reason, "批量调整用户授权")
}

func subtractEndpointGrants(current, toRemove []EndpointGrant) []EndpointGrant {
	if len(current) == 0 || len(toRemove) == 0 {
		return current
	}
	removeWildcard := map[string]bool{}
	removeExact := map[string]bool{}
	for _, ep := range toRemove {
		if ep.InboundID == "*" {
			removeWildcard[ep.NodeID] = true
		} else {
			removeExact[ep.NodeID+"\x00"+ep.InboundID] = true
		}
	}
	out := make([]EndpointGrant, 0, len(current))
	for _, ep := range current {
		if removeWildcard[ep.NodeID] {
			continue
		}
		if ep.InboundID != "*" && removeExact[ep.NodeID+"\x00"+ep.InboundID] {
			continue
		}
		out = append(out, ep)
	}
	return normalizeEndpointGrants(out)
}

func (c *Control) BatchUpdateGrants(actor, key string, req BatchUserGrantsInput) M {
	req.Validate()
	path := "/users/batch-grants"
	var out M
	var affected []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		// Pre-validate requested groups/endpoints for add & replace modes.
		if req.Mode != "remove" {
			resolveSelectionTargets(d, req.GroupIDs, req.Endpoints, true)
		}

		updated := 0
		unchanged := 0
		skipped := []M{}
		opIDs := []string{}

		for _, uid := range req.UserIDs {
			u := d.One("SELECT u.*,m.archived_at FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE u.id=?", uid)
			if u == nil {
				fail("NOT_FOUND", "用户不存在: "+uid, 404)
			}
			displayName := str(u["display_name"])
			if u["archived_at"] != nil || str(u["status"]) == "disabled" {
				skipped = append(skipped, M{
					"user_id":      uid,
					"display_name": displayName,
					"reason":       "用户已禁用或已归档，未调整授权",
				})
				continue
			}

			curGroups := []string{}
			for _, g := range d.Rows("SELECT group_id FROM grants WHERE user_id=? ORDER BY group_id", uid) {
				curGroups = append(curGroups, str(g["group_id"]))
			}
			curDirect := loadUserDirectGrants(d, uid)

			var nextGroups []string
			var nextDirect []EndpointGrant
			switch req.Mode {
			case "add":
				nextGroups = unique(append(append([]string{}, curGroups...), req.GroupIDs...))
				nextDirect = normalizeEndpointGrants(append(append([]EndpointGrant{}, curDirect...), req.Endpoints...))
			case "remove":
				rmGroupSet := map[string]bool{}
				for _, gid := range req.GroupIDs {
					rmGroupSet[gid] = true
				}
				rmNodeSet := map[string]bool{}
				for _, ep := range req.Endpoints {
					if ep.NodeID != "" {
						rmNodeSet[ep.NodeID] = true
					}
				}
				expandedDirect := append([]EndpointGrant{}, curDirect...)
				for _, gid := range curGroups {
					if rmGroupSet[gid] {
						continue
					}
					if len(rmNodeSet) > 0 {
						// Check if this retained group covers any node targeted by endpoint removal;
						// if so, materialize the group into explicit wildcard node grants so endpoint
						// subtraction works cleanly without losing access on unaffected group nodes.
						groupNodes := d.Rows("SELECT node_id FROM group_nodes WHERE group_id=?", gid)
						coversRemoved := false
						for _, gn := range groupNodes {
							if rmNodeSet[str(gn["node_id"])] {
								coversRemoved = true
								break
							}
						}
						if coversRemoved {
							for _, gn := range groupNodes {
								nid := str(gn["node_id"])
								if nid != "" {
									expandedDirect = append(expandedDirect, EndpointGrant{NodeID: nid, InboundID: "*"})
								}
							}
							continue
						}
					}
					nextGroups = append(nextGroups, gid)
				}
				nextGroups = unique(nextGroups)

				// If removing specific inbounds on a node that currently has a wildcard "*" grant,
				// expand "*" into that node's active inbounds before subtracting.
				rmExactByNode := map[string]bool{}
				rmWildcardByNode := map[string]bool{}
				for _, ep := range req.Endpoints {
					if ep.InboundID == "*" {
						rmWildcardByNode[ep.NodeID] = true
					} else if ep.NodeID != "" {
						rmExactByNode[ep.NodeID] = true
					}
				}
				excludedByNode := map[string]map[string]bool{}
				for _, er := range d.Rows("SELECT node_id,inbound_id FROM inbound_grant_exclusions WHERE user_id=?", uid) {
					nid, iid := str(er["node_id"]), str(er["inbound_id"])
					if excludedByNode[nid] == nil {
						excludedByNode[nid] = map[string]bool{}
					}
					excludedByNode[nid][iid] = true
				}
				materialized := make([]EndpointGrant, 0, len(expandedDirect))
				for _, ep := range normalizeEndpointGrants(expandedDirect) {
					if ep.InboundID == "*" && rmExactByNode[ep.NodeID] && !rmWildcardByNode[ep.NodeID] {
						nRow := d.One("SELECT endpoints_json FROM nodes WHERE id=?", ep.NodeID)
						if nRow != nil {
							for _, nodeEp := range decodeEndpoints(nRow["endpoints_json"]) {
								if nodeEp.InboundID != "" && !retiringInbound(d, ep.NodeID, nodeEp.InboundID) && !excludedByNode[ep.NodeID][nodeEp.InboundID] {
									materialized = append(materialized, EndpointGrant{NodeID: ep.NodeID, InboundID: nodeEp.InboundID})
								}
							}
							continue
						}
					}
					materialized = append(materialized, ep)
				}
				nextDirect = subtractEndpointGrants(materialized, req.Endpoints)
				if len(nextGroups) == 0 && len(nextDirect) == 0 {
					skipped = append(skipped, M{
						"user_id":      uid,
						"display_name": displayName,
						"reason":       "移除后将无剩余可用授权，停止全部访问请改用禁用用户",
					})
					continue
				}
			case "replace":
				nextGroups = append([]string{}, req.GroupIDs...)
				nextDirect = append([]EndpointGrant{}, req.Endpoints...)
			}

			strictTargets := req.Mode != "remove"
			nodeRows, wantedByNode, orderedNodeIDs := resolveSelectionTargets(d, nextGroups, nextDirect, strictTargets)
			if req.Mode != "replace" {
				// Preserve discovered-inbound exclusions for untouched grants; only lift exclusions
				// on endpoints explicitly added in "add" mode.
				explicitAddNode := map[string]bool{}
				explicitAddInbound := map[string]bool{}
				if req.Mode == "add" {
					for _, ep := range req.Endpoints {
						if ep.InboundID == "*" {
							explicitAddNode[ep.NodeID] = true
						} else if ep.NodeID != "" && ep.InboundID != "" {
							explicitAddInbound[ep.NodeID+"\x00"+ep.InboundID] = true
						}
					}
				}
				for _, er := range d.Rows("SELECT node_id,inbound_id FROM inbound_grant_exclusions WHERE user_id=?", uid) {
					nid, iid := str(er["node_id"]), str(er["inbound_id"])
					if explicitAddNode[nid] || explicitAddInbound[nid+"\x00"+iid] {
						continue
					}
					if m := wantedByNode[nid]; m != nil {
						delete(m, iid)
					}
				}
				filteredNodes := make([]string, 0, len(orderedNodeIDs))
				for _, nid := range orderedNodeIDs {
					if len(wantedByNode[nid]) > 0 {
						filteredNodes = append(filteredNodes, nid)
					} else {
						delete(nodeRows, nid)
						delete(wantedByNode, nid)
					}
				}
				orderedNodeIDs = filteredNodes
			}
			if len(orderedNodeIDs) == 0 {
				skipped = append(skipped, M{
					"user_id":      uid,
					"display_name": displayName,
					"reason":       "目标授权范围内暂无可用代理入口",
				})
				continue
			}

			activeCreds := d.Rows("SELECT id,node_id,inbound_id,fingerprint FROM credentials WHERE user_id=? AND revoked=0", uid)
			assigned := map[string]bool{}
			for _, r := range activeCreds {
				assigned[str(r["node_id"])+"/"+str(r["inbound_id"])] = true
			}

			revokedNodes := map[string]bool{}
			addedNodes := map[string]bool{}
			toRevoke := []M{}
			for _, r := range activeCreds {
				nid := str(r["node_id"])
				iid := str(r["inbound_id"])
				if _, keep := wantedByNode[nid][iid]; !keep {
					toRevoke = append(toRevoke, r)
					revokedNodes[nid] = true
				}
			}
			for _, nid := range orderedNodeIDs {
				for _, ep := range sortedEndpointSlice(wantedByNode[nid]) {
					if !assigned[nid+"/"+ep.InboundID] {
						addedNodes[nid] = true
					}
				}
			}

			grantsSame := digest(curGroups) == digest(nextGroups) && digest(curDirect) == digest(nextDirect)
			if grantsSame && len(toRevoke) == 0 && len(addedNodes) == 0 {
				unchanged++
				continue
			}

			touchedSet := map[string]bool{}
			for nid := range revokedNodes {
				touchedSet[nid] = true
			}
			for nid := range addedNodes {
				touchedSet[nid] = true
			}
			for _, nid := range orderedNodeIDs {
				if hasMutatingNodeJob(d, nid) {
					fail("NODE_BUSY", "目标节点正在更新管理配置，请稍后重试", 409)
				}
			}
			for nid := range touchedSet {
				if hasMutatingNodeJob(d, nid) {
					fail("NODE_BUSY", "目标节点正在更新管理配置，请稍后重试", 409)
				}
			}

			for _, r := range toRevoke {
				d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", r["node_id"], r["fingerprint"], r["id"], now())
				d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE id=?", r["id"])
			}
			for _, nid := range orderedNodeIDs {
				node := nodeRows[nid]
				for _, ep := range sortedEndpointSlice(wantedByNode[nid]) {
					if !assigned[nid+"/"+ep.InboundID] {
						c.credential(d, uid, node, ep, nil)
					}
				}
			}

			d.Exec("DELETE FROM grants WHERE user_id=?", uid)
			for _, g := range nextGroups {
				d.Exec("INSERT INTO grants VALUES (?,?)", uid, g)
			}
			d.Exec("DELETE FROM user_inbound_grants WHERE user_id=?", uid)
			switch req.Mode {
			case "replace":
				d.Exec("DELETE FROM inbound_grant_exclusions WHERE user_id=?", uid)
			case "add":
				for _, ep := range req.Endpoints {
					if ep.InboundID == "*" {
						d.Exec("DELETE FROM inbound_grant_exclusions WHERE user_id=? AND node_id=?", uid, ep.NodeID)
					} else if ep.NodeID != "" && ep.InboundID != "" {
						d.Exec("DELETE FROM inbound_grant_exclusions WHERE user_id=? AND node_id=? AND inbound_id=?", uid, ep.NodeID, ep.InboundID)
					}
				}
			}
			for _, ep := range nextDirect {
				d.Exec("INSERT INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, ep.NodeID, ep.InboundID)
			}

			touched := make([]string, 0, len(touchedSet))
			for nid := range touchedSet {
				touched = append(touched, nid)
			}
			sort.Strings(touched)
			if len(touched) == 0 {
				touched = orderedNodeIDs
			}

			d.Exec("UPDATE users SET revision=revision+1,status='provisioning' WHERE id=?", uid)
			d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
			opID := operation(d, "update_grants", uid, displayName, unique(touched), 10)
			for nid := range revokedNodes {
				d.Exec("UPDATE outbox SET priority=100 WHERE operation_id=? AND node_id=?", opID, nid)
				msg := "等待撤销访问权限"
				if len(wantedByNode[nid]) > 0 {
					msg = "等待更新节点入口权限"
				}
				d.Exec("UPDATE operation_targets SET message=? WHERE operation_id=? AND node_id=?", msg, opID, nid)
			}
			audit(d, actor, "update_grants", uid, req.Reason)
			opIDs = append(opIDs, opID)
			affected = append(affected, uid)
			updated++
		}

		out = M{
			"updated":       updated,
			"unchanged":     unchanged,
			"skipped":       skipped,
			"operation_ids": opIDs,
		}
		c.remember(d, actor, key, path, req, out, 200, false)
	})
	if !replayed {
		c.refreshAffectedUsers(affected)
	}
	return out
}
