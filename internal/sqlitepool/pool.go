// Package sqlitepool manages dual-mode WAL SQLite connection pools with
// inode-aware eviction, passive WAL checkpoint probing, and typed row scanning.
package sqlitepool

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sbctl/internal/kernel"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

const (
	DefaultMaxPooledDatabases = 32
	walTruncateThresholdBytes = 16 << 20
	dbOptimizeInterval        = 6 * time.Hour
)

type TxTiming struct {
	Total    time.Duration
	ConnWait time.Duration
	LockWait time.Duration
	Exec     time.Duration
	Commit   time.Duration
}

type WALStatus struct {
	WALBytes          int64
	CheckpointBusy    int64
	CheckpointLog     int64
	CheckpointFlushed int64
	CheckpointValid   bool
}

// Observer decouples SQLite transaction/WAL telemetry from observability registries.
type Observer interface {
	ObserveDBPhases(path string, write, committed bool, timing TxTiming)
	ObserveWALCheckpoint(path string, busy, logFrames, checkpointed int64)
}

type DB struct {
	conn *sql.Conn
	path string
}

func NewDB(conn *sql.Conn, path string) *DB {
	return &DB{conn: conn, path: path}
}

func (d *DB) Conn() *sql.Conn { return d.conn }
func (d *DB) Path() string    { return d.path }

func (d *DB) Exec(query string, args ...any) int64 {
	r, e := d.conn.ExecContext(context.Background(), query, args...)
	kernel.Check(e)
	n, e := r.RowsAffected()
	kernel.Check(e)
	return n
}

func (d *DB) Rows(query string, args ...any) []kernel.M {
	rows, e := d.conn.QueryContext(context.Background(), query, args...)
	kernel.Check(e)
	defer rows.Close()
	cols, e := rows.Columns()
	kernel.Check(e)
	n := len(cols)
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	out := []kernel.M{}
	for rows.Next() {
		kernel.Check(rows.Scan(ptrs...))
		m := make(kernel.M, n)
		for i, k := range cols {
			m[k] = vals[i]
			vals[i] = nil
		}
		out = append(out, m)
	}
	kernel.Check(rows.Err())
	return out
}

func (d *DB) One(query string, args ...any) kernel.M {
	rows, e := d.conn.QueryContext(context.Background(), query, args...)
	kernel.Check(e)
	defer rows.Close()
	if !rows.Next() {
		kernel.Check(rows.Err())
		return nil
	}
	cols, e := rows.Columns()
	kernel.Check(e)
	n := len(cols)
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	kernel.Check(rows.Scan(ptrs...))
	m := make(kernel.M, n)
	for i, k := range cols {
		m[k] = vals[i]
	}
	return m
}

func (d *DB) Value(query string, args ...any) any {
	var val any
	err := d.conn.QueryRowContext(context.Background(), query, args...).Scan(&val)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	kernel.Check(err)
	return val
}

// ScanRows projects SQLite rows directly into typed domain DTOs at the storage edge.
func ScanRows[T any](d *DB, mapper func(kernel.M) T, query string, args ...any) []T {
	raw := d.Rows(query, args...)
	out := make([]T, len(raw))
	for i, r := range raw {
		out[i] = mapper(r)
	}
	return out
}

func ScanOne[T any](d *DB, mapper func(kernel.M) T, query string, args ...any) (T, bool) {
	r := d.One(query, args...)
	if r == nil {
		var zero T
		return zero, false
	}
	return mapper(r), true
}

func OpenPoolDB(path, mode string, maxConns int, extraPragmas ...string) *sql.DB {
	u := url.URL{Scheme: "file", Path: kernel.FileURIPath(path)}
	cachePragma := "cache_size(-16384)"
	if maxConns > 1 {
		cachePragma = "cache_size(-8192)"
	}
	pragmas := make([]string, 0, 4+len(extraPragmas))
	pragmas = append(pragmas, "foreign_keys(1)", "busy_timeout(10000)", cachePragma, "temp_store(MEMORY)")
	pragmas = append(pragmas, extraPragmas...)
	q := url.Values{"mode": {mode}, "_pragma": pragmas}
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	kernel.Check(e)
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(min(maxConns, 8))
	if maxConns > 1 {
		db.SetConnMaxIdleTime(2 * time.Minute)
	}
	return db
}

