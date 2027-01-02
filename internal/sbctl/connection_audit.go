package sbctl

import (
	"context"
	"database/sql"
	"encoding/csv"
	"fmt"
	"math"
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
	auditLargeConnBytes      uint64 = 50 << 20 // 50 MiB
	auditUploadHeavyMinBytes uint64 = 1 << 20  // 1 MiB
	auditLongConnSeconds            = 600.0    // 10 minutes
	maxConnectionCSVRows            = 10000
	maxFlowStageDistinctKeys        = 50000
)

var alwaysExtraConnectionDims = []string{
	"domains", "destination_ips", "source_ips", "users",
	"outbound_types", "destination_ports",
	"networks", "protocols", "ip_versions",
	"source_countries", "destination_countries",
	"source_asns", "destination_asns",
}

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

func validDatePrefix(raw string) bool {
	if len(raw) < 10 || raw[4] != '-' || raw[7] != '-' {
		return false
	}
	for _, i := range []int{0, 1, 2, 3, 5, 6, 8, 9} {
		if raw[i] < '0' || raw[i] > '9' {
			return false
		}
	}
	return true
}

func parseClockSeconds(raw string) (int, bool) {
	if !validMinSecSuffix(raw) || raw[10] != 'T' {
		return 0, false
	}
	h1, h2 := raw[11], raw[12]
	if h1 < '0' || h1 > '2' || h2 < '0' || h2 > '9' {
		return 0, false
	}
	h := int(h1-'0')*10 + int(h2-'0')
	if h > 23 {
		return 0, false
	}
	m := int(raw[14]-'0')*10 + int(raw[15]-'0')
	s := int(raw[17]-'0')*10 + int(raw[18]-'0')
	return h*3600 + m*60 + s, true
}

func connectionDurationSeconds(startedAt, closedAt string) float64 {
	if len(startedAt) < 19 || len(closedAt) < 19 {
		return 0
	}
	if startedAt[:10] == closedAt[:10] && validDatePrefix(startedAt) {
		if sSec, ok1 := parseClockSeconds(startedAt); ok1 {
			if eSec, ok2 := parseClockSeconds(closedAt); ok2 {
				if eSec <= sSec {
					return 0
				}
				return float64(eSec - sSec)
			}
		}
	}
	s, err1 := time.Parse("2006-01-02T15:04:05", startedAt[:19])
	e, err2 := time.Parse("2006-01-02T15:04:05", closedAt[:19])
	if err1 != nil || err2 != nil || e.Before(s) {
		return 0
	}
	return e.Sub(s).Seconds()
}

type fastByteCounter struct {
	u64 uint64
	big *big.Int
}

func (c *fastByteCounter) addUint64(u uint64) {
	if u == 0 {
		return
	}
	if c.big != nil {
		c.big.Add(c.big, new(big.Int).SetUint64(u))
		return
	}
	if math.MaxUint64-c.u64 < u {
		c.big = new(big.Int).SetUint64(c.u64)
		c.big.Add(c.big, new(big.Int).SetUint64(u))
		c.u64 = 0
		return
	}
	c.u64 += u
}

func (c *fastByteCounter) addInt64(v int64) {
	if v > 0 {
		c.addUint64(uint64(v))
		return
	}
	if v < 0 {
		if c.big == nil {
			c.big = new(big.Int).SetUint64(c.u64)
			c.u64 = 0
		}
		c.big.Add(c.big, big.NewInt(v))
	}
}

func (c *fastByteCounter) addBig(b *big.Int) {
	if b == nil || b.Sign() == 0 {
		return
	}
	if c.big == nil {
		c.big = new(big.Int).SetUint64(c.u64)
		c.u64 = 0
	}
	c.big.Add(c.big, b)
}

func (c *fastByteCounter) addCounter(other fastByteCounter) {
	if other.big != nil {
		c.addBig(other.big)
		return
	}
	c.addUint64(other.u64)
}

func (c fastByteCounter) isZero() bool {
	if c.big != nil {
		return c.big.Sign() == 0
	}
	return c.u64 == 0
}

func (c fastByteCounter) cmp(other fastByteCounter) int {
	if c.big == nil && other.big == nil {
		if c.u64 < other.u64 {
			return -1
		}
		if c.u64 > other.u64 {
			return 1
		}
		return 0
	}
	return c.toBig().Cmp(other.toBig())
}

func (c fastByteCounter) toBig() *big.Int {
	if c.big != nil {
		return new(big.Int).Set(c.big)
	}
	return new(big.Int).SetUint64(c.u64)
}

func (c fastByteCounter) String() string {
	if c.big != nil {
		return c.big.String()
	}
	return strconv.FormatUint(c.u64, 10)
}

func sumNonNegativeBytes(up, down int64) (uint64, *big.Int) {
	var u, d uint64
	if up > 0 {
		u = uint64(up)
	}
	if down > 0 {
		d = uint64(down)
	}
	if math.MaxUint64-u >= d {
		return u + d, nil
	}
	b := new(big.Int).SetUint64(u)
	b.Add(b, new(big.Int).SetUint64(d))
	return 0, b
}

func sumRowBytes(up, down int64) (uint64, *big.Int) {
	if up >= 0 && down >= 0 {
		u, d := uint64(up), uint64(down)
		if math.MaxUint64-u >= d {
			return u + d, nil
		}
		b := new(big.Int).SetUint64(u)
		b.Add(b, new(big.Int).SetUint64(d))
		return 0, b
	}
	return 0, new(big.Int).Add(big.NewInt(up), big.NewInt(down))
}

func addRowBytesTo(dst *fastByteCounter, u uint64, b *big.Int) {
	if b != nil {
		dst.addBig(b)
	} else {
		dst.addUint64(u)
	}
}

func rowBytesAtLeast(u uint64, b *big.Int, threshold uint64) bool {
	if b == nil {
		return u >= threshold
	}
	return b.Cmp(new(big.Int).SetUint64(threshold)) >= 0
}

type auditInsightAccumulator struct {
	sourceIPs   map[string]struct{}
	domains     map[string]struct{}
	destIPs     map[string]struct{}
	users       map[string]struct{}
	tcpCount    int64
	tcpBytes    fastByteCounter
	udpCount    int64
	udpBytes    fastByteCounter
	ipv4Count   int64
	ipv4Bytes   fastByteCounter
	ipv6Count   int64
	ipv6Bytes   fastByteCounter
	upHeavyCnt  int64
	upHeavyByte fastByteCounter
	sensCnt     int64
	sensBytes   fastByteCounter
	blockCnt    int64
	blockBytes  fastByteCounter
	anomalyCnt  int64
	largeCnt    int64
	largeBytes  fastByteCounter
	longCnt     int64
	directCnt   int64
	relayCnt    int64
	relayNodes  map[string]relayNodeMeta
}

func newAuditInsightAccumulator() *auditInsightAccumulator {
	return newAuditInsightAccumulatorWithRelay(nil)
}

func newAuditInsightAccumulatorWithRelay(relayNodes map[string]relayNodeMeta) *auditInsightAccumulator {
	return &auditInsightAccumulator{
		sourceIPs:  map[string]struct{}{},
		domains:    map[string]struct{}{},
		destIPs:    map[string]struct{}{},
		users:      map[string]struct{}{},
		relayNodes: relayNodes,
	}
}

func (a *auditInsightAccumulator) observe(userID, inboundType, network, sourceIP, domain, destIP string, destPort int64, outboundType, outbound string, up, down int64, startedAt, closedAt string) {
	if userID != "" {
		a.users[userID] = struct{}{}
	}
	if strings.EqualFold(strings.TrimSpace(inboundType), "direct") {
		a.directCnt++
	}
	if sourceIP != "" {
		a.sourceIPs[sourceIP] = struct{}{}
		if len(a.relayNodes) > 0 {
			if _, ok := a.relayNodes[sourceIP]; ok {
				a.relayCnt++
			}
		}
	}
	if domain != "" {
		a.domains[domain] = struct{}{}
	}
	if destIP != "" {
		a.destIPs[destIP] = struct{}{}
	}
	rowU, rowBig := sumRowBytes(up, down)
	switch {
	case strings.EqualFold(network, "tcp"):
		a.tcpCount++
		addRowBytesTo(&a.tcpBytes, rowU, rowBig)
	case strings.EqualFold(network, "udp"):
		a.udpCount++
		addRowBytesTo(&a.udpBytes, rowU, rowBig)
	}
	if destIP != "" {
		if strings.IndexByte(destIP, ':') >= 0 {
			a.ipv6Count++
			addRowBytesTo(&a.ipv6Bytes, rowU, rowBig)
		} else {
			a.ipv4Count++
			addRowBytesTo(&a.ipv4Bytes, rowU, rowBig)
		}
	}
	isUpHeavy := up > down && rowBytesAtLeast(rowU, rowBig, auditUploadHeavyMinBytes)
	if isUpHeavy {
		a.upHeavyCnt++
		addRowBytesTo(&a.upHeavyByte, rowU, rowBig)
	}
	isSens := sensitivePorts[destPort]
	if isSens {
		a.sensCnt++
		addRowBytesTo(&a.sensBytes, rowU, rowBig)
	}
	isBlocked := isBlockedOutbound(outboundType, outbound)
	if isBlocked {
		a.blockCnt++
		addRowBytesTo(&a.blockBytes, rowU, rowBig)
	}
	if isUpHeavy || isSens || isBlocked {
		a.anomalyCnt++
	}
	if rowBytesAtLeast(rowU, rowBig, auditLargeConnBytes) {
		a.largeCnt++
		addRowBytesTo(&a.largeBytes, rowU, rowBig)
	}
	if connectionDurationSeconds(startedAt, closedAt) >= auditLongConnSeconds {
		a.longCnt++
	}
}

