package sbctl

import (
	"context"
	"iter"
	"math"
	"math/big"
	"net/netip"
	"net/url"
	"sbctl/internal/query"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var connectionDimensions = map[string]string{
	"domains": "domain", "destinations": "destination", "outbounds": "outbound", "outbound_types": "outbound_type",
	"rules": "rule", "inbounds": "inbound_tag", "protocols": "inbound_type", "networks": "network",
	"nodes": "node_id", "destination_ips": "destination_ip", "source_ips": "source_ip",
	"users": "user_id",
	"destination_ports": "destination_port", "ip_versions": "",
	"source_countries": "", "destination_countries": "",
	"source_asns": "", "destination_asns": "",
}
var defaultConnectionDimensions = []string{"domains", "destinations", "outbounds", "rules"}

const (
	defaultConnectionRankLimit = 20
	maxConnectionRankLimit     = 10000
)

type connectionQuery struct {
	start, end           time.Time
	sealedStart          time.Time
	dbPath               string
	page, size           int
	rankLimit            int
	rank, trend, orderBy string
	sortMetric           string
	dimensions           []string
	conditions           string
	args                 []any
	sourceCountry        string
	destinationCountry   string
	sourceASN            string
	destinationASN       string
	excludeRelay         bool
	excludeSourceIPs     []string
	fuzzyQ               string
	includeInsightsSet   bool
	includeInsights      bool
}

type relayNodeMeta = query.RelayNodeMeta

func parseRelayIPCandidate(raw string) (string, bool) {
	return query.ParseRelayIPCandidate(raw)
}

type sourceIPUserSummary struct {
	Users     []M
	UserCount int
}

func validateConnectionUserID(uid string) {
	if len(uid) > 128 || strings.ContainsAny(uid, "\x00\r\n") {
		fail("INVALID_REQUEST", "用户标识无效", 422)
	}
}

func (v Views) connectionControlMeta() (map[string]relayNodeMeta, map[string]string, map[string]string) {
	relayNodes := map[string]relayNodeMeta{}
	userNames := map[string]string{}
	nodeNames := map[string]string{}
	if !exists(v.Settings.ControlDB) {
		return relayNodes, userNames, nodeNames
	}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id,name,management_address,public_host,public_ipv4,public_ipv6 FROM nodes") {
			id := str(r["id"])
			name := str(r["name"])
			if id == "" {
				continue
			}
			if name == "" {
				name = id
			}
			nodeNames[id] = name
			meta := relayNodeMeta{ID: id, Name: name}
			for _, field := range []string{"management_address", "public_ipv4", "public_ipv6", "public_host"} {
				if ip, ok := parseRelayIPCandidate(str(r[field])); ok {
					if _, exists := relayNodes[ip]; !exists {
						relayNodes[ip] = meta
					}
				}
			}
		}
		for _, r := range d.Rows("SELECT id,display_name FROM users") {
			id := str(r["id"])
			if id == "" {
				continue
			}
			if display := strings.TrimSpace(str(r["display_name"])); display != "" {
				userNames[id] = display
			}
		}
	})
	return relayNodes, userNames, nodeNames
}

func (v Views) userDisplayNameMap() map[string]string {
	userNames := map[string]string{}
	if !exists(v.Settings.ControlDB) {
		return userNames
	}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id,display_name FROM users") {
			id := str(r["id"])
			if id == "" {
				continue
			}
			if display := strings.TrimSpace(str(r["display_name"])); display != "" {
				userNames[id] = display
			}
		}
	})
	return userNames
}

func (v Views) annotateLiveUsers(snap M) {
	items, ok := snap["active_items"].([]M)
	if !ok || len(items) == 0 {
		return
	}
	hasUser := false
	for _, item := range items {
		if str(item["user_id"]) != "" {
			hasUser = true
			break
		}
	}
	if !hasUser {
		return
	}
	userNames := v.userDisplayNameMap()
	if len(userNames) == 0 {
		return
	}
	for _, item := range items {
		if uid := str(item["user_id"]); uid != "" {
			if name := userNames[uid]; name != "" {
				item["user_name"] = name
			}
		}
	}
}

func (v Views) clusterNodeIPMap() map[string]relayNodeMeta {
	relayNodes, _, _ := v.connectionControlMeta()
	return relayNodes
}

func (f *connectionQuery) applyFuzzyQuery(userNames map[string]string) {
	val := f.fuzzyQ
	if val == "" {
		return
	}
	pat := "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(val) + "%"
	clause := "(domain LIKE ? ESCAPE '\\' OR destination LIKE ? ESCAPE '\\' OR destination_ip LIKE ? ESCAPE '\\' OR source_ip LIKE ? ESCAPE '\\' OR inbound_tag LIKE ? ESCAPE '\\' OR outbound LIKE ? ESCAPE '\\' OR rule LIKE ? ESCAPE '\\' OR user_id LIKE ? ESCAPE '\\'"
	f.args = append(f.args, pat, pat, pat, pat, pat, pat, pat, pat)
	if len(userNames) > 0 {
		needle := strings.ToLower(val)
		matched := make([]string, 0, 8)
		for uid, display := range userNames {
			if display != "" && strings.Contains(strings.ToLower(display), needle) {
				matched = append(matched, uid)
			}
		}
		if len(matched) > 0 {
			slices.Sort(matched)
			if len(matched) > 200 {
				matched = matched[:200]
			}
			placeholders := strings.Repeat("?,", len(matched))
			placeholders = placeholders[:len(placeholders)-1]
			clause += " OR (user_id<>'' AND user_id IN (" + placeholders + "))"
			for _, uid := range matched {
				f.args = append(f.args, uid)
			}
		}
	}
	f.conditions += " AND " + clause + ")"
}

func foldSourceIPUsers(groups []connectionGroup, userNames map[string]string) map[string]sourceIPUserSummary {
	if len(groups) == 0 {
		return nil
	}
	type userEntry struct {
		uid   string
		total *big.Int
		count int64
	}
	byIP := map[string][]userEntry{}
	for _, g := range groups {
		ip, uid, ok := strings.Cut(g.name, "\x00")
		if !ok || ip == "" || uid == "" {
			continue
		}
		byIP[ip] = append(byIP[ip], userEntry{uid: uid, total: g.total, count: g.count})
	}
	out := make(map[string]sourceIPUserSummary, len(byIP))
	for ip, list := range byIP {
		slices.SortFunc(list, func(a, b userEntry) int {
			if c := b.total.Cmp(a.total); c != 0 {
				return c
			}
			if b.count != a.count {
				if b.count > a.count {
					return 1
				}
				return -1
			}
			return strings.Compare(a.uid, b.uid)
		})
		limit := min(5, len(list))
		refs := make([]M, 0, limit)
		for i := 0; i < limit; i++ {
			ref := M{"id": list[i].uid}
			if name := userNames[list[i].uid]; name != "" {
				ref["name"] = name
			}
			refs = append(refs, ref)
		}
		out[ip] = sourceIPUserSummary{Users: refs, UserCount: len(list)}
	}
	return out
}

