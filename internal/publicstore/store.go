// Package publicstore implements the zero-privilege read-only public subscription
// file store, self-service portal renderer, and public HTTP handler.
// Compile-time invariant: this package must NEVER depend on vault or sqlitepool.
package publicstore

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sbctl/internal/kernel"
	"sbctl/internal/subrender"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

type M = kernel.M
type Fault = kernel.Fault

func fail(code, message string, status ...int)            { kernel.Fail(code, message, status...) }
func check(err error)                                     { kernel.Check(err) }
func Attempt(fn func()) error                             { return kernel.Attempt(fn) }
func now() string                                         { return kernel.Now() }
func hash(b []byte) string                                { return kernel.Hash(b) }
func canonical(v any) []byte                              { return kernel.Canonical(v) }
func prettyJSON(v any) []byte                             { return kernel.PrettyJSON(v) }
func digest(v any) string                                 { return kernel.Digest(v) }
func decode(data []byte, target any)                      { kernel.Decode(data, target) }
func decodeLimited(data []byte, target any, limit int)    { kernel.DecodeLimited(data, target, limit) }
func decodeTrusted(data []byte, target any)               { kernel.DecodeTrusted(data, target) }
func object(data []byte) M                                { return kernel.Object(data) }
func objectTrusted(data []byte) M                         { return kernel.ObjectTrusted(data) }
func read(path string) []byte                             { return kernel.Read(path) }
func readLimited(path string, limit int) []byte           { return kernel.ReadLimited(path, limit) }
func atomicWrite(path string, data []byte, m os.FileMode) { kernel.AtomicWrite(path, data, m) }
func atomicWriteNoDirSync(p string, d []byte, m os.FileMode) { kernel.AtomicWriteNoDirSync(p, d, m) }
func syncDir(dir string)                                  { kernel.SyncDir(dir) }
func fileLock(path string, timeout time.Duration) func()  { return kernel.FileLock(path, timeout) }
func exists(path string) bool                             { return kernel.Exists(path) }
func inode(info os.FileInfo) uint64                       { return kernel.FileInode("", info) }
func str(v any) string                                    { return kernel.Str(v) }
func integer(v any) int64                                 { return kernel.Integer(v) }
func boolean(v any) bool                                  { return kernel.Boolean(v) }
func mapping(v any) M                                     { return kernel.Mapping(v) }
func array(v any) []any                                   { return kernel.Array(v) }
func stringsOf(v any) []string                            { return kernel.StringsOf(v) }
func contains(a []string, s string) bool                  { return kernel.Contains(a, s) }

const internalSubscriptionMetaFile = subrender.InternalMetaFile
const MaxPublicIndexBytes = maxPublicIndexBytes

var hashRE = regexp.MustCompile(`^[a-f0-9]{64}$`)
var tokenMatchRE = regexp.MustCompile(`^[A-Za-z0-9_-]{40,100}$`)

func match(pattern, s string) bool {
	if pattern == `^[A-Za-z0-9_-]{40,100}$` {
		return tokenMatchRE.MatchString(s)
	}
	re, err := regexp.Compile(pattern)
	return err == nil && re.MatchString(s)
}

type Hooks struct {
	OnAccessDrop   func(n uint64)
	OnError        func(component string, err error)
	OnRecoverPanic func(component string, recovered any)
	OnObserveSub   func(format, status string)
}

var (
	hooksMu     sync.RWMutex
	activeHooks Hooks
)

func SetHooks(h Hooks) {
	hooksMu.Lock()
	activeHooks = h
	hooksMu.Unlock()
}

func notifyAccessDrop(n uint64) {
	hooksMu.RLock()
	fn := activeHooks.OnAccessDrop
	hooksMu.RUnlock()
	if fn != nil {
		fn(n)
	}
}

func notifyError(component string, err error) {
	hooksMu.RLock()
	fn := activeHooks.OnError
	hooksMu.RUnlock()
	if fn != nil {
		fn(component, err)
	}
}