func (a *auditInsightAccumulator) observeCore(inboundType, network, destIP string, destPort int64, outboundType, outbound string, up, down int64, startedAt, closedAt string) {
	if strings.EqualFold(strings.TrimSpace(inboundType), "direct") {
		a.directCnt++
	}
	rowU, rowBig := sumRowBytes(up, down)
	switch {
	case strings.EqualFold(network, "tcp"):
		a.tcpCount++
		addRowBytesTo(&a.tcpBytes, rowU, rowBig)
	case strings.EqualFold(network, "udp"):
		a.udpCount++
		addRowBytesTo(&a.udpBytes, rowU, rowBig)
	}
	if destIP != "" {
		if strings.IndexByte(destIP, ':') >= 0 {
			a.ipv6Count++
			addRowBytesTo(&a.ipv6Bytes, rowU, rowBig)
		} else {
			a.ipv4Count++
			addRowBytesTo(&a.ipv4Bytes, rowU, rowBig)
		}
	}
	isUpHeavy := up > down && rowBytesAtLeast(rowU, rowBig, auditUploadHeavyMinBytes)
	if isUpHeavy {
		a.upHeavyCnt++
		addRowBytesTo(&a.upHeavyByte, rowU, rowBig)
	}
	isSens := sensitivePorts[destPort]
	if isSens {
		a.sensCnt++
		addRowBytesTo(&a.sensBytes, rowU, rowBig)
	}
	isBlocked := isBlockedOutbound(outboundType, outbound)
	if isBlocked {
		a.blockCnt++
		addRowBytesTo(&a.blockBytes, rowU, rowBig)
	}
	if isUpHeavy || isSens || isBlocked {
		a.anomalyCnt++
	}
	if rowBytesAtLeast(rowU, rowBig, auditLargeConnBytes) {
		a.largeCnt++
		addRowBytesTo(&a.largeBytes, rowU, rowBig)
	}
	if connectionDurationSeconds(startedAt, closedAt) >= auditLongConnSeconds {
		a.longCnt++
	}
}

func (a *auditInsightAccumulator) mergeCoreFrom(src *auditInsightAccumulator) {
	if src == nil {
		return
	}
	a.tcpCount += src.tcpCount
	a.tcpBytes.addCounter(src.tcpBytes)
	a.udpCount += src.udpCount
	a.udpBytes.addCounter(src.udpBytes)
	a.ipv4Count += src.ipv4Count
	a.ipv4Bytes.addCounter(src.ipv4Bytes)
	a.ipv6Count += src.ipv6Count
	a.ipv6Bytes.addCounter(src.ipv6Bytes)
	a.upHeavyCnt += src.upHeavyCnt
	a.upHeavyByte.addCounter(src.upHeavyByte)
	a.sensCnt += src.sensCnt
	a.sensBytes.addCounter(src.sensBytes)
	a.blockCnt += src.blockCnt
	a.blockBytes.addCounter(src.blockBytes)
	a.anomalyCnt += src.anomalyCnt
	a.largeCnt += src.largeCnt
	a.largeBytes.addCounter(src.largeBytes)
	a.longCnt += src.longCnt
	a.directCnt += src.directCnt
}

func (a *auditInsightAccumulator) resultWithDims(grouped map[string][]connectionGroup, relayNodes map[string]relayNodeMeta) M {
	out := a.result()
	if grouped != nil {
		if srcGroups, ok := grouped["source_ips"]; ok {
			out["unique_source_ips"] = len(srcGroups)
			var relayCnt int64
			if len(relayNodes) > 0 {
				for _, g := range srcGroups {
					if _, hit := relayNodes[g.name]; hit {
						relayCnt += g.count
					}
				}
			}
			out["relay_connections"] = relayCnt
		}
		if domGroups, ok := grouped["domains"]; ok {
			out["unique_domains"] = len(domGroups)
		}
		if dstGroups, ok := grouped["destination_ips"]; ok {
			out["unique_destination_ips"] = len(dstGroups)
		}
		if userGroups, ok := grouped["users"]; ok {
			out["unique_users"] = len(userGroups)
		}
	}
	return out
}

func (a *auditInsightAccumulator) result() M {
	return M{
		"unique_source_ips":          len(a.sourceIPs),
		"unique_domains":             len(a.domains),
		"unique_destination_ips":     len(a.destIPs),
		"unique_users":               len(a.users),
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
		"anomaly_connections":        a.anomalyCnt,
		"large_connections":          a.largeCnt,
		"large_bytes":                a.largeBytes.String(),
		"long_connections":           a.longCnt,
		"direct_connections":         a.directCnt,
		"relay_connections":          a.relayCnt,
	}
}

// lightweightAuditInsightsFromGroups builds hero KPI counters directly from already-aggregated
// single-pass grouped dimensions without running a second full scan of connections.
func lightweightAuditInsightsFromGroups(grouped map[string][]connectionGroup, relayNodes map[string]relayNodeMeta) M {
	var tcpCount, udpCount, ipv4Count, ipv6Count, sensCnt, blockCnt, directCnt, relayCnt int64
	var tcpBytes, udpBytes, ipv4Bytes, ipv6Bytes, sensBytes, blockBytes fastByteCounter
	for _, g := range grouped["networks"] {
		if strings.EqualFold(g.name, "tcp") {
			tcpCount += g.count
			tcpBytes.addBig(g.total)
		} else if strings.EqualFold(g.name, "udp") {
			udpCount += g.count
			udpBytes.addBig(g.total)
		}
	}
	for _, g := range grouped["ip_versions"] {
		if g.name == "ipv6" {
			ipv6Count += g.count
			ipv6Bytes.addBig(g.total)
		} else if g.name == "ipv4" {
			ipv4Count += g.count
			ipv4Bytes.addBig(g.total)
		}
	}
	for _, g := range grouped["destination_ports"] {
		if p, err := strconv.ParseInt(g.name, 10, 64); err == nil && sensitivePorts[p] {
			sensCnt += g.count
			sensBytes.addBig(g.total)
		}
	}
	for _, g := range grouped["outbound_types"] {
		if isBlockedOutbound(g.name, "") {
			blockCnt += g.count
			blockBytes.addBig(g.total)
		}
	}
	for _, g := range grouped["protocols"] {
		if strings.EqualFold(strings.TrimSpace(g.name), "direct") {
			directCnt += g.count
		}
	}
	if len(relayNodes) > 0 {
		for _, g := range grouped["source_ips"] {
			if _, ok := relayNodes[g.name]; ok {
				relayCnt += g.count
			}
		}
	}
	return M{
		"unique_source_ips":          len(grouped["source_ips"]),
		"unique_domains":             len(grouped["domains"]),
		"unique_destination_ips":     len(grouped["destination_ips"]),
		"unique_users":               len(grouped["users"]),
		"tcp_connections":            tcpCount,
		"tcp_bytes":                  tcpBytes.String(),
		"udp_connections":            udpCount,
		"udp_bytes":                  udpBytes.String(),
		"ipv4_connections":           ipv4Count,
		"ipv4_bytes":                 ipv4Bytes.String(),
		"ipv6_connections":           ipv6Count,
		"ipv6_bytes":                 ipv6Bytes.String(),
		"upload_heavy_connections":   int64(0),
		"upload_heavy_bytes":         "0",
		"sensitive_port_connections": sensCnt,
		"sensitive_port_bytes":       sensBytes.String(),
		"blocked_connections":        blockCnt,
		"blocked_bytes":              blockBytes.String(),
		"anomaly_connections":        blockCnt + sensCnt,
		"large_connections":          int64(0),
		"large_bytes":                "0",
		"long_connections":           int64(0),
		"direct_connections":         directCnt,
		"relay_connections":          relayCnt,
	}
}

type flowPairKey struct {
	source string
	target string
}

type flowEdgeAgg struct {
	bytes       fastByteCounter
	connections int64
}

type flowLinkAccumulator struct {
	sourceTotals   map[string]*flowEdgeAgg
	nodeTotals     map[string]*flowEdgeAgg
	outboundTotals map[string]*flowEdgeAgg
	targetTotals   map[string]*flowEdgeAgg
	sourceNode     map[flowPairKey]*flowEdgeAgg
	nodeOutbound   map[flowPairKey]*flowEdgeAgg
	outboundTarget map[flowPairKey]*flowEdgeAgg
}

func newFlowLinkAccumulator() *flowLinkAccumulator {
	return &flowLinkAccumulator{
		sourceTotals:   map[string]*flowEdgeAgg{},
		nodeTotals:     map[string]*flowEdgeAgg{},
		outboundTotals: map[string]*flowEdgeAgg{},
		targetTotals:   map[string]*flowEdgeAgg{},
		sourceNode:     map[flowPairKey]*flowEdgeAgg{},
		nodeOutbound:   map[flowPairKey]*flowEdgeAgg{},
		outboundTarget: map[flowPairKey]*flowEdgeAgg{},
	}
}

func addFlowNodeTotal(m map[string]*flowEdgeAgg, key string, rowU uint64, rowBig *big.Int) string {
	cur := m[key]
	if cur == nil {
		if len(m) >= maxFlowStageDistinctKeys {
			key = "__other__"
			cur = m[key]
		}
		if cur == nil {
			cur = &flowEdgeAgg{}
			m[key] = cur
		}
	}
	cur.connections++
	addRowBytesTo(&cur.bytes, rowU, rowBig)
	return key
}