func annotateUserMeta(result M, userNames map[string]string, srcUsers map[string]sourceIPUserSummary) {
	if len(userNames) > 0 {
		if items, ok := result["items"].([]M); ok {
			for _, item := range items {
				if uid := str(item["user_id"]); uid != "" {
					if name := userNames[uid]; name != "" {
						item["user_name"] = name
					}
				}
			}
		}
		if summary, ok := result["summary"].(M); ok {
			if rows, ok := summary["users"].([]M); ok {
				for _, row := range rows {
					if name := userNames[str(row["name"])]; name != "" {
						row["label"] = name
					}
				}
			}
		}
	}
	if len(srcUsers) == 0 {
		return
	}
	if summary, ok := result["summary"].(M); ok {
		if rows, ok := summary["source_ips"].([]M); ok {
			for _, row := range rows {
				if info, hit := srcUsers[str(row["name"])]; hit && info.UserCount > 0 {
					row["users"] = info.Users
					row["user_count"] = info.UserCount
				}
			}
		}
	}
	if regions, ok := result["source_ip_regions"].([]M); ok {
		for _, reg := range regions {
			if topIPs, ok := reg["top_ips"].([]M); ok {
				for _, entry := range topIPs {
					if info, hit := srcUsers[str(entry["ip"])]; hit && info.UserCount > 0 {
						entry["users"] = info.Users
						entry["user_count"] = info.UserCount
					}
				}
			}
		}
	}
}

func (f *connectionQuery) applySourceExclusions(relayNodes map[string]relayNodeMeta) {
	if !f.excludeRelay && len(f.excludeSourceIPs) == 0 {
		return
	}
	seen := make(map[string]struct{}, len(f.excludeSourceIPs)+len(relayNodes))
	ips := make([]string, 0, len(f.excludeSourceIPs)+len(relayNodes))
	add := func(ip string) {
		if ip == "" {
			return
		}
		if _, ok := seen[ip]; ok {
			return
		}
		seen[ip] = struct{}{}
		ips = append(ips, ip)
	}
	for _, ip := range f.excludeSourceIPs {
		add(ip)
	}
	if f.excludeRelay {
		for ip := range relayNodes {
			add(ip)
		}
	}
	if len(ips) == 0 {
		return
	}
	slices.Sort(ips)
	placeholders := strings.Repeat("?,", len(ips))
	placeholders = placeholders[:len(placeholders)-1]
	f.conditions += " AND (source_ip='' OR source_ip NOT IN (" + placeholders + "))"
	for _, ip := range ips {
		f.args = append(f.args, ip)
	}
}

func annotateRelayMeta(result M, relayNodes map[string]relayNodeMeta) {
	if len(relayNodes) == 0 {
		return
	}
	if items, ok := result["items"].([]M); ok {
		for _, item := range items {
			src := str(item["source_ip"])
			if src == "" {
				src = observedSourceIP(str(item["source"]))
			}
			if meta, hit := relayNodes[src]; hit {
				item["relay_node_id"] = meta.ID
				item["relay_node_name"] = meta.Name
			}
		}
	}
	if summary, ok := result["summary"].(M); ok {
		if rows, ok := summary["source_ips"].([]M); ok {
			for _, row := range rows {
				if meta, hit := relayNodes[str(row["name"])]; hit {
					row["relay_node_id"] = meta.ID
					row["relay_node_name"] = meta.Name
				}
			}
		}
	}
}

