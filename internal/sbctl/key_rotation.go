package sbctl

import (
	"crypto/hmac"
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func RotateMasterKey(s Settings, newKeyPath string, generate bool) M {
	newKeyPath = strings.TrimSpace(newKeyPath)
	if generate == (newKeyPath != "") {
		fail("CLI_USAGE", "请二选一指定 --generate 或 --new-key PATH")
	}
	if !exists(s.KeyFile) || !exists(s.ControlDB) {
		fail("NOT_FOUND", "主密钥或控制数据库不存在，无法轮换")
	}
	unlock := fileLock(s.ControlDB+".migration.lock", 10*time.Second)
	defer unlock()
	journalPath := s.KeyFile + ".rotation"
	if exists(journalPath) {
		fail("KEY_ROTATION_PENDING", "已有未完成的密钥轮换，请先执行 rotate-key --recover", 409)
	}
	oldRaw := read(s.KeyFile)
	oldVault := vaultFromKeyBytes(oldRaw)

	var newRaw []byte
	if generate {
		newRaw = []byte(base64.RawURLEncoding.EncodeToString(random(32)) + "\n")
	} else {
		trimmed := strings.TrimSpace(string(read(newKeyPath)))
		newRaw = []byte(trimmed + "\n")
	}
	newVault := vaultFromKeyBytes(newRaw)
	if hmac.Equal(oldVault.key, newVault.key) {
		fail("KEY_UNCHANGED", "新主密钥与当前主密钥相同，无需轮换")
	}

	reencrypt := func(cipherText string) string {
		if cipherText == "" {
			return ""
		}
		return newVault.Encrypt(oldVault.Decrypt(cipherText))
	}
	reencryptEncPrefix := func(raw string) (string, bool) {
		if !strings.HasPrefix(raw, "enc:") {
			return raw, false
		}
		return "enc:" + reencrypt(strings.TrimPrefix(raw, "enc:")), true
	}

	// Fail fast before any SQLite transaction if the secret directory is read-only.
	probeFile, probeErr := os.CreateTemp(filepath.Dir(s.KeyFile), ".sbctl-rotate-probe-*")
	if probeErr != nil {
		fail("KEY_NOT_WRITABLE", "主密钥目录不可写，无法执行轮换: "+probeErr.Error())
	}
	probeName := probeFile.Name()
	_ = probeFile.Close()
	_ = os.Remove(probeName)

	backupPath := s.KeyFile + ".bak." + time.Now().UTC().Format("20060102T150405Z") + "." + identifier("bak")[4:12]
	atomicWrite(backupPath, oldRaw, 0600)
	journal := keyRotationJournal{OldHash: hash(oldVault.key), NewKey: string(newRaw), Backup: backupPath}
	atomicWrite(journalPath, canonical(journal), 0600)

	counts := M{}
	rotationTransaction(s.ControlDB, func(d *DB) {
		checkMasterKey(d, oldVault)
		var n int64
		for _, row := range d.Rows("SELECT id,secret_ciphertext FROM credentials") {
			if ct := str(row["secret_ciphertext"]); ct != "" {
				d.Exec("UPDATE credentials SET secret_ciphertext=? WHERE id=?", reencrypt(ct), row["id"])
				n++
			}
		}
		counts["credentials"] = n

		n = 0
		for _, row := range d.Rows("SELECT user_id,token_ciphertext FROM subscriptions") {
			if ct := str(row["token_ciphertext"]); ct != "" {
				d.Exec("UPDATE subscriptions SET token_ciphertext=? WHERE user_id=?", reencrypt(ct), row["user_id"])
				n++
			}
		}
		counts["subscriptions"] = n

		n = 0
		for _, row := range d.Rows("SELECT id,payload_ciphertext FROM node_requests") {
			if ct := str(row["payload_ciphertext"]); ct != "" {
				d.Exec("UPDATE node_requests SET payload_ciphertext=? WHERE id=?", reencrypt(ct), row["id"])
				n++
			}
		}
		counts["node_requests"] = n

		n = 0
		for _, row := range d.Rows("SELECT node_id,config_ciphertext,projection_ciphertext FROM node_config_snapshots") {
			c1 := reencrypt(str(row["config_ciphertext"]))
			c2 := reencrypt(str(row["projection_ciphertext"]))
			d.Exec("UPDATE node_config_snapshots SET config_ciphertext=?,projection_ciphertext=? WHERE node_id=?", c1, c2, row["node_id"])
			n++
		}
		counts["node_config_snapshots"] = n

		n = 0
		for _, row := range d.Rows("SELECT id,body_ciphertext,response_ciphertext FROM agent_commands") {
			b := reencrypt(str(row["body_ciphertext"]))
			var resp any = row["response_ciphertext"]
			if rct := str(row["response_ciphertext"]); rct != "" {
				resp = reencrypt(rct)
			}
			d.Exec("UPDATE agent_commands SET body_ciphertext=?,response_ciphertext=? WHERE id=?", b, resp, row["id"])
			n++
		}
		counts["agent_commands"] = n

		n = 0
		for _, row := range d.Rows("SELECT admin_id,secret_ciphertext FROM admin_totp") {
			if ct := str(row["secret_ciphertext"]); ct != "" {
				d.Exec("UPDATE admin_totp SET secret_ciphertext=? WHERE admin_id=?", reencrypt(ct), row["admin_id"])
				n++
			}
		}
		counts["admin_totp"] = n

		n = 0
		for _, row := range d.Rows("SELECT admin_id,key,response_json FROM idempotency WHERE response_json LIKE 'enc:%'") {
			if next, ok := reencryptEncPrefix(str(row["response_json"])); ok {
				d.Exec("UPDATE idempotency SET response_json=? WHERE admin_id=? AND key=?", next, row["admin_id"], row["key"])
				n++
			}
		}
		counts["idempotency"] = n

		n = 0
		for _, row := range d.Rows("SELECT id,input_json FROM node_jobs WHERE input_json LIKE '%enc:%'") {
			raw := str(row["input_json"])
			next, changed := reencryptEncPrefix(raw)
			if !changed {
				input := object([]byte(raw))
				change := mapping(input["protocol_change"])
				for _, field := range []string{"password", "uuid", "preset_secret"} {
					if ct, ok := reencryptEncPrefix(str(change[field])); ok {
						change[field] = ct
						changed = true
					}
				}
				if changed {
					next = string(canonical(input))
				}
			}
			if changed {
				d.Exec("UPDATE node_jobs SET input_json=? WHERE id=?", next, row["id"])
				n++
			}
		}
		counts["node_jobs"] = n

		n = 0
		for _, row := range d.Rows("SELECT node_id,binding_json FROM node_management") {
			raw := str(row["binding_json"])
			if raw == "" || raw == "{}" {
				continue
			}
			binding := object([]byte(raw))
			if binding["bootstrap_presets"] == nil {
				continue
			}
			var presets []BootstrapInboundPreset
			decode(canonical(binding["bootstrap_presets"]), &presets)
			if len(presets) == 0 {
				continue
			}
			plain := decryptBindingPresets(oldVault, presets)
			binding["bootstrap_presets"] = encryptBindingPresets(newVault, plain)
			d.Exec("UPDATE node_management SET binding_json=? WHERE node_id=?", string(canonical(binding)), row["node_id"])
			n++
		}
		counts["node_management"] = n

		n = 0
		for _, row := range d.Rows("SELECT key,value FROM meta WHERE value LIKE 'enc:%'") {
			if next, ok := reencryptEncPrefix(str(row["value"])); ok {
				d.Exec("UPDATE meta SET value=? WHERE key=?", next, row["key"])
				n++
			}
		}
		counts["meta"] = n

		n = 0
		if d.Value("SELECT 1 FROM sqlite_master WHERE type='table' AND name='node_config_history'") != nil {
			for _, row := range d.Rows("SELECT id,config_json FROM node_config_history WHERE config_json LIKE 'enc:%'") {
				if next, ok := reencryptEncPrefix(str(row["config_json"])); ok {
					d.Exec("UPDATE node_config_history SET config_json=? WHERE id=?", next, row["id"])
					n++
				}
			}
		}
		counts["node_config_history"] = n

		putMeta(d, masterKeyFingerprint, hash(newVault.key))
		d.Exec("DELETE FROM sessions")
		audit(d, "maintenance", "rotate_master_key", "master_key",
			fmt.Sprintf("离线轮换主密钥并重加密全部敏感字段 (credentials=%v, subscriptions=%v, totp=%v)",
				counts["credentials"], counts["subscriptions"], counts["admin_totp"]))
	})
	invalidateSessionCache(s.ControlDB)

	atomicWrite(s.KeyFile, newRaw, 0600)
	check(os.Remove(journalPath))
	syncBackupDir(filepath.Dir(journalPath))

	return M{
		"rotated":     true,
		"backup_key":  backupPath,
		"reencrypted": counts,
	}
}
