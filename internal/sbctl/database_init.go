package sbctl

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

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
