package sbctl

import (
	"math/big"
	"net/url"
	"time"
)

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
	nodes := v.nodesWhere(telemetry, q.Get("node"))
	archives := archivedReportCatalogues(v.Settings.TrafficDB, q.Get("node"), trendStart, trendEnd)
	catalogues := map[string]reportCatalogue{}
	result := []M{}
	periods := []M{}
	for _, node := range nodes {
		id := str(node["id"])
		if q.Get("node") != "" && id != q.Get("node") {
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