func WritePragmas() []string {
	return []string{"synchronous(FULL)", "wal_autocheckpoint(1000)"}
}

func OpenRawDB(path, mode string, maxConns int) *sql.DB {
	if mode == "ro" {
		return OpenPoolDB(path, mode, maxConns, "query_only(1)", "mmap_size(67108864)")
	}
	return OpenPoolDB(path, mode, maxConns, WritePragmas()...)
}

func ConnectMode(path, mode string) (*sql.DB, *sql.Conn) {
	db := OpenRawDB(path, mode, 1)
	conn, e := db.Conn(context.Background())
	if e != nil {
		_ = db.Close()
		kernel.Check(e)
	}
	return db, conn
}

func WALFileSizeBytes(path string) int64 {
	if strings.TrimSpace(path) == "" {
		return 0
	}
	if st, err := os.Stat(path + "-wal"); err == nil && st.Mode().IsRegular() {
		return st.Size()
	}
	return 0
}

type Handle struct {
	path     string
	inode    uint64
	Verified atomic.Bool
	lastUsed time.Time
	active   int
	closed   bool
	writeDB  *sql.DB
	readDB   *sql.DB
}

func (h *Handle) close() {
	if h.writeDB != nil {
		_ = h.writeDB.Close()
	}
	if h.readDB != nil {
		_ = h.readDB.Close()
	}
}

type Pool struct {
	schemaVersion string
	maxPooled     int

	mu           sync.Mutex
	entries      map[string]*Handle
	observer     Observer
	onInvalidate []func(string)

	optMu   sync.Mutex
	optLast map[string]time.Time
}

func NewPool(schemaVersion string, maxPooled int, obs Observer) *Pool {
	if maxPooled <= 0 {
		maxPooled = DefaultMaxPooledDatabases
	}
	return &Pool{
		schemaVersion: schemaVersion,
		maxPooled:     maxPooled,
		entries:       map[string]*Handle{},
		observer:      obs,
		optLast:       map[string]time.Time{},
	}
}

func (p *Pool) SetObserver(obs Observer) {
	p.mu.Lock()
	p.observer = obs
	p.mu.Unlock()
}

func (p *Pool) OnInvalidate(fn func(path string)) {
	p.mu.Lock()
	p.onInvalidate = append(p.onInvalidate, fn)
	p.mu.Unlock()
}

func (p *Pool) getObserver() Observer {
	p.mu.Lock()
	obs := p.observer
	p.mu.Unlock()
	return obs
}

func (p *Pool) Borrow(path string, write bool) (*Handle, *sql.Conn, func()) {
	h, conn, release, err := p.BorrowContext(context.Background(), path, write)
	kernel.Check(err)
	return h, conn, release
}

