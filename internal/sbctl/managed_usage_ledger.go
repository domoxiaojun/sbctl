package sbctl

import (
	"math/big"
	"strings"
	"time"
)

const managedUsageDays = 90

// Managed counters are node-wide counters keyed by issued user identity. They
// cannot identify an individual source IP, protocol, port or shared password.
func isManagedUsageID(id string) bool {
	return strings.HasPrefix(id, "usr_") && identityRE.MatchString(id)
}

func recordManagedTraffic(d *DB, node string, prev M, prevSnap *Snapshot, s Snapshot) {
	if s.SampledAt == nil || (prev != nil && str(prev["ledger_id"]) == s.LedgerID && s.Seq <= integer(prev["seq"])) {
		return
	}
	end := stamp(*s.SampledAt).In(trafficZone)
	from := end
	var old Snapshot
	if prevSnap != nil {
		old = *prevSnap
	} else if prev != nil {
		decodeTrusted([]byte(str(prev["document"])), &old)
	}
	same := old.SampledAt != nil && old.LedgerID == s.LedgerID
	if old.SampledAt != nil {
		from = stamp(*old.SampledAt).In(trafficZone)
	}
	if end.Before(from) {
		return
	}
	active := make(map[string]LedgerLocalUser, len(old.ManagedUsers))
	for _, u := range old.ManagedUsers {
		if isManagedUsageID(u.Name) {
			active[u.Name] = u
		}
	}
	delta := map[string][2]uint64{}
	canCompare := same && s.Quality.Integrity == "ok" && old.Quality.Integrity == "ok" && end.After(from)
	incomplete := !canCompare || s.Quality.Gaps > old.Quality.Gaps
	positive := false
	for _, u := range s.ManagedUsers {
		if !isManagedUsageID(u.Name) || !canCompare {
			continue
		}
		prior, exists := active[u.Name]
		up, down := uint64(counter(u.Upload)), uint64(counter(u.Download))
		if !exists || prior.StartedAt != u.StartedAt {
			if up != 0 || down != 0 {
				incomplete = true
			}
			continue // first observation never becomes historical usage
		}
		oldUp, oldDown := uint64(counter(prior.Upload)), uint64(counter(prior.Download))
		if up < oldUp || down < oldDown {
			incomplete = true
			continue
		}
		if up == oldUp && down == oldDown {
			continue
		}
		positive = true
		delta[u.Name] = [2]uint64{up - oldUp, down - oldDown}
	}
	dayFrom := from.Format(time.DateOnly)
	// Treat the interval as [from,to) for coverage; a sample exactly on the
	// boundary can still attribute the entire interval to the previous day.
	last := end
	if end.After(from) {
		last = end.Add(-time.Nanosecond)
	}
	dayTo := last.Format(time.DateOnly)
	if dayFrom != dayTo && positive {
		incomplete = true
	}
	cutoff := time.Now().In(trafficZone).AddDate(0, 0, -managedUsageDays+1).Format(time.DateOnly)
	firstDay := max(dayFrom, cutoff)
	for day, _ := time.ParseInLocation(time.DateOnly, firstDay, trafficZone); day.Format(time.DateOnly) <= dayTo; day = day.AddDate(0, 0, 1) {
		left, right := from, end
		if day.After(left) {
			left = day
		}
		if next := day.AddDate(0, 0, 1); next.Before(right) {
			right = next
		}
		key := day.Format(time.DateOnly)
		d.Exec(`INSERT INTO managed_usage_coverage(day,node_id,covered_from,covered_to,incomplete) VALUES (?,?,?,?,?)
    ON CONFLICT(day,node_id) DO UPDATE SET covered_from=min(covered_from,excluded.covered_from),covered_to=max(covered_to,excluded.covered_to),
    incomplete=max(incomplete,excluded.incomplete,covered_to<excluded.covered_from)`, key, node, connectionTime(left), connectionTime(right), incomplete)
	}
	if !canCompare || dayFrom < cutoff {
		return
	}
	for uid, value := range delta {
		dayByNode := []any{dayFrom, node, uid}
		isSpan := dayFrom != dayTo
		if isSpan {
			dayByNode = []any{dayFrom, dayTo, node, uid}
		}
		var row M
		if isSpan {
			row = d.One("SELECT upload,download FROM managed_usage_spans WHERE day_from=? AND day_to=? AND node_id=? AND user_id=?", dayByNode...)
		} else {
			row = d.One("SELECT upload,download FROM managed_usage_days WHERE day=? AND node_id=? AND user_id=?", dayByNode...)
		}
		up := new(big.Int).SetUint64(value[0])
		down := new(big.Int).SetUint64(value[1])
		if row != nil {
			up.Add(up, bytesInt(row["upload"]))
			down.Add(down, bytesInt(row["download"]))
		}
		args := append(dayByNode, up.String(), down.String())
		if isSpan {
			// Keep exactly known cross-boundary bytes private. A filter covering the
			// entire interval can use them once, but no individual day may claim them.
			d.Exec(`INSERT INTO managed_usage_spans(day_from,day_to,node_id,user_id,upload,download) VALUES (?,?,?,?,?,?)
      ON CONFLICT(day_from,day_to,node_id,user_id) DO UPDATE SET upload=excluded.upload,download=excluded.download`, args...)
		} else {
			d.Exec(`INSERT INTO managed_usage_days(day,node_id,user_id,upload,download) VALUES (?,?,?,?,?)
      ON CONFLICT(day,node_id,user_id) DO UPDATE SET upload=excluded.upload,download=excluded.download`, args...)
		}
	}
}
