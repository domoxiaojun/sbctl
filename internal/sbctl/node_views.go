package sbctl

import (
	"math/big"
	"strings"
	"time"
)

func (v Views) Nodes() []M {
	return v.nodesFrom(v.Telemetry())
}

func (v Views) Node(id string) M {
	return one(v.nodesWhere(v.Telemetry(), id), id)
}

// The registered inventory is also the denominator when no node has sent a sample yet.
func (v Views) liveNodeIDs(filter string) []string {
	ids := []string{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		for _, row := range d.Rows("SELECT id FROM nodes WHERE (?='' OR id=?) ORDER BY id", filter, filter) {
			ids = append(ids, str(row["id"]))
		}
	})
	return ids
}

func (v Views) nodesFrom(t M) []M {
	return v.nodesWhere(t, "")
}

func (v Views) nodesWhere(t M, filterID string) []M {
	var rows []M
	var billingMap map[string]NodeBilling
	retiringMap := map[string]bool{}
	inboundUserCounts := map[string]int{}
	endpointProbes := map[string]M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		rows = d.Rows("SELECT n.*,(SELECT count(DISTINCT user_id) FROM credentials WHERE node_id=n.id AND revoked=0) AS users_count,COALESCE(cs.event_seq,0) AS config_event_seq,COALESCE(cs.semantic_hash,'') AS config_semantic_hash,COALESCE(cs.state,'unknown') AS config_sync_state,cs.updated_at AS config_sync_at,NULLIF(cs.error_code,'') AS config_sync_error,COALESCE(a.state,'') AS agent_raw_state,COALESCE(a.version,'') AS agent_version,a.last_seen AS agent_last_seen FROM nodes n LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id LEFT JOIN agents a ON a.node_id=n.id WHERE (?='' OR n.id=?) ORDER BY n.id LIMIT 1001", filterID, filterID)
		billingMap = loadNodeBillingMap(d)
		for _, rr := range d.Rows("SELECT j.node_id,r.inbound_id FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id WHERE j.state<>'completed' AND (?='' OR j.node_id=?)", filterID, filterID) {
			retiringMap[str(rr["node_id"])+"\x00"+str(rr["inbound_id"])] = true
		}
		for _, cr := range d.Rows("SELECT node_id,inbound_id,count(DISTINCT user_id) AS total FROM credentials WHERE revoked=0 AND (?='' OR node_id=?) GROUP BY node_id,inbound_id", filterID, filterID) {
			inboundUserCounts[str(cr["node_id"])+"\x00"+str(cr["inbound_id"])] = int(integer(cr["total"]))
		}
		for _, pr := range d.Rows("SELECT key,value FROM meta WHERE key >= 'endpoint-probe:' AND key < 'endpoint-probe;'") {
			nid := strings.TrimPrefix(str(pr["key"]), "endpoint-probe:")
			if filterID == "" || nid == filterID {
				_ = Attempt(func() {
					endpointProbes[nid] = objectTrusted([]byte(str(pr["value"])))
				})
			}
		}
	})
	hub := hubFor(v.Settings.ControlDB)
	liveByNode := map[string]M{}
	if hub != nil {
		liveByNode = hub.nodeRates(rows, time.Now().UTC())
	}
	nowTime := time.Now()
	ifaceBatch := prefetchHostInterfaceBilling(v.Settings.TrafficDB, rows, billingMap, nowTime)
	heartbeatCutoff := nowTime.Add(-agentHeartbeatTimeoutSecs * time.Second)
	result := []M{}
	for _, r := range rows {
		id := str(r["id"])
		q := v.Quality([]string{id}, str(r["created_at"]), t)
		agentState := "unregistered"
		if str(r["agent_raw_state"]) != "" {
			agentState = "offline"
			if str(r["agent_raw_state"]) == "online" {
				_ = Attempt(func() {
					if stamp(str(r["agent_last_seen"])).After(heartbeatCutoff) {
						agentState = "online"
					}
				})
			}
		}
		status := "offline"
		// During migration, legacy nodes without an Agent can still report statistics.
		statsCurrent := q["freshness"] == "current"
		if agentState == "online" || (agentState == "unregistered" && statsCurrent) {
			status = "online"
			configState := str(r["config_sync_state"])
			if !statsCurrent || q["integrity_state"] != "ok" || integer(r["revision"]) != integer(r["applied_revision"]) || str(r["config_sync_error"]) != "" || !contains([]string{"", "synced", "unknown"}, configState) {
				status = "degraded"
			}
		}
		protocols := []string{}
		managedEndpoints := []M{}
		for _, e := range decodeEndpoints(r["endpoints_json"]) {
			protocols = append(protocols, protocolDisplayName(e.Protocol))
			managedEndpoints = append(managedEndpoints, M{
				"inbound_id":  e.InboundID,
				"tag":         e.Tag,
				"protocol":    e.Protocol,
				"port":        e.Port,
				"server":      e.Server,
				"sni":         e.SNI,
				"retiring":    retiringMap[id+"\x00"+e.InboundID],
				"users_count": inboundUserCounts[id+"\x00"+e.InboundID],
			})
		}
		row := pick(r, "id", "name", "region", "location", "management_address", "public_host", "public_ipv4", "public_ipv6", "revision", "users_count", "config_event_seq", "config_semantic_hash", "config_sync_state", "config_sync_at", "config_sync_error")
		row["managed_endpoints"] = managedEndpoints
		if pr, ok := endpointProbes[id]; ok {
			row["endpoint_probe"] = pr
		} else {
			row["endpoint_probe"] = nil
		}
		subMode := str(r["subscription_address_mode"])
		if subMode == "" {
			subMode = "dual_stack"
		}
		row["subscription_address_mode"] = subMode
		row["enabled"] = integer(r["enabled"]) != 0
		row["config_external_drift"] = str(r["config_sync_state"]) != "unknown" && str(r["config_sync_state"]) != "synced"
		row["agent_state"] = agentState
		row["agent_version"] = str(r["agent_version"])
		row["agent_last_seen"] = r["agent_last_seen"]

		inbounds := []M{}
		inboundUpload, inboundDownload := new(big.Int), new(big.Int)
		snapshot := mapping(t[id])["snapshot"]
		for _, raw := range array(mapping(snapshot)["inbounds"]) {
			inbounds = append(inbounds, mapping(raw))
		}
		for _, in := range inbounds {
			if value, ok := new(big.Int).SetString(str(in["upload_bytes"]), 10); ok {
				inboundUpload.Add(inboundUpload, value)
			}
			if value, ok := new(big.Int).SetString(str(in["download_bytes"]), 10); ok {
				inboundDownload.Add(inboundDownload, value)
			}
		}
		outbounds := []M{}
		outboundUpload, outboundDownload := new(big.Int), new(big.Int)
		for _, raw := range array(mapping(snapshot)["outbounds"]) {
			m := mapping(raw)
			outbounds = append(outbounds, m)
			if value, ok := new(big.Int).SetString(str(m["upload_bytes"]), 10); ok {
				outboundUpload.Add(outboundUpload, value)
			}
			if value, ok := new(big.Int).SetString(str(m["download_bytes"]), 10); ok {
				outboundDownload.Add(outboundDownload, value)
			}
		}
		localUsers := []M{}
		for _, raw := range array(mapping(snapshot)["local_users"]) {
			localUsers = append(localUsers, mapping(raw))
		}
		live := liveByNode[id]
		ver := str(r["agent_version"])
		if ver == "" || ver == "unknown" {
			ver = str(objectTrusted([]byte(str(r["connection_json"])))["version"])
		}
		merge(row, M{
			"protocols":               protocols,
			"status":                  status,
			"version":                 ver,
			"quality":                 q,
			"inbounds":                inbounds,
			"outbounds":               outbounds,
			"local_users":             localUsers,
			"total_inbounds":          integer(mapping(snapshot)["total_inbounds"]),
			"inbound_upload_bytes":    inboundUpload.String(),
			"inbound_download_bytes":  inboundDownload.String(),
			"outbound_upload_bytes":   outboundUpload.String(),
			"outbound_download_bytes": outboundDownload.String(),
			"upload_bps":              integer(live["upload_bps"]),
			"download_bps":            integer(live["download_bps"]),
			"active_connections":      integer(live["active_connections"]),
			"live_fresh":              boolean(live["fresh"]),
			"live_rate_valid":         boolean(live["rate_valid"]),
			"live_sampled_at":         live["sampled_at"],
			"live_received_at":        live["received_at"],
			"billing":                 computeNodeBillingViewWithBatch(v.Settings, id, billingMap[id], nowTime, ifaceBatch),
		})
		result = append(result, row)
	}
	return result
}
