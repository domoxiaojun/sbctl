package sbctl

func (v Views) Users() []M {
	return v.usersWhere("")
}

func (v Views) User(id string) M {
	return one(v.usersWhere(id), id)
}

func (v Views) usersWhere(filterID string) []M {
	t := v.Telemetry()
	rawTotals, totalsErr := loadManagedUserTotals(v.Settings.TrafficDB)
	var users []M
	var baselines map[string]userQuotaBaseline
	grants, nodes, regions := map[string][]string{}, map[string][]string{}, map[string][]string{}
	directGrants := map[string][]EndpointGrant{}
	activeEndpoints := map[string][]M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		users = d.Rows("SELECT u.*,s.state AS subscription_state,s.generation AS subscription_generation,COALESCE(m.version,0) AS metadata_version,m.archived_at,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(m.quota_reset_day,0) AS quota_reset_day FROM users u JOIN subscriptions s ON s.user_id=u.id LEFT JOIN user_management m ON m.user_id=u.id WHERE (?='' OR u.id=?) ORDER BY u.created_at DESC LIMIT 10001", filterID, filterID)
		baselines = loadUserQuotaBaselines(d, filterID)
		for _, r := range d.Rows("SELECT * FROM grants WHERE (?='' OR user_id=?)", filterID, filterID) {
			id := str(r["user_id"])
			grants[id] = append(grants[id], str(r["group_id"]))
		}
		for _, r := range d.Rows("SELECT user_id,node_id,inbound_id FROM user_inbound_grants WHERE (?='' OR user_id=?) ORDER BY node_id,inbound_id", filterID, filterID) {
			id := str(r["user_id"])
			directGrants[id] = append(directGrants[id], EndpointGrant{NodeID: str(r["node_id"]), InboundID: str(r["inbound_id"])})
		}
		nodeEndpointMap := map[string]map[string]Endpoint{}
		for _, r := range d.Rows("SELECT c.user_id,c.node_id,c.inbound_id,c.protocol,c.verified_revision,n.name AS node_name,n.region,n.endpoints_json FROM credentials c JOIN nodes n ON n.id=c.node_id WHERE c.revoked=0 AND (?='' OR c.user_id=?) ORDER BY c.node_id,c.inbound_id", filterID, filterID) {
			id := str(r["user_id"])
			nid := str(r["node_id"])
			iid := str(r["inbound_id"])
			nodes[id] = append(nodes[id], nid)
			regions[id] = append(regions[id], str(r["region"]))
			epMap, ok := nodeEndpointMap[nid]
			if !ok {
				epMap = map[string]Endpoint{}
				var eps []Endpoint
				decodeTrusted([]byte(str(r["endpoints_json"])), &eps)
				for _, ep := range normalizeEndpoints(eps) {
					epMap[ep.InboundID] = ep
				}
				nodeEndpointMap[nid] = epMap
			}
			ep := epMap[iid]
			tag := ep.Tag
			if tag == "" {
				tag = iid
			}
			activeEndpoints[id] = append(activeEndpoints[id], M{
				"node_id":    nid,
				"node_name":  str(r["node_name"]),
				"inbound_id": iid,
				"tag":        tag,
				"protocol":   str(r["protocol"]),
				"port":       ep.Port,
				"verified":   r["verified_revision"] != nil,
			})
		}
	})
	for _, u := range users {
		id := str(u["id"])
		u["archived"] = u["archived_at"] != nil
		ns := unique(nodes[id])
		q := computeUserQuotaView(rawTotals[id], baselines[id], str(u["quota_limit_bytes"]))
		if totalsErr != nil {
			// Keep the wire shape stable, but do not present missing counters as measured zero.
			q.State = "unknown"
		}
		dg := directGrants[id]
		if dg == nil {
			dg = []EndpointGrant{}
		}
		ae := activeEndpoints[id]
		if ae == nil {
			ae = []M{}
		}
		merge(u, M{
			"group_ids":            unique(grants[id]),
			"direct_grants":        dg,
			"active_endpoints":     ae,
			"node_count":           len(ns),
			"quality":              v.Quality(ns, str(u["created_at"]), t),
			"_regions":             unique(regions[id]),
			"quota_upload_bytes":   q.Upload.String(),
			"quota_download_bytes": q.Download.String(),
			"quota_used_bytes":     q.Used.String(),
			"quota_used_percent":   q.UsedPercent,
			"quota_state":          q.State,
		})
	}
	return users
}
