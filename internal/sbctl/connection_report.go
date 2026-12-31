package sbctl

import (
	"context"
	"iter"
	"math"
	"math/big"
	"net/netip"
	"net/url"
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
	"destination_ports": "destination_port", "ip_versions": "",
	"source_countries": "", "destination_countries": "",
	"source_asns": "", "destination_asns": "",
}
var defaultConnectionDimensions = []string{"domains", "destinations", "outbounds", "rules"}

type connectionQuery struct {
	start, end           time.Time
	sealedStart          time.Time
	dbPath               string
	page, size           int
	rank, trend, orderBy string
	sortMetric           string
	dimensions           []string
	conditions           string
	args                 []any
	sourceCountry        string
	destinationCountry   string
	sourceASN            string
	destinationASN       string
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
	f.start, f.end = trafficDates(q)
	if f.start.IsZero() {
		f.end = time.Now().UTC()
		f.start = f.end.Add(-24 * time.Hour)
	}
	if f.end.Sub(f.start) > 90*24*time.Hour {
		fail("DATE_RANGE_INVALID", "连接明细最多查询 90 天", 422)
	}
	f.size = connectionPageNumber(q, "page_size", 100, 500)
	f.page = connectionPageNumber(q, "page", 1, math.MaxInt/f.size)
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
		validIdentity(uid)
		f.conditions += " AND user_id=?"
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
		pat := "%" + strings.NewReplacer("\\", "\\\\", "%", "\\%", "_", "\\_").Replace(val) + "%"
		f.conditions += " AND (domain LIKE ? ESCAPE '\\' OR destination LIKE ? ESCAPE '\\' OR destination_ip LIKE ? ESCAPE '\\' OR source_ip LIKE ? ESCAPE '\\' OR inbound_tag LIKE ? ESCAPE '\\' OR outbound LIKE ? ESCAPE '\\' OR rule LIKE ? ESCAPE '\\')"
		f.args = append(f.args, pat, pat, pat, pat, pat, pat, pat)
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
			fail("INVALID_REQUEST", "排除 L4 转发参数无效", 422)
		}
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

	return f
}

func (f connectionQuery) bounds(start, end time.Time) []any {
	return append([]any{connectionTime(start), connectionTime(end)}, f.args...)
}

const connectionRange = " FROM connections WHERE started_at>=? AND started_at<?"

// Each 21-bit limb remains within SQLite's exact signed integer SUM for up to four trillion rows per group.
const summedCounters = `count(*), coalesce(sum(upload&2097151),0),coalesce(sum((upload>>21)&2097151),0),coalesce(sum(upload>>42),0),coalesce(sum(download&2097151),0),coalesce(sum((download>>21)&2097151),0),coalesce(sum(download>>42),0)`

type connectionGroup struct {
	name            string
	count           int64
	up, down, total *big.Int
}

