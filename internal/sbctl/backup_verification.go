package sbctl

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"time"
)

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
	if previous, err := lastVerifiedRecoveryPoint(parent, vault); err == nil &&
		(previous.BackupAt > proof.BackupAt || previous.BackupAt == proof.BackupAt && previous.VerifiedAt >= proof.VerifiedAt) {
		return false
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
	d, err := os.Open(path)
	check(err)
	defer d.Close()
	check(d.Sync())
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
