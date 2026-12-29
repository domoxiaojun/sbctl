package sbctl

import (
	"sort"
	"strings"
	"unicode/utf8"
)

type SaveGroupInput struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	NodeIDs []string `json:"node_ids"`
}

func (g *SaveGroupInput) Validate() {
	g.ID = strings.TrimSpace(g.ID)
	g.Name = strings.TrimSpace(g.Name)
	validIdentity(g.ID)
	if utf8.RuneCountInString(g.Name) < 1 || utf8.RuneCountInString(g.Name) > 80 {
		fail("INVALID_REQUEST", "分组名称必填，最多 80 字", 422)
	}
	for _, r := range g.Name {
		if r < 32 || r == 127 {
			fail("INVALID_REQUEST", "分组名称不能包含控制字符", 422)
		}
	}
	seen := map[string]bool{}
	cleanIDs := make([]string, 0, len(g.NodeIDs))
	for _, id := range g.NodeIDs {
		id = strings.TrimSpace(id)
		validIdentity(id)
		if !seen[id] {
			seen[id] = true
			cleanIDs = append(cleanIDs, id)
		}
	}
	if len(cleanIDs) > 200 {
		fail("INVALID_REQUEST", "单个分组最多包含 200 个节点", 422)
	}
	sort.Strings(cleanIDs)
	g.NodeIDs = cleanIDs
}

