package sbctl

import (
	"context"
	"encoding/json"
	"net/http"
	"sbctl/internal/agent"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	agentRegistrationLifetime  = 15 * time.Minute
	agentHeartbeatTimeoutSecs  = 60
	agentHeartbeatIntervalSecs = 30
	maxLiveHistoryPoints       = 60
	maxLiveStreamSubscribers   = 64
	maxStateEventSubscribers   = 64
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
	nodeName          string
	region            string
	managementAddress string
	lastSeen          string
	version           string
	imageDigest       string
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

type agentAllowlistSnapshot = agent.AllowlistSnapshot

type stateEvent struct {
	Version uint64   `json:"version"`
	Scopes  []string `json:"scopes"`
}

// AgentHub coordinates zero-polling in-memory command wakeup, receipt delivery,
// and real-time live traffic streaming across goroutines.
type AgentHub struct {
	mu                    sync.RWMutex
	cmdSignals            map[string]chan struct{}
	pollSessions          map[string]*pollSession
	receiptWait           map[string]chan struct{}
	liveNodes             map[string]*NodeLiveState
	hostMetrics           map[string]*nodeHostMetricsState
	liveSubs              map[chan struct{}]string
	stateSubs             map[chan stateEvent]struct{}
	stateVersion          atomic.Uint64
	exportSignal          chan struct{}
	workSignal            chan struct{}
	pendingHealthNodes    map[string]bool
	lastHealthQueued      map[string]time.Time
	publishFingerprints   map[string]string
	agentAuth             map[string]cachedAgentAuth
	idempMu               sync.Mutex
	idempLocks            map[string]*idempLockEntry
	ephemeralIdemp        map[string]ephemeralIdempEntry
	authGen               uint64
	liveSeq               uint64
	liveFrames            map[string]cachedLiveFrame
	allowlistMu           sync.RWMutex
	allowlistValid        bool
	allowlistGen          uint64
	allowlistAt           time.Time
	allowlistSnap         agentAllowlistSnapshot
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
		hostMetrics:         map[string]*nodeHostMetricsState{},
		liveSubs:            map[chan struct{}]string{},
		stateSubs:           map[chan stateEvent]struct{}{},
		workSignal:          make(chan struct{}, 1),
		pendingHealthNodes:  map[string]bool{},
		lastHealthQueued:    map[string]time.Time{},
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

func (h *AgentHub) getAgentAllowlist(loader func() (agentAllowlistSnapshot, error)) agentAllowlistSnapshot {
	if h == nil {
		snap, _ := loader()
		return snap
	}
	nowTime := time.Now()
	h.allowlistMu.RLock()
	if h.allowlistValid && nowTime.Sub(h.allowlistAt) < 60*time.Second {
		snap := h.allowlistSnap
		h.allowlistMu.RUnlock()
		return snap
	}
	gen := h.allowlistGen
	fallback := h.allowlistSnap
	h.allowlistMu.RUnlock()
	snap, err := loader()
	if err != nil {
		// Never poison the cache with an empty zero snapshot on transient SQLite errors.
		return fallback
	}
	h.allowlistMu.Lock()
	if h.allowlistGen == gen {
		h.allowlistSnap = snap
		h.allowlistAt = time.Now()
		h.allowlistValid = true
	}
	h.allowlistMu.Unlock()
	return snap
}

func (h *AgentHub) invalidateAgentAllowlist() {
	if h == nil {
		return
	}
	h.allowlistMu.Lock()
	h.allowlistGen++
	h.allowlistValid = false
	h.allowlistSnap = agentAllowlistSnapshot{}
	h.allowlistMu.Unlock()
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

func (h *AgentHub) StateVersion() uint64 {
	if h == nil {
		return 0
	}
	return h.stateVersion.Load()
}

func (h *AgentHub) SubscribeState() (<-chan stateEvent, func()) {
	ch := make(chan stateEvent, 8)
	h.mu.Lock()
	if h.stateSubs == nil {
		h.stateSubs = map[chan stateEvent]struct{}{}
	}
	if len(h.stateSubs) >= maxStateEventSubscribers {
		h.mu.Unlock()
		fail("STREAM_BUSY", "状态推送连接数已达上限，请稍后重试", 429)
	}
	h.stateSubs[ch] = struct{}{}
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.stateSubs, ch)
		h.mu.Unlock()
	}
}

func (h *AgentHub) NotifyStateChange(scopes ...string) {
	if h == nil {
		return
	}
	ver := h.stateVersion.Add(1)
	if len(scopes) == 0 {
		scopes = []string{"overview"}
	}
	ev := stateEvent{Version: ver, Scopes: scopes}
	h.mu.RLock()
	for ch := range h.stateSubs {
		select {
		case ch <- ev:
		default:
			// Coalesce burst updates for slow receivers.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- ev:
			default:
			}
		}
	}
	h.mu.RUnlock()
}