func addFlowEdge(m map[flowPairKey]*flowEdgeAgg, src, dst string, rowU uint64, rowBig *big.Int) {
	k := flowPairKey{source: src, target: dst}
	cur := m[k]
	if cur == nil {
		if len(m) >= maxFlowStageDistinctKeys {
			k = flowPairKey{source: "__other__", target: "__other__"}
			cur = m[k]
		}
		if cur == nil {
			cur = &flowEdgeAgg{}
			m[k] = cur
		}
	}
	cur.connections++
	addRowBytesTo(&cur.bytes, rowU, rowBig)
}

func (f *flowLinkAccumulator) observe(sourceIP, nodeID, outbound, outboundType, domain, destIP string, up, down int64) {
	src := strings.TrimSpace(sourceIP)
	if src == "" {
		src = "__unknown__"
	}
	node := strings.TrimSpace(nodeID)
	if node == "" {
		node = "__unknown__"
	}
	out := strings.TrimSpace(outbound)
	if out == "" {
		out = strings.TrimSpace(outboundType)
	}
	if out == "" {
		out = "__unknown__"
	}
	tgt := strings.TrimSpace(domain)
	if tgt == "" {
		tgt = strings.TrimSpace(destIP)
	}
	if tgt == "" {
		tgt = "__unknown__"
	}
	rowU, rowBig := sumNonNegativeBytes(up, down)
	src = addFlowNodeTotal(f.sourceTotals, src, rowU, rowBig)
	node = addFlowNodeTotal(f.nodeTotals, node, rowU, rowBig)
	out = addFlowNodeTotal(f.outboundTotals, out, rowU, rowBig)
	tgt = addFlowNodeTotal(f.targetTotals, tgt, rowU, rowBig)
	addFlowEdge(f.sourceNode, src, node, rowU, rowBig)
	addFlowEdge(f.nodeOutbound, node, out, rowU, rowBig)
	addFlowEdge(f.outboundTarget, out, tgt, rowU, rowBig)
}

func topFlowKeys(totals map[string]*flowEdgeAgg, limit int) map[string]bool {
	type kv struct {
		key string
		agg *flowEdgeAgg
	}
	list := make([]kv, 0, len(totals))
	for k, v := range totals {
		if k == "__other__" {
			continue
		}
		list = append(list, kv{key: k, agg: v})
	}
	sort.Slice(list, func(i, j int) bool {
		if c := list[i].agg.bytes.cmp(list[j].agg.bytes); c != 0 {
			return c > 0
		}
		if list[i].agg.connections != list[j].agg.connections {
			return list[i].agg.connections > list[j].agg.connections
		}
		return list[i].key < list[j].key
	})
	keep := make(map[string]bool, min(limit, len(list)))
	for i := 0; i < len(list) && i < limit; i++ {
		keep[list[i].key] = true
	}
	return keep
}

func foldStageEdges(stage string, edges map[flowPairKey]*flowEdgeAgg, keepSrc, keepDst map[string]bool) []M {
	if len(edges) == 0 {
		return nil
	}
	folded := make(map[flowPairKey]*flowEdgeAgg, min(len(edges), 49))
	for k, agg := range edges {
		s := k.source
		if !keepSrc[s] {
			s = "__other__"
		}
		d := k.target
		if !keepDst[d] {
			d = "__other__"
		}
		fk := flowPairKey{source: s, target: d}
		cur := folded[fk]
		if cur == nil {
			cur = &flowEdgeAgg{}
			folded[fk] = cur
		}
		cur.connections += agg.connections
		cur.bytes.addCounter(agg.bytes)
	}
	type item struct {
		key flowPairKey
		agg *flowEdgeAgg
	}
	list := make([]item, 0, len(folded))
	for k, agg := range folded {
		if agg.connections == 0 && agg.bytes.isZero() {
			continue
		}
		list = append(list, item{key: k, agg: agg})
	}
	sort.Slice(list, func(i, j int) bool {
		if c := list[i].agg.bytes.cmp(list[j].agg.bytes); c != 0 {
			return c > 0
		}
		if list[i].agg.connections != list[j].agg.connections {
			return list[i].agg.connections > list[j].agg.connections
		}
		if list[i].key.source != list[j].key.source {
			return list[i].key.source < list[j].key.source
		}
		return list[i].key.target < list[j].key.target
	})
	out := make([]M, 0, len(list))
	for _, entry := range list {
		out = append(out, M{
			"stage":       stage,
			"source":      entry.key.source,
			"target":      entry.key.target,
			"bytes":       entry.agg.bytes.String(),
			"connections": entry.agg.connections,
		})
	}
	return out
}

func mergeFlowTotals(dst, src map[string]*flowEdgeAgg) {
	for k, agg := range src {
		targetKey := k
		cur := dst[targetKey]
		if cur == nil {
			if len(dst) >= maxFlowStageDistinctKeys {
				targetKey = "__other__"
				cur = dst[targetKey]
			}
			if cur == nil {
				cur = &flowEdgeAgg{}
				dst[targetKey] = cur
			}
		}
		cur.connections += agg.connections
		cur.bytes.addCounter(agg.bytes)
	}
}

func mergeFlowEdges(dst, src map[flowPairKey]*flowEdgeAgg) {
	for k, agg := range src {
		cur := dst[k]
		if cur == nil {
			cur = &flowEdgeAgg{}
			dst[k] = cur
		}
		cur.connections += agg.connections
		cur.bytes.addCounter(agg.bytes)
	}
}

func (f *flowLinkAccumulator) mergeFrom(src *flowLinkAccumulator) {
	if src == nil {
		return
	}
	mergeFlowTotals(f.sourceTotals, src.sourceTotals)
	mergeFlowTotals(f.nodeTotals, src.nodeTotals)
	mergeFlowTotals(f.outboundTotals, src.outboundTotals)
	mergeFlowTotals(f.targetTotals, src.targetTotals)
	mergeFlowEdges(f.sourceNode, src.sourceNode)
	mergeFlowEdges(f.nodeOutbound, src.nodeOutbound)
	mergeFlowEdges(f.outboundTarget, src.outboundTarget)
}

func (f *flowLinkAccumulator) approxBytes() int {
	size := 512
	for k := range f.sourceTotals {
		size += len(k) + 80
	}
	for k := range f.nodeTotals {
		size += len(k) + 80
	}
	for k := range f.outboundTotals {
		size += len(k) + 80
	}
	for k := range f.targetTotals {
		size += len(k) + 80
	}
	for k := range f.sourceNode {
		size += len(k.source) + len(k.target) + 96
	}
	for k := range f.nodeOutbound {
		size += len(k.source) + len(k.target) + 96
	}
	for k := range f.outboundTarget {
		size += len(k.source) + len(k.target) + 96
	}
	return size
}

func (f *flowLinkAccumulator) result() []M {
	if len(f.sourceNode) == 0 {
		return []M{}
	}
	keepSrc := topFlowKeys(f.sourceTotals, 6)
	keepNode := topFlowKeys(f.nodeTotals, 6)
	keepOut := topFlowKeys(f.outboundTotals, 6)
	keepTgt := topFlowKeys(f.targetTotals, 6)
	out := make([]M, 0, 48)
	out = append(out, foldStageEdges("source_node", f.sourceNode, keepSrc, keepNode)...)
	out = append(out, foldStageEdges("node_outbound", f.nodeOutbound, keepNode, keepOut)...)
	out = append(out, foldStageEdges("outbound_target", f.outboundTarget, keepOut, keepTgt)...)
	return out
}

type heatmapCellKey struct {
	day  string
	hour int
}

type nodeHourKey struct {
	nodeID  string
	hourISO string
}

type temporalHourEntry struct {
	day          string
	hour         int
	hourISO      string
	hourStartUTC time.Time
}

type temporalMatrixAccumulator struct {
	heatmap       map[heatmapCellKey]*flowEdgeAgg
	nodeHours     map[nodeHourKey]*flowEdgeAgg
	nodeSum       map[string]*flowEdgeAgg
	cutoffHourUTC time.Time
	cutoffSecHour int
	hourCache     map[string]temporalHourEntry
	lastPrefix    string
	lastEntry     temporalHourEntry
}

func newTemporalMatrixAccumulator(end time.Time) *temporalMatrixAccumulator {
	if end.IsZero() {
		end = time.Now().UTC()
	}
	cutoff := end.UTC().Add(-24 * time.Hour).Truncate(time.Second)
	return &temporalMatrixAccumulator{
		heatmap:       map[heatmapCellKey]*flowEdgeAgg{},
		nodeHours:     map[nodeHourKey]*flowEdgeAgg{},
		nodeSum:       map[string]*flowEdgeAgg{},
		cutoffHourUTC: cutoff.Truncate(time.Hour),
		cutoffSecHour: cutoff.Minute()*60 + cutoff.Second(),
		hourCache:     make(map[string]temporalHourEntry, 48),
	}
}

func (m *temporalMatrixAccumulator) resolveHour(startedAt string) (temporalHourEntry, bool) {
	if !validMinSecSuffix(startedAt) {
		return temporalHourEntry{}, false
	}
	prefix := startedAt[:13]
	if prefix == m.lastPrefix && m.lastPrefix != "" {
		return m.lastEntry, true
	}
	if entry, ok := m.hourCache[prefix]; ok {
		m.lastPrefix, m.lastEntry = prefix, entry
		return entry, true
	}
	ts, err := time.Parse("2006-01-02T15:04:05", startedAt[:19])
	if err != nil {
		return temporalHourEntry{}, false
	}
	tsHourUTC := ts.UTC().Truncate(time.Hour)
	loc := tsHourUTC.In(trafficZone)
	entry := temporalHourEntry{
		day:          loc.Format("2006-01-02"),
		hour:         loc.Hour(),
		hourISO:      loc.Format("2006-01-02T15") + ":00:00+08:00",
		hourStartUTC: tsHourUTC,
	}
	m.hourCache[prefix] = entry
	m.lastPrefix, m.lastEntry = prefix, entry
	return entry, true
}

