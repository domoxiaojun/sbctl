// Package query provides CQRS read-model pagination, fast 64-bit/arbitrary-precision
// byte counter sorting, singleflight telemetry snapshot file caching, data-quality
// projection, and relay-node metadata annotation.
package query

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/netip"
	"os"
	"sbctl/internal/kernel"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type M = kernel.M

type Filters struct {
	Q, Status, Region, Sort, Archived     string
	GroupID, SubscriptionState, Attention string
	View                                  string
	Page, PageSize                        int
}

func DefaultFilters() Filters { return Filters{Sort: "created", Page: 1, PageSize: 8} }

func CleanProjection(m M) M {
	r := M{}
	for k, v := range m {
		if !strings.HasPrefix(k, "_") {
			r[k] = v
		}
	}
	return r
}

type FastByteSortKey struct {
	u64 uint64
	big *big.Int
}

func (a FastByteSortKey) Greater(b FastByteSortKey) bool {
	if a.big == nil && b.big == nil {
		return a.u64 > b.u64
	}
	ab := a.big
	if ab == nil {
		ab = new(big.Int).SetUint64(a.u64)
	}
	bb := b.big
	if bb == nil {
		bb = new(big.Int).SetUint64(b.u64)
	}
	return ab.Cmp(bb) > 0
}

func ParseFastByteKey(s string) FastByteSortKey {
	if s == "" {
		return FastByteSortKey{}
	}
	if u, err := strconv.ParseUint(s, 10, 64); err == nil {
		return FastByteSortKey{u64: u}
	}
	if v, ok := new(big.Int).SetString(s, 10); ok {
		return FastByteSortKey{big: v}
	}
	return FastByteSortKey{}
}

func AddFastByteKeys(a, b FastByteSortKey) FastByteSortKey {
	if a.big == nil && b.big == nil && ^uint64(0)-a.u64 >= b.u64 {
		return FastByteSortKey{u64: a.u64 + b.u64}
	}
	ab := a.big
	if ab == nil {
		ab = new(big.Int).SetUint64(a.u64)
	} else {
		ab = new(big.Int).Set(ab)
	}
	bb := b.big
	if bb == nil {
		bb = new(big.Int).SetUint64(b.u64)
	}
	return FastByteSortKey{big: ab.Add(ab, bb)}
}

func TotalKeyOf(r M) FastByteSortKey {
	if v := r["quota_used_bytes"]; v != nil {
		return ParseFastByteKey(kernel.Str(v))
	}
	if r["inbound_upload_bytes"] != nil || r["inbound_download_bytes"] != nil {
		return AddFastByteKeys(ParseFastByteKey(kernel.Str(r["inbound_upload_bytes"])), ParseFastByteKey(kernel.Str(r["inbound_download_bytes"])))
	}
	return AddFastByteKeys(ParseFastByteKey(kernel.Str(r["upload_bytes"])), ParseFastByteKey(kernel.Str(r["download_bytes"])))
}

