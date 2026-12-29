package sbctl

import (
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
)

var trafficZone = time.FixedZone("Asia/Singapore", 8*60*60)

const hourlyRetentionDays = 62
const hourKey = "2006-01-02T15"

func historyPath(export, node, day string) string {
	return filepath.Join(filepath.Dir(export), "history", node, day+".json")
}

func hoursPath(export, node, day string) string {
	return filepath.Join(filepath.Dir(export), "history", node, day+".hours.json")
}

var historyCache = struct {
	sync.Mutex
	entries map[string]historyEntry
	bytes   int64
}{entries: map[string]historyEntry{}}

type historyEntry struct {
	modified time.Time
	size     int64
	inode    uint64
	document M
}

const historyCacheBytes = 32 << 20

func inode(info os.FileInfo) uint64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return uint64(st.Ino)
	}
	return 0
}

func historyDocument(path string) M {
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		check(err)
	}
	historyCache.Lock()
	entry, ok := historyCache.entries[path]
	historyCache.Unlock()
	if ok && entry.size == info.Size() && entry.inode == inode(info) && entry.modified.Equal(info.ModTime()) {
		return entry.document
	}
	document := object(read(path))
	historyCache.Lock()
	defer historyCache.Unlock()
	if prev, exists := historyCache.entries[path]; exists {
		historyCache.bytes -= prev.size
		delete(historyCache.entries, path)
	}
	for key, old := range historyCache.entries {
		if historyCache.bytes+info.Size() <= historyCacheBytes {
			break
		}
		historyCache.bytes -= old.size
		delete(historyCache.entries, key)
	}
	historyCache.entries[path] = historyEntry{info.ModTime(), info.Size(), inode(info), document}
	historyCache.bytes += info.Size()
	return document
}

func snapshotSeries(s Snapshot) M {
	groups := M{"inbounds": M{}, "outbounds": M{}, "local_users": M{}}
	for _, r := range s.Inbounds {
		mapping(groups["inbounds"])["inbound>>>"+r.identity()] = M{"upload_bytes": r.Upload, "download_bytes": r.Download}
	}
	for _, r := range s.Outbounds {
		mapping(groups["outbounds"])[r.Tag] = M{"upload_bytes": r.Upload, "download_bytes": r.Download}
	}
	for _, r := range s.LocalUsers {
		mapping(groups["local_users"])[r.Name] = M{"upload_bytes": r.Upload, "download_bytes": r.Download}
	}
	return groups
}

func recordTrafficDay(d *DB, node string, prev M, prevSnap *Snapshot, s Snapshot) {
	if s.SampledAt == nil {
		return
	}
	started := d.Value("SELECT started_at FROM history_nodes WHERE node_id=?", node)
	switchedLedger := prev != nil && str(prev["ledger_id"]) != s.LedgerID
	if started != nil && prev != nil && !switchedLedger && s.Seq <= integer(prev["seq"]) {
		return
	}
	end := stamp(*s.SampledAt)
	from := end
	var old Snapshot
	if prevSnap != nil {
		old = *prevSnap
	} else if prev != nil {
		decodeTrusted([]byte(str(prev["document"])), &old)
	}
	if started != nil && old.SampledAt != nil {
		from = stamp(*old.SampledAt)
	}
	if started == nil {
		d.Exec("INSERT INTO history_nodes VALUES (?,?)", node, *s.SampledAt)
	}
	badBaseline := switchedLedger || s.Quality.Integrity != "ok" || (started != nil && old.Quality.Integrity != "ok")
	incomplete := badBaseline || (started != nil && s.Quality.Gaps > old.Quality.Gaps)
	var delta M
	positive := false
	if started != nil && old.SampledAt != nil && !badBaseline {
		var missing bool
		delta, missing, positive = historyDelta(old, s)
		incomplete = incomplete || missing
	}
	for _, bin := range []historyBin{{"history_days", "day", time.DateOnly, 24 * time.Hour}, {"history_hours", "hour", hourKey, time.Hour}} {
		bin.record(d, node, from, end, delta, incomplete, positive)
	}
}

