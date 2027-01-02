package user

import (
	"math/big"
	"testing"
	"time"
)

func TestQuotaViewAndUserinfoThresholds(t *testing.T) {
	t.Parallel()
	qv := ComputeQuotaView(
		RawManagedTraffic{Upload: big.NewInt(500), Download: big.NewInt(400)},
		QuotaBaseline{UploadOffset: big.NewInt(100), DownloadOffset: big.NewInt(0)},
		"1000",
	)
	if qv.Used.Int64() != 800 || qv.State != "warning" || qv.UsedPercent != 80 {
		t.Fatalf("unexpected quota view: %+v", qv)
	}
	ui := BuildSubscriptionUserinfo(qv, M{"quota_limit_bytes": "1000", "expires_at": "2027-05-01T00:00:00Z"})
	up, down, total, exp := ParseSubscriptionUserinfo(ui)
	if up != "400" || down != "400" || total != "1000" || exp == "" {
		t.Fatalf("unexpected parsed userinfo: %s", ui)
	}
	nowStr := time.Now().UTC().Format(time.RFC3339Nano)
	if ShouldSyncUserinfoWithLast(nowStr, ui, "upload=401; download=400; total=1000; expire="+exp) {
		t.Fatal("1-byte delta within 5m interval should not trigger noisy userinfo sync")
	}
}
