package sbctl

import (
	"context"
	"math/big"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const managedUsageDays = 90

var managedUsageHourPrune = struct {
	sync.Mutex
	lastCutoff map[string]string
}{lastCutoff: map[string]string{}}

func pruneManagedUsageHoursIfDue(d *DB, hourCutoff string) {
	if d.Path() != "" {
		managedUsageHourPrune.Lock()
		if prev := managedUsageHourPrune.lastCutoff[d.Path()]; prev >= hourCutoff {
			managedUsageHourPrune.Unlock()
			return
		}
		managedUsageHourPrune.lastCutoff[d.Path()] = hourCutoff
		managedUsageHourPrune.Unlock()
	}
	d.Exec("DELETE FROM managed_usage_hours WHERE hour<?", hourCutoff)
}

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
	if !canCompare || dayFrom < cutoff || len(delta) == 0 {
		return
	}
	addBytesStr := func(existing string, inc uint64) string {
		if existing == "" || existing == "0" {
			return strconv.FormatUint(inc, 10)
		}
		if cur, err := strconv.ParseUint(existing, 10, 64); err == nil && ^uint64(0)-cur >= inc {
			return strconv.FormatUint(cur+inc, 10)
		}
		n := new(big.Int).SetUint64(inc)
		n.Add(n, bytesInt(existing))
		return n.String()
	}
	isSpan := dayFrom != dayTo
	if isSpan {
		existing := map[string][2]string{}
		for _, row := range d.Rows("SELECT user_id,upload,download FROM managed_usage_spans WHERE day_from=? AND day_to=? AND node_id=?", dayFrom, dayTo, node) {
			existing[str(row["user_id"])] = [2]string{str(row["upload"]), str(row["download"])}
		}
		stmt, err := d.Conn().PrepareContext(context.Background(), `INSERT INTO managed_usage_spans(day_from,day_to,node_id,user_id,upload,download) VALUES (?,?,?,?,?,?)
      ON CONFLICT(day_from,day_to,node_id,user_id) DO UPDATE SET upload=excluded.upload,download=excluded.download`)
		check(err)
		defer stmt.Close()
		for uid, value := range delta {
			cur := existing[uid]
			_, err := stmt.ExecContext(context.Background(), dayFrom, dayTo, node, uid, addBytesStr(cur[0], value[0]), addBytesStr(cur[1], value[1]))
			check(err)
		}
	} else {
		hourKey := last.Format("2006-01-02T15")
		dayExisting := map[string][2]string{}
		for _, row := range d.Rows("SELECT user_id,upload,download FROM managed_usage_days WHERE day=? AND node_id=?", dayFrom, node) {
			dayExisting[str(row["user_id"])] = [2]string{str(row["upload"]), str(row["download"])}
		}
		hourExisting := map[string][2]string{}
		for _, row := range d.Rows("SELECT user_id,upload,download FROM managed_usage_hours WHERE hour=? AND node_id=?", hourKey, node) {
			hourExisting[str(row["user_id"])] = [2]string{str(row["upload"]), str(row["download"])}
		}
		dayStmt, err := d.Conn().PrepareContext(context.Background(), `INSERT INTO managed_usage_days(day,node_id,user_id,upload,download) VALUES (?,?,?,?,?)
      ON CONFLICT(day,node_id,user_id) DO UPDATE SET upload=excluded.upload,download=excluded.download`)
		check(err)
		defer dayStmt.Close()
		hourStmt, err := d.Conn().PrepareContext(context.Background(), `INSERT INTO managed_usage_hours(hour,node_id,user_id,upload,download) VALUES (?,?,?,?,?)
      ON CONFLICT(hour,node_id,user_id) DO UPDATE SET upload=excluded.upload,download=excluded.download`)
		check(err)
		defer hourStmt.Close()
		for uid, value := range delta {
			curDay := dayExisting[uid]
			_, err := dayStmt.ExecContext(context.Background(), dayFrom, node, uid, addBytesStr(curDay[0], value[0]), addBytesStr(curDay[1], value[1]))
			check(err)
			curHour := hourExisting[uid]
			_, err = hourStmt.ExecContext(context.Background(), hourKey, node, uid, addBytesStr(curHour[0], value[0]), addBytesStr(curHour[1], value[1]))
			check(err)
		}
	}
	hourCutoff := time.Now().In(trafficZone).AddDate(0, 0, -14).Format("2006-01-02T15")
	pruneManagedUsageHoursIfDue(d, hourCutoff)
}

