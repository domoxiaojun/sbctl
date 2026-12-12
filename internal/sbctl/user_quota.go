package sbctl

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type ResetUserQuota struct {
	Version *int64 `json:"version"`
	Reason  string `json:"reason"`
}

func (r *ResetUserQuota) Validate() {
	r.Reason = strings.TrimSpace(r.Reason)
	if r.Version == nil || *r.Version < 0 || utf8.RuneCountInString(r.Reason) < 1 || utf8.RuneCountInString(r.Reason) > 160 {
		fail("INVALID_REQUEST", "重置流量参数无效", 422)
	}
	for _, ch := range r.Reason {
		if ch < 32 || ch == 127 {
			fail("INVALID_REQUEST", "原因不能包含控制字符", 422)
		}
	}
}

type rawManagedTraffic struct {
	Upload   *big.Int
	Download *big.Int
}

type userQuotaBaseline struct {
	UploadOffset   *big.Int
	DownloadOffset *big.Int
	ResetAt        string
}

type UserQuotaView struct {
	RawUpload   *big.Int
	RawDownload *big.Int
	Upload      *big.Int
	Download    *big.Int
	Used        *big.Int
	Limit       *big.Int
	UsedPercent float64
	State       string
}

func nonNegativeBigInt(v *big.Int) *big.Int {
	if v == nil || v.Sign() <= 0 {
		return new(big.Int)
	}
	return new(big.Int).Set(v)
}

type nodeSnapshotTotalsEntry struct {
	sig    string
	totals map[string]rawManagedTraffic
}

type managedUserTotalsEntry struct {
	inode      uint64
	fullSig    string
	replSig    string
	lastUsed   time.Time
	replTotals map[string]rawManagedTraffic
	nodeCache  map[string]nodeSnapshotTotalsEntry
	totals     map[string]rawManagedTraffic
}

var managedUserTotalsCache = struct {
	sync.Mutex
	entries map[string]managedUserTotalsEntry
}{entries: map[string]managedUserTotalsEntry{}}

func cloneManagedUserTotals(src map[string]rawManagedTraffic) map[string]rawManagedTraffic {
	out := make(map[string]rawManagedTraffic, len(src))
	for k, v := range src {
		out[k] = rawManagedTraffic{
			Upload:   nonNegativeBigInt(v.Upload),
			Download: nonNegativeBigInt(v.Download),
		}
	}
	return out
}

func parseManagedUsersDoc(doc string) map[string]rawManagedTraffic {
	out := map[string]rawManagedTraffic{}
	if strings.TrimSpace(doc) == "" {
		return out
	}
	var partial struct {
		ManagedUsers []LedgerLocalUser `json:"managed_users"`
	}
	check(json.Unmarshal([]byte(doc), &partial))
	for _, u := range partial.ManagedUsers {
		if !strings.HasPrefix(u.Name, "usr_") {
			continue
		}
		cur, ok := out[u.Name]
		if !ok {
			cur = rawManagedTraffic{Upload: new(big.Int), Download: new(big.Int)}
		}
		cur.Upload.Add(cur.Upload, bytesInt(u.Upload))
		cur.Download.Add(cur.Download, bytesInt(u.Download))
		out[u.Name] = cur
	}
	return out
}

func mergeManagedUserTotals(into, src map[string]rawManagedTraffic) {
	for uid, u := range src {
		cur, ok := into[uid]
		if !ok {
			cur = rawManagedTraffic{Upload: new(big.Int), Download: new(big.Int)}
		}
		cur.Upload.Add(cur.Upload, nonNegativeBigInt(u.Upload))
		cur.Download.Add(cur.Download, nonNegativeBigInt(u.Download))
		into[uid] = cur
	}
}

