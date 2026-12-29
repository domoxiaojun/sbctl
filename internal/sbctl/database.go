package sbctl

import (
	"context"
	"database/sql"
	"embed"
	"errors"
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

func transaction(path string, write bool, fn func(*DB)) {
	txStart := time.Now()
	committed := false
	defer func() {
		globalMetrics.observeDB(path, write, committed, time.Since(txStart))
	}()
	h, conn, release := pooledDB(path, write)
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

	if write {
		d.Exec("BEGIN IMMEDIATE")
	} else {
		d.Exec("BEGIN")
	}
	defer func() {
		if !committed {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	fn(d)
	d.Exec("COMMIT")
	committed = true
}
