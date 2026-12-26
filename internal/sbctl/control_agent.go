package sbctl

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"slices"
	"sort"
	"strconv"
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
	mu                  sync.RWMutex
	cmdSignals          map[string]chan struct{}
	pollSessions        map[string]*pollSession
	receiptWait         map[string]chan struct{}
	liveNodes           map[string]*NodeLiveState
	liveSubs            map[chan struct{}]string
	exportSignal        chan struct{}
	workSignal          chan struct{}
	publishFingerprints map[string]string
	agentAuth           map[string]cachedAgentAuth
	idempMu             sync.Mutex
	idempLocks          map[string]*idempLockEntry
	ephemeralIdemp      map[string]ephemeralIdempEntry
	authGen             uint64
	liveSeq             uint64
	liveFrames          map[string]cachedLiveFrame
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
	if registered {
		h.liveNodes[nodeID] = &NodeLiveState{registeredAt: time.Now().UTC()}
	}
	delete(h.cmdSignals, nodeID)
	h.liveFrames = map[string]cachedLiveFrame{}
	h.liveSeq++
}

func (h *AgentHub) LiveFrame(nodeIDs []string) []byte {
	key := strings.Join(nodeIDs, ",")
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

	payload := canonical(h.LiveSnapshot(nodeIDs))
	h.mu.Lock()
	if h.liveFrames == nil || len(h.liveFrames) > 64 {
		h.liveFrames = map[string]cachedLiveFrame{}
	}
	h.liveFrames[key] = cachedLiveFrame{seq: seq, builtAt: nowTime, payload: payload}
	h.mu.Unlock()
	return payload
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
		totalUp += up
		totalDown += down
		totalActive += act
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
			"history":            st.history,
		})
		if fresh {
			if st.targets != nil {
				targets = append(targets, st.targets)
			}
			for j := range st.activeItems {
				item := &st.activeItems[j]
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
				candidates = append(candidates, activeCandidate{id, item, upBps, downBps, total})
			}
		}
		if len(nodeIDs) == 1 {
			mergedHistory = append([]LivePoint(nil), st.history...)
		}
	}

	if len(nodeIDs) > 1 {
		// Nodes report independently. Use the latest sample per node per five-second bucket.
		totals := map[int64]LivePoint{}
		for i := range copied {
			st := &copied[i]
			latest := map[int64]LivePoint{}
			for _, sample := range st.history {
				bucket := stamp(sample.Timestamp).Truncate(5 * time.Second).Unix()
				latest[bucket] = sample
			}
			for bucket, sample := range latest {
				pt := totals[bucket]
				pt.Timestamp = time.Unix(bucket, 0).UTC().Format(time.RFC3339)
				pt.UploadBps += sample.UploadBps
				pt.DownloadBps += sample.DownloadBps
				pt.ActiveConnections += sample.ActiveConnections
				pt.SampledNodes++
				pt.RateNodes += sample.RateNodes
				totals[bucket] = pt
			}
		}
		for _, pt := range totals {
			mergedHistory = append(mergedHistory, pt)
		}
		sort.Slice(mergedHistory, func(i, j int) bool { return mergedHistory[i].Timestamp < mergedHistory[j].Timestamp })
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
		"rankings":            mergeLiveRanks(targets),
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

func (c *Control) CreateAgentRegistration(actor, key, nodeID string) M {
	validIdentity(nodeID)
	code := token(32)
	nowUnix := timestamp()
	path := "/nodes/" + nodeID + "/agent-registration"
	reqBody := M{"node_id": nodeID}
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, reqBody); out != nil {
			return
		}
		if d.One("SELECT id FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		d.Exec("DELETE FROM agent_registrations WHERE node_id=? OR expires_at<?", nodeID, nowUnix)
		d.Exec("INSERT INTO agent_registrations(id,node_id,code_hash,expires_at,created_at) VALUES (?,?,?,?,?)", identifier("areg"), nodeID, hashToken(code), nowUnix+agentRegistrationLifetime.Seconds(), now())
		out = M{"node_id": nodeID, "registration_code": code, "expires_at": time.Now().UTC().Add(agentRegistrationLifetime).Format(time.RFC3339Nano)}
		if deploy := bootstrapDeploymentFor(d, nodeID, c.Vault); deploy.Draft.ID == nodeID && deploy.ControlURL != "" {
			out["install_command"] = nodeInstallCommand(deploy.ControlURL, code, deploy.Draft, NodeBootstrapOptions{AnyTLS: deploy.AnyTLS, TrafficInterface: deploy.TrafficInterface, Presets: deploy.Presets}, deploy.Image)
		}
		c.remember(d, actor, key, path, reqBody, out, 201, true)
		audit(d, actor, "create_agent_registration", nodeID, "生成节点单容器注册码")
	})
	return out
}

