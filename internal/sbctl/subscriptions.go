package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"go.yaml.in/yaml/v3"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

var (
	accessPruneMu       sync.Mutex
	accessPruneAt       = map[string]time.Time{}
	accessPruneInterval = 10 * time.Minute

	indexCacheMu sync.RWMutex
	indexCache   = map[string]cachedIndexEntry{}
)

type cachedIndexEntry struct {
	inode   uint64
	size    int64
	modNano int64
	data    M
}

func invalidateIndexCache(root string) {
	indexCacheMu.Lock()
	delete(indexCache, root)
	indexCacheMu.Unlock()
}

type accessFlushTarget struct {
	store PublicStore
	key   string
	lines []string
}

type asyncAccessWriter struct {
	flushMu      sync.Mutex
	mu           sync.Mutex
	started      bool
	pending      map[string][]string
	flushing     map[string][]string
	meta         map[string]PublicStore
	botDedupe    map[string]time.Time
	order        []string
	totalPending int
	wakeCh       chan struct{}
}

var publicAccessWriter = &asyncAccessWriter{
	pending:   map[string][]string{},
	flushing:  map[string][]string{},
	meta:      map[string]PublicStore{},
	botDedupe: map[string]time.Time{},
	wakeCh:    make(chan struct{}, 1),
}

func (w *asyncAccessWriter) ensureStarted() {
	w.mu.Lock()
	if w.started {
		w.mu.Unlock()
		return
	}
	w.started = true
	w.mu.Unlock()
	go func() {
		defer recoverRuntimePanic("public-access-writer")
		for {
			// Sleep completely when idle (0 wakeups/sec). Once an item arrives,
			// coalesce writes for up to 50ms unless the high-water mark triggers an immediate flush.
			<-w.wakeCh
			w.mu.Lock()
			urgent := w.totalPending >= 32
			w.mu.Unlock()
			if !urgent {
				timer := time.NewTimer(50 * time.Millisecond)
				select {
				case <-w.wakeCh:
					timer.Stop()
				case <-timer.C:
				}
			}
			w.flushOnce()
			// Drain any items enqueued while flushing.
			w.mu.Lock()
			more := w.totalPending > 0
			w.mu.Unlock()
			if more {
				select {
				case w.wakeCh <- struct{}{}:
				default:
				}
			}
		}
	}()
}

func (w *asyncAccessWriter) enqueue(store PublicStore, key, clientIP, status, line string) {
	w.ensureStarted()
	dir := store.accessDir()
	k := dir + "\x00" + key
	nowTime := time.Now()
	w.mu.Lock()
	if status == "blocked_bot" {
		botKey := k + "\x00" + clientIP
		if prev, ok := w.botDedupe[botKey]; ok && nowTime.Sub(prev) < 5*time.Second {
			w.mu.Unlock()
			return
		}
		if len(w.botDedupe) >= 2048 {
			w.botDedupe = map[string]time.Time{}
		}
		w.botDedupe[botKey] = nowTime
	}
	if w.totalPending >= 512 {
		dropped := false
		for len(w.order) > 0 {
			oldest := w.order[0]
			w.order = w.order[1:]
			if q := w.pending[oldest]; len(q) > 0 {
				w.pending[oldest] = q[1:]
				w.totalPending--
				if len(w.pending[oldest]) == 0 {
					delete(w.pending, oldest)
					delete(w.meta, oldest)
				}
				dropped = true
				break
			}
		}
		if dropped {
			globalMetrics.accessDrops.Add(1)
			getLogger().Debug("public_access_buffer_overflow", "limit", 512)
		}
	}
	q := append(w.pending[k], line)
	if len(q) > 50 {
		excess := len(q) - 50
		q = q[excess:]
		w.totalPending -= excess
		globalMetrics.accessDrops.Add(uint64(excess))
	}
	wasEmpty := w.totalPending == 0
	w.pending[k] = q
	w.meta[k] = store
	w.order = append(w.order, k)
	w.totalPending++
	shouldWake := wasEmpty || w.totalPending >= 32
	w.mu.Unlock()
	if shouldWake {
		select {
		case w.wakeCh <- struct{}{}:
		default:
		}
	}
}

func (w *asyncAccessWriter) drop(accessDir, key string) {
	k := accessDir + "\x00" + key
	w.mu.Lock()
	if q := w.pending[k]; len(q) > 0 {
		w.totalPending -= len(q)
		if w.totalPending < 0 {
			w.totalPending = 0
		}
	}
	delete(w.pending, k)
	delete(w.flushing, k)
	delete(w.meta, k)
	w.mu.Unlock()
}

func (w *asyncAccessWriter) snapshot(accessDir, key string) []string {
	k := accessDir + "\x00" + key
	w.mu.Lock()
	var out []string
	if f := w.flushing[k]; len(f) > 0 {
		out = append(out, f...)
	}
	if p := w.pending[k]; len(p) > 0 {
		out = append(out, p...)
	}
	w.mu.Unlock()
	return out
}

