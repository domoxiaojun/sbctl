package sbctl

import (
	"database/sql"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"time"

	"modernc.org/sqlite"
)

// Both read transactions are pinned while control writes are briefly fenced.
// Copying large files happens after the fence is released, under WAL snapshots.
func controllerBackup(s Settings, parent string, keep int) string {
	if keep < 0 {
		fail("CLI_USAGE", "保留份数须为非负整数")
	}
	parent, err := filepath.Abs(parent)
	check(err)
	v := NewVault(s.KeyFile)
	check(os.MkdirAll(parent, 0700))
	unlock := fileLock(filepath.Join(parent, ".backup.lock"), 5*time.Second)
	defer unlock()
	dir, err := os.MkdirTemp(parent, "sbctl-"+time.Now().UTC().Format("20060102T150405Z")+"-")
	check(err)
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dir)
		}
	}()
	controlDB, controlConn := connectMode(s.ControlDB, "ro")
	defer controlDB.Close()
	defer controlConn.Close()
	trafficDB, trafficConn := connectMode(s.TrafficDB, "ro")
	defer trafficDB.Close()
	defer trafficConn.Close()
	point := ""
	transaction(s.ControlDB, true, func(_ *DB) {
		for _, conn := range []*sql.Conn{controlConn, trafficConn} {
			src := &DB{conn: conn}
			src.Exec("BEGIN")
			if str(src.Value("SELECT value FROM meta WHERE key='schema_version'")) != schemaVersion {
				fail("SCHEMA_MISMATCH", "备份数据库版本不兼容")
			}
		}
		point = now()
	})
	control := &DB{conn: controlConn}
	checkMasterKey(control, v)
	auditSeq := integer(control.Value("SELECT COALESCE(MAX(id),0) FROM audit"))
	sources := []struct {
		name string
		conn *sql.Conn
	}{{"control.db", controlConn}, {"traffic.db", trafficConn}}
	for _, source := range sources {
		dst := filepath.Join(dir, source.name)
		uri := (&url.URL{Scheme: "file", Path: dst}).String()
		check(source.conn.Raw(func(raw any) error {
			op, err := raw.(interface {
				NewBackup(string) (*sqlite.Backup, error)
			}).NewBackup(uri)
			if err != nil {
				return err
			}
			for {
				more, stepErr := op.Step(256)
				if stepErr != nil {
					_ = op.Finish()
					return stepErr
				}
				if !more {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			return op.Finish()
		}))
		(&DB{conn: source.conn}).Exec("ROLLBACK")
		check(os.Chmod(dst, 0600))
	}
	// Check the completed copies after releasing both WAL snapshots. A
	// digest alone can authenticate a copy that restore would reject.
	sums := map[string]string{}
	for _, source := range sources {
		dst := filepath.Join(dir, source.name)
		validateBackupDB(dst, source.name, v)
		sums[source.name] = backupDigest(dst, io.Discard)
	}
	manifest := backupManifest{Kind: "sbctl-controller-backup-v1", CreatedAt: point, AuditSequence: auditSeq, Version: Version, Settings: s, Files: sums}
	// Encrypt and authenticate settings, filenames and digests with the separately held master key.
	atomicWrite(filepath.Join(dir, "manifest.enc"), []byte(v.Encrypt(manifest)), 0600)
	syncBackupDir(parent)
	complete = true
	if keep > 0 {
		pruneControllerBackups(parent, dir, keep, v)
	}
	return dir
}

// Prune only authenticated, finished snapshots in the selected directory. Unrelated
// files, snapshots with extra files, and snapshots sealed by another key are preserved.
func pruneControllerBackups(parent, current string, keep int, vault *Vault) {
	type candidate struct {
		dir, created string
		files        map[string]string
	}
	var older []candidate
	entries, err := os.ReadDir(parent)
	check(err)
	for _, e := range entries {
		dir := filepath.Join(parent, e.Name())
		if dir == current || !e.IsDir() || !match(backupSnapshotName, e.Name()) {
			continue
		}
		files, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		if len(files) != 3 {
			// Prune only stale incomplete temporary backup directories created more than 24h ago.
			if !exists(filepath.Join(dir, "manifest.enc")) {
				onlyPartial := true
				for _, f := range files {
					if f.IsDir() || (f.Name() != "control.db" && f.Name() != "traffic.db") {
						onlyPartial = false
						break
					}
				}
				if onlyPartial {
					if st, statErr := os.Stat(dir); statErr == nil && time.Since(st.ModTime()) > 24*time.Hour {
						_ = os.RemoveAll(dir)
					}
				}
			}
			continue
		}
		if files[0].Name() != "control.db" || files[1].Name() != "manifest.enc" || files[2].Name() != "traffic.db" || !files[0].Type().IsRegular() || !files[1].Type().IsRegular() || !files[2].Type().IsRegular() {
			continue
		}
		var manifest backupManifest
		if err := Attempt(func() { decode(canonical(vault.Decrypt(string(read(filepath.Join(dir, "manifest.enc"))))), &manifest) }); err != nil || manifest.Kind != "sbctl-controller-backup-v1" {
			continue
		}
		if _, incomplete := backupFileStatus(dir, manifest); incomplete {
			continue // Do not count damaged snapshots against retention.
		}
		older = append(older, candidate{dir, manifest.CreatedAt, manifest.Files})
	}
	if len(older) < keep {
		return // No deletion possible, so avoid reading every database.
	}
	sort.Slice(older, func(i, j int) bool { return older[i].created > older[j].created })
	remaining := keep - 1 // The just-created snapshot already occupies one slot.
	for _, old := range older {
		// Health polls only inspect headers. Before deleting any recovery
		// point, verify the actual bytes; preserve damaged copies separately.
		if err := Attempt(func() {
			for name, want := range old.files {
				if backupDigest(filepath.Join(old.dir, name), io.Discard) != want {
					fail("BACKUP_INVALID", "数据库校验值不匹配")
				}
			}
		}); err != nil {
			continue
		}
		if remaining > 0 {
			remaining--
			continue
		}
		for _, name := range []string{"manifest.enc", "traffic.db", "control.db"} {
			check(os.Remove(filepath.Join(old.dir, name)))
		}
		check(os.Remove(old.dir))
	}
	syncBackupDir(parent)
}