func connectionChoice(q url.Values, key, fallback string, allowed ...string) string {
	s := q.Get(key)
	if s == "" {
		return fallback
	}
	if !slices.Contains(allowed, s) {
		fail("INVALID_REQUEST", "连接查询参数无效: "+key, 422)
	}
	return s
}
func connectionPageNumber(q url.Values, key string, fallback, limit int) int {
	if q.Get(key) == "" {
		return fallback
	}
	n, err := strconv.Atoi(q.Get(key))
	if err != nil || n < 1 || n > limit {
		fail("PAGE_INVALID", "连接分页参数无效: "+key, 422)
	}
	return n
}
func parseConnectionQuery(q url.Values) connectionQuery {
	var f connectionQuery
	fromTS, toTS := strings.TrimSpace(q.Get("from_ts")), strings.TrimSpace(q.Get("to_ts"))
	if fromTS != "" || toTS != "" {
		if fromTS == "" || toTS == "" {
			fail("DATE_RANGE_INVALID", "精确时间切片须同时提供起止时间", 422)
		}
		s, err1 := time.Parse(time.RFC3339Nano, fromTS)
		e, err2 := time.Parse(time.RFC3339Nano, toTS)
		if err1 != nil || err2 != nil || !s.Before(e) {
			fail("DATE_RANGE_INVALID", "精确时间切片格式或区间无效", 422)
		}
		f.start, f.end = s.UTC(), e.UTC()
	} else {
		f.start, f.end = trafficDates(q)
		if f.start.IsZero() {
			f.end = time.Now().UTC()
			f.start = f.end.Add(-24 * time.Hour)
		}
	}
	if f.end.Sub(f.start) > 90*24*time.Hour {
		fail("DATE_RANGE_INVALID", "连接明细最多查询 90 天", 422)
	}
	f.size = connectionPageNumber(q, "page_size", 100, 500)
	maxPage := max(1, 100000/f.size)
	f.page = connectionPageNumber(q, "page", 1, maxPage)
	if rawLimit := strings.TrimSpace(q.Get("rank_limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n < 1 || n > maxConnectionRankLimit {
			fail("INVALID_REQUEST", "连接排行条数上限无效: rank_limit", 422)
		}
		f.rankLimit = n
	} else {
		f.rankLimit = defaultConnectionRankLimit
	}
	f.rank = connectionChoice(q, "rank_by", "bytes", "bytes", "connections", "upload", "download")
	f.trend = connectionChoice(q, "trend_by", "", "hour", "day")
	order := strings.ToUpper(connectionChoice(q, "order", "desc", "asc", "desc"))
	sortBy := connectionChoice(q, "sort", "started_at", "started_at", "bytes", "upload", "download")
	f.sortMetric = sortBy
	if sortBy == "bytes" { // Split the low bit to compare upload+download exactly even beyond signed 64 bits.
		f.orderBy = "((upload>>1)+(download>>1)+(upload&download&1)) " + order + ", ((upload&1)<>(download&1)) " + order
	} else {
		f.orderBy = sortBy + " " + order
	}
	if sortBy != "started_at" {
		f.orderBy += ", started_at " + order
	}
	f.orderBy += ", connection_id " + order + ",node_id " + order
	switch v := q.Get("summary_by"); v {
	case "":
		f.dimensions = defaultConnectionDimensions
	case "none":
	default:
		for _, key := range strings.Split(v, ",") {
			if _, ok := connectionDimensions[key]; !ok {
				fail("INVALID_REQUEST", "连接排行维度无效", 422)
			}
			if !slices.Contains(f.dimensions, key) {
				f.dimensions = append(f.dimensions, key)
			}
		}
	}
	if filterNodes := parseNodeFilter(q); len(filterNodes) > 0 {
		clause, nodeArgs := nodeSQLIn("node_id", filterNodes)
		f.conditions += " AND " + clause
		f.args = append(f.args, nodeArgs...)
	}
	if uid := strings.TrimSpace(q.Get("user_id")); uid != "" {
		validateConnectionUserID(uid)
		f.conditions += " AND user_id<>'' AND user_id=?"
		f.args = append(f.args, uid)
	}
	exact := connectionChoice(q, "match", "contains", "contains", "exact") == "exact"
	for _, filter := range []struct {
		key, col string
		exact    bool
	}{{"protocol", "inbound_type", true}, {"network", "network", true}, {"outbound_type", "outbound_type", true}, {"inbound", "inbound_tag", false}, {"outbound", "outbound", false}, {"domain", "domain", false}, {"destination", "destination", false}, {"rule", "rule", false}, {"source", "source", false}} {
		value := strings.TrimSpace(q.Get(filter.key))
		if value == "" {
			continue
		}
		if len(value) > 512 {
			fail("INVALID_REQUEST", "连接筛选值过长", 422)
		}
		if filter.key == "network" && value != "tcp" && value != "udp" {
			fail("INVALID_REQUEST", "传输网络无效", 422)
		}
		if filter.key == "outbound_type" && strings.EqualFold(value, "block") {
			f.conditions += " AND (LOWER(COALESCE(outbound_type,'')) IN ('block','reject') OR LOWER(COALESCE(outbound,'')) IN ('block','reject'))"
			continue
		}
		if filter.key == "outbound_type" && strings.EqualFold(value, "reject") {
			f.conditions += " AND (LOWER(COALESCE(outbound_type,''))='reject' OR LOWER(COALESCE(outbound,''))='reject')"
			continue
		}
		if exact || filter.exact {
			f.conditions += " AND " + filter.col + "=?"
		} else {
			f.conditions += " AND " + filter.col + " LIKE ? ESCAPE '\\'"
			value = "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(value) + "%"
		}
		f.args = append(f.args, value)
	}
	if val := q.Get("destination_port"); val != "" {
		p, e := strconv.ParseUint(val, 10, 16)
		if e != nil || p == 0 {
			fail("INVALID_REQUEST", "目标端口无效", 422)
		}
		f.conditions += " AND destination_port>0 AND destination_port=?"
		f.args = append(f.args, int(p))
	}
	if val := q.Get("destination_ip"); val != "" {
		ip, e := netip.ParseAddr(val)
		if e != nil {
			fail("INVALID_REQUEST", "目标 IP 无效", 422)
		}
		f.conditions += " AND destination_ip<>'' AND destination_ip=?"
		f.args = append(f.args, ip.Unmap().String())
	}
	if val := q.Get("source_ip"); val != "" {
		ip, err := netip.ParseAddr(val)
		if err != nil || ip.IsUnspecified() {
			fail("INVALID_REQUEST", "来源 IP 无效", 422)
		}
		f.conditions += " AND source_ip<>'' AND source_ip=?"
		f.args = append(f.args, ip.WithZone("").Unmap().String())
	}
	if val := strings.TrimSpace(q.Get("q")); val != "" {
		if len(val) > 256 {
			fail("INVALID_REQUEST", "搜索关键词过长", 422)
		}
		f.fuzzyQ = val
	}
	if val := strings.TrimSpace(q.Get("min_bytes")); val != "" {
		mb, err := strconv.ParseInt(val, 10, 64)
		if err != nil || mb < 1 || mb > (1<<60) {
			fail("INVALID_REQUEST", "最小流量门槛无效", 422)
		}
		f.conditions += " AND (upload>=? OR download>=? OR (upload+download)>=?)"
		f.args = append(f.args, mb, mb, mb)
	}
	if val := strings.TrimSpace(q.Get("min_duration_sec")); val != "" {
		md, err := strconv.ParseInt(val, 10, 64)
		if err != nil || md < 1 || md > 86400*90 {
			fail("INVALID_REQUEST", "最小连接时长无效", 422)
		}
		f.conditions += " AND closed_at<>'' AND (julianday(substr(closed_at,1,19))-julianday(substr(started_at,1,19)))*86400.0>=?"
		f.args = append(f.args, float64(md))
	}
	if val := strings.TrimSpace(q.Get("direction")); val != "" {
		switch val {
		case "upload_heavy":
			f.conditions += " AND upload>download"
		case "download_heavy":
			f.conditions += " AND download>=upload"
		default:
			fail("INVALID_REQUEST", "流量方向参数无效", 422)
		}
	}
	if val := strings.TrimSpace(q.Get("port_group")); val != "" {
		f.conditions += portGroupCondition(val)
	}
	if val := strings.TrimSpace(q.Get("ip_version")); val != "" {
		switch val {
		case "ipv4":
			f.conditions += " AND destination_ip<>'' AND instr(destination_ip,':')=0"
		case "ipv6":
			f.conditions += " AND destination_ip<>'' AND instr(destination_ip,':')>0"
		default:
			fail("INVALID_REQUEST", "IP 地址族参数无效", 422)
		}
	}
	if val := strings.TrimSpace(q.Get("exclude_direct")); val != "" {
		switch strings.ToLower(val) {
		case "1", "true":
			f.conditions += " AND LOWER(COALESCE(inbound_type,''))<>'direct'"
		case "0", "false":
		default:
			fail("INVALID_REQUEST", "排除端口转发参数无效", 422)
		}
	}
	if val := strings.TrimSpace(q.Get("exclude_relay")); val != "" {
		switch strings.ToLower(val) {
		case "1", "true":
			f.excludeRelay = true
		case "0", "false":
		default:
			fail("INVALID_REQUEST", "排除节点中转参数无效", 422)
		}
	}
	if val := strings.TrimSpace(q.Get("exclude_source_ips")); val != "" {
		rawParts := strings.Split(val, ",")
		if len(rawParts) > 50 {
			fail("INVALID_REQUEST", "单次最多排除 50 个来源 IP", 422)
		}
		seen := make(map[string]struct{}, len(rawParts))
		for _, part := range rawParts {
			trimmed := strings.TrimSpace(part)
			if trimmed == "" {
				continue
			}
			ip, err := netip.ParseAddr(trimmed)
			if err != nil || ip.IsUnspecified() {
				fail("INVALID_REQUEST", "排除来源 IP 无效: "+trimmed, 422)
			}
			norm := ip.WithZone("").Unmap().String()
			if _, ok := seen[norm]; !ok {
				seen[norm] = struct{}{}
				f.excludeSourceIPs = append(f.excludeSourceIPs, norm)
			}
		}
		slices.Sort(f.excludeSourceIPs)
	}
	if val := strings.ToUpper(strings.TrimSpace(q.Get("source_country"))); val != "" {
		if !match(`^[A-Z][A-Z0-9_-]{1,23}$`, val) {
			fail("INVALID_REQUEST", "来源国家/地区代码无效", 422)
		}
		f.sourceCountry = val
	}
	if val := strings.ToUpper(strings.TrimSpace(q.Get("destination_country"))); val != "" {
		if !match(`^[A-Z][A-Z0-9_-]{1,23}$`, val) {
			fail("INVALID_REQUEST", "目标国家/地区代码无效", 422)
		}
		f.destinationCountry = val
	}
	if val := strings.ToUpper(strings.TrimSpace(q.Get("source_asn"))); val != "" {
		if !strings.HasPrefix(val, "AS") {
			val = "AS" + val
		}
		if !match(`^AS[0-9]{1,10}$`, val) {
			fail("INVALID_REQUEST", "来源 ASN 参数无效", 422)
		}
		f.sourceASN = val
	}
	if val := strings.ToUpper(strings.TrimSpace(q.Get("destination_asn"))); val != "" {
		if !strings.HasPrefix(val, "AS") {
			val = "AS" + val
		}
		if !match(`^AS[0-9]{1,10}$`, val) {
			fail("INVALID_REQUEST", "目标 ASN 参数无效", 422)
		}
		f.destinationASN = val
	}

	if val := strings.TrimSpace(q.Get("include_insights")); val != "" {
		switch strings.ToLower(val) {
		case "1", "true":
			f.includeInsightsSet = true
			f.includeInsights = true
		case "0", "false":
			f.includeInsightsSet = true
			f.includeInsights = false
		default:
			fail("INVALID_REQUEST", "分析洞察开关参数无效", 422)
		}
	}

	return f
}