func notifyObserveSub(format, status string) {
	hooksMu.RLock()
	fn := activeHooks.OnObserveSub
	hooksMu.RUnlock()
	if fn != nil {
		fn(format, status)
	}
}

type Store = PublicStore
type IndexBatch = PublicIndexBatch

func FlushAccess() {
	publicAccessWriter.flushOnce()
}

func PublicationManifest(files map[string]string) M {
	return publicationManifest(files)
}

func (p PublicStore) CachedCurrent() M {
	return p.cachedCurrent()
}

func (p PublicStore) LivePublication(key string) (revision any, known bool) {
	err := Attempt(func() {
		if entry := p.cachedCurrent()[key]; entry != nil {
			rev := integer(mapping(entry)["revision"])
			if rev < 1 {
				fail("PUBLICATION_INVALID", "订阅索引版本无效", 503)
			}
			revision = rev
		}
	})
	return revision, err == nil
}

func (p PublicStore) EffectiveAccessDir() string {
	return p.accessDir()
}

func (p PublicStore) ForceAccessPruneDue() {
	accessPruneMu.Lock()
	accessPruneAt[p.accessDir()] = time.Now().Add(-11 * time.Minute)
	accessPruneMu.Unlock()
}

var (
	accessPruneMu       sync.Mutex
	accessPruneAt       = map[string]time.Time{}
	accessPruneInterval = 10 * time.Minute

	indexCacheMu sync.RWMutex
	indexCache   = map[string]cachedIndexEntry{}

	pubFileCache = struct {
		mu      sync.RWMutex
		entries map[string]cachedPubFile
		order   []string
		bytes   int
	}{entries: map[string]cachedPubFile{}}
)

const (
	maxPubFileCacheBytes   = 32 << 20
	maxPubFileCacheEntries = 2048
)

type cachedPubFile struct {
	inode   uint64
	size    int64
	modNano int64
	sha256  string
	body    []byte
}

func purgePubFileCachePrefix(prefix string) {
	pubFileCache.mu.Lock()
	defer pubFileCache.mu.Unlock()
	if len(pubFileCache.entries) == 0 {
		return
	}
	pubFileCache.order = slices.DeleteFunc(pubFileCache.order, func(k string) bool {
		if !strings.HasPrefix(k, prefix) {
			return false
		}
		if e, ok := pubFileCache.entries[k]; ok {
			pubFileCache.bytes -= len(e.body)
			delete(pubFileCache.entries, k)
		}
		return true
	})
}

func lookupPubFileCache(path string, ino uint64, size, modNano int64, expectedHash string) ([]byte, bool) {
	pubFileCache.mu.RLock()
	e, ok := pubFileCache.entries[path]
	pubFileCache.mu.RUnlock()
	if ok && e.inode == ino && e.size == size && e.modNano == modNano && e.sha256 == expectedHash {
		return e.body, true
	}
	return nil, false
}

func storePubFileCache(path string, ino uint64, size, modNano int64, sha string, body []byte) {
	if len(body) > 2<<20 {
		return
	}
	pubFileCache.mu.Lock()
	defer pubFileCache.mu.Unlock()
	if prev, ok := pubFileCache.entries[path]; ok {
		pubFileCache.bytes -= len(prev.body)
		pubFileCache.entries[path] = cachedPubFile{inode: ino, size: size, modNano: modNano, sha256: sha, body: body}
		pubFileCache.bytes += len(body)
		return
	}
	for len(pubFileCache.order) > 0 && (len(pubFileCache.order) >= maxPubFileCacheEntries || pubFileCache.bytes+len(body) > maxPubFileCacheBytes) {
		old := pubFileCache.order[0]
		pubFileCache.order = pubFileCache.order[1:]
		if prev, ok := pubFileCache.entries[old]; ok {
			pubFileCache.bytes -= len(prev.body)
			delete(pubFileCache.entries, old)
		}
	}
	pubFileCache.entries[path] = cachedPubFile{inode: ino, size: size, modNano: modNano, sha256: sha, body: body}
	pubFileCache.order = append(pubFileCache.order, path)
	pubFileCache.bytes += len(body)
}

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

