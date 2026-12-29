package sbctl

import (
	"fmt"
	"iter"
	"math/big"
	"net/url"
	"slices"
	"time"
)

func (f connectionQuery) reportAllGroups(d *DB, dims []string, cut time.Time, baseKey string) map[string][]connectionGroup {
	if baseKey == "" {
		return f.scanRangeMultiDim(d, dims, f.start, f.end)
	}
	sealed := make(map[string][]connectionGroup, len(dims))
	var missed []string
	for _, dim := range dims {
		if cached, ok := lookupCachedConnectionGroups(baseKey + "/" + dim); ok {
			sealed[dim] = cached
		} else {
			missed = append(missed, dim)
		}
	}
	if len(missed) > 0 {
		scanned := f.scanRangeMultiDim(d, missed, f.sealedStart, cut)
		for _, dim := range missed {
			groups := scanned[dim]
			sealed[dim] = groups
			storeCachedConnectionGroups(baseKey+"/"+dim, f.dbPath, f.sealedStart, groups)
		}
	}
	var lead, tail map[string][]connectionGroup
	if f.start.Before(f.sealedStart) {
		lead = f.scanRangeMultiDim(d, dims, f.start, f.sealedStart)
	}
	if cut.Before(f.end) {
		tail = f.scanRangeMultiDim(d, dims, cut, f.end)
	}
	out := make(map[string][]connectionGroup, len(dims))
	for _, dim := range dims {
		out[dim] = mergeGroupSlices(lead[dim], sealed[dim], tail[dim])
	}
	return out
}

func (f connectionQuery) reportGroups(d *DB, dim string, cut time.Time, baseKey string) iter.Seq[connectionGroup] {
	if baseKey == "" {
		return f.groups(d, dim, f.start, f.end)
	}
	sealed := cachedConnectionGroups(baseKey+"/"+dim, f.dbPath, f.sealedStart, f.groups(d, dim, f.sealedStart, cut))
	if f.start.Before(f.sealedStart) {
		sealed = mergeConnectionGroups(f.groups(d, dim, f.start, f.sealedStart), sealed)
	}
	if !cut.Before(f.end) {
		return sealed
	}
	return mergeConnectionGroups(sealed, f.groups(d, dim, cut, f.end))
}
func mergeConnectionGroups(earlier, later iter.Seq[connectionGroup]) iter.Seq[connectionGroup] {
	return func(yield func(connectionGroup) bool) {
		next, stop := iter.Pull(earlier)
		defer stop()
		a, ok := next()
		for b := range later {
			for ok && a.name < b.name {
				if !yield(a) {
					return
				}
				a, ok = next()
			}
			if ok && a.name == b.name {
				b.count += a.count
				b.up = new(big.Int).Add(b.up, a.up)
				b.down = new(big.Int).Add(b.down, a.down)
				b.total = new(big.Int).Add(b.up, b.down)
				a, ok = next()
			}
			if !yield(b) {
				return
			}
		}
		for ok {
			if !yield(a) {
				return
			}
			a, ok = next()
		}
	}
}