func (w *asyncAccessWriter) flushOnce() {
	// Shutdown must wait for the in-flight write before draining the last batch.
	w.flushMu.Lock()
	defer w.flushMu.Unlock()
	w.mu.Lock()
	if len(w.pending) == 0 {
		w.mu.Unlock()
		return
	}
	byDir := map[string][]accessFlushTarget{}
	flushedKeys := make([]string, 0, len(w.pending))
	for k, lines := range w.pending {
		if len(lines) == 0 {
			continue
		}
		store := w.meta[k]
		idx := strings.IndexByte(k, 0)
		if idx <= 0 {
			continue
		}
		key := k[idx+1:]
		cloned := slices.Clone(lines)
		w.flushing[k] = cloned
		flushedKeys = append(flushedKeys, k)
		dir := store.accessDir()
		byDir[dir] = append(byDir[dir], accessFlushTarget{store: store, key: key, lines: cloned})
	}
	w.pending = map[string][]string{}
	w.meta = map[string]PublicStore{}
	w.order = nil
	w.totalPending = 0
	w.mu.Unlock()

	defer func() {
		w.mu.Lock()
		for _, k := range flushedKeys {
			delete(w.flushing, k)
		}
		w.mu.Unlock()
	}()

	for _, targets := range byDir {
		if len(targets) == 0 {
			continue
		}
		sampleStore := targets[0].store
		if err := Attempt(func() {
			unlock := sampleStore.AccessLock()
			defer unlock()
			idx := sampleStore.cachedCurrent()
			accessDir := sampleStore.accessDir()
			needPrune := accessPruneDue(accessDir, time.Now())
			for _, target := range targets {
				if len(mapping(idx[target.key])) == 0 {
					continue
				}
				accessPath := filepath.Join(accessDir, target.key+".jsonl")
				isNewFile := !exists(accessPath)
				var lines []string
				if !isNewFile {
					for _, line := range strings.Split(strings.TrimSpace(string(read(accessPath))), "\n") {
						if strings.TrimSpace(line) != "" {
							lines = append(lines, line)
						}
					}
				}
				lines = append(lines, target.lines...)
				if len(lines) > 50 {
					lines = lines[len(lines)-50:]
				}
				atomicWrite(accessPath, []byte(strings.Join(lines, "\n")+"\n"), 0644)
				if isNewFile {
					needPrune = true
				}
			}
			nowTime := time.Now()
			if needPrune {
				if entries, err := os.ReadDir(accessDir); err == nil {
					for _, entry := range entries {
						if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
							continue
						}
						staleKey := strings.TrimSuffix(entry.Name(), ".jsonl")
						if hashRE.MatchString(staleKey) && idx[staleKey] == nil {
							_ = os.Remove(filepath.Join(accessDir, entry.Name()))
						}
					}
					markAccessPruned(accessDir, nowTime)
				}
			}
		}); err != nil {
			logInternalError("public_access_flush", err)
		}
	}
}

func accessPruneDue(dir string, nowTime time.Time) bool {
	accessPruneMu.Lock()
	defer accessPruneMu.Unlock()
	last, ok := accessPruneAt[dir]
	return !ok || nowTime.Sub(last) >= accessPruneInterval
}

func markAccessPruned(dir string, nowTime time.Time) {
	accessPruneMu.Lock()
	if len(accessPruneAt) > 256 {
		accessPruneAt = map[string]time.Time{}
	}
	accessPruneAt[dir] = nowTime
	accessPruneMu.Unlock()
}

var subscriptionFiles = []string{"surge.conf", "mihomo.yaml", "clash.yaml", "proxies.yaml", "sing-box.json", "sing-box-profile.json", "v2ray.txt"}

type PublicStore struct {
	Root      string
	AccessDir string
}

func (p PublicStore) accessDir() string {
	if p.AccessDir != "" {
		return p.AccessDir
	}
	return filepath.Join(p.Root, "access")
}
func (p PublicStore) Lock() func() {
	return fileLock(filepath.Join(filepath.Dir(p.Root), "publication.lock"), 3*time.Second)
}
func (p PublicStore) AccessLock() func() {
	return fileLock(filepath.Join(p.accessDir(), ".access.lock"), 3*time.Second)
}

// The aggregate index covers up to 5000 subscriptions. Keep the smaller
// document limit for individual files and untrusted HTTP requests.
const maxPublicIndexBytes = 8 << 20

func readPublicIndex(path string) M {
	var idx M
	decodeLimited(readLimited(path, maxPublicIndexBytes), &idx, maxPublicIndexBytes)
	if idx == nil {
		fail("INVALID_JSON", "订阅索引必须为 JSON 对象")
	}
	return idx
}

func (p PublicStore) writeIndex(idx M) {
	data := canonical(idx)
	if len(data) > maxPublicIndexBytes {
		fail("INPUT_TOO_LARGE", "订阅索引超过容量限制", 413)
	}
	atomicWrite(filepath.Join(p.Root, "index.json"), data, 0644)
	invalidateIndexCache(p.Root)
}

func (p PublicStore) Current() M {
	path := filepath.Join(p.Root, "index.json")
	if !exists(path) {
		return M{}
	}
	return readPublicIndex(path)
}

func (p PublicStore) cachedCurrent() M {
	path := filepath.Join(p.Root, "index.json")
	info, err := os.Stat(path)
	if err != nil {
		if os.IsNotExist(err) {
			return M{}
		}
		return p.Current()
	}
	size := info.Size()
	modNano := info.ModTime().UnixNano()
	indexCacheMu.RLock()
	if cached, ok := indexCache[p.Root]; ok && cached.inode == inode(info) && cached.size == size && cached.modNano == modNano && cached.data != nil {
		data := cached.data
		indexCacheMu.RUnlock()
		return data
	}
	indexCacheMu.RUnlock()
	data := readPublicIndex(path)
	indexCacheMu.Lock()
	if len(indexCache) >= 64 {
		indexCache = map[string]cachedIndexEntry{}
	}
	indexCache[p.Root] = cachedIndexEntry{inode: inode(info), size: size, modNano: modNano, data: data}
	indexCacheMu.Unlock()
	return data
}

