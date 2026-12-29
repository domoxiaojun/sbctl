package sbctl

import (
	"context"
	"iter"
	"math"
	"math/big"
	"slices"
	"strconv"
	"strings"
	"time"
)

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
		default:
			spec.kind = 5
			spec.colPos = addCol(connectionDimensions[dim])
		}
		specs[i] = spec
	}
	rows, err := d.conn.QueryContext(context.Background(), "SELECT "+strings.Join(cols, ",")+connectionRange+f.conditions, f.bounds(start, end)...)
	check(err)
	defer rows.Close()

	type fastGroup struct {
		name           string
		count          int64
		upLo, downLo   uint64
		upBig, downBig *big.Int
		useBig         bool
	}
	fastAccs := make([]map[string]*fastGroup, len(specs))
	for i := range specs {
		fastAccs[i] = map[string]*fastGroup{}
	}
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
	addFast := func(acc map[string]*fastGroup, key string, up, down int64) {
		g := acc[key]
		if g == nil {
			g = &fastGroup{name: key}
			acc[key] = g
		}
		g.count++
		if !g.useBig {
			if up >= 0 && down >= 0 {
				u, d := uint64(up), uint64(down)
				if u <= math.MaxUint64-g.upLo && d <= math.MaxUint64-g.downLo {
					g.upLo += u
					g.downLo += d
					return
				}
			}
			g.useBig = true
			g.upBig = new(big.Int).SetUint64(g.upLo)
			g.downBig = new(big.Int).SetUint64(g.downLo)
		}
		if up != 0 {
			g.upBig.Add(g.upBig, big.NewInt(up))
		}
		if down != 0 {
			g.downBig.Add(g.downBig, big.NewInt(down))
		}
	}
	dayBucketCache := map[string]string{}
	hourBucketCache := map[string]string{}
	for rows.Next() {
		check(rows.Scan(ptrs...))
		for i := range specs {
			sp := &specs[i]
			switch sp.kind {
			case 0:
				addFast(fastAccs[i], "", upVal, downVal)
			case 1, 2:
				raw := strVals[sp.colPos]
				if len(raw) >= 13 {
					prefix := raw[:13]
					cache := hourBucketCache
					if sp.kind == 1 {
						cache = dayBucketCache
					}
					key, ok := cache[prefix]
					if !ok && len(raw) >= 19 {
						if ts, parseErr := time.Parse("2006-01-02T15:04:05", raw[:19]); parseErr == nil {
							loc := ts.UTC().In(trafficZone)
							dayBucketCache[prefix] = loc.Format("2006-01-02") + "T00:00:00+08:00"
							hourBucketCache[prefix] = loc.Format("2006-01-02T15") + ":00:00+08:00"
							key = cache[prefix]
							ok = true
						}
					}
					if ok {
						addFast(fastAccs[i], key, upVal, downVal)
					}
				}
			case 3:
				if strVals[sp.colPos] == "" {
					addFast(fastAccs[i], "", upVal, downVal)
				}
			case 4:
				if p := intVals[sp.colPos]; p > 0 {
					addFast(fastAccs[i], strconv.FormatInt(p, 10), upVal, downVal)
				}
			case 5:
				if val := strVals[sp.colPos]; val != "" {
					addFast(fastAccs[i], val, upVal, downVal)
				}
			}
		}
	}
	check(rows.Err())
	for i, sp := range specs {
		acc := fastAccs[i]
		slice := make([]connectionGroup, 0, len(acc))
		for _, g := range acc {
			var up, down *big.Int
			if g.useBig {
				up, down = g.upBig, g.downBig
			} else {
				up = new(big.Int).SetUint64(g.upLo)
				down = new(big.Int).SetUint64(g.downLo)
			}
			slice = append(slice, connectionGroup{
				name:  g.name,
				count: g.count,
				up:    up,
				down:  down,
				total: new(big.Int).Add(up, down),
			})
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
