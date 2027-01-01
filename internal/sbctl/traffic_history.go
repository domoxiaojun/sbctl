package sbctl

import (
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

var trafficZone = time.FixedZone("Asia/Singapore", 8*60*60)

const hourlyRetentionDays = 62
const hourKey = "2006-01-02T15"

func historyPath(export, node, day string) string {
	return filepath.Join(filepath.Dir(export), "history", node, day+".json")
}

func hoursPath(export, node, day string) string {
	return filepath.Join(filepath.Dir(export), "history", node, day+".hours.json")
}

var historyCache = struct {
	sync.Mutex
	entries map[string]historyEntry
	bytes   int64
}{entries: map[string]historyEntry{}}

var historyGenCounter atomic.Uint64

func bumpHistoryGen() {
	historyGenCounter.Add(1)
}

func currentHistoryGen() uint64 {
	return historyGenCounter.Load()
}

type historyEntry struct {
	modified time.Time
	size     int64
	inode    uint64
	document M
}

const historyCacheBytes = 32 << 20

func inode(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

func historyDocument(path string) M {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		check(err)
	}
	historyCache.Lock()
	entry, ok := historyCache.entries[path]
	historyCache.Unlock()
	if ok && entry.size == info.Size() && entry.inode == inode(info) && entry.modified.Equal(info.ModTime()) {
		return entry.document
	}
	document := objectTrusted(read(path))
	historyCache.Lock()
	defer historyCache.Unlock()
	if prev, exists := historyCache.entries[path]; exists {
		historyCache.bytes -= prev.size
		delete(historyCache.entries, path)
	}
	for key, old := range historyCache.entries {
		if historyCache.bytes+info.Size() <= historyCacheBytes {
			break
		}
		historyCache.bytes -= old.size
		delete(historyCache.entries, key)
	}
	historyCache.entries[path] = historyEntry{info.ModTime(), info.Size(), inode(info), document}
	historyCache.bytes += info.Size()
	return document
}

func snapshotSeries(s Snapshot) M {
	groups := M{"inbounds": M{}, "outbounds": M{}, "local_users": M{}}
	for _, r := range s.Inbounds {
		mapping(groups["inbounds"])["inbound>>>"+r.identity()] = M{"upload_bytes": r.Upload, "download_bytes": r.Download}
	}
	for _, r := range s.Outbounds {
		mapping(groups["outbounds"])[r.Tag] = M{"upload_bytes": r.Upload, "download_bytes": r.Download}
	}
	for _, r := range s.LocalUsers {
		mapping(groups["local_users"])[r.Name] = M{"upload_bytes": r.Upload, "download_bytes": r.Download}
	}
	return groups
}

func recordTrafficDay(d *DB, node string, prev M, prevSnap *Snapshot, s Snapshot) {
	if s.SampledAt == nil {
		return
	}
	started := d.Value("SELECT started_at FROM history_nodes WHERE node_id=?", node)
	switchedLedger := prev != nil && str(prev["ledger_id"]) != s.LedgerID
	if started != nil && prev != nil && !switchedLedger && s.Seq <= integer(prev["seq"]) {
		return
	}
	end := stamp(*s.SampledAt)
	from := end
	var old Snapshot
	if prevSnap != nil {
		old = *prevSnap
	} else if prev != nil {
		decodeTrusted([]byte(str(prev["document"])), &old)
	}
	if started != nil && old.SampledAt != nil {
		from = stamp(*old.SampledAt)
	}
	if started == nil {
		d.Exec("INSERT INTO history_nodes VALUES (?,?)", node, *s.SampledAt)
	}
	badBaseline := switchedLedger || s.Quality.Integrity != "ok" || (started != nil && old.Quality.Integrity != "ok")
	incomplete := badBaseline || (started != nil && s.Quality.Gaps > old.Quality.Gaps)
	var delta M
	positive := false
	if started != nil && old.SampledAt != nil && !badBaseline {
		var missing bool
		delta, missing, positive = historyDelta(old, s)
		incomplete = incomplete || missing
	}
	for _, bin := range []historyBin{{"history_days", "day", time.DateOnly, 24 * time.Hour}, {"history_hours", "hour", hourKey, time.Hour}} {
		bin.record(d, node, from, end, delta, incomplete, positive)
	}
	bumpHistoryGen()
}

func bytesInt(v any) *big.Int {
	n := new(big.Int)
	if v != nil {
		if _, ok := n.SetString(str(v), 10); !ok || n.Sign() < 0 {
			fail("COUNTER_INVALID", "流量数据无效")
		}
	}
	return n
}

func (t Traffic) writeHistoryExport() {
	var rows, days []M
	hoursByDay := map[string][]M{}
	transaction(t.Path, false, func(d *DB) {
		rows = d.Rows("SELECT node_id,day,document,version FROM history_days WHERE dirty=1")
		days = d.Rows("SELECT DISTINCT node_id,substr(hour,1,10) AS day FROM history_hours WHERE dirty=1")
		for _, changed := range days {
			node, day := str(changed["node_id"]), str(changed["day"])
			hoursByDay[node+"/"+day] = d.Rows("SELECT hour,document,version FROM history_hours WHERE node_id=? AND hour>=? AND hour<=? ORDER BY hour", node, day+"T00", day+"T23")
		}
	})
	if len(rows) == 0 && len(days) == 0 {
		return
	}
	dirtyDirs := make(map[string]struct{}, len(rows)+len(days))
	for _, row := range rows {
		p := historyPath(t.Export, str(row["node_id"]), str(row["day"]))
		atomicWriteNoDirSync(p, []byte(str(row["document"])), 0644)
		dirtyDirs[filepath.Dir(p)] = struct{}{}
	}
	type hourWrite struct {
		node, day string
		hours     []M
	}
	writtenHours := make([]hourWrite, 0, len(days))
	for _, changed := range days {
		node, day := str(changed["node_id"]), str(changed["day"])
		hours := hoursByDay[node+"/"+day]
		buckets := M{}
		for _, h := range hours {
			buckets[str(h["hour"])[11:]] = object([]byte(str(h["document"])))
		}
		path := hoursPath(t.Export, node, day)
		firstOfDay := !exists(path)
		atomicWriteNoDirSync(path, canonical(M{"hours": buckets}), 0644)
		dirtyDirs[filepath.Dir(path)] = struct{}{}
		writtenHours = append(writtenHours, hourWrite{node: node, day: day, hours: hours})
		if firstOfDay {
			if written, err := time.Parse(time.DateOnly, day); err == nil {
				pruneHourlyExports(filepath.Dir(path), written.AddDate(0, 0, -hourlyRetentionDays).Format(time.DateOnly))
			}
		}
	}
	for dir := range dirtyDirs {
		syncDir(dir)
	}
	transaction(t.Path, true, func(d *DB) {
		for _, row := range rows {
			d.Exec("UPDATE history_days SET dirty=0 WHERE node_id=? AND day=? AND version=?", row["node_id"], row["day"], row["version"])
		}
		for _, item := range writtenHours {
			for _, h := range item.hours {
				d.Exec("UPDATE history_hours SET dirty=0 WHERE node_id=? AND hour=? AND version=?", item.node, h["hour"], h["version"])
			}
		}
	})
	bumpHistoryGen()
}

func pruneHourlyExports(dir, cutoff string) {
	entries, err := os.ReadDir(dir)
	check(err)
	for _, entry := range entries {
		if day, ok := strings.CutSuffix(entry.Name(), ".hours.json"); ok && day < cutoff {
			check(os.Remove(filepath.Join(dir, entry.Name())))
		}
	}
}

func trafficDates(q url.Values) (time.Time, time.Time) {
	from, to := q.Get("from"), q.Get("to")
	if from == "" && to == "" {
		return time.Time{}, time.Time{}
	}
	start, a := time.ParseInLocation(time.DateOnly, from, trafficZone)
	finish, b := time.ParseInLocation(time.DateOnly, to, trafficZone)
	today := time.Now().In(trafficZone).Format(time.DateOnly)
	if a != nil || b != nil || from > to || to > today || finish.Sub(start) > 365*24*time.Hour {
		fail("DATE_RANGE_INVALID", "请选择有效日期，结束日期不能早于开始日期或晚于今天，最多查询 366 天", 422)
	}
	return start, finish.AddDate(0, 0, 1)
}

func parseNodeFilter(q url.Values) []string {
	raw := strings.TrimSpace(q.Get("nodes"))
	if raw == "" {
		raw = strings.TrimSpace(q.Get("node"))
	}
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		id := strings.TrimSpace(part)
		if id == "" || seen[id] {
			continue
		}
		validIdentity(id)
		seen[id] = true
		out = append(out, id)
		if len(out) > 200 {
			fail("INVALID_REQUEST", "一次最多选择 200 个节点", 422)
		}
	}
	return out
}

