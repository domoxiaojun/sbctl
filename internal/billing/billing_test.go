package billing

import (
	"math/big"
	"sbctl/internal/kernel"
	"testing"
	"time"
)

func TestBillingNormalizeCycleWindowAndCache(t *testing.T) {
	t.Parallel()
	b := DefaultNodeBilling()
	b.QuotaBytes = "107374182400"
	b.ResetDay = 31
	b.BillingCycle = "annual"
	b.MonthlyCost = 120
	b.RenewAt = "2027-02-01"
	if q := b.NormalizeAndValidate(); q != 107374182400 {
		t.Fatalf("unexpected quota: %d", q)
	}
	if eq := MonthlyEquivalentCost(b.MonthlyCost, b.BillingCycle); eq != 10 {
		t.Fatalf("expected monthly equivalent 10, got %v", eq)
	}
	ref := time.Date(2027, 2, 15, 12, 0, 0, 0, kernel.TrafficZone)
	start, end := CycleWindowIn(ref, 31, kernel.TrafficZone)
	if start.Format(time.DateOnly) != "2027-01-31" || end.Format(time.DateOnly) != "2027-02-28" {
		t.Fatalf("unexpected Feb clamped cycle window: %s -> %s", start, end)
	}
	cache := NewInboundCycleCache(8)
	ck := CycleCacheKey{NodeID: "node_hk", TodayKey: "2027-02-15"}
	cache.Store(ck, CycleCacheVal{
		HistoryGen: 3, DirExists: true, DirModNano: 100,
		UpSum: big.NewInt(10), DownSum: big.NewInt(20), BoundaryUp: big.NewInt(0), BoundaryDown: big.NewInt(0),
		Completeness: "complete",
	})
	up, down, _, _, comp, ok := cache.Lookup(ck, 3, true, 100)
	if !ok || up.Int64() != 10 || down.Int64() != 20 || comp != "complete" {
		t.Fatalf("unexpected cache lookup: ok=%v up=%v down=%v", ok, up, down)
	}
}