func (p *Pool) BorrowContext(ctx context.Context, path string, write bool) (*Handle, *sql.Conn, func(), error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, nil, err
	}
	ino := kernel.FileInode(path, info)
	nowTime := time.Now()

	var readMode string
	if !write {
		readMode = "rw"
		if f, openErr := os.OpenFile(path, os.O_RDWR, 0); openErr != nil {
			readMode = "ro"
		} else {
			_ = f.Close()
		}
	}

	var toClose []*Handle
	var invalidateHooks []func(string)
	var evictedKeys []string
	var borrowErr error
	h, db := func() (*Handle, *sql.DB) {
		p.mu.Lock()
		defer p.mu.Unlock()
		h, ok := p.entries[path]
		if ok && h.inode != ino {
			delete(p.entries, path)
			h.closed = true
			if h.active == 0 {
				toClose = append(toClose, h)
			}
			invalidateHooks = append([]func(string){}, p.onInvalidate...)
			evictedKeys = append(evictedKeys, path)
			ok = false
		}
		if !ok {
			for len(p.entries) >= p.maxPooled {
				var oldestIdleKey, oldestKey string
				var oldestIdleTime, oldestTime time.Time
				for k, cand := range p.entries {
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
				evicted := p.entries[evictKey]
				delete(p.entries, evictKey)
				evicted.closed = true
				if evicted.active == 0 {
					toClose = append(toClose, evicted)
				}
				evictedKeys = append(evictedKeys, evictKey)
			}
			h = &Handle{
				path:     path,
				inode:    ino,
				lastUsed: nowTime,
			}
			p.entries[path] = h
		} else {
			h.lastUsed = nowTime
		}
		var chosen *sql.DB
		if write {
			if h.writeDB == nil {
				if openErr := kernel.Attempt(func() {
					h.writeDB = OpenPoolDB(path, "rw", 1, WritePragmas()...)
				}); openErr != nil {
					borrowErr = openErr
					return nil, nil
				}
			}
			chosen = h.writeDB
		} else {
			if h.readDB == nil {
				if openErr := kernel.Attempt(func() {
					h.readDB = OpenPoolDB(path, readMode, 8, "query_only(1)", "mmap_size(67108864)")
				}); openErr != nil {
					borrowErr = openErr
					return nil, nil
				}
			}
			chosen = h.readDB
		}
		h.active++
		return h, chosen
	}()

	if len(evictedKeys) > 0 {
		p.optMu.Lock()
		for _, k := range evictedKeys {
			delete(p.optLast, k)
		}
		p.optMu.Unlock()
	}
	for _, fn := range invalidateHooks {
		fn(path)
	}
	for _, old := range toClose {
		old.close()
	}
	if borrowErr != nil {
		return nil, nil, nil, borrowErr
	}

	var once sync.Once
	release := func() {
		once.Do(func() {
			var closeNow *Handle
			p.mu.Lock()
			h.active--
			if h.closed && h.active == 0 {
				closeNow = h
			}
			p.mu.Unlock()
			if closeNow != nil {
				closeNow.close()
			}
		})
	}

	conn, e := db.Conn(ctx)
	if e != nil {
		release()
		return nil, nil, nil, e
	}
	return h, conn, release, nil
}

func (p *Pool) Invalidate(path string) {
	p.mu.Lock()
	hooks := append([]func(string){}, p.onInvalidate...)
	var closeNow *Handle
	if h, ok := p.entries[path]; ok {
		delete(p.entries, path)
		h.closed = true
		if h.active == 0 {
			closeNow = h
		}
	}
	p.mu.Unlock()
	p.optMu.Lock()
	delete(p.optLast, path)
	p.optMu.Unlock()
	for _, fn := range hooks {
		fn(path)
	}
	if closeNow != nil {
		closeNow.close()
	}
}

func (p *Pool) InvalidatePrefix(dir string) {
	if dir == "" {
		return
	}
	prefix := filepath.Clean(dir) + string(os.PathSeparator)
	p.mu.Lock()
	var keys []string
	for k := range p.entries {
		if strings.HasPrefix(filepath.Clean(k), prefix) {
			keys = append(keys, k)
		}
	}
	p.mu.Unlock()
	for _, k := range keys {
		p.Invalidate(k)
	}
}

func (p *Pool) Close() {
	p.mu.Lock()
	var toClose []*Handle
	for k, h := range p.entries {
		delete(p.entries, k)
		h.closed = true
		if h.active == 0 {
			toClose = append(toClose, h)
		}
	}
	p.mu.Unlock()
	p.optMu.Lock()
	clear(p.optLast)
	p.optMu.Unlock()
	for _, h := range toClose {
		h.close()
	}
}