type agentRegisterInput struct {
	NodeID           string `json:"node_id"`
	RegistrationCode string `json:"registration_code"`
	PublicKey        string `json:"public_key"`
	Version          string `json:"version,omitempty"`
	Capabilities     M      `json:"capabilities,omitempty"`
}

func verifyAgentPeerAddress(peer, expectedAddr string) {
	if peer == "" {
		return
	}
	host := peer
	if h, _, err := net.SplitHostPort(peer); err == nil {
		host = h
	}
	addr, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		fail("AGENT_ORIGIN_REJECTED", "Agent 来源地址无效", 403)
	}
	unmapped := addr.Unmap()
	if !unmapped.IsLoopback() && expectedAddr != "" && unmapped.String() != expectedAddr {
		fail("AGENT_ORIGIN_REJECTED", "Agent 来源地址与节点登记管理地址不符", 403)
	}
}

func expireStaleAgentCommands(d *DB, ts float64) {
	d.Exec("UPDATE agent_commands SET state='failed',error_code='NODE_UNREACHABLE',updated_at=?,lease_until=0 WHERE (state='queued' AND expires_at>0 AND expires_at<?) OR (state='running' AND expires_at>0 AND expires_at<? AND lease_until<?)", now(), ts, ts, ts)
}

func (c *Control) AgentRegister(input M, source string) M {
	var req agentRegisterInput
	decode(canonical(input), &req)
	validIdentity(req.NodeID)
	if len(req.RegistrationCode) < 32 || len(req.RegistrationCode) > 128 || len(req.PublicKey) < 32 || len(req.PublicKey) > 512 || strings.ContainsAny(req.PublicKey, "\r\n\x00") {
		fail("INVALID_REQUEST", "Agent 注册材料无效", 422)
	}
	if req.Version == "" {
		req.Version = "unknown"
	}
	if len(req.Version) > 80 || strings.ContainsAny(req.Version, "\r\n\x00") {
		fail("INVALID_REQUEST", "Agent 版本信息无效", 422)
	}
	if req.Capabilities == nil {
		req.Capabilities = M{}
	}
	subjects := reserveAgentRegisterAttempt(c.Settings, req.NodeID, source)
	agentToken := token(48)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		node := d.One("SELECT id,management_address FROM nodes WHERE id=?", req.NodeID)
		if node == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		verifyAgentPeerAddress(source, str(node["management_address"]))
		row := d.One("SELECT id,expires_at,used_at FROM agent_registrations WHERE node_id=? AND code_hash=?", req.NodeID, hashToken(req.RegistrationCode))
		expires := 0.0
		var err error
		if row != nil {
			expires, err = strconv.ParseFloat(str(row["expires_at"]), 64)
		}
		if row == nil || err != nil || expires < timestamp() || row["used_at"] != nil {
			fail("AGENT_REGISTRATION_INVALID", "Agent 注册码无效或已过期", 409)
		}
		d.Exec("DELETE FROM login_failures WHERE subject IN (?,?)", subjects...)
		d.Exec("UPDATE agent_registrations SET used_at=? WHERE id=?", now(), row["id"])
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,public_key=excluded.public_key,version=excluded.version,capabilities_json=excluded.capabilities_json,last_seen=excluded.last_seen,state='online'", req.NodeID, hashToken(agentToken), req.PublicKey, req.Version, string(canonical(req.Capabilities)), now(), "online")
		if deploy := bootstrapDeploymentFor(d, req.NodeID, c.Vault); deploy.Draft.ID == req.NodeID && deploy.InspectionID == "" {
			id := identifier("njob")
			input := NodeJobInput{Kind: "inspect", Draft: deploy.Draft}
			d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,'inspect',?,'queued',?,?,?)", id, req.NodeID, encodeNodeInput(c, input), now(), now())
			d.Exec("UPDATE node_management SET binding_json=json_set(binding_json,'$.bootstrap_inspection_id',?) WHERE node_id=?", id, req.NodeID)
		}
		audit(d, "agent", "agent_register", req.NodeID, "节点内置 sing-box 控制通道注册成功")
	})
	c.hub().resetNode(req.NodeID, true)
	c.hub().NotifyWork()
	return M{"node_id": req.NodeID, "agent_token": agentToken, "control_path": "/api/v1/agent/poll"}
}

