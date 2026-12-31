package sbctl

import (
	"math"
	"net/url"
	"strconv"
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
	flushMu    sync.Mutex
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
	liveMinuteBuffer.flushMu.Lock()
	defer liveMinuteBuffer.flushMu.Unlock()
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
		// Re-merge failed items back into buffer (bounded) so transient SQLite errors do not lose samples.
		liveMinuteBuffer.Lock()
		for _, it := range items {
			if len(liveMinuteBuffer.pending) >= 4096 {
				break
			}
			if cur, existsCur := liveMinuteBuffer.pending[it.key]; existsCur {
				cur.samples += it.val.samples
				cur.baselineSamples += it.val.baselineSamples
				cur.upSum += it.val.upSum
				cur.downSum += it.val.downSum
				cur.activeSum += it.val.activeSum
				if it.val.upPeak > cur.upPeak {
					cur.upPeak = it.val.upPeak
				}
				if it.val.downPeak > cur.downPeak {
					cur.downPeak = it.val.downPeak
				}
				if it.val.lastNS > cur.lastNS {
					cur.lastNS = it.val.lastNS
				}
			} else {
				liveMinuteBuffer.pending[it.key] = it.val
			}
		}
		liveMinuteBuffer.Unlock()
		logInternalError("flush_live_minutes", err)
	}
}

func flushNodePendingLiveMinutesTx(d *DB, dbPath, node string) {
	if dbPath == "" || node == "" {
		return
	}
	type flushItem struct {
		key liveMinuteBufKey
		val *pendingLiveMinute
	}
	var items []flushItem
	liveMinuteBuffer.Lock()
	for k, v := range liveMinuteBuffer.pending {
		if k.dbPath == dbPath && k.node == node {
			items = append(items, flushItem{key: k, val: v})
			delete(liveMinuteBuffer.pending, k)
		}
	}
	liveMinuteBuffer.Unlock()
	for _, it := range items {
		v := it.val
		d.Exec(`INSERT INTO live_minutes(node_id,minute,last_ns,samples,baseline_samples,upload_sum,download_sum,active_sum,upload_peak,download_peak)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id,minute) DO UPDATE SET last_ns=excluded.last_ns,samples=live_minutes.samples+excluded.samples,baseline_samples=live_minutes.baseline_samples+excluded.baseline_samples,
 upload_sum=live_minutes.upload_sum+excluded.upload_sum,download_sum=live_minutes.download_sum+excluded.download_sum,
 active_sum=live_minutes.active_sum+excluded.active_sum,upload_peak=max(live_minutes.upload_peak,excluded.upload_peak),
 download_peak=max(live_minutes.download_peak,excluded.download_peak) WHERE excluded.last_ns>live_minutes.last_ns`,
			it.key.node, it.key.minute, v.lastNS, v.samples, v.baselineSamples, v.upSum, v.downSum, v.activeSum, v.upPeak, v.downPeak)
	}
}

func pruneLiveMinutesIfDue(d *DB, dbPath string, received time.Time) {
	cutoffMinute := received.Add(-liveMinuteRetention).Truncate(time.Minute).Unix()
	liveMinuteBuffer.Lock()
	prev := liveMinuteBuffer.lastPruned[dbPath]
	if prev >= cutoffMinute {
		liveMinuteBuffer.Unlock()
		return
	}
	liveMinuteBuffer.lastPruned[dbPath] = cutoffMinute
	liveMinuteBuffer.Unlock()
	d.Exec("DELETE FROM live_minutes WHERE minute<?", cutoffMinute)
}

// A node may retry the same telemetry request after the controller restarts. The
// last accepted sample time is committed in the same row as its minute totals.
func recordLiveMinute(d *DB, node string, s *liveSample, received time.Time) {
	if s == nil || s.SampledAt.Before(received.Add(-liveMinuteRetention)) {
		return
	}
	minute := s.SampledAt.UTC().Truncate(time.Minute).Unix()
	baselineSamples := 1
	var up, down int64
	if s.RateValid {
		baselineSamples, up, down = 0, s.UploadBps, s.DownloadBps
	}
	d.Exec(`INSERT INTO live_minutes(node_id,minute,last_ns,samples,baseline_samples,upload_sum,download_sum,active_sum,upload_peak,download_peak)
 VALUES(?,?,?,1,?,?,?,?,?,?) ON CONFLICT(node_id,minute) DO UPDATE SET last_ns=excluded.last_ns,samples=live_minutes.samples+1,baseline_samples=live_minutes.baseline_samples+excluded.baseline_samples,
 upload_sum=live_minutes.upload_sum+excluded.upload_sum,download_sum=live_minutes.download_sum+excluded.download_sum,
 active_sum=live_minutes.active_sum+excluded.active_sum,upload_peak=max(live_minutes.upload_peak,excluded.upload_peak),
 download_peak=max(live_minutes.download_peak,excluded.download_peak) WHERE excluded.last_ns>live_minutes.last_ns`, node, minute, s.SampledAt.UnixNano(), baselineSamples, up, down, s.ActiveConnections, up, down)
	d.Exec("DELETE FROM live_minutes WHERE minute<?", received.Add(-liveMinuteRetention).Truncate(time.Minute).Unix())
}

