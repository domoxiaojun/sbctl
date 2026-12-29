package sbctl

import "net/netip"

type ipLocationRequest struct {
	Addresses []string `json:"addresses"`
}

func (g *connectionGeo) lookup(addr netip.Addr) ipLocation {
	if g == nil {
		return ipLocation{}
	}
	g.mu.RLock()
	defer g.mu.RUnlock()
	return g.lookupLocked(addr)
}

func (g *connectionGeo) lookupLocked(addr netip.Addr) ipLocation {
	return chooseIPLocation(addr, func(a netip.Addr) ipLocation { return readMMDB(g.world, a) }, func(a netip.Addr) ipLocation {
		db, x := g.china6, g.x6
		if a.Is4() {
			db, x = g.china4, g.x4
		}
		if x != nil {
			return x.lookup(a)
		}
		return readIPDB(db, a)
	})
}

// Results are positional so an IP never becomes an object key. Never resolve a hostname.
func (g *connectionGeo) batch(req ipLocationRequest) M {
	if len(req.Addresses) == 0 || len(req.Addresses) > 100 {
		fail("INVALID_REQUEST", "每批需提供 1 至 100 个 IP 地址", 422)
	}
	seen := map[netip.Addr]M{}
	items := make([]M, 0, len(req.Addresses))
	for _, raw := range req.Addresses {
		if len(raw) > 128 {
			fail("INVALID_REQUEST", "地址过长", 422)
		}
		addr := connectionIP(raw)
		if row, ok := seen[addr]; ok {
			items = append(items, row)
			continue
		}
		row := M{"state": "unknown"}
		switch {
		case !addr.IsValid():
			row["state"] = "invalid"
		case !publicGeoIP(addr):
			row["state"] = "non_public"
		case g == nil:
			row["state"] = "not_configured"
		default:
			if geo := g.lookup(addr).response(); geo != nil {
				row["state"] = "found"
				row["geo"] = geo
			}
		}
		seen[addr] = row
		items = append(items, row)
	}
	return M{"items": items}
}
