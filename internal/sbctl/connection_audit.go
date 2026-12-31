package sbctl

import (
	"context"
	"encoding/csv"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	auditLargeConnBytes      int64 = 50 << 20 // 50 MiB
	auditUploadHeavyMinBytes int64 = 1 << 20  // 1 MiB
	auditLongConnSeconds           = 600.0    // 10 minutes
	maxConnectionCSVRows           = 10000
)

var sensitivePorts = map[int64]bool{
	22: true, 23: true, 25: true, 135: true, 139: true, 445: true,
	1433: true, 3306: true, 3389: true, 5432: true, 6379: true,
}

func portGroupCondition(group string) string {
	switch group {
	case "web":
		return " AND destination_port IN (80,443,8080,8443)"
	case "dns":
		return " AND destination_port IN (53,853,5353)"
	case "ssh_rdp":
		return " AND destination_port IN (22,3389,5900)"
	case "mail":
		return " AND destination_port IN (25,110,143,465,587,993,995)"
	case "sensitive":
		return " AND destination_port IN (22,23,25,135,139,445,1433,3306,3389,5432,6379)"
	case "high_ports":
		return " AND destination_port>=10000"
	default:
		fail("INVALID_REQUEST", "端口分组参数无效", 422)
		return ""
	}
}

func portServiceName(port int64) string {
	switch port {
	case 22:
		return "SSH"
	case 23:
		return "Telnet"
	case 25:
		return "SMTP"
	case 53:
		return "DNS"
	case 80:
		return "HTTP"
	case 110:
		return "POP3"
	case 123:
		return "NTP"
	case 143:
		return "IMAP"
	case 443:
		return "HTTPS/QUIC"
	case 445:
		return "SMB"
	case 465, 587:
		return "SMTPS"
	case 853:
		return "DoT"
	case 993:
		return "IMAPS"
	case 995:
		return "POP3S"
	case 1433:
		return "MSSQL"
	case 3306:
		return "MySQL"
	case 3389:
		return "RDP"
	case 5228:
		return "GCM/FCM"
	case 5353:
		return "mDNS"
	case 5432:
		return "PostgreSQL"
	case 5900:
		return "VNC"
	case 6379:
		return "Redis"
	case 8080:
		return "HTTP-Alt"
	case 8443:
		return "HTTPS-Alt"
	default:
		return ""
	}
}

func isBlockedOutbound(outboundType, outbound string) bool {
	ot := strings.ToLower(strings.TrimSpace(outboundType))
	ob := strings.ToLower(strings.TrimSpace(outbound))
	return ot == "block" || ot == "reject" || ob == "block" || ob == "reject"
}

func connectionDurationSeconds(startedAt, closedAt string) float64 {
	if len(startedAt) < 19 || len(closedAt) < 19 {
		return 0
	}
	s, err1 := time.Parse("2006-01-02T15:04:05", startedAt[:19])
	e, err2 := time.Parse("2006-01-02T15:04:05", closedAt[:19])
	if err1 != nil || err2 != nil || e.Before(s) {
		return 0
	}
	return e.Sub(s).Seconds()
}

type auditInsightAccumulator struct {
	sourceIPs   map[string]struct{}
	domains     map[string]struct{}
	destIPs     map[string]struct{}
	tcpCount    int64
	tcpBytes    *big.Int
	udpCount    int64
	udpBytes    *big.Int
	ipv4Count   int64
	ipv4Bytes   *big.Int
	ipv6Count   int64
	ipv6Bytes   *big.Int
	upHeavyCnt  int64
	upHeavyByte *big.Int
	sensCnt     int64
	sensBytes   *big.Int
	blockCnt    int64
	blockBytes  *big.Int
	largeCnt    int64
	largeBytes  *big.Int
	longCnt     int64
	directCnt   int64
}

func newAuditInsightAccumulator() *auditInsightAccumulator {
	return &auditInsightAccumulator{
		sourceIPs:   map[string]struct{}{},
		domains:     map[string]struct{}{},
		destIPs:     map[string]struct{}{},
		tcpBytes:    new(big.Int),
		udpBytes:    new(big.Int),
		ipv4Bytes:   new(big.Int),
		ipv6Bytes:   new(big.Int),
		upHeavyByte: new(big.Int),
		sensBytes:   new(big.Int),
		blockBytes:  new(big.Int),
		largeBytes:  new(big.Int),
	}
}

