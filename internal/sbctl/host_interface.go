package sbctl

import (
	"encoding/json"
	"math/big"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const maxHostInterfaceInterval = 3 * time.Minute

var interfaceNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)
var interfaceBootRE = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type hostInterfaceSample struct {
	Name   string    `json:"name"`
	BootID string    `json:"boot_id"`
	Index  uint32    `json:"ifindex"`
	At     time.Time `json:"sampled_at"`
	RX     string    `json:"rx_bytes"`
	TX     string    `json:"tx_bytes"`
}

func validInterfaceName(name string) bool {
	return interfaceNameRE.MatchString(name)
}
func interfaceCounter(value string) (uint64, bool) {
	n, e := strconv.ParseUint(value, 10, 64)
	return n, e == nil && strconv.FormatUint(n, 10) == value
}
func addInterfaceBytes(before any, delta uint64) string {
	return new(big.Int).Add(bytesInt(before), new(big.Int).SetUint64(delta)).String()
}
func interfaceStamp(ns any) any {
	n := integer(ns)
	if n == 0 {
		return nil
	}
	return time.Unix(0, n).UTC().Format(time.RFC3339Nano)
}

type interfaceDelta struct {
	rx, tx   uint64
	interval time.Duration
	crossDay bool
}

// Record only continuous counter differences. Day-boundary intervals are held separately so a change
// of billing reset day can never assign bytes to a cycle which only covers part of that interval.
func updateInterfaceDay(d *DB, node, name, day string, delta interfaceDelta, samples, gaps int) {
	old := d.One("SELECT * FROM host_interface_days WHERE node_id=? AND name=? AND day=?", node, name, day)
	var regular, boundary interfaceDelta
	if delta.crossDay {
		boundary = delta
	} else {
		regular = delta
	}
	d.Exec(`INSERT INTO host_interface_days(node_id,name,day,rx,tx,covered_ns,boundary_rx,boundary_tx,boundary_ns,samples,gaps) VALUES(?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(node_id,name,day) DO UPDATE SET rx=excluded.rx,tx=excluded.tx,covered_ns=covered_ns+excluded.covered_ns,boundary_rx=excluded.boundary_rx,boundary_tx=excluded.boundary_tx,boundary_ns=boundary_ns+excluded.boundary_ns,samples=samples+excluded.samples,gaps=gaps+excluded.gaps`, node, name, day, addInterfaceBytes(old["rx"], regular.rx), addInterfaceBytes(old["tx"], regular.tx), regular.interval.Nanoseconds(), addInterfaceBytes(old["boundary_rx"], boundary.rx), addInterfaceBytes(old["boundary_tx"], boundary.tx), boundary.interval.Nanoseconds(), samples, gaps)
}

func parseHostInterfaceSample(raw any, received time.Time) (hostInterfaceSample, uint64, uint64, bool) {
	var s hostInterfaceSample
	if json.Unmarshal(canonical(raw), &s) != nil || !validInterfaceName(s.Name) || !interfaceBootRE.MatchString(s.BootID) || s.Index == 0 || s.At.IsZero() || s.At.After(received.Add(5*time.Second)) || s.At.UnixNano() <= 0 || !time.Unix(0, s.At.UnixNano()).Equal(s.At) {
		return s, 0, 0, false
	}
	s.BootID = strings.ToLower(s.BootID)
	rx, rxOK := interfaceCounter(s.RX)
	tx, txOK := interfaceCounter(s.TX)
	if !rxOK || !txOK {
		return s, 0, 0, false
	}
	return s, rx, tx, true
}

