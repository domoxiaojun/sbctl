package sbctl

import (
	"math/big"
	"net/url"
	"slices"
	"strings"
	"time"
)

func (v Views) ManagedUserTraffic(q url.Values) M {
	start, end := trafficDates(q)
	node := strings.TrimSpace(q.Get("node"))
	if node != "" {
		validIdentity(node)
	}
	focus := strings.TrimSpace(q.Get("user"))
	if focus != "" && !isManagedUsageID(focus) {
		fail("INVALID_REQUEST", "无效的授权用户编号", 422)
	}
	var projection *usageProjection
	switch q.Get("breakdown") {
	case "1":
		projection = &usageProjection{links: map[string]map[string]rawManagedTraffic{}, days: map[string]map[string]rawManagedTraffic{}}
	case "":
	default:
		fail("INVALID_REQUEST", "无效的流量分组参数", 422)
	}
	onDates := !start.IsZero()
	if onDates && end.Sub(start) > managedUsageDays*24*time.Hour {
		fail("DATE_RANGE_INVALID", "授权用户用量最多查询 90 天", 422)
	}
	reportTime := time.Now()
	selected := map[string]bool{}
	if exists(v.Settings.ControlDB) {
		for _, id := range v.liveNodeIDs(node) {
			selected[id] = true
		}
	}
	if node != "" {
		selected[node] = true
	}
	sampled := map[string]bool{}
	totals := map[string]rawManagedTraffic{}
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
		if projection != nil {
			result["breakdown"] = projection.response(nil)
		}
		return result
	}
	readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
		if !onDates {
			for _, row := range d.Rows("SELECT node_id,document,1 AS current FROM snapshots WHERE (?='' OR node_id=?) UNION ALL SELECT node_id,document,0 AS current FROM ledger_replacements WHERE (?='' OR node_id=?)", node, node, node, node) {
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
					if !isManagedUsageID(u.Name) || (focus != "" && focus != u.Name) {
						continue
					}
					up, down := new(big.Int), new(big.Int)
					if _, ok := up.SetString(strings.TrimSpace(u.Upload), 10); !ok || up.Sign() < 0 {
						up.SetInt64(0)
					}
					if _, ok := down.SetString(strings.TrimSpace(u.Download), 10); !ok || down.Sign() < 0 {
						down.SetInt64(0)
					}
					addUsage(docTotals, u.Name, rawManagedTraffic{up, down})
				}
				mergeManagedUserTotals(totals, docTotals)
				if projection != nil {
					for uid, v := range docTotals {
						projection.record(uid, id, "", v)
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
		query := " FROM managed_usage_coverage WHERE day>=? AND day<? AND (?='' OR node_id=?)"
		for _, row := range d.Rows("SELECT day,node_id,covered_from,covered_to,incomplete"+query, f, t, node, node) {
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
		for _, row := range d.Rows("SELECT user_id,node_id,day,upload,download FROM managed_usage_days WHERE day>=? AND day<? AND (?='' OR node_id=?) UNION ALL SELECT user_id,node_id,'span',upload,download FROM managed_usage_spans WHERE day_from>=? AND day_to<? AND (?='' OR node_id=?)", f, t, node, node, f, t, node, node) {
			uid := str(row["user_id"])
			if !isManagedUsageID(uid) || (focus != "" && uid != focus) {
				continue
			}
			amounts := rawManagedTraffic{bytesInt(row["upload"]), bytesInt(row["download"])}
			addUsage(totals, uid, amounts)
			projection.record(uid, str(row["node_id"]), str(row["day"]), amounts)
		}
	})
	type rank struct {
		id      string
		amounts rawManagedTraffic
		total   *big.Int
	}
	ranked := make([]rank, 0, len(totals))
	for id, amounts := range totals {
		if isManagedUsageID(id) {
			n := new(big.Int).Add(amounts.Upload, amounts.Download)
			if n.Sign() > 0 {
				ranked = append(ranked, rank{id, amounts, n})
			}
		}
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
	names := map[string]string{}
	if len(ranked) > 0 && exists(v.Settings.ControlDB) {
		ids := make([]any, 0, len(ranked))
		qMarks := make([]string, 0, len(ranked))
		for _, item := range ranked {
			ids = append(ids, item.id)
			qMarks = append(qMarks, "?")
		}
		transaction(v.Settings.ControlDB, false, func(d *DB) {
			for _, row := range d.Rows("SELECT id,display_name FROM users WHERE id IN ("+strings.Join(qMarks, ",")+")", ids...) {
				names[str(row["id"])] = str(row["display_name"])
			}
		})
	}
	rows := make([]M, 0, len(ranked))
	for _, x := range ranked {
		rows = append(rows, M{"user_id": x.id, "name": names[x.id], "upload_bytes": x.amounts.Upload.String(), "download_bytes": x.amounts.Download.String()})
	}
	if projection != nil {
		result["breakdown"] = projection.response(rows)
	}
	result["rows"] = rows
	result["sampled_nodes"] = len(sampled)
	result["selected_nodes"] = len(selected)
	result["attribution_incomplete"] = incomplete || len(sampled) < len(selected)
	return result
}
