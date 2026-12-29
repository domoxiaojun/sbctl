package sbctl

import (
	"math/big"
	"net/url"
	"time"
)

// NIC counters are persisted by UTC+8 day, even when the billing timezone
// differs. Never charge an indivisible day to both cycles. Midnight deltas
// have their own bucket and can still be proven inside a cycle independently.
type interfaceCycleTotals struct {
	rx, tx  big.Int
	covered int64
	partial bool
}

func (t *interfaceCycleTotals) add(r M, start, end time.Time) {
	day, err := time.ParseInLocation(time.DateOnly, str(r["day"]), trafficZone)
	if err != nil {
		t.partial = true
		return
	}
	if day.Before(start) || day.AddDate(0, 0, 1).After(end) {
		t.partial = true
	} else {
		t.rx.Add(&t.rx, bytesInt(r["rx"]))
		t.tx.Add(&t.tx, bytesInt(r["tx"]))
		t.covered += integer(r["covered_ns"])
	}
	// A contiguous crossing sample is never longer than maxHostInterfaceInterval.
	if !day.Add(-maxHostInterfaceInterval).Before(start) && !day.Add(maxHostInterfaceInterval).After(end) {
		t.rx.Add(&t.rx, bytesInt(r["boundary_rx"]))
		t.tx.Add(&t.tx, bytesInt(r["boundary_tx"]))
		t.covered += integer(r["boundary_ns"])
	} else if integer(r["boundary_ns"]) > 0 {
		t.partial = true
	}
	t.partial = t.partial || integer(r["gaps"]) > 0
}

func interfaceCycleUsage(s Settings, nodeID string, cfg NodeBilling, cycleStart, cycleEnd, nowTime time.Time) (rxSum, txSum *big.Int, completeness string) {
	rxSum, txSum = new(big.Int), new(big.Int)
	completeness = "unavailable"
	if s.TrafficDB == "" || !exists(s.TrafficDB) {
		return rxSum, txSum, completeness
	}
	isCurrent := !nowTime.Before(cycleStart) && nowTime.Before(cycleEnd)
	tz := cfg.CycleTimezone
	if tz == "" {
		tz = "Asia/Singapore"
	}
	// Use the same continuity and freshness checks as the interface panel.
	if isCurrent {
		dbReset, dbTz := 1, "Asia/Singapore"
		reqReset := cfg.ResetDay
		if reqReset == 0 {
			reqReset = 1
		}
		_ = Attempt(func() {
			transaction(s.ControlDB, false, func(d *DB) {
				if row := d.One("SELECT reset_day,cycle_timezone FROM node_billing WHERE node_id=?", nodeID); row != nil {
					if r := int(integer(row["reset_day"])); r > 0 {
						dbReset = r
					}
					if t := str(row["cycle_timezone"]); t != "" {
						dbTz = t
					}
				}
			})
		})
		loc, err := cachedLocation(tz)
		expStart, expEnd := billingCycleWindowIn(nowTime, dbReset, loc)
		if err == nil && dbReset == reqReset && dbTz == tz && cycleStart.Equal(expStart) && cycleEnd.Equal(expEnd) {
			var info M
			if err := Attempt(func() { info = Views{s}.hostInterface(url.Values{"node": {nodeID}}, nowTime) }); err == nil && info != nil {
				if info["cycle_rx_bytes"] != nil {
					rxSum = bytesInt(info["cycle_rx_bytes"])
					txSum = bytesInt(info["cycle_tx_bytes"])
					completeness = str(info["cycle_coverage"])
					if completeness == "" {
						completeness = "partial"
					}
				}
				return rxSum, txSum, completeness
			}
		}
	}

	if !cycleStart.Before(nowTime) {
		return rxSum, txSum, "unavailable"
	}
	firstDaySG := startOfTrafficDay(cycleStart).Format(time.DateOnly)
	endCap := cycleEnd.Add(-time.Nanosecond)
	if nowTime.Before(endCap) {
		endCap = nowTime
	}
	lastDaySG := startOfTrafficDay(endCap).Format(time.DateOnly)
	var rows []M
	var primaryName string
	_ = Attempt(func() {
		readTrafficDB(s.TrafficDB, func(d *DB) {
			active := d.One("SELECT name FROM host_interfaces WHERE node_id=? ORDER BY sampled_ns DESC, name LIMIT 1", nodeID)
			if active != nil {
				primaryName = str(active["name"])
			} else {
				primaryName = str(d.Value("SELECT name FROM host_interface_days WHERE node_id=? ORDER BY day DESC, covered_ns DESC, name LIMIT 1", nodeID))
			}
			if primaryName != "" {
				rows = d.Rows("SELECT day,rx,tx,covered_ns,boundary_rx,boundary_tx,boundary_ns,gaps FROM host_interface_days WHERE node_id=? AND name=? AND day>=? AND day<=? ORDER BY day", nodeID, primaryName, firstDaySG, lastDaySG)
			}
		})
	})
	if len(rows) == 0 {
		return rxSum, txSum, "unavailable"
	}
	var sums interfaceCycleTotals
	for _, r := range rows {
		sums.add(r, cycleStart, cycleEnd)
	}
	if sums.covered == 0 {
		return rxSum, txSum, "unavailable"
	}
	rxSum, txSum = &sums.rx, &sums.tx
	expectedDays := 0
	for day := startOfTrafficDay(cycleStart); !day.After(startOfTrafficDay(endCap)); day = day.AddDate(0, 0, 1) {
		expectedDays++
	}
	if !sums.partial && len(rows) >= expectedDays && (isCurrent || sums.covered >= cycleEnd.Sub(cycleStart).Nanoseconds()) {
		completeness = "complete"
	} else {
		completeness = "partial"
	}
	return rxSum, txSum, completeness
}