func (v Views) ManagedUserTraffic(q url.Values) M {
	start, end := trafficDates(q)
	filterNodes := parseNodeFilter(q)
	filterSet := nodeIDSet(filterNodes)
	searchQ := strings.ToLower(strings.TrimSpace(q.Get("q")))
	onDates := !start.IsZero()
	if onDates && end.Sub(start) > managedUsageDays*24*time.Hour {
		fail("DATE_RANGE_INVALID", "授权用户用量最多查询 90 天", 422)
	}
	reportTime := time.Now()
	selected := map[string]bool{}
	if exists(v.Settings.ControlDB) {
		for _, id := range v.liveNodeIDsFor(filterNodes) {
			selected[id] = true
		}
	}
	for _, id := range filterNodes {
		selected[id] = true
	}
	sampled := map[string]bool{}
	totals := map[string]rawManagedTraffic{}
	perUserNode := map[string]map[string]rawManagedTraffic{}
	addPerNode := func(uid, nid string, up, down *big.Int) {
		if perUserNode[uid] == nil {
			perUserNode[uid] = map[string]rawManagedTraffic{}
		}
		cur := perUserNode[uid][nid]
		if cur.Upload == nil {
			cur = rawManagedTraffic{Upload: new(big.Int), Download: new(big.Int)}
		}
		cur.Upload.Add(cur.Upload, up)
		cur.Download.Add(cur.Download, down)
		perUserNode[uid][nid] = cur
	}
	incomplete := false
	result := M{"scope": "cumulative", "from": "", "to": "", "rows": []M{}, "total_users": 0, "sampled_nodes": 0, "selected_nodes": 0, "attribution_incomplete": false}
	if onDates {
		result["scope"] = "period"
		result["from"] = start.Format(time.DateOnly)
		result["to"] = end.AddDate(0, 0, -1).Format(time.DateOnly)
	}
	if !exists(v.Settings.TrafficDB) {
		result["selected_nodes"] = len(selected)
		result["attribution_incomplete"] = len(selected) > 0 || onDates
		return result
	}
	readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
		nodeClause, nodeArgs := nodeSQLIn("node_id", filterNodes)
		nodeAnd := ""
		if nodeClause != "" {
			nodeAnd = " AND " + nodeClause
		}
		if !onDates {
			snapWhere := ""
			snapArgs := []any{}
			if nodeClause != "" {
				snapWhere = " WHERE " + nodeClause
				snapArgs = append(snapArgs, nodeArgs...)
				snapArgs = append(snapArgs, nodeArgs...)
			}
			for _, row := range d.Rows("SELECT node_id,document,1 AS current FROM snapshots"+snapWhere+" UNION ALL SELECT node_id,document,0 AS current FROM ledger_replacements"+snapWhere, snapArgs...) {
				id := str(row["node_id"])
				selected[id] = true
				var s Snapshot
				decodeTrusted([]byte(str(row["document"])), &s)
				if s.SampledAt == nil {
					continue
				}
				if integer(row["current"]) == 1 {
					sampled[id] = true
				}
				if s.Quality.Integrity != "ok" || s.Quality.HasGap || s.Quality.Gaps > 0 {
					incomplete = true
				}
				docTotals := make(map[string]rawManagedTraffic, len(s.ManagedUsers))
				for _, u := range s.ManagedUsers {
					if !isManagedUsageID(u.Name) {
						continue
					}
					up, down := new(big.Int), new(big.Int)
					if _, ok := up.SetString(strings.TrimSpace(u.Upload), 10); !ok || up.Sign() < 0 {
						up.SetInt64(0)
					}
					if _, ok := down.SetString(strings.TrimSpace(u.Download), 10); !ok || down.Sign() < 0 {
						down.SetInt64(0)
					}
					cur := docTotals[u.Name]
					if cur.Upload == nil {
						cur.Upload = new(big.Int)
					}
					if cur.Download == nil {
						cur.Download = new(big.Int)
					}
					cur.Upload.Add(cur.Upload, up)
					cur.Download.Add(cur.Download, down)
					docTotals[u.Name] = cur
				}
				mergeManagedUserTotals(totals, docTotals)
				for uid, amt := range docTotals {
					addPerNode(uid, id, amt.Upload, amt.Download)
				}
			}
			baselinesByNode := map[string]*ledgerBaseline{}
			for _, br := range d.Rows("SELECT key,value FROM meta WHERE key LIKE ?", ledgerBaselinePrefix+"%") {
				nid := strings.TrimPrefix(str(br["key"]), ledgerBaselinePrefix)
				if nid != "" && (len(filterSet) == 0 || filterSet[nid]) {
					if parsed := decodeLedgerBaseline(str(br["value"])); parsed != nil {
						baselinesByNode[nid] = parsed
					}
				}
			}
			if len(baselinesByNode) > 0 {
				totals = map[string]rawManagedTraffic{}
				for uid, byNode := range perUserNode {
					for nid, amt := range byNode {
						if b := baselinesByNode[nid]; b != nil {
							if base, ok := b.ManagedUsers[uid]; ok {
								amt = rawManagedTraffic{
									Upload:   bytesInt(subtractCounterStr(nonNegativeBigInt(amt.Upload).String(), base.Upload)),
									Download: bytesInt(subtractCounterStr(nonNegativeBigInt(amt.Download).String(), base.Download)),
								}
								byNode[nid] = amt
							}
						}
						cur := totals[uid]
						if cur.Upload == nil {
							cur = rawManagedTraffic{Upload: new(big.Int), Download: new(big.Int)}
						}
						cur.Upload.Add(cur.Upload, nonNegativeBigInt(amt.Upload))
						cur.Download.Add(cur.Download, nonNegativeBigInt(amt.Download))
						totals[uid] = cur
					}
				}
			}
			return
		}
		f, t := start.Format(time.DateOnly), end.Format(time.DateOnly)
		cutoff := reportTime.In(trafficZone).AddDate(0, 0, -managedUsageDays+1).Format(time.DateOnly)
		if f < cutoff {
			incomplete = true
			f = cutoff
		}
		perNode := map[string]map[string]M{}
		covArgs := append([]any{f, t}, nodeArgs...)
		query := " FROM managed_usage_coverage WHERE day>=? AND day<?" + nodeAnd
		for _, row := range d.Rows("SELECT day,node_id,covered_from,covered_to,incomplete"+query, covArgs...) {
			id := str(row["node_id"])
			selected[id] = true
			if perNode[id] == nil {
				perNode[id] = map[string]M{}
			}
			perNode[id][str(row["day"])] = row
			if str(row["covered_from"]) != str(row["covered_to"]) {
				sampled[id] = true
			}
		}
		if len(sampled) == 0 {
			incomplete = true
		}
		for id := range selected {
			for day := start; day.Before(end); day = day.AddDate(0, 0, 1) {
				row := perNode[id][day.Format(time.DateOnly)]
				right := day.AddDate(0, 0, 1)
				if right.After(reportTime) {
					right = reportTime.Add(-5 * time.Minute)
					if right.Before(day) {
						right = day
					}
				}
				if row == nil || integer(row["incomplete"]) != 0 || str(row["covered_from"]) > connectionTime(day) || str(row["covered_to"]) < connectionTime(right) {
					incomplete = true
					break
				}
			}
		}
		usageArgs := append(append([]any{f, t}, nodeArgs...), append([]any{f, t}, nodeArgs...)...)
		for _, row := range d.Rows("SELECT node_id,user_id,upload,download FROM managed_usage_days WHERE day>=? AND day<?"+nodeAnd+" UNION ALL SELECT node_id,user_id,upload,download FROM managed_usage_spans WHERE day_from>=? AND day_to<?"+nodeAnd, usageArgs...) {
			uid := str(row["user_id"])
			nid := str(row["node_id"])
			up, down := bytesInt(row["upload"]), bytesInt(row["download"])
			item := totals[uid]
			if item.Upload == nil {
				item = rawManagedTraffic{Upload: new(big.Int), Download: new(big.Int)}
			}
			item.Upload.Add(item.Upload, up)
			item.Download.Add(item.Download, down)
			totals[uid] = item
			addPerNode(uid, nid, up, down)
		}
	})
	type userMeta struct {
		name            string
		status          string
		quotaLimitBytes string
	}
	userMetas := map[string]userMeta{}
	nodeNames := map[string]string{}
	baselines := map[string]userQuotaBaseline{}
	if exists(v.Settings.ControlDB) {
		transaction(v.Settings.ControlDB, false, func(d *DB) {
			for _, row := range d.Rows("SELECT u.id,u.display_name,u.status,COALESCE(um.quota_limit_bytes,'0') AS quota_limit_bytes FROM users u LEFT JOIN user_management um ON um.user_id=u.id") {
				userMetas[str(row["id"])] = userMeta{
					name:            str(row["display_name"]),
					status:          str(row["status"]),
					quotaLimitBytes: str(row["quota_limit_bytes"]),
				}
			}
			for _, row := range d.Rows("SELECT id,name FROM nodes") {
				nodeNames[str(row["id"])] = str(row["name"])
			}
			baselines = loadUserQuotaBaselines(d, "")
		})
	}
	allCumulativeTotals := totals
	if loaded, err := loadManagedUserTotals(v.Settings.TrafficDB); err == nil {
		allCumulativeTotals = loaded
	}

	type rank struct {
		id      string
		amounts rawManagedTraffic
		total   *big.Int
	}
	ranked := make([]rank, 0, len(totals))
	for id, amounts := range totals {
		if !isManagedUsageID(id) {
			continue
		}
		n := new(big.Int).Add(amounts.Upload, amounts.Download)
		if n.Sign() <= 0 {
			continue
		}
		if searchQ != "" {
			nm := strings.ToLower(userMetas[id].name)
			if !strings.Contains(strings.ToLower(id), searchQ) && !strings.Contains(nm, searchQ) {
				continue
			}
		}
		ranked = append(ranked, rank{id, amounts, n})
	}
	slices.SortFunc(ranked, func(a, b rank) int {
		if c := b.total.Cmp(a.total); c != 0 {
			return c
		}
		return strings.Compare(a.id, b.id)
	})
	result["total_users"] = len(ranked)
	if len(ranked) > 50 {
		ranked = ranked[:50]
	}
	rows := make([]M, 0, len(ranked))
	for _, x := range ranked {
		meta := userMetas[x.id]
		row := M{
			"user_id":        x.id,
			"name":           meta.name,
			"upload_bytes":   x.amounts.Upload.String(),
			"download_bytes": x.amounts.Download.String(),
		}
		if meta.status != "" {
			row["status"] = meta.status
			qv := computeUserQuotaView(allCumulativeTotals[x.id], baselines[x.id], meta.quotaLimitBytes)
			row["quota_limit_bytes"] = qv.Limit.String()
			row["quota_used_bytes"] = qv.Used.String()
			row["quota_used_percent"] = qv.UsedPercent
			row["quota_state"] = qv.State
		}
		if byNode := perUserNode[x.id]; len(byNode) > 0 {
			type nbItem struct {
				nid   string
				up    *big.Int
				down  *big.Int
				total *big.Int
			}
			nbs := make([]nbItem, 0, len(byNode))
			for nid, amt := range byNode {
				tot := new(big.Int).Add(amt.Upload, amt.Download)
				if tot.Sign() <= 0 {
					continue
				}
				nbs = append(nbs, nbItem{nid: nid, up: amt.Upload, down: amt.Download, total: tot})
			}
			slices.SortFunc(nbs, func(a, b nbItem) int {
				if c := b.total.Cmp(a.total); c != 0 {
					return c
				}
				return strings.Compare(a.nid, b.nid)
			})
			breakdown := make([]M, 0, len(nbs))
			for _, nb := range nbs {
				nn := nodeNames[nb.nid]
				if nn == "" {
					nn = nb.nid
				}
				breakdown = append(breakdown, M{
					"node_id":        nb.nid,
					"node_name":      nn,
					"upload_bytes":   nb.up.String(),
					"download_bytes": nb.down.String(),
				})
			}
			row["node_breakdown"] = breakdown
		}
		rows = append(rows, row)
	}
	result["rows"] = rows
	result["sampled_nodes"] = len(sampled)
	result["selected_nodes"] = len(selected)
	result["attribution_incomplete"] = incomplete || len(sampled) < len(selected)
	return result
}