func (c *Control) authenticateAgentPeer(tok, peer string) cachedAgentAuth {
	if tok == "" || len(tok) > 256 {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据缺失", 401)
	}
	tokHash := hashToken(tok)
	nowTime := time.Now()
	if cached, ok := c.hub().lookupAgentAuth(tokHash, nowTime); ok {
		verifyAgentPeerAddress(peer, cached.managementAddress)
		return cached
	}
	gen := c.hub().currentAuthGen()
	var row M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row = d.One("SELECT a.node_id,a.last_seen,a.version,n.management_address FROM agents a JOIN nodes n ON n.id=a.node_id WHERE a.token_hash=?", tokHash)
	})
	if row == nil || str(row["node_id"]) == "" {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据无效", 401)
	}
	entry := cachedAgentAuth{
		nodeID:            str(row["node_id"]),
		managementAddress: str(row["management_address"]),
		lastSeen:          str(row["last_seen"]),
		version:           str(row["version"]),
		expires:           nowTime.Add(10 * time.Second),
	}
	c.hub().storeAgentAuth(tokHash, entry, gen)
	verifyAgentPeerAddress(peer, entry.managementAddress)
	return entry
}

func requireCurrentAgent(d *DB, nodeID, tokenHash string) {
	if d.Value("SELECT node_id FROM agents WHERE node_id=? AND token_hash=?", nodeID, tokenHash) == nil {
		fail("AGENT_UNAUTHORIZED", "Agent 凭据已变更", 401)
	}
}

func (c *Control) releaseClaimedCommand(nodeID, cmdID string) {
	if nodeID == "" || cmdID == "" {
		return
	}
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			d.Exec("UPDATE agent_commands SET state='queued',lease_until=0,updated_at=? WHERE id=? AND node_id=? AND state='running' AND response_ciphertext IS NULL", now(), cmdID, nodeID)
		})
		c.hub().notifyCommand(nodeID)
	})
}

func (c *Control) AgentPoll(tok string) M {
	return c.AgentPollWait(context.Background(), tok, 0)
}

func (c *Control) AgentPollWait(ctx context.Context, tok string, wait time.Duration) M {
	return c.AgentPollWaitPeer(ctx, tok, "", wait)
}