func (c *Control) SaveGroup(actor, key string, req SaveGroupInput) M {
	req.Validate()
	path := "/groups"
	var out M
	var affected []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		for _, nid := range req.NodeIDs {
			if d.One("SELECT 1 FROM nodes WHERE id=?", nid) == nil {
				fail("NOT_FOUND", "节点不存在: "+nid, 404)
			}
		}
		oldNodes := map[string]bool{}
		for _, r := range d.Rows("SELECT node_id FROM group_nodes WHERE group_id=?", req.ID) {
			oldNodes[str(r["node_id"])] = true
		}
		newNodes := map[string]bool{}
		for _, nid := range req.NodeIDs {
			newNodes[nid] = true
		}
		var added, removed []string
		for nid := range newNodes {
			if !oldNodes[nid] {
				added = append(added, nid)
			}
		}
		for nid := range oldNodes {
			if !newNodes[nid] {
				removed = append(removed, nid)
			}
		}
		sort.Strings(added)
		sort.Strings(removed)

		for _, nid := range append(append([]string{}, added...), removed...) {
			n := d.One("SELECT enabled FROM nodes WHERE id=?", nid)
			if n != nil && integer(n["enabled"]) != 0 && hasMutatingNodeJob(d, nid) {
				fail("NODE_BUSY", "节点仍有配置或维护任务正在执行，请稍后再调整分组: "+nid, 409)
			}
		}

		d.Exec("INSERT INTO groups(id,name) VALUES (?,?) ON CONFLICT(id) DO UPDATE SET name=excluded.name", req.ID, req.Name)
		d.Exec("DELETE FROM group_nodes WHERE group_id=?", req.ID)
		for _, nid := range req.NodeIDs {
			d.Exec("INSERT INTO group_nodes(group_id,node_id) VALUES (?,?)", req.ID, nid)
		}

		userAdditions := map[string][]string{}
		userRemovals := map[string][]string{}
		userNames := map[string]string{}

		for _, nid := range removed {
			rows := d.Rows(`SELECT DISTINCT u.id,u.display_name
				FROM users u
				JOIN grants g ON g.user_id=u.id AND g.group_id=?
				WHERE u.status<>'disabled'
				  AND NOT EXISTS(
				      SELECT 1 FROM grants g2
				      JOIN group_nodes gn2 ON gn2.group_id=g2.group_id
				      WHERE g2.user_id=u.id AND gn2.node_id=?
				  )
				ORDER BY u.id`, req.ID, nid)
			for _, u := range rows {
				uid := str(u["id"])
				userNames[uid] = str(u["display_name"])
				userRemovals[uid] = append(userRemovals[uid], nid)
			}
		}

		for _, nid := range added {
			n := d.One("SELECT * FROM nodes WHERE id=? AND enabled=1", nid)
			if n == nil || len(grantableEndpoints(d, n)) == 0 {
				continue
			}
			rows := d.Rows(`SELECT DISTINCT u.id,u.display_name
				FROM users u
				JOIN grants g ON g.user_id=u.id
				WHERE g.group_id=? AND u.status<>'disabled'
				ORDER BY u.id`, req.ID)
			for _, u := range rows {
				uid := str(u["id"])
				userNames[uid] = str(u["display_name"])
				userAdditions[uid] = append(userAdditions[uid], nid)
			}
		}

		allUsers := map[string]bool{}
		for uid := range userRemovals {
			allUsers[uid] = true
		}
		for uid := range userAdditions {
			allUsers[uid] = true
		}
		orderedUsers := make([]string, 0, len(allUsers))
		for uid := range allUsers {
			orderedUsers = append(orderedUsers, uid)
		}
		sort.Strings(orderedUsers)

		opIDs := []string{}
		for _, uid := range orderedUsers {
			targetNodes := []string{}
			removedTargets := map[string]bool{}
			changed := false

			for _, nid := range unique(userRemovals[uid]) {
				creds := d.Rows("SELECT id,inbound_id,fingerprint FROM credentials WHERE user_id=? AND node_id=? AND revoked=0", uid, nid)
				if len(creds) == 0 {
					continue
				}
				directRows := d.Rows("SELECT inbound_id FROM user_inbound_grants WHERE user_id=? AND node_id=?", uid, nid)
				keepAll := false
				keepInbounds := map[string]bool{}
				for _, dr := range directRows {
					iid := str(dr["inbound_id"])
					if iid == "*" {
						keepAll = true
						break
					}
					keepInbounds[iid] = true
				}
				if keepAll {
					continue
				}
				revokedAny := false
				for _, cr := range creds {
					if keepInbounds[str(cr["inbound_id"])] {
						continue
					}
					revokedAny = true
					d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", nid, cr["fingerprint"], cr["id"], now())
					d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE id=?", cr["id"])
				}
				if !revokedAny {
					continue
				}
				changed = true
				removedTargets[nid] = true
				targetNodes = append(targetNodes, nid)
			}

			for _, nid := range unique(userAdditions[uid]) {
				node := d.One("SELECT * FROM nodes WHERE id=? AND enabled=1", nid)
				if node == nil {
					continue
				}
				assigned := map[string]bool{}
				for _, row := range d.Rows("SELECT inbound_id FROM credentials WHERE user_id=? AND node_id=? AND revoked=0", uid, nid) {
					assigned[str(row["inbound_id"])] = true
				}
				// Adding a node to a group is an explicit grant of its current endpoints.
				d.Exec("DELETE FROM inbound_grant_exclusions WHERE node_id=? AND user_id=?", nid, uid)
				missingAny := false
				for _, ep := range grantableEndpoints(d, node) {
					if !assigned[ep.InboundID] {
						missingAny = true
						c.credential(d, uid, node, ep, nil)
					}
				}
				if missingAny {
					changed = true
					targetNodes = append(targetNodes, nid)
				}
			}

			if !changed {
				continue
			}
			d.Exec("UPDATE users SET revision=revision+1,status='provisioning' WHERE id=?", uid)
			d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
			opID := operation(d, "update_grants", uid, userNames[uid], unique(targetNodes), 10)
			for nid := range removedTargets {
				d.Exec("UPDATE outbox SET priority=100 WHERE operation_id=? AND node_id=?", opID, nid)
				d.Exec("UPDATE operation_targets SET message='分组移除节点，撤销访问权限' WHERE operation_id=? AND node_id=?", opID, nid)
			}
			affected = append(affected, uid)
			opIDs = append(opIDs, opID)
		}

		out = M{
			"id":               req.ID,
			"name":             req.Name,
			"node_ids":         req.NodeIDs,
			"reconciled_users": len(affected),
			"operation_ids":    opIDs,
		}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "save_group", req.ID, "保存节点分组配置与成员编排")
	})
	if !replayed {
		c.refreshAffectedUsers(affected)
	}
	return out
}

func (c *Control) DeleteGroup(actor, id string) M {
	id = strings.TrimSpace(id)
	validIdentity(id)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if d.One("SELECT 1 FROM groups WHERE id=?", id) == nil {
			fail("NOT_FOUND", "分组不存在", 404)
		}
		if integer(d.Value("SELECT count(*) FROM grants WHERE group_id=?", id)) > 0 {
			fail("GROUP_IN_USE", "分组仍存在用户授权，请先调整对应用户授权组", 409)
		}
		soleNode := d.Value(`SELECT a.node_id FROM group_nodes a
			WHERE a.group_id=? AND NOT EXISTS(SELECT 1 FROM group_nodes b WHERE b.node_id=a.node_id AND b.group_id<>a.group_id)
			LIMIT 1`, id)
		if soleNode != nil {
			fail("GROUP_IN_USE", "节点 "+str(soleNode)+" 仅归属于当前分组，请先将其编入其他分组", 409)
		}
		d.Exec("DELETE FROM group_nodes WHERE group_id=?", id)
		d.Exec("DELETE FROM groups WHERE id=?", id)
		audit(d, actor, "delete_group", id, "删除空闲节点分组")
	})
	return M{"deleted": true, "id": id}
}
