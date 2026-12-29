package sbctl

import (
	"context"
	"database/sql"
	"encoding/binary"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
)

// Only for finalized, standalone SQLite copies. Opening an ordinary WAL
// database read-only can still create -wal/-shm files in the backup directory.
func validateBackupDB(path, name string, v *Vault) {
	u := url.URL{Scheme: "file", Path: path, RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", u.String())
	check(err)
	defer db.Close()
	conn, err := db.Conn(context.Background())
	check(err)
	defer conn.Close()
	d := &DB{conn: conn}
	if !matchesControllerDB(d, name) || str(d.Value("PRAGMA quick_check(1)")) != "ok" || d.Value("SELECT 1 FROM pragma_foreign_key_check LIMIT 1") != nil {
		fail("BACKUP_INVALID", "数据库完整性检查失败")
	}
	if name != "control.db" {
		return
	}
	// SQLite cannot detect damaged ciphertext. Verify the standalone copy
	// before retention can displace an older, usable recovery point. Stream
	// one row at a time, outside the live databases' WAL snapshots.
	rows, err := conn.QueryContext(context.Background(), `SELECT token_ciphertext, token_hash FROM subscriptions
		UNION ALL SELECT secret_ciphertext, NULL FROM credentials WHERE revoked=0`)
	check(err)
	defer rows.Close()
	for rows.Next() {
		var ciphertext string
		var tokenHash sql.NullString
		check(rows.Scan(&ciphertext, &tokenHash))
		plain := v.Decrypt(ciphertext)
		if tokenHash.Valid && hash([]byte(str(plain))) != tokenHash.String {
			fail("BACKUP_INVALID", "订阅凭据校验失败")
		}
	}
	check(rows.Err())
}

// Read only SQLite headers on health polls. The online backup API writes
// standalone databases, so the header page count also detects lost whole pages.
// Restore still verifies both complete digests and SQLite integrity.
func backupFileStatus(dir string, manifest backupManifest) (size int64, incomplete bool) {
	incomplete = len(manifest.Files) != 2
	for _, name := range []string{"control.db", "traffic.db", "manifest.enc"} {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err != nil || !info.Mode().IsRegular() {
			incomplete = true
			continue
		}
		size += info.Size()
		if name != "manifest.enc" && (!hashRE.MatchString(manifest.Files[name]) || !backupSizeMatches(path, info.Size())) {
			incomplete = true
		}
	}
	return size, incomplete
}

func backupSizeMatches(path string, size int64) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var header [100]byte
	if _, err := io.ReadFull(f, header[:]); err != nil || string(header[:16]) != "SQLite format 3\x00" {
		return false
	}
	pageSize := int64(binary.BigEndian.Uint16(header[16:]))
	if pageSize == 1 {
		pageSize = 65536
	}
	pages := int64(binary.BigEndian.Uint32(header[28:]))
	return pageSize >= 512 && pageSize&(pageSize-1) == 0 && pages*pageSize == size &&
		binary.BigEndian.Uint32(header[24:]) == binary.BigEndian.Uint32(header[92:])
}

func listControllerBackups(parent string, vault *Vault) []M {
	out := []M{}
	if parent == "" || !exists(parent) {
		return out
	}
	entries, err := os.ReadDir(parent)
	if err != nil {
		return out
	}
	for _, e := range entries {
		if !e.IsDir() || !match(backupSnapshotName, e.Name()) {
			continue
		}
		dir := filepath.Join(parent, e.Name())
		manifestPath := filepath.Join(dir, "manifest.enc")
		if st, err := os.Lstat(manifestPath); err != nil || !st.Mode().IsRegular() {
			continue
		}
		var manifest backupManifest
		if err := Attempt(func() { decode(canonical(vault.Decrypt(string(read(manifestPath)))), &manifest) }); err != nil || manifest.Kind != "sbctl-controller-backup-v1" {
			continue
		}
		totalSize, incomplete := backupFileStatus(dir, manifest)
		out = append(out, M{
			"name":           e.Name(),
			"path":           dir,
			"created_at":     manifest.CreatedAt,
			"version":        manifest.Version,
			"audit_sequence": manifest.AuditSequence,
			"size_bytes":     totalSize,
			"incomplete":     incomplete,
		})
	}
	sort.Slice(out, func(i, j int) bool { return str(out[i]["created_at"]) > str(out[j]["created_at"]) })
	if len(out) > 30 {
		out = out[:30]
	}
	return out
}
