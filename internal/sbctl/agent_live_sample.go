package sbctl

import (
	"encoding/json"
	"sort"
	"time"
)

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
