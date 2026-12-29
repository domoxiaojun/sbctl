package sbctl

import (
	"sync"
	"time"
)

const liveMinuteRetention = 7 * 24 * time.Hour

type liveMinuteBufKey struct {
	dbPath string
	node   string
	minute int64
}

type pendingLiveMinute struct {
	lastNS          int64
	samples         int64
	baselineSamples int64
	upSum           int64
	downSum         int64
	activeSum       int64
	upPeak          int64
	downPeak        int64
	received        time.Time
}

var liveMinuteBuffer = struct {
	sync.Mutex
	pending    map[liveMinuteBufKey]*pendingLiveMinute
	lastPruned map[string]int64
}{
	pending:    map[liveMinuteBufKey]*pendingLiveMinute{},
	lastPruned: map[string]int64{},
}

func bufferLiveMinute(dbPath, node string, s *liveSample, received time.Time) {
	if s == nil || s.SampledAt.Before(received.Add(-liveMinuteRetention)) {
		return
	}
	minute := s.SampledAt.UTC().Truncate(time.Minute).Unix()
	ns := s.SampledAt.UnixNano()
	baselineSamples := int64(1)
	var up, down int64
	if s.RateValid {
		baselineSamples, up, down = 0, s.UploadBps, s.DownloadBps
	}
	key := liveMinuteBufKey{dbPath: dbPath, node: node, minute: minute}
	liveMinuteBuffer.Lock()
	defer liveMinuteBuffer.Unlock()
	cur := liveMinuteBuffer.pending[key]
	if cur == nil {
		liveMinuteBuffer.pending[key] = &pendingLiveMinute{
			lastNS:          ns,
			samples:         1,
			baselineSamples: baselineSamples,
			upSum:           up,
			downSum:         down,
			activeSum:       int64(s.ActiveConnections),
			upPeak:          up,
			downPeak:        down,
			received:        received,
		}
		return
	}
	if ns <= cur.lastNS {
		return
	}
	cur.lastNS = ns
	cur.samples++
	cur.baselineSamples += baselineSamples
	cur.upSum += up
	cur.downSum += down
	cur.activeSum += int64(s.ActiveConnections)
	if up > cur.upPeak {
		cur.upPeak = up
	}
	if down > cur.downPeak {
		cur.downPeak = down
	}
	if received.After(cur.received) {
		cur.received = received
	}
}

func dropBufferedLiveMinutes(dbPath, node string) {
	liveMinuteBuffer.Lock()
	defer liveMinuteBuffer.Unlock()
	for k := range liveMinuteBuffer.pending {
		if k.dbPath == dbPath && (node == "" || k.node == node) {
			delete(liveMinuteBuffer.pending, k)
		}
	}
}

func flushPendingLiveMinutes(dbPath string) {
	if dbPath == "" {
		return
	}
	type flushItem struct {
		key liveMinuteBufKey
		val *pendingLiveMinute
	}
	var items []flushItem
	liveMinuteBuffer.Lock()
	for k, v := range liveMinuteBuffer.pending {
		if k.dbPath == dbPath {
			items = append(items, flushItem{key: k, val: v})
			delete(liveMinuteBuffer.pending, k)
		}
	}
	liveMinuteBuffer.Unlock()
	if len(items) == 0 || !exists(dbPath) {
		return
	}
	if err := Attempt(func() {
		var maxReceived time.Time
		transaction(dbPath, true, func(d *DB) {
			for _, it := range items {
				v := it.val
				if v.received.After(maxReceived) {
					maxReceived = v.received
				}
				d.Exec(`INSERT INTO live_minutes(node_id,minute,last_ns,samples,baseline_samples,upload_sum,download_sum,active_sum,upload_peak,download_peak)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id,minute) DO UPDATE SET last_ns=excluded.last_ns,samples=live_minutes.samples+excluded.samples,baseline_samples=live_minutes.baseline_samples+excluded.baseline_samples,
 upload_sum=live_minutes.upload_sum+excluded.upload_sum,download_sum=live_minutes.download_sum+excluded.download_sum,
 active_sum=live_minutes.active_sum+excluded.active_sum,upload_peak=max(live_minutes.upload_peak,excluded.upload_peak),
 download_peak=max(live_minutes.download_peak,excluded.download_peak) WHERE excluded.last_ns>live_minutes.last_ns`,
					it.key.node, it.key.minute, v.lastNS, v.samples, v.baselineSamples, v.upSum, v.downSum, v.activeSum, v.upPeak, v.downPeak)
			}
			pruneLiveMinutesIfDue(d, dbPath, maxReceived)
		})
	}); err != nil {
		logInternalError("flush_live_minutes", err)
	}
}
