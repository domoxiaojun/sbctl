package sbctl

import (
	"encoding/json"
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
	// A healthy ledger may contain no samples. A missing mount, an empty file,
	// or the wrong database is not a measurement of zero usage.
	var totals map[string]rawManagedTraffic
	err := Attempt(func() {
		info, statErr := os.Stat(trafficDB)
		check(statErr)
		ino := inode(info)
		readTrafficDB(trafficDB, func(d *DB) {
			repMeta := d.Rows("SELECT node_id,ledger_id,source_checksum,registered_at,length(document) AS doc_len FROM ledger_replacements ORDER BY node_id,ledger_id")
			snapMeta := d.Rows("SELECT node_id,ledger_id,seq,checksum,synced_at,length(document) AS doc_len FROM snapshots ORDER BY node_id")
			replSig := digest(repMeta)
			fullSig := digest(M{"r": replSig, "s": snapMeta})

			managedUserTotalsCache.Lock()
			entry, ok := managedUserTotalsCache.entries[trafficDB]
			if ok && entry.inode == ino && entry.fullSig == fullSig {
				entry.lastUsed = time.Now()
				managedUserTotalsCache.entries[trafficDB] = entry
				// Callers treat rawManagedTraffic as read-only; return the immutable snapshot directly.
				totals = entry.totals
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
				for _, row := range d.Rows("SELECT document FROM ledger_replacements") {
					mergeManagedUserTotals(nextReplTotals, parseManagedUsersDoc(str(row["document"])))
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
			if len(dirtyNodes) > 0 {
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
				totals:     computed,
			}
			managedUserTotalsCache.Unlock()
			totals = computed
		})
	})
	if err != nil {
		return nil, err
	}
	return totals, nil
}