func (p *Pool) Transaction(path string, write bool, fn func(*DB)) {
	txStart := time.Now()
	committed := false
	var timing TxTiming
	var execStart time.Time
	defer func() {
		if !execStart.IsZero() && timing.Exec == 0 {
			timing.Exec = time.Since(execStart)
		}
		timing.Total = time.Since(txStart)
		if obs := p.getObserver(); obs != nil {
			obs.ObserveDBPhases(path, write, committed, timing)
		}
	}()
	h, conn, release := p.Borrow(path, write)
	timing.ConnWait = time.Since(txStart)
	defer func() {
		_ = conn.Close()
		release()
	}()
	d := &DB{conn: conn, path: path}

	if p.schemaVersion != "" && !h.Verified.Load() {
		if kernel.Str(d.Value("SELECT value FROM meta WHERE key='schema_version'")) != p.schemaVersion {
			p.Invalidate(path)
			kernel.Fail("SCHEMA_MISMATCH", "数据库版本不兼容", 503)
		}
		h.Verified.Store(true)
	}

	beginStart := time.Now()
	if write {
		d.Exec("BEGIN IMMEDIATE")
	} else {
		d.Exec("BEGIN")
	}
	timing.LockWait = time.Since(beginStart)
	defer func() {
		if !committed {
			if _, rbErr := conn.ExecContext(context.Background(), "ROLLBACK"); rbErr != nil && !strings.Contains(strings.ToLower(rbErr.Error()), "no transaction is active") {
				p.Invalidate(path)
			}
		}
	}()
	execStart = time.Now()
	fn(d)
	timing.Exec = time.Since(execStart)
	commitStart := time.Now()
	d.Exec("COMMIT")
	timing.Commit = time.Since(commitStart)
	committed = true
}

func (p *Pool) shouldRunPeriodicOptimize(path string, nowTime time.Time) bool {
	p.optMu.Lock()
	defer p.optMu.Unlock()
	if prev, ok := p.optLast[path]; ok && nowTime.Sub(prev) < dbOptimizeInterval {
		return false
	}
	p.optLast[path] = nowTime
	return true
}

func (p *Pool) IncrementalVacuum(path string, pages int) {
	if pages <= 0 || strings.TrimSpace(path) == "" || !kernel.Exists(path) {
		return
	}
	_ = kernel.Attempt(func() {
		var autoVacuum, freelist int64
		p.Transaction(path, false, func(d *DB) {
			autoVacuum = kernel.Integer(d.Value("PRAGMA auto_vacuum"))
			freelist = kernel.Integer(d.Value("PRAGMA freelist_count"))
		})
		needVacuum := autoVacuum == 2 && freelist > 0
		needCheckpoint := false
		if st, err := os.Stat(path + "-wal"); err == nil && st.Size() >= walTruncateThresholdBytes {
			needCheckpoint = true
		}
		needOptimize := p.shouldRunPeriodicOptimize(path, time.Now())
		if !needVacuum && !needCheckpoint && !needOptimize {
			return
		}
		_, conn, release := p.Borrow(path, true)
		defer func() {
			_ = conn.Close()
			release()
		}()
		if needVacuum {
			_, _ = conn.ExecContext(context.Background(), fmt.Sprintf("PRAGMA incremental_vacuum(%d)", pages))
		}
		if needOptimize {
			_, _ = conn.ExecContext(context.Background(), "PRAGMA optimize")
		}
		if needCheckpoint {
			var busy, logFrames, checkpointed int64
			if err := conn.QueryRowContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)").Scan(&busy, &logFrames, &checkpointed); err == nil && logFrames >= 0 {
				if obs := p.getObserver(); obs != nil {
					obs.ObserveWALCheckpoint(path, busy, logFrames, checkpointed)
				}
			}
		}
	})
}

func (p *Pool) ProbeWALCheckpointPassive(path string) WALStatus {
	out := WALStatus{WALBytes: WALFileSizeBytes(path)}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, conn, release, err := p.BorrowContext(ctx, path, true)
	if err != nil {
		return out
	}
	defer func() {
		_ = conn.Close()
		release()
	}()
	var busy, logFrames, checkpointed int64
	if err := conn.QueryRowContext(ctx, "PRAGMA wal_checkpoint(PASSIVE)").Scan(&busy, &logFrames, &checkpointed); err == nil && logFrames >= 0 {
		out.CheckpointBusy = busy
		out.CheckpointLog = logFrames
		out.CheckpointFlushed = checkpointed
		out.CheckpointValid = true
		out.WALBytes = WALFileSizeBytes(path)
		if obs := p.getObserver(); obs != nil {
			obs.ObserveWALCheckpoint(path, busy, logFrames, checkpointed)
		}
	}
	return out
}
