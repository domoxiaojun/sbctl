// Package traffic implements traffic.db domain models, statistics manifests,
// host interface monotonic counter delta tracking, and bounded live-minute
// coalescing buffers.
package traffic

import (
	"encoding/json"
	"math"
	"math/big"
	"regexp"
	"sbctl/internal/kernel"
	"sbctl/internal/sqlitepool"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
)

type M = kernel.M
type DB = sqlitepool.DB

type InboundIdentity struct {
	Tag       string `json:"tag"`
	Protocol  string `json:"protocol"`
	Port      int    `json:"port"`
	InboundID string `json:"inbound_id,omitempty"`
}

type StatisticsManifest struct {
	Inbounds      []InboundIdentity `json:"inbounds"`
	Outbounds     []string          `json:"outbounds"`
	LocalUsers    []string          `json:"local_users"`
	TotalInbounds int               `json:"total_inbounds"`
}

func ValidStatName(s string) bool {
	if s == "" || len(s) > 256 || strings.Contains(s, ">>>") {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

const MaxHostInterfaceInterval = 3 * time.Minute

var (
	interfaceNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,14}$`)
	interfaceBootRE = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

type HostInterfaceSample struct {
	Name   string    `json:"name"`
	BootID string    `json:"boot_id"`
	Index  uint32    `json:"ifindex"`
	At     time.Time `json:"sampled_at"`
	RX     string    `json:"rx_bytes"`
	TX     string    `json:"tx_bytes"`
}

func ValidInterfaceName(name string) bool {
	return interfaceNameRE.MatchString(name)
}

func InterfaceCounter(value string) (uint64, bool) {
	n, e := strconv.ParseUint(value, 10, 64)
	return n, e == nil && strconv.FormatUint(n, 10) == value
}

func AddInterfaceBytes(before any, delta uint64) string {
	return new(big.Int).Add(kernel.BytesInt(before), new(big.Int).SetUint64(delta)).String()
}

func InterfaceStamp(ns any) any {
	n := kernel.Integer(ns)
	if n == 0 {
		return nil
	}
	return time.Unix(0, n).UTC().Format(time.RFC3339Nano)
}

type InterfaceDelta struct {
	RX, TX   uint64
	Interval time.Duration
	CrossDay bool
}

func UpdateInterfaceDay(d *DB, node, name, day string, delta InterfaceDelta, samples, gaps int) {
	old := d.One("SELECT * FROM host_interface_days WHERE node_id=? AND name=? AND day=?", node, name, day)
	var regular, boundary InterfaceDelta
	if delta.CrossDay {
		boundary = delta
	} else {
		regular = delta
	}
	d.Exec(`INSERT INTO host_interface_days(node_id,name,day,rx,tx,covered_ns,boundary_rx,boundary_tx,boundary_ns,samples,gaps) VALUES(?,?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(node_id,name,day) DO UPDATE SET rx=excluded.rx,tx=excluded.tx,covered_ns=covered_ns+excluded.covered_ns,boundary_rx=excluded.boundary_rx,boundary_tx=excluded.boundary_tx,boundary_ns=boundary_ns+excluded.boundary_ns,samples=samples+excluded.samples,gaps=gaps+excluded.gaps`,
		node, name, day,
		AddInterfaceBytes(old["rx"], regular.RX), AddInterfaceBytes(old["tx"], regular.TX), regular.Interval.Nanoseconds(),
		AddInterfaceBytes(old["boundary_rx"], boundary.RX), AddInterfaceBytes(old["boundary_tx"], boundary.TX), boundary.Interval.Nanoseconds(),
		samples, gaps)
}

func ParseHostInterfaceSample(raw any, received time.Time) (HostInterfaceSample, uint64, uint64, bool) {
	var s HostInterfaceSample
	if json.Unmarshal(kernel.Canonical(raw), &s) != nil || !ValidInterfaceName(s.Name) || !interfaceBootRE.MatchString(s.BootID) || s.Index == 0 || s.At.IsZero() || s.At.After(received.Add(5*time.Second)) || s.At.UnixNano() <= 0 || !time.Unix(0, s.At.UnixNano()).Equal(s.At) {
		return s, 0, 0, false
	}
	s.BootID = strings.ToLower(s.BootID)
	rx, rxOK := InterfaceCounter(s.RX)
	tx, txOK := InterfaceCounter(s.TX)
	if !rxOK || !txOK {
		return s, 0, 0, false
	}
	return s, rx, tx, true
}

func ReceiveHostInterfaceTx(d *DB, node string, s HostInterfaceSample, rx, tx uint64, received time.Time) string {
	previous := d.One("SELECT * FROM host_interfaces WHERE node_id=? ORDER BY sampled_ns DESC LIMIT 1", node)
	ns := s.At.UnixNano()
	if previous != nil && ns <= kernel.Integer(previous["sampled_ns"]) {
		return "ignored"
	}
	old := previous
	if previous != nil && previous["name"] != s.Name {
		old = d.One("SELECT * FROM host_interfaces WHERE node_id=? AND name=?", node, s.Name)
	}
	day := s.At.In(kernel.TrafficZone).Format(time.DateOnly)
	var delta InterfaceDelta
	var rateRX, rateTX any
	reason := ""
	if previous != nil {
		last := time.Unix(0, kernel.Integer(previous["sampled_ns"]))
		elapsed := s.At.Sub(last)
		oldRX, okRX := InterfaceCounter(kernel.Str(previous["raw_rx"]))
		oldTX, okTX := InterfaceCounter(kernel.Str(previous["raw_tx"]))
		switch {
		case previous["name"] != s.Name:
			reason = "interface_changed"
			prevName := kernel.Str(previous["name"])
			d.Exec("UPDATE host_interfaces SET gaps=gaps+1,last_gap_ns=?,last_gap_reason=? WHERE node_id=? AND name=?", ns, reason, node, prevName)
			UpdateInterfaceDay(d, node, prevName, day, InterfaceDelta{}, 0, 1)
		case previous["boot_id"] != s.BootID:
			reason = "boot_changed"
		case kernel.Integer(previous["ifindex"]) != int64(s.Index):
			reason = "interface_replaced"
		case !okRX || !okTX || rx < oldRX || tx < oldTX:
			reason = "counter_reset"
		case elapsed > MaxHostInterfaceInterval:
			reason = "sample_gap"
		default:
			delta = InterfaceDelta{RX: rx - oldRX, TX: tx - oldTX, Interval: elapsed, CrossDay: last.In(kernel.TrafficZone).Format(time.DateOnly) != day}
			rateRX = float64(delta.RX) / elapsed.Seconds()
			rateTX = float64(delta.TX) / elapsed.Seconds()
		}
	}
	first := kernel.Integer(old["first_ns"])
	if first == 0 {
		first = ns
	}
	lastGap := kernel.Integer(old["last_gap_ns"])
	lastReason := kernel.Str(old["last_gap_reason"])
	gap := 0
	if reason != "" {
		lastGap, lastReason, gap = ns, reason, 1
	}
	intervals := kernel.Integer(old["intervals"])
	if delta.Interval > 0 {
		intervals++
	}
	d.Exec(`INSERT INTO host_interfaces(node_id,name,boot_id,ifindex,first_ns,sampled_ns,received_ns,raw_rx,raw_tx,observed_rx,observed_tx,intervals,samples,gaps,last_gap_ns,last_gap_reason,rate_rx,rate_tx) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)
   ON CONFLICT(node_id,name) DO UPDATE SET boot_id=excluded.boot_id,ifindex=excluded.ifindex,sampled_ns=excluded.sampled_ns,received_ns=excluded.received_ns,raw_rx=excluded.raw_rx,raw_tx=excluded.raw_tx,observed_rx=excluded.observed_rx,observed_tx=excluded.observed_tx,intervals=excluded.intervals,samples=samples+1,gaps=gaps+excluded.gaps,last_gap_ns=excluded.last_gap_ns,last_gap_reason=excluded.last_gap_reason,rate_rx=excluded.rate_rx,rate_tx=excluded.rate_tx`,
		node, s.Name, s.BootID, s.Index, first, ns, received.UnixNano(), s.RX, s.TX,
		AddInterfaceBytes(old["observed_rx"], delta.RX), AddInterfaceBytes(old["observed_tx"], delta.TX),
		intervals, 1, gap, lastGap, lastReason, rateRX, rateTX)
	UpdateInterfaceDay(d, node, s.Name, day, delta, 1, gap)
	return "recorded"
}

const LiveMinuteRetention = 7 * 24 * time.Hour

type LiveSampleInput struct {
	RateValid         bool
	SampledAt         time.Time
	UploadBps         int64
	DownloadBps       int64
	ActiveConnections int
}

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

type liveDropKey struct {
	dbPath string
	node   string
}

type LiveMinuteBuffer struct {
	mu         sync.Mutex
	flushMu    sync.Mutex
	pending    map[liveMinuteBufKey]*pendingLiveMinute
	lastPruned map[string]int64
	dropGen    map[liveDropKey]uint64
}

func NewLiveMinuteBuffer() *LiveMinuteBuffer {
	return &LiveMinuteBuffer{
		pending:    map[liveMinuteBufKey]*pendingLiveMinute{},
		lastPruned: map[string]int64{},
		dropGen:    map[liveDropKey]uint64{},
	}
}

func addInt64Sat(a, b int64) int64 {
	if b <= 0 {
		return a
	}
	if a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func (b *LiveMinuteBuffer) Buffer(dbPath, node string, s LiveSampleInput, received time.Time) {
	if s.SampledAt.IsZero() || s.SampledAt.Before(received.Add(-LiveMinuteRetention)) {
		return
	}
	minute := s.SampledAt.UTC().Truncate(time.Minute).Unix()
	ns := s.SampledAt.UnixNano()
	baselineSamples := int64(1)
	var up, down int64
	if s.RateValid {
		baselineSamples = 0
		if s.UploadBps > 0 {
			up = s.UploadBps
		}
		if s.DownloadBps > 0 {
			down = s.DownloadBps
		}
	}
	active := int64(max(0, s.ActiveConnections))
	key := liveMinuteBufKey{dbPath: dbPath, node: node, minute: minute}
	b.mu.Lock()
	defer b.mu.Unlock()
	cur := b.pending[key]
	if cur == nil {
		if len(b.pending) >= 4096 {
			return
		}
		b.pending[key] = &pendingLiveMinute{
			lastNS:          ns,
			samples:         1,
			baselineSamples: baselineSamples,
			upSum:           up,
			downSum:         down,
			activeSum:       active,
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
	cur.upSum = addInt64Sat(cur.upSum, up)
	cur.downSum = addInt64Sat(cur.downSum, down)
	cur.activeSum = addInt64Sat(cur.activeSum, active)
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

func (b *LiveMinuteBuffer) Drop(dbPath, node string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	// Increment drop generation so an in-flight Flush will not resurrect dropped rows.
	b.dropGen[liveDropKey{dbPath: dbPath, node: node}]++
	if node == "" {
		b.dropGen[liveDropKey{dbPath: dbPath, node: ""}]++
	}
	for k := range b.pending {
		if k.dbPath == dbPath && (node == "" || k.node == node) {
			delete(b.pending, k)
		}
	}
}

func (b *LiveMinuteBuffer) currentDropGenLocked(dbPath, node string) (uint64, uint64) {
	return b.dropGen[liveDropKey{dbPath: dbPath, node: ""}], b.dropGen[liveDropKey{dbPath: dbPath, node: node}]
}

func (b *LiveMinuteBuffer) PruneIfDue(d *DB, dbPath string, received time.Time) {
	cutoffMinute := received.Add(-LiveMinuteRetention).Truncate(time.Minute).Unix()
	b.mu.Lock()
	prev := b.lastPruned[dbPath]
	b.mu.Unlock()
	if prev >= cutoffMinute {
		return
	}
	d.Exec("DELETE FROM live_minutes WHERE minute<?", cutoffMinute)
	b.mu.Lock()
	if b.lastPruned[dbPath] < cutoffMinute {
		b.lastPruned[dbPath] = cutoffMinute
	}
	b.mu.Unlock()
}

func (b *LiveMinuteBuffer) Flush(dbPath string, runWriteTx func(path string, fn func(*DB)), onError func(err error)) {
	if dbPath == "" {
		return
	}
	b.flushMu.Lock()
	defer b.flushMu.Unlock()
	type flushItem struct {
		key       liveMinuteBufKey
		val       *pendingLiveMinute
		allGen    uint64
		nodeGen   uint64
	}
	var items []flushItem
	b.mu.Lock()
	for k, v := range b.pending {
		if k.dbPath == dbPath {
			ag, ng := b.currentDropGenLocked(dbPath, k.node)
			items = append(items, flushItem{key: k, val: v, allGen: ag, nodeGen: ng})
			delete(b.pending, k)
		}
	}
	b.mu.Unlock()
	if len(items) == 0 || !kernel.Exists(dbPath) {
		return
	}
	if err := kernel.Attempt(func() {
		var maxReceived time.Time
		runWriteTx(dbPath, func(d *DB) {
			for _, it := range items {
				b.mu.Lock()
				ag, ng := b.currentDropGenLocked(dbPath, it.key.node)
				b.mu.Unlock()
				if ag != it.allGen || ng != it.nodeGen {
					continue
				}
				v := it.val
				if v.received.After(maxReceived) {
					maxReceived = v.received
				}
				// Disjoint batches popped from b.pending may arrive out of order relative to FlushNodeTx;
				// merge with max(last_ns) rather than dropping earlier batches.
				d.Exec(`INSERT INTO live_minutes(node_id,minute,last_ns,samples,baseline_samples,upload_sum,download_sum,active_sum,upload_peak,download_peak)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id,minute) DO UPDATE SET last_ns=max(live_minutes.last_ns,excluded.last_ns),samples=live_minutes.samples+excluded.samples,baseline_samples=live_minutes.baseline_samples+excluded.baseline_samples,
 upload_sum=live_minutes.upload_sum+excluded.upload_sum,download_sum=live_minutes.download_sum+excluded.download_sum,
 active_sum=live_minutes.active_sum+excluded.active_sum,upload_peak=max(live_minutes.upload_peak,excluded.upload_peak),
 download_peak=max(live_minutes.download_peak,excluded.download_peak)`,
					it.key.node, it.key.minute, v.lastNS, v.samples, v.baselineSamples, v.upSum, v.downSum, v.activeSum, v.upPeak, v.downPeak)
			}
			if !maxReceived.IsZero() {
				b.PruneIfDue(d, dbPath, maxReceived)
			}
		})
	}); err != nil {
		b.mu.Lock()
		for _, it := range items {
			ag, ng := b.currentDropGenLocked(dbPath, it.key.node)
			if ag != it.allGen || ng != it.nodeGen {
				continue
			}
			if cur, existsCur := b.pending[it.key]; existsCur {
				cur.samples += it.val.samples
				cur.baselineSamples += it.val.baselineSamples
				cur.upSum = addInt64Sat(cur.upSum, it.val.upSum)
				cur.downSum = addInt64Sat(cur.downSum, it.val.downSum)
				cur.activeSum = addInt64Sat(cur.activeSum, it.val.activeSum)
				if it.val.upPeak > cur.upPeak {
					cur.upPeak = it.val.upPeak
				}
				if it.val.downPeak > cur.downPeak {
					cur.downPeak = it.val.downPeak
				}
				if it.val.lastNS > cur.lastNS {
					cur.lastNS = it.val.lastNS
				}
				if it.val.received.After(cur.received) {
					cur.received = it.val.received
				}
			} else if len(b.pending) < 4096 {
				b.pending[it.key] = it.val
			}
		}
		b.mu.Unlock()
		if onError != nil {
			onError(err)
		}
	}
}

func (b *LiveMinuteBuffer) FlushNodeTx(d *DB, dbPath, node string) {
	if dbPath == "" || node == "" {
		return
	}
	type flushItem struct {
		key liveMinuteBufKey
		val *pendingLiveMinute
	}
	var items []flushItem
	b.mu.Lock()
	for k, v := range b.pending {
		if k.dbPath == dbPath && k.node == node {
			items = append(items, flushItem{key: k, val: v})
			delete(b.pending, k)
		}
	}
	b.mu.Unlock()
	for _, it := range items {
		v := it.val
		d.Exec(`INSERT INTO live_minutes(node_id,minute,last_ns,samples,baseline_samples,upload_sum,download_sum,active_sum,upload_peak,download_peak)
 VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id,minute) DO UPDATE SET last_ns=max(live_minutes.last_ns,excluded.last_ns),samples=live_minutes.samples+excluded.samples,baseline_samples=live_minutes.baseline_samples+excluded.baseline_samples,
 upload_sum=live_minutes.upload_sum+excluded.upload_sum,download_sum=live_minutes.download_sum+excluded.download_sum,
 active_sum=live_minutes.active_sum+excluded.active_sum,upload_peak=max(live_minutes.upload_peak,excluded.upload_peak),
 download_peak=max(live_minutes.download_peak,excluded.download_peak)`,
			it.key.node, it.key.minute, v.lastNS, v.samples, v.baselineSamples, v.upSum, v.downSum, v.activeSum, v.upPeak, v.downPeak)
	}
}

func (b *LiveMinuteBuffer) RecordTx(d *DB, node string, s LiveSampleInput, received time.Time) {
	if s.SampledAt.IsZero() || s.SampledAt.Before(received.Add(-LiveMinuteRetention)) {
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
 download_peak=max(live_minutes.download_peak,excluded.download_peak) WHERE excluded.last_ns>live_minutes.last_ns`,
		node, minute, s.SampledAt.UnixNano(), baselineSamples, up, down, s.ActiveConnections, up, down)
	b.PruneIfDue(d, d.Path(), received)
}

