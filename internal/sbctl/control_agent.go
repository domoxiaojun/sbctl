package sbctl

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	agentRegistrationLifetime  = 15 * time.Minute
	agentHeartbeatTimeoutSecs  = 60
	agentHeartbeatIntervalSecs = 15
	maxLiveHistoryPoints       = 60
	maxLiveStreamSubscribers   = 64
	liveFreshnessWindow        = 30 * time.Second
)

func hashToken(value string) string { return hash([]byte(value)) }

func bearer(r *http.Request) string {
	value := strings.TrimSpace(r.Header.Get("Authorization"))
	if strings.HasPrefix(value, "Bearer ") {
		return strings.TrimSpace(strings.TrimPrefix(value, "Bearer "))
	}
	return ""
}

type LiveRateItem struct {
	Tag         string `json:"tag"`
	UploadBps   int64  `json:"upload_bps"`
	DownloadBps int64  `json:"download_bps"`
}

type LivePoint struct {
	Timestamp         string `json:"timestamp"`
	UploadBps         int64  `json:"upload_bps"`
	DownloadBps       int64  `json:"download_bps"`
	ActiveConnections int    `json:"active_connections"`
	SampledNodes      int    `json:"sampled_nodes"`
	RateNodes         int    `json:"rate_nodes"`
}

type liveSample struct {
	RateValid         bool                `json:"rate_valid"`
	SampledAt         time.Time           `json:"sampled_at"`
	UploadBps         int64               `json:"upload_bps"`
	DownloadBps       int64               `json:"download_bps"`
	ActiveConnections int                 `json:"active_connections"`
	Inbounds          []LiveRateItem      `json:"inbounds"`
	Outbounds         []LiveRateItem      `json:"outbounds"`
	ActiveItems       []TrafficConnection `json:"active_items"`
	Targets           *nodeLiveTargets    `json:"targets"`
}

type NodeLiveState struct {
	liveSample
	ReceivedAt        time.Time   `json:"-"`
	History           []LivePoint `json:"history"`
	RuntimeEpoch      string      `json:"-"`
	ConfigEventSeq    int64       `json:"-"`
	SemanticHash      string      `json:"-"`
	ConfigExternal    bool        `json:"-"`
	registeredAt      time.Time
	configObservedAt  time.Time
	prevConnSampledAt time.Time            `json:"-"`
	prevConnBytes     map[string][2]uint64 `json:"-"`
	connRates         map[string][2]int64  `json:"-"`
}

type cachedAgentAuth struct {
	nodeID            string
	managementAddress string
	lastSeen          string
	version           string
	expires           time.Time
}

type cachedLiveFrame struct {
	seq     uint64
	builtAt time.Time
	payload []byte
}

type pollSession struct {
	ch     chan struct{}
	cancel context.CancelFunc
}

// AgentHub coordinates zero-polling in-memory command wakeup, receipt delivery,
// and real-time live traffic streaming across goroutines.
type AgentHub struct {
	mu                    sync.RWMutex
	cmdSignals            map[string]chan struct{}
	pollSessions          map[string]*pollSession
	receiptWait           map[string]chan struct{}
	liveNodes             map[string]*NodeLiveState
	liveSubs              map[chan struct{}]string
	exportSignal          chan struct{}
	workSignal            chan struct{}
	publishFingerprints   map[string]string
	agentAuth             map[string]cachedAgentAuth
	idempMu               sync.Mutex
	idempLocks            map[string]*idempLockEntry
	ephemeralIdemp        map[string]ephemeralIdempEntry
	authGen               uint64
	liveSeq               uint64
	liveFrames            map[string]cachedLiveFrame
	startedAt             time.Time
	workerRunning         atomic.Bool
	liveMinuteFlushActive atomic.Bool
	workerStartedUnix     atomic.Int64
	workerHeartbeatUnix   atomic.Int64
}

func NewAgentHub() *AgentHub {
	return &AgentHub{
		cmdSignals:          map[string]chan struct{}{},
		pollSessions:        map[string]*pollSession{},
		receiptWait:         map[string]chan struct{}{},
		liveNodes:           map[string]*NodeLiveState{},
		liveSubs:            map[chan struct{}]string{},
		workSignal:          make(chan struct{}, 1),
		publishFingerprints: map[string]string{},
		agentAuth:           map[string]cachedAgentAuth{},
		idempLocks:          map[string]*idempLockEntry{},
		ephemeralIdemp:      map[string]ephemeralIdempEntry{},
		liveFrames:          map[string]cachedLiveFrame{},
		startedAt:           time.Now().UTC(),
	}
}

func (h *AgentHub) startWorker() {
	nowUnix := time.Now().Unix()
	h.workerStartedUnix.Store(nowUnix)
	h.workerHeartbeatUnix.Store(nowUnix)
	h.workerRunning.Store(true)
}

func (h *AgentHub) beatWorker() {
	h.workerHeartbeatUnix.Store(time.Now().Unix())
}

func (h *AgentHub) stopWorker() {
	h.workerRunning.Store(false)
}

func (h *AgentHub) NotifyWork() {
	if h == nil || h.workSignal == nil {
		return
	}
	select {
	case h.workSignal <- struct{}{}:
	default:
	}
}

func (h *AgentHub) WorkSignal() <-chan struct{} {
	if h == nil {
		return nil
	}
	return h.workSignal
}

func (h *AgentHub) shouldSkipPublish(uid, fp string) bool {
	if h == nil || fp == "" {
		return false
	}
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.publishFingerprints[uid] == fp
}

func (h *AgentHub) rememberPublish(uid, fp string) {
	if h == nil || fp == "" {
		return
	}
	h.mu.Lock()
	if h.publishFingerprints == nil {
		h.publishFingerprints = map[string]string{}
	}
	h.publishFingerprints[uid] = fp
	h.mu.Unlock()
}

func (h *AgentHub) invalidatePublish(uid string) {
	if h == nil {
		return
	}
	h.mu.Lock()
	if uid == "" {
		clear(h.publishFingerprints)
	} else {
		delete(h.publishFingerprints, uid)
	}
	h.mu.Unlock()
}

func (h *AgentHub) workerStatus() (running, alive bool, lastBeat string, uptimeSecs int64) {
	if !h.startedAt.IsZero() {
		uptimeSecs = max(int64(0), int64(time.Since(h.startedAt).Seconds()))
	}
	running = h.workerRunning.Load()
	last := h.workerHeartbeatUnix.Load()
	if last > 0 {
		lastBeat = time.Unix(last, 0).UTC().Format(time.RFC3339)
		alive = !running || time.Now().Unix()-last <= 30
	} else {
		alive = !running
	}
	return running, alive, lastBeat, uptimeSecs
}