func nodeIDSet(ids []string) map[string]bool {
	if len(ids) == 0 {
		return nil
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		set[id] = true
	}
	return set
}

func nodeSQLIn(col string, ids []string) (string, []any) {
	if len(ids) == 0 {
		return "", nil
	}
	if len(ids) == 1 {
		return col + "=?", []any{ids[0]}
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "?"
		args[i] = id
	}
	return col + " IN (" + strings.Join(placeholders, ",") + ")", args
}

func (v Views) TrafficReport(q url.Values) M {
	start, end := trafficDates(q)
	scope := q.Get("scope")
	if scope == "" {
		scope = "inbounds"
	}
	group := map[string]string{"inbounds": "inbounds", "outbounds": "outbounds", "local": "local_users"}[scope]
	if group == "" {
		fail("SCOPE_INVALID", "统计范围无效", 422)
	}
	trendStart, trendEnd := start, end
	granularity := q.Get("granularity")
	if granularity == "" {
		granularity = "day"
	}
	if !contains([]string{"hour", "day", "month"}, granularity) {
		fail("GRANULARITY_INVALID", "趋势粒度无效", 422)
	}
	if granularity == "hour" && end.Sub(start) > 7*24*time.Hour {
		fail("DATE_RANGE_INVALID", "按小时查看最多选择 7 天", 422)
	}
	if start.IsZero() {
		today := time.Now().In(trafficZone)
		trendEnd = time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, trafficZone).AddDate(0, 0, 1)
		trendStart = trendEnd.AddDate(0, 0, -7)
		if granularity == "hour" {
			trendStart = trendEnd.AddDate(0, 0, -2)
		}
		if granularity == "month" {
			trendStart = time.Date(today.Year(), today.Month(), 1, 0, 0, 0, 0, trafficZone).AddDate(0, -11, 0)
		}
	}
	daily := map[string]M{}
	selectedNodes := 0
	selected, selectedKeys := []string{}, map[string][]string{}
	for day := trendStart; day.Before(trendEnd); day = day.AddDate(0, 0, 1) {
		daily[day.Format(time.DateOnly)] = M{"known": 0, "partial": false, "upload_bytes": "0", "download_bytes": "0"}
	}
	telemetry := v.Telemetry()
	filterNodes := parseNodeFilter(q)
	filterSet := nodeIDSet(filterNodes)
	singleNode := ""
	if len(filterNodes) == 1 {
		singleNode = filterNodes[0]
	}
	nodes := v.nodesWhere(telemetry, singleNode)
	archives := archivedReportCatalogues(v.Settings.TrafficDB, singleNode, trendStart, trendEnd)
	catalogues := map[string]reportCatalogue{}
	result := []M{}
	periods := []M{}
	for _, node := range nodes {
		id := str(node["id"])
		if len(filterSet) > 0 && !filterSet[id] {
			continue
		}
		selectedNodes++
		catalogue := newReportCatalogue(node, archives[id], trendEnd)
		catalogues[id] = catalogue
		entry := mapping(telemetry[id])
		period := M{"node_id": id, "history_started_at": entry["history_started_at"], "status": "cumulative"}
		aggregates := M{"inbounds": M{}, "outbounds": M{}, "local_users": M{}}
		documents := map[string]M{}
		coverage := historyCoverage{through: start}
		for day := trendStart; day.Before(trendEnd); day = day.AddDate(0, 0, 1) {
			key := day.Format(time.DateOnly)
			doc := readHistoryDay(v.Settings.TrafficSnapshot, id, day)
			if doc == nil {
				continue
			}
			dayEnd := day.AddDate(0, 0, 1)
			requiredEnd := dayEnd
			if requiredEnd.After(time.Now()) {
				requiredEnd = time.Now()
			}
			startBin, endBin := day, dayEnd
			if granularity == "month" {
				startBin = time.Date(day.Year(), day.Month(), 1, 0, 0, 0, 0, trafficZone)
				endBin = startBin.AddDate(0, 1, 0)
				if startBin.Before(trendStart) {
					startBin = trendStart
				}
				if endBin.After(trendEnd) {
					endBin = trendEnd
				}
			}
			binDoc := catalogue.projectLegacyKeys(historyForRange(doc, day, startBin, endBin))
			documents[key] = binDoc
			partialCoverage := stamp(str(doc["from"])).After(day) || stamp(str(doc["to"])).Before(requiredEnd.Add(-180*time.Second))
			daily[key]["known"] = integer(daily[key]["known"]) + 1
			daily[key]["partial"] = boolean(daily[key]["partial"]) || partialCoverage || boolean(binDoc["incomplete"])
			if !start.IsZero() {
				doc = catalogue.projectLegacyKeys(historyForRange(doc, day, start, end))
				coverage.add(doc)
				for _, category := range []string{"inbounds", "outbounds", "local_users"} {
					for k, raw := range mapping(doc[category]) {
						agg := mapping(mapping(aggregates[category])[k])
						for _, direction := range []string{"upload_bytes", "download_bytes"} {
							agg[direction] = new(big.Int).Add(bytesInt(agg[direction]), bytesInt(mapping(raw)[direction])).String()
						}
						mapping(aggregates[category])[k] = agg
					}
				}
			}
		}
		if !start.IsZero() {
			requiredEnd := end
			if nowTime := time.Now(); requiredEnd.After(nowTime) {
				requiredEnd = nowTime
			}
			period["status"] = coverage.status(requiredEnd)
		}
		periods = append(periods, period)
		var keys []string
		for _, g := range []string{"inbounds", "outbounds", "local_users"} {
			rows, selected := catalogue.rows(node, g, q, !start.IsZero(), mapping(aggregates[g]))
			node[g] = rows
			if g == group {
				keys = selected
			}
		}
		for _, direction := range []string{"upload_bytes", "download_bytes"} {
			sum := new(big.Int)
			for _, raw := range array(node["inbounds"]) {
				sum.Add(sum, bytesInt(mapping(raw)[direction]))
			}
			node["inbound_"+direction] = sum.String()
			outSum := new(big.Int)
			for _, raw := range array(node["outbounds"]) {
				outSum.Add(outSum, bytesInt(mapping(raw)[direction]))
			}
			node["outbound_"+direction] = outSum.String()
		}
		for day, doc := range documents {
			for _, key := range keys {
				row := mapping(mapping(doc[group])[key])
				for _, direction := range []string{"upload_bytes", "download_bytes"} {
					daily[day][direction] = new(big.Int).Add(bytesInt(daily[day][direction]), bytesInt(row[direction])).String()
				}
			}
		}
		selected = append(selected, id)
		selectedKeys[id] = keys
		result = append(result, node)
	}
	trend := []M{}
	if granularity == "hour" {
		trend = v.hourlyTrend(trendStart, trendEnd, group, selected, selectedKeys, catalogues)
	}
	for day := trendStart; granularity != "hour" && day.Before(trendEnd); day = day.AddDate(0, 0, 1) {
		key := day.Format(time.DateOnly)
		point := M{"date": key, "upload_bytes": daily[key]["upload_bytes"], "download_bytes": daily[key]["download_bytes"], "status": "complete"}
		known := integer(daily[key]["known"])
		if known == 0 {
			point["status"] = "unavailable"
			point["upload_bytes"] = nil
			point["download_bytes"] = nil
		} else if known < int64(selectedNodes) || boolean(daily[key]["partial"]) {
			point["status"] = "partial"
		}
		trend = append(trend, point)
	}
	if granularity == "month" {
		trend = monthlyTrend(trend)
	}
	return M{"nodes": result, "periods": periods, "from": q.Get("from"), "to": q.Get("to"), "timezone": "Asia/Singapore", "scope": scope, "granularity": granularity, "trend": trend, "trend_from": trendStart.Format(time.DateOnly), "trend_to": trendEnd.AddDate(0, 0, -1).Format(time.DateOnly), "as_of": now()}
}

