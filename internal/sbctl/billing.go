package sbctl

import (
	"fmt"
	"math"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"sbctl/internal/billing"
	"sort"
	"strings"
	"time"
)

type NodeBilling = billing.NodeBilling

func cachedLocation(tz string) (*time.Location, error) { return billing.CachedLocation(tz) }
func defaultNodeBilling() NodeBilling                  { return billing.DefaultNodeBilling() }
func monthlyEquivalentCost(cost float64, cycle string) float64 {
	return billing.MonthlyEquivalentCost(cost, cycle)
}
func daysUntilRenew(renewAt string, nowTime time.Time) (int, bool) {
	return billing.DaysUntilRenewIn(renewAt, nowTime, trafficZone)
}
func daysUntilRenewIn(renewAt string, nowTime time.Time, loc *time.Location) (int, bool) {
	return billing.DaysUntilRenewIn(renewAt, nowTime, loc)
}
func daysInMonth(year int, month time.Month) int               { return billing.DaysInMonth(year, month) }
func clampedDay(year int, month time.Month, day int) int       { return billing.ClampedDay(year, month, day) }
func billingCycleWindow(nowTime time.Time, resetDay int) (time.Time, time.Time) {
	return billing.CycleWindowIn(nowTime, resetDay, trafficZone)
}
func billingCycleWindowIn(nowTime time.Time, resetDay int, loc *time.Location) (time.Time, time.Time) {
	return billing.CycleWindowIn(nowTime, resetDay, loc)
}
func loadNodeBillingMap(d *DB) map[string]NodeBilling { return billing.LoadMap(d) }
func nodeBillingFromRow(r M) NodeBilling              { return billing.FromRow(r) }
func saveNodeBilling(d *DB, nodeID string, b *NodeBilling) { billing.Save(d, nodeID, b) }

func isTrafficDayMidnight(t time.Time) bool {
	in := t.In(trafficZone)
	return in.Hour() == 0 && in.Minute() == 0 && in.Second() == 0 && in.Nanosecond() == 0
}

func startOfTrafficDay(t time.Time) time.Time {
	in := t.In(trafficZone)
	return time.Date(in.Year(), in.Month(), in.Day(), 0, 0, 0, 0, trafficZone)
}

var inboundCycleCache = billing.NewInboundCycleCache(512)

func loadDirtyHistoryDays(trafficDB, nodeID, minDay, maxDay string) map[string]M {
	if strings.TrimSpace(trafficDB) == "" || !exists(trafficDB) {
		return nil
	}
	var out map[string]M
	_ = Attempt(func() {
		readTrafficDB(trafficDB, func(d *DB) {
			rows := d.Rows("SELECT day,document FROM history_days WHERE node_id=? AND dirty=1 AND day>=? AND day<=?", nodeID, minDay, maxDay)
			if len(rows) > 0 {
				out = make(map[string]M, len(rows))
				for _, r := range rows {
					out[str(r["day"])] = objectTrusted([]byte(str(r["document"])))
				}
			}
		})
	})
	return out
}