func loadManagedUserTotals(trafficDB string) (map[string]rawManagedTraffic, error) {
	if strings.TrimSpace(trafficDB) == "" {
		return map[string]rawManagedTraffic{}, nil
	}
	var totals map[string]rawManagedTraffic
	missing := false
	err := Attempt(func() {
		info, statErr := os.Stat(trafficDB)
		if statErr != nil {
			if os.IsNotExist(statErr) {
				missing = true
				return
			}
			check(statErr)
		}
		ino := inode(info)
		readTrafficDB(trafficDB, func(d *DB) {
			hasRep := d.Value("SELECT 1 FROM sqlite_master WHERE type='table' AND name='ledger_replacements'") != nil
			hasSnap := d.Value("SELECT 1 FROM sqlite_master WHERE type='table' AND name='snapshots'") != nil
			var repMeta, snapMeta []M
			if hasRep {
				repMeta = d.Rows("SELECT node_id,ledger_id,source_checksum,registered_at,length(document) AS doc_len FROM ledger_replacements ORDER BY node_id,ledger_id")
			}
			if hasSnap {
				snapMeta = d.Rows("SELECT node_id,ledger_id,seq,checksum,synced_at,length(document) AS doc_len FROM snapshots ORDER BY node_id")
			}
			replSig := digest(repMeta)
			fullSig := digest(M{"r": replSig, "s": snapMeta})

			managedUserTotalsCache.Lock()
			entry, ok := managedUserTotalsCache.entries[trafficDB]
			if ok && entry.inode == ino && entry.fullSig == fullSig {
				entry.lastUsed = time.Now()
				managedUserTotalsCache.entries[trafficDB] = entry
				totals = cloneManagedUserTotals(entry.totals)
				managedUserTotalsCache.Unlock()
				return
			}
			var baseEntry managedUserTotalsEntry
			hasBase := ok && entry.inode == ino
			if hasBase {
				baseEntry = entry
			}
			managedUserTotalsCache.Unlock()

			replChanged := !hasBase || baseEntry.replSig != replSig
			nextReplTotals := map[string]rawManagedTraffic{}
			if replChanged {
				if hasRep {
					for _, row := range d.Rows("SELECT document FROM ledger_replacements") {
						mergeManagedUserTotals(nextReplTotals, parseManagedUsersDoc(str(row["document"])))
					}
				}
			} else {
				nextReplTotals = baseEntry.replTotals
			}

			nextNodeCache := make(map[string]nodeSnapshotTotalsEntry, len(snapMeta))
			var dirtyNodes []string
			nodeSigByID := make(map[string]string, len(snapMeta))
			for _, sm := range snapMeta {
				nid := str(sm["node_id"])
				nSig := digest(sm)
				nodeSigByID[nid] = nSig
				if hasBase {
					if cachedNode, found := baseEntry.nodeCache[nid]; found && cachedNode.sig == nSig {
						nextNodeCache[nid] = cachedNode
						continue
					}
				}
				dirtyNodes = append(dirtyNodes, nid)
			}
			if len(dirtyNodes) > 0 && hasSnap {
				ph := make([]string, len(dirtyNodes))
				args := make([]any, len(dirtyNodes))
				for i, nid := range dirtyNodes {
					ph[i] = "?"
					args[i] = nid
				}
				for _, row := range d.Rows("SELECT node_id,document FROM snapshots WHERE node_id IN ("+strings.Join(ph, ",")+")", args...) {
					nid := str(row["node_id"])
					nextNodeCache[nid] = nodeSnapshotTotalsEntry{
						sig:    nodeSigByID[nid],
						totals: parseManagedUsersDoc(str(row["document"])),
					}
				}
			}

			computed := make(map[string]rawManagedTraffic)
			mergeManagedUserTotals(computed, nextReplTotals)
			for _, nc := range nextNodeCache {
				mergeManagedUserTotals(computed, nc.totals)
			}

			managedUserTotalsCache.Lock()
			if len(managedUserTotalsCache.entries) >= 16 {
				var oldestKey string
				var oldestTime time.Time
				for k, cand := range managedUserTotalsCache.entries {
					if oldestKey == "" || cand.lastUsed.Before(oldestTime) {
						oldestKey, oldestTime = k, cand.lastUsed
					}
				}
				if oldestKey != "" {
					delete(managedUserTotalsCache.entries, oldestKey)
				}
			}
			managedUserTotalsCache.entries[trafficDB] = managedUserTotalsEntry{
				inode:      ino,
				fullSig:    fullSig,
				replSig:    replSig,
				lastUsed:   time.Now(),
				replTotals: nextReplTotals,
				nodeCache:  nextNodeCache,
				totals:     cloneManagedUserTotals(computed),
			}
			managedUserTotalsCache.Unlock()
			totals = computed
		})
	})
	if err != nil {
		return nil, err
	}
	if missing {
		return map[string]rawManagedTraffic{}, nil
	}
	return totals, nil
}

