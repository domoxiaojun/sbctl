package sbctl

import (
	"context"
	"encoding/csv"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

type userTrafficAgg struct {
	key         string
	label       string
	upload      *big.Int
	download    *big.Int
	connections int64
}

func newUserTrafficAgg(key, label string) *userTrafficAgg {
	return &userTrafficAgg{
		key:      key,
		label:    label,
		upload:   new(big.Int),
		download: new(big.Int),
	}
}

func (a *userTrafficAgg) total() *big.Int {
	return new(big.Int).Add(a.upload, a.download)
}

func sortAndSerializeAgg(m map[string]*userTrafficAgg, grandTotal *big.Int, limit int) []M {
	list := make([]*userTrafficAgg, 0, len(m))
	for _, item := range m {
		list = append(list, item)
	}
	sort.Slice(list, func(i, j int) bool {
		cmp := list[i].total().Cmp(list[j].total())
		if cmp != 0 {
			return cmp > 0
		}
		if list[i].connections != list[j].connections {
			return list[i].connections > list[j].connections
		}
		return list[i].key < list[j].key
	})
	if limit > 0 && len(list) > limit {
		list = list[:limit]
	}
	totalFloat, _ := new(big.Float).SetInt(grandTotal).Float64()
	out := make([]M, 0, len(list))
	for _, item := range list {
		tot := item.total()
		share := 0.0
		if totalFloat > 0 {
			v, _ := new(big.Float).SetInt(tot).Float64()
			share = float64(int(v/totalFloat*1000+0.5)) / 10
		}
		out = append(out, M{
			"key":            item.key,
			"label":          item.label,
			"upload_bytes":   item.upload.String(),
			"download_bytes": item.download.String(),
			"total_bytes":    tot.String(),
			"share_percent":  share,
			"connections":    item.connections,
		})
	}
	return out
}

func (v Views) UserTrafficDetail(userID string, q url.Values) M {
	validIdentity(userID)

	granularity := strings.ToLower(strings.TrimSpace(q.Get("granularity")))
	if granularity != "hour" {
		granularity = "day"
	}
	filterNodes := parseNodeFilter(q)
	nodeClause, nodeArgs := nodeSQLIn("node_id", filterNodes)
	excludeDirect := strings.EqualFold(strings.TrimSpace(q.Get("exclude_direct")), "true") || strings.TrimSpace(q.Get("exclude_direct")) == "1"

	dateStart, dateEnd := trafficDates(q)
	days := 14
	if granularity == "hour" {
		days = 2
	}
	if !dateStart.IsZero() {
		spanDays := int(dateEnd.Sub(dateStart) / (24 * time.Hour))
		if spanDays < 1 {
			spanDays = 1
		}
		if spanDays > managedUsageDays {
			fail("DATE_RANGE_INVALID", "单用户用量最多查询 90 天", 422)
		}
		days = spanDays
		if granularity == "hour" && days > 7 {
			granularity = "day"
		}
	} else {
		if rawDays := strings.TrimSpace(q.Get("days")); rawDays != "" {
			if n, err := strconv.Atoi(rawDays); err == nil {
				days = n
			}
		}
		if granularity == "hour" {
			if days < 1 {
				days = 1
			}
			if days > 7 {
				days = 7
			}
		} else {
			if days < 1 {
				days = 1
			}
			if days > managedUsageDays {
				days = managedUsageDays
			}
		}
	}

	var displayName string
	nodeNames := map[string]string{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		u := d.One("SELECT id,display_name FROM users WHERE id=?", userID)
		if u == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		displayName = str(u["display_name"])
		for _, n := range d.Rows("SELECT id,name FROM nodes") {
			nodeNames[str(n["id"])] = str(n["name"])
		}
	})

	nowLocal := time.Now().In(trafficZone)
	var fromStamp, toStamp string
	bucketKeys := make([]string, 0)
	bucketMap := map[string][2]*big.Int{}

	if granularity == "hour" {
		var startHour, endHour time.Time
		if !dateStart.IsZero() {
			startHour = dateStart
			endHour = dateEnd.Add(-time.Hour)
			curHour := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), nowLocal.Hour(), 0, 0, 0, trafficZone)
			if endHour.After(curHour) {
				endHour = curHour
			}
		} else {
			totalHours := days * 24
			endHour = time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), nowLocal.Hour(), 0, 0, 0, trafficZone)
			startHour = endHour.Add(-time.Duration(totalHours-1) * time.Hour)
		}
		fromStamp = connectionTime(startHour)
		toStamp = connectionTime(endHour.Add(time.Hour))
		for h := startHour; !h.After(endHour); h = h.Add(time.Hour) {
			k := h.Format("2006-01-02T15")
			bucketKeys = append(bucketKeys, k)
			bucketMap[k] = [2]*big.Int{new(big.Int), new(big.Int)}
		}
	} else {
		var startDay, endDay time.Time
		if !dateStart.IsZero() {
			startDay = dateStart
			endDay = dateEnd.AddDate(0, 0, -1)
		} else {
			endDay = time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, trafficZone)
			startDay = endDay.AddDate(0, 0, -(days - 1))
		}
		fromStamp = connectionTime(startDay)
		toStamp = connectionTime(endDay.AddDate(0, 0, 1))
		for day := startDay; !day.After(endDay); day = day.AddDate(0, 0, 1) {
			k := day.Format(time.DateOnly)
			bucketKeys = append(bucketKeys, k)
			bucketMap[k] = [2]*big.Int{new(big.Int), new(big.Int)}
		}
	}

	totalUp := new(big.Int)
	totalDown := new(big.Int)
	nodeAgg := map[string]*userTrafficAgg{}
	protoAgg := map[string]*userTrafficAgg{}
	domainAgg := map[string]*userTrafficAgg{}
	ruleAgg := map[string]*userTrafficAgg{}
	recentConns := make([]M, 0)
	var connCount int64

	if exists(v.Settings.TrafficDB) {
		transaction(v.Settings.TrafficDB, false, func(d *DB) {
			// 1. Time-series & per-node breakdown from managed_usage_hours / managed_usage_days.
			if granularity == "hour" {
				sqlStr := "SELECT hour AS bucket,node_id,upload,download FROM managed_usage_hours WHERE user_id=? AND hour>=? AND hour<=?"
				args := []any{userID, bucketKeys[0], bucketKeys[len(bucketKeys)-1]}
				if nodeClause != "" {
					sqlStr += " AND " + nodeClause
					args = append(args, nodeArgs...)
				}
				for _, r := range d.Rows(sqlStr, args...) {
					b := str(r["bucket"])
					up := bytesInt(r["upload"])
					down := bytesInt(r["download"])
					if pair, ok := bucketMap[b]; ok {
						pair[0].Add(pair[0], up)
						pair[1].Add(pair[1], down)
					}
					totalUp.Add(totalUp, up)
					totalDown.Add(totalDown, down)
					nid := str(r["node_id"])
					agg := nodeAgg[nid]
					if agg == nil {
						label := nodeNames[nid]
						if label == "" {
							label = nid
						}
						agg = newUserTrafficAgg(nid, label)
						nodeAgg[nid] = agg
					}
					agg.upload.Add(agg.upload, up)
					agg.download.Add(agg.download, down)
				}
				// Also include cross-day spans fully contained inside the selected date window so totals match ManagedUserTraffic.
				spanFromDay := bucketKeys[0]
				if len(spanFromDay) > 10 {
					spanFromDay = spanFromDay[:10]
				}
				spanToDay := bucketKeys[len(bucketKeys)-1]
				if len(spanToDay) > 10 {
					spanToDay = spanToDay[:10]
				}
				spanSQL := "SELECT node_id,upload,download FROM managed_usage_spans WHERE user_id=? AND day_from>=? AND day_to<=?"
				spanArgs := []any{userID, spanFromDay, spanToDay}
				if nodeClause != "" {
					spanSQL += " AND " + nodeClause
					spanArgs = append(spanArgs, nodeArgs...)
				}
				for _, r := range d.Rows(spanSQL, spanArgs...) {
					up := bytesInt(r["upload"])
					down := bytesInt(r["download"])
					totalUp.Add(totalUp, up)
					totalDown.Add(totalDown, down)
					nid := str(r["node_id"])
					agg := nodeAgg[nid]
					if agg == nil {
						label := nodeNames[nid]
						if label == "" {
							label = nid
						}
						agg = newUserTrafficAgg(nid, label)
						nodeAgg[nid] = agg
					}
					agg.upload.Add(agg.upload, up)
					agg.download.Add(agg.download, down)
				}
			} else {
				sqlStr := "SELECT day AS bucket,node_id,upload,download FROM managed_usage_days WHERE user_id=? AND day>=? AND day<=?"
				args := []any{userID, bucketKeys[0], bucketKeys[len(bucketKeys)-1]}
				if nodeClause != "" {
					sqlStr += " AND " + nodeClause
					args = append(args, nodeArgs...)
				}
				for _, r := range d.Rows(sqlStr, args...) {
					b := str(r["bucket"])
					up := bytesInt(r["upload"])
					down := bytesInt(r["download"])
					if pair, ok := bucketMap[b]; ok {
						pair[0].Add(pair[0], up)
						pair[1].Add(pair[1], down)
					}
					totalUp.Add(totalUp, up)
					totalDown.Add(totalDown, down)
					nid := str(r["node_id"])
					agg := nodeAgg[nid]
					if agg == nil {
						label := nodeNames[nid]
						if label == "" {
							label = nid
						}
						agg = newUserTrafficAgg(nid, label)
						nodeAgg[nid] = agg
					}
					agg.upload.Add(agg.upload, up)
					agg.download.Add(agg.download, down)
				}
				// Also include cross-day spans fully contained inside the selected date window so totals match ManagedUserTraffic.
				spanFromDay := bucketKeys[0]
				if len(spanFromDay) > 10 {
					spanFromDay = spanFromDay[:10]
				}
				spanToDay := bucketKeys[len(bucketKeys)-1]
				if len(spanToDay) > 10 {
					spanToDay = spanToDay[:10]
				}
				spanSQL := "SELECT node_id,upload,download FROM managed_usage_spans WHERE user_id=? AND day_from>=? AND day_to<=?"
				spanArgs := []any{userID, spanFromDay, spanToDay}
				if nodeClause != "" {
					spanSQL += " AND " + nodeClause
					spanArgs = append(spanArgs, nodeArgs...)
				}
				for _, r := range d.Rows(spanSQL, spanArgs...) {
					up := bytesInt(r["upload"])
					down := bytesInt(r["download"])
					totalUp.Add(totalUp, up)
					totalDown.Add(totalDown, down)
					nid := str(r["node_id"])
					agg := nodeAgg[nid]
					if agg == nil {
						label := nodeNames[nid]
						if label == "" {
							label = nid
						}
						agg = newUserTrafficAgg(nid, label)
						nodeAgg[nid] = agg
					}
					agg.upload.Add(agg.upload, up)
					agg.download.Add(agg.download, down)
				}
			}

			// 2. Per-protocol, per-domain, per-rule & recent connections from connections(user_id).
			// Explicitly include `user_id<>''` so SQLite's query planner proves the partial index
			// traffic_connections_user_time / traffic_connections_user_node_time is usable, and
			// aggregate all breakdowns in a single streaming pass instead of 5-6 separate scans.
			hasUserCol := d.Value("SELECT 1 FROM pragma_table_info('connections') WHERE name='user_id'") != nil
			if hasUserCol {
				where := "WHERE user_id<>'' AND user_id=? AND started_at>=? AND started_at<?"
				args := []any{userID, fromStamp, toStamp}
				if nodeClause != "" {
					where += " AND " + nodeClause
					args = append(args, nodeArgs...)
				}
				if excludeDirect {
					where += " AND LOWER(COALESCE(inbound_type,''))<>'direct'"
				}

				useConnSeries := totalUp.Sign() == 0 && totalDown.Sign() == 0
				protoFast := map[string]*fastConnGroup{}
				domainFast := map[string]*fastConnGroup{}
				ruleFast := map[string]*fastConnGroup{}
				addFast := func(m map[string]*fastConnGroup, key string, up, down int64) {
					g := m[key]
					if g == nil {
						g = &fastConnGroup{name: key}
						m[key] = g
					}
					g.add(up, down)
				}

				rows, qErr := d.Conn().QueryContext(context.Background(),
					"SELECT node_id,inbound_type,domain,destination_ip,rule,outbound,upload,download,started_at FROM connections "+where,
					args...)
				check(qErr)
				defer rows.Close()
				var lastPrefix, lastBucket string
				var bucketCache map[string]string
				resolveUserBucket := func(raw string) string {
					if len(raw) >= 13 {
						prefix := raw[:13]
						if prefix == lastPrefix {
							return lastBucket
						}
						if bucketCache != nil {
							if bk, ok := bucketCache[prefix]; ok {
								lastPrefix, lastBucket = prefix, bk
								return bk
							}
						}
						ts := stamp(raw).In(trafficZone)
						var bk string
						if granularity == "hour" {
							bk = ts.Format("2006-01-02T15")
						} else {
							bk = ts.Format(time.DateOnly)
						}
						if bucketCache == nil {
							bucketCache = make(map[string]string, 64)
						}
						bucketCache[prefix] = bk
						lastPrefix, lastBucket = prefix, bk
						return bk
					}
					ts := stamp(raw).In(trafficZone)
					if granularity == "hour" {
						return ts.Format("2006-01-02T15")
					}
					return ts.Format(time.DateOnly)
				}
				var rNodeID, rInType, rDomain, rDstIP, rRule, rOutbound, rStarted string
				var rUp, rDown int64
				for rows.Next() {
					check(rows.Scan(&rNodeID, &rInType, &rDomain, &rDstIP, &rRule, &rOutbound, &rUp, &rDown, &rStarted))
					connCount++
					pKey := rInType
					if pKey == "" {
						pKey = "unknown"
					}
					addFast(protoFast, pKey, rUp, rDown)

					dKey := rDomain
					if dKey == "" {
						dKey = rDstIP
					}
					if dKey == "" {
						dKey = "unknown"
					}
					addFast(domainFast, dKey, rUp, rDown)

					rKey := rRule
					if rKey == "" {
						rKey = rOutbound
					}
					if rKey == "" {
						rKey = "direct"
					}
					addFast(ruleFast, rKey, rUp, rDown)

					if useConnSeries {
						bk := resolveUserBucket(rStarted)
						upBig := big.NewInt(rUp)
						downBig := big.NewInt(rDown)
						if pair, ok := bucketMap[bk]; ok {
							pair[0].Add(pair[0], upBig)
							pair[1].Add(pair[1], downBig)
						}
						totalUp.Add(totalUp, upBig)
						totalDown.Add(totalDown, downBig)
						agg := nodeAgg[rNodeID]
						if agg == nil {
							label := nodeNames[rNodeID]
							if label == "" {
								label = rNodeID
							}
							agg = newUserTrafficAgg(rNodeID, label)
							nodeAgg[rNodeID] = agg
						}
						agg.upload.Add(agg.upload, upBig)
						agg.download.Add(agg.download, downBig)
						agg.connections++
					}
				}
				check(rows.Err())
				_ = rows.Close()

				for k, g := range protoFast {
					cg := g.toConnectionGroup()
					protoAgg[k] = &userTrafficAgg{key: k, label: strings.ToUpper(k), upload: cg.up, download: cg.down, connections: cg.count}
				}
				for k, g := range domainFast {
					cg := g.toConnectionGroup()
					domainAgg[k] = &userTrafficAgg{key: k, label: k, upload: cg.up, download: cg.down, connections: cg.count}
				}
				for k, g := range ruleFast {
					cg := g.toConnectionGroup()
					ruleAgg[k] = &userTrafficAgg{key: k, label: k, upload: cg.up, download: cg.down, connections: cg.count}
				}

				// Recent connections (latest 20) — streams directly from descending index.
				if connCount > 0 {
					for _, r := range d.Rows("SELECT node_id,connection_id,inbound_tag,inbound_type,network,domain,destination,destination_ip,destination_port,outbound,rule,upload,download,started_at,closed_at FROM connections "+where+" ORDER BY started_at DESC LIMIT 20", args...) {
						nid := str(r["node_id"])
						nName := nodeNames[nid]
						if nName == "" {
							nName = nid
						}
						recentConns = append(recentConns, M{
							"node_id":          nid,
							"node_name":        nName,
							"connection_id":    str(r["connection_id"]),
							"inbound":          str(r["inbound_tag"]),
							"inbound_type":     str(r["inbound_type"]),
							"network":          str(r["network"]),
							"domain":           str(r["domain"]),
							"destination":      str(r["destination"]),
							"destination_ip":   str(r["destination_ip"]),
							"destination_port": integer(r["destination_port"]),
							"outbound":         str(r["outbound"]),
							"rule":             str(r["rule"]),
							"upload_bytes":     strconv.FormatInt(integer(r["upload"]), 10),
							"download_bytes":   strconv.FormatInt(integer(r["download"]), 10),
							"started_at":       str(r["started_at"]),
							"closed_at":        str(r["closed_at"]),
						})
					}
				}
			}
		})
	}

	grandTotal := new(big.Int).Add(totalUp, totalDown)
	connGrandTotal := new(big.Int)
	for _, a := range protoAgg {
		connGrandTotal.Add(connGrandTotal, a.total())
	}
	if connGrandTotal.Sign() == 0 {
		connGrandTotal = grandTotal
	}

	series := make([]M, 0, len(bucketKeys))
	for _, k := range bucketKeys {
		pair := bucketMap[k]
		tot := new(big.Int).Add(pair[0], pair[1])
		stampISO := k
		if granularity == "hour" {
			if t, err := time.ParseInLocation("2006-01-02T15", k, trafficZone); err == nil {
				stampISO = t.UTC().Format(time.RFC3339)
			}
		} else {
			if t, err := time.ParseInLocation(time.DateOnly, k, trafficZone); err == nil {
				stampISO = t.UTC().Format(time.RFC3339)
			}
		}
		series = append(series, M{
			"bucket":         k,
			"stamp":          stampISO,
			"upload_bytes":   pair[0].String(),
			"download_bytes": pair[1].String(),
			"total_bytes":    tot.String(),
		})
	}

	return M{
		"user_id":      userID,
		"display_name": displayName,
		"granularity":  granularity,
		"days":         days,
		"from":         fromStamp,
		"to":           toStamp,
		"timezone":     trafficZone.String(),
		"summary": M{
			"upload_bytes":          totalUp.String(),
			"download_bytes":        totalDown.String(),
			"total_bytes":           grandTotal.String(),
			"active_nodes":          len(nodeAgg),
			"connection_count":      connCount,
			"attribution_available": connCount > 0,
		},
		"series":             series,
		"nodes":              sortAndSerializeAgg(nodeAgg, grandTotal, 20),
		"protocols":          sortAndSerializeAgg(protoAgg, connGrandTotal, 12),
		"domains":            sortAndSerializeAgg(domainAgg, connGrandTotal, 20),
		"rules":              sortAndSerializeAgg(ruleAgg, connGrandTotal, 12),
		"recent_connections": recentConns,
	}
}