func (p PublicStore) Revoke(key string) {
	idx := p.Current()
	delete(idx, key)
	p.writeIndex(idx)
	if hashRE.MatchString(key) {
		publicAccessWriter.drop(p.accessDir(), key)
		_ = os.RemoveAll(filepath.Join(p.Root, "data", key))
		_ = os.Remove(filepath.Join(p.accessDir(), key+".jsonl"))
	}
}
func publicationManifest(files map[string]string) M {
	manifest := M{}
	for name, body := range files {
		manifest[name] = hash([]byte(body))
	}
	return manifest
}
func (p PublicStore) PreparePublishFiles(key string, rev int64, files map[string]string) {
	if !hashRE.MatchString(key) || rev < 1 || len(files) < 2 || files["surge.conf"] == "" || files["mihomo.yaml"] == "" {
		fail("PUBLICATION_INVALID", "订阅发布标识或文件无效")
	}
	dir := filepath.Join(p.Root, "data", key, fmt.Sprint(rev))
	check(os.MkdirAll(dir, 0755))
	for name, body := range files {
		if (!contains(subscriptionFiles, name) && name != internalSubscriptionMetaFile) || body == "" {
			fail("PUBLICATION_INVALID", "订阅文件名无效")
		}
		atomicWriteNoDirSync(filepath.Join(dir, name), []byte(body), 0644)
	}
	syncDir(dir)
}
func (p PublicStore) CleanupOldRevisions(key string, keepRev int64) {
	if !hashRE.MatchString(key) {
		return
	}
	if entries, err := os.ReadDir(filepath.Join(p.Root, "data", key)); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			if oldRev, err := strconv.ParseInt(entry.Name(), 10, 64); err == nil && oldRev > 0 && oldRev < keepRev-1 {
				_ = os.RemoveAll(filepath.Join(p.Root, "data", key, entry.Name()))
			}
		}
	}
}
func (p PublicStore) Publish(key string, rev int64, files map[string]string, meta ...M) {
	p.PreparePublishFiles(key, rev, files)
	idx := p.Current()
	entry := M{"revision": rev, "files": publicationManifest(files)}
	if len(meta) > 0 && meta[0] != nil {
		if ui := str(meta[0]["userinfo"]); ui != "" {
			entry["userinfo"] = ui
		}
	}
	idx[key] = entry
	p.writeIndex(idx)
	p.CleanupOldRevisions(key, rev)
}

type PublicIndexBatch struct {
	store   PublicStore
	idx     M
	dirty   bool
	revoked []string
	cleanup map[string]int64
}

func (p PublicStore) NewIndexBatch() *PublicIndexBatch {
	cur := p.cachedCurrent()
	cloned := make(M, len(cur))
	for k, v := range cur {
		cloned[k] = v
	}
	return &PublicIndexBatch{store: p, idx: cloned}
}

func (b *PublicIndexBatch) CurrentEntry(key string) M {
	if b == nil || b.idx == nil {
		return nil
	}
	return mapping(b.idx[key])
}

func (b *PublicIndexBatch) StageSet(key string, rev int64, files map[string]string, userinfo string) {
	entry := M{"revision": rev, "files": publicationManifest(files)}
	if userinfo != "" {
		entry["userinfo"] = userinfo
	}
	b.idx[key] = entry
	if b.cleanup == nil {
		b.cleanup = map[string]int64{}
	}
	b.cleanup[key] = rev
	b.dirty = true
}

func (b *PublicIndexBatch) StageUserinfo(key, userinfo string) {
	if !hashRE.MatchString(key) {
		return
	}
	entry := mapping(b.idx[key])
	if len(entry) == 0 || str(entry["userinfo"]) == userinfo {
		return
	}
	cloned := M{}
	for k, v := range entry {
		cloned[k] = v
	}
	if userinfo == "" {
		delete(cloned, "userinfo")
	} else {
		cloned["userinfo"] = userinfo
	}
	b.idx[key] = cloned
	b.dirty = true
}

func (b *PublicIndexBatch) StageRevoke(key string) {
	if key == "" {
		return
	}
	if _, exists := b.idx[key]; exists {
		delete(b.idx, key)
		b.dirty = true
	}
	if hashRE.MatchString(key) {
		b.revoked = append(b.revoked, key)
	}
}

func (b *PublicIndexBatch) Commit() {
	if b == nil {
		return
	}
	if b.dirty {
		b.store.writeIndex(b.idx)
		b.dirty = false
	}
	for key, rev := range b.cleanup {
		b.store.CleanupOldRevisions(key, rev)
	}
	b.cleanup = nil
	if len(b.revoked) > 0 {
		accessDir := b.store.accessDir()
		for _, key := range b.revoked {
			publicAccessWriter.drop(accessDir, key)
			_ = os.RemoveAll(filepath.Join(b.store.Root, "data", key))
			_ = os.Remove(filepath.Join(accessDir, key+".jsonl"))
		}
		b.revoked = nil
	}
}

