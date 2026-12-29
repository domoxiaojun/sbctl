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
	"time"
)

var connectionDimensions = map[string]string{"domains": "domain", "destinations": "destination", "outbounds": "outbound", "rules": "rule", "inbounds": "inbound_tag", "protocols": "inbound_type", "networks": "network", "nodes": "node_id", "destination_ips": "destination_ip", "source_ips": "source_ip", "destination_ports": "destination_port"}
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
	exact := connectionChoice(q, "match", "contains", "contains", "exact") == "exact"
	for _, filter := range []struct {
		key, col string
		exact    bool
	}{{"node", "node_id", true}, {"protocol", "inbound_type", true}, {"network", "network", true}, {"outbound_type", "outbound_type", true}, {"inbound", "inbound_tag", false}, {"outbound", "outbound", false}, {"domain", "domain", false}, {"destination", "destination", false}, {"rule", "rule", false}, {"source", "source", false}} {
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