func (f connectionQuery) bounds(start, end time.Time) []any {
	return append([]any{connectionTime(start), connectionTime(end)}, f.args...)
}

const connectionRange = " FROM connections WHERE started_at>=? AND started_at<?"

type connectionGroup struct {
	name            string
	count           int64
	up, down, total *big.Int
}

func (g connectionGroup) item() M {
	return M{"name": g.name, "connections": g.count, "upload_bytes": g.up.String(), "download_bytes": g.down.String()}
}
func (g connectionGroup) better(b connectionGroup, rank string) bool {
	switch rank {
	case "connections":
		if g.count != b.count {
			return g.count > b.count
		}
	case "upload":
		if c := g.up.Cmp(b.up); c != 0 {
			return c > 0
		}
	case "download":
		if c := g.down.Cmp(b.down); c != 0 {
			return c > 0
		}
	}
	if c := g.total.Cmp(b.total); c != 0 {
		return c > 0
	}
	if g.count != b.count {
		return g.count > b.count
	}
	return g.name < b.name
}

// The cache stores all groups for a closed part of the range. Keeping only earlier top-20 would misrank names shared with the current day.
// Very high cardinality groups stream directly; both the cache and the per-query top list have a fixed bound.
type connectionCacheEntry struct {
	start  time.Time
	dbPath string
	bytes  int
	groups []connectionGroup
}

var historicalConnectionGroups = struct {
	sync.Mutex
	entries map[string]connectionCacheEntry
	order   []string
	bytes   int
}{entries: map[string]connectionCacheEntry{}}

type connectionAuditCacheEntry struct {
	start  time.Time
	dbPath string
	bytes  int
	bundle *connectionAuditBundle
}

var historicalConnectionAudits = struct {
	sync.Mutex
	entries map[string]connectionAuditCacheEntry
	order   []string
	bytes   int
}{entries: map[string]connectionAuditCacheEntry{}}

func purgeCachedConnectionGroups(path string, cutoff time.Time) {
	cache := &historicalConnectionGroups
	cache.Lock()
	cache.order = slices.DeleteFunc(cache.order, func(key string) bool {
		entry := cache.entries[key]
		if entry.dbPath != path || !entry.start.Before(cutoff) {
			return false
		}
		cache.bytes -= entry.bytes
		delete(cache.entries, key)
		return true
	})
	cache.Unlock()

	ac := &historicalConnectionAudits
	ac.Lock()
	ac.order = slices.DeleteFunc(ac.order, func(key string) bool {
		entry := ac.entries[key]
		if entry.dbPath != path || !entry.start.Before(cutoff) {
			return false
		}
		ac.bytes -= entry.bytes
		delete(ac.entries, key)
		return true
	})
	ac.Unlock()
}

func lookupCachedConnectionAudit(key string) (*connectionAuditBundle, bool) {
	ac := &historicalConnectionAudits
	ac.Lock()
	defer ac.Unlock()
	entry, found := ac.entries[key]
	if !found {
		return nil, false
	}
	return entry.bundle, true
}

func storeCachedConnectionAudit(key, dbPath string, start time.Time, bundle *connectionAuditBundle) {
	if bundle == nil {
		return
	}
	size := bundle.approxBytes()
	if size > 2<<20 {
		return
	}
	ac := &historicalConnectionAudits
	ac.Lock()
	defer ac.Unlock()
	if _, ok := ac.entries[key]; ok {
		return
	}
	for len(ac.order) >= 64 || ac.bytes+size > 16<<20 {
		old := ac.order[0]
		ac.order = ac.order[1:]
		ac.bytes -= ac.entries[old].bytes
		delete(ac.entries, old)
	}
	ac.entries[key] = connectionAuditCacheEntry{start: start, dbPath: dbPath, bytes: size, bundle: bundle}
	ac.order = append(ac.order, key)
	ac.bytes += size
}

func lookupCachedConnectionGroups(key string) ([]connectionGroup, bool) {
	cache := &historicalConnectionGroups
	cache.Lock()
	defer cache.Unlock()
	entry, found := cache.entries[key]
	if !found {
		return nil, false
	}
	return entry.groups, true
}

func storeCachedConnectionGroups(key, dbPath string, start time.Time, groups []connectionGroup) {
	size := 128
	for _, g := range groups {
		size += len(g.name) + 256
	}
	if size > 2<<20 {
		return
	}
	cache := &historicalConnectionGroups
	cache.Lock()
	defer cache.Unlock()
	if _, ok := cache.entries[key]; ok {
		return
	}
	for len(cache.order) >= 128 || cache.bytes+size > 16<<20 {
		old := cache.order[0]
		cache.order = cache.order[1:]
		cache.bytes -= cache.entries[old].bytes
		delete(cache.entries, old)
	}
	cache.entries[key] = connectionCacheEntry{start, dbPath, size, groups}
	cache.order = append(cache.order, key)
	cache.bytes += size
}

type fastConnGroup struct {
	name    string
	count   int64
	upU64   uint64
	downU64 uint64
	upBig   *big.Int
	downBig *big.Int
}