func monthlyTrend(days []M) []M {
	months := []M{}
	sums := map[string][2]*big.Int{}
	for _, day := range days {
		key := str(day["date"])[:7]
		if len(months) == 0 || months[len(months)-1]["date"] != key {
			months = append(months, M{"date": key, "upload_bytes": nil, "download_bytes": nil, "status": day["status"]})
			sums[key] = [2]*big.Int{new(big.Int), new(big.Int)}
		}
		month := months[len(months)-1]
		if day["status"] != month["status"] {
			month["status"] = "partial"
		}
		if day["status"] == "unavailable" {
			continue
		}
		sums[key][0].Add(sums[key][0], bytesInt(day["upload_bytes"]))
		sums[key][1].Add(sums[key][1], bytesInt(day["download_bytes"]))
		month["upload_bytes"], month["download_bytes"] = sums[key][0].String(), sums[key][1].String()
	}
	return months
}

func (v Views) hourlyTrend(start, end time.Time, group string, nodes []string, keys map[string][]string, catalogues map[string]reportCatalogue) []M {
	current := time.Now()
	if limit := current.In(trafficZone).Truncate(time.Hour).Add(time.Hour); end.After(limit) {
		end = limit
	}
	files := map[string]M{}
	trend := []M{}
	for hour := start; hour.Before(end); hour = hour.Add(time.Hour) {
		day := hour.Format(time.DateOnly)
		upload, download := new(big.Int), new(big.Int)
		known, partial := 0, false
		for _, id := range nodes {
			file, loaded := files[id+"/"+day]
			if !loaded {
				file = mapping(historyDocument(hoursPath(v.Settings.TrafficSnapshot, id, day))["hours"])
				files[id+"/"+day] = file
			}
			doc := mapping(file[hour.Format("15")])
			if len(doc) == 0 {
				continue
			}
			doc = catalogues[id].projectLegacyKeys(historyForRange(doc, hour, hour, hour.Add(time.Hour)))
			known++
			required := hour.Add(time.Hour)
			if required.After(current) {
				required = current
			}
			partial = partial || stamp(str(doc["from"])).After(hour) || stamp(str(doc["to"])).Before(required.Add(-180*time.Second)) || boolean(doc["incomplete"])
			for _, key := range keys[id] {
				row := mapping(mapping(doc[group])[key])
				upload.Add(upload, bytesInt(row["upload_bytes"]))
				download.Add(download, bytesInt(row["download_bytes"]))
			}
		}
		point := M{"date": hour.Format("2006-01-02T15:04"), "upload_bytes": upload.String(), "download_bytes": download.String(), "status": "complete"}
		if known == 0 {
			point["status"], point["upload_bytes"], point["download_bytes"] = "unavailable", nil, nil
		} else if known < len(nodes) || partial {
			point["status"] = "partial"
		}
		trend = append(trend, point)
	}
	return trend
}

