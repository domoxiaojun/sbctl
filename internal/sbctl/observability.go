package sbctl

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

var (
	loggerOnce      sync.Once
	appLogger       *slog.Logger
	bearerRE        = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	tokenQP         = regexp.MustCompile(`(?i)([?&](?:token|key|secret|password|code|auth|obfs-password)=)[^&\s]+`)
	telegramBotPath = regexp.MustCompile(`(/bot)[0-9]{5,}:[A-Za-z0-9_-]{20,}(/)`)
	urlUserInfoRE   = regexp.MustCompile(`(https?://)[^/\s@]+@`)
)

func getLogger() *slog.Logger {
	loggerOnce.Do(func() {
		appLogger = buildLogger()
	})
	return appLogger
}

func buildLogger() *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SBCTL_LOG_LEVEL"))) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	format := strings.ToLower(strings.TrimSpace(os.Getenv("SBCTL_LOG_FORMAT")))
	if format == "text" {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}

func sanitizeLogPath(rawPath string) string {
	if rawPath == "/s" || strings.HasPrefix(rawPath, "/s/") {
		rest := strings.TrimPrefix(rawPath, "/s")
		rest = strings.TrimPrefix(rest, "/")
		if rest == "" {
			return "/s/[redacted]"
		}
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			suffix := rest[idx+1:]
			if len(suffix) > 64 {
				suffix = suffix[:64]
			}
			return "/s/[redacted]/" + suffix
		}
		return "/s/[redacted]"
	}
	if len(rawPath) > 256 {
		return rawPath[:256]
	}
	return rawPath
}

func sanitizeErrorMessage(raw string) string {
	s := bearerRE.ReplaceAllString(raw, "${1}[redacted]")
	s = tokenQP.ReplaceAllString(s, "${1}[redacted]")
	s = telegramBotPath.ReplaceAllString(s, "${1}[redacted]${2}")
	s = urlUserInfoRE.ReplaceAllString(s, "${1}[redacted]@")
	if len(s) > 1024 {
		s = s[:1024]
	}
	return s
}

func sanitizeExternalError(err error) string {
	if err == nil {
		return ""
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return sanitizeErrorMessage(ue.Op + " 失败: " + ue.Err.Error())
	}
	return sanitizeErrorMessage(err.Error())
}

func logInternalError(component string, err error, attrs ...any) {
	if err == nil {
		return
	}
	globalMetrics.incBgError(component)
	f := PublicFault(err)
	fields := make([]any, 0, len(attrs)+6)
	fields = append(fields, "component", component, "code", f.Code, "error", sanitizeErrorMessage(err.Error()))
	fields = append(fields, attrs...)
	getLogger().Error("internal_error", fields...)
}

func recoverRuntimePanic(component string) {
	if p := recover(); p != nil {
		globalMetrics.incBgError(component + "_panic")
		getLogger().Error(
			"goroutine_panic_recovered",
			"component", component,
			"panic", sanitizeErrorMessage(fmt.Sprint(p)),
			"stack", string(debug.Stack()),
		)
	}
}

type routeStats struct {
	count  uint64
	micros uint64
}

type metricsRegistry struct {
	mu          sync.Mutex
	httpReqs    map[string]uint64
	httpRoutes  map[string]*routeStats
	dbTx        map[string]uint64
	dbMicros    map[string]uint64
	subReqs     map[string]uint64
	bgErrors    map[string]uint64
	accessDrops atomic.Uint64
}

var globalMetrics = &metricsRegistry{
	httpReqs:   map[string]uint64{},
	httpRoutes: map[string]*routeStats{},
	dbTx:       map[string]uint64{},
	dbMicros:   map[string]uint64{},
	subReqs:    map[string]uint64{},
	bgErrors:   map[string]uint64{},
}

