package sbctl

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sbctl/internal/kernel"
	"sort"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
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
			src := newConnDB(conn)
			src.Exec("BEGIN")
			if str(src.Value("SELECT value FROM meta WHERE key='schema_version'")) != schemaVersion {
				fail("SCHEMA_MISMATCH", "备份数据库版本不兼容")
			}
		}
		point = now()
	})
	control := newConnDB(controlConn)
	checkMasterKey(control, v)
	auditSeq := integer(control.Value("SELECT COALESCE(MAX(id),0) FROM audit"))
	sources := []struct {
		name string
		conn *sql.Conn
	}{{"control.db", controlConn}, {"traffic.db", trafficConn}}
	for _, source := range sources {
		dst := filepath.Join(dir, source.name)
		uri := (&url.URL{Scheme: "file", Path: kernel.FileURIPath(dst)}).String()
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
		newConnDB(source.conn).Exec("ROLLBACK")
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

// Only for finalized, standalone SQLite copies. Opening an ordinary WAL
// database read-only can still create -wal/-shm files in the backup directory.
func validateBackupDB(path, name string, v *Vault) {
	u := url.URL{Scheme: "file", Path: kernel.FileURIPath(path), RawQuery: "mode=ro&immutable=1"}
	db, err := sql.Open("sqlite", u.String())
	check(err)
	defer db.Close()
	conn, err := db.Conn(context.Background())
	check(err)
	defer conn.Close()
	d := newConnDB(conn)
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

type backupManifest struct {
	AuditSequence int64             `json:"audit_sequence"`
	Kind          string            `json:"kind"`
	CreatedAt     string            `json:"created_at"`
	Version       string            `json:"version"`
	Settings      Settings          `json:"settings"`
	Files         map[string]string `json:"sha256"`
}

const (
	backupSnapshotName       = `^sbctl-[0-9]{8}T[0-9]{6}Z-[0-9]+$`
	backupVerificationFile   = ".verified-recovery-v1.enc"
	backupVerificationMethod = "sbctl-isolated-restore-doctor-v1"
)

// Historical evidence, not a fresh digest scan or a disaster recovery RTO.
type backupVerificationReceipt struct {
	BackupAt       string `json:"backup_at"`
	VerifiedAt     string `json:"verified_at"`
	DurationMillis int64  `json:"duration_millis"`
}

type backupVerificationProof struct {
	backupVerificationReceipt
	Method       string `json:"method"`
	ManifestHash string `json:"manifest_hash"`
	Verifier     string `json:"verifier_version"`
}

type recordedBackupVerification struct {
	Snapshot string                  `json:"snapshot"`
	Proof    backupVerificationProof `json:"proof"`
}

func readBackupManifest(dir string, vault *Vault) (backupManifest, string) {
	path := filepath.Join(dir, "manifest.enc")
	info, err := os.Lstat(path)
	check(err)
	if !info.Mode().IsRegular() {
		fail("BACKUP_INVALID", "备份清单必须为普通文件")
	}
	encrypted := read(path)
	var manifest backupManifest
	decode(canonical(vault.Decrypt(string(encrypted))), &manifest)
	if manifest.Kind != "sbctl-controller-backup-v1" || len(manifest.Files) != 2 {
		fail("BACKUP_INVALID", "主控备份清单无效")
	}
	return manifest, hash(encrypted)
}

// Produces evidence only after restoring the exact signed snapshot into the
// new private destination and checking both of its database mounts.
func verifyControllerBackup(src, dest, keyPath string) string {
	started := time.Now()
	keyPath, err := filepath.Abs(keyPath)
	check(err)
	vault := NewVault(keyPath)
	manifest, manifestHash := readBackupManifest(src, vault)
	s := restoreControllerFromManifest(src, dest, keyPath, vault, manifest)
	c := NewControl(s)
	defer invalidatePooledDB(s.ControlDB)
	defer invalidatePooledDB(s.TrafficDB)
	_ = c.Doctor()
	if ready, _ := c.Readiness(); !ready {
		fail("BACKUP_INVALID", "隔离恢复后的主控双库未就绪", 503)
	}
	return vault.Encrypt(backupVerificationProof{
		backupVerificationReceipt: backupVerificationReceipt{BackupAt: manifest.CreatedAt, VerifiedAt: now(), DurationMillis: time.Since(started).Milliseconds()},
		Method:                    backupVerificationMethod, ManifestHash: manifestHash, Verifier: Version,
	})
}

func validateBackupVerification(parent string, vault *Vault, recorded recordedBackupVerification) (string, backupManifest) {
	proof := recorded.Proof
	backupAt, err := time.Parse(time.RFC3339Nano, proof.BackupAt)
	verifiedAt, endErr := time.Parse(time.RFC3339Nano, proof.VerifiedAt)
	if err != nil || endErr != nil || verifiedAt.Before(backupAt) || proof.DurationMillis < 0 ||
		proof.Method != backupVerificationMethod || proof.Verifier == "" || !hashRE.MatchString(proof.ManifestHash) ||
		!match(backupSnapshotName, recorded.Snapshot) {
		fail("BACKUP_INVALID", "恢复验证凭据无效")
	}
	dir := filepath.Join(parent, recorded.Snapshot)
	info, err := os.Lstat(dir)
	check(err)
	if !info.IsDir() {
		fail("BACKUP_INVALID", "恢复验证对应的备份目录无效")
	}
	manifest, manifestHash := readBackupManifest(dir, vault)
	_, incomplete := backupFileStatus(dir, manifest)
	if incomplete || proof.ManifestHash != manifestHash || proof.BackupAt != manifest.CreatedAt {
		fail("BACKUP_INVALID", "恢复验证与本地备份不匹配")
	}
	return dir, manifest
}

func recordBackupVerification(parent, snapshot, sealed string, keep int, vault *Vault) bool {
	if keep < 0 {
		fail("CLI_USAGE", "保留份数须为非负整数")
	}
	var proof backupVerificationProof
	decode(canonical(vault.Decrypt(sealed)), &proof)
	// Serialize against backup publication/pruning and other recorders. No
	// verification metadata is written inside the immutable snapshot.
	if !exists(parent) {
		fail("BACKUP_INVALID", "本地备份目录不存在")
	}
	unlock := fileLock(filepath.Join(parent, ".backup.lock"), 5*time.Second)
	defer unlock()
	recorded := recordedBackupVerification{Snapshot: snapshot, Proof: proof}
	dir, manifest := validateBackupVerification(parent, vault, recorded)
	for _, name := range []string{"control.db", "traffic.db"} {
		if backupDigest(filepath.Join(dir, name), io.Discard) != manifest.Files[name] {
			fail("BACKUP_INVALID", "备份副本已变化，未记录恢复验证")
		}
	}
	if previous, err := lastVerifiedRecoveryPoint(parent, vault); err == nil {
		prevB, errPB := time.Parse(time.RFC3339Nano, previous.BackupAt)
		curB, errCB := time.Parse(time.RFC3339Nano, proof.BackupAt)
		prevV, errPV := time.Parse(time.RFC3339Nano, previous.VerifiedAt)
		curV, errCV := time.Parse(time.RFC3339Nano, proof.VerifiedAt)
		if errPB == nil && errCB == nil && errPV == nil && errCV == nil {
			if prevB.After(curB) || (prevB.Equal(curB) && !curV.After(prevV)) {
				return false
			}
		} else if previous.BackupAt > proof.BackupAt || previous.BackupAt == proof.BackupAt && previous.VerifiedAt >= proof.VerifiedAt {
			return false
		}
	}
	atomicWrite(filepath.Join(parent, backupVerificationFile), []byte(vault.Encrypt(recorded)), 0600)
	if keep > 0 {
		pruneControllerBackups(parent, dir, keep, vault)
	}
	return true
}

func lastVerifiedRecoveryPoint(parent string, vault *Vault) (receipt backupVerificationReceipt, err error) {
	err = Attempt(func() {
		path := filepath.Join(parent, backupVerificationFile)
		info, statErr := os.Lstat(path)
		if os.IsNotExist(statErr) {
			return
		}
		check(statErr)
		if !info.Mode().IsRegular() {
			fail("BACKUP_INVALID", "恢复验证记录必须为普通文件")
		}
		var recorded recordedBackupVerification
		decode(canonical(vault.Decrypt(string(readLimited(path, 4096)))), &recorded)
		validateBackupVerification(parent, vault, recorded)
		receipt = recorded.Proof.backupVerificationReceipt
	})
	return
}

func syncBackupDir(path string) {
	syncDir(path)
}

func backupDigest(path string, out io.Writer) string {
	f, err := os.Open(path)
	check(err)
	defer f.Close()
	info, err := f.Stat()
	check(err)
	if !info.Mode().IsRegular() {
		fail("BACKUP_INVALID", "备份内容必须为普通文件")
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(h, out), f)
	check(err)
	return hex.EncodeToString(h.Sum(nil))
}

func restoreController(src, dest, keyPath string) Settings {
	keyPath, err := filepath.Abs(keyPath)
	check(err)
	v := NewVault(keyPath)
	manifest, _ := readBackupManifest(src, v)
	return restoreControllerFromManifest(src, dest, keyPath, v, manifest)
}

func restoreControllerFromManifest(src, dest, keyPath string, v *Vault, manifest backupManifest) Settings {
	dest, err := filepath.Abs(dest)
	check(err)
	// Only restore into a new private directory. server.toml is the last file published.
	check(os.Mkdir(dest, 0700))
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dest)
		}
	}()
	for _, name := range []string{"control.db", "traffic.db"} {
		if !hashRE.MatchString(manifest.Files[name]) {
			fail("BACKUP_INVALID", "备份清单缺少数据库校验值")
		}
		func() {
			path := filepath.Join(dest, name)
			out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			check(err)
			defer out.Close()
			actual := backupDigest(filepath.Join(src, name), out)
			if actual != manifest.Files[name] {
				fail("BACKUP_INVALID", "数据库校验值不匹配")
			}
			check(out.Sync())
			check(out.Close())
			validateBackupDB(path, name, v)
		}()
	}
	s := manifest.Settings
	s.ConnectionRetentionDays = s.connectionRetentionDays()
	s.KeyFile = keyPath
	s.ControlDB = filepath.Join(dest, "control.db")
	s.TrafficDB = filepath.Join(dest, "traffic.db")
	s.PublicDir = filepath.Join(dest, "publication", "subscriptions")
	s.PublicAccessDir = filepath.Join(dest, "subscription-access")
	s.BackupDir = filepath.Join(dest, "backups")
	s.TrafficSnapshot = filepath.Join(dest, "telemetry", "traffic.json")
	s.InventoryFile = filepath.Join(dest, "inventory", "nodes.json")
	s.DiscoveryFile = filepath.Join(dest, "discovery", "tailscale.json")
	s.LegacySSHDir = ""
	// An isolated drill must not notify the production incident endpoint or trigger host upgrades.
	s.AlertWebhookURL = ""
	s.AlertWebhookSecret = ""
	s.AlertWebhookChatID = ""
	s.AlertWebhookFormat = ""
	s.UpdaterURL = ""
	s.UpdaterSecret = ""
	c := NewControl(s)
	defer invalidatePooledDB(s.ControlDB)
	defer invalidatePooledDB(s.TrafficDB)
	c.initialize(false)
	traffic := Traffic{s.TrafficDB, s.TrafficSnapshot}
	traffic.initialize(false)
	traffic.setConnectionRetention(s.ConnectionRetentionDays)
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM sessions")
		d.Exec("DELETE FROM agent_registrations")
		// Disable production outbound integrations in restored isolated environments so a drill
		// never notifies production chats, steals Telegram Bot updates, or overwrites remote backups.
		if raw := str(d.Value("SELECT value FROM meta WHERE key=?", alertWebhookMetaKey)); raw != "" {
			var whCfg alertWebhookConfig
			if err := Attempt(func() {
				if strings.HasPrefix(raw, "enc:") {
					decode(canonical(c.Vault.Decrypt(strings.TrimPrefix(raw, "enc:"))), &whCfg)
				} else {
					decode([]byte(raw), &whCfg)
				}
			}); err == nil {
				whCfg.Enabled = false
				putMeta(d, alertWebhookMetaKey, "enc:"+c.Vault.Encrypt(whCfg))
			}
		}
		d.Exec("DELETE FROM meta WHERE key=?", "alert-webhook-route")
		d.Exec("DELETE FROM alert_webhook_events")
		d.Exec("DELETE FROM alert_webhook_incidents")
		if raw := str(d.Value("SELECT value FROM meta WHERE key=?", notifyPrefsMetaKey)); raw != "" {
			prefs := loadNotificationOpsPrefsTx(d)
			prefs.TelegramBotEnabled = false
			prefs.Events.Digest = false
			putMeta(d, notifyPrefsMetaKey, string(canonical(prefs)))
		}
		if raw := str(d.Value("SELECT value FROM meta WHERE key=?", remoteBackupConfigMetaKey)); raw != "" {
			rem := loadRemoteBackupConfigTx(d, c.Vault)
			rem.Enabled = false
			rem.AutoPush = false
			putMeta(d, remoteBackupConfigMetaKey, "enc:"+c.Vault.Encrypt(rem))
		}
		if raw := str(d.Value("SELECT value FROM meta WHERE key=?", backupPolicyMetaKey)); raw != "" {
			var bp storedBackupPolicy
			if err := Attempt(func() { decode([]byte(raw), &bp) }); err == nil {
				bp.IntervalHours = 0
				putMeta(d, backupPolicyMetaKey, string(canonical(bp)))
			}
		}
		if raw := str(d.Value("SELECT value FROM meta WHERE key=?", upgradePolicyMetaKey)); raw != "" {
			var up storedUpgradePolicy
			if err := Attempt(func() { decode([]byte(raw), &up) }); err == nil {
				up.Enabled = false
				putMeta(d, upgradePolicyMetaKey, string(canonical(up)))
			}
		}
		batch := c.Public.NewIndexBatch()
		// Rebuild only subscriptions published at the recovery point, using currently verified grants.
		d.Exec("DELETE FROM meta WHERE key LIKE 'publication:%'")
		for _, u := range d.Rows("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.status<>'disabled' AND s.state='published'") {
			if stage := c.publishUserWithBatch(d, u, batch); stage != nil {
				stage()
			}
		}
		batch.Commit()
		audit(d, "maintenance", "restore", "controller", "从隔离备份恢复，恢复点 "+manifest.CreatedAt)
	})
	transaction(s.TrafficDB, true, func(d *DB) {
		d.Exec("UPDATE history_days SET dirty=1,version=version+1")
		d.Exec("UPDATE history_hours SET dirty=1,version=version+1")
	})
	traffic.WriteExport()
	NewWorker(c, nil).ExportInventory()
	atomicWrite(filepath.Join(dest, "recovery.json"), canonical(M{"backup_time": manifest.CreatedAt, "source_version": manifest.Version, "audit_sequence": manifest.AuditSequence}), 0600)
	config, err := toml.Marshal(s)
	check(err)
	atomicWrite(filepath.Join(dest, "server.toml"), config, 0600)
	syncBackupDir(filepath.Dir(dest))
	complete = true
	return s
}
