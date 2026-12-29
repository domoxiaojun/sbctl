package sbctl

import (
	"sort"
)

// reconcileNodeUsers issues missing active credentials on an enabled node for all
// non-disabled users whose granted groups or direct node/inbound grants cover this node.
func reconcileNodeUsers(d *DB, c *Control, actor, nodeID, reason string) ([]string, []string) {
	node := d.One("SELECT * FROM nodes WHERE id=? AND enabled=1", nodeID)
	if node == nil {
		return nil, []string{}
	}
	endpoints := grantableEndpoints(d, node)
	if len(endpoints) == 0 {
		return nil, []string{}
	}
	byInbound := map[string]Endpoint{}
	for _, ep := range endpoints {
		byInbound[ep.InboundID] = ep
	}
	userNames := map[string]string{}
	userWanted := map[string]map[string]Endpoint{}
	addAll := func(uid, name string) {
		userNames[uid] = name
		if userWanted[uid] == nil {
			userWanted[uid] = map[string]Endpoint{}
		}
		for _, ep := range endpoints {
			userWanted[uid][ep.InboundID] = ep
		}
	}
	for _, u := range d.Rows(`SELECT DISTINCT u.id,u.display_name
		FROM users u
		JOIN grants g ON g.user_id=u.id
		JOIN group_nodes gn ON gn.group_id=g.group_id
		WHERE gn.node_id=? AND u.status<>'disabled'
		ORDER BY u.id`, nodeID) {
		addAll(str(u["id"]), str(u["display_name"]))
	}
	for _, r := range d.Rows(`SELECT u.id,u.display_name,ug.inbound_id
		FROM user_inbound_grants ug
		JOIN users u ON u.id=ug.user_id
		WHERE ug.node_id=? AND u.status<>'disabled'
		ORDER BY u.id,ug.inbound_id`, nodeID) {
		uid := str(r["id"])
		iid := str(r["inbound_id"])
		if iid == "*" {
			addAll(uid, str(r["display_name"]))
			continue
		}
		if ep, ok := byInbound[iid]; ok {
			userNames[uid] = str(r["display_name"])
			if userWanted[uid] == nil {
				userWanted[uid] = map[string]Endpoint{}
			}
			userWanted[uid][iid] = ep
		}
	}
	for _, r := range d.Rows("SELECT user_id,inbound_id FROM inbound_grant_exclusions WHERE node_id=?", nodeID) {
		delete(userWanted[str(r["user_id"])], str(r["inbound_id"]))
	}
	orderedUIDs := make([]string, 0, len(userWanted))
	for uid := range userWanted {
		orderedUIDs = append(orderedUIDs, uid)
	}
	sort.Strings(orderedUIDs)

	affected := make([]string, 0, len(orderedUIDs))
	opIDs := make([]string, 0, len(orderedUIDs))
	for _, uid := range orderedUIDs {
		assigned := map[string]bool{}
		for _, row := range d.Rows("SELECT inbound_id FROM credentials WHERE user_id=? AND node_id=? AND revoked=0", uid, nodeID) {
			assigned[str(row["inbound_id"])] = true
		}
		var missing []Endpoint
		for _, ep := range sortedEndpointSlice(userWanted[uid]) {
			if !assigned[ep.InboundID] {
				missing = append(missing, ep)
			}
		}
		if len(missing) == 0 {
			continue
		}
		for _, ep := range missing {
			c.credential(d, uid, node, ep, nil)
		}
		d.Exec("UPDATE users SET revision=revision+1,status='provisioning' WHERE id=?", uid)
		d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
		opID := operation(d, "update_grants", uid, userNames[uid], []string{nodeID}, 10)
		audit(d, actor, "reconcile_grants", uid, reason)
		affected = append(affected, uid)
		opIDs = append(opIDs, opID)
	}
	return affected, opIDs
}

// drainNodeCredentials revokes all active credentials on a node, marks it disabled,
// and queues a retire_node task when needed.
func drainNodeCredentials(d *DB, id, name string, revision int64) ([]string, []string) {
	activeCreds := d.Rows("SELECT id,user_id,fingerprint FROM credentials WHERE node_id=? AND revoked=0", id)
	var affected []string
	seenUsers := map[string]bool{}
	for _, row := range activeCreds {
		d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", id, row["fingerprint"], row["id"], now())
		uid := str(row["user_id"])
		if !seenUsers[uid] {
			seenUsers[uid] = true
			affected = append(affected, uid)
		}
	}
	d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE node_id=? AND revoked=0", id)
	d.Exec("UPDATE nodes SET enabled=0 WHERE id=?", id)
	opIDs := []string{}
	if len(activeCreds) > 0 || revision > 0 {
		opID := identifier("op")
		d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES (?,'retire_node',NULL,?,'queued',100,?)", opID, name, now())
		d.Exec("INSERT INTO operation_targets VALUES (?,?,'queued','等待排空节点凭据',NULL)", opID, id)
		d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,100,'queued',?)", identifier("task"), opID, id, timestamp())
		opIDs = append(opIDs, opID)
	}
	return affected, opIDs
}