func routeGroup(rawPath string) string {
	switch {
	case rawPath == "/healthz", rawPath == "/readyz", rawPath == "/metrics":
		return rawPath
	case rawPath == "/s" || strings.HasPrefix(rawPath, "/s/"):
		return "/s/:token"
	case strings.HasPrefix(rawPath, "/assets/"):
		return "/assets/*"
	case !strings.HasPrefix(rawPath, "/api/v1"):
		return "/ui"
	}
	parts := strings.Split(strings.TrimPrefix(rawPath, "/api/v1/"), "/")
	if len(parts) == 0 || parts[0] == "" {
		return "/api/v1"
	}
	switch parts[0] {
	case "agent":
		if len(parts) >= 2 {
			return "/api/v1/agent/" + parts[1]
		}
		return "/api/v1/agent"
	case "session":
		if len(parts) >= 3 && parts[1] == "totp" {
			return "/api/v1/session/totp/" + parts[2]
		}
		if len(parts) >= 2 {
			return "/api/v1/session/" + parts[1]
		}
		return "/api/v1/session"
	case "system":
		if len(parts) >= 2 {
			return "/api/v1/system/" + parts[1]
		}
		return "/api/v1/system"
	case "traffic":
		if len(parts) >= 2 {
			return "/api/v1/traffic/" + parts[1]
		}
		return "/api/v1/traffic"
	case "nodes":
		if len(parts) == 1 {
			return "/api/v1/nodes"
		}
		if parts[1] == "enroll" {
			return "/api/v1/nodes/enroll"
		}
		if len(parts) >= 3 {
			return "/api/v1/nodes/:id/" + parts[2]
		}
		return "/api/v1/nodes/:id"
	case "users":
		if len(parts) == 1 {
			return "/api/v1/users"
		}
		if contains([]string{"batch", "batch-metadata", "archive", "delete"}, parts[1]) {
			return "/api/v1/users/" + parts[1]
		}
		if len(parts) >= 3 {
			return "/api/v1/users/:id/" + parts[2]
		}
		return "/api/v1/users/:id"
	case "node-jobs":
		if len(parts) >= 3 && parts[2] == "retry" {
			return "/api/v1/node-jobs/:id/retry"
		}
		if len(parts) >= 2 {
			return "/api/v1/node-jobs/:id"
		}
		return "/api/v1/node-jobs"
	case "alerts":
		if len(parts) >= 2 && parts[1] == "ack-batch" {
			return "/api/v1/alerts/ack-batch"
		}
		if len(parts) >= 3 && parts[2] == "ack" {
			return "/api/v1/alerts/:id/ack"
		}
		return "/api/v1/alerts"
	case "groups", "operations", "requests":
		if len(parts) >= 2 {
			return "/api/v1/" + parts[0] + "/:id"
		}
		return "/api/v1/" + parts[0]
	default:
		return "/api/v1/" + parts[0]
	}
}

func (m *metricsRegistry) observeHTTP(method, pattern string, status int, dur time.Duration) {
	// ServeMux supplies the matched template. Never derive metric labels from
	// arbitrary paths, query strings, identifiers or unrecognized methods.
	group := "/unmatched"
	if _, path, ok := strings.Cut(pattern, " "); ok {
		group = routeGroup(strings.ReplaceAll(path, "{id}", ":id"))
	}
	switch method {
	case "GET", "HEAD", "POST", "PUT", "PATCH", "DELETE", "OPTIONS":
	default:
		method = "OTHER"
	}
	class := fmt.Sprintf("%dxx", status/100)
	key := method + "\x00" + class + "\x00" + group
	us := uint64(max(int64(0), dur.Microseconds()))
	m.mu.Lock()
	m.httpReqs[key]++
	rs := m.httpRoutes[group]
	if rs == nil {
		rs = &routeStats{}
		m.httpRoutes[group] = rs
	}
	rs.count++
	rs.micros += us
	m.mu.Unlock()
}

func (m *metricsRegistry) observeDB(path string, write bool, ok bool, dur time.Duration) {
	kind := "other"
	base := filepath.Base(path)
	if strings.Contains(base, "control") {
		kind = "control"
	} else if strings.Contains(base, "traffic") {
		kind = "traffic"
	}
	mode := "ro"
	if write {
		mode = "rw"
	}
	outcome := "ok"
	if !ok {
		outcome = "error"
	}
	us := uint64(max(int64(0), dur.Microseconds()))
	m.mu.Lock()
	m.dbTx[kind+"\x00"+mode+"\x00"+outcome]++
	m.dbMicros[kind+"\x00"+mode] += us
	m.mu.Unlock()
}

func (m *metricsRegistry) observeSub(format, status string) {
	if format == "" {
		format = "adaptive"
	}
	if status == "" {
		status = "unknown"
	}
	m.mu.Lock()
	m.subReqs[format+"\x00"+status]++
	m.mu.Unlock()
}

func (m *metricsRegistry) incBgError(component string) {
	if component == "" {
		component = "unknown"
	}
	m.mu.Lock()
	m.bgErrors[component]++
	m.mu.Unlock()
}

type subscriptionMetrics struct {
	At       int64             `json:"at"`
	Requests map[string]uint64 `json:"requests"`
	Dropped  uint64            `json:"dropped"`
}

// The public process writes counters to the existing audit volume. The
// controller only reads this volume, and never trusts arbitrary metric labels.
func (m *metricsRegistry) writeSubscriptionMetrics(store PublicStore) {
	snapshot := subscriptionMetrics{At: time.Now().Unix(), Requests: map[string]uint64{}, Dropped: m.accessDrops.Load()}
	m.mu.Lock()
	for key, count := range m.subReqs {
		snapshot.Requests[key] = count
	}
	m.mu.Unlock()
	atomicWrite(filepath.Join(store.accessDir(), ".metrics.json"), canonical(snapshot), 0644)
}

func exportSubscriptionMetrics(ctx context.Context, store PublicStore) {
	defer recoverRuntimePanic("subscription_metrics")
	var lastPayload string
	var lastWrite time.Time
	for {
		if err := Attempt(func() {
			snapshot := subscriptionMetrics{At: time.Now().Unix(), Requests: map[string]uint64{}, Dropped: globalMetrics.accessDrops.Load()}
			globalMetrics.mu.Lock()
			for key, count := range globalMetrics.subReqs {
				snapshot.Requests[key] = count
			}
			globalMetrics.mu.Unlock()
			sig := string(canonical(M{"requests": snapshot.Requests, "dropped": snapshot.Dropped}))
			if sig == lastPayload && !lastWrite.IsZero() && time.Since(lastWrite) < 10*time.Second {
				return
			}
			atomicWrite(filepath.Join(store.accessDir(), ".metrics.json"), canonical(snapshot), 0644)
			lastPayload = sig
			lastWrite = time.Now()
		}); err != nil {
			logInternalError("subscription_metrics", err)
		}
		if stopped(ctx, 5*time.Second) {
			return
		}
	}
}

