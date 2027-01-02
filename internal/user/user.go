// Package user implements user plan templates, quota math, subscription userinfo
// sync thresholds, and incremental managed-user traffic totals caching.
package user

import (
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"os"
	"sbctl/internal/kernel"
	"sbctl/internal/sqlitepool"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type M = kernel.M
type DB = sqlitepool.DB

const PlansMetaKey = "user-plan-presets"

func ValidateMetaFields(expiresAt *string, quotaLimitBytes string) (*string, string) {
	var expOut *string
	if expiresAt != nil {
		trimmed := strings.TrimSpace(*expiresAt)
		if trimmed != "" {
			parsed, err := time.Parse(time.RFC3339Nano, trimmed)
			if err != nil {
				kernel.Fail("INVALID_REQUEST", "用户到期时间必须为有效 RFC3339 格式", 422)
			}
			norm := parsed.UTC().Format(time.RFC3339)
			expOut = &norm
		}
	}
	quota := strings.TrimSpace(quotaLimitBytes)
	if quota == "" {
		quota = "0"
	}
	if len(quota) > 30 || (len(quota) > 1 && quota[0] == '0') {
		kernel.Fail("INVALID_REQUEST", "用户流量配额格式无效", 422)
	}
	for _, ch := range quota {
		if ch < '0' || ch > '9' {
			kernel.Fail("INVALID_REQUEST", "用户流量配额格式无效", 422)
		}
	}
	v, ok := new(big.Int).SetString(quota, 10)
	if !ok || v.Sign() < 0 {
		kernel.Fail("INVALID_REQUEST", "用户流量配额必须为非负整数", 422)
	}
	return expOut, v.String()
}

type Plan struct {
	ID              string   `json:"id"`
	Name            string   `json:"name"`
	Description     string   `json:"description"`
	GroupIDs        []string `json:"group_ids"`
	DurationDays    int      `json:"duration_days"`
	QuotaLimitBytes string   `json:"quota_limit_bytes"`
	QuotaResetDay   int      `json:"quota_reset_day"`
	NoteTemplate    string   `json:"note_template"`
	UpdatedAt       string   `json:"updated_at"`
}

type PlanInput struct {
	ID              string   `json:"id,omitempty"`
	Name            string   `json:"name"`
	Description     string   `json:"description,omitempty"`
	GroupIDs        []string `json:"group_ids,omitempty"`
	DurationDays    int      `json:"duration_days,omitempty"`
	QuotaLimitBytes string   `json:"quota_limit_bytes,omitempty"`
	QuotaResetDay   int      `json:"quota_reset_day,omitempty"`
	NoteTemplate    string   `json:"note_template,omitempty"`
}

func (p *PlanInput) Validate() {
	p.ID = strings.TrimSpace(p.ID)
	if p.ID != "" {
		kernel.ValidIdentity(p.ID)
	}
	p.Name = strings.TrimSpace(p.Name)
	p.Description = strings.TrimSpace(p.Description)
	p.NoteTemplate = strings.TrimSpace(p.NoteTemplate)
	if utf8.RuneCountInString(p.Name) < 1 || utf8.RuneCountInString(p.Name) > 60 {
		kernel.Fail("INVALID_REQUEST", "套餐名称须为 1 至 60 个字符", 422)
	}
	if utf8.RuneCountInString(p.Description) > 160 || utf8.RuneCountInString(p.NoteTemplate) > 160 {
		kernel.Fail("INVALID_REQUEST", "套餐说明与备注模板不能超过 160 个字符", 422)
	}
	for _, s := range []string{p.Name, p.Description, p.NoteTemplate} {
		for _, r := range s {
			if r < 32 || r == 127 {
				kernel.Fail("INVALID_REQUEST", "套餐文本不能包含控制字符", 422)
			}
		}
	}
	if p.DurationDays < 0 || p.DurationDays > 3650 {
		kernel.Fail("INVALID_REQUEST", "套餐有效天数须在 0 至 3650 天之间（0 表示永久）", 422)
	}
	if p.QuotaResetDay < 0 || p.QuotaResetDay > 31 {
		kernel.Fail("INVALID_REQUEST", "套餐月度重置日须在 0 至 31 之间", 422)
	}
	_, quotaNorm := ValidateMetaFields(nil, p.QuotaLimitBytes)
	p.QuotaLimitBytes = quotaNorm
	if len(p.GroupIDs) > 100 {
		kernel.Fail("INVALID_REQUEST", "套餐最多关联 100 个节点组", 422)
	}
	for i := range p.GroupIDs {
		p.GroupIDs[i] = strings.TrimSpace(p.GroupIDs[i])
		kernel.ValidIdentity(p.GroupIDs[i])
	}
	p.GroupIDs = kernel.UniqueStrings(p.GroupIDs)
	sort.Strings(p.GroupIDs)
}

func LoadPlansTx(d *DB) []Plan {
	var plans []Plan
	if raw := kernel.Str(d.Value("SELECT value FROM meta WHERE key=?", PlansMetaKey)); raw != "" {
		_ = kernel.Attempt(func() { kernel.Decode([]byte(raw), &plans) })
	}
	if plans == nil {
		plans = []Plan{}
	}
	for i := range plans {
		if plans[i].GroupIDs == nil {
			plans[i].GroupIDs = []string{}
		}
		if plans[i].QuotaLimitBytes == "" {
			plans[i].QuotaLimitBytes = "0"
		}
	}
	return plans
}

func PlanToMap(p Plan) M {
	gids := p.GroupIDs
	if gids == nil {
		gids = []string{}
	}
	return M{
		"id":                p.ID,
		"name":              p.Name,
		"description":       p.Description,
		"group_ids":         gids,
		"duration_days":     p.DurationDays,
		"quota_limit_bytes": p.QuotaLimitBytes,
		"quota_reset_day":   p.QuotaResetDay,
		"note_template":     p.NoteTemplate,
		"updated_at":        p.UpdatedAt,
	}
}

type ResetQuota struct {
	Version      *int64 `json:"version"`
	Reason       string `json:"reason"`
	AutoReenable bool   `json:"auto_reenable,omitempty"`
}

func (r *ResetQuota) Validate() {
	r.Reason = strings.TrimSpace(r.Reason)
	if r.Version == nil || *r.Version < 0 || utf8.RuneCountInString(r.Reason) < 1 || utf8.RuneCountInString(r.Reason) > 160 {
		kernel.Fail("INVALID_REQUEST", "重置流量参数无效", 422)
	}
	for _, ch := range r.Reason {
		if ch < 32 || ch == 127 {
			kernel.Fail("INVALID_REQUEST", "原因不能包含控制字符", 422)
		}
	}
}

type RawManagedTraffic struct {
	Upload   *big.Int
	Download *big.Int
}

type QuotaBaseline struct {
	UploadOffset   *big.Int
	DownloadOffset *big.Int
	ResetAt        string
}

type QuotaView struct {
	RawUpload   *big.Int
	RawDownload *big.Int
	Upload      *big.Int
	Download    *big.Int
	Used        *big.Int
	Limit       *big.Int
	UsedPercent float64
	State       string
}

func NonNegativeBigInt(v *big.Int) *big.Int {
	if v == nil || v.Sign() <= 0 {
		return new(big.Int)
	}
	return new(big.Int).Set(v)
}

func ComputeQuotaView(raw RawManagedTraffic, base QuotaBaseline, quotaLimitBytes string) QuotaView {
	rawUp := NonNegativeBigInt(raw.Upload)
	rawDown := NonNegativeBigInt(raw.Download)
	up := new(big.Int).Sub(rawUp, NonNegativeBigInt(base.UploadOffset))
	if up.Sign() < 0 {
		up.SetInt64(0)
	}
	down := new(big.Int).Sub(rawDown, NonNegativeBigInt(base.DownloadOffset))
	if down.Sign() < 0 {
		down.SetInt64(0)
	}
	used := new(big.Int).Add(up, down)
	quotaLimitBytes = strings.TrimSpace(quotaLimitBytes)
	if quotaLimitBytes == "" {
		quotaLimitBytes = "0"
	}
	limit := kernel.BytesInt(quotaLimitBytes)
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
	return QuotaView{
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

func FormatQuotaBytes(v *big.Int) string {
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

func ParseSubscriptionUserinfo(raw string) (up, down, total, expire string) {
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

func BuildSubscriptionUserinfo(q QuotaView, mgmt M) string {
	up := "0"
	down := "0"
	if q.Upload != nil {
		up = q.Upload.String()
	}
	if q.Download != nil {
		down = q.Download.String()
	}
	infoParts := []string{"upload=" + up, "download=" + down}
	if q.Limit != nil && q.Limit.Sign() > 0 {
		infoParts = append(infoParts, "total="+q.Limit.String())
	} else if quota := strings.TrimSpace(kernel.Str(mgmt["quota_limit_bytes"])); quota != "" && quota != "0" {
		infoParts = append(infoParts, "total="+quota)
	}
	if expRaw := kernel.Str(mgmt["expires_at"]); expRaw != "" {
		if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil {
			infoParts = append(infoParts, fmt.Sprintf("expire=%d", exp.Unix()))
		}
	}
	return strings.Join(infoParts, "; ")
}

const (
	UserinfoSyncThresholdBytes = 10 * 1024 * 1024
	UserinfoSyncInterval       = 5 * time.Minute
)

func parseBigNonNeg(raw string) (*big.Int, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, false
	}
	v, ok := new(big.Int).SetString(s, 10)
	if !ok || v.Sign() < 0 {
		return nil, false
	}
	return v, true
}

func ShouldSyncUserinfoWithLast(lastSync, liveUserinfo, nextUserinfo string) bool {
	if liveUserinfo == nextUserinfo {
		return false
	}
	if liveUserinfo == "" {
		return true
	}
	liveUp, liveDown, liveTotal, liveExpire := ParseSubscriptionUserinfo(liveUserinfo)
	nextUp, nextDown, nextTotal, nextExpire := ParseSubscriptionUserinfo(nextUserinfo)
	if liveTotal != nextTotal || liveExpire != nextExpire {
		return true
	}
	lu, ok1 := parseBigNonNeg(liveUp)
	ld, ok2 := parseBigNonNeg(liveDown)
	nu, ok3 := parseBigNonNeg(nextUp)
	nd, ok4 := parseBigNonNeg(nextDown)
	if !ok1 || !ok2 || !ok3 || !ok4 {
		return true
	}
	liveUsed := new(big.Int).Add(lu, ld)
	nextUsed := new(big.Int).Add(nu, nd)
	if liveUsed.Sign() == 0 && nextUsed.Sign() > 0 {
		return true
	}
	if nextUsed.Cmp(liveUsed) < 0 {
		return true
	}
	diff := new(big.Int).Sub(nextUsed, liveUsed)
	diff.Abs(diff)
	if diff.Cmp(big.NewInt(UserinfoSyncThresholdBytes)) >= 0 {
		return true
	}
	if lastSync == "" {
		return true
	}
	t, err := time.Parse(time.RFC3339Nano, lastSync)
	return err != nil || time.Since(t) >= UserinfoSyncInterval
}

type nodeSnapshotTotalsEntry struct {
	sig    string
	totals map[string]RawManagedTraffic
}

type managedUserTotalsEntry struct {
	inode      uint64
	fullSig    string
	replSig    string
	lastUsed   time.Time
	replTotals map[string]RawManagedTraffic
	nodeCache  map[string]nodeSnapshotTotalsEntry
	totals     map[string]RawManagedTraffic
}

type ManagedUserTotalsCache struct {
	mu      sync.Mutex
	entries map[string]managedUserTotalsEntry
}

func NewManagedUserTotalsCache() *ManagedUserTotalsCache {
	return &ManagedUserTotalsCache{entries: map[string]managedUserTotalsEntry{}}
}

func cloneManagedUserTotals(src map[string]RawManagedTraffic) map[string]RawManagedTraffic {
	out := make(map[string]RawManagedTraffic, len(src))
	for k, v := range src {
		out[k] = RawManagedTraffic{
			Upload:   NonNegativeBigInt(v.Upload),
			Download: NonNegativeBigInt(v.Download),
		}
	}
	return out
}

func ParseManagedUsersDoc(doc string) map[string]RawManagedTraffic {
	out := map[string]RawManagedTraffic{}
	var partial struct {
		ManagedUsers []struct {
			Name     string `json:"name"`
			Upload   string `json:"upload_bytes"`
			Download string `json:"download_bytes"`
		} `json:"managed_users"`
	}
	kernel.Check(json.Unmarshal([]byte(doc), &partial))
	for _, u := range partial.ManagedUsers {
		if !strings.HasPrefix(u.Name, "usr_") {
			continue
		}
		cur, ok := out[u.Name]
		if !ok {
			cur = RawManagedTraffic{Upload: new(big.Int), Download: new(big.Int)}
		}
		cur.Upload.Add(cur.Upload, kernel.BytesInt(u.Upload))
		cur.Download.Add(cur.Download, kernel.BytesInt(u.Download))
		out[u.Name] = cur
	}
	return out
}

func MergeManagedUserTotals(into, src map[string]RawManagedTraffic) {
	for uid, u := range src {
		cur, ok := into[uid]
		if !ok {
			cur = RawManagedTraffic{Upload: new(big.Int), Download: new(big.Int)}
		}
		cur.Upload.Add(cur.Upload, NonNegativeBigInt(u.Upload))
		cur.Download.Add(cur.Download, NonNegativeBigInt(u.Download))
		into[uid] = cur
	}
}

func (c *ManagedUserTotalsCache) Load(trafficDB string, readDB func(path string, fn func(*DB))) (map[string]RawManagedTraffic, error) {
	var totals map[string]RawManagedTraffic
	err := kernel.Attempt(func() {
		info, statErr := os.Stat(trafficDB)
		kernel.Check(statErr)
		ino := kernel.FileInode(trafficDB, info)
		readDB(trafficDB, func(d *DB) {
			repMeta := d.Rows("SELECT node_id,ledger_id,source_checksum,registered_at,length(document) AS doc_len FROM ledger_replacements ORDER BY node_id,ledger_id")
			snapMeta := d.Rows("SELECT node_id,ledger_id,seq,checksum,synced_at,length(document) AS doc_len FROM snapshots ORDER BY node_id")
			replSig := kernel.Digest(repMeta)
			fullSig := kernel.Digest(M{"r": replSig, "s": snapMeta})

			c.mu.Lock()
			entry, ok := c.entries[trafficDB]
			if ok && entry.inode == ino && entry.fullSig == fullSig {
				entry.lastUsed = time.Now()
				c.entries[trafficDB] = entry
				totals = cloneManagedUserTotals(entry.totals)
				c.mu.Unlock()
				return
			}
			var baseEntry managedUserTotalsEntry
			hasBase := ok && entry.inode == ino
			if hasBase {
				baseEntry = entry
			}
			c.mu.Unlock()

			replChanged := !hasBase || baseEntry.replSig != replSig
			nextReplTotals := map[string]RawManagedTraffic{}
			if replChanged {
				for _, row := range d.Rows("SELECT document FROM ledger_replacements") {
					MergeManagedUserTotals(nextReplTotals, ParseManagedUsersDoc(kernel.Str(row["document"])))
				}
			} else {
				nextReplTotals = baseEntry.replTotals
			}

			nextNodeCache := make(map[string]nodeSnapshotTotalsEntry, len(snapMeta))
			var dirtyNodes []string
			nodeSigByID := make(map[string]string, len(snapMeta))
			for _, sm := range snapMeta {
				nid := kernel.Str(sm["node_id"])
				nSig := kernel.Digest(sm)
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
					nid := kernel.Str(row["node_id"])
					nextNodeCache[nid] = nodeSnapshotTotalsEntry{
						sig:    nodeSigByID[nid],
						totals: ParseManagedUsersDoc(kernel.Str(row["document"])),
					}
				}
			}

			computed := make(map[string]RawManagedTraffic)
			MergeManagedUserTotals(computed, nextReplTotals)
			for _, nc := range nextNodeCache {
				MergeManagedUserTotals(computed, nc.totals)
			}

			c.mu.Lock()
			if len(c.entries) >= 16 {
				var oldestKey string
				var oldestTime time.Time
				for k, cand := range c.entries {
					if oldestKey == "" || cand.lastUsed.Before(oldestTime) {
						oldestKey, oldestTime = k, cand.lastUsed
					}
				}
				if oldestKey != "" {
					delete(c.entries, oldestKey)
				}
			}
			c.entries[trafficDB] = managedUserTotalsEntry{
				inode:      ino,
				fullSig:    fullSig,
				replSig:    replSig,
				lastUsed:   time.Now(),
				replTotals: nextReplTotals,
				nodeCache:  nextNodeCache,
				totals:     cloneManagedUserTotals(computed),
			}
			c.mu.Unlock()
			totals = computed
		})
	})
	if err != nil {
		return nil, err
	}
	return totals, nil
}
