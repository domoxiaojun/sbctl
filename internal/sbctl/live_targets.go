package sbctl

import (
	"math"
	"math/big"
	"net/netip"
	"sort"
	"strings"
)

// The node groups all its active connections before limiting the transmitted candidates.
type liveTarget struct {
	Name     string `json:"name"`
	Active   int64  `json:"active_connections"`
	Up       int64  `json:"upload_bps"`
	Down     int64  `json:"download_bps"`
	Upload   string `json:"upload_bytes"`
	Download string `json:"download_bytes"`
	Geo      M      `json:"geo,omitempty"`
}
type nodeLiveTargets struct {
	Domains           []liveTarget `json:"domains"`
	IPs               []liveTarget `json:"ips"`
	DomainCount       int          `json:"domain_count"`
	IPCount           int          `json:"ip_count"`
	DomainConnections int          `json:"domain_connections"`
	IPConnections     int          `json:"ip_connections"`
	WindowMS          int          `json:"rate_window_ms"`
}

func (t *nodeLiveTargets) valid(active int) bool {
	if t.DomainConnections < 0 || t.IPConnections < 0 || t.DomainConnections > active || t.IPConnections > active || t.WindowMS < 0 || t.WindowMS > 30000 || t.WindowMS > 0 && t.WindowMS < 200 {
		return false
	}
	for _, dim := range []struct {
		rows               []liveTarget
		count, connections int
		ip                 bool
	}{{t.Domains, t.DomainCount, t.DomainConnections, false}, {t.IPs, t.IPCount, t.IPConnections, true}} {
		if dim.count > dim.connections || len(dim.rows) != min(dim.count, 100) {
			return false
		}
		seen := make(map[string]bool, len(dim.rows))
		var covered int64
		for i := range dim.rows {
			r := &dim.rows[i]
			if dim.ip {
				a, e := netip.ParseAddr(r.Name)
				if e != nil {
					return false
				}
				r.Name = a.Unmap().String()
			} else {
				r.Name = strings.ToLower(strings.TrimSuffix(r.Name, "."))
			}
			if r.Name == "" || len(r.Name) > 253 || seen[r.Name] || r.Active < 1 || r.Active > int64(dim.connections)-covered || r.Up < 0 || r.Down < 0 {
				return false
			}
			seen[r.Name] = true
			covered += r.Active
			if err := Attempt(func() { counter(r.Upload); counter(r.Download) }); err != nil {
				return false
			}
		}
		if dim.count == len(dim.rows) && covered != int64(dim.connections) {
			return false
		}
	}
	return true
}

type targetTotals struct {
	liveTarget
	uploaded, downloaded, total big.Int
}

func addRate(a, b int64) int64 {
	if b > math.MaxInt64-a {
		return math.MaxInt64
	}
	return a + b
}
func addTargets(groups map[string]*targetTotals, rows []liveTarget, measured bool) {
	for _, r := range rows {
		t := groups[r.Name]
		if t == nil {
			t = &targetTotals{liveTarget: liveTarget{Name: r.Name}}
			groups[r.Name] = t
		}
		t.Active = addRate(t.Active, r.Active)
		if measured {
			t.Up = addRate(t.Up, r.Up)
			t.Down = addRate(t.Down, r.Down)
		}
		t.uploaded.Add(&t.uploaded, bytesInt(r.Upload))
		t.downloaded.Add(&t.downloaded, bytesInt(r.Download))
	}
}
func rankedTargets(groups map[string]*targetTotals) []liveTarget {
	all := make([]*targetTotals, 0, len(groups))
	for _, r := range groups {
		r.total.Add(&r.uploaded, &r.downloaded)
		all = append(all, r)
	}
	sort.Slice(all, func(i, j int) bool {
		a, b := all[i], all[j]
		aRate, bRate := uint64(a.Up)+uint64(a.Down), uint64(b.Up)+uint64(b.Down)
		if aRate != bRate {
			return aRate > bRate
		}
		cmp := a.total.Cmp(&b.total)
		if cmp != 0 {
			return cmp > 0
		}
		return a.Name < b.Name
	})
	limit := min(100, len(all))
	result := make([]liveTarget, 0, limit)
	for _, r := range all[:limit] {
		r.Upload = r.uploaded.String()
		r.Download = r.downloaded.String()
		result = append(result, r.liveTarget)
	}
	return result
}
func mergeLiveRanks(values []*nodeLiveTargets) M {
	domains, ips := map[string]*targetTotals{}, map[string]*targetTotals{}
	rates, truncated, cutDomains, cutIPs, domainConns, ipConns := 0, 0, 0, 0, 0, 0
	for _, v := range values {
		hasRate := v.WindowMS > 0
		if hasRate {
			rates++
		}
		if v.DomainCount > len(v.Domains) {
			cutDomains++
		}
		if v.IPCount > len(v.IPs) {
			cutIPs++
		}
		if v.DomainCount > len(v.Domains) || v.IPCount > len(v.IPs) {
			truncated++
		}
		domainConns += v.DomainConnections
		ipConns += v.IPConnections
		addTargets(domains, v.Domains, hasRate)
		addTargets(ips, v.IPs, hasRate)
	}
	return M{"sampled_nodes": len(values), "rate_nodes": rates, "truncated_nodes": truncated, "domain_truncated_nodes": cutDomains, "ip_truncated_nodes": cutIPs, "domain_connections": domainConns, "ip_connections": ipConns, "domains": rankedTargets(domains), "destination_ips": rankedTargets(ips)}
}