func (p PublicStore) ReadWithMeta(t, name string) ([]byte, M) {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) || !contains(subscriptionFiles, name) {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	key := hash([]byte(t))
	entry := mapping(p.cachedCurrent()[key])
	if len(entry) == 0 {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	expectedHash := str(mapping(entry["files"])[name])
	if expectedHash == "" {
		fail("NOT_FOUND", "订阅格式未生成或不存在", 404)
	}
	rev := integer(entry["revision"])
	if rev < 1 {
		fail("PUBLICATION_INVALID", "订阅暂不可用", 503)
	}
	b := read(filepath.Join(p.Root, "data", key, fmt.Sprint(rev), name))
	if len(b) > 1024*1024 || hash(b) != expectedHash {
		fail("PUBLICATION_INVALID", "订阅暂不可用", 503)
	}
	return b, M{"userinfo": str(entry["userinfo"])}
}
func (p PublicStore) Read(t, name string) []byte {
	b, _ := p.ReadWithMeta(t, name)
	return b
}
func formatAccessRecord(clientIP, ua, format, status string) string {
	if len(clientIP) > 64 {
		clientIP = clientIP[:64]
	}
	if len(ua) > 256 {
		ua = string([]rune(ua)[:min(len([]rune(ua)), 256)])
	}
	if len(format) > 32 {
		format = format[:32]
	}
	rec, err := json.Marshal(M{
		"at":         now(),
		"ip":         clientIP,
		"user_agent": ua,
		"format":     format,
		"status":     status,
	})
	check(err)
	return string(rec)
}
func (p PublicStore) RecordAccessAsync(t, clientIP, ua, format, status string) {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) {
		return
	}
	key := hash([]byte(t))
	if len(mapping(p.cachedCurrent()[key])) == 0 {
		return
	}
	line := formatAccessRecord(clientIP, ua, format, status)
	publicAccessWriter.enqueue(p, key, clientIP, status, line)
}
func (p PublicStore) RecordAccess(t, clientIP, ua, format, status string) {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) {
		return
	}
	key := hash([]byte(t))
	idx := p.Current()
	if len(mapping(idx[key])) == 0 {
		return
	}
	unlock := p.AccessLock()
	defer unlock()
	accessDir := p.accessDir()
	accessPath := filepath.Join(accessDir, key+".jsonl")
	isNewFile := !exists(accessPath)
	var lines []string
	if !isNewFile {
		for _, line := range strings.Split(strings.TrimSpace(string(read(accessPath))), "\n") {
			if strings.TrimSpace(line) != "" {
				lines = append(lines, line)
			}
		}
	}
	if len(lines) >= 50 {
		lines = lines[len(lines)-49:]
	}
	lines = append(lines, formatAccessRecord(clientIP, ua, format, status))
	atomicWrite(accessPath, []byte(strings.Join(lines, "\n")+"\n"), 0644)
	nowTime := time.Now()
	if isNewFile || accessPruneDue(accessDir, nowTime) {
		if entries, err := os.ReadDir(accessDir); err == nil {
			for _, entry := range entries {
				if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".jsonl") {
					continue
				}
				staleKey := strings.TrimSuffix(entry.Name(), ".jsonl")
				if hashRE.MatchString(staleKey) && idx[staleKey] == nil {
					_ = os.Remove(filepath.Join(accessDir, entry.Name()))
				}
			}
			markAccessPruned(accessDir, nowTime)
		}
	}
}
func (p PublicStore) ReadAccess(key string) M {
	empty := M{"items": []M{}, "unique_ips_24h": 0, "blocked_count": 0, "leak_warning": false}
	if !hashRE.MatchString(key) {
		return empty
	}
	memLines := publicAccessWriter.snapshot(p.accessDir(), key)
	accessPath := filepath.Join(p.accessDir(), key+".jsonl")
	var raw []byte
	if err := Attempt(func() {
		if exists(accessPath) {
			raw = read(accessPath)
		}
	}); err != nil {
		raw = nil
	}
	var rawLines []string
	seen := map[string]bool{}
	if len(raw) > 0 {
		for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
			line = strings.TrimSpace(line)
			if line != "" {
				rawLines = append(rawLines, line)
				seen[line] = true
			}
		}
	}
	for _, line := range memLines {
		line = strings.TrimSpace(line)
		if line != "" && !seen[line] {
			rawLines = append(rawLines, line)
			seen[line] = true
		}
	}
	if len(rawLines) == 0 {
		return empty
	}
	if len(rawLines) > 50 {
		rawLines = rawLines[len(rawLines)-50:]
	}
	items := make([]M, 0, len(rawLines))
	cutoff := time.Now().UTC().Add(-24 * time.Hour)
	ips24h := map[string]bool{}
	var blocked int64
	for i := len(rawLines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(rawLines[i])
		if line == "" {
			continue
		}
		var item M
		if err := json.Unmarshal([]byte(line), &item); err != nil {
			continue
		}
		items = append(items, item)
		if str(item["status"]) == "blocked_bot" {
			blocked++
		}
		if ip := str(item["ip"]); ip != "" && str(item["status"]) == "delivered" {
			if ts, err := time.Parse(time.RFC3339Nano, str(item["at"])); err == nil && !ts.Before(cutoff) {
				ips24h[ip] = true
			}
		}
	}
	return M{
		"items":          items,
		"unique_ips_24h": len(ips24h),
		"blocked_count":  blocked,
		"leak_warning":   len(ips24h) >= 5,
	}
}
func cloneEndpointMap(ep M) M {
	out := make(M, len(ep))
	for k, v := range ep {
		out[k] = v
	}
	return out
}

func isDomainName(s string) bool {
	s = strings.TrimSpace(s)
	if s == "" {
		return false
	}
	_, err := netip.ParseAddr(stripIPv6Brackets(s))
	return err != nil
}

const subscriptionNamingMetaKey = "subscription-naming-mode"

func subscriptionNamingMode(d *DB) string {
	if str(d.Value("SELECT value FROM meta WHERE key=?", subscriptionNamingMetaKey)) == "node_name" {
		return "node_name"
	}
	return "node_id"
}

