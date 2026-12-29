package sbctl

import (
	"slices"
	"sort"
	"time"
)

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
