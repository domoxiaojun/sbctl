package sbctl

func formatOperationRow(r M, ts []M) M {
	m := pick(r, "id", "kind", "user_id", "subject", "state", "created_at", "subscription_state")
	if r["state"] == "completed" {
		m["subscription_state"] = "published"
		if r["kind"] == "disable_user" {
			m["subscription_state"] = "revoked"
		}
	}
	if ts == nil {
		ts = []M{}
	}
	m["targets"] = ts
	return m
}

func (v Views) Operation(id string) M {
	var out M
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		r := d.One("SELECT o.*,COALESCE(s.state,'pending') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.id=? AND o.kind NOT IN ('retire_inbound','retire_node')", id)
		if r == nil {
			fail("NOT_FOUND", "对象不存在", 404)
		}
		rows := d.Rows("SELECT t.node_id,n.name,t.state,t.message FROM operation_targets t JOIN nodes n ON n.id=t.node_id WHERE t.operation_id=?", id)
		ts := make([]M, 0, len(rows))
		for _, tr := range rows {
			ts = append(ts, pick(tr, "node_id", "name", "state", "message"))
		}
		out = formatOperationRow(r, ts)
	})
	return out
}

func (v Views) Operations() []M {
	return v.operationsLimit(10000)
}

func (v Views) operationsLimit(limit int) []M {
	out := []M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		rows := d.Rows("SELECT o.*,COALESCE(s.state,'pending') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.kind NOT IN ('retire_inbound','retire_node') ORDER BY created_at DESC LIMIT ?", limit)
		if len(rows) == 0 {
			return
		}
		targets := map[string][]M{}
		for _, r := range d.Rows("SELECT t.operation_id,t.node_id,n.name,t.state,t.message FROM operation_targets t JOIN nodes n ON n.id=t.node_id WHERE t.operation_id IN (SELECT id FROM operations WHERE kind NOT IN ('retire_inbound','retire_node') ORDER BY created_at DESC LIMIT ?)", limit) {
			id := str(r["operation_id"])
			targets[id] = append(targets[id], pick(r, "node_id", "name", "state", "message"))
		}
		for _, r := range rows {
			out = append(out, formatOperationRow(r, targets[str(r["id"])]))
		}
	})
	return out
}

func (v Views) Groups() []M {
	out := []M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		nodesByGroup := map[string][]string{}
		for _, n := range d.Rows("SELECT group_id,node_id FROM group_nodes ORDER BY group_id,node_id") {
			gid := str(n["group_id"])
			nodesByGroup[gid] = append(nodesByGroup[gid], str(n["node_id"]))
		}
		for _, r := range d.Rows("SELECT * FROM groups ORDER BY name LIMIT 1000") {
			ids := nodesByGroup[str(r["id"])]
			if ids == nil {
				ids = []string{}
			}
			out = append(out, M{"id": r["id"], "name": r["name"], "node_ids": ids})
		}
	})
	return out
}

// Project fixed categories instead of exposing internal alert keys, which
// may contain an account or node identifier.
const alertViewColumns = `id,title,description,severity,state,node_id,created_at,
 CASE WHEN dedupe_key LIKE 'config-sync:%' THEN 'config_sync'
      WHEN dedupe_key LIKE 'tls-expiry:%' THEN 'certificate'
      WHEN dedupe_key LIKE 'subscription:%' THEN 'subscription' END AS category`

func (v Views) Alerts() []M {
	var rows []M
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		rows = d.Rows("SELECT " + alertViewColumns + " FROM alerts ORDER BY created_at DESC LIMIT 10000")
	})
	for _, row := range rows {
		if row["category"] == nil {
			delete(row, "category")
		}
	}
	return rows
}

func one(rows []M, id string) M {
	for _, r := range rows {
		if str(r["id"]) == id {
			return clean(r)
		}
	}
	fail("NOT_FOUND", "对象不存在", 404)
	return nil
}

func (v Views) Subscription(id string) M {
	var out M
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		r := d.One("SELECT state,token_hash,generation FROM subscriptions WHERE user_id=?", id)
		if r == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		total := integer(d.Value("SELECT count(DISTINCT node_id) FROM credentials WHERE user_id=? AND (revoked=0 OR EXISTS(SELECT 1 FROM users WHERE id=? AND status='disabled'))", id, id))
		var ready int64
		rev, known := v.Settings.publicStore().livePublication(str(r["token_hash"]))
		if rev != nil {
			count := d.Value(`SELECT (SELECT count(DISTINCT json_extract(value,'$.node_id')) FROM json_each(entries_json))
			 FROM subscription_publications WHERE user_id=? AND generation=? AND revision=? AND kind='published'`, id, r["generation"], rev)
			known = count != nil
			ready = integer(count)
		}
		out = M{"state": r["state"], "published_nodes": ready, "published_nodes_known": known, "total_nodes": total}
	})
	return out
}
