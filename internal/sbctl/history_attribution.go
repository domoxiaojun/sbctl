package sbctl

import (
	"maps"
	"math/big"
	"time"
)

var historyGroups = [...]string{"inbounds", "outbounds", "local_users"}
var historyDirections = [...]string{"upload_bytes", "download_bytes"}

func newHistorySeries() M { return M{"inbounds": M{}, "outbounds": M{}, "local_users": M{}} }

// Only overlapping stable series have an established baseline. A newly observed
// series can already include undated bytes which must stay in its lifetime total.
func historyDelta(before, after Snapshot) (delta M, incomplete, positive bool) {
	old, current := snapshotSeries(before), snapshotSeries(after)
	delta = newHistorySeries()
	for _, group := range historyGroups {
		for key, raw := range mapping(current[group]) {
			previous := mapping(mapping(old[group])[key])
			item := M{}
			for _, dir := range historyDirections {
				n := bytesInt(mapping(raw)[dir])
				if len(previous) == 0 {
					incomplete = incomplete || n.Sign() > 0
					continue
				}
				n.Sub(n, bytesInt(previous[dir]))
				if n.Sign() < 0 {
					fail("TOTAL_REGRESSION", "区间累计回退")
				}
				positive = positive || n.Sign() > 0
				item[dir] = n.String()
			}
			if len(item) > 0 {
				mapping(delta[group])[key] = item
			}
		}
	}
	return
}

// The result shares only immutable input values, including when the daily export is cached.
func withHistoryDelta(doc, delta M) M {
	result := maps.Clone(doc)
	for _, group := range historyGroups {
		items := maps.Clone(mapping(doc[group]))
		for key, raw := range mapping(delta[group]) {
			sum := M{}
			for _, dir := range historyDirections {
				a := bytesInt(mapping(items[key])[dir])
				sum[dir] = a.Add(a, bytesInt(mapping(raw)[dir])).String()
			}
			items[key] = sum
		}
		result[group] = items
	}
	return result
}

// Older exports merged the crossing sample into the ending bucket. Its original
// contribution cannot be recovered. Treat the existing mixed block as one span;
// later observations can still be added as ordinary attributable increments.
func legacyCrossing(doc M, start time.Time) bool {
	return doc != nil && doc["attribution_version"] == nil && stamp(str(doc["from"])).Before(start)
}

func normalizeHistoryBucket(doc M, start time.Time, hours M) M {
	if !legacyCrossing(doc, start) {
		return doc
	}
	out := maps.Clone(doc)
	out["attribution_version"] = 2
	out["boundary"] = pick(doc, "from", "to", "inbounds", "outbounds", "local_users")
	known := newHistorySeries()
	if len(hours) > 0 {
		// A legacy first hour may contain the crossing increment and later, definite
		// traffic. All later hours whose first observation is within this day are safe.
		mixed := newHistorySeries()
		latestMixed := str(doc["from"])
		for _, raw := range hours {
			hour := mapping(raw)
			if hour["attribution_version"] != nil || hour["from"] == nil || hour["to"] == nil || stamp(str(hour["to"])).After(stamp(str(doc["to"]))) {
				return merge(out, newHistorySeries())
			}
			if stamp(str(hour["from"])).Before(start) {
				mixed = withHistoryDelta(mixed, hour)
				if stamp(str(hour["to"])).After(stamp(latestMixed)) {
					latestMixed = str(hour["to"])
				}
			} else {
				known = withHistoryDelta(known, hour)
			}
		}
		total := withHistoryDelta(known, mixed)
		for _, g := range historyGroups {
			if digest(total[g]) != digest(mapping(doc[g])) {
				return merge(out, newHistorySeries())
			}
		}
		out["boundary"] = merge(mixed, M{"from": doc["from"], "to": latestMixed})
	}
	return merge(out, known)
}

func readHistoryDay(export, node string, day time.Time) M {
	key := day.Format(time.DateOnly)
	doc := historyDocument(historyPath(export, node, key))
	if !legacyCrossing(doc, day) {
		return doc
	}
	return normalizeHistoryBucket(doc, day, mapping(historyDocument(hoursPath(export, node, key))["hours"]))
}

func historyHasBytes(series M) bool {
	for _, group := range historyGroups {
		for _, raw := range mapping(series[group]) {
			for _, dir := range historyDirections {
				if bytesInt(mapping(raw)[dir]).Sign() > 0 {
					return true
				}
			}
		}
	}
	return false
}

func historyForRange(doc M, bucketStart, start, end time.Time) M {
	doc = normalizeHistoryBucket(doc, bucketStart, nil)
	boundary := mapping(doc["boundary"])
	if len(boundary) > 0 {
		if !stamp(str(boundary["from"])).Before(start) && !stamp(str(boundary["to"])).After(end) {
			doc = withHistoryDelta(doc, boundary)
		} else if historyHasBytes(boundary) {
			doc = maps.Clone(doc)
			doc["incomplete"] = true
		}
	}
	if until := str(doc["outgoing_until"]); until != "" && stamp(until).After(end) {
		doc = maps.Clone(doc)
		doc["incomplete"] = true
	}
	return doc
}