func (m *temporalMatrixAccumulator) observe(nodeID, startedAt string, up, down int64) {
	entry, ok := m.resolveHour(startedAt)
	if !ok {
		return
	}
	rowU, rowBig := sumNonNegativeBytes(up, down)

	hk := heatmapCellKey{day: entry.day, hour: entry.hour}
	hc := m.heatmap[hk]
	if hc == nil {
		hc = &flowEdgeAgg{}
		m.heatmap[hk] = hc
	}
	hc.connections++
	addRowBytesTo(&hc.bytes, rowU, rowBig)

	if nodeID != "" {
		in24h := entry.hourStartUTC.After(m.cutoffHourUTC)
		if !in24h && entry.hourStartUTC.Equal(m.cutoffHourUTC) {
			sec := int(startedAt[14]-'0')*600 + int(startedAt[15]-'0')*60 + int(startedAt[17]-'0')*10 + int(startedAt[18]-'0')
			in24h = sec >= m.cutoffSecHour
		}
		if in24h {
			nk := nodeHourKey{nodeID: nodeID, hourISO: entry.hourISO}
			nc := m.nodeHours[nk]
			if nc == nil {
				nc = &flowEdgeAgg{}
				m.nodeHours[nk] = nc
			}
			nc.connections++
			addRowBytesTo(&nc.bytes, rowU, rowBig)
			addFlowNodeTotal(m.nodeSum, nodeID, rowU, rowBig)
		}
	}
}

func (m *temporalMatrixAccumulator) heatmapResult() []M {
	if len(m.heatmap) == 0 {
		return []M{}
	}
	// Keep at most the latest 14 distinct calendar days (up to 336 cells) for crisp matrix density.
	daysSet := map[string]bool{}
	for k := range m.heatmap {
		daysSet[k.day] = true
	}
	days := make([]string, 0, len(daysSet))
	for d := range daysSet {
		days = append(days, d)
	}
	sort.Strings(days)
	if len(days) > 14 {
		days = days[len(days)-14:]
	}
	keepDays := make(map[string]bool, len(days))
	for _, d := range days {
		keepDays[d] = true
	}

	type cell struct {
		key heatmapCellKey
		agg *flowEdgeAgg
	}
	list := make([]cell, 0, len(m.heatmap))
	for k, agg := range m.heatmap {
		if !keepDays[k.day] {
			continue
		}
		list = append(list, cell{key: k, agg: agg})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].key.day != list[j].key.day {
			return list[i].key.day < list[j].key.day
		}
		return list[i].key.hour < list[j].key.hour
	})
	out := make([]M, 0, len(list))
	for _, c := range list {
		out = append(out, M{
			"day":         c.key.day,
			"hour":        c.key.hour,
			"bytes":       c.agg.bytes.String(),
			"connections": c.agg.connections,
		})
	}
	return out
}

func (m *temporalMatrixAccumulator) nodeHourlyResult() []M {
	if len(m.nodeHours) == 0 {
		return []M{}
	}
	keepNodes := topFlowKeys(m.nodeSum, 30)
	type cell struct {
		key nodeHourKey
		agg *flowEdgeAgg
	}
	list := make([]cell, 0, len(m.nodeHours))
	for k, agg := range m.nodeHours {
		if !keepNodes[k.nodeID] {
			continue
		}
		list = append(list, cell{key: k, agg: agg})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].key.nodeID != list[j].key.nodeID {
			return list[i].key.nodeID < list[j].key.nodeID
		}
		return list[i].key.hourISO < list[j].key.hourISO
	})
	out := make([]M, 0, len(list))
	for _, c := range list {
		out = append(out, M{
			"node_id":     c.key.nodeID,
			"hour_iso":    c.key.hourISO,
			"bytes":       c.agg.bytes.String(),
			"connections": c.agg.connections,
		})
	}
	return out
}

func (m *temporalMatrixAccumulator) observeHeatmapOnly(startedAt string, up, down int64) {
	entry, ok := m.resolveHour(startedAt)
	if !ok {
		return
	}
	rowU, rowBig := sumNonNegativeBytes(up, down)
	hk := heatmapCellKey{day: entry.day, hour: entry.hour}
	hc := m.heatmap[hk]
	if hc == nil {
		hc = &flowEdgeAgg{}
		m.heatmap[hk] = hc
	}
	hc.connections++
	addRowBytesTo(&hc.bytes, rowU, rowBig)
}

func (m *temporalMatrixAccumulator) observeNodeHourlyOnly(nodeID, startedAt string, up, down int64) {
	if nodeID == "" {
		return
	}
	entry, ok := m.resolveHour(startedAt)
	if !ok {
		return
	}
	in24h := entry.hourStartUTC.After(m.cutoffHourUTC)
	if !in24h && entry.hourStartUTC.Equal(m.cutoffHourUTC) {
		sec := int(startedAt[14]-'0')*600 + int(startedAt[15]-'0')*60 + int(startedAt[17]-'0')*10 + int(startedAt[18]-'0')
		in24h = sec >= m.cutoffSecHour
	}
	if !in24h {
		return
	}
	rowU, rowBig := sumNonNegativeBytes(up, down)
	nk := nodeHourKey{nodeID: nodeID, hourISO: entry.hourISO}
	nc := m.nodeHours[nk]
	if nc == nil {
		nc = &flowEdgeAgg{}
		m.nodeHours[nk] = nc
	}
	nc.connections++
	addRowBytesTo(&nc.bytes, rowU, rowBig)
	addFlowNodeTotal(m.nodeSum, nodeID, rowU, rowBig)
}

func (m *temporalMatrixAccumulator) mergeFrom(src *temporalMatrixAccumulator) {
	if src == nil {
		return
	}
	for k, agg := range src.heatmap {
		cur := m.heatmap[k]
		if cur == nil {
			cur = &flowEdgeAgg{}
			m.heatmap[k] = cur
		}
		cur.connections += agg.connections
		cur.bytes.addCounter(agg.bytes)
	}
	for k, agg := range src.nodeHours {
		cur := m.nodeHours[k]
		if cur == nil {
			cur = &flowEdgeAgg{}
			m.nodeHours[k] = cur
		}
		cur.connections += agg.connections
		cur.bytes.addCounter(agg.bytes)
	}
	mergeFlowTotals(m.nodeSum, src.nodeSum)
}

func (m *temporalMatrixAccumulator) heatmapApproxBytes() int {
	return 256 + len(m.heatmap)*96
}

type connectionAuditBundle struct {
	audit  *auditInsightAccumulator
	flows  *flowLinkAccumulator
	matrix *temporalMatrixAccumulator
}

func newConnectionAuditBundle(end time.Time) *connectionAuditBundle {
	return &connectionAuditBundle{
		audit:  newAuditInsightAccumulator(),
		flows:  newFlowLinkAccumulator(),
		matrix: newTemporalMatrixAccumulator(end),
	}
}

func (b *connectionAuditBundle) mergeFrom(src *connectionAuditBundle) {
	if src == nil {
		return
	}
	b.audit.mergeCoreFrom(src.audit)
	b.flows.mergeFrom(src.flows)
	b.matrix.mergeFrom(src.matrix)
}

func (b *connectionAuditBundle) approxBytes() int {
	if b == nil {
		return 0
	}
	return 512 + b.flows.approxBytes() + b.matrix.heatmapApproxBytes()
}

func (b *connectionAuditBundle) sealedCopyWithoutNodeHours() *connectionAuditBundle {
	if b == nil {
		return nil
	}
	cp := newConnectionAuditBundle(time.Time{})
	cp.audit.mergeCoreFrom(b.audit)
	cp.flows.mergeFrom(b.flows)
	for k, agg := range b.matrix.heatmap {
		c := &flowEdgeAgg{connections: agg.connections}
		c.bytes.addCounter(agg.bytes)
		cp.matrix.heatmap[k] = c
	}
	return cp
}

func scanNodeHourlyWindow(d *DB, f connectionQuery, start, end time.Time, target *temporalMatrixAccumulator) {
	if !start.Before(end) || target == nil {
		return
	}
	rows, err := d.Conn().QueryContext(context.Background(),
		"SELECT node_id,started_at,upload,download"+connectionRange+f.conditions,
		f.bounds(start, end)...)
	check(err)
	defer rows.Close()
	var nodeID, startedAt string
	var up, down int64
	for rows.Next() {
		check(rows.Scan(&nodeID, &startedAt, &up, &down))
		target.observeNodeHourlyOnly(nodeID, startedAt, up, down)
	}
	check(rows.Err())
}

