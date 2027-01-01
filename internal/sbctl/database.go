package sbctl

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema/control.sql schema/traffic.sql
var schemas embed.FS

var extraSchemas = map[string][]byte{}

const schemaVersion = "3"

type DB struct {
	conn *sql.Conn
	path string
}

func (d *DB) Exec(query string, args ...any) int64 {
	r, e := d.conn.ExecContext(context.Background(), query, args...)
	check(e)
	n, e := r.RowsAffected()
	check(e)
	return n
}
func (d *DB) Rows(query string, args ...any) []M {
	rows, e := d.conn.QueryContext(context.Background(), query, args...)
	check(e)
	defer rows.Close()
	cols, e := rows.Columns()
	check(e)
	n := len(cols)
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	out := []M{}
	for rows.Next() {
		check(rows.Scan(ptrs...))
		m := make(M, n)
		for i, k := range cols {
			m[k] = vals[i]
			vals[i] = nil
		}
		out = append(out, m)
	}
	check(rows.Err())
	return out
}
func (d *DB) One(query string, args ...any) M {
	rows, e := d.conn.QueryContext(context.Background(), query, args...)
	check(e)
	defer rows.Close()
	if !rows.Next() {
		check(rows.Err())
		return nil
	}
	cols, e := rows.Columns()
	check(e)
	n := len(cols)
	vals := make([]any, n)
	ptrs := make([]any, n)
	for i := range vals {
		ptrs[i] = &vals[i]
	}
	check(rows.Scan(ptrs...))
	m := make(M, n)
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
	check(err)
	return val
}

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
	pragmas := make([]string, 0, 4+len(extraPragmas))
	pragmas = append(pragmas, "foreign_keys(1)", "busy_timeout(10000)", cachePragma, "temp_store(MEMORY)")
	pragmas = append(pragmas, extraPragmas...)
	q := url.Values{"mode": {mode}, "_pragma": pragmas}
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	check(e)
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(min(maxConns, 8))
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
		return openPoolDB(path, mode, maxConns, "query_only(1)", "mmap_size(67108864)")
	}
	return openPoolDB(path, mode, maxConns, writePragmas()...)
}

func pooledDB(path string, write bool) (*pooledHandle, *sql.Conn, func()) {
	h, conn, release, err := pooledDBContext(context.Background(), path, write)
	check(err)
	return h, conn, release
}

func pooledDBContext(ctx context.Context, path string, write bool) (*pooledHandle, *sql.Conn, func(), error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, nil, nil, err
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
				h.readDB = openPoolDB(path, readMode, 8, "query_only(1)", "mmap_size(67108864)")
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

	conn, e := db.Conn(ctx)
	if e != nil {
		release()
		return nil, nil, nil, e
	}
	return h, conn, release, nil
}

func invalidatePooledDB(path string) {
	invalidateSessionCacheForDB(path)
	invalidateTrafficTelemetryMem(path)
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

func connectMode(path, mode string) (*sql.DB, *sql.Conn) {
	db := openRawDB(path, mode, 1)
	conn, e := db.Conn(context.Background())
	if e != nil {
		db.Close()
		check(e)
	}
	return db, conn
}

const walTruncateThresholdBytes = 16 << 20
const dbOptimizeInterval = 6 * time.Hour

var dbOptimizeState = struct {
	sync.Mutex
	last map[string]time.Time
}{last: map[string]time.Time{}}

func shouldRunPeriodicOptimize(path string, nowTime time.Time) bool {
	dbOptimizeState.Lock()
	defer dbOptimizeState.Unlock()
	if prev, ok := dbOptimizeState.last[path]; ok && nowTime.Sub(prev) < dbOptimizeInterval {
		return false
	}
	dbOptimizeState.last[path] = nowTime
	return true
}

func incrementalVacuum(path string, pages int) {
	if pages <= 0 || strings.TrimSpace(path) == "" || !exists(path) {
		return
	}
	_ = Attempt(func() {
		var autoVacuum, freelist int64
		transaction(path, false, func(d *DB) {
			autoVacuum = integer(d.Value("PRAGMA auto_vacuum"))
			freelist = integer(d.Value("PRAGMA freelist_count"))
		})
		needVacuum := autoVacuum == 2 && freelist > 0
		needCheckpoint := false
		if st, err := os.Stat(path + "-wal"); err == nil && st.Size() >= walTruncateThresholdBytes {
			needCheckpoint = true
		}
		needOptimize := shouldRunPeriodicOptimize(path, time.Now())
		if !needVacuum && !needCheckpoint && !needOptimize {
			return
		}
		_, conn, release := pooledDB(path, true)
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
				globalMetrics.observeWALCheckpoint(path, busy, logFrames, checkpointed)
			}
		}
	})
}