func parseOverviewDailyTrafficDays(q url.Values) int {
	raw := strings.TrimSpace(q.Get("days"))
	if raw == "" {
		return 7
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 || n > 90 {
		fail("INVALID_REQUEST", "查询天数须在 1 至 90 之间", 422)
	}
	return n
}

func (v Views) OverviewDailyTraffic(q url.Values) M {
	return v.overviewDailyTrafficAt(time.Now(), parseOverviewDailyTrafficDays(q))
}

func (v Views) overviewDailyTrafficAt(nowTime time.Time, days int) M {
	if days < 1 {
		days = 1
	} else if days > 90 {
		days = 90
	}
	today := nowTime.In(trafficZone)
	trendEnd := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, trafficZone).AddDate(0, 0, 1)
	trendStart := trendEnd.AddDate(0, 0, -days)

	type dailyNode struct {
		id      string
		enabled bool
	}
	var nodes []dailyNode
	enabledCount := 0
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id,enabled FROM nodes ORDER BY id LIMIT 1001") {
			enabled := integer(r["enabled"]) != 0
			if enabled {
				enabledCount++
			}
			nodes = append(nodes, dailyNode{id: str(r["id"]), enabled: enabled})
		}
	})

	type dayAgg struct {
		date         string
		start        time.Time
		upload       *big.Int
		download     *big.Int
		known        int
		enabledKnown int
		partial      bool
	}
	buckets := make([]*dayAgg, 0, days)
	for day := trendStart; day.Before(trendEnd); day = day.AddDate(0, 0, 1) {
		buckets = append(buckets, &dayAgg{
			date:     day.Format(time.DateOnly),
			start:    day,
			upload:   new(big.Int),
			download: new(big.Int),
		})
	}

	if v.Settings.TrafficSnapshot != "" && len(nodes) > 0 {
		for _, node := range nodes {
			dir := filepath.Dir(historyPath(v.Settings.TrafficSnapshot, node.id, "2000-01-01"))
			entries, err := os.ReadDir(dir)
			if err != nil {
				if os.IsNotExist(err) {
					continue
				}
				check(err)
			}
			present := make(map[string]bool, len(entries))
			for _, entry := range entries {
				if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".json") && !strings.HasSuffix(entry.Name(), ".hours.json") {
					present[entry.Name()] = true
				}
			}
			if len(present) == 0 {
				continue
			}
			for _, bucket := range buckets {
				if !present[bucket.date+".json"] {
					continue
				}
				doc := readHistoryDay(v.Settings.TrafficSnapshot, node.id, bucket.start)
				if doc == nil {
					continue
				}
				dayEnd := bucket.start.AddDate(0, 0, 1)
				requiredEnd := dayEnd
				if requiredEnd.After(nowTime) {
					requiredEnd = nowTime
				}
				binDoc := historyForRange(doc, bucket.start, bucket.start, dayEnd)
				partialCoverage := stamp(str(doc["from"])).After(bucket.start) || stamp(str(doc["to"])).Before(requiredEnd.Add(-180*time.Second))
				bucket.known++
				if node.enabled {
					bucket.enabledKnown++
					bucket.partial = bucket.partial || partialCoverage
				}
				bucket.partial = bucket.partial || boolean(binDoc["incomplete"])
				for _, raw := range mapping(binDoc["inbounds"]) {
					row := mapping(raw)
					bucket.upload.Add(bucket.upload, bytesInt(row["upload_bytes"]))
					bucket.download.Add(bucket.download, bytesInt(row["download_bytes"]))
				}
			}
		}
	}

	items := make([]M, 0, len(buckets))
	totalUp, totalDown := new(big.Int), new(big.Int)
	knownDays, completeDays := 0, 0
	for _, bucket := range buckets {
		item := M{"date": bucket.date}
		if bucket.known == 0 {
			item["upload_bytes"] = nil
			item["download_bytes"] = nil
			item["total_bytes"] = nil
			item["status"] = "unavailable"
		} else {
			knownDays++
			dayTotal := new(big.Int).Add(bucket.upload, bucket.download)
			totalUp.Add(totalUp, bucket.upload)
			totalDown.Add(totalDown, bucket.download)
			item["upload_bytes"] = bucket.upload.String()
			item["download_bytes"] = bucket.download.String()
			item["total_bytes"] = dayTotal.String()
			if bucket.enabledKnown < enabledCount || bucket.partial {
				item["status"] = "partial"
			} else {
				item["status"] = "complete"
				completeDays++
			}
		}
		items = append(items, item)
	}
	grandTotal := new(big.Int).Add(totalUp, totalDown)
	return M{
		"timezone":             "Asia/Singapore",
		"days":                 days,
		"from":                 trendStart.Format(time.DateOnly),
		"to":                   trendEnd.AddDate(0, 0, -1).Format(time.DateOnly),
		"node_count":           enabledCount,
		"known_days":           knownDays,
		"complete_days":        completeDays,
		"total_upload_bytes":   totalUp.String(),
		"total_download_bytes": totalDown.String(),
		"total_bytes":          grandTotal.String(),
		"as_of":                nowTime.UTC().Format(time.RFC3339Nano),
		"today":                items[len(items)-1],
		"items":                items,
	}
}