func (h *AgentHub) WorkSignal() <-chan struct{} {
	if h == nil {
		return nil
	}
	return h.workSignal
}

// QueueNodeHealthCheck schedules a debounced post-change endpoint probe and TLS check
// for nodeID on the active Worker loop without spawning detached goroutines.
func (h *AgentHub) QueueNodeHealthCheck(nodeID string) {
	if h == nil || nodeID == "" {
		return
	}
	nowTime := time.Now()
	h.mu.Lock()
	if h.pendingHealthNodes == nil {
		h.pendingHealthNodes = map[string]bool{}
	}
	if h.lastHealthQueued == nil {
		h.lastHealthQueued = map[string]time.Time{}
	}
	if prev, ok := h.lastHealthQueued[nodeID]; ok && nowTime.Sub(prev) < 5*time.Second {
		h.mu.Unlock()
		return
	}
	h.lastHealthQueued[nodeID] = nowTime
	h.pendingHealthNodes[nodeID] = true
	h.mu.Unlock()
	h.NotifyWork()
}

func (h *AgentHub) DrainNodeHealthChecks() []string {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.pendingHealthNodes) == 0 {
		return nil
	}
	out := make([]string, 0, len(h.pendingHealthNodes))
	for id := range h.pendingHealthNodes {
		out = append(out, id)
	}
	clear(h.pendingHealthNodes)
	sort.Strings(out)
	return out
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

func (h *AgentHub) currentAuthGen() uint64 {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.authGen
}

func (h *AgentHub) lookupAgentAuth(tokenHash string, at time.Time) (cachedAgentAuth, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	if h.agentAuth == nil {
		return cachedAgentAuth{}, false
	}
	entry, ok := h.agentAuth[tokenHash]
	if !ok || !at.Before(entry.expires) {
		return cachedAgentAuth{}, false
	}
	return entry, true
}

func (h *AgentHub) storeAgentAuth(tokenHash string, entry cachedAgentAuth, expectedGen uint64) {
	nowTime := time.Now()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.authGen != expectedGen {
		return
	}
	if h.agentAuth == nil {
		h.agentAuth = map[string]cachedAgentAuth{}
	}
	if len(h.agentAuth) >= 512 {
		for k, v := range h.agentAuth {
			if !nowTime.Before(v.expires) {
				delete(h.agentAuth, k)
			}
		}
		if len(h.agentAuth) >= 512 {
			keys := make([]string, 0, len(h.agentAuth))
			for k := range h.agentAuth {
				keys = append(keys, k)
			}
			sort.Slice(keys, func(i, j int) bool {
				return h.agentAuth[keys[i]].expires.Before(h.agentAuth[keys[j]].expires)
			})
			evict := min(64, len(keys))
			for _, k := range keys[:evict] {
				delete(h.agentAuth, k)
			}
		}
	}
	h.agentAuth[tokenHash] = entry
}

func (h *AgentHub) touchAgentAuthLastSeen(tokenHash, lastSeen string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.agentAuth != nil {
		if entry, ok := h.agentAuth[tokenHash]; ok && entry.lastSeen < lastSeen {
			entry.lastSeen = lastSeen
			h.agentAuth[tokenHash] = entry
		}
	}
}