func readSubscriptionMetrics(store PublicStore) (subscriptionMetrics, bool) {
	var snapshot subscriptionMetrics
	err := Attempt(func() {
		decode(readLimited(filepath.Join(store.accessDir(), ".metrics.json"), 16384), &snapshot)
	})
	age := time.Now().Unix() - snapshot.At
	if err != nil || age < 0 || age > 20 || snapshot.Requests == nil {
		return subscriptionMetrics{}, false
	}
	for key := range snapshot.Requests {
		format, status, ok := strings.Cut(key, "\x00")
		if !ok || (!contains(subscriptionFiles, format) && format != "adaptive" && format != "invalid" && format != "portal") ||
			(status != "delivered" && status != "blocked_bot") {
			return subscriptionMetrics{}, false
		}
	}
	return snapshot, true
}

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

	fmt.Fprintf(&b, "# HELP sbctl_info Controller build metadata.\n# TYPE sbctl_info gauge\nsbctl_info{version=\"%s\",go=\"%s\"} 1\n", promEscape(Version), promEscape(runtime.Version()))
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
			fmt.Fprintf(&b, "sbctl_http_requests_total{method=\"%s\",status_class=\"%s\",route=\"%s\"} %d\n", promEscape(p[0]), promEscape(p[1]), promEscape(p[2]), httpSnap[k])
		}
	}
	if len(routeSnap) > 0 {
		b.WriteString("# HELP sbctl_http_request_duration_seconds_sum Total HTTP request duration in seconds.\n# TYPE sbctl_http_request_duration_seconds_sum counter\n")
		keys := sortedMapKeys(routeSnap)
		for _, k := range keys {
			fmt.Fprintf(&b, "sbctl_http_request_duration_seconds_sum{route=\"%s\"} %.6f\n", promEscape(k), float64(routeSnap[k].micros)/1e6)
		}
		b.WriteString("# HELP sbctl_http_request_duration_seconds_count Total HTTP request count by route.\n# TYPE sbctl_http_request_duration_seconds_count counter\n")
		for _, k := range keys {
			fmt.Fprintf(&b, "sbctl_http_request_duration_seconds_count{route=\"%s\"} %d\n", promEscape(k), routeSnap[k].count)
		}
	}
	if len(dbSnap) > 0 {
		b.WriteString("# HELP sbctl_db_transactions_total Total SQLite transactions.\n# TYPE sbctl_db_transactions_total counter\n")
		for _, k := range sortedMapKeys(dbSnap) {
			p := strings.SplitN(k, "\x00", 3)
			fmt.Fprintf(&b, "sbctl_db_transactions_total{db=\"%s\",mode=\"%s\",outcome=\"%s\"} %d\n", promEscape(p[0]), promEscape(p[1]), promEscape(p[2]), dbSnap[k])
		}
	}
	if len(dbDurSnap) > 0 {
		b.WriteString("# HELP sbctl_db_transaction_duration_seconds_sum Total SQLite transaction duration in seconds.\n# TYPE sbctl_db_transaction_duration_seconds_sum counter\n")
		for _, k := range sortedMapKeys(dbDurSnap) {
			p := strings.SplitN(k, "\x00", 2)
			fmt.Fprintf(&b, "sbctl_db_transaction_duration_seconds_sum{db=\"%s\",mode=\"%s\"} %.6f\n", promEscape(p[0]), promEscape(p[1]), float64(dbDurSnap[k])/1e6)
		}
	}
	if len(subSnap) > 0 {
		b.WriteString("# HELP sbctl_subscription_requests_total Total public subscription requests.\n# TYPE sbctl_subscription_requests_total counter\n")
		for _, k := range sortedMapKeys(subSnap) {
			p := strings.SplitN(k, "\x00", 2)
			fmt.Fprintf(&b, "sbctl_subscription_requests_total{format=\"%s\",status=\"%s\"} %d\n", promEscape(p[0]), promEscape(p[1]), subSnap[k])
		}
	}
	if len(bgSnap) > 0 {
		b.WriteString("# HELP sbctl_background_errors_total Total background component errors.\n# TYPE sbctl_background_errors_total counter\n")
		for _, k := range sortedMapKeys(bgSnap) {
			fmt.Fprintf(&b, "sbctl_background_errors_total{component=\"%s\"} %d\n", promEscape(k), bgSnap[k])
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

type statusResponseWriter struct {
	http.ResponseWriter
	status int
	bytes  int
}

func (w *statusResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

func (w *statusResponseWriter) WriteHeader(code int) {
	if w.status == 0 {
		w.status = code
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusResponseWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += n
	return n, err
}

func (w *statusResponseWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}
