package traffic

import (
	"testing"
	"time"
)

func TestHostInterfaceParserAndLiveMinuteBuffer(t *testing.T) {
	t.Parallel()
	if !ValidStatName("anytls-in") || ValidStatName("bad>>>sep") {
		t.Fatal("unexpected ValidStatName result")
	}
	nowTime := time.Now().UTC().Truncate(time.Second)
	s, rx, tx, ok := ParseHostInterfaceSample(M{
		"name":       "eth0",
		"boot_id":    "01234567-89ab-cdef-0123-456789abcdef",
		"ifindex":    2,
		"sampled_at": nowTime.Format(time.RFC3339Nano),
		"rx_bytes":   "1024",
		"tx_bytes":   "2048",
	}, nowTime)
	if !ok || s.Name != "eth0" || rx != 1024 || tx != 2048 {
		t.Fatalf("unexpected interface sample parse: ok=%v s=%+v rx=%d tx=%d", ok, s, rx, tx)
	}

	buf := NewLiveMinuteBuffer()
	buf.Buffer("mem.db", "node_hk", LiveSampleInput{
		RateValid: true, SampledAt: nowTime, UploadBps: 100, DownloadBps: 200, ActiveConnections: 5,
	}, nowTime)
	buf.Buffer("mem.db", "node_hk", LiveSampleInput{
		RateValid: true, SampledAt: nowTime.Add(5 * time.Second), UploadBps: 300, DownloadBps: 150, ActiveConnections: 7,
	}, nowTime.Add(5*time.Second))
	buf.Drop("mem.db", "node_hk")
}