type userConnQuerySpec struct {
	userID      string
	displayName string
	nodeNames   map[string]string
	where       string
	args        []any
	orderBy     string
	page        int
	pageSize    int
	fromStamp   string
	toStamp     string
}

func isBlockedConnectionRow(outbound, outboundType, rule string) bool {
	ob := strings.ToLower(strings.TrimSpace(outbound))
	obt := strings.ToLower(strings.TrimSpace(outboundType))
	rl := strings.ToLower(strings.TrimSpace(rule))
	return ob == "block" || obt == "block" || obt == "reject" || strings.Contains(rl, "reject") || strings.Contains(rl, "action=reject")
}

func (v Views) buildUserConnQuery(userID string, q url.Values) userConnQuerySpec {
	validIdentity(userID)
	var displayName string
	nodeNames := map[string]string{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		u := d.One("SELECT id,display_name FROM users WHERE id=?", userID)
		if u == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		displayName = str(u["display_name"])
		for _, n := range d.Rows("SELECT id,name FROM nodes") {
			nodeNames[str(n["id"])] = str(n["name"])
		}
	})

	nowLocal := time.Now().In(trafficZone)
	days := 14
	if rawDays := strings.TrimSpace(q.Get("days")); rawDays != "" {
		if n, err := strconv.Atoi(rawDays); err == nil && n >= 1 && n <= managedUsageDays {
			days = n
		}
	}
	endDay := time.Date(nowLocal.Year(), nowLocal.Month(), nowLocal.Day(), 0, 0, 0, 0, trafficZone)
	startDay := endDay.AddDate(0, 0, -(days - 1))
	fromStamp := connectionTime(startDay)
	toStamp := connectionTime(endDay.AddDate(0, 0, 1))

	if rawFrom := strings.TrimSpace(q.Get("from")); rawFrom != "" {
		if t, err := time.ParseInLocation(time.DateOnly, rawFrom, trafficZone); err == nil {
			fromStamp = connectionTime(t)
		} else if t, err := time.Parse(time.RFC3339Nano, rawFrom); err == nil {
			fromStamp = connectionTime(t)
		}
	}
	if rawTo := strings.TrimSpace(q.Get("to")); rawTo != "" {
		if t, err := time.ParseInLocation(time.DateOnly, rawTo, trafficZone); err == nil {
			toStamp = connectionTime(t.AddDate(0, 0, 1))
		} else if t, err := time.Parse(time.RFC3339Nano, rawTo); err == nil {
			toStamp = connectionTime(t)
		}
	}

	conds := []string{"user_id<>''", "user_id=?", "started_at>=?", "started_at<?"}
	args := []any{userID, fromStamp, toStamp}

	if filterNodes := parseNodeFilter(q); len(filterNodes) > 0 {
		clause, nodeArgs := nodeSQLIn("node_id", filterNodes)
		conds = append(conds, clause)
		args = append(args, nodeArgs...)
	}
	if proto := strings.ToLower(strings.TrimSpace(q.Get("protocol"))); proto != "" {
		conds = append(conds, "LOWER(inbound_type)=?")
		args = append(args, proto)
	}
	if netType := strings.ToLower(strings.TrimSpace(q.Get("network"))); netType == "tcp" || netType == "udp" {
		conds = append(conds, "LOWER(network)=?")
		args = append(args, netType)
	}
	escapeLike := func(s string) string {
		s = strings.ReplaceAll(s, `\`, `\\`)
		s = strings.ReplaceAll(s, `%`, `\%`)
		s = strings.ReplaceAll(s, `_`, `\_`)
		return s
	}
	if dom := strings.ToLower(strings.TrimSpace(q.Get("domain"))); dom != "" && len(dom) <= 253 {
		conds = append(conds, "(LOWER(domain)=? OR LOWER(domain) LIKE ? ESCAPE '\\')")
		args = append(args, dom, "%."+escapeLike(dom))
	}
	if srcIP := strings.TrimSpace(q.Get("source_ip")); srcIP != "" {
		conds = append(conds, "source_ip<>'' AND source_ip=?")
		args = append(args, srcIP)
	}
	if dstIP := strings.TrimSpace(q.Get("destination_ip")); dstIP != "" {
		conds = append(conds, "destination_ip<>'' AND destination_ip=?")
		args = append(args, dstIP)
	}
	if rawPort := strings.TrimSpace(q.Get("port")); rawPort != "" {
		if p, err := strconv.Atoi(rawPort); err == nil && p >= 1 && p <= 65535 {
			conds = append(conds, "destination_port>0 AND destination_port=?")
			args = append(args, p)
		}
	}
	if ob := strings.TrimSpace(q.Get("outbound")); ob != "" {
		conds = append(conds, "outbound=?")
		args = append(args, ob)
	}
	if rl := strings.TrimSpace(q.Get("rule")); rl != "" && len(rl) <= 128 {
		conds = append(conds, "rule LIKE ? ESCAPE '\\'")
		args = append(args, "%"+escapeLike(rl)+"%")
	}
	if strings.EqualFold(strings.TrimSpace(q.Get("blocked")), "true") {
		conds = append(conds, "(LOWER(outbound)='block' OR LOWER(outbound_type) IN ('block','reject') OR LOWER(rule) LIKE '%reject%')")
	}
	if strings.EqualFold(strings.TrimSpace(q.Get("exclude_direct")), "true") || strings.TrimSpace(q.Get("exclude_direct")) == "1" {
		conds = append(conds, "LOWER(COALESCE(inbound_type,''))<>'direct'")
	}
	if search := strings.ToLower(strings.TrimSpace(q.Get("q"))); search != "" && len(search) <= 128 {
		pat := "%" + escapeLike(search) + "%"
		conds = append(conds, "(LOWER(domain) LIKE ? ESCAPE '\\' OR LOWER(destination) LIKE ? ESCAPE '\\' OR LOWER(destination_ip) LIKE ? ESCAPE '\\' OR LOWER(source_ip) LIKE ? ESCAPE '\\' OR LOWER(inbound_tag) LIKE ? ESCAPE '\\' OR LOWER(inbound_type) LIKE ? ESCAPE '\\' OR LOWER(outbound) LIKE ? ESCAPE '\\' OR LOWER(rule) LIKE ? ESCAPE '\\')")
		args = append(args, pat, pat, pat, pat, pat, pat, pat, pat)
	}

	orderBy := "started_at DESC, connection_id DESC"
	switch strings.ToLower(strings.TrimSpace(q.Get("sort"))) {
	case "bytes":
		orderBy = "(upload + download) DESC, started_at DESC"
	case "download":
		orderBy = "download DESC, started_at DESC"
	case "upload":
		orderBy = "upload DESC, started_at DESC"
	}

	page := 1
	if rawPage := strings.TrimSpace(q.Get("page")); rawPage != "" {
		if n, err := strconv.Atoi(rawPage); err == nil && n >= 1 && n <= 10000 {
			page = n
		}
	}
	pageSize := 20
	if rawSize := strings.TrimSpace(q.Get("page_size")); rawSize != "" {
		if n, err := strconv.Atoi(rawSize); err == nil && n >= 1 && n <= 200 {
			pageSize = n
		}
	}

	return userConnQuerySpec{
		userID:      userID,
		displayName: displayName,
		nodeNames:   nodeNames,
		where:       "WHERE " + strings.Join(conds, " AND "),
		args:        args,
		orderBy:     orderBy,
		page:        page,
		pageSize:    pageSize,
		fromStamp:   fromStamp,
		toStamp:     toStamp,
	}
}

func (v Views) UserConnectionsAudit(userID string, q url.Values, geo *connectionGeo) M {
	spec := v.buildUserConnQuery(userID, q)
	var total int64
	totalUp := new(big.Int)
	totalDown := new(big.Int)
	items := make([]M, 0)

	if exists(v.Settings.TrafficDB) {
		geoCache := map[string]string{}
		lookupGeo := func(rawIP string) string {
			if rawIP == "" {
				return ""
			}
			if val, ok := geoCache[rawIP]; ok {
				return val
			}
			label := formatGeoLabelForCSV(geo, rawIP)
			geoCache[rawIP] = label
			return label
		}
		transaction(v.Settings.TrafficDB, false, func(d *DB) {
			if d.Value("SELECT 1 FROM pragma_table_info('connections') WHERE name='user_id'") == nil {
				return
			}
			if agg := d.One("SELECT COUNT(*) AS cnt, COALESCE(SUM(upload),0) AS up, COALESCE(SUM(download),0) AS down FROM connections "+spec.where, spec.args...); agg != nil {
				total = integer(agg["cnt"])
				totalUp.SetInt64(integer(agg["up"]))
				totalDown.SetInt64(integer(agg["down"]))
			}
			offset := (spec.page - 1) * spec.pageSize
			pageArgs := append(append([]any{}, spec.args...), spec.pageSize, offset)
			rows := d.Rows("SELECT node_id,connection_id,inbound_tag,inbound_type,network,source_ip,domain,destination,destination_ip,destination_port,outbound,outbound_type,rule,upload,download,started_at,closed_at FROM connections "+spec.where+" ORDER BY "+spec.orderBy+" LIMIT ? OFFSET ?", pageArgs...)
			for _, r := range rows {
				nid := str(r["node_id"])
				nName := spec.nodeNames[nid]
				if nName == "" {
					nName = nid
				}
				up := integer(r["upload"])
				down := integer(r["download"])
				srcIP := str(r["source_ip"])
				dstIP := str(r["destination_ip"])
				ob := str(r["outbound"])
				obt := str(r["outbound_type"])
				rl := str(r["rule"])
				items = append(items, M{
					"node_id":          nid,
					"node_name":        nName,
					"connection_id":    str(r["connection_id"]),
					"inbound":          str(r["inbound_tag"]),
					"inbound_type":     str(r["inbound_type"]),
					"network":          str(r["network"]),
					"source_ip":        srcIP,
					"source_geo":       lookupGeo(srcIP),
					"domain":           str(r["domain"]),
					"destination":      str(r["destination"]),
					"destination_ip":   dstIP,
					"destination_port": integer(r["destination_port"]),
					"destination_geo":  lookupGeo(dstIP),
					"outbound":         ob,
					"outbound_type":    obt,
					"rule":             rl,
					"blocked":          isBlockedConnectionRow(ob, obt, rl),
					"upload_bytes":     strconv.FormatInt(up, 10),
					"download_bytes":   strconv.FormatInt(down, 10),
					"total_bytes":      strconv.FormatInt(up+down, 10),
					"started_at":       str(r["started_at"]),
					"closed_at":        str(r["closed_at"]),
				})
			}
		})
	}

	grandTotal := new(big.Int).Add(totalUp, totalDown)
	return M{
		"user_id":              spec.userID,
		"display_name":         spec.displayName,
		"from":                 spec.fromStamp,
		"to":                   spec.toStamp,
		"page":                 spec.page,
		"page_size":            spec.pageSize,
		"total":                total,
		"total_upload_bytes":   totalUp.String(),
		"total_download_bytes": totalDown.String(),
		"total_bytes":          grandTotal.String(),
		"items":                items,
	}
}

func (v Views) ExportUserConnectionsCSV(w http.ResponseWriter, userID string, q url.Values, geo *connectionGeo) {
	spec := v.buildUserConnQuery(userID, q)
	rows := []M{}
	if exists(v.Settings.TrafficDB) {
		transaction(v.Settings.TrafficDB, false, func(d *DB) {
			if d.Value("SELECT 1 FROM pragma_table_info('connections') WHERE name='user_id'") == nil {
				return
			}
			args := append(append([]any{}, spec.args...), maxConnectionCSVRows)
			rows = d.Rows("SELECT node_id,connection_id,inbound_tag,inbound_type,network,source_ip,domain,destination,destination_ip,destination_port,outbound,outbound_type,rule,upload,download,started_at,closed_at FROM connections "+spec.where+" ORDER BY "+spec.orderBy+" LIMIT ?", args...)
		})
	}
	geoCache := map[string]string{}
	lookupGeo := func(rawIP string) string {
		if rawIP == "" {
			return ""
		}
		if val, ok := geoCache[rawIP]; ok {
			return val
		}
		label := formatGeoLabelForCSV(geo, rawIP)
		geoCache[rawIP] = label
		return label
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="sbctl-user-%s-audit-%s.csv"`, spec.userID, time.Now().In(trafficZone).Format("20060102-150405")))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("\xef\xbb\xbf"))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"用户 ID", "用户名", "建立时间", "结束时间", "节点", "入站标签", "协议", "传输层",
		"来源 IP", "来源归属地", "目标域名", "目标 IP", "目标归属地", "目标端口",
		"出站", "路由规则", "状态", "上传字节", "下载字节", "合计字节",
	})
	for _, r := range rows {
		nid := str(r["node_id"])
		nName := spec.nodeNames[nid]
		if nName == "" {
			nName = nid
		}
		up := integer(r["upload"])
		down := integer(r["download"])
		srcIP := str(r["source_ip"])
		dstIP := str(r["destination_ip"])
		ob := str(r["outbound"])
		obt := str(r["outbound_type"])
		rl := str(r["rule"])
		state := "放行"
		if isBlockedConnectionRow(ob, obt, rl) {
			state = "拦截"
		}
		_ = cw.Write([]string{
			csvSafeCell(spec.userID),
			csvSafeCell(spec.displayName),
			csvSafeCell(str(r["started_at"])),
			csvSafeCell(str(r["closed_at"])),
			csvSafeCell(nName),
			csvSafeCell(str(r["inbound_tag"])),
			csvSafeCell(str(r["inbound_type"])),
			csvSafeCell(str(r["network"])),
			csvSafeCell(srcIP),
			csvSafeCell(lookupGeo(srcIP)),
			csvSafeCell(str(r["domain"])),
			csvSafeCell(dstIP),
			csvSafeCell(lookupGeo(dstIP)),
			strconv.FormatInt(integer(r["destination_port"]), 10),
			csvSafeCell(ob),
			csvSafeCell(rl),
			state,
			strconv.FormatInt(up, 10),
			strconv.FormatInt(down, 10),
			strconv.FormatInt(up+down, 10),
		})
	}
	cw.Flush()
}
