package sbctl

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"sync"
	"sync/atomic"
	"time"
)

type pooledHandle struct {
	path     string
	inode    uint64
	verified atomic.Bool
	lastUsed time.Time
	active   int
	closed   bool
	writeDB  *sql.DB
	readDB   *sql.DB
}

func (h *pooledHandle) close() {
	if h.writeDB != nil {
		_ = h.writeDB.Close()
	}
	if h.readDB != nil {
		_ = h.readDB.Close()
	}
}

const maxPooledDatabases = 32

var dbPool = struct {
	sync.Mutex
	entries map[string]*pooledHandle
}{entries: map[string]*pooledHandle{}}

func openPoolDB(path, mode string, maxConns int, extraPragmas ...string) *sql.DB {
	u := url.URL{Scheme: "file", Path: path}
	cachePragma := "cache_size(-16384)"
	if maxConns > 1 {
		cachePragma = "cache_size(-8192)"
	}
	pragmas := make([]string, 0, 5+len(extraPragmas))
	pragmas = append(pragmas, "foreign_keys(1)", "busy_timeout(10000)", cachePragma, "temp_store(MEMORY)", "mmap_size(134217728)")
	pragmas = append(pragmas, extraPragmas...)
	q := url.Values{"mode": {mode}, "_pragma": pragmas}
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	check(e)
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(min(maxConns, 4))
	if maxConns > 1 {
		db.SetConnMaxIdleTime(2 * time.Minute)
	}
	return db
}

func writePragmas() []string {
	// An agent may discard its local batch as soon as a cursor is acknowledged.
	// WAL/NORMAL can lose that commit (or a revocation) on host power loss.
	return []string{"synchronous(FULL)", "wal_autocheckpoint(1000)"}
}

func openRawDB(path, mode string, maxConns int) *sql.DB {
	if mode == "ro" {
		return openPoolDB(path, mode, maxConns, "query_only(1)")
	}
	return openPoolDB(path, mode, maxConns, writePragmas()...)
}

func pooledDB(path string, write bool) (*pooledHandle, *sql.Conn, func()) {
	info, err := os.Stat(path)
	if err != nil {
		check(err)
	}
	ino := inode(info)
	nowTime := time.Now()

	var toClose []*pooledHandle
	h, db := func() (*pooledHandle, *sql.DB) {
		dbPool.Lock()
		defer dbPool.Unlock()
		h, ok := dbPool.entries[path]
		if ok && h.inode != ino {
			delete(dbPool.entries, path)
			h.closed = true
			if h.active == 0 {
				toClose = append(toClose, h)
			}
			ok = false
		}
		if !ok {
			for len(dbPool.entries) >= maxPooledDatabases {
				var oldestIdleKey, oldestKey string
				var oldestIdleTime, oldestTime time.Time
				for k, cand := range dbPool.entries {
					if cand.active == 0 && (oldestIdleKey == "" || cand.lastUsed.Before(oldestIdleTime)) {
						oldestIdleKey, oldestIdleTime = k, cand.lastUsed
					}
					if oldestKey == "" || cand.lastUsed.Before(oldestTime) {
						oldestKey, oldestTime = k, cand.lastUsed
					}
				}
				evictKey := oldestIdleKey
				if evictKey == "" {
					evictKey = oldestKey
				}
				if evictKey == "" {
					break
				}
				evicted := dbPool.entries[evictKey]
				delete(dbPool.entries, evictKey)
				evicted.closed = true
				if evicted.active == 0 {
					toClose = append(toClose, evicted)
				}
			}
			h = &pooledHandle{
				path:     path,
				inode:    ino,
				lastUsed: nowTime,
			}
			dbPool.entries[path] = h
		} else {
			h.lastUsed = nowTime
		}
		var chosen *sql.DB
		if write {
			if h.writeDB == nil {
				h.writeDB = openPoolDB(path, "rw", 1, writePragmas()...)
			}
			chosen = h.writeDB
		} else {
			if h.readDB == nil {
				readMode := "rw"
				if f, err := os.OpenFile(path, os.O_RDWR, 0); err != nil {
					readMode = "ro"
				} else {
					_ = f.Close()
				}
				h.readDB = openPoolDB(path, readMode, 8, "query_only(1)")
			}
			chosen = h.readDB
		}
		h.active++
		return h, chosen
	}()

	for _, old := range toClose {
		old.close()
	}

	var once sync.Once
	release := func() {
		once.Do(func() {
			var closeNow *pooledHandle
			dbPool.Lock()
			h.active--
			if h.closed && h.active == 0 {
				closeNow = h
			}
			dbPool.Unlock()
			if closeNow != nil {
				closeNow.close()
			}
		})
	}

	conn, e := db.Conn(context.Background())
	if e != nil {
		release()
		check(e)
	}
	return h, conn, release
}

func invalidatePooledDB(path string) {
	invalidateSessionCache(path)
	var closeNow *pooledHandle
	dbPool.Lock()
	if h, ok := dbPool.entries[path]; ok {
		delete(dbPool.entries, path)
		h.closed = true
		if h.active == 0 {
			closeNow = h
		}
	}
	dbPool.Unlock()
	if closeNow != nil {
		closeNow.close()
	}
}