type hostInterfaceBillingPrefetch struct {
	activeByNode map[string]M
	daysByNode   map[string][]M
}

func prefetchHostInterfaceBilling(trafficDB string, rows []M, billingMap map[string]NodeBilling, nowTime time.Time) *hostInterfaceBillingPrefetch {
	if trafficDB == "" || !exists(trafficDB) {
		return nil
	}
	needed := map[string]bool{}
	earliestDay := nowTime.In(trafficZone).Format(time.DateOnly)
	for _, r := range rows {
		id := str(r["id"])
		cfg := billingMap[id]
		if cfg.Source != "host_interface" {
			continue
		}
		needed[id] = true
		resetDay := cfg.ResetDay
		if resetDay < 1 || resetDay > 31 {
			resetDay = 1
		}
		loc, err := cachedLocation(cfg.CycleTimezone)
		if err != nil {
			loc = trafficZone
		}
		cycleStart, _ := billingCycleWindowIn(nowTime, resetDay, loc)
		firstDay := cycleStart.In(trafficZone).Format(time.DateOnly)
		if firstDay < earliestDay {
			earliestDay = firstDay
		}
	}
	if len(needed) == 0 {
		return nil
	}
	batch := &hostInterfaceBillingPrefetch{
		activeByNode: map[string]M{},
		daysByNode:   map[string][]M{},
	}
	today := nowTime.In(trafficZone).Format(time.DateOnly)
	_ = Attempt(func() {
		readTrafficDB(trafficDB, func(d *DB) {
			for _, r := range d.Rows("SELECT node_id,name,sampled_ns,received_ns,rate_rx,last_gap_ns FROM host_interfaces ORDER BY node_id,sampled_ns DESC,name") {
				nid := str(r["node_id"])
				if !needed[nid] {
					continue
				}
				if _, exists := batch.activeByNode[nid]; !exists {
					batch.activeByNode[nid] = r
				}
			}
			for _, r := range d.Rows("SELECT node_id,name,day,rx,tx,covered_ns,boundary_rx,boundary_tx,boundary_ns,gaps FROM host_interface_days WHERE day>=? AND day<=? ORDER BY node_id,day", earliestDay, today) {
				nid := str(r["node_id"])
				active := batch.activeByNode[nid]
				if active == nil || str(r["name"]) != str(active["name"]) {
					continue
				}
				batch.daysByNode[nid] = append(batch.daysByNode[nid], r)
			}
		})
	})
	return batch
}

func interfaceCycleUsageFromBatch(batch *hostInterfaceBillingPrefetch, nodeID string, cycleStart, cycleEnd, nowTime time.Time) (rxSum, txSum *big.Int, completeness string) {
	rxSum, txSum = new(big.Int), new(big.Int)
	completeness = "unavailable"
	if batch == nil {
		return rxSum, txSum, completeness
	}
	active := batch.activeByNode[nodeID]
	if active == nil {
		return rxSum, txSum, completeness
	}
	firstDay := cycleStart.In(trafficZone).Format(time.DateOnly)
	today := nowTime.In(trafficZone).Format(time.DateOnly)
	var sums interfaceCycleTotals
	for _, r := range batch.daysByNode[nodeID] {
		day := str(r["day"])
		if day >= firstDay && day <= today {
			sums.add(r, cycleStart, cycleEnd)
		}
	}
	if sums.covered <= 0 {
		return rxSum, txSum, completeness
	}
	rxSum, txSum = &sums.rx, &sums.tx
	last := integer(active["sampled_ns"])
	received := integer(active["received_ns"])
	fresh := last >= nowTime.Add(-liveFreshnessWindow).UnixNano() && received >= nowTime.Add(-liveFreshnessWindow).UnixNano() && active["rate_rx"] != nil
	completeness = "partial"
	if !sums.partial && fresh && sums.covered >= last-cycleStart.UnixNano() {
		completeness = "complete"
	}
	return rxSum, txSum, completeness
}