func sanitizeSubscriptionLabel(s string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(s) {
		if strings.ContainsRune(",;[]=\r\n\x00", r) || r < 32 || r == 127 {
			b.WriteByte(' ')
		} else {
			b.WriteRune(r)
		}
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func defaultSubscriptionBaseName(ep M, nodeRow M) string {
	protocol := str(ep["protocol"])
	if str(ep["naming_mode"]) == "node_name" {
		nodeName := str(ep["node_name"])
		if nodeName == "" && nodeRow != nil {
			nodeName = str(nodeRow["node_name"])
			if nodeName == "" {
				nodeName = str(nodeRow["name"])
			}
		}
		if clean := sanitizeSubscriptionLabel(nodeName); clean != "" {
			return clean + " · " + protocolDisplayName(protocol)
		}
	}
	return str(ep["node_id"]) + "-" + strings.ToUpper(protocol)
}

func extractSubscriptionNodeURIs(rawV2ray []byte) []M {
	trimmed := strings.TrimSpace(string(rawV2ray))
	if trimmed == "" {
		return nil
	}
	decoded, err := base64.StdEncoding.DecodeString(trimmed)
	if err != nil {
		decoded, err = base64.RawStdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil
		}
	}
	var out []M
	for _, line := range strings.Split(strings.TrimSpace(string(decoded)), "\n") {
		uri := strings.TrimSpace(line)
		if uri == "" {
			continue
		}
		scheme, rest, ok := strings.Cut(uri, "://")
		if !ok {
			continue
		}
		proto := strings.ToLower(strings.TrimSpace(scheme))
		if proto == "ss" {
			proto = "shadowsocks"
		}
		name := ""
		if proto == "vmess" {
			if payload, decErr := base64.StdEncoding.DecodeString(strings.TrimSpace(rest)); decErr == nil {
				var vm map[string]any
				if json.Unmarshal(payload, &vm) == nil {
					name = str(vm["ps"])
				}
			}
		} else if idx := strings.LastIndex(uri, "#"); idx >= 0 && idx+1 < len(uri) {
			frag := uri[idx+1:]
			if unesc, err := url.PathUnescape(frag); err == nil {
				name = unesc
			} else if unesc, err := url.QueryUnescape(frag); err == nil {
				name = unesc
			} else {
				name = frag
			}
		}
		if name == "" {
			name = protocolDisplayName(proto)
		}
		out = append(out, M{"name": name, "protocol": proto, "uri": uri})
	}
	return out
}

// expandSubscriptionEndpoints applies route overrides and node-level address mode
// (dual_stack, split_v4_v6, ipv4_only, ipv6_only) without altering node credentials.
func expandSubscriptionEndpoints(ep M, nodeRow M, route M) []M {
	base := cloneEndpointMap(ep)
	if route != nil {
		if po := integer(route["port_override"]); po > 0 {
			base["port"] = po
		}
		if lb := str(route["route_label"]); lb != "" {
			base["route_label"] = lb
		}
		if so := str(route["server_override"]); so != "" {
			base["server"] = so
			return []M{base}
		}
	}

	publicHost := str(nodeRow["public_host"])
	publicIPv4 := str(nodeRow["public_ipv4"])
	publicIPv6 := str(nodeRow["public_ipv6"])
	mode := str(nodeRow["subscription_address_mode"])
	if mode == "" {
		mode = "dual_stack"
	}

	origServer := str(base["server"])
	tlsEnabled := base["tls"] == nil || boolean(base["tls"])
	// Preserve TLS SNI from domain before substituting a literal IPv4/IPv6 server.
	if tlsEnabled && str(base["sni"]) == "" {
		if isDomainName(origServer) {
			base["sni"] = origServer
		} else if isDomainName(publicHost) {
			base["sni"] = publicHost
		}
	}

	baseLabel := str(base["route_label"])
	if baseLabel == "" {
		baseLabel = defaultSubscriptionBaseName(base, nodeRow)
	}

	switch mode {
	case "ipv4_only":
		if publicIPv4 != "" {
			base["server"] = publicIPv4
		}
		return []M{base}
	case "ipv6_only":
		if publicIPv6 != "" {
			base["server"] = publicIPv6
		}
		return []M{base}
	case "split_v4_v6":
		var out []M
		if publicIPv4 != "" {
			v4 := cloneEndpointMap(base)
			v4["server"] = publicIPv4
			v4["route_label"] = baseLabel + "-IPv4"
			v4["address_family"] = "ipv4"
			out = append(out, v4)
		}
		if publicIPv6 != "" {
			v6 := cloneEndpointMap(base)
			v6["server"] = publicIPv6
			v6["route_label"] = baseLabel + "-IPv6"
			v6["address_family"] = "ipv6"
			out = append(out, v6)
		}
		if len(out) > 0 {
			return out
		}
	}

	// dual_stack (default): prefer configured endpoint server / public_host, fallback to IPv4/IPv6.
	if str(base["server"]) == "" {
		switch {
		case publicHost != "":
			base["server"] = publicHost
		case publicIPv4 != "":
			base["server"] = publicIPv4
		case publicIPv6 != "":
			base["server"] = publicIPv6
		}
	}
	return []M{base}
}

func hostForURI(server string) string {
	if strings.Contains(server, ":") && !strings.HasPrefix(server, "[") {
		return "[" + server + "]"
	}
	return server
}
func buildSBTLS(sni string, alpn []string) M {
	tls := M{"enabled": true}
	if sni != "" {
		tls["server_name"] = sni
	}
	if len(alpn) > 0 {
		tls["alpn"] = alpn
	}
	return tls
}

func buildSBTransport(trType, trPath, trHost, trSvc string) M {
	if trType == "" {
		return nil
	}
	tr := M{"type": trType}
	switch trType {
	case "ws":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["headers"] = M{"Host": trHost}
		}
	case "grpc":
		if trSvc != "" {
			tr["service_name"] = trSvc
		}
	case "http":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["host"] = []string{trHost}
		}
	case "httpupgrade":
		if trPath != "" {
			tr["path"] = trPath
		}
		if trHost != "" {
			tr["host"] = trHost
		}
	}
	return tr
}

