package sbctl

import (
	"fmt"
	"net/url"
	"strings"
	"time"
)

func (c *Control) SetupAdminTOTP(adminID, key, currentPassword, client string) M {
	path := "/session/totp/setup"
	reqHash := M{"digest": hash([]byte("setup:" + currentPassword))}
	var out M
	c.withIdempotencyLock(adminID, path, key, func() {
		if out = c.replayEphemeral(adminID, key, path, reqHash); out != nil {
			return
		}
		release := reserveArgon2Slot()
		defer release()
		subjects := reserveSensitiveAuthAttempt(c.Settings, adminID, "totp_setup", client)
		var prevHash, account string
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			admin := d.One("SELECT id,login_name,password_hash FROM admins WHERE id=?", adminID)
			if admin == nil {
				fail("NOT_FOUND", "管理员不存在", 404)
			}
			if existing := d.One("SELECT enabled FROM admin_totp WHERE admin_id=?", adminID); existing != nil && integer(existing["enabled"]) == 1 {
				fail("TOTP_ALREADY_ENABLED", "已开启两步验证，如需重置请先关闭", 409)
			}
			prevHash = str(admin["password_hash"])
			account = str(admin["login_name"])
		})
		if !passwordValid(prevHash, currentPassword) {
			fail("INVALID_PASSWORD", "当前密码不正确", 401)
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			admin := d.One("SELECT password_hash FROM admins WHERE id=?", adminID)
			if admin == nil || str(admin["password_hash"]) != prevHash {
				fail("CONFLICT", "管理员状态已变化，请重试", 409)
			}
			if existing := d.One("SELECT enabled FROM admin_totp WHERE admin_id=?", adminID); existing != nil && integer(existing["enabled"]) == 1 {
				fail("TOTP_ALREADY_ENABLED", "已开启两步验证，如需重置请先关闭", 409)
			}
			secret := generateTOTPSecret()
			cipher := c.Vault.Encrypt(secret)
			d.Exec("INSERT INTO admin_totp(admin_id,secret_ciphertext,recovery_hashes_json,enabled,updated_at) VALUES (?,?,?,0,?) ON CONFLICT(admin_id) DO UPDATE SET secret_ciphertext=excluded.secret_ciphertext,enabled=0,updated_at=excluded.updated_at",
				adminID, cipher, "[]", now())
			resetTOTPStep(d, adminID)
			clearFailureSubjects(d, subjects...)
			q := url.Values{"secret": {secret}, "issuer": {"sbctl"}, "algorithm": {"SHA1"}, "digits": {"6"}, "period": {"30"}}
			otpauth := fmt.Sprintf("otpauth://totp/sbctl:%s?%s", url.PathEscape(account), q.Encode())
			out = M{"secret": secret, "otpauth_url": otpauth, "issuer": "sbctl", "account": account}
		})
		c.rememberEphemeral(adminID, key, path, reqHash, out, 60*time.Second)
	})
	return out
}

func (c *Control) EnableAdminTOTP(adminID, key, code, client string) M {
	path := "/session/totp/enable"
	reqHash := M{"digest": hash([]byte("enable:" + strings.TrimSpace(code)))}
	var out M
	c.withIdempotencyLock(adminID, path, key, func() {
		if out = c.replayEphemeral(adminID, key, path, reqHash); out != nil {
			return
		}
		subjects := reserveSensitiveAuthAttempt(c.Settings, adminID, "totp_enable", client)
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			row := d.One("SELECT * FROM admin_totp WHERE admin_id=?", adminID)
			if row == nil {
				fail("TOTP_NOT_INITIALIZED", "请先生成两步验证密钥", 409)
			}
			if integer(row["enabled"]) == 1 {
				fail("TOTP_ALREADY_ENABLED", "两步验证已处于开启状态", 409)
			}
			secret := str(c.Vault.Decrypt(str(row["secret_ciphertext"])))
			step, ok := matchTOTPCode(secret, code, time.Now())
			if !ok {
				fail("TOTP_INVALID", "动态验证码无效，请核对设备时间后重试", 422)
			}
			plain, hashes := generateRecoveryCodes(8)
			d.Exec("UPDATE admin_totp SET enabled=1,recovery_hashes_json=?,updated_at=? WHERE admin_id=?", string(canonical(hashes)), now(), adminID)
			putMeta(d, totpLastStepKey(adminID), fmt.Sprint(step))
			clearFailureSubjects(d, subjects...)
			out = M{"enabled": true, "recovery_codes": plain}
			audit(d, adminID, "enable_totp", adminID, "管理员启用 TOTP 两步验证并生成备用恢复码")
		})
		c.rememberEphemeral(adminID, key, path, reqHash, out, 60*time.Second)
	})
	return out
}

