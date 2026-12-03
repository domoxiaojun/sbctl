package sbctl

import (
	"maps"
	"net/url"
	"slices"
	"strings"
	"time"
)

// An archived ledger's last snapshot is the catalogue of every series it ever
// measured, including entries already retired when the snapshot was taken.
// Read only catalogues that can have contributed samples to the trend interval.
func archivedReportCatalogues(path, node string, from, to time.Time) map[string][]M {
	result := map[string][]M{}
	if !exists(path) {
		return result
	}
	readTrafficDB(path, func(d *DB) {
		// rowid orders successive replacements even when registration timestamps tie.
		query := `SELECT node_id,json_extract(document,'$.sampled_at') AS sampled_at,rowid FROM ledger_replacements`
		var args []any
		if node != "" {
			query += " WHERE node_id=?"
			args = append(args, node)
		}
		pastEnd := map[string]bool{}
		for _, r := range d.Rows(query+" ORDER BY rowid", args...) {
			id, last := str(r["node_id"]), str(r["sampled_at"])
			if pastEnd[id] || last == "" || stamp(last).Before(from) {
				continue
			}
			doc := object([]byte(str(d.Value("SELECT document FROM ledger_replacements WHERE rowid=?", r["rowid"]))))
			result[id] = append(result[id], doc)
			pastEnd[id] = !stamp(last).Before(to)
		}
	})
	return result
}

func reportSeriesKey(group string, row M) string {
	switch group {
	case "local_users":
		return str(row["name"])
	case "outbounds":
		return str(row["tag"])
	default:
		return inboundHistoryKey(str(row["tag"]), str(row["inbound_id"]), str(row["history_tag"]))
	}
}

func reportSeriesID(group string, row M) string {
	if group == "inbounds" {
		return (LedgerInbound{Tag: str(row["tag"]), Protocol: str(row["protocol"]), InboundID: str(row["inbound_id"])}).identity()
	}
	return reportSeriesKey(group, row)
}

func reportSeriesMatches(group, nodeName string, row M, q url.Values) bool {
	if group == "local_users" && q.Get("local_user") != "" && str(row["name"]) != q.Get("local_user") ||
		group == "outbounds" && q.Get("outbound") != "" && str(row["tag"]) != q.Get("outbound") ||
		group == "inbounds" && q.Get("protocol") != "" && str(row["protocol"]) != q.Get("protocol") {
		return false
	}
	if q.Get("activity") == "active" && !boolean(row["active"]) || q.Get("activity") == "removed" && boolean(row["active"]) {
		return false
	}
	search := strings.ToLower(q.Get("q"))
	return search == "" || strings.Contains(strings.ToLower(strings.Join([]string{str(row["tag"]), str(row["name"]), str(row["history_tag"]), str(row["inbound_id"]), str(row["protocol"]), str(row["port"]), nodeName}, " ")), search)
}

type legacyOwner struct {
	id       string
	from, to time.Time
	row      M
}

type reportCatalogue struct {
	ledgers   []M
	ambiguous map[string][]legacyOwner
}

func newReportCatalogue(node M, archives []M, end time.Time) reportCatalogue {
	c := reportCatalogue{ledgers: archives}
	if len(archives) == 0 {
		c.ledgers = []M{node}
		return c
	}
	if stamp(str(archives[len(archives)-1]["sampled_at"])).Before(end) {
		c.ledgers = append(slices.Clip(archives), node)
	}
	// Old snapshots without an explicit inbound ID stored their counters under
	// a bare tag. A replacement ledger could reuse that tag for another protocol.
	owners := map[string][]legacyOwner{}
	var from time.Time
	for i, ledger := range c.ledgers {
		var to time.Time
		if i < len(archives) {
			to = stamp(str(ledger["sampled_at"]))
		}
		for _, raw := range array(ledger["inbounds"]) {
			r := mapping(raw)
			key := reportSeriesKey("inbounds", r)
			if !strings.HasPrefix(key, "inbound>>>") {
				owners[key] = append(owners[key], legacyOwner{reportSeriesID("inbounds", r), from, to, r})
			}
		}
		from = to
	}
	for key, versions := range owners {
		for _, v := range versions[1:] {
			if versions[0].id != v.id {
				if c.ambiguous == nil {
					c.ambiguous = map[string][]legacyOwner{}
				}
				c.ambiguous[key] = versions
				break
			}
		}
	}
	return c
}