func applyMihomoTransport(p M, trType, trPath, trHost, trSvc string) {
	switch trType {
	case "ws":
		p["network"] = "ws"
		opts := M{}
		if trPath != "" {
			opts["path"] = trPath
		}
		if trHost != "" {
			opts["headers"] = M{"Host": trHost}
		}
		if len(opts) > 0 {
			p["ws-opts"] = opts
		}
	case "httpupgrade":
		p["network"] = "ws"
		opts := M{"v2ray-http-upgrade": true}
		if trPath != "" {
			opts["path"] = trPath
		}
		if trHost != "" {
			opts["headers"] = M{"Host": trHost}
		}
		p["ws-opts"] = opts
	case "grpc":
		p["network"] = "grpc"
		if trSvc != "" {
			p["grpc-opts"] = M{"grpc-service-name": trSvc}
		}
	case "http":
		p["network"] = "h2"
		opts := M{}
		if trPath != "" {
			opts["path"] = trPath
		}
		if trHost != "" {
			opts["host"] = []string{trHost}
		}
		if len(opts) > 0 {
			p["h2-opts"] = opts
		}
	}
}

func appendTransportParams(q url.Values, trType, trPath, trHost, trSvc string) {
	if trType == "" {
		q.Set("type", "tcp")
		return
	}
	q.Set("type", trType)
	if trPath != "" {
		q.Set("path", trPath)
	}
	if trHost != "" {
		q.Set("host", trHost)
	}
	if trSvc != "" {
		q.Set("serviceName", trSvc)
	}
}