func (c *Control) AgentPollWaitPeer(ctx context.Context, tok, peer string, wait time.Duration) M {
	auth := c.authenticateAgentPeer(tok, peer)
	nodeID, lastSeen := auth.nodeID, auth.lastSeen
	tokHash := hashToken(tok)
	if wait < 0 {
		wait = 0
	}
	if wait > 25*time.Second {
		wait = 25 * time.Second
	}
	var lastHeartbeat time.Time
	if lastSeen != "" {
		_ = Attempt(func() {
			lastHeartbeat = stamp(lastSeen)
		})
	}
	claim := func(pollCtx context.Context) M {
		if pollCtx.Err() != nil {
			return nil
		}
		if cached, ok := c.hub().lookupAgentAuth(tokHash, time.Now()); ok && cached.lastSeen != "" {
			_ = Attempt(func() {
				if t := stamp(cached.lastSeen); t.After(lastHeartbeat) {
					lastHeartbeat = t
				}
			})
		}
		needsHeartbeat := lastHeartbeat.IsZero() || time.Since(lastHeartbeat) >= agentHeartbeatIntervalSecs*time.Second
		var ready bool
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			// An idle poll can replace the active long-poll session even when
			// there is nothing to claim. Do not rely on a pre-handoff cache.
			requireCurrentAgent(d, nodeID, tokHash)
			ts := timestamp()
			ready = d.One("SELECT id FROM agent_commands WHERE node_id=? AND ((state='queued' AND (expires_at=0 OR expires_at>=?)) OR (state='running' AND lease_until<? AND (expires_at=0 OR expires_at>=?))) ORDER BY created_at,id LIMIT 1", nodeID, ts, ts, ts) != nil
		})
		if !ready && !needsHeartbeat {
			return nil
		}
		var cmd M
		var stamped string
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if pollCtx.Err() != nil {
				return
			}
			ts := timestamp()
			expireStaleAgentCommands(d, ts)
			requireCurrentAgent(d, nodeID, tokHash)
			stamped = now()
			d.Exec("UPDATE agents SET last_seen=?,state='online' WHERE node_id=?", stamped, nodeID)
			lastHeartbeat = time.Now()
			row := d.One("SELECT id,action,body_ciphertext FROM agent_commands WHERE node_id=? AND ((state='queued' AND (expires_at=0 OR expires_at>=?)) OR (state='running' AND lease_until<? AND (expires_at=0 OR expires_at>=?))) ORDER BY created_at,id LIMIT 1", nodeID, ts, ts, ts)
			if row == nil {
				return
			}
			payload := mapping(c.Vault.Decrypt(str(row["body_ciphertext"])))
			timeout := actionTimeout(mapping(payload["body"]))
			lease := ts + timeout.Seconds() + 30
			d.Exec("UPDATE agent_commands SET state='running',lease_until=?,updated_at=? WHERE id=?", lease, stamped, row["id"])
			cmd = M{"id": row["id"], "action": row["action"], "request": payload}
		})
		if stamped != "" {
			c.hub().touchAgentAuthLastSeen(tokHash, stamped)
		}
		return cmd
	}

	if cmd := claim(ctx); cmd != nil {
		return M{"node_id": nodeID, "poll_after_seconds": 1, "command": cmd}
	}
	if wait <= 0 {
		return M{"node_id": nodeID, "poll_after_seconds": 2, "command": nil}
	}

	pollCtx, notifyCh, cleanup := c.hub().registerPollSession(nodeID, ctx)
	defer cleanup()
	if cmd := claim(pollCtx); cmd != nil {
		return M{"node_id": nodeID, "poll_after_seconds": 1, "command": cmd}
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()
	// Standalone workers and CLI commands share SQLite, but not this hub.
	fallback := time.NewTicker(4 * time.Second)
	defer fallback.Stop()
	for {
		select {
		case <-notifyCh:
		case <-fallback.C:
		case <-pollCtx.Done():
			return M{"node_id": nodeID, "poll_after_seconds": 2, "command": nil}
		case <-timer.C:
			return M{"node_id": nodeID, "poll_after_seconds": 2, "command": nil}
		}
		if cmd := claim(pollCtx); cmd != nil {
			return M{"node_id": nodeID, "poll_after_seconds": 1, "command": cmd}
		}
	}
}

type agentReceiptInput struct {
	CommandID string `json:"command_id"`
	Result    M      `json:"result,omitempty"`
	Error     M      `json:"error,omitempty"`
}

func (c *Control) AgentReceipt(tok string, input M) M {
	return c.AgentReceiptPeer(tok, "", input)
}

