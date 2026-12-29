package sbctl

import (
	"fmt"
)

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
			fail("INBOUND_NOT_GRANTABLE", "该协议入口不存在、配置未就绪或正在退役", 409)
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
			d.Exec("DELETE FROM inbound_grant_exclusions WHERE user_id=? AND node_id=? AND inbound_id=?", uid, nodeID, inboundID)
			// Record direct grant unless already covered by a whole-node wildcard.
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
				groupIDsToExpand := make([]string, 0, len(coveringGroups))
				for _, cg := range coveringGroups {
					groupIDsToExpand = append(groupIDsToExpand, str(cg["group_id"]))
				}
				directToExpand := []EndpointGrant{}
				if hasWildcard {
					directToExpand = append(directToExpand, EndpointGrant{NodeID: nodeID, InboundID: "*"})
				}
				_, expandedWanted, _ := resolveSelectionTargets(d, groupIDsToExpand, directToExpand, false)
				omitDiscoveredGrants(d, uid, expandedWanted)
				for nid, eps := range expandedWanted {
					for iid := range eps {
						if nid == nodeID && iid == inboundID {
							continue
						}
						d.Exec("INSERT OR IGNORE INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, nid, iid)
					}
				}
				for _, gid := range groupIDsToExpand {
					d.Exec("DELETE FROM grants WHERE user_id=? AND group_id=?", uid, gid)
				}
				if hasWildcard {
					d.Exec("DELETE FROM user_inbound_grants WHERE user_id=? AND node_id=? AND inbound_id='*'", uid, nodeID)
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