func rawManagedUserTotals(trafficDB string) map[string]rawManagedTraffic {
	totals, err := loadManagedUserTotals(trafficDB)
	if err != nil {
		logInternalError("managed_user_totals", err)
		return map[string]rawManagedTraffic{}
	}
	return totals
}

func loadUserQuotaBaselines(d *DB, filterID string) map[string]userQuotaBaseline {
	out := map[string]userQuotaBaseline{}
	for _, r := range d.Rows("SELECT user_id,upload_offset,download_offset,reset_at FROM user_quota_baselines WHERE (?='' OR user_id=?)", filterID, filterID) {
		out[str(r["user_id"])] = userQuotaBaseline{
			UploadOffset:   bytesInt(r["upload_offset"]),
			DownloadOffset: bytesInt(r["download_offset"]),
			ResetAt:        str(r["reset_at"]),
		}
	}
	return out
}

func computeUserQuotaView(raw rawManagedTraffic, base userQuotaBaseline, quotaLimitBytes string) UserQuotaView {
	rawUp := nonNegativeBigInt(raw.Upload)
	rawDown := nonNegativeBigInt(raw.Download)
	up := new(big.Int).Sub(rawUp, nonNegativeBigInt(base.UploadOffset))
	if up.Sign() < 0 {
		up.SetInt64(0)
	}
	down := new(big.Int).Sub(rawDown, nonNegativeBigInt(base.DownloadOffset))
	if down.Sign() < 0 {
		down.SetInt64(0)
	}
	used := new(big.Int).Add(up, down)
	quotaLimitBytes = strings.TrimSpace(quotaLimitBytes)
	if quotaLimitBytes == "" {
		quotaLimitBytes = "0"
	}
	limit := bytesInt(quotaLimitBytes)
	state := "unconfigured"
	percent := 0.0
	if limit.Sign() > 0 {
		scaled := new(big.Int).Mul(used, big.NewInt(10000))
		scaled.Div(scaled, limit)
		if scaled.IsInt64() {
			percent = math.Round(float64(scaled.Int64())) / 100.0
		} else {
			percent = 9999.99
		}
		state = "normal"
		if used.Cmp(limit) >= 0 {
			state = "exceeded"
		} else if new(big.Int).Mul(used, big.NewInt(100)).Cmp(new(big.Int).Mul(limit, big.NewInt(80))) >= 0 {
			state = "warning"
		}
	}
	return UserQuotaView{
		RawUpload:   rawUp,
		RawDownload: rawDown,
		Upload:      up,
		Download:    down,
		Used:        used,
		Limit:       limit,
		UsedPercent: percent,
		State:       state,
	}
}

func formatQuotaBytes(v *big.Int) string {
	if v == nil || v.Sign() <= 0 {
		return "0 B"
	}
	f, _ := new(big.Float).SetInt(v).Float64()
	units := []string{"B", "KiB", "MiB", "GiB", "TiB", "PiB"}
	idx := 0
	for f >= 1024 && idx < len(units)-1 {
		f /= 1024
		idx++
	}
	if idx == 0 {
		return fmt.Sprintf("%s B", v.String())
	}
	return fmt.Sprintf("%.2f %s", f, units[idx])
}

func reconcileUserQuotaAlert(d *DB, userID string, q UserQuotaView) {
	dedupeKey := "user-quota:" + userID
	switch q.State {
	case "exceeded":
		alert(d, dedupeKey, "用户流量配额已耗尽", fmt.Sprintf("用户已用流量 %s（%.2f%%），已达配额上限 %s，系统已禁用并吊销订阅", formatQuotaBytes(q.Used), q.UsedPercent, formatQuotaBytes(q.Limit)), "high", nil)
	case "warning":
		alert(d, dedupeKey, "用户流量配额接近上限", fmt.Sprintf("用户已用流量 %s（%.2f%%），已达 80%% 预警阈值（配额 %s）", formatQuotaBytes(q.Used), q.UsedPercent, formatQuotaBytes(q.Limit)), "medium", nil)
	default:
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", dedupeKey)
	}
}