type dbTxTiming struct {
	Total    time.Duration
	ConnWait time.Duration
	LockWait time.Duration
	Exec     time.Duration
	Commit   time.Duration
}

type dbWALStatus struct {
	WALBytes          int64
	CheckpointBusy    int64
	CheckpointLog     int64
	CheckpointFlushed int64
	CheckpointValid   bool
}

func walFileSizeBytes(path string) int64 {
	if strings.TrimSpace(path) == "" {
		return 0
	}
	if st, err := os.Stat(path + "-wal"); err == nil && st.Mode().IsRegular() {
		return st.Size()
	}
	return 0
}

// probeWALCheckpointPassive samples the WAL byte size and issues a non-blocking
// PRAGMA wal_checkpoint(PASSIVE) with a tight 50ms pool acquisition timeout so
// scraping /metrics never queues behind active writers.
func probeWALCheckpointPassive(path string) dbWALStatus {
	out := dbWALStatus{WALBytes: walFileSizeBytes(path)}
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, conn, release, err := pooledDBContext(ctx, path, true)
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
		out.WALBytes = walFileSizeBytes(path)
		globalMetrics.observeWALCheckpoint(path, busy, logFrames, checkpointed)
	}
	return out
}

func compactDB(path, kind string) M {
	if !exists(path) {
		fail("DATABASE_MISSING", kind+" 数据库缺失，请核对数据卷或恢复备份", 503)
	}
	unlock := fileLock(path+".migration.lock", 10*time.Second)
	defer unlock()
	invalidatePooledDB(path)
	bytesBefore := fileSizeBytes(path)
	db, conn := connectMode(path, "rw")
	defer func() {
		_ = conn.Close()
		_ = db.Close()
		invalidatePooledDB(path)
	}()
	d := &DB{conn: conn, path: path}
	requireControllerDB(d, kind)
	autoBefore := integer(d.Value("PRAGMA auto_vacuum"))
	freeBefore := integer(d.Value("PRAGMA freelist_count"))
	d.Exec("PRAGMA auto_vacuum=INCREMENTAL")
	d.Exec("VACUUM")
	_, _ = conn.ExecContext(context.Background(), "PRAGMA optimize=0x10002")
	_, _ = conn.ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)")
	autoAfter := integer(d.Value("PRAGMA auto_vacuum"))
	freeAfter := integer(d.Value("PRAGMA freelist_count"))
	mode := os.FileMode(0600)
	if kind == "traffic" {
		mode = 0640
	}
	check(os.Chmod(path, mode))
	bytesAfter := fileSizeBytes(path)
	return M{
		"db":                    kind,
		"path":                  path,
		"auto_vacuum_before":    autoBefore,
		"auto_vacuum_after":     autoAfter,
		"freelist_pages_before": freeBefore,
		"freelist_pages_after":  freeAfter,
		"bytes_before":          bytesBefore,
		"bytes_after":           bytesAfter,
	}
}