func (a *auditInsightAccumulator) observe(inboundType, network, sourceIP, domain, destIP string, destPort int64, outboundType, outbound string, up, down int64, startedAt, closedAt string) {
	if strings.EqualFold(strings.TrimSpace(inboundType), "direct") {
		a.directCnt++
	}
	if sourceIP != "" {
		a.sourceIPs[sourceIP] = struct{}{}
	}
	if domain != "" {
		a.domains[domain] = struct{}{}
	}
	if destIP != "" {
		a.destIPs[destIP] = struct{}{}
	}
	rowTotal := new(big.Int).Add(big.NewInt(up), big.NewInt(down))
	switch strings.ToLower(network) {
	case "tcp":
		a.tcpCount++
		a.tcpBytes.Add(a.tcpBytes, rowTotal)
	case "udp":
		a.udpCount++
		a.udpBytes.Add(a.udpBytes, rowTotal)
	}
	if destIP != "" {
		if strings.Contains(destIP, ":") {
			a.ipv6Count++
			a.ipv6Bytes.Add(a.ipv6Bytes, rowTotal)
		} else {
			a.ipv4Count++
			a.ipv4Bytes.Add(a.ipv4Bytes, rowTotal)
		}
	}
	if up > down && rowTotal.Cmp(big.NewInt(auditUploadHeavyMinBytes)) >= 0 {
		a.upHeavyCnt++
		a.upHeavyByte.Add(a.upHeavyByte, rowTotal)
	}
	if sensitivePorts[destPort] {
		a.sensCnt++
		a.sensBytes.Add(a.sensBytes, rowTotal)
	}
	if isBlockedOutbound(outboundType, outbound) {
		a.blockCnt++
		a.blockBytes.Add(a.blockBytes, rowTotal)
	}
	if rowTotal.Cmp(big.NewInt(auditLargeConnBytes)) >= 0 {
		a.largeCnt++
		a.largeBytes.Add(a.largeBytes, rowTotal)
	}
	if connectionDurationSeconds(startedAt, closedAt) >= auditLongConnSeconds {
		a.longCnt++
	}
}

func (a *auditInsightAccumulator) result() M {
	return M{
		"unique_source_ips":          len(a.sourceIPs),
		"unique_domains":             len(a.domains),
		"unique_destination_ips":     len(a.destIPs),
		"tcp_connections":            a.tcpCount,
		"tcp_bytes":                  a.tcpBytes.String(),
		"udp_connections":            a.udpCount,
		"udp_bytes":                  a.udpBytes.String(),
		"ipv4_connections":           a.ipv4Count,
		"ipv4_bytes":                 a.ipv4Bytes.String(),
		"ipv6_connections":           a.ipv6Count,
		"ipv6_bytes":                 a.ipv6Bytes.String(),
		"upload_heavy_connections":   a.upHeavyCnt,
		"upload_heavy_bytes":         a.upHeavyByte.String(),
		"sensitive_port_connections": a.sensCnt,
		"sensitive_port_bytes":       a.sensBytes.String(),
		"blocked_connections":        a.blockCnt,
		"blocked_bytes":              a.blockBytes.String(),
		"large_connections":          a.largeCnt,
		"large_bytes":                a.largeBytes.String(),
		"long_connections":           a.longCnt,
		"direct_connections":         a.directCnt,
	}
}

func computeConnectionAuditInsights(d *DB, f connectionQuery) M {
	acc := newAuditInsightAccumulator()
	if !f.start.Before(f.end) {
		return acc.result()
	}
	rows, err := d.conn.QueryContext(context.Background(),
		"SELECT inbound_type,network,source_ip,domain,destination_ip,destination_port,outbound_type,outbound,upload,download,started_at,closed_at"+connectionRange+f.conditions,
		f.bounds(f.start, f.end)...)
	check(err)
	defer rows.Close()
	for rows.Next() {
		var inboundType, network, sourceIP, domain, destIP, outboundType, outbound, startedAt, closedAt string
		var destPort, up, down int64
		check(rows.Scan(&inboundType, &network, &sourceIP, &domain, &destIP, &destPort, &outboundType, &outbound, &up, &down, &startedAt, &closedAt))
		acc.observe(inboundType, network, sourceIP, domain, destIP, destPort, outboundType, outbound, up, down, startedAt, closedAt)
	}
	check(rows.Err())
	return acc.result()
}