func (c *Control) AgentReceiptPeer(tok, peer string, input M) M {
	nodeID := c.authenticateAgentPeer(tok, peer).nodeID
	var req agentReceiptInput
	decode(canonical(input), &req)
	if req.CommandID == "" || len(req.CommandID) > 128 {
		fail("INVALID_REQUEST", "缺少 Agent 命令 ID", 422)
	}
	tokenHash := hashToken(tok)
	var stamped string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		// Authentication may have raced a replacement registration. Validate
		// against the same durable state in which we settle this command.
		requireCurrentAgent(d, nodeID, tokenHash)
		row := d.One("SELECT state,error_code,response_ciphertext FROM agent_commands WHERE id=? AND node_id=?", req.CommandID, nodeID)
		if row == nil {
			fail("NOT_FOUND", "Agent 命令不存在", 404)
		}
		state := str(row["state"])
		if state != "running" && !(state == "failed" && str(row["error_code"]) == "NODE_UNREACHABLE" && row["response_ciphertext"] == nil) {
			return
		}
		stamped = now()
		if req.Error != nil {
			d.Exec("UPDATE agent_commands SET state='failed',error_code=?,response_ciphertext=?,updated_at=?,lease_until=0 WHERE id=?", str(req.Error["code"]), c.Vault.Encrypt(req.Error), stamped, req.CommandID)
		} else {
			res := req.Result
			if res == nil {
				res = M{}
			}
			d.Exec("UPDATE agent_commands SET state='done',error_code=NULL,response_ciphertext=?,updated_at=?,lease_until=0 WHERE id=?", c.Vault.Encrypt(res), stamped, req.CommandID)
		}
		d.Exec("UPDATE agents SET last_seen=?,state='online' WHERE node_id=?", stamped, nodeID)
	})
	if stamped != "" {
		c.hub().touchAgentAuthLastSeen(tokenHash, stamped)
	}
	c.hub().notifyReceipt(req.CommandID)
	return M{"accepted": true, "command_id": req.CommandID}
}

// AgentTelemetry ingests pushed durable ledger snapshots, closed connection
// batches, config event sequence metadata and real-time throughput metrics.
func (c *Control) AgentTelemetry(tok string, input M) M {
	return c.AgentTelemetryPeer(tok, "", input)
}