func computeConnectionAuditInsightsAndFlows(d *DB, f connectionQuery, relayNodes map[string]relayNodeMeta) (M, []M, []M, []M) {
	acc := newAuditInsightAccumulatorWithRelay(relayNodes)
	flows := newFlowLinkAccumulator()
	matrix := newTemporalMatrixAccumulator(f.end)
	if !f.start.Before(f.end) {
		return acc.result(), flows.result(), matrix.heatmapResult(), matrix.nodeHourlyResult()
	}
	rows, err := d.Conn().QueryContext(context.Background(),
		"SELECT node_id,user_id,inbound_type,network,source_ip,domain,destination_ip,destination_port,outbound_type,outbound,upload,download,started_at,closed_at"+connectionRange+f.conditions,
		f.bounds(f.start, f.end)...)
	check(err)
	defer rows.Close()
	for rows.Next() {
		var nodeID, userID, inboundType, network, sourceIP, domain, destIP, outboundType, outbound, startedAt, closedAt string
		var destPort, up, down int64
		check(rows.Scan(&nodeID, &userID, &inboundType, &network, &sourceIP, &domain, &destIP, &destPort, &outboundType, &outbound, &up, &down, &startedAt, &closedAt))
		acc.observe(userID, inboundType, network, sourceIP, domain, destIP, destPort, outboundType, outbound, up, down, startedAt, closedAt)
		flows.observe(sourceIP, nodeID, outbound, outboundType, domain, destIP, up, down)
		matrix.observe(nodeID, startedAt, up, down)
	}
	check(rows.Err())
	return acc.result(), flows.result(), matrix.heatmapResult(), matrix.nodeHourlyResult()
}

func countryBucketForIP(geo *connectionGeo, raw string) (code, label string) {
	return countryBucketForIPWithCache(geo, nil, raw)
}

func countryBucketForIPWithCache(geo *connectionGeo, cache *geoLookupCache, raw string) (code, label string) {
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
	var loc ipLocation
	if cache != nil {
		loc = cache.LookupAddr(addr)
	} else {
		loc = geo.LookupAddr(addr)
	}
	if loc.CountryCode == "" {
		return "", ""
	}
	lbl := loc.Country
	if lbl == "" {
		lbl = loc.CountryCode
	}
	return loc.CountryCode, lbl
}

func topConnectionGroups(groups []connectionGroup, rank string, limit int) []connectionGroup {
	if len(groups) == 0 || limit <= 0 {
		return nil
	}
	if limit <= 32 && len(groups) > limit*4 {
		top := make([]connectionGroup, 0, limit)
		for _, g := range groups {
			if len(top) == limit && !g.better(top[limit-1], rank) {
				continue
			}
			i := len(top)
			for i > 0 && g.better(top[i-1], rank) {
				i--
			}
			top = slices.Insert(top, i, g)
			if len(top) > limit {
				top = top[:limit]
			}
		}
		return top
	}
	sorted := append([]connectionGroup(nil), groups...)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].better(sorted[j], rank)
	})
	if len(sorted) > limit {
		sorted = sorted[:limit]
	}
	return sorted
}

func foldIPGroupsByCountry(geo *connectionGeo, ipGroups []connectionGroup, rank string, limit int) ([]M, int) {
	return foldIPGroupsByCountryWithCache(geo, nil, ipGroups, rank, limit)
}

func foldIPGroupsByCountryWithCache(geo *connectionGeo, cache *geoLookupCache, ipGroups []connectionGroup, rank string, limit int) ([]M, int) {
	if len(ipGroups) == 0 {
		return []M{}, 0
	}
	type countryAgg struct {
		group connectionGroup
		label string
	}
	byCode := map[string]*countryAgg{}
	for _, g := range ipGroups {
		code, label := countryBucketForIPWithCache(geo, cache, g.name)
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
	total := len(list)
	if limit <= 0 {
		limit = defaultConnectionRankLimit
	}
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]M, 0, len(list))
	for _, agg := range list {
		item := agg.group.item()
		if agg.label != "" {
			item["label"] = agg.label
		}
		out = append(out, item)
	}
	return out, total
}

func asnBucketForIP(geo *connectionGeo, raw string) (code, label string) {
	return asnBucketForIPWithCache(geo, nil, raw)
}

func asnBucketForIPWithCache(geo *connectionGeo, cache *geoLookupCache, raw string) (code, label string) {
	if geo == nil {
		return "", ""
	}
	addr := connectionIP(raw)
	if !publicGeoIP(addr) {
		return "", ""
	}
	var loc ipLocation
	if cache != nil {
		loc = cache.LookupAddr(addr)
	} else {
		loc = geo.LookupAddr(addr)
	}
	if loc.ASN == 0 {
		return "", ""
	}
	code = fmt.Sprintf("AS%d", loc.ASN)
	if loc.ASOrg != "" {
		return code, code + " " + loc.ASOrg
	}
	if loc.ISP != "" {
		return code, code + " " + loc.ISP
	}
	return code, code
}

func foldIPGroupsByASN(geo *connectionGeo, ipGroups []connectionGroup, rank string, limit int) ([]M, int) {
	return foldIPGroupsByASNWithCache(geo, nil, ipGroups, rank, limit)
}