type AsyncAccessWriter = asyncAccessWriter

func NewStoppedAccessWriter() *asyncAccessWriter {
	return &asyncAccessWriter{
		started:   true,
		pending:   map[string][]string{},
		flushing:  map[string][]string{},
		meta:      map[string]PublicStore{},
		botDedupe: map[string]time.Time{},
		wakeCh:    make(chan struct{}, 1),
	}
}

func (w *asyncAccessWriter) Enqueue(store PublicStore, key, clientIP, status, line string) {
	w.enqueue(store, key, clientIP, status, line)
}

func (w *asyncAccessWriter) TotalPending() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.totalPending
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
		defer func() {
			w.mu.Lock()
			w.started = false
			w.mu.Unlock()
			if r := recover(); r != nil {
				hooksMu.RLock()
				fn := activeHooks.OnRecoverPanic
				hooksMu.RUnlock()
				if fn != nil {
					fn("public-access-writer", r)
				}
			}
		}()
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
	var droppedCount uint64
	if w.totalPending >= 512 {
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
				droppedCount++
				break
			}
		}
	}
	q := append(w.pending[k], line)
	if len(q) > 50 {
		excess := len(q) - 50
		q = q[excess:]
		w.totalPending -= excess
		droppedCount += uint64(excess)
	}
	wasEmpty := w.totalPending == 0
	w.pending[k] = q
	w.meta[k] = store
	if len(w.order) > 1024 {
		compacted := make([]string, 0, w.totalPending+1)
		for _, okKey := range w.order {
			if len(w.pending[okKey]) > 0 {
				compacted = append(compacted, okKey)
			}
		}
		w.order = compacted
	}
	w.order = append(w.order, k)
	w.totalPending++
	shouldWake := wasEmpty || w.totalPending >= 32
	w.mu.Unlock()
	if droppedCount > 0 {
		notifyAccessDrop(droppedCount)
	}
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
				if targetErr := Attempt(func() {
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
				}); targetErr != nil {
					notifyError("public_access_flush", targetErr)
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
			notifyError("public_access_flush", err)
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

var subscriptionFiles = subrender.SubscriptionFiles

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
		purgePubFileCachePrefix(filepath.Join(p.Root, "data", key) + string(filepath.Separator))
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
		if pm := mapping(meta[0]["portal"]); len(pm) > 0 {
			entry["portal"] = pm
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

func (b *PublicIndexBatch) Len() int {
	if b == nil {
		return 0
	}
	return len(b.idx)
}

func (b *PublicIndexBatch) Has(key string) bool {
	return b != nil && b.idx != nil && b.idx[key] != nil
}

func (b *PublicIndexBatch) StageSet(key string, rev int64, files map[string]string, userinfo string, portal ...M) {
	entry := M{"revision": rev, "files": publicationManifest(files)}
	if userinfo != "" {
		entry["userinfo"] = userinfo
	}
	if len(portal) > 0 && len(portal[0]) > 0 {
		entry["portal"] = portal[0]
	}
	b.idx[key] = entry
	if b.cleanup == nil {
		b.cleanup = map[string]int64{}
	}
	b.cleanup[key] = rev
	b.dirty = true
}

func (b *PublicIndexBatch) StagePortal(key string, portal M) {
	if !hashRE.MatchString(key) || len(portal) == 0 {
		return
	}
	entry := mapping(b.idx[key])
	if len(entry) == 0 || digest(entry["portal"]) == digest(portal) {
		return
	}
	cloned := M{}
	for k, v := range entry {
		cloned[k] = v
	}
	cloned["portal"] = portal
	b.idx[key] = cloned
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
			purgePubFileCachePrefix(filepath.Join(b.store.Root, "data", key) + string(filepath.Separator))
			publicAccessWriter.drop(accessDir, key)
			_ = os.RemoveAll(filepath.Join(b.store.Root, "data", key))
			_ = os.Remove(filepath.Join(accessDir, key+".jsonl"))
		}
		b.revoked = nil
	}
}

