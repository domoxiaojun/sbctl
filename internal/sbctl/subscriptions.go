package sbctl

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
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
