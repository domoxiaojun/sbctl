// Package billing implements node billing policies, billing cycle calendar math,
// renewal countdowns, and bounded inbound cycle usage caching.
package billing

import (
	"math"
	"math/big"
	"sbctl/internal/kernel"
	"sbctl/internal/sqlitepool"
	"strings"
	"sync"
	"time"
)

type M = kernel.M
type DB = sqlitepool.DB

var locationCache sync.Map

func CachedLocation(tz string) (*time.Location, error) {
	if tz == "" || tz == "Asia/Singapore" {
		return kernel.TrafficZone, nil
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
	QuotaBytes       string  `json:"quota_bytes"`
	ResetDay         int     `json:"reset_day"`
	AccountingMode   string  `json:"accounting_mode"`
	WarnPercent      int     `json:"warn_percent"`
	Source           string  `json:"source,omitempty"`
	CycleTimezone    string  `json:"cycle_timezone,omitempty"`
	AutoDrainPercent int     `json:"auto_drain_percent,omitempty"`
	MonthlyCost      float64 `json:"monthly_cost,omitempty"`
	Currency         string  `json:"currency,omitempty"`
	BillingCycle     string  `json:"billing_cycle,omitempty"`
	RenewAt          string  `json:"renew_at,omitempty"`
	AutoRenew        bool    `json:"auto_renew,omitempty"`
	RenewRemindDays  int     `json:"renew_remind_days,omitempty"`
	AutoDrained      bool    `json:"-"`
}

func DefaultNodeBilling() NodeBilling {
	return NodeBilling{
		QuotaBytes:       "0",
		ResetDay:         1,
		AccountingMode:   "both",
		WarnPercent:      80,
		Source:           "inbounds",
		CycleTimezone:    "Asia/Singapore",
		AutoDrainPercent: 0,
		MonthlyCost:      0,
		Currency:         "USD",
		BillingCycle:     "monthly",
		RenewAt:          "",
		AutoRenew:        false,
		RenewRemindDays:  7,
	}
}

func (b *NodeBilling) NormalizeAndValidate() int64 {
	b.QuotaBytes = strings.TrimSpace(b.QuotaBytes)
	if b.QuotaBytes == "" {
		b.QuotaBytes = "0"
	}
	if len(b.QuotaBytes) > 1 && b.QuotaBytes[0] == '0' {
		kernel.Fail("INVALID_REQUEST", "月度流量配额格式无效", 422)
	}
	var quota int64
	if err := kernel.Attempt(func() { quota = kernel.Counter(b.QuotaBytes) }); err != nil {
		kernel.Fail("INVALID_REQUEST", "月度流量配额格式无效", 422)
	}
	if b.ResetDay == 0 {
		b.ResetDay = 1
	}
	if b.ResetDay < 1 || b.ResetDay > 31 {
		kernel.Fail("INVALID_REQUEST", "账单重置日须在 1 到 31 之间", 422)
	}
	if b.AccountingMode == "" {
		b.AccountingMode = "both"
	}
	if !kernel.Contains([]string{"both", "download_only", "upload_only", "max_direction"}, b.AccountingMode) {
		kernel.Fail("INVALID_REQUEST", "计费方向模式无效", 422)
	}
	if b.WarnPercent == 0 {
		b.WarnPercent = 80
	}
	if b.WarnPercent < 1 || b.WarnPercent > 100 {
		kernel.Fail("INVALID_REQUEST", "告警阈值百分比须在 1 到 100 之间", 422)
	}
	if b.Source == "" {
		b.Source = "inbounds"
	}
	if !kernel.Contains([]string{"inbounds", "host_interface"}, b.Source) {
		kernel.Fail("INVALID_REQUEST", "计费数据源仅支持 inbounds 或 host_interface", 422)
	}
	b.CycleTimezone = strings.TrimSpace(b.CycleTimezone)
	if b.CycleTimezone == "" {
		b.CycleTimezone = "Asia/Singapore"
	}
	if strings.EqualFold(b.CycleTimezone, "local") {
		kernel.Fail("INVALID_REQUEST", "结算周期时区不允许使用 Local，请填写标准 IANA 时区", 422)
	}
	if _, err := time.LoadLocation(b.CycleTimezone); err != nil {
		kernel.Fail("INVALID_REQUEST", "结算周期时区无效", 422)
	}
	if b.AutoDrainPercent != 0 && (b.AutoDrainPercent < 50 || b.AutoDrainPercent > 100) {
		kernel.Fail("INVALID_REQUEST", "自动熔断阈值须为 0 或 50 到 100 之间", 422)
	}
	if math.IsNaN(b.MonthlyCost) || math.IsInf(b.MonthlyCost, 0) || b.MonthlyCost < 0 || b.MonthlyCost > 1000000 {
		kernel.Fail("INVALID_REQUEST", "节点费用金额须在 0 到 1000000 之间", 422)
	}
	b.MonthlyCost = math.Round(b.MonthlyCost*100) / 100
	b.Currency = strings.ToUpper(strings.TrimSpace(b.Currency))
	if b.Currency == "" {
		b.Currency = "USD"
	}
	if !kernel.Contains([]string{"USD", "CNY", "EUR", "HKD", "JPY", "GBP"}, b.Currency) {
		kernel.Fail("INVALID_REQUEST", "计费币种仅支持 USD、CNY、EUR、HKD、JPY 或 GBP", 422)
	}
	b.BillingCycle = strings.ToLower(strings.TrimSpace(b.BillingCycle))
	if b.BillingCycle == "" {
		b.BillingCycle = "monthly"
	}
	if !kernel.Contains([]string{"monthly", "quarterly", "semiannual", "annual"}, b.BillingCycle) {
		kernel.Fail("INVALID_REQUEST", "付费周期仅支持 monthly、quarterly、semiannual 或 annual", 422)
	}
	b.RenewAt = strings.TrimSpace(b.RenewAt)
	if b.RenewAt != "" {
		if _, err := time.Parse(time.DateOnly, b.RenewAt); err != nil {
			kernel.Fail("INVALID_REQUEST", "下次续费日期格式须为 YYYY-MM-DD", 422)
		}
	}
	if b.RenewRemindDays < 0 || b.RenewRemindDays > 60 {
		kernel.Fail("INVALID_REQUEST", "续费提前提醒天数须在 0 到 60 之间", 422)
	}
	return quota
}

func MonthlyEquivalentCost(cost float64, cycle string) float64 {
	if cost <= 0 {
		return 0
	}
	divisor := 1.0
	switch cycle {
	case "quarterly":
		divisor = 3.0
	case "semiannual":
		divisor = 6.0
	case "annual":
		divisor = 12.0
	}
	return math.Round((cost/divisor)*100) / 100
}

func DaysUntilRenewIn(renewAt string, nowTime time.Time, loc *time.Location) (int, bool) {
	renewAt = strings.TrimSpace(renewAt)
	if renewAt == "" {
		return 0, false
	}
	if loc == nil {
		loc = kernel.TrafficZone
	}
	target, err := time.ParseInLocation(time.DateOnly, renewAt, loc)
	if err != nil {
		return 0, false
	}
	local := nowTime.In(loc)
	// Compare pure calendar dates in UTC to avoid 23h/25h DST off-by-one truncation.
	targetDay := time.Date(target.Year(), target.Month(), target.Day(), 0, 0, 0, 0, time.UTC)
	todayDay := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, time.UTC)
	return int(targetDay.Sub(todayDay) / (24 * time.Hour)), true
}

