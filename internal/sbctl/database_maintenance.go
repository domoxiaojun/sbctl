package sbctl

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"strings"
	"time"
)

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
		if !needVacuum && !needCheckpoint {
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
		if needCheckpoint {
			_, _ = conn.ExecContext(context.Background(), "PRAGMA wal_checkpoint(TRUNCATE)")
		}
	})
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