func foldIPGroupsByASNWithCache(geo *connectionGeo, cache *geoLookupCache, ipGroups []connectionGroup, rank string, limit int) ([]M, int) {
	if len(ipGroups) == 0 || geo == nil {
		return []M{}, 0
	}
	type asnAgg struct {
		group connectionGroup
		label string
	}
	byCode := map[string]*asnAgg{}
	for _, g := range ipGroups {
		code, label := asnBucketForIPWithCache(geo, cache, g.name)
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
	total := len(list)
	if limit <= 0 {
		limit = defaultConnectionRankLimit
	}
	if len(list) > limit {
		list = list[:limit]
	}
	out := make([]M, 0, len(list))
	for _, agg := range list {
		item := agg.group.item()
		if agg.label != "" {
			item["label"] = agg.label
		}
		out = append(out, item)
	}
	return out, total
}

var cnProvinceCanonical = map[string]string{
	"北京": "北京市", "北京市": "北京市", "beijing": "北京市",
	"天津": "天津市", "天津市": "天津市", "tianjin": "天津市",
	"上海": "上海市", "上海市": "上海市", "shanghai": "上海市",
	"重庆": "重庆市", "重庆市": "重庆市", "chongqing": "重庆市",
	"河北": "河北省", "河北省": "河北省", "hebei": "河北省",
	"山西": "山西省", "山西省": "山西省", "shanxi": "山西省",
	"辽宁": "辽宁省", "辽宁省": "辽宁省", "liaoning": "辽宁省",
	"吉林": "吉林省", "吉林省": "吉林省", "jilin": "吉林省",
	"黑龙江": "黑龙江省", "黑龙江省": "黑龙江省", "heilongjiang": "黑龙江省",
	"江苏": "江苏省", "江苏省": "江苏省", "jiangsu": "江苏省",
	"浙江": "浙江省", "浙江省": "浙江省", "zhejiang": "浙江省",
	"安徽": "安徽省", "安徽省": "安徽省", "anhui": "安徽省",
	"福建": "福建省", "福建省": "福建省", "fujian": "福建省",
	"江西": "江西省", "江西省": "江西省", "jiangxi": "江西省",
	"山东": "山东省", "山东省": "山东省", "shandong": "山东省",
	"河南": "河南省", "河南省": "河南省", "henan": "河南省",
	"湖北": "湖北省", "湖北省": "湖北省", "hubei": "湖北省",
	"湖南": "湖南省", "湖南省": "湖南省", "hunan": "湖南省",
	"广东": "广东省", "广东省": "广东省", "guangdong": "广东省",
	"海南": "海南省", "海南省": "海南省", "hainan": "海南省",
	"四川": "四川省", "四川省": "四川省", "sichuan": "四川省",
	"贵州": "贵州省", "贵州省": "贵州省", "guizhou": "贵州省",
	"云南": "云南省", "云南省": "云南省", "yunnan": "云南省",
	"陕西": "陕西省", "陕西省": "陕西省", "shaanxi": "陕西省",
	"甘肃": "甘肃省", "甘肃省": "甘肃省", "gansu": "甘肃省",
	"青海": "青海省", "青海省": "青海省", "qinghai": "青海省",
	"内蒙古": "内蒙古自治区", "内蒙古自治区": "内蒙古自治区", "inner mongolia": "内蒙古自治区",
	"广西": "广西壮族自治区", "广西壮族自治区": "广西壮族自治区", "guangxi": "广西壮族自治区",
	"西藏": "西藏自治区", "西藏自治区": "西藏自治区", "tibet": "西藏自治区", "xizang": "西藏自治区",
	"宁夏": "宁夏回族自治区", "宁夏回族自治区": "宁夏回族自治区", "ningxia": "宁夏回族自治区",
	"新疆": "新疆维吾尔自治区", "新疆维吾尔自治区": "新疆维吾尔自治区", "xinjiang": "新疆维吾尔自治区",
}

func canonicalCNProvince(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if canon, ok := cnProvinceCanonical[s]; ok {
		return canon
	}
	if canon, ok := cnProvinceCanonical[strings.ToLower(s)]; ok {
		return canon
	}
	return s
}

func isCNMunicipality(prov string) bool {
	switch prov {
	case "北京市", "天津市", "上海市", "重庆市":
		return true
	}
	return false
}

func canonicalCityBucketKey(countryCode, name string) (key, display string) {
	s := strings.TrimSpace(name)
	if s == "" {
		return "", ""
	}
	if countryCode == "CN" {
		base, lvl := adminDivisionType(s)
		if lvl == 2 || lvl == 0 {
			// Group "深圳" and "深圳市" into the same bucket while preserving suffixed display when seen.
			return strings.ToLower(base), s
		}
	}
	return strings.ToLower(s), s
}

func foldSourceIPsByRegion(geo *connectionGeo, ipGroups []connectionGroup) []M {
	return foldSourceIPsByRegionWithCache(geo, nil, ipGroups)
}

func foldSourceIPsByRegionWithCache(geo *connectionGeo, cache *geoLookupCache, ipGroups []connectionGroup) []M {
	if len(ipGroups) == 0 {
		return []M{}
	}
	type ipEntry struct {
		ip       string
		family   string
		location string
		network  string
		count    int64
		up       *big.Int
		down     *big.Int
		total    *big.Int
	}
	type cityAgg struct {
		key      string
		label    string
		city     string
		district string
		ips      []ipEntry
		count    int64
		up       *big.Int
		down     *big.Int
		total    *big.Int
	}
	type regionAgg struct {
		key         string
		countryCode string
		country     string
		subdivision string
		label       string
		uniqueIPs   int
		ipv4IPs     int
		ipv6IPs     int
		count       int64
		up          *big.Int
		down        *big.Int
		total       *big.Int
		cities      map[string]*cityAgg
		ips         []ipEntry
	}

	byRegion := map[string]*regionAgg{}
	for _, g := range ipGroups {
		addr := connectionIP(g.name)
		if !addr.IsValid() {
			continue
		}
		addr = addr.Unmap()
		ipStr := addr.String()
		family := "ipv4"
		if addr.Is6() {
			family = "ipv6"
		}

		var key, countryCode, country, subdivision, label string
		var cityKey, cityLabel, cityName, districtName string
		var fullLoc, netLbl string

		cls := classifyIPAddress(addr)
		if cls != "public" {
			key = "PRIVATE"
			countryCode = "PRIVATE"
			country = "内网 / 保留地址"
			label = country
			switch cls {
			case "cgnat":
				fullLoc = "CGNAT / 内网"
			case "loopback":
				fullLoc = "本机回环"
			case "private":
				fullLoc = "私有内网"
			default:
				fullLoc = "保留地址"
			}
		} else {
			var loc ipLocation
			if cache != nil {
				loc = cache.LookupAddr(addr)
			} else if geo != nil {
				loc = geo.LookupAddr(addr)
			}
			if loc.CountryCode == "" {
				key = "UNKNOWN"
				countryCode = "UNKNOWN"
				country = "未识别地区"
				label = country
			} else if loc.CountryCode == "CN" {
				countryCode = "CN"
				country = "中国"
				prov := canonicalCNProvince(loc.Subdivision)
				if prov != "" {
					key = "CN:" + prov
					subdivision = prov
					label = "中国 · " + prov
				} else {
					key = "CN:UNKNOWN"
					label = "中国 · 未知省份"
				}
				if isCNMunicipality(prov) {
					if loc.District != "" {
						cityKey, cityLabel = canonicalCityBucketKey("CN", loc.District)
						districtName = loc.District
					}
				} else if loc.City != "" && !sameAdminDivision(loc.City, prov) {
					cityKey, cityLabel = canonicalCityBucketKey("CN", loc.City)
					cityName = loc.City
				} else if loc.District != "" && !sameAdminDivision(loc.District, prov) {
					cityKey, cityLabel = canonicalCityBucketKey("CN", loc.District)
					districtName = loc.District
				}
				fullLoc = loc.Label()
				netLbl = loc.NetworkLabel()
			} else {
				countryCode = loc.CountryCode
				country = loc.Country
				if country == "" {
					country = countryCode
				}
				key = countryCode
				label = country
				if loc.City != "" && !sameAdminDivision(loc.City, country) {
					cityKey, cityLabel = canonicalCityBucketKey(countryCode, loc.City)
					cityName = loc.City
				} else if loc.Subdivision != "" && !sameAdminDivision(loc.Subdivision, country) {
					cityKey, cityLabel = canonicalCityBucketKey(countryCode, loc.Subdivision)
					cityName = loc.Subdivision
				}
				fullLoc = loc.Label()
				netLbl = loc.NetworkLabel()
			}
		}

		reg := byRegion[key]
		if reg == nil {
			reg = &regionAgg{
				key:         key,
				countryCode: countryCode,
				country:     country,
				subdivision: subdivision,
				label:       label,
				up:          new(big.Int),
				down:        new(big.Int),
				total:       new(big.Int),
				cities:      map[string]*cityAgg{},
			}
			byRegion[key] = reg
		}
		reg.uniqueIPs++
		if family == "ipv6" {
			reg.ipv6IPs++
		} else {
			reg.ipv4IPs++
		}
		reg.count += g.count
		reg.up.Add(reg.up, g.up)
		reg.down.Add(reg.down, g.down)
		reg.total.Add(reg.total, g.total)

		entry := ipEntry{
			ip:       ipStr,
			family:   family,
			location: fullLoc,
			network:  netLbl,
			count:    g.count,
			up:       new(big.Int).Set(g.up),
			down:     new(big.Int).Set(g.down),
			total:    new(big.Int).Set(g.total),
		}
		reg.ips = append(reg.ips, entry)

		if cityKey != "" {
			ca := reg.cities[cityKey]
			if ca == nil {
				ca = &cityAgg{
					key:      cityKey,
					label:    cityLabel,
					city:     cityName,
					district: districtName,
					up:       new(big.Int),
					down:     new(big.Int),
					total:    new(big.Int),
				}
				reg.cities[cityKey] = ca
			} else {
				// Prefer the canonical suffixed Chinese city name (e.g. "深圳市" over "深圳").
				if len(cityLabel) > len(ca.label) && countryCode == "CN" {
					ca.label = cityLabel
					if cityName != "" {
						ca.city = cityName
					}
					if districtName != "" {
						ca.district = districtName
					}
				}
			}
			ca.count += g.count
			ca.up.Add(ca.up, g.up)
			ca.down.Add(ca.down, g.down)
			ca.total.Add(ca.total, g.total)
			ca.ips = append(ca.ips, entry)
		}
	}

	sortIPs := func(list []ipEntry) {
		sort.Slice(list, func(i, j int) bool {
			if c := list[i].total.Cmp(list[j].total); c != 0 {
				return c > 0
			}
			if list[i].count != list[j].count {
				return list[i].count > list[j].count
			}
			return list[i].ip < list[j].ip
		})
	}

	regions := make([]*regionAgg, 0, len(byRegion))
	for _, r := range byRegion {
		regions = append(regions, r)
	}
	sort.Slice(regions, func(i, j int) bool {
		if regions[i].uniqueIPs != regions[j].uniqueIPs {
			return regions[i].uniqueIPs > regions[j].uniqueIPs
		}
		if c := regions[i].total.Cmp(regions[j].total); c != 0 {
			return c > 0
		}
		if regions[i].count != regions[j].count {
			return regions[i].count > regions[j].count
		}
		return regions[i].key < regions[j].key
	})
	if len(regions) > 100 {
		regions = regions[:100]
	}

	out := make([]M, 0, len(regions))
	for _, reg := range regions {
		cityList := make([]*cityAgg, 0, len(reg.cities))
		for _, ca := range reg.cities {
			cityList = append(cityList, ca)
		}
		sort.Slice(cityList, func(i, j int) bool {
			if len(cityList[i].ips) != len(cityList[j].ips) {
				return len(cityList[i].ips) > len(cityList[j].ips)
			}
			if c := cityList[i].total.Cmp(cityList[j].total); c != 0 {
				return c > 0
			}
			if cityList[i].count != cityList[j].count {
				return cityList[i].count > cityList[j].count
			}
			return cityList[i].label < cityList[j].label
		})
		if len(cityList) > 24 {
			cityList = cityList[:24]
		}
		citiesOut := make([]M, 0, len(cityList))
		for _, ca := range cityList {
			sortIPs(ca.ips)
			sampleCount := min(5, len(ca.ips))
			samples := make([]string, 0, sampleCount)
			for i := 0; i < sampleCount; i++ {
				samples = append(samples, ca.ips[i].ip)
			}
			cObj := M{
				"label":          ca.label,
				"unique_ips":     len(ca.ips),
				"connections":    ca.count,
				"upload_bytes":   ca.up.String(),
				"download_bytes": ca.down.String(),
				"sample_ips":     samples,
			}
			if ca.city != "" {
				cObj["city"] = ca.city
			}
			if ca.district != "" {
				cObj["district"] = ca.district
			}
			citiesOut = append(citiesOut, cObj)
		}

		sortIPs(reg.ips)
		topCount := min(12, len(reg.ips))
		topIPsOut := make([]M, 0, topCount)
		for i := 0; i < topCount; i++ {
			e := reg.ips[i]
			ipObj := M{
				"ip":             e.ip,
				"family":         e.family,
				"connections":    e.count,
				"upload_bytes":   e.up.String(),
				"download_bytes": e.down.String(),
			}
			if e.location != "" {
				ipObj["location"] = e.location
			}
			if e.network != "" {
				ipObj["network"] = e.network
			}
			topIPsOut = append(topIPsOut, ipObj)
		}

		item := M{
			"key":            reg.key,
			"country_code":   reg.countryCode,
			"country":        reg.country,
			"label":          reg.label,
			"unique_ips":     reg.uniqueIPs,
			"ipv4_ips":       reg.ipv4IPs,
			"ipv6_ips":       reg.ipv6IPs,
			"connections":    reg.count,
			"upload_bytes":   reg.up.String(),
			"download_bytes": reg.down.String(),
			"cities":         citiesOut,
			"top_ips":        topIPsOut,
		}
		if reg.subdivision != "" {
			item["subdivision"] = reg.subdivision
		}
		out = append(out, item)
	}
	return out
}

const connectionSelectCols = "node_id,connection_id,user_id,inbound_id,inbound_tag,inbound_type,network,domain,destination,source,outbound,source_ip,destination_ip,destination_port,requested_destination,domain_source,outbound_type,chain_json,rule,upload,download,started_at,closed_at"

type scannedConnectionRow struct {
	nodeID               string
	connectionID         string
	userID               string
	inboundID            string
	inboundTag           string
	inboundType          string
	network              string
	domain               string
	destination          string
	source               string
	outbound             string
	sourceIP             string
	destIP               string
	destPort             int64
	requestedDestination string
	domainSource         string
	outboundType         string
	chainJSON            string
	rule                 string
	upload               int64
	download             int64
	startedAt            string
	closedAt             string
}

func (r *scannedConnectionRow) scan(rows *sql.Rows) error {
	return rows.Scan(
		&r.nodeID, &r.connectionID, &r.userID, &r.inboundID, &r.inboundTag,
		&r.inboundType, &r.network, &r.domain, &r.destination, &r.source,
		&r.outbound, &r.sourceIP, &r.destIP, &r.destPort,
		&r.requestedDestination, &r.domainSource, &r.outboundType, &r.chainJSON,
		&r.rule, &r.upload, &r.download, &r.startedAt, &r.closedAt,
	)
}

func (r *scannedConnectionRow) toItem() M {
	var chain []string
	decodeTrusted([]byte(r.chainJSON), &chain)
	if chain == nil {
		chain = []string{}
	}
	item := M{
		"node_id":        r.nodeID,
		"connection_id":  r.connectionID,
		"inbound_id":     r.inboundID,
		"inbound":        r.inboundTag,
		"inbound_type":   r.inboundType,
		"network":        r.network,
		"domain":         r.domain,
		"destination":    r.destination,
		"source":         r.source,
		"outbound":       r.outbound,
		"outbound_type":  r.outboundType,
		"rule":           r.rule,
		"started_at":     r.startedAt,
		"closed_at":      r.closedAt,
		"chain":          chain,
		"upload_bytes":   strconv.FormatInt(r.upload, 10),
		"download_bytes": strconv.FormatInt(r.download, 10),
	}
	if r.userID != "" {
		item["user_id"] = r.userID
	}
	if r.destIP != "" {
		item["destination_ip"] = r.destIP
	}
	if r.sourceIP != "" {
		item["source_ip"] = r.sourceIP
	}
	if r.requestedDestination != "" {
		item["requested_destination"] = r.requestedDestination
	}
	if r.domainSource != "" {
		item["domain_source"] = r.domainSource
	}
	if r.destPort > 0 {
		item["destination_port"] = r.destPort
	}
	return item
}

func (r *scannedConnectionRow) dimText(dim string) string {
	switch dim {
	case "domains":
		return r.domain
	case "destinations":
		return r.destination
	case "outbounds":
		return r.outbound
	case "outbound_types":
		return r.outboundType
	case "rules":
		return r.rule
	case "inbounds":
		return r.inboundTag
	case "protocols":
		return r.inboundType
	case "networks":
		return r.network
	case "nodes":
		return r.nodeID
	case "destination_ips":
		return r.destIP
	case "source_ips":
		return r.sourceIP
	case "users":
		return r.userID
	default:
		return ""
	}
}

func (v Views) trafficConnectionsCountryFiltered(d *DB, f connectionQuery, geo *connectionGeo, relayNodes map[string]relayNodeMeta, result M, summary M) []connectionGroup {
	rows, err := d.Conn().QueryContext(context.Background(), "SELECT "+connectionSelectCols+connectionRange+f.conditions+" ORDER BY "+f.orderBy, f.bounds(f.start, f.end)...)
	check(err)
	defer rows.Close()

	geoCache := map[string][2]string{}
	lookupBucket := func(raw string) (string, string) {
		if raw == "" {
			return "", ""
		}
		if cached, ok := geoCache[raw]; ok {
			return cached[0], cached[1]
		}
		code, label := countryBucketForIP(geo, raw)
		geoCache[raw] = [2]string{code, label}
		return code, label
	}
	asnCache := map[string][2]string{}
	lookupASN := func(raw string) (string, string) {
		if raw == "" {
			return "", ""
		}
		if cached, ok := asnCache[raw]; ok {
			return cached[0], cached[1]
		}
		code, label := asnBucketForIP(geo, raw)
		asnCache[raw] = [2]string{code, label}
		return code, label
	}

	wantSummary := len(f.dimensions) > 0
	wantInsights := (f.includeInsightsSet && f.includeInsights) || (!f.includeInsightsSet && wantSummary)
	wantAuditAcc := wantSummary || wantInsights
	primaryDims := make(map[string]bool, len(f.dimensions))
	for _, dim := range f.dimensions {
		primaryDims[dim] = true
	}
	if wantSummary {
		for _, extraDim := range alwaysExtraConnectionDims {
			if !slices.Contains(f.dimensions, extraDim) {
				f.dimensions = append(f.dimensions, extraDim)
				summary[extraDim] = []M{}
			}
		}
	}
	wantSrcCountries := slices.Contains(f.dimensions, "source_countries")
	wantDstCountries := slices.Contains(f.dimensions, "destination_countries")
	wantSrcASNs := slices.Contains(f.dimensions, "source_asns")
	wantDstASNs := slices.Contains(f.dimensions, "destination_asns")

	offset := (f.page - 1) * f.size
	pageEnd := offset + f.size
	pageItems := make([]M, 0, min(f.size, 64))
	var total int64
	var upTotal, downTotal fastByteCounter
	var acc *auditInsightAccumulator
	var flows *flowLinkAccumulator
	var matrix *temporalMatrixAccumulator
	if wantAuditAcc {
		acc = newAuditInsightAccumulatorWithRelay(relayNodes)
		if wantInsights {
			flows = newFlowLinkAccumulator()
			matrix = newTemporalMatrixAccumulator(f.end)
		}
	}
	trendAcc := map[string]*fastConnGroup{}
	dimAcc := make(map[string]map[string]*fastConnGroup, len(f.dimensions))
	for _, dim := range f.dimensions {
		dimAcc[dim] = map[string]*fastConnGroup{}
	}
	countryLabels := map[string]string{}
	asnLabels := map[string]string{}
	srcIPUsersAcc := map[string]*fastConnGroup{}
	var unattrib fastConnGroup
	portStrCache := map[int64]string{}
	var lastTrendPrefix, lastTrendKey string
	trendPrefixCache := map[string]string{}

	addGroup := func(m map[string]*fastConnGroup, key string, up, down int64) {
		if key == "" {
			return
		}
		g := m[key]
		if g == nil {
			g = &fastConnGroup{name: key}
			m[key] = g
		}
		g.add(up, down)
	}

	var r scannedConnectionRow
	for rows.Next() {
		check(r.scan(rows))
		srcIP := r.sourceIP
		if srcIP == "" {
			srcIP = observedSourceIP(r.source)
		}
		dstIP := r.destIP
		if dstIP == "" {
			dstIP = r.destination
		}

		// Short-circuit GeoIP/ASN lookups: evaluate only active filters first before
		// computing secondary dimensions for non-matching rows.
		var srcCode, srcLabel, dstCode, dstLabel string
		var srcASN, srcASNLabel, dstASN, dstASNLabel string
		var srcGeoDone, dstGeoDone, srcASNDone, dstASNDone bool
		if f.sourceCountry != "" {
			srcCode, srcLabel = lookupBucket(srcIP)
			srcGeoDone = true
			if srcCode != f.sourceCountry {
				continue
			}
		}
		if f.destinationCountry != "" {
			dstCode, dstLabel = lookupBucket(dstIP)
			dstGeoDone = true
			if dstCode != f.destinationCountry {
				continue
			}
		}
		if f.sourceASN != "" {
			srcASN, srcASNLabel = lookupASN(srcIP)
			srcASNDone = true
			if srcASN != f.sourceASN {
				continue
			}
		}
		if f.destinationASN != "" {
			dstASN, dstASNLabel = lookupASN(dstIP)
			dstASNDone = true
			if dstASN != f.destinationASN {
				continue
			}
		}

		if wantSrcCountries && !srcGeoDone {
			srcCode, srcLabel = lookupBucket(srcIP)
		}
		if wantDstCountries && !dstGeoDone {
			dstCode, dstLabel = lookupBucket(dstIP)
		}
		if wantSrcASNs && !srcASNDone {
			srcASN, srcASNLabel = lookupASN(srcIP)
		}
		if wantDstASNs && !dstASNDone {
			dstASN, dstASNLabel = lookupASN(dstIP)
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

		if int(total) >= offset && int(total) < pageEnd {
			pageItems = append(pageItems, r.toItem())
		}
		total++
		upTotal.addInt64(r.upload)
		downTotal.addInt64(r.download)

		if wantAuditAcc {
			acc.observe(r.userID, r.inboundType, r.network, r.sourceIP, r.domain, r.destIP, r.destPort, r.outboundType, r.outbound, r.upload, r.download, r.startedAt, r.closedAt)
			if wantInsights {
				flows.observe(r.sourceIP, r.nodeID, r.outbound, r.outboundType, r.domain, r.destIP, r.upload, r.download)
				matrix.observe(r.nodeID, r.startedAt, r.upload, r.download)
			}
			if wantSummary && r.sourceIP != "" && r.userID != "" {
				addGroup(srcIPUsersAcc, r.sourceIP+"\x00"+r.userID, r.upload, r.download)
			}
		}

		if f.trend != "" && validMinSecSuffix(r.startedAt) {
			prefix := r.startedAt[:13]
			var tk string
			if prefix == lastTrendPrefix && lastTrendPrefix != "" {
				tk = lastTrendKey
			} else if cached, ok := trendPrefixCache[prefix]; ok {
				tk = cached
				lastTrendPrefix, lastTrendKey = prefix, tk
			} else if ts, err := time.Parse("2006-01-02T15:04:05", r.startedAt[:19]); err == nil {
				loc := ts.UTC().In(trafficZone)
				if f.trend == "day" {
					tk = loc.Format("2006-01-02") + "T00:00:00+08:00"
				} else {
					tk = loc.Format("2006-01-02T15") + ":00:00+08:00"
				}
				trendPrefixCache[prefix] = tk
				lastTrendPrefix, lastTrendKey = prefix, tk
			}
			if tk != "" {
				addGroup(trendAcc, tk, r.upload, r.download)
			}
		}
		if r.sourceIP == "" {
			unattrib.add(r.upload, r.download)
		}
		for _, dim := range f.dimensions {
			switch dim {
			case "source_countries":
				addGroup(dimAcc[dim], srcCode, r.upload, r.download)
			case "destination_countries":
				addGroup(dimAcc[dim], dstCode, r.upload, r.download)
			case "source_asns":
				addGroup(dimAcc[dim], srcASN, r.upload, r.download)
			case "destination_asns":
				addGroup(dimAcc[dim], dstASN, r.upload, r.download)
			case "ip_versions":
				if r.destIP != "" {
					if strings.IndexByte(r.destIP, ':') >= 0 {
						addGroup(dimAcc[dim], "ipv6", r.upload, r.download)
					} else {
						addGroup(dimAcc[dim], "ipv4", r.upload, r.download)
					}
				}
			case "destination_ports":
				if r.destPort > 0 {
					ps, ok := portStrCache[r.destPort]
					if !ok {
						ps = strconv.FormatInt(r.destPort, 10)
						portStrCache[r.destPort] = ps
					}
					addGroup(dimAcc[dim], ps, r.upload, r.download)
				}
			default:
				addGroup(dimAcc[dim], r.dimText(dim), r.upload, r.download)
			}
		}
	}
	check(rows.Err())

	result["total"] = total
	result["upload_bytes"] = upTotal.String()
	result["download_bytes"] = downTotal.String()
	if wantAuditAcc {
		result["audit_insights"] = acc.result()
	}
	if wantInsights {
		result["flow_links"] = flows.result()
		result["activity_heatmap"] = matrix.heatmapResult()
		result["node_hourly"] = matrix.nodeHourlyResult()
	}
	if wantSummary {
		srcGroups := make([]connectionGroup, 0, len(dimAcc["source_ips"]))
		for _, g := range dimAcc["source_ips"] {
			srcGroups = append(srcGroups, g.toConnectionGroup())
		}
		result["source_ip_regions"] = foldSourceIPsByRegion(geo, srcGroups)
	}

	if f.trend != "" {
		keys := make([]string, 0, len(trendAcc))
		for k := range trendAcc {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		trend := make([]M, 0, len(keys))
		for _, k := range keys {
			p := trendAcc[k].toConnectionGroup().item()
			delete(p, "name")
			p["timestamp"] = k
			trend = append(trend, p)
		}
		result["trend"] = trend
	}

	summaryTotals := M{}
	for _, dim := range f.dimensions {
		list := make([]connectionGroup, 0, len(dimAcc[dim]))
		for _, g := range dimAcc[dim] {
			list = append(list, g.toConnectionGroup())
		}
		summaryTotals[dim] = len(list)
		limit := defaultConnectionRankLimit
		if primaryDims[dim] {
			limit = f.rankLimit
		}
		list = topConnectionGroups(list, f.rank, limit)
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
	result["summary_totals"] = summaryTotals
	if slices.Contains(f.dimensions, "source_ips") {
		ug := unattrib.toConnectionGroup()
		result["source_ip_unattributed"] = M{
			"connections":    ug.count,
			"upload_bytes":   ug.up.String(),
			"download_bytes": ug.down.String(),
		}
	}
	result["items"] = pageItems
	if len(srcIPUsersAcc) == 0 {
		return nil
	}
	srcUserGroups := make([]connectionGroup, 0, len(srcIPUsersAcc))
	for _, g := range srcIPUsersAcc {
		srcUserGroups = append(srcUserGroups, g.toConnectionGroup())
	}
	return srcUserGroups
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
	for _, k := range []string{"user_id", "destination_ip", "source_ip", "requested_destination", "domain_source"} {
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
	return geo.LookupLabel(addr.String())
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
	relayNodes, userNames, nodeNames := v.connectionControlMeta()
	f.applyFuzzyQuery(userNames)
	f.applySourceExclusions(relayNodes)
	retentionDays := Traffic{Path: v.Settings.TrafficDB}.readConnectionRetentionDays(v.Settings.connectionRetentionDays())
	if cutoff := connectionCutoff(retentionDays, time.Now()); f.start.Before(cutoff) {
		f.start = cutoff
		if f.start.After(f.end) {
			f.start = f.end
		}
	}

	var rows []scannedConnectionRow
	if exists(v.Settings.TrafficDB) {
		readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
			hasGeoFilter := f.sourceCountry != "" || f.destinationCountry != "" || f.sourceASN != "" || f.destinationASN != ""
			var querySQL string
			var queryArgs []any
			if hasGeoFilter {
				querySQL = "SELECT " + connectionSelectCols + connectionRange + f.conditions + " ORDER BY " + f.orderBy
				queryArgs = f.bounds(f.start, f.end)
			} else {
				querySQL = "SELECT " + connectionSelectCols + connectionRange + f.conditions + " ORDER BY " + f.orderBy + " LIMIT ?"
				queryArgs = append(f.bounds(f.start, f.end), maxConnectionCSVRows+1)
			}
			dbRows, err := d.Conn().QueryContext(context.Background(), querySQL, queryArgs...)
			check(err)
			defer dbRows.Close()

			geoCodeCache := map[string]string{}
			asnCodeCache := map[string]string{}
			cachedCountry := func(ip string) string {
				if ip == "" {
					return ""
				}
				if c, ok := geoCodeCache[ip]; ok {
					return c
				}
				c, _ := countryBucketForIP(geo, ip)
				geoCodeCache[ip] = c
				return c
			}
			cachedASN := func(ip string) string {
				if ip == "" {
					return ""
				}
				if a, ok := asnCodeCache[ip]; ok {
					return a
				}
				a, _ := asnBucketForIP(geo, ip)
				asnCodeCache[ip] = a
				return a
			}

			truncated := false
			rows = make([]scannedConnectionRow, 0, 256)
			var r scannedConnectionRow
			for dbRows.Next() {
				check(r.scan(dbRows))
				if hasGeoFilter {
					src := r.sourceIP
					if src == "" {
						src = observedSourceIP(r.source)
					}
					dst := r.destIP
					if dst == "" {
						dst = r.destination
					}
					if f.sourceCountry != "" && cachedCountry(src) != f.sourceCountry {
						continue
					}
					if f.destinationCountry != "" && cachedCountry(dst) != f.destinationCountry {
						continue
					}
					if f.sourceASN != "" && cachedASN(src) != f.sourceASN {
						continue
					}
					if f.destinationASN != "" && cachedASN(dst) != f.destinationASN {
						continue
					}
				}
				if len(rows) >= maxConnectionCSVRows {
					truncated = true
					break
				}
				rows = append(rows, r)
			}
			check(dbRows.Err())
			if truncated {
				w.Header().Set("X-Export-Truncated", "true")
				w.Header().Set("X-Export-Limit", strconv.Itoa(maxConnectionCSVRows))
			}
		})
	}

	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="sbctl-connections-%s.csv"`, time.Now().In(trafficZone).Format("20060102-150405")))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte("\xef\xbb\xbf"))
	cw := csv.NewWriter(w)
	_ = cw.Write([]string{
		"建立时间", "结束时间", "持续秒数", "连接 ID", "归属用户", "用户 ID", "节点", "节点 ID", "入站标签", "入站协议", "传输层",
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
		v := geo.LookupNetworkLabel(raw)
		geoNetCache[raw] = v
		return v
	}
	for i := range rows {
		r := &rows[i]
		nname := nodeNames[r.nodeID]
		if nname == "" {
			nname = r.nodeID
		}
		srcIP := r.sourceIP
		if srcIP == "" {
			srcIP = observedSourceIP(r.source)
		}
		portStr := ""
		if r.destPort > 0 {
			portStr = strconv.FormatInt(r.destPort, 10)
		}
		var total fastByteCounter
		total.addInt64(r.upload)
		total.addInt64(r.download)
		dur := connectionDurationSeconds(r.startedAt, r.closedAt)
		durStr := ""
		if dur > 0 {
			durStr = strconv.FormatInt(int64(dur), 10)
		}
		userDisplay := userNames[r.userID]
		if userDisplay == "" {
			userDisplay = r.userID
		}
		_ = cw.Write([]string{
			csvSafeCell(r.startedAt),
			csvSafeCell(r.closedAt),
			durStr,
			csvSafeCell(r.connectionID),
			csvSafeCell(userDisplay),
			csvSafeCell(r.userID),
			csvSafeCell(nname),
			csvSafeCell(r.nodeID),
			csvSafeCell(r.inboundTag),
			csvSafeCell(r.inboundType),
			csvSafeCell(r.network),
			csvSafeCell(srcIP),
			csvSafeCell(cachedGeo(srcIP)),
			csvSafeCell(cachedNet(srcIP)),
			csvSafeCell(r.domain),
			csvSafeCell(r.destIP),
			csvSafeCell(cachedGeo(r.destIP)),
			csvSafeCell(cachedNet(r.destIP)),
			portStr,
			portServiceName(r.destPort),
			csvSafeCell(r.outbound),
			csvSafeCell(r.outboundType),
			csvSafeCell(r.rule),
			strconv.FormatInt(r.upload, 10),
			strconv.FormatInt(r.download, 10),
			total.String(),
		})
	}
	cw.Flush()
}