func Paginate(rows []M, f Filters) M {
	qLower := ""
	if f.Q != "" {
		qLower = strings.ToLower(f.Q)
	}
	filtered := make([]M, 0, len(rows))
	for _, r := range rows {
		if _, isUser := r["archived"]; isUser {
			if f.Archived != "all" && kernel.Boolean(r["archived"]) != (f.Archived == "true") {
				continue
			}
		}
		if qLower != "" {
			matched := false
			for _, k := range []string{"id", "name", "display_name", "subject", "title", "note"} {
				if v := kernel.Str(r[k]); v != "" && strings.Contains(strings.ToLower(v), qLower) {
					matched = true
					break
				}
			}
			if !matched {
				if strings.IndexByte(qLower, ' ') < 0 || !strings.Contains(strings.ToLower(strings.Join([]string{
					kernel.Str(r["id"]), kernel.Str(r["name"]), kernel.Str(r["display_name"]),
					kernel.Str(r["subject"]), kernel.Str(r["title"]), kernel.Str(r["note"]),
				}, " ")), qLower) {
					continue
				}
			}
		}
		status := kernel.Str(r["status"])
		if status == "" {
			status = kernel.Str(r["state"])
		}
		if f.Status != "" {
			if f.Status == "paused" {
				if r["enabled"] == nil || kernel.Boolean(r["enabled"]) {
					continue
				}
			} else {
				if r["enabled"] != nil && !kernel.Boolean(r["enabled"]) && (f.Status == "online" || f.Status == "degraded" || f.Status == "offline") {
					continue
				}
				if status != f.Status {
					continue
				}
			}
		}
		if f.Region != "" && !strings.EqualFold(kernel.Str(r["region"]), f.Region) {
			matchedRegion := false
			for _, reg := range kernel.StringsOf(r["_regions"]) {
				if strings.EqualFold(reg, f.Region) {
					matchedRegion = true
					break
				}
			}
			if !matchedRegion {
				continue
			}
		}
		filtered = append(filtered, r)
	}
	switch f.Sort {
	case "bytes":
		type keyed struct {
			row M
			val FastByteSortKey
		}
		ks := make([]keyed, len(filtered))
		for i, r := range filtered {
			ks[i] = keyed{row: r, val: TotalKeyOf(r)}
		}
		sort.SliceStable(ks, func(i, j int) bool { return ks[i].val.Greater(ks[j].val) })
		for i, k := range ks {
			filtered[i] = k.row
		}
	case "name":
		type keyed struct {
			row  M
			name string
		}
		ks := make([]keyed, len(filtered))
		for i, r := range filtered {
			nm := ""
			for _, k := range []string{"display_name", "name", "subject", "title"} {
				if r[k] != nil {
					nm = strings.ToLower(kernel.Str(r[k]))
					break
				}
			}
			ks[i] = keyed{row: r, name: nm}
		}
		sort.SliceStable(ks, func(i, j int) bool { return ks[i].name < ks[j].name })
		for i, k := range ks {
			filtered[i] = k.row
		}
	default:
		sort.SliceStable(filtered, func(i, j int) bool {
			return kernel.Str(filtered[i]["created_at"]) > kernel.Str(filtered[j]["created_at"])
		})
	}
	if f.Page < 1 {
		f.Page = 1
	}
	if f.PageSize < 1 {
		f.PageSize = 50
	}
	total := len(filtered)
	start := total
	if f.Page-1 <= total/f.PageSize {
		start = min((f.Page-1)*f.PageSize, total)
	}
	end := min(start+f.PageSize, total)
	items := make([]M, 0, end-start)
	for _, r := range filtered[start:end] {
		items = append(items, CleanProjection(r))
	}
	return M{"items": items, "total": total, "page": f.Page, "page_size": f.PageSize}
}

func PaginateUsers(rows []M, f Filters) M {
	nowUTC := time.Now().UTC()
	soonCutoff := nowUTC.Add(7 * 24 * time.Hour)
	qLower := strings.ToLower(f.Q)
	var expiring7d, expired, quotaWarning, quotaExceeded, ipExceeded int
	scoped := make([]M, 0, len(rows))
	for _, r := range rows {
		if f.Archived != "all" && kernel.Boolean(r["archived"]) != (f.Archived == "true") {
			continue
		}
		if f.Region != "" && kernel.Str(r["region"]) != f.Region {
			continue
		}
		if f.GroupID != "" && !kernel.Contains(kernel.StringsOf(r["group_ids"]), f.GroupID) {
			continue
		}
		if f.SubscriptionState != "" && kernel.Str(r["subscription_state"]) != f.SubscriptionState {
			continue
		}
		if f.Status != "" && kernel.Str(r["status"]) != f.Status {
			continue
		}
		if qLower != "" {
			matched := false
			for _, k := range []string{"id", "name", "display_name", "subject", "title", "note"} {
				if v := kernel.Str(r[k]); v != "" && strings.Contains(strings.ToLower(v), qLower) {
					matched = true
					break
				}
			}
			if !matched {
				if strings.IndexByte(qLower, ' ') < 0 || !strings.Contains(strings.ToLower(strings.Join([]string{
					kernel.Str(r["id"]), kernel.Str(r["name"]), kernel.Str(r["display_name"]),
					kernel.Str(r["subject"]), kernel.Str(r["title"]), kernel.Str(r["note"]),
				}, " ")), qLower) {
					continue
				}
			}
		}
		var isExpiring7d, isExpired bool
		if expStr := kernel.Str(r["expires_at"]); expStr != "" {
			if parsed, err := time.Parse(time.RFC3339, expStr); err == nil {
				expTime := parsed.UTC()
				if !expTime.After(nowUTC) {
					isExpired = true
					expired++
				} else if !expTime.After(soonCutoff) {
					isExpiring7d = true
					expiring7d++
				}
			}
		}
		qState := kernel.Str(r["quota_state"])
		if qState == "warning" {
			quotaWarning++
		} else if qState == "exceeded" {
			quotaExceeded++
		}
		maxIPs := kernel.Integer(r["max_online_ips"])
		onlineIPs := kernel.Integer(r["online_ip_count"])
		isIPExceeded := maxIPs > 0 && onlineIPs > maxIPs
		if isIPExceeded {
			ipExceeded++
		}
		if f.Attention != "" {
			var ok bool
			switch f.Attention {
			case "expiring_7d":
				ok = isExpiring7d
			case "expired":
				ok = isExpired
			case "quota_warning":
				ok = qState == "warning"
			case "quota_exceeded":
				ok = qState == "exceeded"
			case "ip_exceeded":
				ok = isIPExceeded
			case "unlimited":
				qLimit := kernel.Str(r["quota_limit_bytes"])
				ok = qLimit == "" || qLimit == "0"
			case "limited":
				qLimit := kernel.Str(r["quota_limit_bytes"])
				ok = qLimit != "" && qLimit != "0"
			default:
				ok = true
			}
			if !ok {
				continue
			}
		}
		scoped = append(scoped, r)
	}
	page := Paginate(scoped, f)
	page["attention_counts"] = M{
		"expiring_7d":    expiring7d,
		"expired":        expired,
		"quota_warning":  quotaWarning,
		"quota_exceeded": quotaExceeded,
		"ip_exceeded":    ipExceeded,
	}
	return page
}