func renderSubscriptions(endpoints []M, presetArgs ...string) (map[string]string, []M) {
	rulePreset := "balanced"
	if len(presetArgs) > 0 && presetArgs[0] != "" {
		rulePreset = presetArgs[0]
	}
	proxies := []M{}
	sbOutbounds := []M{}
	uris := []string{}
	entries := make([]M, 0, len(endpoints))
	metaEntries := make([]M, 0, len(endpoints))
	surge := []string{}
	nameCounts := map[string]int{}
	for _, e := range endpoints {
		protocol := str(e["protocol"])
		name := str(e["route_label"])
		if name == "" {
			name = defaultSubscriptionBaseName(e, nil)
		}
		nameCounts[name]++
		if nameCounts[name] > 1 {
			name += "-" + str(e["inbound_id"])
		}
		for _, k := range []string{"server", "sni", "uuid", "route_label"} {
			s := str(e[k])
			if strings.ContainsAny(s, ",;[]=\r\n\x00") {
				fail("SUBSCRIPTION_INVALID", "订阅字段包含不支持的分隔符")
			}
		}
		for _, k := range []string{"password", "server_password", "obfs_password", "transport_path", "transport_host", "transport_service_name"} {
			s := str(e[k])
			if strings.ContainsAny(s, ",;[]\r\n\x00") {
				fail("SUBSCRIPTION_INVALID", "订阅凭据或传输字段包含不支持的分隔符")
			}
		}
		server := str(e["server"])
		port := integer(e["port"])
		sni := str(e["sni"])
		password := str(e["password"])
		uuidStr := str(e["uuid"])
		alpn := stringsOf(e["alpn"])
		tlsEnabled := e["tls"] == nil || boolean(e["tls"])
		flow := str(e["flow"])
		method := str(e["method"])
		serverPassword := str(e["server_password"])
		realityPub := str(e["reality_public_key"])
		realitySID := str(e["reality_short_id"])
		obfsType := str(e["obfs_type"])
		obfsPassword := str(e["obfs_password"])
		upMbps := integer(e["up_mbps"])
		downMbps := integer(e["down_mbps"])
		trType := str(e["transport_type"])
		trPath := str(e["transport_path"])
		trHost := str(e["transport_host"])
		trSvc := str(e["transport_service_name"])

		var p M
		var sbOutbound M
		var uri string
		switch protocol {
		case "tuic":
			if len(alpn) == 0 {
				alpn = []string{"h3"}
			}
			if !match(`^[A-Za-z0-9./_-]{1,32}$`, alpn[0]) {
				fail("SUBSCRIPTION_INVALID", "ALPN 字段无效")
			}
			p = M{"name": name, "type": "tuic", "server": server, "port": port, "uuid": uuidStr, "password": password, "sni": sni, "alpn": alpn, "congestion-controller": "cubic", "udp-relay-mode": "native", "skip-cert-verify": false, "udp": true}
			surge = append(surge, fmt.Sprintf("%s = tuic-v5, %s, %d, uuid=%s, password=%s, sni=%s, alpn=%s, skip-cert-verify=false", name, server, port, uuidStr, password, sni, alpn[0]))
			sbOutbound = M{
				"type": "tuic", "tag": name, "server": server, "server_port": port,
				"uuid": uuidStr, "password": password, "congestion_control": "cubic", "udp_relay_mode": "native",
				"tls": buildSBTLS(sni, alpn),
			}
			uri = fmt.Sprintf("tuic://%s:%s@%s:%d?congestion_control=cubic&udp_relay_mode=native&alpn=%s&sni=%s#%s",
				url.QueryEscape(uuidStr), url.QueryEscape(password),
				hostForURI(server), port,
				url.QueryEscape(alpn[0]), url.QueryEscape(sni), url.PathEscape(name))
		case "anytls":
			p = M{"name": name, "type": "anytls", "server": server, "port": port, "password": password, "sni": sni, "skip-cert-verify": false, "udp": true}
			if len(alpn) > 0 {
				p["alpn"] = alpn
			}
			surge = append(surge, fmt.Sprintf("%s = anytls, %s, %d, password=%s, sni=%s, skip-cert-verify=false", name, server, port, password, sni))
			sbOutbound = M{
				"type": "anytls", "tag": name, "server": server, "server_port": port,
				"password": password, "tls": buildSBTLS(sni, alpn),
			}
			uri = fmt.Sprintf("anytls://%s@%s:%d?sni=%s#%s",
				url.QueryEscape(password), hostForURI(server), port, url.QueryEscape(sni), url.PathEscape(name))
		case "vless":
			p = M{"name": name, "type": "vless", "server": server, "port": port, "uuid": uuidStr, "udp": true}
			if flow != "" {
				p["flow"] = flow
			}
			sbOutbound = M{"type": "vless", "tag": name, "server": server, "server_port": port, "uuid": uuidStr}
			if flow != "" {
				sbOutbound["flow"] = flow
			}
			q := url.Values{"encryption": {"none"}}
			if flow != "" {
				q.Set("flow", flow)
			}
			if realityPub != "" {
				p["tls"] = true
				p["client-fingerprint"] = "chrome"
				if sni != "" {
					p["servername"] = sni
					q.Set("sni", sni)
				}
				ro := M{"public-key": realityPub}
				if realitySID != "" {
					ro["short-id"] = realitySID
					q.Set("sid", realitySID)
				}
				p["reality-opts"] = ro
				sbReality := M{"enabled": true, "public_key": realityPub}
				if realitySID != "" {
					sbReality["short_id"] = realitySID
				}
				sbOutbound["tls"] = M{
					"enabled":     true,
					"server_name": sni,
					"utls":        M{"enabled": true, "fingerprint": "chrome"},
					"reality":     sbReality,
				}
				q.Set("security", "reality")
				q.Set("pbk", realityPub)
				q.Set("fp", "chrome")
			} else if tlsEnabled {
				p["tls"] = true
				p["skip-cert-verify"] = false
				if sni != "" {
					p["servername"] = sni
					q.Set("sni", sni)
				}
				if len(alpn) > 0 {
					p["alpn"] = alpn
				}
				sbOutbound["tls"] = buildSBTLS(sni, alpn)
				q.Set("security", "tls")
			} else {
				q.Set("security", "none")
			}
			applyMihomoTransport(p, trType, trPath, trHost, trSvc)
			if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
				sbOutbound["transport"] = sbTr
			}
			appendTransportParams(q, trType, trPath, trHost, trSvc)
			uri = fmt.Sprintf("vless://%s@%s:%d?%s#%s", url.QueryEscape(uuidStr), hostForURI(server), port, q.Encode(), url.PathEscape(name))
		case "vmess":
			p = M{"name": name, "type": "vmess", "server": server, "port": port, "uuid": uuidStr, "alterId": 0, "cipher": "auto", "udp": true}
			sbOutbound = M{"type": "vmess", "tag": name, "server": server, "server_port": port, "uuid": uuidStr, "security": "auto", "alter_id": 0}
			surgeLine := fmt.Sprintf("%s = vmess, %s, %d, username=%s, vmess-aead=true", name, server, port, uuidStr)
			if tlsEnabled {
				p["tls"] = true
				p["skip-cert-verify"] = false
				if sni != "" {
					p["servername"] = sni
					surgeLine += fmt.Sprintf(", tls=true, sni=%s, skip-cert-verify=false", sni)
				} else {
					surgeLine += ", tls=true, skip-cert-verify=false"
				}
				if len(alpn) > 0 {
					p["alpn"] = alpn
				}
				sbOutbound["tls"] = buildSBTLS(sni, alpn)
			}
			applyMihomoTransport(p, trType, trPath, trHost, trSvc)
			if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
				sbOutbound["transport"] = sbTr
			}
			if trType == "ws" {
				surgeLine += fmt.Sprintf(", ws=true, ws-path=%s", trPath)
				if trHost != "" {
					surgeLine += fmt.Sprintf(", ws-headers=Host:%s", trHost)
				}
			}
			surge = append(surge, surgeLine)
			vmessNet := trType
			if vmessNet == "" {
				vmessNet = "tcp"
			}
			vmessHost, vmessPath := trHost, trPath
			if vmessNet == "grpc" {
				vmessPath = trSvc
			}
			tlsFlag := ""
			if tlsEnabled {
				tlsFlag = "tls"
			}
			vmJSON := canonical(M{"v": "2", "ps": name, "add": server, "port": port, "id": uuidStr, "aid": 0, "scy": "auto", "net": vmessNet, "type": "none", "host": vmessHost, "path": vmessPath, "tls": tlsFlag, "sni": sni})
			uri = "vmess://" + base64.StdEncoding.EncodeToString(vmJSON)
		case "trojan":
			p = M{"name": name, "type": "trojan", "server": server, "port": port, "password": password, "skip-cert-verify": false, "udp": true}
			if sni != "" {
				p["sni"] = sni
			}
			if len(alpn) > 0 {
				p["alpn"] = alpn
			}
			applyMihomoTransport(p, trType, trPath, trHost, trSvc)
			surgeLine := fmt.Sprintf("%s = trojan, %s, %d, password=%s", name, server, port, password)
			if sni != "" {
				surgeLine += ", sni=" + sni
			}
			surgeLine += ", skip-cert-verify=false"
			if trType == "ws" {
				surgeLine += fmt.Sprintf(", ws=true, ws-path=%s", trPath)
				if trHost != "" {
					surgeLine += fmt.Sprintf(", ws-headers=Host:%s", trHost)
				}
			}
			surge = append(surge, surgeLine)
			sbOutbound = M{"type": "trojan", "tag": name, "server": server, "server_port": port, "password": password}
			if tlsEnabled || sni != "" {
				sbOutbound["tls"] = buildSBTLS(sni, alpn)
			}
			if sbTr := buildSBTransport(trType, trPath, trHost, trSvc); sbTr != nil {
				sbOutbound["transport"] = sbTr
			}
			q := url.Values{}
			if sni != "" {
				q.Set("sni", sni)
			}
			if trType != "" {
				appendTransportParams(q, trType, trPath, trHost, trSvc)
			}
			rawQ := q.Encode()
			if rawQ != "" {
				uri = fmt.Sprintf("trojan://%s@%s:%d?%s#%s", url.QueryEscape(password), hostForURI(server), port, rawQ, url.PathEscape(name))
			} else {
				uri = fmt.Sprintf("trojan://%s@%s:%d#%s", url.QueryEscape(password), hostForURI(server), port, url.PathEscape(name))
			}
		case "hysteria2":
			p = M{"name": name, "type": "hysteria2", "server": server, "port": port, "password": password, "sni": sni, "skip-cert-verify": false, "udp": true}
			if len(alpn) > 0 {
				p["alpn"] = alpn
			}
			if upMbps > 0 {
				p["up"] = fmt.Sprintf("%d Mbps", upMbps)
			}
			if downMbps > 0 {
				p["down"] = fmt.Sprintf("%d Mbps", downMbps)
			}
			if obfsType != "" {
				p["obfs"] = obfsType
				if obfsPassword != "" {
					p["obfs-password"] = obfsPassword
				}
			}
			surgeLine := fmt.Sprintf("%s = hysteria2, %s, %d, password=%s, sni=%s, skip-cert-verify=false", name, server, port, password, sni)
			if downMbps > 0 {
				surgeLine += fmt.Sprintf(", download-bandwidth=%d", downMbps)
			}
			if obfsType == "salamander" && obfsPassword != "" {
				surgeLine += fmt.Sprintf(", obfs=salamander, obfs-password=%s", obfsPassword)
			}
			surge = append(surge, surgeLine)
			sbOutbound = M{"type": "hysteria2", "tag": name, "server": server, "server_port": port, "password": password, "tls": buildSBTLS(sni, alpn)}
			if upMbps > 0 {
				sbOutbound["up_mbps"] = upMbps
			}
			if downMbps > 0 {
				sbOutbound["down_mbps"] = downMbps
			}
			if obfsType != "" {
				obfsObj := M{"type": obfsType}
				if obfsPassword != "" {
					obfsObj["password"] = obfsPassword
				}
				sbOutbound["obfs"] = obfsObj
			}
			q := url.Values{"sni": {sni}}
			if obfsType != "" {
				q.Set("obfs", obfsType)
				if obfsPassword != "" {
					q.Set("obfs-password", obfsPassword)
				}
			}
			uri = fmt.Sprintf("hysteria2://%s@%s:%d?%s#%s", url.QueryEscape(password), hostForURI(server), port, q.Encode(), url.PathEscape(name))
		case "shadowsocks":
			if method == "" {
				method = "2022-blake3-aes-128-gcm"
			}
			clientPass := password
			if serverPassword != "" {
				clientPass = serverPassword + ":" + password
			}
			p = M{"name": name, "type": "ss", "server": server, "port": port, "cipher": method, "password": clientPass, "udp": true}
			surge = append(surge, fmt.Sprintf("%s = ss, %s, %d, encrypt-method=%s, password=%s, udp-relay=true", name, server, port, method, clientPass))
			sbOutbound = M{"type": "shadowsocks", "tag": name, "server": server, "server_port": port, "method": method, "password": clientPass}
			userInfoEnc := base64.RawURLEncoding.EncodeToString([]byte(method + ":" + clientPass))
			uri = fmt.Sprintf("ss://%s@%s:%d#%s", userInfoEnc, hostForURI(server), port, url.PathEscape(name))
		default:
			fail("SUBSCRIPTION_INVALID", "协议不受支持")
		}
		proxies = append(proxies, p)
		sbOutbounds = append(sbOutbounds, sbOutbound)
		uris = append(uris, uri)
		entry := pick(e, "node_id", "node_name", "inbound_id", "tag", "protocol", "server", "port", "sni", "credential_generation")
		if family := str(e["address_family"]); family != "" {
			entry["address_family"] = family
		}
		entry["client_name"] = name
		entry["alpn"] = strings.Join(alpn, ", ")
		entries = append(entries, entry)
		metaEntry := M{
			"client_name":    name,
			"node_id":        str(e["node_id"]),
			"node_name":      str(e["node_name"]),
			"region":         str(e["region"]),
			"protocol":       protocol,
			"address_family": str(e["address_family"]),
		}
		metaEntries = append(metaEntries, metaEntry)
	}
	if len(proxies) == 0 {
		fail("NOT_READY", "尚无已验证的订阅节点", 409)
	}
	surgeList := "# No Surge-compatible nodes available\n"
	if len(surge) > 0 {
		surgeList = strings.Join(surge, "\n") + "\n"
	}
	proxiesOnly, err := yaml.Marshal(M{"proxies": proxies})
	check(err)
	nodelistYAML := string(proxiesOnly)
	clashYAML := buildClashFullProfile(proxies, rulePreset)
	sbJSON := string(canonical(M{"outbounds": sbOutbounds}))
	sbProfileJSON := buildSingBoxFullProfile(sbOutbounds, rulePreset)
	v2rayTxt := base64.StdEncoding.EncodeToString([]byte(strings.Join(uris, "\n")))
	metaIndex := buildSubscriptionMetaIndex(metaEntries)
	return map[string]string{
		"surge.conf":                surgeList,
		"mihomo.yaml":               nodelistYAML,
		"clash.yaml":                clashYAML,
		"proxies.yaml":              nodelistYAML,
		"sing-box.json":             sbJSON,
		"sing-box-profile.json":     sbProfileJSON,
		"v2ray.txt":                 v2rayTxt,
		internalSubscriptionMetaFile: metaIndex,
	}, entries
}