func bytesInt(v any) *big.Int {
	n := new(big.Int)
	if v != nil {
		if _, ok := n.SetString(str(v), 10); !ok || n.Sign() < 0 {
			fail("COUNTER_INVALID", "流量数据无效")
		}
	}
	return n
}

func (t Traffic) writeHistoryExport() {
	var rows, days []M
	hoursByDay := map[string][]M{}
	transaction(t.Path, false, func(d *DB) {
		rows = d.Rows("SELECT node_id,day,document FROM history_days WHERE dirty=1")
		days = d.Rows("SELECT DISTINCT node_id,substr(hour,1,10) AS day FROM history_hours WHERE dirty=1")
		for _, changed := range days {
			node, day := str(changed["node_id"]), str(changed["day"])
			hoursByDay[node+"/"+day] = d.Rows("SELECT hour,document FROM history_hours WHERE node_id=? AND hour>=? AND hour<=? ORDER BY hour", node, day+"T00", day+"T23")
		}
	})
	if len(rows) == 0 && len(days) == 0 {
		return
	}
	for _, row := range rows {
		atomicWrite(historyPath(t.Export, str(row["node_id"]), str(row["day"])), []byte(str(row["document"])), 0644)
	}
	type hourWrite struct {
		node, day string
		hours     []M
	}
	writtenHours := make([]hourWrite, 0, len(days))
	for _, changed := range days {
		node, day := str(changed["node_id"]), str(changed["day"])
		hours := hoursByDay[node+"/"+day]
		buckets := M{}
		for _, h := range hours {
			buckets[str(h["hour"])[11:]] = object([]byte(str(h["document"])))
		}
		path := hoursPath(t.Export, node, day)
		firstOfDay := !exists(path)
		atomicWrite(path, canonical(M{"hours": buckets}), 0644)
		writtenHours = append(writtenHours, hourWrite{node: node, day: day, hours: hours})
		if firstOfDay {
			if written, err := time.Parse(time.DateOnly, day); err == nil {
				pruneHourlyExports(filepath.Dir(path), written.AddDate(0, 0, -hourlyRetentionDays).Format(time.DateOnly))
			}
		}
	}
	transaction(t.Path, true, func(d *DB) {
		for _, row := range rows {
			d.Exec("UPDATE history_days SET dirty=0 WHERE node_id=? AND day=? AND document=?", row["node_id"], row["day"], row["document"])
		}
		for _, item := range writtenHours {
			for _, h := range item.hours {
				d.Exec("UPDATE history_hours SET dirty=0 WHERE node_id=? AND hour=? AND document=?", item.node, h["hour"], h["document"])
			}
		}
	})
}

func pruneHourlyExports(dir, cutoff string) {
	entries, err := os.ReadDir(dir)
	check(err)
	for _, entry := range entries {
		if day, ok := strings.CutSuffix(entry.Name(), ".hours.json"); ok && day < cutoff {
			check(os.Remove(filepath.Join(dir, entry.Name())))
		}
	}
}

func trafficDates(q url.Values) (time.Time, time.Time) {
	from, to := q.Get("from"), q.Get("to")
	if from == "" && to == "" {
		return time.Time{}, time.Time{}
	}
	start, a := time.ParseInLocation(time.DateOnly, from, trafficZone)
	finish, b := time.ParseInLocation(time.DateOnly, to, trafficZone)
	today := time.Now().In(trafficZone).Format(time.DateOnly)
	if a != nil || b != nil || from > to || to > today || finish.Sub(start) > 365*24*time.Hour {
		fail("DATE_RANGE_INVALID", "请选择有效日期，结束日期不能早于开始日期或晚于今天，最多查询 366 天", 422)
	}
	return start, finish.AddDate(0, 0, 1)
}