func (g *fastConnGroup) add(up, down int64) {
	g.count++
	if up > 0 {
		u := uint64(up)
		if g.upBig != nil {
			g.upBig.Add(g.upBig, new(big.Int).SetUint64(u))
		} else if math.MaxUint64-g.upU64 < u {
			g.upBig = new(big.Int).SetUint64(g.upU64)
			g.upBig.Add(g.upBig, new(big.Int).SetUint64(u))
			g.upU64 = 0
		} else {
			g.upU64 += u
		}
	} else if up < 0 {
		if g.upBig == nil {
			g.upBig = new(big.Int).SetUint64(g.upU64)
			g.upU64 = 0
		}
		g.upBig.Add(g.upBig, big.NewInt(up))
	}
	if down > 0 {
		u := uint64(down)
		if g.downBig != nil {
			g.downBig.Add(g.downBig, new(big.Int).SetUint64(u))
		} else if math.MaxUint64-g.downU64 < u {
			g.downBig = new(big.Int).SetUint64(g.downU64)
			g.downBig.Add(g.downBig, new(big.Int).SetUint64(u))
			g.downU64 = 0
		} else {
			g.downU64 += u
		}
	} else if down < 0 {
		if g.downBig == nil {
			g.downBig = new(big.Int).SetUint64(g.downU64)
			g.downU64 = 0
		}
		g.downBig.Add(g.downBig, big.NewInt(down))
	}
}

func (g *fastConnGroup) toConnectionGroup() connectionGroup {
	up := g.upBig
	if up == nil {
		up = new(big.Int).SetUint64(g.upU64)
	}
	down := g.downBig
	if down == nil {
		down = new(big.Int).SetUint64(g.downU64)
	}
	return connectionGroup{
		name:  g.name,
		count: g.count,
		up:    up,
		down:  down,
		total: new(big.Int).Add(up, down),
	}
}

func validMinSecSuffix(raw string) bool {
	if len(raw) < 19 || raw[13] != ':' || raw[16] != ':' {
		return false
	}
	m1, m2, s1, s2 := raw[14], raw[15], raw[17], raw[18]
	if m1 < '0' || m1 > '5' || m2 < '0' || m2 > '9' || s1 < '0' || s1 > '5' || s2 < '0' || s2 > '9' {
		return false
	}
	return true
}

func (f connectionQuery) scanRangeMultiDim(d *DB, dims []string, start, end time.Time) map[string][]connectionGroup {
	out, _ := f.scanRangeMultiDimWithAudit(d, dims, start, end, false, f.end)
	return out
}

// Single-pass streaming aggregator: scans matching connections once and accumulates
// totals, trend buckets, all requested dimensions, and (optionally) audit insights,
// flow links and temporal matrices simultaneously using fast uint64 accumulators.
func (f connectionQuery) scanRangeMultiDimWithAudit(d *DB, dims []string, start, end time.Time, withAudit bool, auditEnd time.Time) (map[string][]connectionGroup, *connectionAuditBundle) {
	out := make(map[string][]connectionGroup, len(dims))
	var bundle *connectionAuditBundle
	if withAudit {
		bundle = newConnectionAuditBundle(auditEnd)
	}
	if !start.Before(end) || (len(dims) == 0 && !withAudit) {
		return out, bundle
	}
	// Map each unique SQL column we need to scan.
	colIdx := map[string]int{}
	cols := []string{"upload", "download"}
	addCol := func(name string) int {
		if idx, ok := colIdx[name]; ok {
			return idx
		}
		idx := len(cols)
		cols = append(cols, name)
		colIdx[name] = idx
		return idx
	}
	type dimSpec struct {
		dim     string
		kind    int // 0=total, 1=day, 2=hour, 3=unattributed, 4=port, 5=text, 6=ip_version, 7=source_ip_users
		colPos  int
		colPos2 int
		acc     map[string]*fastConnGroup
	}
	specs := make([]dimSpec, len(dims))
	for i, dim := range dims {
		spec := dimSpec{dim: dim, acc: map[string]*fastConnGroup{}}
		switch dim {
		case "":
			spec.kind = 0
		case "day":
			spec.kind = 1
			spec.colPos = addCol("started_at")
		case "hour":
			spec.kind = 2
			spec.colPos = addCol("started_at")
		case "source_ips_unattributed":
			spec.kind = 3
			spec.colPos = addCol("source_ip")
		case "destination_ports":
			spec.kind = 4
			spec.colPos = addCol("destination_port")
		case "ip_versions":
			spec.kind = 6
			spec.colPos = addCol("destination_ip")
		case "source_ip_users":
			spec.kind = 7
			spec.colPos = addCol("source_ip")
			spec.colPos2 = addCol("user_id")
		default:
			spec.kind = 5
			spec.colPos = addCol(connectionDimensions[dim])
		}
		specs[i] = spec
	}
	var aNode, aInbType, aNet, aSrcIP, aDom, aDstIP, aDstPort, aOutType, aOut, aStarted, aClosed int
	if withAudit {
		aNode = addCol("node_id")
		aInbType = addCol("inbound_type")
		aNet = addCol("network")
		aSrcIP = addCol("source_ip")
		aDom = addCol("domain")
		aDstIP = addCol("destination_ip")
		aDstPort = addCol("destination_port")
		aOutType = addCol("outbound_type")
		aOut = addCol("outbound")
		aStarted = addCol("started_at")
		aClosed = addCol("closed_at")
	}
	rows, err := d.Conn().QueryContext(context.Background(), "SELECT "+strings.Join(cols, ",")+connectionRange+f.conditions, f.bounds(start, end)...)
	check(err)
	defer rows.Close()

	var upVal, downVal int64
	strVals := make([]string, len(cols))
	intVals := make([]int64, len(cols))
	ptrs := make([]any, len(cols))
	ptrs[0] = &upVal
	ptrs[1] = &downVal
	for i := 2; i < len(cols); i++ {
		if cols[i] == "destination_port" {
			ptrs[i] = &intVals[i]
		} else {
			ptrs[i] = &strVals[i]
		}
	}
	addTo := func(acc map[string]*fastConnGroup, key string, up, down int64) {
		g := acc[key]
		if g == nil {
			g = &fastConnGroup{name: key}
			acc[key] = g
		}
		g.add(up, down)
	}
	// Cache UTC YYYY-MM-DDTHH prefix -> (dayKey, hourKey) in fixed UTC+8 zone.
	var lastPrefix, lastDayKey, lastHourKey string
	var hourBucketCache map[string][2]string
	var portStrCache map[int64]string
	resolveBucket := func(raw string) (string, string, bool) {
		if !validMinSecSuffix(raw) {
			return "", "", false
		}
		prefix := raw[:13]
		if prefix == lastPrefix {
			return lastDayKey, lastHourKey, true
		}
		if hourBucketCache != nil {
			if pair, ok := hourBucketCache[prefix]; ok {
				lastPrefix, lastDayKey, lastHourKey = prefix, pair[0], pair[1]
				return pair[0], pair[1], true
			}
		}
		ts, parseErr := time.Parse("2006-01-02T15:04:05", raw[:19])
		if parseErr != nil {
			return "", "", false
		}
		loc := ts.UTC().In(trafficZone)
		dayKey := loc.Format("2006-01-02") + "T00:00:00+08:00"
		hourKey := loc.Format("2006-01-02T15") + ":00:00+08:00"
		if hourBucketCache == nil {
			hourBucketCache = make(map[string][2]string, 32)
		}
		hourBucketCache[prefix] = [2]string{dayKey, hourKey}
		lastPrefix, lastDayKey, lastHourKey = prefix, dayKey, hourKey
		return dayKey, hourKey, true
	}

	for rows.Next() {
		check(rows.Scan(ptrs...))
		if withAudit {
			bundle.audit.observeCore(strVals[aInbType], strVals[aNet], strVals[aDstIP], intVals[aDstPort], strVals[aOutType], strVals[aOut], upVal, downVal, strVals[aStarted], strVals[aClosed])
			bundle.flows.observe(strVals[aSrcIP], strVals[aNode], strVals[aOut], strVals[aOutType], strVals[aDom], strVals[aDstIP], upVal, downVal)
			bundle.matrix.observe(strVals[aNode], strVals[aStarted], upVal, downVal)
		}
		for i := range specs {
			sp := &specs[i]
			switch sp.kind {
			case 0:
				addTo(sp.acc, "", upVal, downVal)
			case 1:
				if dayKey, _, ok := resolveBucket(strVals[sp.colPos]); ok {
					addTo(sp.acc, dayKey, upVal, downVal)
				}
			case 2:
				if _, hourKey, ok := resolveBucket(strVals[sp.colPos]); ok {
					addTo(sp.acc, hourKey, upVal, downVal)
				}
			case 3:
				if strVals[sp.colPos] == "" {
					addTo(sp.acc, "", upVal, downVal)
				}
			case 4:
				if p := intVals[sp.colPos]; p > 0 {
					if portStrCache == nil {
						portStrCache = make(map[int64]string, 32)
					}
					ps, ok := portStrCache[p]
					if !ok {
						ps = strconv.FormatInt(p, 10)
						portStrCache[p] = ps
					}
					addTo(sp.acc, ps, upVal, downVal)
				}
			case 5:
				if val := strVals[sp.colPos]; val != "" {
					addTo(sp.acc, val, upVal, downVal)
				}
			case 6:
				if val := strVals[sp.colPos]; val != "" {
					if strings.IndexByte(val, ':') >= 0 {
						addTo(sp.acc, "ipv6", upVal, downVal)
					} else {
						addTo(sp.acc, "ipv4", upVal, downVal)
					}
				}
			case 7:
				if ip, uid := strVals[sp.colPos], strVals[sp.colPos2]; ip != "" && uid != "" {
					addTo(sp.acc, ip+"\x00"+uid, upVal, downVal)
				}
			}
		}
	}
	check(rows.Err())
	for _, sp := range specs {
		slice := make([]connectionGroup, 0, len(sp.acc))
		for _, g := range sp.acc {
			slice = append(slice, g.toConnectionGroup())
		}
		slices.SortFunc(slice, func(a, b connectionGroup) int { return strings.Compare(a.name, b.name) })
		out[sp.dim] = slice
	}
	return out, bundle
}