const MaxTelemetrySnapshotBytes = 64 * 1024 * 1024

type TelemetryFileCache struct {
	mu      sync.Mutex
	loadMu  sync.Mutex
	path    string
	size    int64
	modNano int64
	ino     uint64
	nodes   M
}

func NewTelemetryFileCache() *TelemetryFileCache {
	return &TelemetryFileCache{}
}

func cloneTopLevelM(src M) M {
	if src == nil {
		return M{}
	}
	out := make(M, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func (c *TelemetryFileCache) Prime(path string, info os.FileInfo, nodes M) {
	if c == nil || path == "" || info == nil {
		return
	}
	c.loadMu.Lock()
	defer c.loadMu.Unlock()
	c.mu.Lock()
	c.path = path
	c.size = info.Size()
	c.modNano = info.ModTime().UnixNano()
	c.ino = kernel.FileInode(path, info)
	c.nodes = cloneTopLevelM(nodes)
	c.mu.Unlock()
}

func (c *TelemetryFileCache) LoadFile(path string, info os.FileInfo) M {
	if path == "" || info == nil {
		return M{}
	}
	size, modNano, ino := info.Size(), info.ModTime().UnixNano(), kernel.FileInode(path, info)
	c.mu.Lock()
	cached := c.path == path && c.size == size && c.modNano == modNano && c.ino == ino
	cachedNodes := c.nodes
	c.mu.Unlock()
	if cached && cachedNodes != nil {
		return cloneTopLevelM(cachedNodes)
	}
	c.loadMu.Lock()
	defer c.loadMu.Unlock()
	c.mu.Lock()
	if c.path == path && c.size == size && c.modNano == modNano && c.ino == ino && c.nodes != nil {
		cachedNodes = c.nodes
		c.mu.Unlock()
		return cloneTopLevelM(cachedNodes)
	}
	c.mu.Unlock()
	var nodes M
	var actualSize, actualMod int64
	var actualIno uint64
	readErr := kernel.Attempt(func() {
		f, e := os.Open(path)
		kernel.Check(e)
		defer f.Close()
		fi, e := f.Stat()
		kernel.Check(e)
		actualSize, actualMod, actualIno = fi.Size(), fi.ModTime().UnixNano(), kernel.FileInode(path, fi)
		b, e := io.ReadAll(io.LimitReader(f, MaxTelemetrySnapshotBytes+1))
		kernel.Check(e)
		if len(b) > MaxTelemetrySnapshotBytes {
			kernel.Fail("INPUT_TOO_LARGE", "遥测快照超过 64 MiB 上限", 413)
		}
		var doc M
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		kernel.Check(dec.Decode(&doc))
		nodes = kernel.Mapping(doc["nodes"])
	})
	if readErr != nil {
		fmt.Fprintln(os.Stderr, "telemetry_read:", kernel.PublicFault(readErr).Code)
		return M{}
	}
	c.mu.Lock()
	c.path, c.size, c.modNano, c.ino, c.nodes = path, actualSize, actualMod, actualIno, cloneTopLevelM(nodes)
	c.mu.Unlock()
	return nodes
}

type RelayNodeMeta struct {
	ID   string
	Name string
}

func ParseRelayIPCandidate(raw string) (string, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", false
	}
	if addr, err := netip.ParseAddr(s); err == nil {
		if addr.IsUnspecified() {
			return "", false
		}
		return addr.WithZone("").Unmap().String(), true
	}
	if ap, err := netip.ParseAddrPort(s); err == nil {
		addr := ap.Addr()
		if addr.IsUnspecified() {
			return "", false
		}
		return addr.WithZone("").Unmap().String(), true
	}
	return "", false
}