// Re-key only ambiguous legacy buckets. A mixed bucket has no per-protocol
// breakdown; keep its total available and mark the filtered coverage partial.
func (c reportCatalogue) projectLegacyKeys(doc M) M {
	if len(c.ambiguous) == 0 {
		return doc
	}
	inbounds := mapping(doc["inbounds"])
	var out M
	for key, owners := range c.ambiguous {
		value, ok := inbounds[key]
		if !ok {
			continue
		}
		if out == nil {
			out = maps.Clone(doc)
			inbounds = maps.Clone(inbounds)
			out["inbounds"] = inbounds
		}
		from, to := stamp(str(doc["from"])), stamp(str(doc["to"]))
		id := ""
		for _, v := range owners {
			if !v.to.IsZero() && !from.Before(v.to) || !v.from.IsZero() && !to.After(v.from) {
				continue
			}
			if id != "" && id != v.id {
				id = ""
				break
			}
			id = v.id
		}
		if id == "" {
			out["incomplete"] = true
			continue
		}
		stable := "inbound>>>" + id
		sum := M{}
		for _, dir := range historyDirections {
			n := bytesInt(mapping(inbounds[stable])[dir])
			sum[dir] = n.Add(n, bytesInt(mapping(value)[dir])).String()
		}
		inbounds[stable] = sum
		delete(inbounds, key)
	}
	if out == nil {
		return doc
	}
	return out
}

// Period rows and trends use daily/hourly deltas. Archived lifetime counters
// must never be added to these or to the current ledger's cumulative rows.
func (c reportCatalogue) rows(node M, group string, q url.Values, period bool, aggregates M) ([]M, []string) {
	current := array(node[group])
	nodeName := str(node["name"])
	active := map[string]bool{}
	rows := []M{}
	for _, raw := range current {
		r := mapping(raw)
		active[reportSeriesID(group, r)] = boolean(r["active"])
		if !period && reportSeriesMatches(group, nodeName, r, q) {
			rows = append(rows, r)
		}
	}
	type series struct {
		label   M
		keys    []string
		matches bool
	}
	seriesByID := map[string]*series{}
	ordered := []*series{}
	for _, ledger := range c.ledgers {
		for _, raw := range array(ledger[group]) {
			r := maps.Clone(mapping(raw))
			id, key := reportSeriesID(group, r), reportSeriesKey(group, r)
			r["active"] = active[id]
			s := seriesByID[id]
			if s == nil {
				s = &series{}
				seriesByID[id] = s
				ordered = append(ordered, s)
			}
			s.label = r
			s.matches = s.matches || reportSeriesMatches(group, nodeName, r, q)
			if group != "inbounds" || c.ambiguous[key] == nil {
				if !slices.Contains(s.keys, key) {
					s.keys = append(s.keys, key)
				}
			}
			if group == "inbounds" {
				stable := "inbound>>>" + id
				if !slices.Contains(s.keys, stable) {
					s.keys = append(s.keys, stable)
				}
			}
		}
	}
	if group == "inbounds" && q.Get("activity") == "" {
		for _, key := range slices.Sorted(maps.Keys(c.ambiguous)) {
			if period && aggregates[key] == nil {
				continue
			}
			r := M{"tag": key, "protocol": "unknown", "port": 0, "started_at": c.ambiguous[key][0].row["started_at"], "active": false}
			ordered = append(ordered, &series{r, []string{key}, reportSeriesMatches(group, nodeName, r, q)})
		}
	}
	keys := []string{}
	for _, s := range ordered {
		if !s.matches {
			continue
		}
		keys = append(keys, s.keys...)
		if period {
			for _, dir := range historyDirections {
				n := bytesInt(nil)
				for _, k := range s.keys {
					n.Add(n, bytesInt(mapping(aggregates[k])[dir]))
				}
				s.label[dir] = n.String()
			}
			rows = append(rows, s.label)
		}
	}
	return rows, keys
}
