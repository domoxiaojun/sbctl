package sbctl

import (
	"archive/tar"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const backupPolicyMetaKey = "backup-policy"

type storedBackupPolicy struct {
	IntervalHours    int    `json:"interval_hours"`
	KeepCount        int    `json:"keep_count"`
	LastAutoBackupAt string `json:"last_auto_backup_at,omitempty"`
	LastAutoError    string `json:"last_auto_error,omitempty"`
}

type BackupPolicyInput struct {
	IntervalHours int `json:"interval_hours"`
	KeepCount     int `json:"keep_count"`
}

func (b *BackupPolicyInput) Validate() {
	if b.IntervalHours != 0 && b.IntervalHours != 12 && b.IntervalHours != 24 && b.IntervalHours != 168 {
		fail("INVALID_REQUEST", "自动备份间隔仅支持关闭 (0)、每 12 小时 (12)、每天 (24) 或每周 (168)", 422)
	}
	if b.KeepCount < 3 || b.KeepCount > 30 {
		fail("INVALID_REQUEST", "备份保留份数须在 3 至 30 之间", 422)
	}
}

type BackupVerifyInput struct {
	Snapshot    string `json:"snapshot,omitempty"`
	CreateFresh bool   `json:"create_fresh,omitempty"`
}

func defaultBackupPolicy() storedBackupPolicy {
	return storedBackupPolicy{
		IntervalHours: 0,
		KeepCount:     14,
	}
}

func loadBackupPolicyTx(d *DB) storedBackupPolicy {
	p := defaultBackupPolicy()
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", backupPolicyMetaKey)); raw != "" {
		_ = Attempt(func() { decode([]byte(raw), &p) })
	}
	if p.IntervalHours != 0 && p.IntervalHours != 12 && p.IntervalHours != 24 && p.IntervalHours != 168 {
		p.IntervalHours = 0
	}
	if p.KeepCount < 3 || p.KeepCount > 30 {
		p.KeepCount = 14
	}
	return p
}

func formatBackupPolicyView(p storedBackupPolicy) M {
	out := M{
		"interval_hours":      p.IntervalHours,
		"keep_count":          p.KeepCount,
		"last_auto_backup_at": nil,
		"next_auto_backup_at": nil,
	}
	if p.LastAutoBackupAt != "" {
		out["last_auto_backup_at"] = p.LastAutoBackupAt
	}
	if p.IntervalHours > 0 {
		base := time.Now().UTC()
		if p.LastAutoBackupAt != "" {
			if parsed, err := time.Parse(time.RFC3339Nano, p.LastAutoBackupAt); err == nil {
				base = parsed.UTC()
			}
		}
		out["next_auto_backup_at"] = base.Add(time.Duration(p.IntervalHours) * time.Hour).Format(time.RFC3339)
	}
	if p.LastAutoError != "" {
		out["last_auto_error"] = p.LastAutoError
	}
	return out
}

func (c *Control) effectiveBackupPolicy() storedBackupPolicy {
	p := defaultBackupPolicy()
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			p = loadBackupPolicyTx(d)
		})
	})
	return p
}

func (c *Control) BackupPolicy() M {
	return formatBackupPolicyView(c.effectiveBackupPolicy())
}

func (c *Control) UpdateBackupPolicy(actor, key string, req BackupPolicyInput) M {
	req.Validate()
	path := "/system/backup/policy"
	var out M
	var keepCount int
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		cur := loadBackupPolicyTx(d)
		cur.IntervalHours = req.IntervalHours
		cur.KeepCount = req.KeepCount
		if req.IntervalHours == 0 {
			cur.LastAutoError = ""
			d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key='controller-backup:auto'")
		}
		putMeta(d, backupPolicyMetaKey, string(canonical(cur)))
		keepCount = cur.KeepCount
		out = formatBackupPolicyView(cur)
		c.remember(d, actor, key, path, req, out, 200, false)
		intervalLabel := "已关闭"
		if req.IntervalHours > 0 {
			intervalLabel = fmt.Sprintf("每 %d 小时", req.IntervalHours)
		}
		audit(d, actor, "update_backup_policy", "controller", fmt.Sprintf("更新自动备份策略（周期=%s，保留 %d 份）", intervalLabel, req.KeepCount))
	})
	if !replayed && keepCount > 0 {
		// Prune excess backups under the same lock so shrinking keep_count reclaims space immediately.
		_ = Attempt(func() {
			parent := c.Settings.backupDir()
			if !exists(parent) {
				return
			}
			unlock := fileLock(filepath.Join(parent, ".backup.lock"), 5*time.Second)
			defer unlock()
			backups := listControllerBackups(parent, c.Vault)
			anchor := ""
			for _, item := range backups {
				if !boolean(item["incomplete"]) {
					anchor = str(item["path"])
					break
				}
			}
			if anchor != "" {
				pruneControllerBackups(parent, anchor, keepCount, c.Vault)
			}
		})
	}
	return out
}