func countryBucketForIP(geo *connectionGeo, raw string) (code, label string) {
	addr := connectionIP(raw)
	if !addr.IsValid() {
		return "", ""
	}
	cls := classifyIPAddress(addr)
	if cls != "public" {
		return "PRIVATE", "内网 / 保留地址"
	}
	if geo == nil {
		return "", ""
	}
	loc := geo.lookupLocation(addr.String())
	if loc.countryCode == "" {
		return "", ""
	}
	lbl := loc.country
	if lbl == "" {
		lbl = loc.countryCode
	}
	return loc.countryCode, lbl
}

func foldIPGroupsByCountry(geo *connectionGeo, ipGroups []connectionGroup, rank string) []M {
	if len(ipGroups) == 0 {
		return []M{}
	}
	type countryAgg struct {
		group connectionGroup
		label string
	}
	byCode := map[string]*countryAgg{}
	for _, g := range ipGroups {
		code, label := countryBucketForIP(geo, g.name)
		if code == "" {
			continue
		}
		cur := byCode[code]
		if cur == nil {
			cur = &countryAgg{
				group: connectionGroup{name: code, up: new(big.Int), down: new(big.Int), total: new(big.Int)},
				label: label,
			}
			byCode[code] = cur
		}
		cur.group.count += g.count
		cur.group.up.Add(cur.group.up, g.up)
		cur.group.down.Add(cur.group.down, g.down)
		cur.group.total.Add(cur.group.total, g.total)
	}
	list := make([]*countryAgg, 0, len(byCode))
	for _, agg := range byCode {
		list = append(list, agg)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].group.better(list[j].group, rank)
	})
	if len(list) > 20 {
		list = list[:20]
	}
	out := make([]M, 0, len(list))
	for _, agg := range list {
		item := agg.group.item()
		if agg.label != "" {
			item["label"] = agg.label
		}
		out = append(out, item)
	}
	return out
}

func asnBucketForIP(geo *connectionGeo, raw string) (code, label string) {
	if geo == nil {
		return "", ""
	}
	addr := connectionIP(raw)
	if !publicGeoIP(addr) {
		return "", ""
	}
	loc := geo.lookupLocation(addr.String())
	if loc.asn == 0 {
		return "", ""
	}
	code = fmt.Sprintf("AS%d", loc.asn)
	if loc.asOrg != "" {
		return code, code + " " + loc.asOrg
	}
	if loc.isp != "" {
		return code, code + " " + loc.isp
	}
	return code, code
}

func foldIPGroupsByASN(geo *connectionGeo, ipGroups []connectionGroup, rank string) []M {
	if len(ipGroups) == 0 || geo == nil {
		return []M{}
	}
	type asnAgg struct {
		group connectionGroup
		label string
	}
	byCode := map[string]*asnAgg{}
	for _, g := range ipGroups {
		code, label := asnBucketForIP(geo, g.name)
		if code == "" {
			continue
		}
		cur := byCode[code]
		if cur == nil {
			cur = &asnAgg{
				group: connectionGroup{name: code, up: new(big.Int), down: new(big.Int), total: new(big.Int)},
				label: label,
			}
			byCode[code] = cur
		}
		cur.group.count += g.count
		cur.group.up.Add(cur.group.up, g.up)
		cur.group.down.Add(cur.group.down, g.down)
		cur.group.total.Add(cur.group.total, g.total)
	}
	list := make([]*asnAgg, 0, len(byCode))
	for _, agg := range byCode {
		list = append(list, agg)
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].group.better(list[j].group, rank)
	})
	if len(list) > 20 {
		list = list[:20]
	}
	out := make([]M, 0, len(list))
	for _, agg := range list {
		item := agg.group.item()
		if agg.label != "" {
			item["label"] = agg.label
		}
		out = append(out, item)
	}
	return out
}

