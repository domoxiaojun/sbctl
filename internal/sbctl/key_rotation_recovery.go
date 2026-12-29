package sbctl

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func vaultFromKeyBytes(raw []byte) *Vault {
	k, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(raw)))
	if err != nil || len(k) != 32 {
		fail("KEY_INVALID", "主密钥格式无效", 503)
	}
	b, err := aes.NewCipher(k)
	check(err)
	a, err := cipher.NewGCM(b)
	check(err)
	return &Vault{key: k, aead: a}
}

const masterKeyFingerprint = "master-key-sha256"

// The journal lives alongside the key, never in a database or its backup.
// The fingerprint changes in the same durable commit as the ciphertext.
type keyRotationJournal struct {
	OldHash string `json:"old_hash"`
	NewKey  string `json:"new_key"`
	Backup  string `json:"backup"`
}

func checkMasterKey(d *DB, v *Vault) {
	if expected := str(d.Value("SELECT value FROM meta WHERE key=?", masterKeyFingerprint)); expected != "" && expected != hash(v.key) {
		fail("KEY_MISMATCH", "主密钥与控制库不匹配，轮换中断时请离线执行 rotate-key --recover", 503)
	}
}

func recoverMasterKey(s Settings) M {
	unlock := fileLock(s.ControlDB+".migration.lock", 10*time.Second)
	defer unlock()
	path := s.KeyFile + ".rotation"
	if !exists(path) {
		fail("NOT_FOUND", "没有待恢复的密钥轮换记录")
	}
	var journal keyRotationJournal
	decode(read(path), &journal)
	next := vaultFromKeyBytes([]byte(journal.NewKey))
	current := hash(NewVault(s.KeyFile).key)
	var expected string
	transaction(s.ControlDB, false, func(d *DB) {
		expected = str(d.Value("SELECT value FROM meta WHERE key=?", masterKeyFingerprint))
	})
	committed := expected == hash(next.key)
	if committed && (current == journal.OldHash || current == expected) {
		if current != expected {
			atomicWrite(s.KeyFile, []byte(journal.NewKey), 0600)
		}
	} else if committed || current != journal.OldHash || (expected != "" && expected != current) {
		fail("KEY_MISMATCH", "轮换记录、控制库与现有密钥不匹配，已保留恢复文件", 503)
	}
	check(os.Remove(path))
	syncBackupDir(filepath.Dir(path))
	return M{"recovered": true, "rotated": committed, "backup_key": journal.Backup}
}

// Explicitly require a durable commit before switching the master key,
// independently of any future pool tuning.
func rotationTransaction(path string, fn func(*DB)) {
	db, conn := connectMode(path, "rw")
	defer db.Close()
	defer conn.Close()
	d := &DB{conn: conn}
	d.Exec("PRAGMA synchronous=FULL")
	d.Exec("BEGIN IMMEDIATE")
	defer func() {
		if conn != nil {
			_, _ = conn.ExecContext(context.Background(), "ROLLBACK")
		}
	}()
	if str(d.Value("SELECT value FROM meta WHERE key='schema_version'")) != schemaVersion {
		fail("SCHEMA_MISMATCH", "数据库版本不兼容", 503)
	}
	fn(d)
	d.Exec("COMMIT")
	conn = nil
}