func (c *Control) VerifyBackup(actor, key string, req BackupVerifyInput) M {
	req.Snapshot = strings.TrimSpace(req.Snapshot)
	if req.Snapshot != "" && !match(backupSnapshotName, req.Snapshot) {
		fail("INVALID_REQUEST", "备份快照名称格式无效", 422)
	}
	path := "/system/backup/verify"
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, req)
		})
		if out != nil {
			return
		}
		policy := c.effectiveBackupPolicy()
		parent, err := filepath.Abs(c.Settings.backupDir())
		check(err)

		var targetDir string
		var snapshotName string
		createdNew := false

		if req.Snapshot != "" {
			targetDir = filepath.Join(parent, req.Snapshot)
			if st, statErr := os.Lstat(targetDir); statErr != nil || !st.IsDir() {
				fail("NOT_FOUND", "指定的备份快照不存在", 404)
			}
			snapshotName = req.Snapshot
		} else {
			if !req.CreateFresh {
				for _, item := range listControllerBackups(parent, c.Vault) {
					if !boolean(item["incomplete"]) {
						targetDir = str(item["path"])
						snapshotName = str(item["name"])
						break
					}
				}
			}
			if targetDir == "" {
				targetDir = controllerBackup(c.Settings, parent, policy.KeepCount)
				snapshotName = filepath.Base(targetDir)
				createdNew = true
			}
		}

		// Store temporary verification restore inside the backup volume instead of /tmp
		// so containerized deployments with a 32 MiB /tmp tmpfs do not fail with ENOSPC.
		verifyRoot := filepath.Join(parent, ".verify-tmp")
		check(os.MkdirAll(verifyRoot, 0700))
		tmpBase, err := os.MkdirTemp(verifyRoot, "sbctl-verify-*")
		check(err)
		defer func() { _ = os.RemoveAll(tmpBase) }()

		dest := filepath.Join(tmpBase, "restore")
		sealed := verifyControllerBackup(targetDir, dest, c.Settings.KeyFile)
		recorded := recordBackupVerification(parent, snapshotName, sealed, policy.KeepCount, c.Vault)

		var proof backupVerificationProof
		decode(canonical(c.Vault.Decrypt(sealed)), &proof)
		out = M{
			"snapshot":        snapshotName,
			"backup_at":       proof.BackupAt,
			"verified_at":     proof.VerifiedAt,
			"duration_millis": proof.DurationMillis,
			"recorded":        recorded,
			"created_new":     createdNew,
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, req); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, req, out, 200, false)
			audit(d, actor, "verify_controller_backup", "controller", fmt.Sprintf("完成备份 %s 隔离恢复验证（耗时 %d ms）", snapshotName, proof.DurationMillis))
		})
	})
	return out
}

func (c *Control) shouldRunScheduledBackup(nowTime time.Time) bool {
	p := c.effectiveBackupPolicy()
	if p.IntervalHours <= 0 {
		return false
	}
	if p.LastAutoBackupAt == "" {
		return true
	}
	parsed, err := time.Parse(time.RFC3339Nano, p.LastAutoBackupAt)
	if err != nil {
		return true
	}
	return nowTime.Sub(parsed) >= time.Duration(p.IntervalHours)*time.Hour
}

func (c *Control) runScheduledBackup() {
	policy := c.effectiveBackupPolicy()
	if policy.IntervalHours <= 0 {
		return
	}
	var dir string
	err := Attempt(func() {
		dir = controllerBackup(c.Settings, c.Settings.backupDir(), policy.KeepCount)
	})
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cur := loadBackupPolicyTx(d)
		if err != nil {
			msg := PublicFault(err).Message
			cur.LastAutoError = msg
			putMeta(d, backupPolicyMetaKey, string(canonical(cur)))
			alert(d, "controller-backup:auto", "自动定时备份失败", "后台自动备份执行失败："+msg, "high", nil)
			return
		}
		cur.LastAutoBackupAt = now()
		cur.LastAutoError = ""
		putMeta(d, backupPolicyMetaKey, string(canonical(cur)))
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key='controller-backup:auto'")
		audit(d, "system", "auto_controller_backup", "controller", "定时自动创建主控一致性备份 "+filepath.Base(dir))
	})
	if err == nil && dir != "" {
		c.pushBackupToRemoteAsync(filepath.Base(dir))
	}
}

