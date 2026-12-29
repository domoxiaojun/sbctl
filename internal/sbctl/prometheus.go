package sbctl

import (
	"fmt"
	"os"
	"runtime"
	"sort"
	"strings"
	"time"
)

func promEscape(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\n", "\\n")
	s = strings.ReplaceAll(s, `"`, `\"`)
	return s
}

func renderPrometheus(c *Control) string {
	var b strings.Builder
	var mem runtime.MemStats
	runtime.ReadMemStats(&mem)

	hub := c.hub()
	running, alive, _, uptimeSecs := hub.workerStatus()
	lastBeat := hub.workerHeartbeatUnix.Load()

	hub.mu.RLock()
	liveSubs := len(hub.liveSubs)
	pollSessions := len(hub.pollSessions)
	liveNodes := len(hub.liveNodes)
	hub.mu.RUnlock()

	var totalNodes, onlineAgents, offlineAgents, openAlerts, outboxPending int64
	at := time.Now()
	cutoff := at.Add(-agentHeartbeatTimeoutSecs * time.Second)
	readErr := Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			nodes := d.Rows("SELECT n.id,COALESCE(a.state,'') AS agent_raw_state,a.last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id")
			totalNodes = int64(len(nodes))
			for _, n := range nodes {
				if str(n["agent_raw_state"]) == "" {
					continue
				}
				online := false
				if str(n["last_seen"]) != "" {
					_ = Attempt(func() { online = !stamp(str(n["last_seen"])).Before(cutoff) })
				}
				if online {
					onlineAgents++
				} else {
					offlineAgents++
				}
			}
			openAlerts = integer(d.Value("SELECT count(*) FROM alerts WHERE state='open'"))
			outboxPending = integer(d.Value("SELECT count(*) FROM outbox WHERE state<>'done'"))
		})
	})
	unregisteredAgents := max(int64(0), totalNodes-onlineAgents-offlineAgents)

	boolVal := func(v bool) int {
		if v {
			return 1
		}
		return 0
	}

	fmt.Fprintf(&b, "# HELP sbctl_info Controller build metadata.\n# TYPE sbctl_info gauge\nsbctl_info{version=%q,go=%q} 1\n", promEscape(Version), promEscape(runtime.Version()))
	fmt.Fprintf(&b, "# HELP sbctl_uptime_seconds Controller process uptime in seconds.\n# TYPE sbctl_uptime_seconds gauge\nsbctl_uptime_seconds %d\n", uptimeSecs)
	fmt.Fprintf(&b, "# HELP sbctl_go_goroutines Current number of goroutines.\n# TYPE sbctl_go_goroutines gauge\nsbctl_go_goroutines %d\n", runtime.NumGoroutine())
	fmt.Fprintf(&b, "# HELP sbctl_go_mem_alloc_bytes Allocated heap bytes.\n# TYPE sbctl_go_mem_alloc_bytes gauge\nsbctl_go_mem_alloc_bytes %d\n", mem.Alloc)
	fmt.Fprintf(&b, "# HELP sbctl_go_mem_sys_bytes Total bytes obtained from system.\n# TYPE sbctl_go_mem_sys_bytes gauge\nsbctl_go_mem_sys_bytes %d\n", mem.Sys)
	fmt.Fprintf(&b, "# HELP sbctl_worker_running Whether background worker is running.\n# TYPE sbctl_worker_running gauge\nsbctl_worker_running %d\n", boolVal(running))
	fmt.Fprintf(&b, "# HELP sbctl_worker_alive Whether background worker heartbeat is fresh.\n# TYPE sbctl_worker_alive gauge\nsbctl_worker_alive %d\n", boolVal(alive))
	fmt.Fprintf(&b, "# HELP sbctl_worker_heartbeat_timestamp_seconds Last worker heartbeat unix timestamp.\n# TYPE sbctl_worker_heartbeat_timestamp_seconds gauge\nsbctl_worker_heartbeat_timestamp_seconds %d\n", lastBeat)
	fmt.Fprintf(&b, "# HELP sbctl_control_db_metrics_up Whether the controller counters could be queried.\n# TYPE sbctl_control_db_metrics_up gauge\nsbctl_control_db_metrics_up %d\n", boolVal(readErr == nil))
	if readErr == nil {
		fmt.Fprintf(&b, "# HELP sbctl_agents_total Total managed nodes by agent state.\n# TYPE sbctl_agents_total gauge\nsbctl_agents_total{state=\"online\"} %d\nsbctl_agents_total{state=\"offline\"} %d\nsbctl_agents_total{state=\"unregistered\"} %d\n", onlineAgents, offlineAgents, unregisteredAgents)
		fmt.Fprintf(&b, "# HELP sbctl_open_alerts Open alerts count.\n# TYPE sbctl_open_alerts gauge\nsbctl_open_alerts %d\n", openAlerts)
		fmt.Fprintf(&b, "# HELP sbctl_outbox_pending Pending outbox tasks count.\n# TYPE sbctl_outbox_pending gauge\nsbctl_outbox_pending %d\n", outboxPending)
	}
	fmt.Fprintf(&b, "# HELP sbctl_live_stream_subscribers Active SSE live telemetry subscribers.\n# TYPE sbctl_live_stream_subscribers gauge\nsbctl_live_stream_subscribers %d\n", liveSubs)
	fmt.Fprintf(&b, "# HELP sbctl_poll_sessions_active Active agent long-poll sessions.\n# TYPE sbctl_poll_sessions_active gauge\nsbctl_poll_sessions_active %d\n", pollSessions)
	fmt.Fprintf(&b, "# HELP sbctl_live_nodes_cached Cached live telemetry nodes in memory.\n# TYPE sbctl_live_nodes_cached gauge\nsbctl_live_nodes_cached %d\n", liveNodes)
	b.WriteString("# HELP sbctl_db_size_bytes SQLite file plus WAL size in bytes.\n# TYPE sbctl_db_size_bytes gauge\n")
	for _, db := range []struct{ name, path string }{{"control", c.Settings.ControlDB}, {"traffic", c.Settings.TrafficDB}} {
		if st, err := os.Stat(db.path); err == nil && st.Mode().IsRegular() {
			fmt.Fprintf(&b, "sbctl_db_size_bytes{db=%q} %d\n", db.name, fileSizeBytes(db.path))
		}
	}
	writeOperationalMetrics(&b, c.operationalHealth(at))
	sub, fresh := readSubscriptionMetrics(c.Public)
	fmt.Fprintf(&b, "# HELP sbctl_subscription_metrics_up Fresh public subscription metrics snapshot.\n# TYPE sbctl_subscription_metrics_up gauge\nsbctl_subscription_metrics_up %d\n", boolVal(fresh))
	if fresh {
		fmt.Fprintf(&b, "# HELP sbctl_subscription_access_dropped_total Dropped subscription access audit records due to full queue.\n# TYPE sbctl_subscription_access_dropped_total counter\nsbctl_subscription_access_dropped_total %d\n", sub.Dropped)
	}

	globalMetrics.mu.Lock()
	httpSnap := make(map[string]uint64, len(globalMetrics.httpReqs))
	for k, v := range globalMetrics.httpReqs {
		httpSnap[k] = v
	}
	routeSnap := make(map[string]routeStats, len(globalMetrics.httpRoutes))
	for k, v := range globalMetrics.httpRoutes {
		routeSnap[k] = *v
	}
	dbSnap := make(map[string]uint64, len(globalMetrics.dbTx))
	for k, v := range globalMetrics.dbTx {
		dbSnap[k] = v
	}
	dbDurSnap := make(map[string]uint64, len(globalMetrics.dbMicros))
	for k, v := range globalMetrics.dbMicros {
		dbDurSnap[k] = v
	}
	subSnap := sub.Requests
	bgSnap := make(map[string]uint64, len(globalMetrics.bgErrors))
	for k, v := range globalMetrics.bgErrors {
		bgSnap[k] = v
	}
	globalMetrics.mu.Unlock()

	if len(httpSnap) > 0 {
		b.WriteString("# HELP sbctl_http_requests_total Total HTTP requests handled.\n# TYPE sbctl_http_requests_total counter\n")
		keys := sortedMapKeys(httpSnap)
		for _, k := range keys {
			p := strings.SplitN(k, "\x00", 3)
			fmt.Fprintf(&b, "sbctl_http_requests_total{method=%q,status_class=%q,route=%q} %d\n", promEscape(p[0]), promEscape(p[1]), promEscape(p[2]), httpSnap[k])
		}
	}
	if len(routeSnap) > 0 {
		b.WriteString("# HELP sbctl_http_request_duration_seconds_sum Total HTTP request duration in seconds.\n# TYPE sbctl_http_request_duration_seconds_sum counter\n")
		keys := sortedMapKeys(routeSnap)
		for _, k := range keys {
			fmt.Fprintf(&b, "sbctl_http_request_duration_seconds_sum{route=%q} %.6f\n", promEscape(k), float64(routeSnap[k].micros)/1e6)
		}
		b.WriteString("# HELP sbctl_http_request_duration_seconds_count Total HTTP request count by route.\n# TYPE sbctl_http_request_duration_seconds_count counter\n")
		for _, k := range keys {
			fmt.Fprintf(&b, "sbctl_http_request_duration_seconds_count{route=%q} %d\n", promEscape(k), routeSnap[k].count)
		}
	}
	if len(dbSnap) > 0 {
		b.WriteString("# HELP sbctl_db_transactions_total Total SQLite transactions.\n# TYPE sbctl_db_transactions_total counter\n")
		for _, k := range sortedMapKeys(dbSnap) {
			p := strings.SplitN(k, "\x00", 3)
			fmt.Fprintf(&b, "sbctl_db_transactions_total{db=%q,mode=%q,outcome=%q} %d\n", promEscape(p[0]), promEscape(p[1]), promEscape(p[2]), dbSnap[k])
		}
	}
	if len(dbDurSnap) > 0 {
		b.WriteString("# HELP sbctl_db_transaction_duration_seconds_sum Total SQLite transaction duration in seconds.\n# TYPE sbctl_db_transaction_duration_seconds_sum counter\n")
		for _, k := range sortedMapKeys(dbDurSnap) {
			p := strings.SplitN(k, "\x00", 2)
			fmt.Fprintf(&b, "sbctl_db_transaction_duration_seconds_sum{db=%q,mode=%q} %.6f\n", promEscape(p[0]), promEscape(p[1]), float64(dbDurSnap[k])/1e6)
		}
	}
	if len(subSnap) > 0 {
		b.WriteString("# HELP sbctl_subscription_requests_total Total public subscription requests.\n# TYPE sbctl_subscription_requests_total counter\n")
		for _, k := range sortedMapKeys(subSnap) {
			p := strings.SplitN(k, "\x00", 2)
			fmt.Fprintf(&b, "sbctl_subscription_requests_total{format=%q,status=%q} %d\n", promEscape(p[0]), promEscape(p[1]), subSnap[k])
		}
	}
	if len(bgSnap) > 0 {
		b.WriteString("# HELP sbctl_background_errors_total Total background component errors.\n# TYPE sbctl_background_errors_total counter\n")
		for _, k := range sortedMapKeys(bgSnap) {
			fmt.Fprintf(&b, "sbctl_background_errors_total{component=%q} %d\n", promEscape(k), bgSnap[k])
		}
	}
	return b.String()
}