func (v Views) liveMinutes(q url.Values, nowTime time.Time) M {
	filterNodes := parseNodeFilter(q)
	minutes := 60
	if raw := q.Get("minutes"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 1440 {
			fail("DATE_RANGE_INVALID", "分钟窗口须为 1 至 1440", 422)
		}
		minutes = n
	}
	nowTime = nowTime.UTC()
	limit := nowTime.Truncate(time.Minute).Add(time.Minute)
	end := limit
	if raw := q.Get("to"); raw != "" {
		value, err := time.Parse(time.RFC3339, raw)
		if err != nil {
			fail("DATE_RANGE_INVALID", "分钟回看的结束时间无效", 422)
		}
		end = value.UTC().Truncate(time.Minute)
	}
	start := end.Add(-time.Duration(minutes) * time.Minute)
	oldest := limit.Add(-liveMinuteRetention)
	if end.After(limit) || !end.After(oldest) {
		fail("DATE_RANGE_INVALID", "分钟历史最多保留 7 天", 422)
	}
	if start.Before(oldest) {
		start = oldest
	}
	nodes := v.liveNodeIDsFor(filterNodes)
	points := make([]M, 0, minutes)
	for tm := start; tm.Before(end); tm = tm.Add(time.Minute) {
		points = append(points, M{"timestamp": tm.Format(time.RFC3339), "sampled_nodes": 0, "rate_nodes": 0, "sample_count": 0, "rate_sample_count": 0, "avg_upload_bps": nil, "avg_download_bps": nil, "avg_active_connections": nil, "peak_node_upload_bps": nil, "peak_node_download_bps": nil})
	}
	if len(nodes) > 0 && exists(v.Settings.TrafficDB) {
		flushPendingLiveMinutes(v.Settings.TrafficDB)
		readTrafficDB(v.Settings.TrafficDB, func(d *DB) {
			args := []any{start.Unix(), end.Unix()}
			filter := ""
			if clause, nodeArgs := nodeSQLIn("node_id", filterNodes); clause != "" {
				filter = " AND " + clause
				args = append(args, nodeArgs...)
			}
			rows := d.Rows(`SELECT minute,count(*) AS sampled_nodes,sum(samples>baseline_samples) AS rate_nodes,sum(samples) AS sample_count,sum(samples-baseline_samples) AS rate_sample_count,
   sum(upload_sum/nullif(samples-baseline_samples,0)) AS avg_upload_bps,sum(download_sum/nullif(samples-baseline_samples,0)) AS avg_download_bps,sum(active_sum/samples) AS avg_active_connections,
   max(upload_peak) FILTER (WHERE samples>baseline_samples) AS peak_node_upload_bps,max(download_peak) FILTER (WHERE samples>baseline_samples) AS peak_node_download_bps
   FROM live_minutes WHERE minute>=? AND minute<?`+filter+` GROUP BY minute ORDER BY minute`, args...)
			for _, row := range rows {
				n := integer(row["minute"])
				delete(row, "minute")
				merge(points[(n-start.Unix())/60], row)
			}
		})
	}
	return M{"as_of": nowTime.Format(time.RFC3339Nano), "from": start.Format(time.RFC3339), "to": end.Format(time.RFC3339), "retention_days": 7, "expected_node_count": len(nodes), "points": points}
}

// Completed node buckets replace provisional receiver-side samples. Setting last_ns
// to the exclusive minute end also prevents a delayed single sample from adding it twice.
type finishedLiveMinute struct {
	BaselineSamples   int64  `json:"baseline_samples,omitempty"`
	BaselineActiveSum int64  `json:"baseline_active_sum,omitempty"`
	Minute            string `json:"minute"`
	Samples           int64  `json:"samples"`
	Up                int64  `json:"upload_sum"`
	Down              int64  `json:"download_sum"`
	Active            int64  `json:"active_sum"`
	UpPeak            int64  `json:"upload_peak"`
	DownPeak          int64  `json:"download_peak"`
}