func (c *Control) StreamBackupArchive(w http.ResponseWriter, name string) {
	name = strings.TrimSpace(name)
	if !match(backupSnapshotName, name) || filepath.Base(name) != name {
		fail("INVALID_REQUEST", "备份快照名称格式无效", 422)
	}
	parent, err := filepath.Abs(c.Settings.backupDir())
	check(err)
	dir := filepath.Join(parent, name)
	files := []string{"manifest.enc", "control.db", "traffic.db"}
	type entryMeta struct {
		name string
		file *os.File
		info os.FileInfo
	}
	entries := make([]entryMeta, 0, len(files))
	closeAll := func() {
		for _, item := range entries {
			if item.file != nil {
				_ = item.file.Close()
			}
		}
	}
	defer closeAll()
	lock := fileLock(filepath.Join(parent, ".backup.lock"), 10*time.Second)
	func() {
		defer lock()
		info, statErr := os.Lstat(dir)
		if statErr != nil || !info.IsDir() {
			fail("NOT_FOUND", "指定的备份快照不存在", 404)
		}
		manifest, _ := readBackupManifest(dir, c.Vault)
		if _, incomplete := backupFileStatus(dir, manifest); incomplete {
			fail("BACKUP_INVALID", "该备份快照不完整或已损坏，无法下载", 409)
		}
		for _, fn := range files {
			p := filepath.Join(dir, fn)
			st, err := os.Lstat(p)
			if err != nil || !st.Mode().IsRegular() {
				fail("BACKUP_INVALID", "备份文件缺失或无效: "+fn, 409)
			}
			f, err := os.Open(p)
			if err != nil {
				fail("BACKUP_INVALID", "无法打开备份文件: "+fn, 409)
			}
			entries = append(entries, entryMeta{name: fn, file: f, info: st})
		}
	}()

	w.Header().Set("Content-Type", "application/gzip")
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s.tar.gz"`, name))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)

	gz := gzip.NewWriter(w)
	defer gz.Close()
	tw := tar.NewWriter(gz)
	defer tw.Close()
	for _, item := range entries {
		hdr := &tar.Header{
			Name:    name + "/" + item.name,
			Mode:    0600,
			Size:    item.info.Size(),
			ModTime: item.info.ModTime().UTC(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return
		}
		if _, copyErr := io.Copy(tw, item.file); copyErr != nil {
			return
		}
	}
}

func (c *Control) DeleteBackup(actor, name string) M {
	name = strings.TrimSpace(name)
	if !match(backupSnapshotName, name) || filepath.Base(name) != name {
		fail("INVALID_REQUEST", "备份快照名称格式无效", 422)
	}
	parent, err := filepath.Abs(c.Settings.backupDir())
	check(err)
	if !exists(parent) {
		fail("NOT_FOUND", "备份目录不存在", 404)
	}
	unlock := fileLock(filepath.Join(parent, ".backup.lock"), 5*time.Second)
	defer unlock()

	dir := filepath.Join(parent, name)
	info, statErr := os.Lstat(dir)
	if statErr != nil || !info.IsDir() {
		fail("NOT_FOUND", "指定的备份快照不存在", 404)
	}
	// Protect the active verified recovery point from accidental deletion.
	verifiedPath := filepath.Join(parent, backupVerificationFile)
	if st, err := os.Lstat(verifiedPath); err == nil && st.Mode().IsRegular() {
		var recorded recordedBackupVerification
		if Attempt(func() {
			decode(canonical(c.Vault.Decrypt(string(readLimited(verifiedPath, 4096)))), &recorded)
		}) == nil && recorded.Snapshot == name {
			fail("BACKUP_PROTECTED", "当前已验证的恢复点受保护，不可直接删除；请先验证更新的备份后再删除旧快照", 409)
		}
	}
	for _, fn := range []string{"manifest.enc", "traffic.db", "control.db"} {
		p := filepath.Join(dir, fn)
		if exists(p) {
			check(os.Remove(p))
		}
	}
	check(os.Remove(dir))
	syncBackupDir(parent)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		audit(d, actor, "delete_controller_backup", "controller", "删除旧主控备份快照 "+name)
	})
	return M{"deleted": true, "name": name}
}