// A monotonic interval spanning several days can cover a whole billing period
// even when there were no observations to write daily files on the days between.
type historyCoverage struct {
	through       time.Time
	seen, missing bool
}

func (c *historyCoverage) add(doc M) {
	c.seen = true
	c.missing = c.missing || boolean(doc["incomplete"]) || stamp(str(doc["from"])).After(c.through)
	if to := stamp(str(doc["to"])); to.After(c.through) {
		c.through = to
	}
}

func (c historyCoverage) status(end time.Time) string {
	if !c.seen {
		return "unavailable"
	}
	if c.missing || c.through.Before(end.Add(-180*time.Second)) {
		return "partial"
	}
	return "complete"
}

type historyBin struct {
	table, column, layout string
	span                  time.Duration
}

func (b historyBin) start(t time.Time) time.Time {
	local := t.In(trafficZone)
	if b.span == time.Hour {
		return local.Truncate(time.Hour)
	}
	return time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, trafficZone)
}

func (b historyBin) load(d *DB, node string, key, from time.Time) M {
	raw := d.Value("SELECT document FROM "+b.table+" WHERE node_id=? AND "+b.column+"=?", node, key.Format(b.layout))
	if raw != nil {
		doc := object([]byte(str(raw)))
		if !legacyCrossing(doc, key) {
			return doc
		}
		var hours M
		if b.column == "day" {
			hours = M{}
			day := key.Format(time.DateOnly)
			for _, r := range d.Rows("SELECT hour,document FROM history_hours WHERE node_id=? AND hour BETWEEN ? AND ? ORDER BY hour", node, day+"T00", day+"T23") {
				hours[str(r["hour"])] = object([]byte(str(r["document"])))
			}
		}
		return normalizeHistoryBucket(doc, key, hours)
	}
	return merge(newHistorySeries(), M{"from": from.Format(time.RFC3339Nano), "incomplete": false})
}

func (b historyBin) store(d *DB, node string, key time.Time, doc M) {
	doc["attribution_version"] = 2
	d.Exec("INSERT INTO "+b.table+"(node_id,"+b.column+",document,dirty,version) VALUES (?,?,?,1,1) ON CONFLICT(node_id,"+b.column+") DO UPDATE SET document=excluded.document,dirty=1,version="+b.table+".version+1", node, key.Format(b.layout), string(canonical(doc)))
}

func (b historyBin) record(d *DB, node string, from, end time.Time, delta M, incomplete, positive bool) {
	first, last := b.start(from), b.start(end)
	// A sample exactly on the boundary closes the previous interval and starts
	// a new baseline. No part of the closed interval belongs after that instant.
	intervalEnd := last
	if end.Equal(last) && from.Before(end) {
		intervalEnd = last.Add(-b.span)
	}
	if !first.Equal(intervalEnd) {
		old := b.load(d, node, first, from)
		old["to"] = first.Add(b.span).Format(time.RFC3339Nano)
		old["incomplete"] = boolean(old["incomplete"]) || incomplete
		if positive {
			old["outgoing_until"] = end.Format(time.RFC3339Nano)
		}
		b.store(d, node, first, old)
	}
	doc := b.load(d, node, intervalEnd, from)
	doc["incomplete"] = boolean(doc["incomplete"]) || incomplete
	doc["to"] = end.Format(time.RFC3339Nano)
	if first.Equal(intervalEnd) && delta != nil {
		doc = withHistoryDelta(doc, delta)
	} else if positive {
		doc["boundary"] = merge(maps.Clone(delta), M{"from": from.Format(time.RFC3339Nano), "to": end.Format(time.RFC3339Nano)})
	}
	b.store(d, node, intervalEnd, doc)
	if !intervalEnd.Equal(last) {
		baseline := b.load(d, node, last, end)
		baseline["to"] = end.Format(time.RFC3339Nano)
		b.store(d, node, last, baseline)
	}
	if b.span == time.Hour && !first.Equal(last) {
		d.Exec("DELETE FROM history_hours WHERE node_id=? AND hour<?", node, last.AddDate(0, 0, -hourlyRetentionDays).Format(hourKey))
	}
}

func inboundBoundaryBytes(doc M, start time.Time) (*big.Int, *big.Int) {
	up, down := new(big.Int), new(big.Int)
	boundary := mapping(doc["boundary"])
	if len(boundary) > 0 && stamp(str(boundary["from"])).Before(start) {
		for _, raw := range mapping(boundary["inbounds"]) {
			up.Add(up, bytesInt(mapping(raw)["upload_bytes"]))
			down.Add(down, bytesInt(mapping(raw)["download_bytes"]))
		}
	}
	return up, down
}
