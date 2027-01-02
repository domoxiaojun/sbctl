package sbctl

import (
	"net/url"
	"sbctl/internal/traffic"
	"time"
)

const maxHostInterfaceInterval = traffic.MaxHostInterfaceInterval

type hostInterfaceSample = traffic.HostInterfaceSample
type interfaceDelta = traffic.InterfaceDelta

func validInterfaceName(name string) bool                   { return traffic.ValidInterfaceName(name) }
func interfaceCounter(value string) (uint64, bool)          { return traffic.InterfaceCounter(value) }
func addInterfaceBytes(before any, delta uint64) string     { return traffic.AddInterfaceBytes(before, delta) }
func interfaceStamp(ns any) any                             { return traffic.InterfaceStamp(ns) }
func parseHostInterfaceSample(raw any, received time.Time) (hostInterfaceSample, uint64, uint64, bool) {
	return traffic.ParseHostInterfaceSample(raw, received)
}

func receiveHostInterfaceTx(d *DB, node string, s hostInterfaceSample, rx, tx uint64, received time.Time) string {
	return traffic.ReceiveHostInterfaceTx(d, node, s, rx, tx, received)
}

func (t Traffic) receiveHostInterface(node string, raw any, received time.Time) string {
	s, rx, tx, ok := parseHostInterfaceSample(raw, received)
	if !ok {
		return "invalid"
	}
	status := "recorded"
	if err := Attempt(func() {
		transaction(t.Path, true, func(d *DB) {
			status = traffic.ReceiveHostInterfaceTx(d, node, s, rx, tx, received)
		})
	}); err != nil {
		return "storage_error"
	}
	return status
}

func (v Views) hostInterface(q url.Values, at time.Time) M {
	node := q.Get("node")
	validIdentity(node)
	name := q.Get("interface")
	if name != "" && !validInterfaceName(name) {
		fail("INVALID_REQUEST", "网卡名称无效", 422)
	}
	resetDay := 1
	tzName := "Asia/Singapore"
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT coalesce(b.reset_day,1) AS reset_day,coalesce(NULLIF(b.cycle_timezone,''),'Asia/Singapore') AS cycle_timezone FROM nodes n LEFT JOIN node_billing b ON n.id=b.node_id WHERE n.id=?", node)
		if row == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		resetDay = int(integer(row["reset_day"]))
		tzName = str(row["cycle_timezone"])
	})
	loc, locErr := cachedLocation(tzName)
	if locErr != nil {
		loc = trafficZone
	}
	cycle, end := billingCycleWindowIn(at, resetDay, loc)
	startDay := cycle.Format(time.DateOnly)
	// Only the billing labels use loc. The persisted history keys are UTC+8.
	firstDay := cycle.In(trafficZone).Format(time.DateOnly)
	today := at.In(trafficZone).Format(time.DateOnly)
	hf, ht := firstDay, today
	if from, to := trafficDates(q); !from.IsZero() {
		hf, ht = from.Format(time.DateOnly), to.AddDate(0, 0, -1).Format(time.DateOnly)
	}
	out := M{"node_id": node, "source": "host_interface", "interfaces": []string{}, "selected_interface": nil, "active_interface": nil, "state": "unavailable", "sampled_at": nil, "received_at": nil, "observed_from": nil, "observed_rx_bytes": nil, "observed_tx_bytes": nil, "rx_bps": nil, "tx_bps": nil, "sample_count": 0, "gap_count": 0, "last_gap_at": nil, "last_gap_reason": nil, "cycle_from": startDay, "cycle_to": end.AddDate(0, 0, -1).Format(time.DateOnly), "reset_day": resetDay, "cycle_rx_bytes": nil, "cycle_tx_bytes": nil, "cycle_coverage": "unavailable", "cycle_covered_seconds": 0, "cycle_elapsed_seconds": at.Sub(cycle).Seconds(), "history_from": hf, "history_to": ht, "days": []M{}}
	if name != "" {
		out["selected_interface"] = name
	}
	if !exists(v.Settings.TrafficDB) {
		return out
	}
	readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
		rows := d.Rows("SELECT * FROM host_interfaces WHERE node_id=? ORDER BY sampled_ns DESC,name", node)
		if len(rows) == 0 {
			return
		}
		active := str(rows[0]["name"])
		if name == "" {
			name = active
		}
		out["selected_interface"] = name
		out["active_interface"] = active
		var selected M
		names := make([]string, 0, len(rows))
		for _, r := range rows {
			names = append(names, str(r["name"]))
			if r["name"] == name {
				selected = r
			}
		}
		out["interfaces"] = names
		if selected == nil {
			return
		}
		last := integer(selected["sampled_ns"])
		out["sampled_at"] = interfaceStamp(last)
		out["received_at"] = interfaceStamp(selected["received_ns"])
		out["observed_from"] = interfaceStamp(selected["first_ns"])
		out["sample_count"] = selected["samples"]
		out["gap_count"] = selected["gaps"]
		if integer(selected["last_gap_ns"]) != 0 {
			out["last_gap_at"] = interfaceStamp(selected["last_gap_ns"])
			out["last_gap_reason"] = selected["last_gap_reason"]
		}
		if integer(selected["intervals"]) > 0 {
			out["observed_rx_bytes"] = selected["observed_rx"]
			out["observed_tx_bytes"] = selected["observed_tx"]
		}
		switch {
		case name != active:
			out["state"] = "inactive"
		case last < at.Add(-liveFreshnessWindow).UnixNano() || integer(selected["received_ns"]) < at.Add(-liveFreshnessWindow).UnixNano():
			out["state"] = "stale"
		case selected["rate_rx"] != nil:
			out["state"] = "fresh"
			out["rx_bps"] = selected["rate_rx"]
			out["tx_bps"] = selected["rate_tx"]
		case selected["last_gap_ns"] == selected["sampled_ns"]:
			out["state"] = "gap"
		default:
			out["state"] = "baseline"
		}
		days := []M{}
		var sums interfaceCycleTotals
		rows = d.Rows("SELECT * FROM host_interface_days WHERE node_id=? AND name=? AND ((day BETWEEN ? AND ?) OR (day BETWEEN ? AND ?)) ORDER BY day", node, name, firstDay, today, hf, ht)
		for _, r := range rows {
			day := str(r["day"])
			duration := integer(r["covered_ns"])
			boundary := integer(r["boundary_ns"])
			if day >= firstDay && day <= today {
				sums.add(r, cycle, end)
			}
			if day >= hf && day <= ht {
				entry := M{"day": day, "rx_bytes": nil, "tx_bytes": nil, "boundary_rx_bytes": nil, "boundary_tx_bytes": nil, "sample_count": r["samples"], "gap_count": r["gaps"], "covered_seconds": time.Duration(duration).Seconds()}
				if duration > 0 {
					entry["rx_bytes"], entry["tx_bytes"] = r["rx"], r["tx"]
				}
				if boundary > 0 {
					entry["boundary_rx_bytes"], entry["boundary_tx_bytes"] = r["boundary_rx"], r["boundary_tx"]
				}
				days = append(days, entry)
			}
		}
		out["days"] = days
		if covered := sums.covered; covered > 0 {
			out["cycle_rx_bytes"], out["cycle_tx_bytes"] = sums.rx.String(), sums.tx.String()
			out["cycle_covered_seconds"] = min(time.Duration(covered).Seconds(), at.Sub(cycle).Seconds())
			out["cycle_coverage"] = "partial"
			if !sums.partial && out["state"] == "fresh" && covered >= last-cycle.UnixNano() {
				out["cycle_coverage"] = "complete"
			}
		}
	})
	return out
}