func joinCounter(lo, mid, hi int64) *big.Int {
	n := big.NewInt(hi)
	n.Lsh(n, 21)
	n.Add(n, big.NewInt(mid))
	n.Lsh(n, 21)
	return n.Add(n, big.NewInt(lo))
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

func (f connectionQuery) groups(d *DB, dim string, start, end time.Time) iter.Seq[connectionGroup] {
	return func(yield func(connectionGroup) bool) {
		if !start.Before(end) {
			return
		}
		expr := connectionDimensions[dim]
		extra := ""
		groupBy := " GROUP BY 1 ORDER BY 1"
		switch dim {
		case "":
			expr = "''"
			groupBy = ""
		case "day", "hour":
			pattern := "%Y-%m-%dT00:00:00+08:00"
			if dim == "hour" {
				pattern = "%Y-%m-%dT%H:00:00+08:00"
			}
			expr = "strftime('" + pattern + "',substr(started_at,1,19),'+8 hours')"
		case "source_ips_unattributed":
			expr = "''"
			groupBy = ""
			extra = " AND source_ip=''"
		case "destination_ports":
			extra = " AND destination_port>0"
			expr = "CAST(destination_port AS TEXT)"
		default:
			extra = " AND " + expr + "<>''"
		}
		var last string
		emitted := false
		// Most reports fit in SQLite's integer sum. Retry any overflowing group on exact limbs within the same read snapshot.
		for _, wide := range []bool{false, true} {
			columns := "count(*),coalesce(sum(upload),0),coalesce(sum(download),0)"
			if wide {
				columns = summedCounters
			}
			rows, err := d.conn.QueryContext(context.Background(), "SELECT "+expr+","+columns+connectionRange+f.conditions+extra+groupBy, f.bounds(start, end)...)
			if err == nil {
				func() {
					defer rows.Close()
					for rows.Next() {
						var n connectionGroup
						var upLo, upMid, upHi, downLo, downMid, downHi int64
						if wide {
							check(rows.Scan(&n.name, &n.count, &upLo, &upMid, &upHi, &downLo, &downMid, &downHi))
							if emitted && n.name <= last {
								continue
							}
							n.up, n.down = joinCounter(upLo, upMid, upHi), joinCounter(downLo, downMid, downHi)
						} else {
							check(rows.Scan(&n.name, &n.count, &upLo, &downLo))
							n.up, n.down = big.NewInt(upLo), big.NewInt(downLo)
						}
						n.total = new(big.Int).Add(n.up, n.down)
						last, emitted = n.name, true
						if !yield(n) {
							return
						}
					}
					err = rows.Err()
				}()
			}
			if err == nil {
				return
			}
			if wide || !strings.Contains(err.Error(), "integer overflow") {
				check(err)
			}
		}

	}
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

func purgeCachedConnectionGroups(path string, cutoff time.Time) {
	cache := &historicalConnectionGroups
	cache.Lock()
	defer cache.Unlock()
	cache.order = slices.DeleteFunc(cache.order, func(key string) bool {
		entry := cache.entries[key]
		if entry.dbPath != path || !entry.start.Before(cutoff) {
			return false
		}
		cache.bytes -= entry.bytes
		delete(cache.entries, key)
		return true
	})
}
func cachedConnectionGroups(key, dbPath string, start time.Time, source iter.Seq[connectionGroup]) iter.Seq[connectionGroup] {
	return func(yield func(connectionGroup) bool) {
		cache := &historicalConnectionGroups
		cache.Lock()
		entry, found := cache.entries[key]
		cache.Unlock()
		if found {
			for _, g := range entry.groups {
				if !yield(g) {
					return
				}
			}
			return
		}
		saved := []connectionGroup{}
		size := 128
		for g := range source {
			size += len(g.name) + 256
			if size <= 2<<20 {
				saved = append(saved, g)
			} else {
				saved = nil
			}
			if !yield(g) {
				return
			}
		}
		if size > 2<<20 {
			return
		}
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
		cache.entries[key] = connectionCacheEntry{start, dbPath, size, saved}
		cache.order = append(cache.order, key)
		cache.bytes += size
	}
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

// Single-pass streaming aggregator: scans matching connections once and accumulates
// totals, trend buckets, and all requested dimensions simultaneously using arbitrary-precision big.Int.
func (f connectionQuery) scanRangeMultiDim(d *DB, dims []string, start, end time.Time) map[string][]connectionGroup {
	out := make(map[string][]connectionGroup, len(dims))
	if !start.Before(end) || len(dims) == 0 {
		return out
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
		dim    string
		kind   int // 0=total, 1=day, 2=hour, 3=unattributed, 4=port, 5=text
		colPos int
		acc    map[string]*connectionGroup
	}
	specs := make([]dimSpec, len(dims))
	for i, dim := range dims {
		spec := dimSpec{dim: dim, acc: map[string]*connectionGroup{}}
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
		default:
			spec.kind = 5
			spec.colPos = addCol(connectionDimensions[dim])
		}
		specs[i] = spec
	}
	rows, err := d.conn.QueryContext(context.Background(), "SELECT "+strings.Join(cols, ",")+connectionRange+f.conditions, f.bounds(start, end)...)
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
	addTo := func(acc map[string]*connectionGroup, key string, up, down int64) {
		g := acc[key]
		if g == nil {
			g = &connectionGroup{name: key, up: new(big.Int), down: new(big.Int)}
			acc[key] = g
		}
		g.count++
		if up != 0 {
			g.up.Add(g.up, big.NewInt(up))
		}
		if down != 0 {
			g.down.Add(g.down, big.NewInt(down))
		}
	}
	for rows.Next() {
		check(rows.Scan(ptrs...))
		for i := range specs {
			sp := &specs[i]
			switch sp.kind {
			case 0:
				addTo(sp.acc, "", upVal, downVal)
			case 1, 2:
				raw := strVals[sp.colPos]
				if len(raw) >= 19 {
					if ts, parseErr := time.Parse("2006-01-02T15:04:05", raw[:19]); parseErr == nil {
						loc := ts.UTC().In(trafficZone)
						var key string
						if sp.kind == 1 {
							key = loc.Format("2006-01-02") + "T00:00:00+08:00"
						} else {
							key = loc.Format("2006-01-02T15") + ":00:00+08:00"
						}
						addTo(sp.acc, key, upVal, downVal)
					}
				}
			case 3:
				if strVals[sp.colPos] == "" {
					addTo(sp.acc, "", upVal, downVal)
				}
			case 4:
				if p := intVals[sp.colPos]; p > 0 {
					addTo(sp.acc, strconv.FormatInt(p, 10), upVal, downVal)
				}
			case 5:
				if val := strVals[sp.colPos]; val != "" {
					addTo(sp.acc, val, upVal, downVal)
				}
			case 6:
				if val := strVals[sp.colPos]; val != "" {
					if strings.Contains(val, ":") {
						addTo(sp.acc, "ipv6", upVal, downVal)
					} else {
						addTo(sp.acc, "ipv4", upVal, downVal)
					}
				}
			}
		}
	}
	check(rows.Err())
	for _, sp := range specs {
		slice := make([]connectionGroup, 0, len(sp.acc))
		for _, g := range sp.acc {
			g.total = new(big.Int).Add(g.up, g.down)
			slice = append(slice, *g)
		}
		slices.SortFunc(slice, func(a, b connectionGroup) int { return strings.Compare(a.name, b.name) })
		out[sp.dim] = slice
	}
	return out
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
	if baseKey == "" {
		return f.scanRangeMultiDim(d, dims, f.start, f.end)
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
	if len(missed) > 0 {
		scanned := f.scanRangeMultiDim(d, missed, f.sealedStart, cut)
		for _, dim := range missed {
			groups := scanned[dim]
			sealed[dim] = groups
			storeCachedConnectionGroups(baseKey+"/"+dim, f.dbPath, f.sealedStart, groups)
		}
	}
	var lead, tail map[string][]connectionGroup
	if f.start.Before(f.sealedStart) {
		lead = f.scanRangeMultiDim(d, dims, f.start, f.sealedStart)
	}
	if cut.Before(f.end) {
		tail = f.scanRangeMultiDim(d, dims, cut, f.end)
	}
	out := make(map[string][]connectionGroup, len(dims))
	for _, dim := range dims {
		out[dim] = mergeGroupSlices(lead[dim], sealed[dim], tail[dim])
	}
	return out
}

func (f connectionQuery) reportGroups(d *DB, dim string, cut time.Time, baseKey string) iter.Seq[connectionGroup] {
	if baseKey == "" {
		return f.groups(d, dim, f.start, f.end)
	}
	sealed := cachedConnectionGroups(baseKey+"/"+dim, f.dbPath, f.sealedStart, f.groups(d, dim, f.sealedStart, cut))
	if f.start.Before(f.sealedStart) {
		sealed = mergeConnectionGroups(f.groups(d, dim, f.start, f.sealedStart), sealed)
	}
	if !cut.Before(f.end) {
		return sealed
	}
	return mergeConnectionGroups(sealed, f.groups(d, dim, cut, f.end))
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
	retentionDays := Traffic{Path: v.Settings.TrafficDB}.readConnectionRetentionDays(v.Settings.connectionRetentionDays())
	f.dbPath = v.Settings.TrafficDB
	f.sealedStart = f.start
	if q.Get("from") == "" {
		f.sealedStart = f.start.UTC().Truncate(time.Hour).Add(time.Hour)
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
	result := M{"items": []M{}, "total": int64(0), "summary": summary, "history_gap": false, "history_gap_nodes": []string{}, "upload_bytes": "0", "download_bytes": "0", "page": f.page, "page_size": f.size, "retention_days": retentionDays, "from": f.start.UTC().Format(time.RFC3339Nano), "to": f.end.UTC().Format(time.RFC3339Nano), "as_of": now(), "audit_insights": newAuditInsightAccumulator().result()}
	if f.trend != "" {
		result["trend"] = []M{}
	}
	if slices.Contains(f.dimensions, "source_ips") {
		result["source_ip_unattributed"] = M{"connections": int64(0), "upload_bytes": "0", "download_bytes": "0"}
	}
	if !exists(v.Settings.TrafficDB) {
		return result
	}
	readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
		gapSQL := "SELECT node_id FROM connection_cursors WHERE history_gap<>0"
		gapArgs := []any{}
		if filterNodes := parseNodeFilter(q); len(filterNodes) > 0 {
			clause, nArgs := nodeSQLIn("node_id", filterNodes)
			gapSQL += " AND " + clause
			gapArgs = append(gapArgs, nArgs...)
		}
		gapSQL += " ORDER BY node_id"
		gapNodes := []string{}
		for _, r := range d.Rows(gapSQL, gapArgs...) {
			if id := str(r["node_id"]); id != "" {
				gapNodes = append(gapNodes, id)
			}
		}
		result["history_gap"] = len(gapNodes) > 0
		result["history_gap_nodes"] = gapNodes

		if f.sourceCountry != "" || f.destinationCountry != "" || f.sourceASN != "" || f.destinationASN != "" {
			v.trafficConnectionsCountryFiltered(d, f, geo, result, summary)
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
		allDims := make([]string, 0, len(f.dimensions)+6)
		allDims = append(allDims, f.trend)
		effectiveDims := append([]string(nil), f.dimensions...)
		if len(effectiveDims) > 0 {
			for _, extraDim := range []string{"outbound_types", "destination_ports", "source_countries", "destination_countries", "source_asns", "destination_asns"} {
				if !slices.Contains(effectiveDims, extraDim) {
					effectiveDims = append(effectiveDims, extraDim)
					summary[extraDim] = []M{}
				}
			}
		}
		wantSrcCountries := false
		wantDstCountries := false
		wantSrcASNs := false
		wantDstASNs := false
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
		hasUnattributed := slices.Contains(f.dimensions, "source_ips")
		if hasUnattributed {
			allDims = append(allDims, "source_ips_unattributed")
		}
		grouped := f.reportAllGroups(d, allDims, cut, baseKey)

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
		for _, dim := range effectiveDims {
			if dim == "source_countries" || dim == "destination_countries" || dim == "source_asns" || dim == "destination_asns" {
				continue
			}
			top := make([]connectionGroup, 0, 20)
			for _, g := range grouped[dim] {
				if len(top) == 20 && !g.better(top[19], f.rank) {
					continue
				}
				i := len(top)
				for i > 0 && g.better(top[i-1], f.rank) {
					i--
				}
				top = slices.Insert(top, i, g)
				if len(top) > 20 {
					top = top[:20]
				}
			}
			items := make([]M, 0, len(top))
			for _, g := range top {
				items = append(items, g.item())
			}
			summary[dim] = items
		}
		if wantSrcCountries {
			summary["source_countries"] = foldIPGroupsByCountry(geo, grouped["source_ips"], f.rank)
		}
		if wantDstCountries {
			summary["destination_countries"] = foldIPGroupsByCountry(geo, grouped["destination_ips"], f.rank)
		}
		if wantSrcASNs {
			summary["source_asns"] = foldIPGroupsByASN(geo, grouped["source_ips"], f.rank)
		}
		if wantDstASNs {
			summary["destination_asns"] = foldIPGroupsByASN(geo, grouped["destination_ips"], f.rank)
		}
		if hasUnattributed {
			for _, g := range grouped["source_ips_unattributed"] {
				item := g.item()
				delete(item, "name")
				result["source_ip_unattributed"] = item
			}
		}
		result["audit_insights"] = computeConnectionAuditInsights(d, f)
		args := append(f.bounds(f.start, f.end), f.size, (f.page-1)*f.size)
		pageRange := connectionRange
		if f.sortMetric != "started_at" && f.conditions == "" && f.end.Sub(f.start) >= 30*24*time.Hour && (f.page-1)*f.size < 4096 {
			// A month's unfiltered leaderboard can stream its first pages from the byte index without sorting all matching connections.
			pageRange = " FROM connections INDEXED BY traffic_connections_" + f.sortMetric + "_sort WHERE started_at>=? AND started_at<?"
		}
		rows := d.Rows("SELECT *"+pageRange+f.conditions+" ORDER BY "+f.orderBy+" LIMIT ? OFFSET ?", args...)
		items := make([]M, 0, len(rows))
		for _, r := range rows {
			items = append(items, connectionRowToItem(r))
		}
		result["items"] = items
	})
	return result
}
