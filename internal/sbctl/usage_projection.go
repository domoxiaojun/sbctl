package sbctl

import (
	"math/big"
	"slices"
	"strings"
)

// A second projection of the same ledger rows. A span belongs to its node
// and user, but is never assigned to an arbitrary calendar day.
type usageProjection struct {
	links map[string]map[string]rawManagedTraffic
	days  map[string]map[string]rawManagedTraffic
}

func addUsage(m map[string]rawManagedTraffic, key string, v rawManagedTraffic) {
	total := m[key]
	if total.Upload == nil {
		total = rawManagedTraffic{new(big.Int), new(big.Int)}
	}
	total.Upload.Add(total.Upload, v.Upload)
	total.Download.Add(total.Download, v.Download)
	m[key] = total
}

func (p *usageProjection) record(uid, node, day string, v rawManagedTraffic) {
	if p == nil || !isManagedUsageID(uid) || (v.Upload.Sign() == 0 && v.Download.Sign() == 0) {
		return
	}
	if p.links[uid] == nil {
		p.links[uid] = map[string]rawManagedTraffic{}
	}
	addUsage(p.links[uid], node, v)
	if day != "" {
		if p.days[uid] == nil {
			p.days[uid] = map[string]rawManagedTraffic{}
		}
		addUsage(p.days[uid], day, v)
	}
}

func (p *usageProjection) response(rows []M) M {
	links, daily := []M{}, []M{}
	days := map[string]rawManagedTraffic{}
	for _, row := range rows {
		uid := str(row["user_id"])
		for node, v := range p.links[uid] {
			links = append(links, M{"user_id": uid, "node_id": node, "upload_bytes": v.Upload.String(), "download_bytes": v.Download.String()})
		}
		mergeManagedUserTotals(days, p.days[uid])
	}
	slices.SortFunc(links, func(a, b M) int {
		if c := strings.Compare(str(a["user_id"]), str(b["user_id"])); c != 0 {
			return c
		}
		return strings.Compare(str(a["node_id"]), str(b["node_id"]))
	})
	out := M{"links": links, "unassigned_upload_bytes": "0", "unassigned_download_bytes": "0"}
	for day, v := range days {
		if day == "span" {
			out["unassigned_upload_bytes"] = v.Upload.String()
			out["unassigned_download_bytes"] = v.Download.String()
			continue
		}
		daily = append(daily, M{"day": day, "upload_bytes": v.Upload.String(), "download_bytes": v.Download.String()})
	}
	slices.SortFunc(daily, func(a, b M) int { return strings.Compare(str(a["day"]), str(b["day"])) })
	out["daily"] = daily
	return out
}