func mergeGroupSlices(parts ...[]connectionGroup) []connectionGroup {
	var cur iter.Seq[connectionGroup]
	for _, p := range parts {
		if len(p) == 0 {
			continue
		}
		seq := slices.Values(p)
		if cur == nil {
			cur = seq
		} else {
			cur = mergeConnectionGroups(cur, seq)
		}
	}
	if cur == nil {
		return nil
	}
	out := []connectionGroup{}
	for g := range cur {
		out = append(out, g)
	}
	return out
}

func (f connectionQuery) reportAllGroups(d *DB, dims []string, cut time.Time, baseKey string) map[string][]connectionGroup {
	grouped, _ := f.reportAllGroupsWithAudit(d, dims, cut, baseKey, false)
	return grouped
}

func (f connectionQuery) reportAllGroupsWithAudit(d *DB, dims []string, cut time.Time, baseKey string, wantAudit bool) (map[string][]connectionGroup, *connectionAuditBundle) {
	if baseKey == "" {
		return f.scanRangeMultiDimWithAudit(d, dims, f.start, f.end, wantAudit, f.end)
	}
	sealed := make(map[string][]connectionGroup, len(dims))
	var missed []string
	for _, dim := range dims {
		if cached, ok := lookupCachedConnectionGroups(baseKey + "/" + dim); ok {
			sealed[dim] = cached
		} else {
			missed = append(missed, dim)
		}
	}
	var sealedAudit *connectionAuditBundle
	auditCacheHit := false
	if wantAudit {
		if cachedAudit, ok := lookupCachedConnectionAudit(baseKey + "/__audit__"); ok {
			sealedAudit = cachedAudit
			auditCacheHit = true
		}
	}
	needAuditScan := wantAudit && !auditCacheHit
	var scannedAudit *connectionAuditBundle
	if len(missed) > 0 || needAuditScan {
		var scanned map[string][]connectionGroup
		scanned, scannedAudit = f.scanRangeMultiDimWithAudit(d, missed, f.sealedStart, cut, needAuditScan, f.end)
		for _, dim := range missed {
			groups := scanned[dim]
			sealed[dim] = groups
			storeCachedConnectionGroups(baseKey+"/"+dim, f.dbPath, f.sealedStart, groups)
		}
		if needAuditScan && scannedAudit != nil {
			storeCachedConnectionAudit(baseKey+"/__audit__", f.dbPath, f.sealedStart, scannedAudit.sealedCopyWithoutNodeHours())
		}
	}
	var lead, tail map[string][]connectionGroup
	var leadAudit, tailAudit *connectionAuditBundle
	if f.start.Before(f.sealedStart) {
		lead, leadAudit = f.scanRangeMultiDimWithAudit(d, dims, f.start, f.sealedStart, wantAudit, f.end)
	}
	if cut.Before(f.end) {
		tail, tailAudit = f.scanRangeMultiDimWithAudit(d, dims, cut, f.end, wantAudit, f.end)
	}
	out := make(map[string][]connectionGroup, len(dims))
	for _, dim := range dims {
		out[dim] = mergeGroupSlices(lead[dim], sealed[dim], tail[dim])
	}
	if !wantAudit {
		return out, nil
	}
	mergedAudit := newConnectionAuditBundle(f.end)
	mergedAudit.mergeFrom(leadAudit)
	if auditCacheHit {
		mergedAudit.mergeFrom(sealedAudit)
		// Fill the exact 24h node_hourly slice that overlaps the sealed prefix (at most 24h).
		cutoff24h := f.end.UTC().Add(-24 * time.Hour).Truncate(time.Second)
		winStart := cutoff24h
		if winStart.Before(f.sealedStart) {
			winStart = f.sealedStart
		}
		if winStart.Before(cut) {
			scanNodeHourlyWindow(d, f, winStart, cut, mergedAudit.matrix)
		}
	} else {
		mergedAudit.mergeFrom(scannedAudit)
	}
	mergedAudit.mergeFrom(tailAudit)
	return out, mergedAudit
}