func (v Views) TrafficConnections(q url.Values) M {
	f := parseConnectionQuery(q)
	retentionDays := v.Settings.connectionRetentionDays()
	f.dbPath = v.Settings.TrafficDB
	f.sealedStart = f.start
	if q.Get("from") == "" {
		f.sealedStart = f.start.UTC().Truncate(time.Hour).Add(time.Hour)
	}
	if cutoff := connectionCutoff(retentionDays, time.Now()); f.start.Before(cutoff) {
		f.start = cutoff
		if f.start.After(f.end) {
			f.start = f.end
		}
		f.sealedStart = f.start.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	}
	summary := M{}
	for _, key := range defaultConnectionDimensions {
		summary[key] = []M{}
	}
	for _, key := range f.dimensions {
		summary[key] = []M{}
	}
	result := M{"items": []M{}, "total": int64(0), "summary": summary, "history_gap": false, "history_gap_nodes": []string{}, "upload_bytes": "0", "download_bytes": "0", "page": f.page, "page_size": f.size, "retention_days": retentionDays, "from": f.start.UTC().Format(time.RFC3339Nano), "to": f.end.UTC().Format(time.RFC3339Nano), "as_of": now()}
	if f.trend != "" {
		result["trend"] = []M{}
	}
	if slices.Contains(f.dimensions, "source_ips") {
		result["source_ip_unattributed"] = M{"connections": int64(0), "upload_bytes": "0", "download_bytes": "0"}
	}
	if !exists(v.Settings.TrafficDB) {
		return result
	}
	readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
		cut := time.Now().UTC().Truncate(24 * time.Hour)
		if cut.After(f.end) {
			cut = f.end
		}
		baseKey := ""
		if cut.After(f.sealedStart) {
			revisions := d.Rows("SELECT day,revision FROM connection_day_revisions WHERE day BETWEEN ? AND ? ORDER BY day", f.sealedStart.UTC().Format(time.DateOnly), cut.Add(-time.Nanosecond).UTC().Format(time.DateOnly))
			baseKey = digest([]any{v.Settings.TrafficDB, d.Value("SELECT value FROM meta WHERE key='connection-cache-identity'"), revisions, f.conditions, f.bounds(f.sealedStart, cut)})
		}
		allDims := make([]string, 0, len(f.dimensions)+2)
		allDims = append(allDims, f.trend)
		for _, dim := range f.dimensions {
			if !slices.Contains(allDims, dim) {
				allDims = append(allDims, dim)
			}
		}
		hasUnattributed := slices.Contains(f.dimensions, "source_ips")
		if hasUnattributed {
			allDims = append(allDims, "source_ips_unattributed")
		}
		grouped := f.reportAllGroups(d, allDims, cut, baseKey)

		var total int64
		up, down := new(big.Int), new(big.Int)
		trend := []M{}
		for _, g := range grouped[f.trend] {
			total += g.count
			up.Add(up, g.up)
			down.Add(down, g.down)
			if f.trend != "" {
				p := g.item()
				delete(p, "name")
				p["timestamp"] = g.name
				trend = append(trend, p)
			}
		}
		result["total"] = total
		result["upload_bytes"] = up.String()
		result["download_bytes"] = down.String()
		if f.trend != "" {
			result["trend"] = trend
		}
		for _, dim := range f.dimensions {
			top := make([]connectionGroup, 0, 20)
			for _, g := range grouped[dim] {
				if len(top) == 20 && !g.better(top[19], f.rank) {
					continue
				}
				i := len(top)
				for i > 0 && g.better(top[i-1], f.rank) {
					i--
				}
				top = slices.Insert(top, i, g)
				if len(top) > 20 {
					top = top[:20]
				}
			}
			items := make([]M, 0, len(top))
			for _, g := range top {
				items = append(items, g.item())
			}
			summary[dim] = items
		}
		if hasUnattributed {
			for _, g := range grouped["source_ips_unattributed"] {
				item := g.item()
				delete(item, "name")
				result["source_ip_unattributed"] = item
			}
		}
		gapSQL := "SELECT node_id FROM connection_cursors WHERE history_gap<>0"
		gapArgs := []any{}
		if node := q.Get("node"); node != "" {
			gapSQL += " AND node_id=?"
			gapArgs = append(gapArgs, node)
		}
		gapSQL += " ORDER BY node_id"
		gapNodes := []string{}
		for _, r := range d.Rows(gapSQL, gapArgs...) {
			if id := str(r["node_id"]); id != "" {
				gapNodes = append(gapNodes, id)
			}
		}
		result["history_gap"] = len(gapNodes) > 0
		result["history_gap_nodes"] = gapNodes
		args := append(f.bounds(f.start, f.end), f.size, (f.page-1)*f.size)
		pageRange := connectionRange
		if f.sortMetric != "started_at" && f.conditions == "" && f.end.Sub(f.start) >= 30*24*time.Hour && (f.page-1)*f.size < 4096 {
			// A month's unfiltered leaderboard can stream its first pages from the byte index without sorting all matching connections.
			pageRange = " FROM connections INDEXED BY traffic_connections_" + f.sortMetric + "_sort WHERE started_at>=? AND started_at<?"
		}
		rows := d.Rows("SELECT *"+pageRange+f.conditions+" ORDER BY "+f.orderBy+" LIMIT ? OFFSET ?", args...)
		items := make([]M, 0, len(rows))
		for _, r := range rows {
			var chain []string
			decodeTrusted([]byte(str(r["chain_json"])), &chain)
			if chain == nil {
				chain = []string{}
			}
			item := pick(r, "node_id", "connection_id", "inbound_id", "inbound_type", "network", "domain", "destination", "source", "outbound", "outbound_type", "rule", "started_at", "closed_at")
			item["inbound"] = r["inbound_tag"]
			item["chain"] = chain
			item["upload_bytes"] = fmt.Sprint(r["upload"])
			item["download_bytes"] = fmt.Sprint(r["download"])
			for _, k := range []string{"destination_ip", "source_ip", "requested_destination", "domain_source"} {
				if str(r[k]) != "" {
					item[k] = r[k]
				}
			}
			if integer(r["destination_port"]) > 0 {
				item["destination_port"] = r["destination_port"]
			}
			items = append(items, item)
		}
		result["items"] = items
	})
	return result
}