func finishedMinutes(raw any, received time.Time) []finishedLiveMinute {
	if raw == nil {
		return nil
	}
	var rows []finishedLiveMinute
	encoded := canonical(raw)
	var fields []M
	decode(encoded, &fields)
	if len(fields) > 60 {
		fail("MINUTE_HISTORY_INVALID", "每次最多补报 60 个分钟桶", 422)
	}
	for _, row := range fields {
		for _, field := range []string{"minute", "samples", "upload_sum", "download_sum", "active_sum", "upload_peak", "download_peak"} {
			if row[field] == nil {
				fail("MINUTE_HISTORY_INVALID", "分钟桶缺少样本字段", 422)
			}
		}
	}
	decode(encoded, &rows)
	var previous time.Time
	for _, r := range rows {
		minute, err := time.Parse(time.RFC3339, r.Minute)
		if err != nil || r.Minute != minute.UTC().Truncate(time.Minute).Format(time.RFC3339) || !minute.After(previous) || minute.Add(time.Minute).After(received.Add(5*time.Second)) || !r.validCounts() {
			fail("MINUTE_HISTORY_INVALID", "分钟桶的时间、顺序或计数无效", 422)
		}
		previous = minute
	}
	return rows
}
func (r finishedLiveMinute) validCounts() bool {
	if r.Samples < 0 || r.BaselineSamples < 0 || r.BaselineSamples > 60000 || r.Samples > 60000-r.BaselineSamples || r.Samples+r.BaselineSamples == 0 {
		return false
	}
	if r.Active < 0 || r.BaselineActiveSum < 0 || r.Active > math.MaxInt64-r.BaselineActiveSum || (r.BaselineSamples == 0 && r.BaselineActiveSum != 0) {
		return false
	}
	if r.Samples == 0 {
		return r.Active == 0 && r.Up == 0 && r.Down == 0 && r.UpPeak == 0 && r.DownPeak == 0
	}
	return r.UpPeak >= 0 && r.DownPeak >= 0 && r.Up >= r.UpPeak && r.Down >= r.DownPeak && float64(r.Up) <= float64(r.UpPeak)*float64(r.Samples) && float64(r.Down) <= float64(r.DownPeak)*float64(r.Samples)
}
func receiveFinishedMinutesTx(d *DB, node, ledger string, rows []finishedLiveMinute, received time.Time) string {
	if len(rows) == 0 {
		return ""
	}
	if str(d.Value("SELECT ledger_id FROM snapshots WHERE node_id=?", node)) != ledger {
		fail("LEDGER_CHANGED", "补报分钟与当前账本身份不一致", 409)
	}
	for _, r := range rows {
		minute := stamp(r.Minute)
		end := minute.Add(time.Minute).UnixNano()
		if minute.Before(received.Truncate(time.Minute).Add(-liveMinuteRetention)) {
			continue
		}
		d.Exec(`INSERT INTO live_minutes(node_id,minute,last_ns,samples,baseline_samples,upload_sum,download_sum,active_sum,upload_peak,download_peak)
   VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id,minute) DO UPDATE SET last_ns=excluded.last_ns,samples=excluded.samples,baseline_samples=excluded.baseline_samples,
   upload_sum=excluded.upload_sum,download_sum=excluded.download_sum,active_sum=excluded.active_sum,upload_peak=excluded.upload_peak,download_peak=excluded.download_peak
   WHERE live_minutes.last_ns<excluded.last_ns OR (live_minutes.last_ns=excluded.last_ns AND live_minutes.baseline_samples=0 AND excluded.baseline_samples>0)`, node, minute.Unix(), end, r.Samples+r.BaselineSamples, r.BaselineSamples, r.Up, r.Down, r.Active+r.BaselineActiveSum, r.UpPeak, r.DownPeak)
	}
	return rows[len(rows)-1].Minute
}

func (t Traffic) receiveFinishedMinutes(node, ledger string, rows []finishedLiveMinute, received time.Time) string {
	if len(rows) == 0 {
		return ""
	}
	var ack string
	transaction(t.Path, true, func(d *DB) {
		ack = receiveFinishedMinutesTx(d, node, ledger, rows, received)
	})
	return ack
}