func inboundCycleUsage(s Settings, nodeID string, cycleStart, cycleEnd, nowTime time.Time) (upSum, downSum, boundaryUp, boundaryDown *big.Int, completeness string) {
	localNow := nowTime.In(trafficZone)
	todayKey := localNow.Format(time.DateOnly)
	dir := filepath.Dir(historyPath(s.TrafficSnapshot, nodeID, "2000-01-01"))
	var dirExists bool
	var dirModNano int64
	if st, statErr := os.Stat(dir); statErr == nil && st.IsDir() {
		dirExists = true
		dirModNano = st.ModTime().UnixNano()
	}
	histGen := currentHistoryGen()
	var nowBucket int64
	if nowTime.Before(cycleEnd) {
		nowBucket = nowTime.Unix() / 15
	}
	ck := billing.CycleCacheKey{
		Snapshot:   s.TrafficSnapshot,
		TrafficDB:  s.TrafficDB,
		NodeID:     nodeID,
		CycleStart: cycleStart.UnixNano(),
		CycleEnd:   cycleEnd.UnixNano(),
		TodayKey:   todayKey,
		NowBucket:  nowBucket,
	}
	if upHit, downHit, bUpHit, bDownHit, compHit, ok := inboundCycleCache.Lookup(ck, histGen, dirExists, dirModNano); ok {
		return upHit, downHit, bUpHit, bDownHit, compHit
	}

	upSum, downSum = new(big.Int), new(big.Int)
	boundaryUp, boundaryDown = new(big.Int), new(big.Int)
	coverage := historyCoverage{through: cycleStart}

	tomorrow := time.Date(localNow.Year(), localNow.Month(), localNow.Day(), 0, 0, 0, 0, trafficZone).AddDate(0, 0, 1)
	entries, err := os.ReadDir(dir)
	var present map[string]bool
	if err == nil {
		present = make(map[string]bool, len(entries))
		for _, e := range entries {
			if !e.IsDir() && strings.HasSuffix(e.Name(), ".json") {
				present[e.Name()] = true
			}
		}
	} else if !os.IsNotExist(err) {
		check(err)
	}
	dirtyDays := loadDirtyHistoryDays(s.TrafficDB, nodeID, startOfTrafficDay(cycleStart).Format(time.DateOnly), todayKey)
	if len(dirtyDays) > 0 && present == nil {
		present = map[string]bool{}
	}
	for dayKey := range dirtyDays {
		present[dayKey+".json"] = true
	}

	effectiveEnd := cycleEnd
	if nowTime.Before(effectiveEnd) {
		effectiveEnd = nowTime
	}
	splitWithoutHours := false
	addDoc := func(doc M, rangeStart, rangeEnd time.Time) {
		doc = historyForRange(doc, rangeStart, cycleStart, cycleEnd)
		up, down := inboundBoundaryBytes(doc, cycleStart)
		boundaryUp.Add(boundaryUp, up)
		boundaryDown.Add(boundaryDown, down)
		coverage.add(doc)
		for _, raw := range mapping(doc["inbounds"]) {
			m := mapping(raw)
			upSum.Add(upSum, bytesInt(m["upload_bytes"]))
			downSum.Add(downSum, bytesInt(m["download_bytes"]))
		}
		_ = rangeEnd
	}
	readDayDoc := func(day time.Time, dayKey string) M {
		if dDoc, ok := dirtyDays[dayKey]; ok && dDoc != nil {
			return dDoc
		}
		return readHistoryDay(s.TrafficSnapshot, nodeID, day)
	}

	if present != nil {
		if isTrafficDayMidnight(cycleStart) && isTrafficDayMidnight(cycleEnd) {
			scanEnd := cycleEnd.In(trafficZone)
			if scanEnd.After(tomorrow) {
				scanEnd = tomorrow
			}
			for day := cycleStart.In(trafficZone); day.Before(scanEnd); day = day.AddDate(0, 0, 1) {
				dayKey := day.Format(time.DateOnly)
				if !present[dayKey+".json"] {
					continue
				}
				doc := readDayDoc(day, dayKey)
				if doc == nil {
					continue
				}
				addDoc(doc, day, day.AddDate(0, 0, 1))
			}
		} else {
			scanEnd := startOfTrafficDay(cycleEnd.Add(-time.Nanosecond)).AddDate(0, 0, 1)
			if scanEnd.After(tomorrow) {
				scanEnd = tomorrow
			}
			firstDay := startOfTrafficDay(cycleStart)
			for day := firstDay; day.Before(scanEnd); day = day.AddDate(0, 0, 1) {
				dayEnd := day.AddDate(0, 0, 1)
				dayKey := day.Format(time.DateOnly)
				if !day.Before(cycleStart) && !dayEnd.After(cycleEnd) {
					if present[dayKey+".json"] {
						if doc := readDayDoc(day, dayKey); doc != nil {
							addDoc(doc, day, dayEnd)
						}
					}
					continue
				}
				if present[dayKey+".hours.json"] {
					hoursDoc := mapping(historyDocument(hoursPath(s.TrafficSnapshot, nodeID, dayKey))["hours"])
					for hr := day; hr.Before(dayEnd); hr = hr.Add(time.Hour) {
						hrEnd := hr.Add(time.Hour)
						if !hrEnd.After(cycleStart) || !hr.Before(cycleEnd) {
							continue
						}
						if hr.Before(cycleStart) || hrEnd.After(cycleEnd) {
							// A fractional-hour reset (e.g. Asia/Kolkata) cannot
							// apportion a whole hourly bucket between two cycles.
							splitWithoutHours = true
							continue
						}
						if hDoc := mapping(hoursDoc[hr.Format("15")]); len(hDoc) > 0 {
							addDoc(hDoc, hr, hrEnd)
						}
					}
				} else if present[dayKey+".json"] {
					splitWithoutHours = true
				}
			}
		}
	}

	completeness = coverage.status(effectiveEnd)
	if splitWithoutHours && completeness == "complete" {
		completeness = "partial"
	}
	inboundCycleCache.Store(ck, billing.CycleCacheVal{
		HistoryGen:   histGen,
		DirExists:    dirExists,
		DirModNano:   dirModNano,
		UpSum:        upSum,
		DownSum:      downSum,
		BoundaryUp:   boundaryUp,
		BoundaryDown: boundaryDown,
		Completeness: completeness,
	})
	return upSum, downSum, boundaryUp, boundaryDown, completeness
}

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
	bRX, bTX := bytesInt(r["boundary_rx"]), bytesInt(r["boundary_tx"])
	if !day.Add(-maxHostInterfaceInterval).Before(start) && !day.Add(maxHostInterfaceInterval).After(end) {
		t.rx.Add(&t.rx, bRX)
		t.tx.Add(&t.tx, bTX)
		t.covered += integer(r["boundary_ns"])
	} else if bRX.Sign() > 0 || bTX.Sign() > 0 {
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

func computeNodeBillingView(s Settings, nodeID string, cfg NodeBilling, nowTime time.Time) M {
	return computeNodeBillingViewWithBatch(s, nodeID, cfg, nowTime, nil)
}

func computeNodeBillingViewWithBatch(s Settings, nodeID string, cfg NodeBilling, nowTime time.Time, batch *hostInterfaceBillingPrefetch) M {
	if cfg.ResetDay < 1 || cfg.ResetDay > 31 {
		cfg = defaultNodeBilling()
	}
	if cfg.Source == "" {
		cfg.Source = "inbounds"
	}
	if cfg.CycleTimezone == "" {
		cfg.CycleTimezone = "Asia/Singapore"
	}
	loc, err := cachedLocation(cfg.CycleTimezone)
	if err != nil {
		loc = trafficZone
		cfg.CycleTimezone = "Asia/Singapore"
	}
	cycleStart, cycleEnd := billingCycleWindowIn(nowTime, cfg.ResetDay, loc)
	return computeCycleBillingViewWithBatch(s, nodeID, cfg, cycleStart, cycleEnd, loc, nowTime, batch)
}

func computeCycleBillingView(s Settings, nodeID string, cfg NodeBilling, cycleStart, cycleEnd time.Time, loc *time.Location, nowTime time.Time) M {
	return computeCycleBillingViewWithBatch(s, nodeID, cfg, cycleStart, cycleEnd, loc, nowTime, nil)
}

func computeCycleBillingViewWithBatch(s Settings, nodeID string, cfg NodeBilling, cycleStart, cycleEnd time.Time, loc *time.Location, nowTime time.Time, batch *hostInterfaceBillingPrefetch) M {
	if loc == nil {
		loc = trafficZone
	}
	var used, upReport, downReport, bUpReport, bDownReport, ifUsed *big.Int
	var completeness string
	if cfg.Source == "host_interface" {
		var ifRx, ifTx *big.Int
		var ifComp string
		if batch != nil && !nowTime.Before(cycleStart) && nowTime.Before(cycleEnd) {
			ifRx, ifTx, ifComp = interfaceCycleUsageFromBatch(batch, nodeID, cycleStart, cycleEnd, nowTime)
		} else {
			ifRx, ifTx, ifComp = interfaceCycleUsage(s, nodeID, cfg, cycleStart, cycleEnd, nowTime)
		}
		ifUsed = billedBytes(cfg.AccountingMode, ifRx, ifTx)
		used, upReport, downReport = ifUsed, ifRx, ifTx
		bUpReport, bDownReport, completeness = new(big.Int), new(big.Int), ifComp
	} else {
		inUp, inDown, bUp, bDown, inComp := inboundCycleUsage(s, nodeID, cycleStart, cycleEnd, nowTime)
		inUsed := billedBytes(cfg.AccountingMode, inUp, inDown)
		used, upReport, downReport = inUsed, inUp, inDown
		bUpReport, bDownReport, completeness = bUp, bDown, inComp
		ifUsed = new(big.Int)
	}

	quota := bytesInt(cfg.QuotaBytes)
	state := "unconfigured"
	percent := 0.0
	if quota.Sign() > 0 {
		scaled := new(big.Int).Mul(used, big.NewInt(10000))
		scaled.Div(scaled, quota)
		if scaled.IsInt64() {
			percent = math.Round(float64(scaled.Int64())) / 100.0
		} else {
			percent = 9999.99
		}
		state = "normal"
		if used.Cmp(quota) >= 0 {
			state = "exceeded"
		} else if percent >= float64(cfg.WarnPercent) {
			state = "warning"
		} else if completeness != "complete" {
			state = "unknown"
		}
	}

	currency := cfg.Currency
	if currency == "" {
		currency = "USD"
	}
	cycle := cfg.BillingCycle
	if cycle == "" {
		cycle = "monthly"
	}
	monthlyEq := monthlyEquivalentCost(cfg.MonthlyCost, cycle)
	out := M{
		"quota_bytes":             quota.String(),
		"used_bytes":              used.String(),
		"upload_bytes":            upReport.String(),
		"download_bytes":          downReport.String(),
		"boundary_upload_bytes":   bUpReport.String(),
		"boundary_download_bytes": bDownReport.String(),
		"interface_used_bytes":    ifUsed.String(),
		"used_percent":            percent,
		"reset_day":               cfg.ResetDay,
		"accounting_mode":         cfg.AccountingMode,
		"warn_percent":            cfg.WarnPercent,
		"source":                  cfg.Source,
		"cycle_timezone":          cfg.CycleTimezone,
		"auto_drain_percent":      cfg.AutoDrainPercent,
		"auto_drained":            cfg.AutoDrained,
		"monthly_cost":            cfg.MonthlyCost,
		"monthly_equivalent_cost": monthlyEq,
		"currency":                currency,
		"billing_cycle":           cycle,
		"renew_at":                cfg.RenewAt,
		"auto_renew":              cfg.AutoRenew,
		"renew_remind_days":       cfg.RenewRemindDays,
		"cycle_from":              cycleStart.In(loc).Format(time.DateOnly),
		"cycle_to":                cycleEnd.Add(-time.Nanosecond).In(loc).Format(time.DateOnly),
		"state":                   state,
		"completeness":            completeness,
	}
	if days, ok := daysUntilRenewIn(cfg.RenewAt, nowTime, loc); ok {
		out["days_until_renew"] = days
	}
	return out
}

func (v Views) FleetCostSummary(nowTime time.Time) M {
	nodes := v.Nodes()
	currencyTotals := map[string]struct {
		total float64
		count int
	}{}
	items := make([]M, 0, len(nodes))
	upcoming := []M{}
	hasConfigured := false

	for _, n := range nodes {
		b := mapping(n["billing"])
		cost := floatVal(b["monthly_cost"])
		monthlyEq := floatVal(b["monthly_equivalent_cost"])
		cur := str(b["currency"])
		if cur == "" {
			cur = "USD"
		}
		cycle := str(b["billing_cycle"])
		if cycle == "" {
			cycle = "monthly"
		}
		renewAt := str(b["renew_at"])
		if cost <= 0 && renewAt == "" {
			continue
		}
		hasConfigured = true
		usedBytes := bytesInt(b["used_bytes"])
		usedF, _ := new(big.Float).SetInt(usedBytes).Float64()
		usedGiB := math.Round((usedF/(1024*1024*1024))*100) / 100
		costPerGiB := 0.0
		if monthlyEq > 0 && usedGiB >= 0.01 {
			costPerGiB = math.Round((monthlyEq/usedGiB)*10000) / 10000
		}
		enabled := boolean(n["enabled"])
		if monthlyEq > 0 && enabled {
			t := currencyTotals[cur]
			t.total = math.Round((t.total+monthlyEq)*100) / 100
			t.count++
			currencyTotals[cur] = t
		}
		item := M{
			"node_id":                 str(n["id"]),
			"name":                    str(n["name"]),
			"region":                  str(n["region"]),
			"enabled":                 enabled,
			"monthly_cost":            cost,
			"monthly_equivalent_cost": monthlyEq,
			"currency":                cur,
			"billing_cycle":           cycle,
			"used_bytes":              usedBytes.String(),
			"used_gib":                usedGiB,
			"cost_per_gib":            costPerGiB,
			"completeness":            str(b["completeness"]),
			"renew_at":                renewAt,
			"auto_renew":              boolean(b["auto_renew"]),
			"renew_remind_days":       int(integer(b["renew_remind_days"])),
		}
		nodeLoc, locErr := cachedLocation(str(b["cycle_timezone"]))
		if locErr != nil {
			nodeLoc = trafficZone
		}
		if days, ok := daysUntilRenewIn(renewAt, nowTime, nodeLoc); ok {
			item["days_until_renew"] = days
			if enabled && days <= 30 {
				upcoming = append(upcoming, item)
			}
		}
		items = append(items, item)
	}

	sort.Slice(items, func(i, j int) bool {
		ci, cj := floatVal(items[i]["monthly_equivalent_cost"]), floatVal(items[j]["monthly_equivalent_cost"])
		if ci != cj {
			return ci > cj
		}
		return str(items[i]["name"]) < str(items[j]["name"])
	})
	sort.Slice(upcoming, func(i, j int) bool {
		return integer(upcoming[i]["days_until_renew"]) < integer(upcoming[j]["days_until_renew"])
	})

	totals := make([]M, 0, len(currencyTotals))
	for cur, t := range currencyTotals {
		totals = append(totals, M{
			"currency":      cur,
			"monthly_total": t.total,
			"node_count":    t.count,
		})
	}
	sort.Slice(totals, func(i, j int) bool { return str(totals[i]["currency"]) < str(totals[j]["currency"]) })

	return M{
		"as_of":              nowTime.UTC().Format(time.RFC3339),
		"has_configured":     hasConfigured,
		"totals_by_currency": totals,
		"nodes":              items,
		"upcoming_renewals":  upcoming,
	}
}

func reconcileNodeRenewalAlertsTx(d *DB, nowTime time.Time) {
	billingMap := loadNodeBillingMap(d)
	for _, n := range d.Rows("SELECT id,name,enabled FROM nodes") {
		nid := str(n["id"])
		key := "node-renewal:" + nid
		if integer(n["enabled"]) == 0 {
			resolveAlert(d, key)
			continue
		}
		cfg, ok := billingMap[nid]
		if !ok || cfg.RenewAt == "" || cfg.RenewRemindDays <= 0 || cfg.AutoRenew {
			resolveAlert(d, key)
			continue
		}
		nodeLoc, locErr := cachedLocation(cfg.CycleTimezone)
		if locErr != nil {
			nodeLoc = trafficZone
		}
		days, valid := daysUntilRenewIn(cfg.RenewAt, nowTime, nodeLoc)
		if !valid || days > cfg.RenewRemindDays {
			resolveAlert(d, key)
			continue
		}
		name := str(n["name"])
		if name == "" {
			name = nid
		}
		sev := "medium"
		desc := fmt.Sprintf("节点「%s」将于 %s 到期（剩余 %d 天）", name, cfg.RenewAt, days)
		if days < 0 {
			sev = "high"
			desc = fmt.Sprintf("节点「%s」续费日期 %s 已超期 %d 天，请核对 VPS 服务商账单", name, cfg.RenewAt, -days)
		} else if days <= 1 {
			sev = "high"
		}
		if cfg.MonthlyCost > 0 {
			desc += fmt.Sprintf("，周期费用 %.2f %s", cfg.MonthlyCost, cfg.Currency)
		}
		alert(d, key, fmt.Sprintf("节点 %s 即将到期续费", name), desc, sev, nid)
	}
}

func (v Views) NodeBillingHistory(nodeID string, cycles int, nowTime time.Time) M {
	validIdentity(nodeID)
	if cycles <= 0 {
		cycles = 6
	}
	if cycles > 12 {
		cycles = 12
	}
	var cfg NodeBilling
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		m := loadNodeBillingMap(d)
		var ok bool
		cfg, ok = m[nodeID]
		if !ok {
			cfg = defaultNodeBilling()
		}
	})
	loc, err := time.LoadLocation(cfg.CycleTimezone)
	if err != nil {
		loc = trafficZone
		cfg.CycleTimezone = "Asia/Singapore"
	}
	items := make([]M, 0, cycles)
	cycleStart, cycleEnd := billingCycleWindowIn(nowTime, cfg.ResetDay, loc)
	for i := 0; i < cycles; i++ {
		items = append(items, computeCycleBillingView(v.Settings, nodeID, cfg, cycleStart, cycleEnd, loc, nowTime))
		cycleStart, cycleEnd = billingCycleWindowIn(cycleStart.Add(-time.Second), cfg.ResetDay, loc)
	}
	return M{"node_id": nodeID, "cycles": items}
}

