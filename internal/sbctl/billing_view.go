package sbctl

import (
	"math"
	"math/big"
	"time"
)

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

	return M{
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
		"auto_drained":            cfg.autoDrained,
		"cycle_from":              cycleStart.In(loc).Format(time.DateOnly),
		"cycle_to":                cycleEnd.Add(-time.Nanosecond).In(loc).Format(time.DateOnly),
		"state":                   state,
		"completeness":            completeness,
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
	loc, err := cachedLocation(cfg.CycleTimezone)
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