type FinishedLiveMinute struct {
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

func (r FinishedLiveMinute) ValidCounts() bool {
	if r.Samples < 0 || r.BaselineSamples < 0 || r.BaselineSamples > 60000 || r.Samples > 60000-r.BaselineSamples || r.Samples+r.BaselineSamples == 0 {
		return false
	}
	if r.Active < 0 || r.BaselineActiveSum < 0 || r.Active > math.MaxInt64-r.BaselineActiveSum || (r.BaselineSamples == 0 && r.BaselineActiveSum != 0) {
		return false
	}
	if r.Samples == 0 {
		return r.Active == 0 && r.Up == 0 && r.Down == 0 && r.UpPeak == 0 && r.DownPeak == 0
	}
	withinProduct := func(sum, peak, samples int64) bool {
		q, rem := sum/samples, sum%samples
		return q < peak || (q == peak && rem == 0)
	}
	return r.UpPeak >= 0 && r.DownPeak >= 0 && r.Up >= r.UpPeak && r.Down >= r.DownPeak &&
		withinProduct(r.Up, r.UpPeak, r.Samples) && withinProduct(r.Down, r.DownPeak, r.Samples)
}

func ParseFinishedMinutes(raw any, received time.Time) []FinishedLiveMinute {
	if raw == nil {
		return nil
	}
	var rows []FinishedLiveMinute
	encoded := kernel.Canonical(raw)
	var fields []M
	kernel.Decode(encoded, &fields)
	if len(fields) > 60 {
		kernel.Fail("MINUTE_HISTORY_INVALID", "每次最多补报 60 个分钟桶", 422)
	}
	for _, row := range fields {
		for _, field := range []string{"minute", "samples", "upload_sum", "download_sum", "active_sum", "upload_peak", "download_peak"} {
			if row[field] == nil {
				kernel.Fail("MINUTE_HISTORY_INVALID", "分钟桶缺少样本字段", 422)
			}
		}
	}
	kernel.Decode(encoded, &rows)
	var previous time.Time
	for _, r := range rows {
		minute, err := time.Parse(time.RFC3339, r.Minute)
		if err != nil || r.Minute != minute.UTC().Truncate(time.Minute).Format(time.RFC3339) || !minute.After(previous) || minute.Add(time.Minute).After(received.Add(5*time.Second)) || !r.ValidCounts() {
			kernel.Fail("MINUTE_HISTORY_INVALID", "分钟桶的时间、顺序或计数无效", 422)
		}
		previous = minute
	}
	return rows
}

func ReceiveFinishedMinutesTx(d *DB, node, ledger string, rows []FinishedLiveMinute, received time.Time) string {
	if len(rows) == 0 {
		return ""
	}
	if kernel.Str(d.Value("SELECT ledger_id FROM snapshots WHERE node_id=?", node)) != ledger {
		kernel.Fail("LEDGER_CHANGED", "补报分钟与当前账本身份不一致", 409)
	}
	for _, r := range rows {
		minute := kernel.Stamp(r.Minute)
		end := minute.Add(time.Minute).UnixNano()
		if minute.Before(received.Truncate(time.Minute).Add(-LiveMinuteRetention)) {
			continue
		}
		d.Exec(`INSERT INTO live_minutes(node_id,minute,last_ns,samples,baseline_samples,upload_sum,download_sum,active_sum,upload_peak,download_peak)
   VALUES(?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id,minute) DO UPDATE SET last_ns=excluded.last_ns,samples=excluded.samples,baseline_samples=excluded.baseline_samples,
   upload_sum=excluded.upload_sum,download_sum=excluded.download_sum,active_sum=excluded.active_sum,upload_peak=excluded.upload_peak,download_peak=excluded.download_peak
   WHERE live_minutes.last_ns<excluded.last_ns OR (live_minutes.last_ns=excluded.last_ns AND live_minutes.baseline_samples=0 AND excluded.baseline_samples>0)`,
			node, minute.Unix(), end, r.Samples+r.BaselineSamples, r.BaselineSamples, r.Up, r.Down, r.Active+r.BaselineActiveSum, r.UpPeak, r.DownPeak)
	}
	return rows[len(rows)-1].Minute
}
