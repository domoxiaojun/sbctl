package sbctl

import (
	"iter"
	"slices"
	"sync"
	"time"
)

// The cache stores all groups for a closed part of the range. Keeping only earlier top-20 would misrank names shared with the current day.
// Very high cardinality groups stream directly; both the cache and the per-query top list have a fixed bound.
type connectionCacheEntry struct {
	start  time.Time
	dbPath string
	bytes  int
	groups []connectionGroup
}

var historicalConnectionGroups = struct {
	sync.Mutex
	entries map[string]connectionCacheEntry
	order   []string
	bytes   int
}{entries: map[string]connectionCacheEntry{}}

func purgeCachedConnectionGroups(path string, cutoff time.Time) {
	cache := &historicalConnectionGroups
	cache.Lock()
	defer cache.Unlock()
	cache.order = slices.DeleteFunc(cache.order, func(key string) bool {
		entry := cache.entries[key]
		if entry.dbPath != path || !entry.start.Before(cutoff) {
			return false
		}
		cache.bytes -= entry.bytes
		delete(cache.entries, key)
		return true
	})
}
func cachedConnectionGroups(key, dbPath string, start time.Time, source iter.Seq[connectionGroup]) iter.Seq[connectionGroup] {
	return func(yield func(connectionGroup) bool) {
		cache := &historicalConnectionGroups
		cache.Lock()
		entry, found := cache.entries[key]
		cache.Unlock()
		if found {
			for _, g := range entry.groups {
				if !yield(g) {
					return
				}
			}
			return
		}
		saved := []connectionGroup{}
		size := 128
		for g := range source {
			size += len(g.name) + 256
			if size <= 2<<20 {
				saved = append(saved, g)
			} else {
				saved = nil
			}
			if !yield(g) {
				return
			}
		}
		if size > 2<<20 {
			return
		}
		cache.Lock()
		defer cache.Unlock()
		if _, ok := cache.entries[key]; ok {
			return
		}
		for len(cache.order) >= 128 || cache.bytes+size > 16<<20 {
			old := cache.order[0]
			cache.order = cache.order[1:]
			cache.bytes -= cache.entries[old].bytes
			delete(cache.entries, old)
		}
		cache.entries[key] = connectionCacheEntry{start, dbPath, size, saved}
		cache.order = append(cache.order, key)
		cache.bytes += size
	}
}

func lookupCachedConnectionGroups(key string) ([]connectionGroup, bool) {
	cache := &historicalConnectionGroups
	cache.Lock()
	defer cache.Unlock()
	entry, found := cache.entries[key]
	if !found {
		return nil, false
	}
	return entry.groups, true
}

func storeCachedConnectionGroups(key, dbPath string, start time.Time, groups []connectionGroup) {
	size := 128
	for _, g := range groups {
		size += len(g.name) + 256
	}
	if size > 2<<20 {
		return
	}
	cache := &historicalConnectionGroups
	cache.Lock()
	defer cache.Unlock()
	if _, ok := cache.entries[key]; ok {
		return
	}
	for len(cache.order) >= 128 || cache.bytes+size > 16<<20 {
		old := cache.order[0]
		cache.order = cache.order[1:]
		cache.bytes -= cache.entries[old].bytes
		delete(cache.entries, old)
	}
	cache.entries[key] = connectionCacheEntry{start, dbPath, size, groups}
	cache.order = append(cache.order, key)
	cache.bytes += size
}