func (c *Control) AgentTelemetryPeer(tok, peer string, input M) M {
	received := time.Now().UTC()
	auth := c.authenticateAgentPeer(tok, peer)
	nodeID := auth.nodeID
	if str(input["node_id"]) != "" && str(input["node_id"]) != nodeID {
		fail("NODE_IDENTITY", "遥测节点身份不匹配", 409)
	}
	ver := strings.TrimSpace(str(input["version"]))
	tokenHash := hashToken(tok)
	versionChanged := ver != "" && ver != auth.version && len(ver) <= 80 && !strings.ContainsAny(ver, "\r\n\x00")
	cutoff := nowMinus(agentHeartbeatIntervalSecs)
	if versionChanged || auth.lastSeen <= cutoff {
		var stamped string
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			requireCurrentAgent(d, nodeID, tokenHash)
			stamped = now()
			// Recheck under the write lock so concurrent reports cannot duplicate
			// an update or overwrite a replacement registration's version.
			if versionChanged {
				d.Exec("UPDATE agents SET last_seen=?,version=?,state='online' WHERE node_id=? AND token_hash=? AND (version<>? OR last_seen<=?)", stamped, ver, nodeID, tokenHash, ver, cutoff)
			} else {
				d.Exec("UPDATE agents SET last_seen=?,state='online' WHERE node_id=? AND token_hash=? AND last_seen<=?", stamped, nodeID, tokenHash, cutoff)
			}
		})
		if versionChanged {
			// Fence in-flight cache fills rather than caching a possibly stale version.
			c.hub().invalidateAgentAuth(nodeID)
		} else {
			c.hub().touchAgentAuthLastSeen(tokenHash, stamped)
		}
	}

	t := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	if !exists(t.Path) {
		fail("DATABASE_MISSING", "流量库缺失，请核对数据卷或恢复备份", 503)
	}
	sample, valid := readLiveSample(mapping(input["live"]), received)
	var measured *liveSample
	if valid {
		measured = &sample
	}
	var ackedSeq int64
	var ackMinute string
	minuteField, ackField := "minute_history", "acked_minute"
	if input["minute_history_v2"] != nil {
		minuteField, ackField = "minute_history_v2", "acked_minute_v2"
	}
	completeMinutes := finishedMinutes(input[minuteField], received)
	hasSnap := input["snapshot"] != nil
	if len(completeMinutes) > 0 && !hasSnap {
		fail("MINUTE_HISTORY_INVALID", "补报分钟需要对应的节点账本快照", 422)
	}
	var snap Snapshot
	var items []TrafficConnection
	var afterSeq, nextSeq int64
	var connGap, hasConns bool
	if hasSnap {
		decode(canonical(input["snapshot"]), &snap)
		validateSnapshotForNode(nodeID, snap)
		if rawConns := input["connections"]; rawConns != nil {
			hasConns = true
			decode(canonical(rawConns), &items)
			nextSeq = integer(input["connection_next"])
			afterSeq = integer(input["connection_after"])
			connGap = boolean(input["connection_gap"])
			if afterSeq < 0 || nextSeq < afterSeq || nextSeq-afterSeq < int64(len(items)) {
				fail("STATS_PROTOCOL", "连接明细游标范围无效", 422)
			}
		}
	}
	rawIface := input["host_interface"]
	hasIface := rawIface != nil
	var ifaceSample hostInterfaceSample
	var ifaceRX, ifaceTX uint64
	var ifaceValid bool
	if hasIface {
		ifaceSample, ifaceRX, ifaceTX, ifaceValid = parseHostInterfaceSample(rawIface, received)
	}

	ifaceStatus := ""
	var ledgerChangedErr error
	// A report can wait behind another writer while the node is replaced
	// (including by a separate controller process during handoff). Always verify
	// against control.db's WAL read pool rather than only the local hub cache.
	checkRegistration := func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) { requireCurrentAgent(d, nodeID, tokenHash) })
	}
	if !hasSnap && !hasIface && valid && c.hub().liveMinuteFlushActive.Load() {
		checkRegistration()
		bufferLiveMinute(t.Path, nodeID, measured, received)
	} else if hasSnap || valid || hasIface {
		ingestErr := Attempt(func() {
			transaction(t.Path, true, func(d *DB) {
				checkRegistration()
				if hasSnap {
					t.ingestSampleTx(d, nodeID, snap, "", measured, received)
					ackMinute = receiveFinishedMinutesTx(d, nodeID, snap.LedgerID, completeMinutes, received)
					if hasConns {
						// A replay can be behind the durable cursor. The Agent
						// requires an exact acknowledgement of this page only.
						cursor := ingestConnectionBatchTx(d, nodeID, snap.LedgerID, afterSeq, nextSeq, connGap, items)
						ackedSeq = min(cursor, nextSeq)
					}
				} else if valid {
					recordLiveMinute(d, nodeID, measured, received)
				}
				if hasIface {
					if !ifaceValid {
						ifaceStatus = "invalid"
					} else {
						d.Exec("SAVEPOINT host_iface")
						if err := Attempt(func() {
							ifaceStatus = receiveHostInterfaceTx(d, nodeID, ifaceSample, ifaceRX, ifaceTX, received)
						}); err != nil {
							d.Exec("ROLLBACK TO host_iface")
							d.Exec("RELEASE host_iface")
							ifaceStatus = "storage_error"
						} else {
							d.Exec("RELEASE host_iface")
						}
					}
				}
			})
		})
		if ingestErr != nil {
			if hasSnap && PublicFault(ingestErr).Code == "LEDGER_CHANGED" {
				var oldLedger string
				transaction(t.Path, false, func(d *DB) {
					oldLedger = str(d.Value("SELECT ledger_id FROM snapshots WHERE node_id=?", nodeID))
				})
				if oldLedger != "" && oldLedger != snap.LedgerID {
					t.RecordPendingLedger(nodeID, oldLedger, snap)
				}
				t.failed(nodeID, "LEDGER_CHANGED", true)
				transaction(c.Settings.ControlDB, true, func(d *DB) {
					alert(d, "telemetry:"+nodeID, "节点账本已更换，等待确认续接", fmt.Sprintf("检测到新账本 %s（原 %s），请在节点详情确认换代以继续累计统计", snap.LedgerID, oldLedger), "high", nodeID)
				})
				// Keep live metrics and NIC telemetry flowing while waiting for ledger confirmation.
				if valid || hasIface {
					_ = Attempt(func() {
						transaction(t.Path, true, func(d *DB) {
							if valid {
								recordLiveMinute(d, nodeID, measured, received)
							}
							if hasIface {
								if !ifaceValid {
									ifaceStatus = "invalid"
								} else {
									ifaceStatus = receiveHostInterfaceTx(d, nodeID, ifaceSample, ifaceRX, ifaceTX, received)
								}
							}
						})
					})
				}
				ledgerChangedErr = ingestErr
			} else {
				panic(ingestErr)
			}
		} else if hasSnap {
			c.hub().publishTelemetry(t)
		}
	} else {
		// Config-only reports can also change the worker's fast path.
		checkRegistration()
	}

	c.hub().applyLive(
		nodeID, sample, valid, received,
		integer(input["config_event_seq"]),
		str(input["semantic_hash"]),
		strings.TrimSpace(str(input["runtime_epoch"])),
		boolean(input["config_external"]),
	)
	if ledgerChangedErr != nil {
		fail("LEDGER_CHANGED", "节点账本身份发生变化，保留历史并等待维护确认", 409)
	}

	subs := c.hub().Subscribers(nodeID)
	nextMs := 5000
	if subs > 0 {
		nextMs = 1500
	}
	reply := M{
		"accepted":               true,
		"acked_connection_seq":   ackedSeq,
		"minute_history_version": 2,
		"live_subscribers":       subs,
		"next_interval_ms":       nextMs,
	}
	if ackMinute != "" {
		reply[ackField] = ackMinute
	}
	if hasIface {
		reply["host_interface_status"] = ifaceStatus
	}
	return reply
}