func billedBytes(mode string, up, down *big.Int) *big.Int {
	switch mode {
	case "download_only":
		return down
	case "upload_only":
		return up
	case "max_direction":
		if down.Cmp(up) > 0 {
			return down
		}
		return up
	default:
		return new(big.Int).Add(up, down)
	}
}

// Existing alerts survive ordinary missing telemetry. On upgrade, correct a
// legacy alert only when its threshold lies inside the newly identified band
// of uncertainty. Confirmed alerts can keep their incident and acknowledgement.
func billingBasisHash(b M) (basis, legacy string) {
	if b["state"] == "unconfigured" {
		return "", ""
	}
	policy := pick(b, "cycle_from", "quota_bytes", "warn_percent", "accounting_mode")
	legacy = digest(policy)
	policy["attribution_version"] = 2
	if src := str(b["source"]); src != "" && src != "inbounds" {
		policy["source"] = src
	}
	if tz := str(b["cycle_timezone"]); tz != "" && tz != "Asia/Singapore" {
		policy["cycle_timezone"] = tz
	}
	return digest(policy), legacy
}

func reconcileBillingBasis(d *DB, id string, b M) (allowDowngrade bool) {
	basis, legacy := billingBasisHash(b)
	if basis == "" {
		return false
	}
	key := "billing-basis:" + id
	previous := str(d.Value("SELECT value FROM meta WHERE key=?", key))
	if previous == basis {
		return false
	}
	alertKey := "billing:" + id
	if previous != "" && previous != legacy {
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", alertKey)
	} else if b["completeness"] != "complete" && b["state"] != "exceeded" {
		severity := d.Value("SELECT severity FROM alerts WHERE dedupe_key=? AND state<>'resolved'", alertKey)
		if severity != nil && (severity == "high" || b["state"] != "warning") {
			limit := bytesInt(b["quota_bytes"])
			if severity == "medium" {
				// Byte threshold = ceil(quota * percent / 100).
				limit.Mul(limit, big.NewInt(integer(b["warn_percent"])))
				limit.Add(limit, big.NewInt(99))
				limit.Quo(limit, big.NewInt(100))
			}
			up := new(big.Int).Add(bytesInt(b["upload_bytes"]), bytesInt(b["boundary_upload_bytes"]))
			down := new(big.Int).Add(bytesInt(b["download_bytes"]), bytesInt(b["boundary_download_bytes"]))
			if billedBytes(str(b["accounting_mode"]), up, down).Cmp(limit) < 0 {
				// Other history is still missing. Try again when it becomes readable.
				return false
			}
			allowDowngrade = b["state"] == "warning"
			if !allowDowngrade {
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", alertKey)
			}
		}
	}
	putMeta(d, key, basis)
	return allowDowngrade
}
