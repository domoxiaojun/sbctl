package sbctl

import (
	"context"
	"database/sql"
	"embed"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

//go:embed schema/*.sql
var schemas embed.FS

const schemaVersion = "3"

type DB struct{ conn *sql.Conn }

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
	out := []M{}
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		check(rows.Scan(ptrs...))
		m := M{}
		for i, k := range cols {
			m[k] = vals[i]
		}
		out = append(out, m)
	}
	check(rows.Err())
	return out
}
func (d *DB) One(query string, args ...any) M {
	r := d.Rows(query, args...)
	if len(r) == 0 {
		return nil
	}
	return r[0]
}
func (d *DB) Value(query string, args ...any) any {
	row := d.One(query, args...)
	for _, v := range row {
		return v
	}
	return nil
}

type pooledHandle struct {
	path     string
	inode    uint64
	verified bool
	lastUsed time.Time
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

const maxPooledDatabases = 16

var dbPool = struct {
	sync.Mutex
	entries map[string]*pooledHandle
}{entries: map[string]*pooledHandle{}}

func openPoolDB(path, mode string, maxConns int, extraPragmas ...string) *sql.DB {
	u := url.URL{Scheme: "file", Path: path}
	pragmas := make([]string, 0, 2+len(extraPragmas))
	pragmas = append(pragmas, "foreign_keys(1)", "busy_timeout(5000)")
	pragmas = append(pragmas, extraPragmas...)
	q := url.Values{"mode": {mode}, "_pragma": pragmas}
	u.RawQuery = q.Encode()
	db, e := sql.Open("sqlite", u.String())
	check(e)
	db.SetMaxOpenConns(maxConns)
	db.SetMaxIdleConns(maxConns)
	return db
}

func writePragmas(path string) []string {
	if filepath.Base(path) == "traffic.db" {
		return []string{"synchronous(NORMAL)", "wal_autocheckpoint(1000)"}
	}
	return []string{"synchronous(FULL)", "wal_autocheckpoint(1)"}
}

func openRawDB(path, mode string, maxConns int) *sql.DB {
	if mode == "ro" {
		return openPoolDB(path, mode, maxConns, "query_only(1)")
	}
	return openPoolDB(path, mode, maxConns, writePragmas(path)...)
}

func pooledDB(path string, write bool) (*pooledHandle, *sql.Conn) {
	info, err := os.Stat(path)
	if err != nil {
		check(err)
	}
	ino := inode(info)
	nowTime := time.Now()

	dbPool.Lock()
	h, ok := dbPool.entries[path]
	if ok && h.inode != ino {
		h.close()
		delete(dbPool.entries, path)
		ok = false
	}
	if !ok {
		for len(dbPool.entries) >= maxPooledDatabases {
			var oldestKey string
			var oldestTime time.Time
			for k, cand := range dbPool.entries {
				if oldestKey == "" || cand.lastUsed.Before(oldestTime) {
					oldestKey, oldestTime = k, cand.lastUsed
				}
			}
			if oldestKey == "" {
				break
			}
			evicted := dbPool.entries[oldestKey]
			delete(dbPool.entries, oldestKey)
			evicted.close()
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
	var db *sql.DB
	if write {
		if h.writeDB == nil {
			h.writeDB = openPoolDB(path, "rw", 1, writePragmas(path)...)
		}
		db = h.writeDB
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
		db = h.readDB
	}
	dbPool.Unlock()

	conn, e := db.Conn(context.Background())
	check(e)
	return h, conn
}

func invalidatePooledDB(path string) {
	dbPool.Lock()
	if h, ok := dbPool.entries[path]; ok {
		delete(dbPool.entries, path)
		h.close()
	}
	dbPool.Unlock()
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

func transaction(path string, write bool, fn func(*DB)) {
	h, conn := pooledDB(path, write)
	defer conn.Close()
	d := &DB{conn}

	dbPool.Lock()
	verified := h.verified
	dbPool.Unlock()
	if !verified {
		if str(d.Value("SELECT value FROM meta WHERE key='schema_version'")) != schemaVersion {
			conn.Close()
			invalidatePooledDB(path)
			fail("SCHEMA_MISMATCH", "数据库版本不兼容", 503)
		}
		dbPool.Lock()
		h.verified = true
		dbPool.Unlock()
	}

	if write {
		d.Exec("BEGIN IMMEDIATE")
	} else {
		d.Exec("BEGIN")
	}
	committed := false
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	fn(d)
	d.Exec("COMMIT")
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
				if d.Value("SELECT 1 FROM sqlite_master WHERE type='table' AND name='node_subscription_routes'") != nil &&
					d.Value("SELECT 1 FROM pragma_table_info('node_subscription_routes') WHERE name='route_label'") == nil {
					d.Exec("DROP TABLE node_subscription_routes")
				}
				d.Exec(`CREATE TABLE IF NOT EXISTS node_subscription_routes (
 node_id TEXT NOT NULL REFERENCES nodes(id),
 inbound_id TEXT NOT NULL DEFAULT '*',
 route_label TEXT NOT NULL DEFAULT '',
 server_override TEXT NOT NULL DEFAULT '',
 port_override INTEGER NOT NULL DEFAULT 0,
 updated_at TEXT NOT NULL,
 PRIMARY KEY(node_id,inbound_id)
)`)
				d.Exec("CREATE INDEX IF NOT EXISTS node_subscription_routes_node ON node_subscription_routes(node_id)")
			},
		},
		{
			metaKey: "migration:phase3-phase4-routes-v2",
			apply: func(d *DB) {
				if d.Value("SELECT 1 FROM pragma_table_info('node_subscription_routes') WHERE name='route_label'") == nil {
					d.Exec("DROP TABLE IF EXISTS node_subscription_routes")
					d.Exec(`CREATE TABLE IF NOT EXISTS node_subscription_routes (
 node_id TEXT NOT NULL REFERENCES nodes(id),
 inbound_id TEXT NOT NULL DEFAULT '*',
 route_label TEXT NOT NULL DEFAULT '',
 server_override TEXT NOT NULL DEFAULT '',
 port_override INTEGER NOT NULL DEFAULT 0,
 updated_at TEXT NOT NULL,
 PRIMARY KEY(node_id,inbound_id)
)`)
					d.Exec("CREATE INDEX IF NOT EXISTS node_subscription_routes_node ON node_subscription_routes(node_id)")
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
	},
}

func initialize(path, kind string) {
	check(os.MkdirAll(filepath.Dir(path), 0755))
	unlock := fileLock(path+".migration.lock", 5*time.Second)
	defer unlock()
	invalidatePooledDB(path)
	db, conn := connectMode(path, "rwc")
	defer db.Close()
	defer conn.Close()
	d := &DB{conn}
	modeStr := str(d.Value("PRAGMA journal_mode=WAL"))
	if modeStr != "wal" && modeStr != "memory" {
		fail("JOURNAL_MODE", "无法设置 WAL 日志模式", 503)
	}
	if filepath.Base(path) == "traffic.db" {
		d.Exec("PRAGMA wal_autocheckpoint=1000")
	} else {
		d.Exec("PRAGMA wal_autocheckpoint=1")
	}
	d.Exec("CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY,value TEXT NOT NULL)")
	existing := d.Value("SELECT value FROM meta WHERE key='schema_version'")
	if existing != nil && str(existing) != schemaVersion && str(existing) != "2" {
		fail("SCHEMA_MISMATCH", "旧数据版本不兼容，请使用新的数据目录", 503)
	}
	schema, e := schemas.ReadFile("schema/" + kind + ".sql")
	check(e)
	d.Exec("BEGIN IMMEDIATE")
	defer conn.ExecContext(context.Background(), "ROLLBACK")
	if kind == "control" && str(existing) == "2" {
		d.Exec("ALTER TABLE credentials RENAME TO credentials_v2")
	}
	if kind == "traffic" && d.Value("SELECT 1 FROM sqlite_master WHERE type='table' AND name='connections'") != nil && d.Value("SELECT 1 FROM pragma_table_info('connections') WHERE name='destination_ip'") == nil {
		migrateConnectionTargets(d)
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
	if kind == "ledger" && str(existing) == "2" {
		d.Exec("ALTER TABLE series_totals ADD COLUMN tag TEXT NOT NULL DEFAULT ''")
		d.Exec("ALTER TABLE series_totals ADD COLUMN history_tag TEXT NOT NULL DEFAULT ''")
		for _, row := range d.Rows("SELECT key,protocol FROM series_totals WHERE scope='inbound'") {
			tag := str(row["key"])
			id := legacyInboundID(Endpoint{Protocol: str(row["protocol"]), Tag: tag})
			d.Exec("UPDATE series_cursors SET key=? WHERE scope='inbound' AND key=?", id, tag)
			d.Exec("UPDATE series_totals SET key=?,tag=?,history_tag=? WHERE scope='inbound' AND key=?", id, tag, tag, tag)
		}
	}
	d.Exec("INSERT OR IGNORE INTO meta VALUES ('schema_version',?)", schemaVersion)
	if existing != nil && str(existing) == "2" {
		d.Exec("UPDATE meta SET value=? WHERE key='schema_version'", schemaVersion)
	}
	d.Exec("COMMIT")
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