func writeOperationalMetrics(b *strings.Builder, health operationalHealth) {
	type sample struct {
		labels string
		value  string
	}
	emit := func(field, help string, samples ...sample) {
		if len(samples) == 0 {
			return
		}
		fmt.Fprintf(b, "# HELP sbctl_%s %s\n# TYPE sbctl_%s gauge\n", field, help, field)
		for _, s := range samples {
			fmt.Fprintf(b, "sbctl_%s%s %s\n", field, s.labels, s.value)
		}
	}
	// A known empty queue reports count zero; no age is emitted for an empty
	// queue or when any pending item's age could not be determined.
	var up, count, oldest, disks []sample
	for _, queue := range []struct {
		kind string
		h    *queueHealth
	}{{"lifecycle", health.Lifecycle}, {"revoke", health.Revoke}, {"publication", health.Publication}} {
		labels := fmt.Sprintf("{queue=%q}", queue.kind)
		if queue.h == nil {
			up = append(up, sample{labels, "0"})
			continue
		}
		up = append(up, sample{labels, "1"})
		count = append(count, sample{labels, fmt.Sprint(queue.h.Pending)})
		if queue.h.OldestSeconds != nil {
			oldest = append(oldest, sample{labels, fmt.Sprint(*queue.h.OldestSeconds)})
		}
	}
	emit("queue_metrics_up", "Whether the queue could be read.", up...)
	emit("queue_pending", "Unfinished work items in the queue.", count...)
	emit("queue_oldest_pending_seconds", "Time since the oldest unfinished item entered the queue.", oldest...)
	for _, disk := range []struct {
		kind  string
		bytes *uint64
	}{{"control", health.DiskAvailableBytes.Control}, {"traffic", health.DiskAvailableBytes.Traffic}, {"backup", health.DiskAvailableBytes.Backup}} {
		if disk.bytes != nil {
			disks = append(disks, sample{fmt.Sprintf("{scope=%q}", disk.kind), fmt.Sprint(*disk.bytes)})
		}
	}
	emit("disk_available_bytes", "Bytes available to an unprivileged process on the configured storage path.", disks...)
	emit("subscription_store_status", "State of the local subscription read-only sample; does not probe public HTTP.", sample{fmt.Sprintf("{state=%q}", health.SubscriptionStore.State), "1"})
	emit("restore_verification_status", "State of the recorded isolated restore verification.", sample{fmt.Sprintf("{state=%q}", health.RestoreState), "1"})
	for _, receipt := range []struct {
		name, help string
		at         *string
	}{
		{"restore_verified_timestamp_seconds", "Time of the last verified local restore receipt.", health.LastRestoreVerifiedAt},
		{"restore_verified_backup_timestamp_seconds", "Backup snapshot time associated with the last verified local restore.", health.LastRestoreBackupAt},
	} {
		if receipt.at != nil {
			if parsed, err := time.Parse(time.RFC3339Nano, *receipt.at); err == nil {
				emit(receipt.name, receipt.help, sample{value: fmt.Sprint(parsed.Unix())})
			}
		}
	}
}

func sortedMapKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
