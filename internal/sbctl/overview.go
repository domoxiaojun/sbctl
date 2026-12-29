package sbctl

import (
	"sort"
	"strings"
	"time"
)

type overviewCounters struct {
	nodeCount, online, degraded, offline           int64
	fresh, measured, upload, download, connections int64
}

// A node can have a fresh connection count before it has a valid rate window.
func (s *overviewCounters) add(node M) {
	s.nodeCount++
	switch str(node["status"]) {
	case "online":
		s.online++
	case "degraded":
		s.degraded++
	case "offline":
		s.offline++
	}
	if !boolean(node["live_fresh"]) {
		return
	}
	s.fresh++
	s.connections += integer(node["active_connections"])
	if boolean(node["live_rate_valid"]) {
		s.measured++
		s.upload += integer(node["upload_bps"])
		s.download += integer(node["download_bps"])
	}
}

func (s overviewCounters) snapshot() M {
	return M{
		"degraded_count": s.degraded, "offline_count": s.offline,
		"fresh_node_count": s.fresh, "rate_node_count": s.measured,
		"upload_bps": s.upload, "download_bps": s.download, "active_connections": s.connections,
	}
}

func summarizeOverviewNodes(nodes []M) (overviewCounters, []M) {
	type group struct {
		name     string
		counters overviewCounters
	}
	var fleet overviewCounters
	groups := make(map[string]*group)
	for _, node := range nodes {
		fleet.add(node)
		id := str(node["region"])
		entry := groups[id]
		if entry == nil {
			name := str(node["location"])
			if name == "" {
				name = id
			}
			entry = &group{name: name}
			groups[id] = entry
		}
		entry.counters.add(node)
	}
	regions := make([]M, 0, len(groups))
	for id, entry := range groups {
		stats := entry.counters
		regions = append(regions, M{
			"id": id, "name": entry.name, "node_count": stats.nodeCount, "online_count": stats.online,
			"snapshot": stats.snapshot(),
		})
	}
	sort.Slice(regions, func(i, j int) bool { return str(regions[i]["id"]) < str(regions[j]["id"]) })
	return fleet, regions
}

func (v Views) Overview() M {
	t := v.Telemetry()
	var rows []M
	var userCount, pendingCount int64
	var openAlerts []M
	var recentOps []M
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		rows = d.Rows(`SELECT n.id,n.region,n.location,n.revision,n.applied_revision,n.created_at,
COALESCE(cs.state,'unknown') AS config_sync_state,NULLIF(cs.error_code,'') AS config_sync_error,
COALESCE(a.state,'') AS agent_raw_state,a.last_seen AS agent_last_seen
FROM nodes n
LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id
LEFT JOIN agents a ON a.node_id=n.id
ORDER BY n.id LIMIT 1001`)
		userCount = integer(d.Value("SELECT count(*) FROM users WHERE status='active'"))
		pendingCount = integer(d.Value("SELECT count(*) FROM operations WHERE kind NOT IN ('retire_inbound','retire_node') AND state NOT IN ('completed','failed','superseded')"))
		openAlerts = d.Rows("SELECT " + alertViewColumns + " FROM alerts WHERE state='open' ORDER BY created_at DESC LIMIT 5")
		opRows := d.Rows("SELECT o.*,COALESCE(s.state,'pending') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.kind NOT IN ('retire_inbound','retire_node') ORDER BY created_at DESC LIMIT 5")
		if len(opRows) > 0 {
			targets := map[string][]M{}
			ph := make([]string, len(opRows))
			args := make([]any, len(opRows))
			for i, op := range opRows {
				ph[i] = "?"
				args[i] = op["id"]
			}
			for _, tr := range d.Rows("SELECT t.operation_id,t.node_id,n.name,t.state,t.message FROM operation_targets t JOIN nodes n ON n.id=t.node_id WHERE t.operation_id IN ("+strings.Join(ph, ",")+")", args...) {
				id := str(tr["operation_id"])
				targets[id] = append(targets[id], pick(tr, "node_id", "name", "state", "message"))
			}
			recentOps = make([]M, 0, len(opRows))
			for _, op := range opRows {
				recentOps = append(recentOps, formatOperationRow(op, targets[str(op["id"])]))
			}
		} else {
			recentOps = []M{}
		}
	})

	hub := hubFor(v.Settings.ControlDB)
	liveByNode := map[string]M{}
	nowTime := time.Now()
	if hub != nil {
		liveByNode = hub.nodeRates(rows, nowTime.UTC())
	}
	heartbeatCutoff := nowTime.Add(-agentHeartbeatTimeoutSecs * time.Second)
	lightNodes := make([]M, 0, len(rows))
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
		statsCurrent := q["freshness"] == "current"
		if agentState == "online" || (agentState == "unregistered" && statsCurrent) {
			status = "online"
			configState := str(r["config_sync_state"])
			if !statsCurrent || q["integrity_state"] != "ok" || integer(r["revision"]) != integer(r["applied_revision"]) || str(r["config_sync_error"]) != "" || !contains([]string{"", "synced", "unknown"}, configState) {
				status = "degraded"
			}
		}
		live := liveByNode[id]
		lightNodes = append(lightNodes, M{
			"region":             r["region"],
			"location":           r["location"],
			"status":             status,
			"upload_bps":         integer(live["upload_bps"]),
			"download_bps":       integer(live["download_bps"]),
			"active_connections": integer(live["active_connections"]),
			"live_fresh":         boolean(live["fresh"]),
			"live_rate_valid":    boolean(live["rate_valid"]),
		})
	}

	fleet, regions := summarizeOverviewNodes(lightNodes)
	r := merge(fleet.snapshot(), M{
		"node_count": fleet.nodeCount, "online_count": fleet.online,
		"user_count": userCount, "pending_count": pendingCount, "as_of": now(),
	})
	if openAlerts == nil {
		openAlerts = []M{}
	}
	r["regions"] = regions
	r["operations"] = recentOps
	for _, row := range openAlerts {
		if row["category"] == nil {
			delete(row, "category")
		}
	}
	r["alerts"] = openAlerts
	return r
}