func (v Views) trafficConnectionsCountryFiltered(d *DB, f connectionQuery, geo *connectionGeo, result M, summary M) {
	rows := d.Rows("SELECT *"+connectionRange+f.conditions+" ORDER BY "+f.orderBy, f.bounds(f.start, f.end)...)
	geoCache := map[string][2]string{}
	lookupBucket := func(raw string) (string, string) {
		if cached, ok := geoCache[raw]; ok {
			return cached[0], cached[1]
		}
		code, label := countryBucketForIP(geo, raw)
		geoCache[raw] = [2]string{code, label}
		return code, label
	}
	asnCache := map[string][2]string{}
	lookupASN := func(raw string) (string, string) {
		if cached, ok := asnCache[raw]; ok {
			return cached[0], cached[1]
		}
		code, label := asnBucketForIP(geo, raw)
		asnCache[raw] = [2]string{code, label}
		return code, label
	}

	var matched []M
	var total int64
	upTotal, downTotal := new(big.Int), new(big.Int)
	acc := newAuditInsightAccumulator()
	trendAcc := map[string]*connectionGroup{}
	dimAcc := map[string]map[string]*connectionGroup{}
	countryLabels := map[string]string{}
	asnLabels := map[string]string{}
	if len(f.dimensions) > 0 {
		for _, extraDim := range []string{"outbound_types", "destination_ports", "source_countries", "destination_countries", "source_asns", "destination_asns"} {
			if !slices.Contains(f.dimensions, extraDim) {
				f.dimensions = append(f.dimensions, extraDim)
				summary[extraDim] = []M{}
			}
		}
	}
	for _, dim := range f.dimensions {
		dimAcc[dim] = map[string]*connectionGroup{}
	}
	unattrib := &connectionGroup{up: new(big.Int), down: new(big.Int)}

	addGroup := func(m map[string]*connectionGroup, key string, up, down int64) {
		if key == "" {
			return
		}
		g := m[key]
		if g == nil {
			g = &connectionGroup{name: key, up: new(big.Int), down: new(big.Int)}
			m[key] = g
		}
		g.count++
		if up != 0 {
			g.up.Add(g.up, big.NewInt(up))
		}
		if down != 0 {
			g.down.Add(g.down, big.NewInt(down))
		}
	}

	for _, r := range rows {
		srcIP := str(r["source_ip"])
		if srcIP == "" {
			srcIP = observedSourceIP(str(r["source"]))
		}
		dstIP := str(r["destination_ip"])
		if dstIP == "" {
			dstIP = str(r["destination"])
		}
		srcCode, srcLabel := lookupBucket(srcIP)
		dstCode, dstLabel := lookupBucket(dstIP)
		srcASN, srcASNLabel := lookupASN(srcIP)
		dstASN, dstASNLabel := lookupASN(dstIP)
		if f.sourceCountry != "" && srcCode != f.sourceCountry {
			continue
		}
		if f.destinationCountry != "" && dstCode != f.destinationCountry {
			continue
		}
		if f.sourceASN != "" && srcASN != f.sourceASN {
			continue
		}
		if f.destinationASN != "" && dstASN != f.destinationASN {
			continue
		}
		if srcCode != "" && srcLabel != "" {
			countryLabels[srcCode] = srcLabel
		}
		if dstCode != "" && dstLabel != "" {
			countryLabels[dstCode] = dstLabel
		}
		if srcASN != "" && srcASNLabel != "" {
			asnLabels[srcASN] = srcASNLabel
		}
		if dstASN != "" && dstASNLabel != "" {
			asnLabels[dstASN] = dstASNLabel
		}

		matched = append(matched, r)
		up, down := integer(r["upload"]), integer(r["download"])
		total++
		upTotal.Add(upTotal, big.NewInt(up))
		downTotal.Add(downTotal, big.NewInt(down))
		startedAt := str(r["started_at"])
		closedAt := str(r["closed_at"])
		destPort := integer(r["destination_port"])
		acc.observe(str(r["inbound_type"]), str(r["network"]), str(r["source_ip"]), str(r["domain"]), str(r["destination_ip"]), destPort, str(r["outbound_type"]), str(r["outbound"]), up, down, startedAt, closedAt)

		if f.trend != "" && len(startedAt) >= 19 {
			if ts, err := time.Parse("2006-01-02T15:04:05", startedAt[:19]); err == nil {
				loc := ts.UTC().In(trafficZone)
				var tk string
				if f.trend == "day" {
					tk = loc.Format("2006-01-02") + "T00:00:00+08:00"
				} else {
					tk = loc.Format("2006-01-02T15") + ":00:00+08:00"
				}
				addGroup(trendAcc, tk, up, down)
			}
		}
		if str(r["source_ip"]) == "" {
			unattrib.count++
			unattrib.up.Add(unattrib.up, big.NewInt(up))
			unattrib.down.Add(unattrib.down, big.NewInt(down))
		}
		for _, dim := range f.dimensions {
			switch dim {
			case "source_countries":
				addGroup(dimAcc[dim], srcCode, up, down)
			case "destination_countries":
				addGroup(dimAcc[dim], dstCode, up, down)
			case "source_asns":
				addGroup(dimAcc[dim], srcASN, up, down)
			case "destination_asns":
				addGroup(dimAcc[dim], dstASN, up, down)
			case "ip_versions":
				if dip := str(r["destination_ip"]); dip != "" {
					if strings.Contains(dip, ":") {
						addGroup(dimAcc[dim], "ipv6", up, down)
					} else {
						addGroup(dimAcc[dim], "ipv4", up, down)
					}
				}
			case "destination_ports":
				if destPort > 0 {
					addGroup(dimAcc[dim], strconv.FormatInt(destPort, 10), up, down)
				}
			default:
				if col := connectionDimensions[dim]; col != "" {
					addGroup(dimAcc[dim], str(r[col]), up, down)
				}
			}
		}
	}

	result["total"] = total
	result["upload_bytes"] = upTotal.String()
	result["download_bytes"] = downTotal.String()
	result["audit_insights"] = acc.result()

	if f.trend != "" {
		keys := make([]string, 0, len(trendAcc))
		for k := range trendAcc {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		trend := make([]M, 0, len(keys))
		for _, k := range keys {
			g := trendAcc[k]
			p := g.item()
			delete(p, "name")
			p["timestamp"] = k
			trend = append(trend, p)
		}
		result["trend"] = trend
	}

	for _, dim := range f.dimensions {
		list := make([]connectionGroup, 0, len(dimAcc[dim]))
		for _, g := range dimAcc[dim] {
			g.total = new(big.Int).Add(g.up, g.down)
			list = append(list, *g)
		}
		sort.Slice(list, func(i, j int) bool {
			return list[i].better(list[j], f.rank)
		})
		if len(list) > 20 {
			list = list[:20]
		}
		items := make([]M, 0, len(list))
		for _, g := range list {
			entry := g.item()
			if (dim == "source_countries" || dim == "destination_countries") && countryLabels[g.name] != "" {
				entry["label"] = countryLabels[g.name]
			} else if (dim == "source_asns" || dim == "destination_asns") && asnLabels[g.name] != "" {
				entry["label"] = asnLabels[g.name]
			}
			items = append(items, entry)
		}
		summary[dim] = items
	}
	if slices.Contains(f.dimensions, "source_ips") {
		result["source_ip_unattributed"] = M{
			"connections":    unattrib.count,
			"upload_bytes":   unattrib.up.String(),
			"download_bytes": unattrib.down.String(),
		}
	}

	offset := (f.page - 1) * f.size
	if offset < len(matched) {
		endIdx := min(offset+f.size, len(matched))
		items := make([]M, 0, endIdx-offset)
		for _, r := range matched[offset:endIdx] {
			items = append(items, connectionRowToItem(r))
		}
		result["items"] = items
	}
}

func connectionRowToItem(r M) M {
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
	return item
}

func csvSafeCell(value string) string {
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" && strings.ContainsRune("=+-@", rune(trimmed[0])) {
		return "'" + value
	}
	return value
}