func parseSubscriptionUserinfo(raw string) (up, down, total, expire string) {
	for _, part := range strings.Split(raw, ";") {
		k, v, ok := strings.Cut(strings.TrimSpace(part), "=")
		if !ok {
			continue
		}
		switch strings.TrimSpace(k) {
		case "upload":
			up = strings.TrimSpace(v)
		case "download":
			down = strings.TrimSpace(v)
		case "total":
			total = strings.TrimSpace(v)
		case "expire":
			expire = strings.TrimSpace(v)
		}
	}
	return up, down, total, expire
}

func buildSubscriptionUserinfo(q UserQuotaView, mgmt M) string {
	up := "0"
	down := "0"
	if q.Upload != nil {
		up = q.Upload.String()
	}
	if q.Download != nil {
		down = q.Download.String()
	}
	infoParts := []string{"upload=" + up, "download=" + down}
	if quota := str(mgmt["quota_limit_bytes"]); quota != "" && quota != "0" {
		infoParts = append(infoParts, "total="+quota)
	}
	if expRaw := str(mgmt["expires_at"]); expRaw != "" {
		if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil {
			infoParts = append(infoParts, fmt.Sprintf("expire=%d", exp.Unix()))
		}
	}
	return strings.Join(infoParts, "; ")
}

const userinfoSyncThresholdBytes = 10 * 1024 * 1024
const userinfoSyncInterval = 5 * time.Minute

func shouldSyncUserinfo(d *DB, userID, liveUserinfo, nextUserinfo string) bool {
	if liveUserinfo == nextUserinfo {
		return false
	}
	if liveUserinfo == "" {
		return true
	}
	liveUp, liveDown, liveTotal, liveExpire := parseSubscriptionUserinfo(liveUserinfo)
	nextUp, nextDown, nextTotal, nextExpire := parseSubscriptionUserinfo(nextUserinfo)
	if liveTotal != nextTotal || liveExpire != nextExpire {
		return true
	}
	liveUsed := new(big.Int).Add(bytesInt(liveUp), bytesInt(liveDown))
	nextUsed := new(big.Int).Add(bytesInt(nextUp), bytesInt(nextDown))
	if liveUsed.Sign() == 0 && nextUsed.Sign() > 0 {
		return true
	}
	if nextUsed.Cmp(liveUsed) < 0 {
		return true
	}
	diff := new(big.Int).Sub(nextUsed, liveUsed)
	diff.Abs(diff)
	if diff.Cmp(big.NewInt(userinfoSyncThresholdBytes)) >= 0 {
		return true
	}
	lastSync := str(d.Value("SELECT value FROM meta WHERE key=?", "userinfo_sync:"+userID))
	if lastSync == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, lastSync)
	return err != nil || time.Since(t) >= userinfoSyncInterval
}

func (c *Control) ResetUserQuota(actor, key, id string, req ResetUserQuota) M {
	req.Validate()
	rawTotals, err := loadManagedUserTotals(c.Settings.TrafficDB)
	if err != nil {
		fail("TRAFFIC_UNAVAILABLE", "流量统计库暂不可用，无法安全重置用户配额，请稍后重试", 503)
	}
	path := "/users/" + id + "/quota-reset"
	var out M
	var status string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		u := userManagement(d, id)
		if integer(u["metadata_version"]) != *req.Version {
			fail("STALE_REVISION", "用户资料已变化，请重新打开操作", 409)
		}
		status = str(u["status"])
		raw := rawTotals[id]
		rawUp := nonNegativeBigInt(raw.Upload)
		rawDown := nonNegativeBigInt(raw.Download)
		d.Exec("INSERT INTO user_quota_baselines(user_id,upload_offset,download_offset,reset_at) VALUES (?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET upload_offset=excluded.upload_offset,download_offset=excluded.download_offset,reset_at=excluded.reset_at", id, rawUp.String(), rawDown.String(), now())
		nextVer := *req.Version + 1
		quota := str(u["quota_limit_bytes"])
		if quota == "" {
			quota = "0"
		}
		d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes) VALUES (?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET version=excluded.version", id, nextVer, u["expires_at"], quota)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "user-quota:"+id)
		out = M{"saved": true, "version": nextVer, "quota_used_bytes": "0"}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "reset_user_quota", id, req.Reason)
	})
	if !replayed && status != "" && status != "disabled" {
		c.RefreshSubscription(id)
	}
	return out
}