func mergeConnectionGroups(earlier, later iter.Seq[connectionGroup]) iter.Seq[connectionGroup] {
	return func(yield func(connectionGroup) bool) {
		next, stop := iter.Pull(earlier)
		defer stop()
		a, ok := next()
		for b := range later {
			for ok && a.name < b.name {
				if !yield(a) {
					return
				}
				a, ok = next()
			}
			if ok && a.name == b.name {
				b.count += a.count
				b.up = new(big.Int).Add(b.up, a.up)
				b.down = new(big.Int).Add(b.down, a.down)
				b.total = new(big.Int).Add(b.up, b.down)
				a, ok = next()
			}
			if !yield(b) {
				return
			}
		}
		for ok {
			if !yield(a) {
				return
			}
			a, ok = next()
		}
	}
}

func (v Views) TrafficConnections(q url.Values) M {
	return v.TrafficConnectionsWithGeo(q, nil)
}

func (v Views) TrafficConnectionsWithGeo(q url.Values, geo *connectionGeo) M {
	f := parseConnectionQuery(q)
	relayNodes, userNames, _ := v.connectionControlMeta()
	f.applyFuzzyQuery(userNames)
	f.applySourceExclusions(relayNodes)
	retentionDays := Traffic{Path: v.Settings.TrafficDB}.readConnectionRetentionDays(v.Settings.connectionRetentionDays())
	f.dbPath = v.Settings.TrafficDB
	f.sealedStart = f.start
	if q.Get("from") == "" || q.Get("from_ts") != "" {
		if aligned := f.start.UTC().Truncate(time.Hour); aligned.Equal(f.start.UTC()) {
			f.sealedStart = f.start
		} else {
			f.sealedStart = aligned.Add(time.Hour)
		}
	}
	if cutoff := connectionCutoff(retentionDays, time.Now()); f.start.Before(cutoff) {
		f.start = cutoff
		if f.start.After(f.end) {
			f.start = f.end
		}
		f.sealedStart = f.start.UTC().Truncate(24 * time.Hour).Add(24 * time.Hour)
	}
	summary := M{}
	for _, key := range defaultConnectionDimensions {
		summary[key] = []M{}
	}
	for _, key := range f.dimensions {
		summary[key] = []M{}
	}
	result := M{"items": []M{}, "total": int64(0), "summary": summary, "summary_totals": M{}, "history_gap": false, "history_gap_nodes": []string{}, "history_gap_details": []M{}, "upload_bytes": "0", "download_bytes": "0", "page": f.page, "page_size": f.size, "retention_days": retentionDays, "from": f.start.UTC().Format(time.RFC3339Nano), "to": f.end.UTC().Format(time.RFC3339Nano), "as_of": now(), "audit_insights": newAuditInsightAccumulator().result(), "flow_links": []M{}, "activity_heatmap": []M{}, "node_hourly": []M{}, "source_ip_regions": []M{}}
	if f.trend != "" {
		result["trend"] = []M{}
	}
	if len(f.dimensions) > 0 {
		result["source_ip_unattributed"] = M{"connections": int64(0), "upload_bytes": "0", "download_bytes": "0"}
	}
	if !exists(v.Settings.TrafficDB) {
		return result
	}
	// Keep the SQLite read transaction strictly bounded to SQL queries so
	// post-processing (Top-N sorting, GeoIP folding, relay annotation) does not
	// hold WAL read marks and starve checkpoints.
	var (
		countryHandled       bool
		countrySrcUserGroups []connectionGroup
		effectiveDims        []string
		wantSrcCountries     bool
		wantDstCountries     bool
		wantSrcASNs          bool
		wantDstASNs          bool
		hasUnattributed      bool
		grouped              map[string][]connectionGroup
		auditBundle          *connectionAuditBundle
		pageRows             []M
	)
	readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
		filterNodes := parseNodeFilter(q)
		endOp := "<"
		if q.Get("to") == "" && q.Get("to_ts") == "" {
			endOp = "<="
		}
		evSQL := "SELECT node_id, occurred_at, reason, missing_estimate FROM connection_gap_events WHERE acknowledged=0 AND occurred_at>=? AND occurred_at" + endOp + "?"
		evArgs := []any{connectionTime(f.start), connectionTime(f.end)}
		if len(filterNodes) > 0 {
			clause, nArgs := nodeSQLIn("node_id", filterNodes)
			evSQL += " AND " + clause
			evArgs = append(evArgs, nArgs...)
		}
		evSQL += " ORDER BY node_id, occurred_at ASC, id ASC"
		type gapAgg struct {
			nodeID  string
			count   int64
			firstAt string
			lastAt  string
			reason  string
			missing int64
		}
		byNode := map[string]*gapAgg{}
		for _, r := range d.Rows(evSQL, evArgs...) {
			id := str(r["node_id"])
			if id == "" {
				continue
			}
			at := str(r["occurred_at"])
			agg := byNode[id]
			if agg == nil {
				agg = &gapAgg{nodeID: id, firstAt: at}
				byNode[id] = agg
			}
			agg.count++
			agg.lastAt = at
			if reason := str(r["reason"]); reason != "" {
				agg.reason = reason
			}
			agg.missing += integer(r["missing_estimate"])
		}
		// Backward compatibility for unarchived timeless cursor rows (e.g. direct SQL fixtures).
		legacySQL := "SELECT node_id FROM connection_cursors WHERE history_gap<>0 AND last_gap_at=''"
		legacyArgs := []any{}
		if len(filterNodes) > 0 {
			clause, nArgs := nodeSQLIn("node_id", filterNodes)
			legacySQL += " AND " + clause
			legacyArgs = append(legacyArgs, nArgs...)
		}
		legacySQL += " ORDER BY node_id"
		for _, r := range d.Rows(legacySQL, legacyArgs...) {
			id := str(r["node_id"])
			if id == "" || byNode[id] != nil {
				continue
			}
			byNode[id] = &gapAgg{nodeID: id, count: 1, reason: gapReasonLegacyUnknown}
		}
		gapNodes := make([]string, 0, len(byNode))
		for id := range byNode {
			gapNodes = append(gapNodes, id)
		}
		slices.Sort(gapNodes)
		gapDetails := make([]M, 0, len(gapNodes))
		for _, id := range gapNodes {
			agg := byNode[id]
			reason := agg.reason
			if reason == "" {
				reason = gapReasonAgentReported
			}
			item := M{
				"node_id":          agg.nodeID,
				"count":            agg.count,
				"reason":           reason,
				"missing_estimate": agg.missing,
			}
			if agg.firstAt != "" {
				item["first_at"] = agg.firstAt
			}
			if agg.lastAt != "" {
				item["last_at"] = agg.lastAt
			}
			gapDetails = append(gapDetails, item)
		}
		result["history_gap"] = len(gapNodes) > 0
		result["history_gap_nodes"] = gapNodes
		result["history_gap_details"] = gapDetails

		if f.sourceCountry != "" || f.destinationCountry != "" || f.sourceASN != "" || f.destinationASN != "" {
			countrySrcUserGroups = v.trafficConnectionsCountryFiltered(d, f, geo, relayNodes, result, summary)
			countryHandled = true
			return
		}

		cut := time.Now().UTC().Truncate(24 * time.Hour)
		if cut.After(f.end) {
			cut = f.end
		}
		baseKey := ""
		if cut.After(f.sealedStart) {
			revisions := d.Rows("SELECT day,revision FROM connection_day_revisions WHERE day BETWEEN ? AND ? ORDER BY day", f.sealedStart.UTC().Format(time.DateOnly), cut.Add(-time.Nanosecond).UTC().Format(time.DateOnly))
			baseKey = digest([]any{v.Settings.TrafficDB, d.Value("SELECT value FROM meta WHERE key='connection-cache-identity'"), revisions, f.conditions, f.bounds(f.sealedStart, cut)})
		}
		allDims := make([]string, 0, len(f.dimensions)+10)
		allDims = append(allDims, f.trend)
		effectiveDims = append([]string(nil), f.dimensions...)
		if len(effectiveDims) > 0 {
			for _, extraDim := range alwaysExtraConnectionDims {
				if !slices.Contains(effectiveDims, extraDim) {
					effectiveDims = append(effectiveDims, extraDim)
					summary[extraDim] = []M{}
				}
			}
		}
		for _, dim := range effectiveDims {
			switch dim {
			case "source_countries":
				wantSrcCountries = true
				if !slices.Contains(allDims, "source_ips") {
					allDims = append(allDims, "source_ips")
				}
			case "destination_countries":
				wantDstCountries = true
				if !slices.Contains(allDims, "destination_ips") {
					allDims = append(allDims, "destination_ips")
				}
			case "source_asns":
				wantSrcASNs = true
				if !slices.Contains(allDims, "source_ips") {
					allDims = append(allDims, "source_ips")
				}
			case "destination_asns":
				wantDstASNs = true
				if !slices.Contains(allDims, "destination_ips") {
					allDims = append(allDims, "destination_ips")
				}
			default:
				if !slices.Contains(allDims, dim) {
					allDims = append(allDims, dim)
				}
			}
		}
		hasUnattributed = slices.Contains(effectiveDims, "source_ips")
		if hasUnattributed {
			allDims = append(allDims, "source_ips_unattributed", "source_ip_users")
		}
		wantFullInsights := (f.includeInsightsSet && f.includeInsights) || (!f.includeInsightsSet && len(f.dimensions) > 0)
		if wantFullInsights && len(f.dimensions) == 0 {
			for _, cardDim := range []string{"source_ips", "domains", "destination_ips", "users"} {
				if !slices.Contains(allDims, cardDim) {
					allDims = append(allDims, cardDim)
				}
			}
		}
		grouped, auditBundle = f.reportAllGroupsWithAudit(d, allDims, cut, baseKey, wantFullInsights)

		args := append(f.bounds(f.start, f.end), f.size, (f.page-1)*f.size)
		pageRows = d.Rows("SELECT *"+connectionRange+f.conditions+" ORDER BY "+f.orderBy+" LIMIT ? OFFSET ?", args...)
	})
	if countryHandled {
		annotateRelayMeta(result, relayNodes)
		annotateUserMeta(result, userNames, foldSourceIPUsers(countrySrcUserGroups, userNames))
		return result
	}

	var total int64
	up, down := new(big.Int), new(big.Int)
	trend := []M{}
	for _, g := range grouped[f.trend] {
		total += g.count
		up.Add(up, g.up)
		down.Add(down, g.down)
		if f.trend != "" {
			p := g.item()
			delete(p, "name")
			p["timestamp"] = g.name
			trend = append(trend, p)
		}
	}
	result["total"] = total
	result["upload_bytes"] = up.String()
	result["download_bytes"] = down.String()
	if f.trend != "" {
		result["trend"] = trend
	}
	primaryDims := make(map[string]bool, len(f.dimensions))
	for _, dim := range f.dimensions {
		primaryDims[dim] = true
	}
	dimLimit := func(dim string) int {
		if primaryDims[dim] {
			return f.rankLimit
		}
		return defaultConnectionRankLimit
	}
	summaryTotals := M{}
	for _, dim := range effectiveDims {
		if dim == "source_countries" || dim == "destination_countries" || dim == "source_asns" || dim == "destination_asns" {
			continue
		}
		groups := grouped[dim]
		summaryTotals[dim] = len(groups)
		top := topConnectionGroups(groups, f.rank, dimLimit(dim))
		items := make([]M, 0, len(top))
		for _, g := range top {
			items = append(items, g.item())
		}
		summary[dim] = items
	}
	geoCache := newGeoLookupCache(geo)
	if wantSrcCountries {
		items, totalCount := foldIPGroupsByCountryWithCache(geo, geoCache, grouped["source_ips"], f.rank, dimLimit("source_countries"))
		summary["source_countries"] = items
		summaryTotals["source_countries"] = totalCount
	}
	if wantDstCountries {
		items, totalCount := foldIPGroupsByCountryWithCache(geo, geoCache, grouped["destination_ips"], f.rank, dimLimit("destination_countries"))
		summary["destination_countries"] = items
		summaryTotals["destination_countries"] = totalCount
	}
	if wantSrcASNs {
		items, totalCount := foldIPGroupsByASNWithCache(geo, geoCache, grouped["source_ips"], f.rank, dimLimit("source_asns"))
		summary["source_asns"] = items
		summaryTotals["source_asns"] = totalCount
	}
	if wantDstASNs {
		items, totalCount := foldIPGroupsByASNWithCache(geo, geoCache, grouped["destination_ips"], f.rank, dimLimit("destination_asns"))
		summary["destination_asns"] = items
		summaryTotals["destination_asns"] = totalCount
	}
	result["summary_totals"] = summaryTotals
	if len(f.dimensions) > 0 {
		result["source_ip_regions"] = foldSourceIPsByRegionWithCache(geo, geoCache, grouped["source_ips"])
	}
	if hasUnattributed {
		for _, g := range grouped["source_ips_unattributed"] {
			item := g.item()
			delete(item, "name")
			result["source_ip_unattributed"] = item
		}
	}
	if auditBundle != nil {
		result["audit_insights"] = auditBundle.audit.resultWithDims(grouped, relayNodes)
		result["flow_links"] = auditBundle.flows.result()
		result["activity_heatmap"] = auditBundle.matrix.heatmapResult()
		result["node_hourly"] = auditBundle.matrix.nodeHourlyResult()
	} else if len(f.dimensions) > 0 {
		result["audit_insights"] = lightweightAuditInsightsFromGroups(grouped, relayNodes)
	}
	items := make([]M, 0, len(pageRows))
	for _, r := range pageRows {
		items = append(items, connectionRowToItem(r))
	}
	result["items"] = items
	annotateRelayMeta(result, relayNodes)
	annotateUserMeta(result, userNames, foldSourceIPUsers(grouped["source_ip_users"], userNames))
	return result
}