func formatGeoLabelForCSV(geo *connectionGeo, raw string) string {
	addr := connectionIP(raw)
	if !addr.IsValid() {
		return ""
	}
	switch classifyIPAddress(addr) {
	case "loopback":
		return "本机回环"
	case "cgnat":
		return "CGNAT/内网"
	case "private":
		return "私有内网"
	case "reserved":
		return "保留地址"
	}
	if geo == nil {
		return ""
	}
	return geo.lookupLabel(addr.String())
}

func (v Views) WriteTrafficConnectionsCSV(w http.ResponseWriter, q url.Values, geo *connectionGeo) {
	qCopy := url.Values{}
	for k, vals := range q {
		qCopy[k] = append([]string(nil), vals...)
	}
	qCopy.Set("page", "1")
	qCopy.Del("page_size")
	qCopy.Set("summary_by", "none")
	qCopy.Del("trend_by")

	f := parseConnectionQuery(qCopy)
	retentionDays := Traffic{Path: v.Settings.TrafficDB}.readConnectionRetentionDays(v.Settings.connectionRetentionDays())
	if cutoff := connectionCutoff(retentionDays, time.Now()); f.start.Before(cutoff) {
		f.start = cutoff
		if f.start.After(f.end) {
			f.start = f.end
		}
	}

	nodeNames := map[string]string{}
	if exists(v.Settings.ControlDB) {
		transaction(v.Settings.ControlDB, false, func(d *DB) {
			for _, r := range d.Rows("SELECT id,name FROM nodes") {
				nodeNames[str(r["id"])] = str(r["name"])
			}
		})
	}

	var rows []M
	if exists(v.Settings.TrafficDB) {
		readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
			if f.sourceCountry != "" || f.destinationCountry != "" || f.sourceASN != "" || f.destinationASN != "" {
				all := d.Rows("SELECT *"+connectionRange+f.conditions+" ORDER BY "+f.orderBy, f.bounds(f.start, f.end)...)
				for _, r := range all {
					src := str(r["source_ip"])
					if src == "" {
						src = observedSourceIP(str(r["source"]))
					}
					dst := str(r["destination_ip"])
					if dst == "" {
						dst = str(r["destination"])
					}
					if f.sourceCountry != "" {
						c, _ := countryBucketForIP(geo, src)
						if c != f.sourceCountry {
							continue
						}
					}
					if f.destinationCountry != "" {
						c, _ := countryBucketForIP(geo, dst)
						if c != f.destinationCountry {
							continue
						}
					}
					if f.sourceASN != "" {
						a, _ := asnBucketForIP(geo, src)
						if a != f.sourceASN {
							continue
						}
					}
					if f.destinationASN != "" {
						a, _ := asnBucketForIP(geo, dst)
						if a != f.destinationASN {
							continue
						}
					}
					rows = append(rows, r)
					if len(rows) >= maxConnectionCSVRows {
						break
					}
				}
			} else {
				args := append(f.bounds(f.start, f.end), maxConnectionCSVRows)
				rows = d.Rows("SELECT *"+connectionRange+f.conditions+" ORDER BY "+f.orderBy+" LIMIT ?", args...)
			}
		})
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="sbctl-connections-%s.csv"`, time.Now().In(trafficZone).Format("20060102-150405")))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("\xef\xbb\xbf"))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"建立时间", "结束时间", "持续秒数", "节点", "节点 ID", "入站标签", "入站协议", "传输层",
		"来源 IP", "来源归属地", "来源运营商/ASN", "目标域名", "目标 IP", "目标归属地", "目标运营商/ASN", "目标端口", "端口服务",
		"出站标签", "出站类型", "路由规则", "上传字节", "下载字节", "合计字节",
	})
	geoLabelCache := map[string]string{}
	geoNetCache := map[string]string{}
	cachedGeo := func(raw string) string {
		if raw == "" {
			return ""
		}
		if v, ok := geoLabelCache[raw]; ok {
			return v
		}
		v := formatGeoLabelForCSV(geo, raw)
		geoLabelCache[raw] = v
		return v
	}
	cachedNet := func(raw string) string {
		if raw == "" || geo == nil {
			return ""
		}
		if v, ok := geoNetCache[raw]; ok {
			return v
		}
		v := geo.lookupNetworkLabel(raw)
		geoNetCache[raw] = v
		return v
	}
	for _, r := range rows {
		nid := str(r["node_id"])
		nname := nodeNames[nid]
		if nname == "" {
			nname = nid
		}
		srcIP := str(r["source_ip"])
		if srcIP == "" {
			srcIP = observedSourceIP(str(r["source"]))
		}
		dstIP := str(r["destination_ip"])
		port := integer(r["destination_port"])
		portStr := ""
		if port > 0 {
			portStr = strconv.FormatInt(port, 10)
		}
		up, down := integer(r["upload"]), integer(r["download"])
		total := new(big.Int).Add(big.NewInt(up), big.NewInt(down))
		dur := connectionDurationSeconds(str(r["started_at"]), str(r["closed_at"]))
		durStr := ""
		if dur > 0 {
			durStr = strconv.FormatInt(int64(dur), 10)
		}
		_ = cw.Write([]string{
			csvSafeCell(str(r["started_at"])),
			csvSafeCell(str(r["closed_at"])),
			durStr,
			csvSafeCell(nname),
			csvSafeCell(nid),
			csvSafeCell(str(r["inbound_tag"])),
			csvSafeCell(str(r["inbound_type"])),
			csvSafeCell(str(r["network"])),
			csvSafeCell(srcIP),
			csvSafeCell(cachedGeo(srcIP)),
			csvSafeCell(cachedNet(srcIP)),
			csvSafeCell(str(r["domain"])),
			csvSafeCell(dstIP),
			csvSafeCell(cachedGeo(dstIP)),
			csvSafeCell(cachedNet(dstIP)),
			portStr,
			portServiceName(port),
			csvSafeCell(str(r["outbound"])),
			csvSafeCell(str(r["outbound_type"])),
			csvSafeCell(str(r["rule"])),
			strconv.FormatInt(up, 10),
			strconv.FormatInt(down, 10),
			total.String(),
		})
	}
	cw.Flush()
}