func (h *AgentHub) invalidateAgentAuth(nodeID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.authGen++
	if h.agentAuth != nil {
		if nodeID == "" {
			h.agentAuth = map[string]cachedAgentAuth{}
		} else {
			for k, entry := range h.agentAuth {
				if entry.nodeID == nodeID {
					delete(h.agentAuth, k)
				}
			}
		}
	}
}

func (h *AgentHub) removeNode(nodeID string) {
	h.resetNode(nodeID, false)
}

// A replacement is a new live session even when its logical node ID persists.
// Keep durable snapshots, traffic history, command rows and other nodes intact.
func (h *AgentHub) resetNode(nodeID string, registered bool) {
	if nodeID == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.authGen++
	for k, entry := range h.agentAuth {
		if entry.nodeID == nodeID {
			delete(h.agentAuth, k)
		}
	}
	if sess := h.pollSessions[nodeID]; sess != nil {
		sess.cancel()
		delete(h.pollSessions, nodeID)
	}
	delete(h.liveNodes, nodeID)
	delete(h.hostMetrics, nodeID)
	delete(h.pendingHealthNodes, nodeID)
	delete(h.lastHealthQueued, nodeID)
	if registered {
		h.liveNodes[nodeID] = &NodeLiveState{registeredAt: time.Now().UTC()}
	}
	delete(h.cmdSignals, nodeID)
	h.liveFrames = map[string]cachedLiveFrame{}
	h.liveSeq++
}

func (h *AgentHub) LiveFrameWithAnnotator(nodeIDs []string, annotate func(M)) []byte {
	return h.LiveFrameForUserWithAnnotator(nodeIDs, "", annotate)
}

func (h *AgentHub) LiveFrameForUserWithAnnotator(nodeIDs []string, userID string, annotate func(M)) []byte {
	key := strings.Join(nodeIDs, ",") + "|u:" + userID
	nowTime := time.Now()
	h.mu.RLock()
	seq := h.liveSeq
	if h.liveFrames != nil {
		if frame, ok := h.liveFrames[key]; ok && frame.seq == seq && nowTime.Sub(frame.builtAt) < time.Second {
			h.mu.RUnlock()
			return frame.payload
		}
	}
	h.mu.RUnlock()

	snap := h.LiveSnapshotForUser(nodeIDs, userID)
	if annotate != nil {
		annotate(snap)
	}
	payload := canonical(snap)
	h.mu.Lock()
	if h.liveFrames == nil || len(h.liveFrames) > 64 {
		h.liveFrames = map[string]cachedLiveFrame{}
	}
	h.liveFrames[key] = cachedLiveFrame{seq: seq, builtAt: nowTime, payload: payload}
	h.mu.Unlock()
	return payload
}

func (h *AgentHub) ClearLiveFrames() {
	h.mu.Lock()
	h.liveFrames = map[string]cachedLiveFrame{}
	h.mu.Unlock()
}

func (h *AgentHub) commandChan(nodeID string) chan struct{} {
	h.mu.Lock()
	defer h.mu.Unlock()
	ch, ok := h.cmdSignals[nodeID]
	if !ok {
		ch = make(chan struct{}, 1)
		h.cmdSignals[nodeID] = ch
	}
	return ch
}

func (h *AgentHub) notifyCommand(nodeID string) {
	ch := h.commandChan(nodeID)
	select {
	case ch <- struct{}{}:
	default:
	}
	h.mu.RLock()
	sess := h.pollSessions[nodeID]
	h.mu.RUnlock()
	if sess != nil {
		select {
		case sess.ch <- struct{}{}:
		default:
		}
	}
}