func (c *Control) DisableAdminTOTP(adminID, key, currentPassword, code, client string) M {
	path := "/session/totp/disable"
	reqHash := M{"digest": hash([]byte("disable:" + currentPassword + "\x00" + strings.TrimSpace(code)))}
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		out = c.replay(d, adminID, key, path, reqHash)
	})
	if out != nil {
		return out
	}
	release := reserveArgon2Slot()
	defer release()
	subjects := reserveSensitiveAuthAttempt(c.Settings, adminID, "totp_disable", client)
	var prevHash string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		admin := d.One("SELECT id,password_hash FROM admins WHERE id=?", adminID)
		if admin == nil {
			fail("NOT_FOUND", "管理员不存在", 404)
		}
		if d.One("SELECT 1 FROM admin_totp WHERE admin_id=? AND enabled=1", adminID) == nil {
			fail("TOTP_NOT_ENABLED", "当前账号未启用两步验证", 409)
		}
		prevHash = str(admin["password_hash"])
	})
	if !passwordValid(prevHash, currentPassword) {
		fail("INVALID_PASSWORD", "当前密码不正确", 401)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, adminID, key, path, reqHash); out != nil {
			clearFailureSubjects(d, subjects...)
			return
		}
		admin := d.One("SELECT password_hash FROM admins WHERE id=?", adminID)
		if admin == nil || str(admin["password_hash"]) != prevHash {
			fail("CONFLICT", "管理员状态已变化，请重试", 409)
		}
		row := d.One("SELECT * FROM admin_totp WHERE admin_id=? AND enabled=1", adminID)
		if row == nil {
			fail("TOTP_NOT_ENABLED", "当前账号未启用两步验证", 409)
		}
		secret := str(c.Vault.Decrypt(str(row["secret_ciphertext"])))
		step, ok := matchTOTPCode(secret, code, time.Now())
		if ok {
			consumeTOTPStep(d, adminID, step, 422)
		} else {
			var hashes []string
			decode([]byte(str(row["recovery_hashes_json"])), &hashes)
			ok, _ = verifyAndConsumeRecoveryCode(hashes, code)
		}
		if !ok {
			fail("TOTP_INVALID", "动态验证码或备用恢复码无效", 422)
		}
		d.Exec("DELETE FROM admin_totp WHERE admin_id=?", adminID)
		resetTOTPStep(d, adminID)
		clearFailureSubjects(d, subjects...)
		clearFailureSubjects(d, hash([]byte("totp-account:"+adminID)))
		out = M{"enabled": false}
		c.remember(d, adminID, key, path, reqHash, out, 200, false)
		audit(d, adminID, "disable_totp", adminID, "管理员停用 TOTP 两步验证")
	})
	invalidateSessionCache(c.Settings.ControlDB)
	c.clearEphemeralForActor(adminID)
	return out
}

// ResetAdminTOTP clears 2FA for an administrator via host/container maintenance CLI.
func ResetAdminTOTP(s Settings, name string) bool {
	removed := false
	transaction(s.ControlDB, true, func(d *DB) {
		admin := d.One("SELECT id FROM admins WHERE login_name=?", name)
		if admin == nil {
			fail("NOT_FOUND", "管理员不存在", 404)
		}
		adminID := str(admin["id"])
		removed = d.Exec("DELETE FROM admin_totp WHERE admin_id=?", adminID) > 0
		resetTOTPStep(d, adminID)
		clearFailureSubjects(d, hash([]byte("totp-account:"+adminID)))
		audit(d, "maintenance", "reset_totp", adminID, "维护命令清除管理员两步验证配置")
	})
	return removed
}
