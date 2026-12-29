package sbctl

import (
	"context"
	"sort"
	"strings"
	"time"
)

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