func receiveHostInterfaceTx(d *DB, node string, s hostInterfaceSample, rx, tx uint64, received time.Time) string {
	previous := d.One("SELECT * FROM host_interfaces WHERE node_id=? ORDER BY sampled_ns DESC LIMIT 1", node)
	ns := s.At.UnixNano()
	if previous != nil && ns <= integer(previous["sampled_ns"]) {
		return "ignored"
	}
	old := previous
	if previous != nil && previous["name"] != s.Name {
		old = d.One("SELECT * FROM host_interfaces WHERE node_id=? AND name=?", node, s.Name)
	}
	day := s.At.In(trafficZone).Format(time.DateOnly)
	var delta interfaceDelta
	var rateRX, rateTX any
	reason := ""
	if previous != nil {
		last := time.Unix(0, integer(previous["sampled_ns"]))
		elapsed := s.At.Sub(last)
		oldRX, okRX := interfaceCounter(str(previous["raw_rx"]))
		oldTX, okTX := interfaceCounter(str(previous["raw_tx"]))
		switch {
		case previous["name"] != s.Name:
			reason = "interface_changed"
			prevName := str(previous["name"])
			d.Exec("UPDATE host_interfaces SET gaps=gaps+1,last_gap_ns=?,last_gap_reason=? WHERE node_id=? AND name=?", ns, reason, node, prevName)
			updateInterfaceDay(d, node, prevName, day, interfaceDelta{}, 0, 1)
		case previous["boot_id"] != s.BootID:
			reason = "boot_changed"
		case integer(previous["ifindex"]) != int64(s.Index):
			reason = "interface_replaced"
		case !okRX || !okTX || rx < oldRX || tx < oldTX:
			reason = "counter_reset"
		case elapsed > maxHostInterfaceInterval:
			reason = "sample_gap"
		default:
			delta = interfaceDelta{rx: rx - oldRX, tx: tx - oldTX, interval: elapsed, crossDay: last.In(trafficZone).Format(time.DateOnly) != day}
			rateRX = float64(delta.rx) / elapsed.Seconds()
			rateTX = float64(delta.tx) / elapsed.Seconds()
		}
	}
	first := integer(old["first_ns"])
	if first == 0 {
		first = ns
	}
	lastGap := integer(old["last_gap_ns"])
	lastReason := str(old["last_gap_reason"])
	gap := 0
	if reason != "" {
		lastGap, lastReason, gap = ns, reason, 1
	}
	intervals := integer(old["intervals"])
	if delta.interval > 0 {
		intervals++
	}
	d.Exec(`INSERT INTO host_interfaces(node_id,name,boot_id,ifindex,first_ns,sampled_ns,received_ns,raw_rx,raw_tx,observed_rx,observed_tx,intervals,samples,gaps,last_gap_ns,last_gap_reason,rate_rx,rate_tx) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
   ON CONFLICT(node_id,name) DO UPDATE SET boot_id=excluded.boot_id,ifindex=excluded.ifindex,sampled_ns=excluded.sampled_ns,received_ns=excluded.received_ns,raw_rx=excluded.raw_rx,raw_tx=excluded.raw_tx,observed_rx=excluded.observed_rx,observed_tx=excluded.observed_tx,intervals=excluded.intervals,samples=samples+1,gaps=gaps+excluded.gaps,last_gap_ns=excluded.last_gap_ns,last_gap_reason=excluded.last_gap_reason,rate_rx=excluded.rate_rx,rate_tx=excluded.rate_tx`, node, s.Name, s.BootID, s.Index, first, ns, received.UnixNano(), s.RX, s.TX, addInterfaceBytes(old["observed_rx"], delta.rx), addInterfaceBytes(old["observed_tx"], delta.tx), intervals, 1, gap, lastGap, lastReason, rateRX, rateTX)
	updateInterfaceDay(d, node, s.Name, day, delta, 1, gap)
	return "recorded"
}

func (t Traffic) receiveHostInterface(node string, raw any, received time.Time) string {
	s, rx, tx, ok := parseHostInterfaceSample(raw, received)
	if !ok {
		return "invalid"
	}
	status := "recorded"
	if err := Attempt(func() {
		transaction(t.Path, true, func(d *DB) {
			status = receiveHostInterfaceTx(d, node, s, rx, tx, received)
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
	loc, locErr := time.LoadLocation(tzName)
	if locErr != nil {
		loc = trafficZone
	}
	cycle, end := billingCycleWindowIn(at, resetDay, loc)
	startDay := cycle.Format(time.DateOnly)
	today := at.In(loc).Format(time.DateOnly)
	hf, ht := startDay, today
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
		rx, tx := new(big.Int), new(big.Int)
		var covered int64
		rows = d.Rows("SELECT * FROM host_interface_days WHERE node_id=? AND name=? AND ((day BETWEEN ? AND ?) OR (day BETWEEN ? AND ?)) ORDER BY day", node, name, startDay, today, hf, ht)
		for _, r := range rows {
			day := str(r["day"])
			duration := integer(r["covered_ns"])
			boundary := integer(r["boundary_ns"])
			if day >= startDay && day <= today {
				covered += duration
				rx.Add(rx, bytesInt(r["rx"]))
				tx.Add(tx, bytesInt(r["tx"]))
				if day > startDay {
					covered += boundary
					rx.Add(rx, bytesInt(r["boundary_rx"]))
					tx.Add(tx, bytesInt(r["boundary_tx"]))
				}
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
		if covered > 0 {
			out["cycle_rx_bytes"], out["cycle_tx_bytes"] = rx.String(), tx.String()
			out["cycle_covered_seconds"] = min(time.Duration(covered).Seconds(), at.Sub(cycle).Seconds())
			out["cycle_coverage"] = "partial"
			if out["state"] == "fresh" && covered >= last-cycle.UnixNano() {
				out["cycle_coverage"] = "complete"
			}
		}
	})
	return out
}