type AgentTransport struct {
	Control *Control
	Timeout time.Duration
}

func (t AgentTransport) resolveNodeID(link NodeConnection, body M) string {
	targetID := str(body["node_id"])
	if targetID == "" && body["request"] != nil {
		targetID = str(mapping(object(canonical(body["request"])))["node_id"])
	}
	var nodeID string
	lastSeenAfter := nowMinus(agentHeartbeatTimeoutSecs)
	transaction(t.Control.Settings.ControlDB, false, func(d *DB) {
		if targetID != "" {
			nodeID = str(d.Value("SELECT node_id FROM agents WHERE node_id=? AND state='online' AND last_seen>?", targetID, lastSeenAfter))
		}
		if targetID == "" && link.Address != "" {
			rows := d.Rows("SELECT n.id,a.state,a.last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id WHERE n.management_address=? LIMIT 2", link.Address)
			if len(rows) > 1 {
				fail("NODE_IDENTITY", "管理地址对应多个节点，请先核对节点登记", 409)
			}
			if len(rows) == 1 && agentOnline(str(rows[0]["state"]), str(rows[0]["last_seen"])) {
				nodeID = str(rows[0]["id"])
			}
		}
	})
	return nodeID
}

func (t AgentTransport) Call(link NodeConnection, body M, stats bool) M {
	nodeID := t.resolveNodeID(link, body)
	if nodeID == "" {
		fail("NODE_UNREACHABLE", "节点控制连接未在线，请确认自研 sing-box 容器已启动并连接主控", 503)
	}
	commandID := identifier("acmd")
	action := str(body["action"])
	if action == "" && stats {
		action = "stats"
	}
	payload := M{"body": body, "stats": stats}
	cipher := t.Control.Vault.Encrypt(payload)
	timeout := t.Timeout
	if timeout <= 0 {
		timeout = actionTimeout(body)
	}
	expiresAt := timestamp() + timeout.Seconds()
	waitCh, cancelWait := t.Control.hub().registerReceiptWaiter(commandID)
	defer cancelWait()

	transaction(t.Control.Settings.ControlDB, true, func(d *DB) {
		expireStaleAgentCommands(d, timestamp())
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,created_at,updated_at,expires_at) VALUES (?,?,?,?,?,?,?)", commandID, nodeID, action, cipher, now(), now(), expiresAt)
	})
	t.Control.hub().notifyCommand(nodeID)

	timer := time.NewTimer(timeout)
	defer timer.Stop()

	checkDone := func() (M, bool) {
		var row M
		transaction(t.Control.Settings.ControlDB, false, func(d *DB) {
			row = d.One("SELECT state,response_ciphertext,error_code FROM agent_commands WHERE id=?", commandID)
		})
		if row == nil || (row["state"] != "done" && row["state"] != "failed") {
			return nil, false
		}
		var res M
		if raw := str(row["response_ciphertext"]); raw != "" {
			res = mapping(t.Control.Vault.Decrypt(raw))
		}
		if row["state"] == "failed" {
			code := str(res["code"])
			if code == "" {
				code = str(row["error_code"])
			}
			if code == "" {
				code = "AGENT_EXECUTION_FAILED"
			}
			if code == "NODE_UNREACHABLE" && res["message"] == nil {
				fail(code, "节点控制通道响应超时", 503)
			}
			msg := str(res["message"])
			if msg == "" {
				msg = "节点执行操作失败"
			}
			fail(code, msg, 409)
		}
		if str(row["response_ciphertext"]) != "" {
			// Release large encrypted payloads once the synchronous caller has consumed them.
			_ = Attempt(func() {
				transaction(t.Control.Settings.ControlDB, true, func(d *DB) {
					d.Exec("UPDATE agent_commands SET response_ciphertext=NULL WHERE id=? AND state='done'", commandID)
				})
			})
		}
		return res, true
	}

	if res, ok := checkDone(); ok {
		return res
	}
	fallback := time.NewTicker(time.Second)
	defer fallback.Stop()
	for {
		select {
		case <-waitCh:
		case <-fallback.C:
		case <-timer.C:
			transaction(t.Control.Settings.ControlDB, true, func(d *DB) {
				d.Exec("UPDATE agent_commands SET state='failed',error_code='NODE_UNREACHABLE',updated_at=?,lease_until=0 WHERE id=? AND state IN ('queued','running')", now(), commandID)
			})
			if res, ok := checkDone(); ok {
				return res
			}
			fail("NODE_UNREACHABLE", "节点控制通道响应超时", 503)
		}
		if res, ok := checkDone(); ok {
			return res
		}
	}
}

func nowMinus(seconds int) string {
	return time.Now().UTC().Add(-time.Duration(seconds) * time.Second).Format("2006-01-02T15:04:05.000000Z")
}

// Inventory and overview only need node totals. Building per-connection maps here
// would make those cheap reads sort the fleet's active connections on every refresh.
func (h *AgentHub) nodeRates(nodes []M, at time.Time) map[string]M {
	h.mu.RLock()
	defer h.mu.RUnlock()
	result := make(map[string]M, len(nodes))
	cutoff := at.Add(-liveFreshnessWindow)
	for _, n := range nodes {
		id := str(n["id"])
		st := h.liveNodes[id]
		if st == nil || st.SampledAt.IsZero() {
			continue
		}
		fresh := !st.SampledAt.Before(cutoff) && !st.ReceivedAt.Before(cutoff)
		r := M{"fresh": fresh, "rate_valid": fresh && st.RateValid, "sampled_at": st.SampledAt.UTC().Format(time.RFC3339Nano), "received_at": st.ReceivedAt.Format(time.RFC3339Nano)}
		if fresh {
			r["upload_bps"], r["download_bps"], r["active_connections"] = st.UploadBps, st.DownloadBps, st.ActiveConnections
		}
		result[id] = r
	}
	return result
}