func transaction(path string, write bool, fn func(*DB)) {
	txStart := time.Now()
	committed := false
	var timing dbTxTiming
	var execStart time.Time
	defer func() {
		if !execStart.IsZero() && timing.Exec == 0 {
			timing.Exec = time.Since(execStart)
		}
		timing.Total = time.Since(txStart)
		globalMetrics.observeDBPhases(path, write, committed, timing)
	}()
	h, conn, release := pooledDB(path, write)
	timing.ConnWait = time.Since(txStart)
	defer func() {
		_ = conn.Close()
		release()
	}()
	d := &DB{conn: conn, path: path}

	if !h.verified.Load() {
		if str(d.Value("SELECT value FROM meta WHERE key='schema_version'")) != schemaVersion {
			invalidatePooledDB(path)
			fail("SCHEMA_MISMATCH", "数据库版本不兼容", 503)
		}
		h.verified.Store(true)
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
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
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

type schemaMigration struct {
	metaKey string
	apply   func(*DB)
}

var schemaMigrations = map[string][]schemaMigration{
	"control": {
		{
			metaKey: "migration:agent-commands-expires-at",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('agent_commands') WHERE name='expires_at'") == nil {
					d.Exec("ALTER TABLE agent_commands ADD COLUMN expires_at REAL NOT NULL DEFAULT 0")
				}
			},
		},
		{
			metaKey: "migration:phase3-phase4-schema",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='expires_at'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN expires_at TEXT")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='quota_limit_bytes'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN quota_limit_bytes TEXT NOT NULL DEFAULT '0'")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='source'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN source TEXT NOT NULL DEFAULT 'inbounds'")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='cycle_timezone'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN cycle_timezone TEXT NOT NULL DEFAULT 'Asia/Singapore'")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='auto_drain_percent'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN auto_drain_percent INTEGER NOT NULL DEFAULT 0")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='auto_drained'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN auto_drained INTEGER NOT NULL DEFAULT 0")
				}
			},
		},
		{
			metaKey: "migration:user-quota-baselines",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS user_quota_baselines (
 user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
 upload_offset TEXT NOT NULL DEFAULT '0',
 download_offset TEXT NOT NULL DEFAULT '0',
 reset_at TEXT NOT NULL
)`)
			},
		},
		{
			metaKey: "migration:admin-totp",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS admin_totp (
 admin_id TEXT PRIMARY KEY REFERENCES admins(id) ON DELETE CASCADE,
 secret_ciphertext TEXT NOT NULL, recovery_hashes_json TEXT NOT NULL DEFAULT '[]',
 enabled INTEGER NOT NULL DEFAULT 0, updated_at TEXT NOT NULL
)`)
			},
		},
		{
			metaKey: "migration:node-subscription-addresses",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('nodes') WHERE name='public_ipv4'") == nil {
					d.Exec("ALTER TABLE nodes ADD COLUMN public_ipv4 TEXT NOT NULL DEFAULT ''")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('nodes') WHERE name='public_ipv6'") == nil {
					d.Exec("ALTER TABLE nodes ADD COLUMN public_ipv6 TEXT NOT NULL DEFAULT ''")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('nodes') WHERE name='subscription_address_mode'") == nil {
					d.Exec("ALTER TABLE nodes ADD COLUMN subscription_address_mode TEXT NOT NULL DEFAULT 'dual_stack'")
				}
			},
		},
		{
			metaKey: "migration:user-quota-reset",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='quota_reset_day'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN quota_reset_day INTEGER NOT NULL DEFAULT 0")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='quota_reset_cycle'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN quota_reset_cycle TEXT NOT NULL DEFAULT ''")
				}
			},
		},
		{
			metaKey: "migration:user-inbound-grants",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS user_inbound_grants (
 user_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 inbound_id TEXT NOT NULL DEFAULT '*',
 PRIMARY KEY(user_id,node_id,inbound_id)
)`)
				d.Exec("CREATE INDEX IF NOT EXISTS user_inbound_grants_node ON user_inbound_grants(node_id,inbound_id)")
			},
		},
		{
			metaKey: "migration:node-config-history",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS node_config_history (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 event_seq INTEGER NOT NULL,
 semantic_hash TEXT NOT NULL,
 source TEXT NOT NULL,
 state TEXT NOT NULL,
 summary TEXT NOT NULL,
 config_json TEXT NOT NULL,
 created_at TEXT NOT NULL
)`)
				d.Exec("CREATE INDEX IF NOT EXISTS node_config_history_node ON node_config_history(node_id,id DESC)")
			},
		},
		{
			metaKey: "migration:node-probe-history",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS node_probe_history (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id TEXT NOT NULL REFERENCES nodes(id) ON DELETE CASCADE,
 status TEXT NOT NULL,
 min_latency_ms INTEGER,
 reachable_count INTEGER NOT NULL DEFAULT 0,
 total_tcp_count INTEGER NOT NULL DEFAULT 0,
 checked_at TEXT NOT NULL
)`)
				d.Exec("CREATE INDEX IF NOT EXISTS node_probe_history_node ON node_probe_history(node_id,id DESC)")
			},
		},
		{
			metaKey: "migration:hot-path-indexes-v18",
			apply: func(d *DB) {
				d.Exec("CREATE INDEX IF NOT EXISTS outbox_node_lease ON outbox(node_id,lease_until) WHERE lease_until>0")
				d.Exec("CREATE INDEX IF NOT EXISTS node_jobs_node_running ON node_jobs(node_id,state,lease_until) WHERE state='running'")
				d.Exec("CREATE INDEX IF NOT EXISTS node_jobs_node_created ON node_jobs(node_id,created_at DESC,id DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS agent_commands_active_exp ON agent_commands(state,expires_at) WHERE state IN ('queued','running')")
				d.Exec("CREATE INDEX IF NOT EXISTS agent_commands_done_upd ON agent_commands(updated_at) WHERE state IN ('done','completed','failed','expired')")
				d.Exec("CREATE INDEX IF NOT EXISTS idempotency_created ON idempotency(created_at)")
				d.Exec("CREATE INDEX IF NOT EXISTS login_failures_time ON login_failures(attempted_at)")
				d.Exec("CREATE INDEX IF NOT EXISTS operations_created ON operations(created_at DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS operations_active ON operations(state) WHERE state NOT IN ('completed','failed','superseded')")
				d.Exec("CREATE INDEX IF NOT EXISTS alerts_state_created ON alerts(state,created_at DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS audit_target_id ON audit(target_id,id DESC)")
			},
		},
		{
			metaKey: "migration:node-billing-cost-renewal-v27",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='monthly_cost'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN monthly_cost REAL NOT NULL DEFAULT 0")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='currency'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN currency TEXT NOT NULL DEFAULT 'USD'")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='billing_cycle'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN billing_cycle TEXT NOT NULL DEFAULT 'monthly'")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='renew_at'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN renew_at TEXT NOT NULL DEFAULT ''")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='auto_renew'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN auto_renew INTEGER NOT NULL DEFAULT 0")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('node_billing') WHERE name='renew_remind_days'") == nil {
					d.Exec("ALTER TABLE node_billing ADD COLUMN renew_remind_days INTEGER NOT NULL DEFAULT 7")
				}
			},
		},
		{
			metaKey: "migration:user-ip-limit-v29",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='max_online_ips'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN max_online_ips INTEGER NOT NULL DEFAULT 0")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('user_management') WHERE name='ip_limit_action'") == nil {
					d.Exec("ALTER TABLE user_management ADD COLUMN ip_limit_action TEXT NOT NULL DEFAULT 'alert'")
				}
			},
		},
		{
			metaKey: "migration:external-outbounds-v30",
			apply: func(d *DB) {
				d.Exec(`CREATE TABLE IF NOT EXISTS external_outbounds (
					id TEXT PRIMARY KEY,
					name TEXT NOT NULL,
					tag TEXT NOT NULL UNIQUE,
					protocol TEXT NOT NULL,
					server TEXT NOT NULL,
					port INTEGER NOT NULL,
					outbound_ciphertext TEXT NOT NULL,
					remark TEXT NOT NULL DEFAULT '',
					last_probe_status TEXT NOT NULL DEFAULT '',
					last_probe_latency_ms INTEGER,
					last_probe_error TEXT NOT NULL DEFAULT '',
					last_probe_at TEXT,
					created_at TEXT NOT NULL,
					updated_at TEXT NOT NULL
				)`)
				d.Exec("CREATE INDEX IF NOT EXISTS external_outbounds_created ON external_outbounds(created_at DESC, id DESC)")
			},
		},
		{
			metaKey: "migration:fix-auto-sub-addr-mode-v32",
			apply: func(d *DB) {
				d.Exec("UPDATE nodes SET subscription_address_mode='dual_stack' WHERE subscription_address_mode='' OR subscription_address_mode='auto'")
			},
		},
	},
	"traffic": {
		{metaKey: "migration:live-minute-rate-samples", apply: func(d *DB) {
			if d.Value("SELECT 1 FROM pragma_table_info('live_minutes') WHERE name='baseline_samples'") == nil {
				d.Exec("ALTER TABLE live_minutes ADD COLUMN baseline_samples INTEGER NOT NULL DEFAULT 0")
			}
		}},
		{
			metaKey: "connection-detail-projection",
			apply: func(d *DB) {
				migrateConnectionSnapshots(d)
			},
		},
		{
			metaKey: "migration:drop-redundant-connection-indexes",
			apply: func(d *DB) {
				d.Exec("DROP INDEX IF EXISTS traffic_connections_domain")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_outbound")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_rule")
			},
		},
		{
			metaKey: "migration:traffic-hot-path-indexes-v18",
			apply: func(d *DB) {
				d.Exec("CREATE INDEX IF NOT EXISTS history_days_dirty ON history_days(node_id,day) WHERE dirty=1")
				d.Exec("CREATE INDEX IF NOT EXISTS history_hours_dirty ON history_hours(node_id,hour) WHERE dirty=1")
				d.Exec("CREATE INDEX IF NOT EXISTS history_hours_hour ON history_hours(hour)")
				d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_started_order ON connections(started_at DESC,connection_id DESC,node_id DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_node_started_order ON connections(node_id,started_at DESC,connection_id DESC)")
			},
		},
		{
			metaKey: "migration:user-traffic-analytics-v28",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('connections') WHERE name='user_id'") == nil {
					d.Exec("ALTER TABLE connections ADD COLUMN user_id TEXT NOT NULL DEFAULT ''")
				}
				d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_user_time ON connections(user_id,started_at DESC) WHERE user_id<>''")
				d.Exec("CREATE TABLE IF NOT EXISTS managed_usage_hours (hour TEXT NOT NULL,node_id TEXT NOT NULL,user_id TEXT NOT NULL,upload TEXT NOT NULL,download TEXT NOT NULL,PRIMARY KEY(hour,node_id,user_id))")
				d.Exec("CREATE INDEX IF NOT EXISTS managed_usage_hours_user ON managed_usage_hours(user_id,hour DESC)")
			},
		},
		{
			metaKey: "migration:traffic-index-and-revision-trigger-v29",
			apply: func(d *DB) {
				d.Exec("CREATE INDEX IF NOT EXISTS managed_usage_days_user ON managed_usage_days(user_id,day DESC)")
				d.Exec("DROP TRIGGER IF EXISTS connection_revision_update")
				d.Exec(`CREATE TRIGGER connection_revision_update AFTER UPDATE ON connections
 WHEN (NEW.node_id,NEW.user_id,NEW.inbound_tag,NEW.inbound_type,NEW.network,NEW.domain,NEW.destination,NEW.destination_ip,NEW.destination_port,NEW.source,NEW.source_ip,NEW.outbound,NEW.outbound_type,NEW.rule,NEW.upload,NEW.download,NEW.started_at,NEW.closed_at)
 IS NOT (OLD.node_id,OLD.user_id,OLD.inbound_tag,OLD.inbound_type,OLD.network,OLD.domain,OLD.destination,OLD.destination_ip,OLD.destination_port,OLD.source,OLD.source_ip,OLD.outbound,OLD.outbound_type,OLD.rule,OLD.upload,OLD.download,OLD.started_at,OLD.closed_at) BEGIN
 INSERT INTO connection_day_revisions VALUES(substr(OLD.started_at,1,10),1) ON CONFLICT(day) DO UPDATE SET revision=revision+1;
 INSERT INTO connection_day_revisions SELECT substr(NEW.started_at,1,10),1 WHERE substr(NEW.started_at,1,10)<>substr(OLD.started_at,1,10) ON CONFLICT(day) DO UPDATE SET revision=revision+1;
END`)
			},
		},
		{
			metaKey: "migration:perf-indexes-v33",
			apply: func(d *DB) {
				d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_active_user ON connections(user_id,observed_at) WHERE closed_at='' AND user_id<>''")
				d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_user_node_time ON connections(user_id,node_id,started_at DESC) WHERE user_id<>''")
				d.Exec("CREATE INDEX IF NOT EXISTS managed_usage_spans_user ON managed_usage_spans(user_id,day_from,day_to)")
			},
		},
		{
			metaKey: "migration:connection-gap-events-v35",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('connection_cursors') WHERE name='last_page_gap'") == nil {
					d.Exec("ALTER TABLE connection_cursors ADD COLUMN last_page_gap INTEGER NOT NULL DEFAULT 0")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('connection_cursors') WHERE name='last_gap_at'") == nil {
					d.Exec("ALTER TABLE connection_cursors ADD COLUMN last_gap_at TEXT NOT NULL DEFAULT ''")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('connection_cursors') WHERE name='last_gap_reason'") == nil {
					d.Exec("ALTER TABLE connection_cursors ADD COLUMN last_gap_reason TEXT NOT NULL DEFAULT ''")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('connection_cursors') WHERE name='gap_count'") == nil {
					d.Exec("ALTER TABLE connection_cursors ADD COLUMN gap_count INTEGER NOT NULL DEFAULT 0")
				}
				d.Exec(`CREATE TABLE IF NOT EXISTS connection_gap_events (
 id INTEGER PRIMARY KEY AUTOINCREMENT,
 node_id TEXT NOT NULL,
 ledger_id TEXT NOT NULL DEFAULT '',
 occurred_at TEXT NOT NULL,
 reason TEXT NOT NULL DEFAULT 'agent_reported',
 missing_estimate INTEGER NOT NULL DEFAULT 0,
 acknowledged INTEGER NOT NULL DEFAULT 0
)`)
				d.Exec("CREATE INDEX IF NOT EXISTS connection_gap_events_node_time ON connection_gap_events(node_id,occurred_at DESC)")
				d.Exec("CREATE INDEX IF NOT EXISTS connection_gap_events_time ON connection_gap_events(occurred_at)")
				// Retire timeless legacy sticky flags while priming last_page_gap=1 so
				// agents that keep reporting a sticky connection_gap=true won't immediately
				// re-fire a spurious new event unless a real sequence jump or rising edge occurs.
				d.Exec("UPDATE connection_cursors SET last_page_gap=1, history_gap=0 WHERE history_gap<>0 AND last_gap_at=''")
			},
		},
		{
			metaKey: "migration:drop-redundant-and-sort-connection-indexes-v35",
			apply: func(d *DB) {
				d.Exec("DROP INDEX IF EXISTS traffic_connections_started")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_node_started")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_upload_sort")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_download_sort")
				d.Exec("DROP INDEX IF EXISTS traffic_connections_bytes_sort")
			},
		},
		{
			metaKey: "migration:history-version-column-v35",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('history_days') WHERE name='version'") == nil {
					d.Exec("ALTER TABLE history_days ADD COLUMN version INTEGER NOT NULL DEFAULT 1")
				}
				if d.Value("SELECT 1 FROM pragma_table_info('history_hours') WHERE name='version'") == nil {
					d.Exec("ALTER TABLE history_hours ADD COLUMN version INTEGER NOT NULL DEFAULT 1")
				}
			},
		},
	},
}

// Run before schema creation, which also creates the route index. Both old
// migration paths used to drop the entire table if route_label was missing.
func migrateLegacySubscriptionRoutes(d *DB) {
	columns := d.Rows("PRAGMA table_info(node_subscription_routes)")
	if len(columns) == 0 {
		return
	}
	for _, col := range columns {
		if col["name"] == "route_label" {
			return
		}
	}
	if d.Value("SELECT 1 FROM node_subscription_routes LIMIT 1") == nil {
		d.Exec("DROP TABLE node_subscription_routes") // Recreated by control.sql.
		return
	}
	// Only the known five-column layout can be upgraded without guessing
	// how to interpret a populated legacy route or its inbound binding.
	wantPK := map[string]int64{"node_id": 1, "inbound_id": 2, "server_override": 0, "port_override": 0, "updated_at": 0}
	for _, col := range columns {
		name := str(col["name"])
		wantType := "TEXT"
		if name == "port_override" {
			wantType = "INTEGER"
		}
		pk, ok := wantPK[name]
		if !ok || len(columns) != len(wantPK) || integer(col["pk"]) != pk ||
			integer(col["notnull"]) != 1 || !strings.EqualFold(str(col["type"]), wantType) {
			fail("SCHEMA_MISMATCH", "无法无损迁移旧订阅路由，请先备份并核对节点和入口绑定", 503)
		}
	}
	d.Exec("ALTER TABLE node_subscription_routes ADD COLUMN route_label TEXT NOT NULL DEFAULT ''")
}

// Schema versions are shared, so a swapped mount or two paths pointing at
// the same file must also be distinguished by the original core tables.
func matchesControllerDB(d *DB, name string) bool {
	tables := d.Rows("SELECT name FROM sqlite_master WHERE type='table' AND name IN ('nodes','snapshots')")
	return len(tables) == 1 && ((name == "control.db" && tables[0]["name"] == "nodes") ||
		(name == "traffic.db" && tables[0]["name"] == "snapshots"))
}

func requireControllerDB(d *DB, kind string) {
	if !matchesControllerDB(d, kind+".db") {
		fail("DATABASE_INVALID", kind+" 数据库为空或挂载错误，请核对数据卷或恢复备份", 503)
	}
	if version := str(d.Value("SELECT value FROM meta WHERE key='schema_version'")); version != schemaVersion && version != "2" {
		fail("SCHEMA_MISMATCH", "数据库版本不兼容", 503)
	}
}

// Check the second mount before allowing migrations on the first.
func preflightControllerDB(path, kind string) {
	if !exists(path) {
		fail("DATABASE_MISSING", kind+" 数据库缺失，请核对数据卷或恢复备份", 503)
	}
	db, conn := connectMode(path, "ro")
	defer db.Close()
	defer conn.Close()
	requireControllerDB(&DB{conn: conn}, kind)
}

func initialize(path, kind string) {
	initializeDB(path, kind, true, nil)
}

func initializeDB(path, kind string, create bool, controlVault *Vault) {
	modeStr := "rw"
	if create {
		check(os.MkdirAll(filepath.Dir(path), 0755))
		modeStr = "rwc"
	} else if !exists(path) {
		fail("DATABASE_MISSING", kind+" 数据库缺失，请核对数据卷或恢复备份", 503)
	}
	unlock := fileLock(path+".migration.lock", 5*time.Second)
	defer unlock()
	invalidatePooledDB(path)
	db, conn := connectMode(path, modeStr)
	defer db.Close()
	defer conn.Close()
	d := &DB{conn: conn, path: path}
	if !create {
		requireControllerDB(d, kind)
	}
	empty := integer(d.Value("SELECT count(*) FROM sqlite_master")) == 0
	if empty {
		d.Exec("PRAGMA auto_vacuum=INCREMENTAL")
	}
	journal := str(d.Value("PRAGMA journal_mode=WAL"))
	if journal != "wal" && journal != "memory" {
		fail("JOURNAL_MODE", "无法设置 WAL 日志模式", 503)
	}
	d.Exec("PRAGMA wal_autocheckpoint=1000")
	d.Exec("CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY,value TEXT NOT NULL)")
	existing := d.Value("SELECT value FROM meta WHERE key='schema_version'")
	if controlVault != nil && !empty {
		checkMasterKey(d, controlVault)
	}
	if existing != nil && str(existing) != schemaVersion && str(existing) != "2" {
		fail("SCHEMA_MISMATCH", "旧数据版本不兼容，请使用新的数据目录", 503)
	}
	schema, ok := extraSchemas[kind]
	if !ok {
		var e error
		schema, e = schemas.ReadFile("schema/" + kind + ".sql")
		check(e)
	}
	d.Exec("BEGIN IMMEDIATE")
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	// Pin the key with the first schema commit, not only after rotation.
	// Never infer a binding from an unverified key on an older deployment.
	if empty && kind == "control" && controlVault != nil {
		putMeta(d, masterKeyFingerprint, hash(controlVault.key))
	}
	if kind == "control" {
		migrateLegacySubscriptionRoutes(d)
		d.Exec("INSERT OR IGNORE INTO meta VALUES('migration:phase3-phase4-routes-v2','1')")
	}
	if kind == "control" && str(existing) == "2" {
		d.Exec("ALTER TABLE credentials RENAME TO credentials_v2")
	}
	if kind == "traffic" && d.Value("SELECT 1 FROM sqlite_master WHERE type='table' AND name='connections'") != nil && d.Value("SELECT 1 FROM pragma_table_info('connections') WHERE name='destination_ip'") == nil {
		migrateConnectionTargets(d)
	}
	if kind == "traffic" && d.Value("SELECT 1 FROM sqlite_master WHERE type='table' AND name='connections'") != nil && d.Value("SELECT 1 FROM pragma_table_info('connections') WHERE name='source_ip'") == nil {
		migrateConnectionSources(d)
	}
	if kind == "traffic" && d.Value("SELECT 1 FROM sqlite_master WHERE type='table' AND name='connections'") != nil && d.Value("SELECT 1 FROM pragma_table_info('connections') WHERE name='user_id'") == nil {
		d.Exec("ALTER TABLE connections ADD COLUMN user_id TEXT NOT NULL DEFAULT ''")
	}

	d.Exec(string(schema))
	for _, m := range schemaMigrations[kind] {
		if d.Value("SELECT value FROM meta WHERE key=?", m.metaKey) == nil {
			m.apply(d)
			putMeta(d, m.metaKey, "1")
		}
	}
	if kind == "control" && str(existing) == "2" {
		migrateCredentials(d)
	}
	d.Exec("INSERT OR IGNORE INTO meta VALUES ('schema_version',?)", schemaVersion)
	if existing != nil && str(existing) == "2" {
		d.Exec("UPDATE meta SET value=? WHERE key='schema_version'", schemaVersion)
	}
	d.Exec("COMMIT")
	_, _ = conn.ExecContext(context.Background(), "PRAGMA optimize=0x10002")
	_, _ = conn.ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)")
	mode := os.FileMode(0600)
	if kind == "traffic" {
		mode = 0640
	}
	check(os.Chmod(path, mode))
}

func migrateCredentials(d *DB) {
	for _, node := range d.Rows("SELECT id,endpoints_json FROM nodes") {
		endpoints := decodeEndpoints(node["endpoints_json"])
		byProtocol := map[string]string{}
		for _, endpoint := range endpoints {
			if byProtocol[endpoint.Protocol] != "" {
				fail("SCHEMA_MISMATCH", "旧版凭据无法唯一匹配入口", 503)
			}
			byProtocol[endpoint.Protocol] = endpoint.InboundID
		}
		d.Exec("UPDATE nodes SET endpoints_json=? WHERE id=?", string(canonical(endpoints)), node["id"])
		for _, row := range d.Rows("SELECT DISTINCT protocol FROM credentials_v2 WHERE node_id=?", node["id"]) {
			inboundID := byProtocol[str(row["protocol"])]
			if inboundID == "" {
				fail("SCHEMA_MISMATCH", "旧版凭据缺少入口绑定", 503)
			}
			d.Exec("INSERT INTO credentials SELECT id,user_id,node_id,?,protocol,generation,secret_ciphertext,fingerprint,revoked,verified_revision FROM credentials_v2 WHERE node_id=? AND protocol=?", inboundID, node["id"], row["protocol"])
		}
	}
	d.Exec("DROP TABLE credentials_v2")
}
func putMeta(d *DB, k, v string) {
	d.Exec("INSERT INTO meta VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", k, v)
}
func meta(d *DB) M {
	m := M{}
	for _, r := range d.Rows("SELECT key,value FROM meta") {
		m[str(r["key"])] = r["value"]
	}
	return m
}
