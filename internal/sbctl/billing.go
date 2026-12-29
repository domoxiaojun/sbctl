package sbctl

import (
	"sync"
	"time"
)

var locationCache sync.Map

func cachedLocation(tz string) (*time.Location, error) {
	if tz == "" || tz == "Asia/Singapore" {
		return trafficZone, nil
	}
	if tz == "UTC" {
		return time.UTC, nil
	}
	if v, ok := locationCache.Load(tz); ok {
		return v.(*time.Location), nil
	}
	loc, err := time.LoadLocation(tz)
	if err != nil {
		return nil, err
	}
	locationCache.Store(tz, loc)
	return loc, nil
}

type NodeBilling struct {
	QuotaBytes       string `json:"quota_bytes"`
	ResetDay         int    `json:"reset_day"`
	AccountingMode   string `json:"accounting_mode"`
	WarnPercent      int    `json:"warn_percent"`
	Source           string `json:"source,omitempty"`
	CycleTimezone    string `json:"cycle_timezone,omitempty"`
	AutoDrainPercent int    `json:"auto_drain_percent,omitempty"`
	autoDrained      bool
}

func defaultNodeBilling() NodeBilling {
	return NodeBilling{
		QuotaBytes:       "0",
		ResetDay:         1,
		AccountingMode:   "both",
		WarnPercent:      80,
		Source:           "inbounds",
		CycleTimezone:    "Asia/Singapore",
		AutoDrainPercent: 0,
	}
}

func (b *NodeBilling) NormalizeAndValidate() int64 {
	if b.QuotaBytes == "" {
		b.QuotaBytes = "0"
	}
	quota := counter(b.QuotaBytes)
	if len(b.QuotaBytes) > 1 && b.QuotaBytes[0] == '0' {
		fail("INVALID_REQUEST", "月度流量配额格式无效", 422)
	}
	if b.ResetDay == 0 {
		b.ResetDay = 1
	}
	if b.ResetDay < 1 || b.ResetDay > 31 {
		fail("INVALID_REQUEST", "账单重置日须在 1 到 31 之间", 422)
	}
	if b.AccountingMode == "" {
		b.AccountingMode = "both"
	}
	if !contains([]string{"both", "download_only", "upload_only", "max_direction"}, b.AccountingMode) {
		fail("INVALID_REQUEST", "计费方向模式无效", 422)
	}
	if b.WarnPercent == 0 {
		b.WarnPercent = 80
	}
	if b.WarnPercent < 1 || b.WarnPercent > 100 {
		fail("INVALID_REQUEST", "告警阈值百分比须在 1 到 100 之间", 422)
	}
	if b.Source == "" {
		b.Source = "inbounds"
	}
	if !contains([]string{"inbounds", "host_interface"}, b.Source) {
		fail("INVALID_REQUEST", "计费数据源仅支持 inbounds 或 host_interface", 422)
	}
	if b.CycleTimezone == "" {
		b.CycleTimezone = "Asia/Singapore"
	}
	if _, err := cachedLocation(b.CycleTimezone); err != nil {
		fail("INVALID_REQUEST", "结算周期时区无效", 422)
	}
	if b.AutoDrainPercent != 0 && (b.AutoDrainPercent < 50 || b.AutoDrainPercent > 100) {
		fail("INVALID_REQUEST", "自动熔断阈值须为 0 或 50 到 100 之间", 422)
	}
	return quota
}

func daysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func clampedDay(year int, month time.Month, day int) int {
	last := daysInMonth(year, month)
	if day > last {
		return last
	}
	if day < 1 {
		return 1
	}
	return day
}

func billingCycleWindow(nowTime time.Time, resetDay int) (time.Time, time.Time) {
	return billingCycleWindowIn(nowTime, resetDay, trafficZone)
}

func billingCycleWindowIn(nowTime time.Time, resetDay int, loc *time.Location) (time.Time, time.Time) {
	if loc == nil {
		loc = trafficZone
	}
	local := nowTime.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	thisReset := time.Date(today.Year(), today.Month(), clampedDay(today.Year(), today.Month(), resetDay), 0, 0, 0, 0, loc)
	if !today.Before(thisReset) {
		nextFirst := time.Date(today.Year(), today.Month()+1, 1, 0, 0, 0, 0, loc)
		nextReset := time.Date(nextFirst.Year(), nextFirst.Month(), clampedDay(nextFirst.Year(), nextFirst.Month(), resetDay), 0, 0, 0, 0, loc)
		return thisReset, nextReset
	}
	prevFirst := time.Date(today.Year(), today.Month()-1, 1, 0, 0, 0, 0, loc)
	prevReset := time.Date(prevFirst.Year(), prevFirst.Month(), clampedDay(prevFirst.Year(), prevFirst.Month(), resetDay), 0, 0, 0, 0, loc)
	return prevReset, thisReset
}

func loadNodeBillingMap(d *DB) map[string]NodeBilling {
	out := map[string]NodeBilling{}
	for _, r := range d.Rows("SELECT node_id,quota_bytes,reset_day,accounting_mode,warn_percent,source,cycle_timezone,auto_drain_percent,auto_drained FROM node_billing") {
		out[str(r["node_id"])] = nodeBillingFromRow(r)
	}
	return out
}

func nodeBillingFromRow(r M) NodeBilling {
	src := str(r["source"])
	if src == "" {
		src = "inbounds"
	}
	tz := str(r["cycle_timezone"])
	if tz == "" {
		tz = "Asia/Singapore"
	}
	return NodeBilling{
		QuotaBytes:       str(r["quota_bytes"]),
		ResetDay:         int(integer(r["reset_day"])),
		AccountingMode:   str(r["accounting_mode"]),
		WarnPercent:      int(integer(r["warn_percent"])),
		Source:           src,
		CycleTimezone:    tz,
		AutoDrainPercent: int(integer(r["auto_drain_percent"])),
		autoDrained:      integer(r["auto_drained"]) != 0,
	}
}

func saveNodeBilling(d *DB, nodeID string, b *NodeBilling) {
	if b == nil {
		return
	}
	quota := b.NormalizeAndValidate()
	d.Exec(`INSERT INTO node_billing(node_id,quota_bytes,reset_day,accounting_mode,warn_percent,source,cycle_timezone,auto_drain_percent,updated_at)
VALUES (?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET
quota_bytes=excluded.quota_bytes,reset_day=excluded.reset_day,accounting_mode=excluded.accounting_mode,warn_percent=excluded.warn_percent,source=excluded.source,cycle_timezone=excluded.cycle_timezone,auto_drain_percent=excluded.auto_drain_percent,updated_at=excluded.updated_at`,
		nodeID, quota, b.ResetDay, b.AccountingMode, b.WarnPercent, b.Source, b.CycleTimezone, b.AutoDrainPercent, now())
}