func DaysInMonth(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func ClampedDay(year int, month time.Month, day int) int {
	last := DaysInMonth(year, month)
	if day > last {
		return last
	}
	if day < 1 {
		return 1
	}
	return day
}

func CycleWindowIn(nowTime time.Time, resetDay int, loc *time.Location) (time.Time, time.Time) {
	if loc == nil {
		loc = kernel.TrafficZone
	}
	local := nowTime.In(loc)
	today := time.Date(local.Year(), local.Month(), local.Day(), 0, 0, 0, 0, loc)
	thisReset := time.Date(today.Year(), today.Month(), ClampedDay(today.Year(), today.Month(), resetDay), 0, 0, 0, 0, loc)
	if !today.Before(thisReset) {
		nextFirst := time.Date(today.Year(), today.Month()+1, 1, 0, 0, 0, 0, loc)
		nextReset := time.Date(nextFirst.Year(), nextFirst.Month(), ClampedDay(nextFirst.Year(), nextFirst.Month(), resetDay), 0, 0, 0, 0, loc)
		return thisReset, nextReset
	}
	prevFirst := time.Date(today.Year(), today.Month()-1, 1, 0, 0, 0, 0, loc)
	prevReset := time.Date(prevFirst.Year(), prevFirst.Month(), ClampedDay(prevFirst.Year(), prevFirst.Month(), resetDay), 0, 0, 0, 0, loc)
	return prevReset, thisReset
}

func FromRow(r M) NodeBilling {
	src := kernel.Str(r["source"])
	if src == "" {
		src = "inbounds"
	}
	tz := kernel.Str(r["cycle_timezone"])
	if tz == "" {
		tz = "Asia/Singapore"
	}
	cur := strings.ToUpper(strings.TrimSpace(kernel.Str(r["currency"])))
	if cur == "" {
		cur = "USD"
	}
	cyc := strings.ToLower(strings.TrimSpace(kernel.Str(r["billing_cycle"])))
	if cyc == "" {
		cyc = "monthly"
	}
	return NodeBilling{
		QuotaBytes:       kernel.Str(r["quota_bytes"]),
		ResetDay:         int(kernel.Integer(r["reset_day"])),
		AccountingMode:   kernel.Str(r["accounting_mode"]),
		WarnPercent:      int(kernel.Integer(r["warn_percent"])),
		Source:           src,
		CycleTimezone:    tz,
		AutoDrainPercent: int(kernel.Integer(r["auto_drain_percent"])),
		MonthlyCost:      math.Round(kernel.FloatVal(r["monthly_cost"])*100) / 100,
		Currency:         cur,
		BillingCycle:     cyc,
		RenewAt:          strings.TrimSpace(kernel.Str(r["renew_at"])),
		AutoRenew:        kernel.Integer(r["auto_renew"]) != 0,
		RenewRemindDays:  int(kernel.Integer(r["renew_remind_days"])),
		AutoDrained:      kernel.Integer(r["auto_drained"]) != 0,
	}
}

func LoadMap(d *DB) map[string]NodeBilling {
	out := map[string]NodeBilling{}
	for _, r := range d.Rows("SELECT node_id,quota_bytes,reset_day,accounting_mode,warn_percent,source,cycle_timezone,auto_drain_percent,auto_drained,monthly_cost,currency,billing_cycle,renew_at,auto_renew,renew_remind_days FROM node_billing") {
		out[kernel.Str(r["node_id"])] = FromRow(r)
	}
	return out
}

func Save(d *DB, nodeID string, b *NodeBilling) {
	if b == nil {
		return
	}
	quota := b.NormalizeAndValidate()
	autoRenew := 0
	if b.AutoRenew {
		autoRenew = 1
	}
	d.Exec(`INSERT INTO node_billing(node_id,quota_bytes,reset_day,accounting_mode,warn_percent,source,cycle_timezone,auto_drain_percent,monthly_cost,currency,billing_cycle,renew_at,auto_renew,renew_remind_days,updated_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET
quota_bytes=excluded.quota_bytes,reset_day=excluded.reset_day,accounting_mode=excluded.accounting_mode,warn_percent=excluded.warn_percent,source=excluded.source,cycle_timezone=excluded.cycle_timezone,auto_drain_percent=excluded.auto_drain_percent,monthly_cost=excluded.monthly_cost,currency=excluded.currency,billing_cycle=excluded.billing_cycle,renew_at=excluded.renew_at,auto_renew=excluded.auto_renew,renew_remind_days=excluded.renew_remind_days,updated_at=excluded.updated_at`,
		nodeID, quota, b.ResetDay, b.AccountingMode, b.WarnPercent, b.Source, b.CycleTimezone, b.AutoDrainPercent, b.MonthlyCost, b.Currency, b.BillingCycle, b.RenewAt, autoRenew, b.RenewRemindDays, kernel.Now())
}

type CycleCacheKey struct {
	Snapshot   string
	TrafficDB  string
	NodeID     string
	CycleStart int64
	CycleEnd   int64
	TodayKey   string
	NowBucket  int64
}

type CycleCacheVal struct {
	HistoryGen   uint64
	DirExists    bool
	DirModNano   int64
	UpSum        *big.Int
	DownSum      *big.Int
	BoundaryUp   *big.Int
	BoundaryDown *big.Int
	Completeness string
}

type InboundCycleCache struct {
	mu      sync.Mutex
	maxSize int
	entries map[CycleCacheKey]CycleCacheVal
}

func NewInboundCycleCache(maxSize int) *InboundCycleCache {
	if maxSize <= 0 {
		maxSize = 512
	}
	return &InboundCycleCache{maxSize: maxSize, entries: map[CycleCacheKey]CycleCacheVal{}}
}

func (c *InboundCycleCache) Lookup(ck CycleCacheKey, histGen uint64, dirExists bool, dirModNano int64) (up, down, bUp, bDown *big.Int, completeness string, ok bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	cv, hit := c.entries[ck]
	if !hit || cv.HistoryGen != histGen || cv.DirExists != dirExists || cv.DirModNano != dirModNano {
		return nil, nil, nil, nil, "", false
	}
	return new(big.Int).Set(cv.UpSum), new(big.Int).Set(cv.DownSum), new(big.Int).Set(cv.BoundaryUp), new(big.Int).Set(cv.BoundaryDown), cv.Completeness, true
}

func cloneBigOrZero(v *big.Int) *big.Int {
	if v == nil {
		return new(big.Int)
	}
	return new(big.Int).Set(v)
}

func (c *InboundCycleCache) Store(ck CycleCacheKey, val CycleCacheVal) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.entries) >= c.maxSize {
		c.entries = map[CycleCacheKey]CycleCacheVal{}
	}
	c.entries[ck] = CycleCacheVal{
		HistoryGen:   val.HistoryGen,
		DirExists:    val.DirExists,
		DirModNano:   val.DirModNano,
		UpSum:        cloneBigOrZero(val.UpSum),
		DownSum:      cloneBigOrZero(val.DownSum),
		BoundaryUp:   cloneBigOrZero(val.BoundaryUp),
		BoundaryDown: cloneBigOrZero(val.BoundaryDown),
		Completeness: val.Completeness,
	}
}

func (c *InboundCycleCache) Clear() {
	c.mu.Lock()
	c.entries = map[CycleCacheKey]CycleCacheVal{}
	c.mu.Unlock()
}