func isValidPublicToken(t string) bool {
	if len(t) < 40 || len(t) > 100 {
		return false
	}
	for i := 0; i < len(t); i++ {
		c := t[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func (p PublicStore) HasValidToken(t string) bool {
	if !isValidPublicToken(t) {
		return false
	}
	key := hash([]byte(t))
	return len(mapping(p.cachedCurrent()[key])) > 0
}

func (p PublicStore) readEntryFile(key string, entry M, name string) []byte {
	expectedHash := str(mapping(entry["files"])[name])
	if expectedHash == "" {
		fail("NOT_FOUND", "订阅格式未生成或不存在", 404)
	}
	rev := integer(entry["revision"])
	if rev < 1 {
		fail("PUBLICATION_INVALID", "订阅暂不可用", 503)
	}
	filePath := filepath.Join(p.Root, "data", key, fmt.Sprint(rev), name)
	info, statErr := os.Stat(filePath)
	check(statErr)
	ino, size, modNano := inode(info), info.Size(), info.ModTime().UnixNano()
	if cached, ok := lookupPubFileCache(filePath, ino, size, modNano, expectedHash); ok {
		return cached
	}
	b := read(filePath)
	if len(b) > 1024*1024 || hash(b) != expectedHash {
		fail("PUBLICATION_INVALID", "订阅暂不可用", 503)
	}
	storePubFileCache(filePath, ino, size, modNano, expectedHash, b)
	return b
}

func (p PublicStore) ReadWithMeta(t, name string) ([]byte, M) {
	if !isValidPublicToken(t) || !contains(subscriptionFiles, name) {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	key := hash([]byte(t))
	entry := mapping(p.cachedCurrent()[key])
	if len(entry) == 0 {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	b := p.readEntryFile(key, entry, name)
	return b, M{"userinfo": str(entry["userinfo"])}
}

func (p PublicStore) ReadWithMetaAndInternal(t, name string) ([]byte, M, []M) {
	if !isValidPublicToken(t) || !contains(subscriptionFiles, name) {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	key := hash([]byte(t))
	entry := mapping(p.cachedCurrent()[key])
	if len(entry) == 0 {
		fail("NOT_FOUND", "订阅不存在或已撤销", 404)
	}
	b := p.readEntryFile(key, entry, name)
	entries := p.readInternalMetaForEntry(key, entry)
	return b, M{"userinfo": str(entry["userinfo"])}, entries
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


func (p PublicStore) readInternalMetaForEntry(key string, entry M) []M {
	rev := integer(entry["revision"])
	if rev < 1 {
		return nil
	}
	expected := str(mapping(entry["files"])[internalSubscriptionMetaFile])
	if expected == "" {
		return nil
	}
	path := filepath.Join(p.Root, "data", key, fmt.Sprint(rev), internalSubscriptionMetaFile)
	if !exists(path) {
		return nil
	}
	var out []M
	_ = Attempt(func() {
		info, statErr := os.Stat(path)
		check(statErr)
		ino, size, modNano := inode(info), info.Size(), info.ModTime().UnixNano()
		raw, ok := lookupPubFileCache(path, ino, size, modNano, expected)
		if !ok {
			raw = read(path)
			if hash(raw) != expected {
				return
			}
			storePubFileCache(path, ino, size, modNano, expected, raw)
		}
		var list []any
		decode(raw, &list)
		for _, item := range list {
			if m := mapping(item); len(m) > 0 {
				out = append(out, m)
			}
		}
	})
	return out
}

func (p PublicStore) ReadInternalMeta(t string) []M {
	if !match(`^[A-Za-z0-9_-]{40,100}$`, t) {
		return nil
	}
	key := hash([]byte(t))
	entry := mapping(p.cachedCurrent()[key])
	if len(entry) == 0 {
		return nil
	}
	return p.readInternalMetaForEntry(key, entry)
}
