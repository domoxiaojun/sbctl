package sbctl

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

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