func (h *AgentHub) registerPollSession(nodeID string, parent context.Context) (context.Context, <-chan struct{}, func()) {
	pollCtx, cancel := context.WithCancel(parent)
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	if h.pollSessions == nil {
		h.pollSessions = map[string]*pollSession{}
	}
	hadPending := false
	if prev := h.pollSessions[nodeID]; prev != nil {
		select {
		case <-prev.ch:
			hadPending = true
		default:
		}
		prev.cancel()
	}
	if cmdCh, ok := h.cmdSignals[nodeID]; ok {
		select {
		case <-cmdCh:
			hadPending = true
		default:
		}
	}
	if hadPending {
		ch <- struct{}{}
	}
	sess := &pollSession{ch: ch, cancel: cancel}
	h.pollSessions[nodeID] = sess
	h.mu.Unlock()
	return pollCtx, ch, func() {
		cancel()
		h.mu.Lock()
		if h.pollSessions[nodeID] == sess {
			delete(h.pollSessions, nodeID)
		}
		h.mu.Unlock()
	}
}

func (h *AgentHub) registerReceiptWaiter(cmdID string) (chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	h.receiptWait[cmdID] = ch
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		delete(h.receiptWait, cmdID)
		h.mu.Unlock()
	}
}

func (h *AgentHub) notifyReceipt(cmdID string) {
	h.mu.RLock()
	ch, ok := h.receiptWait[cmdID]
	h.mu.RUnlock()
	if ok {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func (h *AgentHub) SubscribeLive(node string) (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	if len(h.liveSubs) >= maxLiveStreamSubscribers {
		h.mu.Unlock()
		fail("STREAM_BUSY", "实时流连接数已达上限，请稍后重试", 429)
	}
	h.liveSubs[ch] = node
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if _, ok := h.liveSubs[ch]; ok {
			delete(h.liveSubs, ch)
		}
		h.mu.Unlock()
	}
}

func (h *AgentHub) Subscribers(node string) int {
	h.mu.RLock()
	defer h.mu.RUnlock()
	count := 0
	for _, filter := range h.liveSubs {
		if filter == "" || filter == node {
			count++
		}
	}
	return count
}

func (h *AgentHub) updateLive(nodeID string, live M, eventSeq int64, semHash string, ext bool) {
	received := time.Now().UTC()
	sample, valid := readLiveSample(live, received)
	h.applyLive(nodeID, sample, valid, received, eventSeq, semHash, "", ext)
}
func (h *AgentHub) applyLive(nodeID string, sample liveSample, valid bool, received time.Time, eventSeq int64, semHash, epoch string, ext bool) {
	parsedItems := make(map[string][2]uint64, len(sample.ActiveItems))
	if valid && len(sample.ActiveItems) > 0 {
		validItems := make([]TrafficConnection, 0, len(sample.ActiveItems))
		for _, item := range sample.ActiveItems {
			var up, down int64
			if Attempt(func() {
				up = counter(item.Upload)
				down = counter(item.Download)
			}) == nil {
				parsedItems[item.ID] = [2]uint64{uint64(up), uint64(down)}
				validItems = append(validItems, item)
			}
		}
		sample.ActiveItems = validItems
	}
	subs := func() []chan struct{} {
		h.mu.Lock()
		defer h.mu.Unlock()
		st, ok := h.liveNodes[nodeID]
		if !ok {
			st = &NodeLiveState{}
			h.liveNodes[nodeID] = st
		}
		// A report already being ingested during re-registration or during
		// a newer report cannot restore the previous runtime's fast path.
		if received.Before(st.registeredAt) {
			return nil
		}
		if eventSeq > 0 && !received.Before(st.configObservedAt) {
			st.configObservedAt = received
			st.ConfigEventSeq = eventSeq
			st.SemanticHash = semHash
			st.RuntimeEpoch = epoch
			st.ConfigExternal = ext
		}
		if !valid || !sample.SampledAt.After(st.SampledAt) {
			return nil
		}
		prevSampledAt := st.SampledAt
		nextConnBytes := make(map[string][2]uint64, len(parsedItems))
		var nextConnRates map[string][2]int64
		if len(parsedItems) > 0 {
			elapsed := sample.SampledAt.Sub(prevSampledAt)
			calcRate := !prevSampledAt.IsZero() && elapsed > 0 && elapsed <= 15*time.Second && sample.RateValid && len(st.prevConnBytes) > 0
			if calcRate {
				nextConnRates = make(map[string][2]int64, len(parsedItems))
			}
			for id, pair := range parsedItems {
				up, down := pair[0], pair[1]
				nextConnBytes[id] = pair
				if calcRate {
					if prev, ok := st.prevConnBytes[id]; ok && up >= prev[0] && down >= prev[1] {
						upBps := int64(float64(up-prev[0]) / elapsed.Seconds())
						downBps := int64(float64(down-prev[1]) / elapsed.Seconds())
						nextConnRates[id] = [2]int64{upBps, downBps}
					}
				}
			}
		}
		st.prevConnSampledAt = sample.SampledAt
		st.prevConnBytes = nextConnBytes
		st.connRates = nextConnRates
		st.liveSample = sample
		st.ReceivedAt = received
		point := LivePoint{
			Timestamp:         sample.SampledAt.UTC().Format(time.RFC3339Nano),
			UploadBps:         sample.UploadBps,
			DownloadBps:       sample.DownloadBps,
			ActiveConnections: sample.ActiveConnections,
			SampledNodes:      1,
		}
		if sample.RateValid {
			point.RateNodes = 1
		}
		st.History = append(st.History, point)
		if len(st.History) > maxLiveHistoryPoints {
			st.History = append([]LivePoint(nil), st.History[len(st.History)-maxLiveHistoryPoints:]...)
		}
		h.liveSeq++
		out := make([]chan struct{}, 0, len(h.liveSubs))
		for ch, filter := range h.liveSubs {
			if filter == "" || filter == nodeID {
				out = append(out, ch)
			}
		}
		return out
	}()

	for _, ch := range subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func readLiveSample(raw M, received time.Time) (liveSample, bool) {
	var s liveSample
	if raw["upload_bps"] == nil || raw["download_bps"] == nil || raw["active_connections"] == nil {
		return s, false
	}
	if json.Unmarshal(canonical(raw), &s) != nil || s.SampledAt.IsZero() || s.SampledAt.After(received.Add(5*time.Second)) {
		return s, false
	}
	if s.UploadBps < 0 || s.DownloadBps < 0 || s.ActiveConnections < 0 {
		return s, false
	}
	for _, rates := range [][]LiveRateItem{s.Inbounds, s.Outbounds} {
		for _, rate := range rates {
			if rate.UploadBps < 0 || rate.DownloadBps < 0 {
				return s, false
			}
		}
	}
	for _, item := range s.ActiveItems {
		if err := Attempt(func() { counter(item.Upload); counter(item.Download) }); err != nil {
			return s, false
		}
	}
	if len(s.ActiveItems) > 500 {
		sort.Slice(s.ActiveItems, func(i, j int) bool {
			ti := counter(s.ActiveItems[i].Upload) + counter(s.ActiveItems[i].Download)
			tj := counter(s.ActiveItems[j].Upload) + counter(s.ActiveItems[j].Download)
			if ti != tj {
				return ti > tj
			}
			return s.ActiveItems[i].ID < s.ActiveItems[j].ID
		})
		s.ActiveItems = s.ActiveItems[:500]
	}
	if s.Targets != nil && !s.Targets.valid(s.ActiveConnections) {
		s.Targets = nil
	}
	if raw["rate_valid"] == nil {
		// Pre-window agents only reported numeric rates. Intermediate agents exposed
		// their measurement window in the per-target snapshot.
		s.RateValid = raw["targets"] == nil || (s.Targets != nil && s.Targets.WindowMS > 0)
	}
	if !s.RateValid {
		s.UploadBps, s.DownloadBps = 0, 0
		s.Inbounds, s.Outbounds = nil, nil
	}
	return s, true
}

func (h *AgentHub) ObservedConfigEvent(nodeID string) (int64, string, string, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	// Polls keep the agent online, but cannot refresh old config evidence.
	if st := h.liveNodes[nodeID]; st != nil && time.Since(st.configObservedAt) <= agentHeartbeatTimeoutSecs*time.Second {
		return st.ConfigEventSeq, st.SemanticHash, st.RuntimeEpoch, st.ConfigExternal
	}
	return 0, "", "", false
}

func (h *AgentHub) LiveSnapshot(nodeIDs []string) M {
	return h.LiveSnapshotForUser(nodeIDs, "")
}

func (h *AgentHub) LiveSnapshotForUser(nodeIDs []string, userID string) M {
	userID = strings.TrimSpace(userID)
	type copiedNodeState struct {
		id            string
		sampledAt     time.Time
		receivedAt    time.Time
		rateValid     bool
		uploadBps     int64
		downloadBps   int64
		activeConns   int
		inbounds      []LiveRateItem
		outbounds     []LiveRateItem
		history       []LivePoint
		activeItems   []TrafficConnection
		targets       *nodeLiveTargets
		connRates     map[string][2]int64
		prevConnBytes map[string][2]uint64
	}
	copied := make([]copiedNodeState, 0, len(nodeIDs))
	h.mu.RLock()
	for _, id := range nodeIDs {
		st := h.liveNodes[id]
		if st == nil || st.SampledAt.IsZero() {
			continue
		}
		copied = append(copied, copiedNodeState{
			id:            id,
			sampledAt:     st.SampledAt,
			receivedAt:    st.ReceivedAt,
			rateValid:     st.RateValid,
			uploadBps:     st.UploadBps,
			downloadBps:   st.DownloadBps,
			activeConns:   st.ActiveConnections,
			inbounds:      st.Inbounds,
			outbounds:     st.Outbounds,
			history:       slices.Clone(st.History),
			activeItems:   st.ActiveItems,
			targets:       st.Targets,
			connRates:     st.connRates,
			prevConnBytes: st.prevConnBytes,
		})
	}
	h.mu.RUnlock()

	asOf := time.Now().UTC()
	cutoff := asOf.Add(-liveFreshnessWindow)
	var latestSample time.Time
	freshNodes, rateNodes := 0, 0
	var totalUp, totalDown int64
	totalActive := 0
	nodes := []M{}
	type activeCandidate struct {
		node    string
		item    *TrafficConnection
		upBps   int64
		downBps int64
		bytes   uint64
	}
	var candidates []activeCandidate
	var targets []*nodeLiveTargets
	activeItems := []M{}
	var mergedHistory []LivePoint

	for i := range copied {
		st := &copied[i]
		id := st.id
		fresh := !st.sampledAt.Before(cutoff) && !st.receivedAt.Before(cutoff)
		if st.sampledAt.After(latestSample) {
			latestSample = st.sampledAt
		}
		inbounds, outbounds := []LiveRateItem{}, []LiveRateItem{}
		up, down, act := st.uploadBps, st.downloadBps, st.activeConns
		if fresh {
			freshNodes++
			if st.rateValid {
				rateNodes++
			}
			inbounds = append(inbounds, st.inbounds...)
			outbounds = append(outbounds, st.outbounds...)
		} else {
			up, down, act = 0, 0, 0
		}
		var userNodeUp, userNodeDown int64
		userNodeAct := 0
		if fresh {
			if userID == "" && st.targets != nil {
				targets = append(targets, st.targets)
			}
			for j := range st.activeItems {
				item := &st.activeItems[j]
				if userID != "" && strings.TrimSpace(item.User) != userID {
					continue
				}
				var upBps, downBps int64
				if st.rateValid {
					if rate, ok := st.connRates[item.ID]; ok {
						upBps, downBps = rate[0], rate[1]
					}
				}
				var total uint64
				if pair, ok := st.prevConnBytes[item.ID]; ok {
					total = pair[0] + pair[1]
				}
				if userID != "" {
					userNodeUp += upBps
					userNodeDown += downBps
					userNodeAct++
				}
				candidates = append(candidates, activeCandidate{id, item, upBps, downBps, total})
			}
		}
		if userID != "" {
			up, down, act = userNodeUp, userNodeDown, userNodeAct
		}
		totalUp += up
		totalDown += down
		totalActive += act
		nodeHistory := st.history
		if userID != "" {
			nodeHistory = []LivePoint{}
		}
		nodes = append(nodes, M{
			"node_id":            id,
			"sampled_at":         st.sampledAt.UTC().Format(time.RFC3339Nano),
			"received_at":        st.receivedAt.Format(time.RFC3339Nano),
			"fresh":              fresh,
			"rate_valid":         fresh && st.rateValid,
			"upload_bps":         up,
			"download_bps":       down,
			"active_connections": act,
			"inbounds":           inbounds,
			"outbounds":          outbounds,
			"history":            nodeHistory,
		})
		if len(nodeIDs) == 1 && userID == "" {
			mergedHistory = append([]LivePoint(nil), st.history...)
		}
	}

	if len(nodeIDs) > 1 && userID == "" {
		// Nodes report independently with slight clock/network jitter (1-10s).
		// Aggregate onto a uniform 5-second grid using a bounded 10-second carry-forward
		// per node so a single node arriving 0.3s late never causes false cliff drops
		// or rate_nodes oscillation, while genuinely offline nodes still drop out cleanly.
		const bucketSec = int64(5)
		const maxCarrySec = int64(10)
		type timedSample struct {
			ts  int64
			pt  LivePoint
		}
		perNode := make([][]timedSample, 0, len(copied))
		var minTs, maxTs int64
		for i := range copied {
			st := &copied[i]
			if len(st.history) == 0 {
				continue
			}
			series := make([]timedSample, 0, len(st.history))
			for _, sample := range st.history {
				sec := stamp(sample.Timestamp).Unix()
				if sec <= 0 {
					continue
				}
				if minTs == 0 || sec < minTs {
					minTs = sec
				}
				if sec > maxTs {
					maxTs = sec
				}
				series = append(series, timedSample{ts: sec, pt: sample})
			}
			if len(series) > 0 {
				perNode = append(perNode, series)
			}
		}
		if maxTs > 0 {
			endBucket := (maxTs / bucketSec) * bucketSec
			startBucket := (minTs / bucketSec) * bucketSec
			windowStart := endBucket - int64(maxLiveHistoryPoints-1)*bucketSec
			if startBucket < windowStart {
				startBucket = windowStart
			}
			cursors := make([]int, len(perNode))
			for b := startBucket; b <= endBucket; b += bucketSec {
				bucketEnd := b + bucketSec - 1
				var pt LivePoint
				for idx, series := range perNode {
					cur := cursors[idx]
					for cur+1 < len(series) && series[cur+1].ts <= bucketEnd {
						cur++
					}
					cursors[idx] = cur
					s := series[cur]
					if s.ts > bucketEnd || b-s.ts > maxCarrySec {
						continue
					}
					pt.UploadBps += s.pt.UploadBps
					pt.DownloadBps += s.pt.DownloadBps
					pt.ActiveConnections += s.pt.ActiveConnections
					pt.SampledNodes++
					pt.RateNodes += s.pt.RateNodes
				}
				if pt.SampledNodes > 0 {
					pt.Timestamp = time.Unix(b, 0).UTC().Format(time.RFC3339)
					mergedHistory = append(mergedHistory, pt)
				}
			}
		}
		if len(mergedHistory) > maxLiveHistoryPoints {
			mergedHistory = mergedHistory[len(mergedHistory)-maxLiveHistoryPoints:]
		}
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		rateI := candidates[i].upBps + candidates[i].downBps
		rateJ := candidates[j].upBps + candidates[j].downBps
		if rateI != rateJ {
			return rateI > rateJ
		}
		return candidates[i].bytes > candidates[j].bytes
	})
	for _, cand := range candidates[:min(len(candidates), 100)] {
		item := cand.item
		chain := item.Chain
		if chain == nil {
			chain = []string{}
		}
		row := M{
			"node_id":        cand.node,
			"connection_id":  item.ID,
			"inbound_id":     item.InboundID,
			"inbound":        item.Inbound,
			"inbound_type":   item.InboundType,
			"network":        item.Network,
			"domain":         item.Domain,
			"destination":    item.Destination,
			"source":         item.Source,
			"outbound":       item.Outbound,
			"outbound_type":  item.OutboundType,
			"chain":          chain,
			"rule":           item.Rule,
			"upload_bytes":   item.Upload,
			"download_bytes": item.Download,
			"upload_bps":     cand.upBps,
			"download_bps":   cand.downBps,
			"started_at":     item.StartedAt,
			"closed_at":      "",
		}
		if uid := strings.TrimSpace(item.User); uid != "" {
			row["user_id"] = uid
		}
		if srcIP := observedSourceIP(item.Source); srcIP != "" {
			row["source_ip"] = srcIP
		}
		if item.DestinationIP != "" {
			row["destination_ip"] = item.DestinationIP
		}
		if item.RequestedDestination != "" {
			row["requested_destination"] = item.RequestedDestination
		}
		if contains([]string{"requested", "routed", "metadata"}, item.DomainSource) {
			row["domain_source"] = item.DomainSource
		}
		if item.DestinationPort > 0 {
			row["destination_port"] = item.DestinationPort
		}
		activeItems = append(activeItems, row)
	}

	if mergedHistory == nil {
		mergedHistory = []LivePoint{}
	}
	var sampledAt any
	if !latestSample.IsZero() {
		sampledAt = latestSample.UTC().Format(time.RFC3339Nano)
	}
	var rankings M
	if userID != "" {
		domGroups, ipGroups := map[string]*targetTotals{}, map[string]*targetTotals{}
		domConns, ipConns := 0, 0
		for _, cand := range candidates {
			item := cand.item
			if dom := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(item.Domain), ".")); dom != "" {
				domConns++
				addTargets(domGroups, []liveTarget{{
					Name: dom, Active: 1, Up: cand.upBps, Down: cand.downBps,
					Upload: item.Upload, Download: item.Download,
				}}, true)
			}
			if dst := strings.TrimSpace(item.DestinationIP); dst != "" {
				ipConns++
				addTargets(ipGroups, []liveTarget{{
					Name: dst, Active: 1, Up: cand.upBps, Down: cand.downBps,
					Upload: item.Upload, Download: item.Download,
				}}, true)
			}
		}
		rankings = M{
			"sampled_nodes":          freshNodes,
			"rate_nodes":             rateNodes,
			"truncated_nodes":        0,
			"domain_truncated_nodes": 0,
			"ip_truncated_nodes":     0,
			"domain_connections":     domConns,
			"ip_connections":         ipConns,
			"domains":                rankedTargets(domGroups),
			"destination_ips":        rankedTargets(ipGroups),
		}
	} else {
		rankings = mergeLiveRanks(targets)
	}
	return M{
		"as_of":               asOf.Format(time.RFC3339Nano),
		"sampled_at":          sampledAt,
		"fresh_node_count":    freshNodes,
		"rate_node_count":     rateNodes,
		"expected_node_count": len(nodeIDs),
		"upload_bps":          totalUp,
		"download_bps":        totalDown,
		"active_connections":  totalActive,
		"nodes":               nodes,
		"history":             mergedHistory,
		"active_items":        activeItems,
		"rankings":            rankings,
	}
}

var hubRegistry = struct {
	sync.RWMutex
	byDB map[string]*AgentHub
}{byDB: map[string]*AgentHub{}}

func registerHub(controlDB string, hub *AgentHub) {
	if controlDB == "" || hub == nil {
		return
	}
	hubRegistry.Lock()
	hubRegistry.byDB[controlDB] = hub
	hubRegistry.Unlock()
}

func unregisterHub(controlDB string, hub *AgentHub) {
	if controlDB == "" {
		return
	}
	hubRegistry.Lock()
	if cur, ok := hubRegistry.byDB[controlDB]; ok && (hub == nil || cur == hub) {
		delete(hubRegistry.byDB, controlDB)
	}
	hubRegistry.Unlock()
}

func hubFor(controlDB string) *AgentHub {
	hubRegistry.RLock()
	defer hubRegistry.RUnlock()
	return hubRegistry.byDB[controlDB]
}

func (c *Control) hub() *AgentHub {
	if c.Hub == nil {
		c.Hub = NewAgentHub()
		registerHub(c.Settings.ControlDB, c.Hub)
	}
	return c.Hub
}
