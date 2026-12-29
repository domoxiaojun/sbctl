package sbctl

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Password verification happens outside the SQLite writer lock. Recheck the
// account and active factor in the same transaction that issues the session,
// so maintenance or a credential change cannot be undone by a late login.
func currentLoginCredentials(d *DB, admin, factor M) M {
	current := d.One(`SELECT a.password_hash, t.secret_ciphertext, t.recovery_hashes_json
		FROM admins a LEFT JOIN admin_totp t ON t.admin_id=a.id AND t.enabled=1
		WHERE a.id=? AND a.enabled=1`, admin["id"])
	if current == nil || str(current["password_hash"]) != str(admin["password_hash"]) ||
		str(current["secret_ciphertext"]) != str(factor["secret_ciphertext"]) {
		fail("LOGIN_FAILED", "验证信息已变化，请重新登录", 401)
	}
	return current
}

func LoginWithTOTP(c *Control, name, password, totpCode, client string) (string, M) {
	s := c.Settings
	subjects := reserveLoginAttempt(s, name, client)
	select {
	case loginSlots <- struct{}{}:
		defer func() { <-loginSlots }()
	default:
		fail("LOGIN_BUSY", "登录请求繁忙，请稍后再试", 429)
	}
	var admin, totpRow M
	transaction(s.ControlDB, false, func(d *DB) {
		admin = d.One("SELECT * FROM admins WHERE login_name=? AND enabled=1", name)
		if admin != nil {
			totpRow = d.One("SELECT * FROM admin_totp WHERE admin_id=? AND enabled=1", admin["id"])
		}
	})
	valid := false
	if admin != nil {
		valid = passwordValid(str(admin["password_hash"]), password)
	} else {
		_ = passwordHash(password)
	}
	if !valid {
		fail("LOGIN_FAILED", "账号或密码错误", 401)
	}

	var usedRecovery bool
	var matchedStep int64
	var usedTOTP bool
	var totpAccountSubj string
	if totpRow != nil {
		totpAccountSubj = checkAccountTOTPLimit(s, str(admin["id"]))
		trimmedCode := strings.TrimSpace(totpCode)
		if trimmedCode == "" {
			fail("TOTP_REQUIRED", "账号已启用两步验证，请输入动态验证码或备用恢复码", 401)
		}
		secret := str(c.Vault.Decrypt(str(totpRow["secret_ciphertext"])))
		step, ok := matchTOTPCode(secret, trimmedCode, time.Now())
		if ok {
			matchedStep = step
			usedTOTP = true
		} else {
			var hashes []string
			decode([]byte(str(totpRow["recovery_hashes_json"])), &hashes)
			usedRecovery, _ = verifyAndConsumeRecoveryCode(hashes, trimmedCode)
			ok = usedRecovery
		}
		if !ok {
			recordAccountTOTPFailure(s, totpAccountSubj)
			fail("TOTP_INVALID", "动态验证码或备用恢复码无效", 401)
		}
	}

	t := token(48)
	transaction(s.ControlDB, true, func(d *DB) {
		fresh := currentLoginCredentials(d, admin, totpRow)
		ts := timestamp()
		if usedTOTP {
			consumeTOTPStep(d, str(admin["id"]), matchedStep, 401)
		}
		if usedRecovery {
			// Re-verify inside the write transaction to prevent concurrent reuse of the same recovery code.
			var hashes []string
			decode([]byte(str(fresh["recovery_hashes_json"])), &hashes)
			matched, nextHashes := verifyAndConsumeRecoveryCode(hashes, strings.TrimSpace(totpCode))
			if !matched {
				fail("TOTP_INVALID", "动态验证码或备用恢复码无效", 401)
			}
			d.Exec("UPDATE admin_totp SET recovery_hashes_json=?,updated_at=? WHERE admin_id=?", string(canonical(nextHashes)), now(), admin["id"])
			audit(d, str(admin["id"]), "totp_recovery_used", str(admin["id"]), "管理员使用一次备用恢复码登录")
		}
		d.Exec("DELETE FROM sessions WHERE expires_at<?", ts)
		clearFailureSubjects(d, subjects[0], subjects[1])
		if totpAccountSubj != "" {
			clearFailureSubjects(d, totpAccountSubj)
		}
		d.Exec("INSERT INTO sessions VALUES (?,?,?,?)", hash([]byte(t)), admin["id"], ts+float64(s.SessionSeconds), now())
	})
	return t, M{"admin_id": admin["id"], "display_name": admin["display_name"]}
}

func (c *Control) AdminSecurity(adminID, currentToken string) M {
	curHash := hash([]byte(currentToken))
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		admin := d.One("SELECT id,login_name,display_name FROM admins WHERE id=?", adminID)
		if admin == nil {
			fail("NOT_FOUND", "管理员不存在", 404)
		}
		row := d.One("SELECT enabled,recovery_hashes_json,updated_at FROM admin_totp WHERE admin_id=?", adminID)
		enabled := row != nil && integer(row["enabled"]) == 1
		remaining := 0
		var updatedAt any
		if row != nil && enabled {
			var hashes []string
			decode([]byte(str(row["recovery_hashes_json"])), &hashes)
			remaining = len(hashes)
			updatedAt = row["updated_at"]
		}
		activeSessions := integer(d.Value("SELECT count(*) FROM sessions WHERE admin_id=? AND expires_at>?", adminID, timestamp()))
		otherSessions := integer(d.Value("SELECT count(*) FROM sessions WHERE admin_id=? AND expires_at>? AND token_hash<>?", adminID, timestamp(), curHash))
		out = M{
			"admin_id":           admin["id"],
			"login_name":         admin["login_name"],
			"display_name":       admin["display_name"],
			"totp_enabled":       enabled,
			"recovery_remaining": remaining,
			"active_sessions":    activeSessions,
			"other_sessions":     otherSessions,
			"updated_at":         updatedAt,
		}
	})
	return out
}

func (c *Control) ChangeAdminPassword(adminID, currentToken, key, currentPassword, newPassword, client string) M {
	if utf8.RuneCountInString(newPassword) < 12 || utf8.RuneCountInString(newPassword) > 1024 {
		fail("INVALID_REQUEST", "新密码长度须为 12 到 1024 个字符", 422)
	}
	if newPassword == currentPassword {
		fail("INVALID_REQUEST", "新密码不能与当前密码相同", 422)
	}
	path := "/session/password"
	reqHash := M{"digest": hash([]byte(currentPassword + "\x00" + newPassword))}
	curHash := hash([]byte(currentToken))
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		out = c.replay(d, adminID, key, path, reqHash)
	})
	if out != nil {
		return out
	}
	release := reserveArgon2Slot()
	defer release()
	subjects := reserveSensitiveAuthAttempt(c.Settings, adminID, "change_password", client)
	var prevHash string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		admin := d.One("SELECT password_hash FROM admins WHERE id=?", adminID)
		if admin == nil {
			fail("NOT_FOUND", "管理员不存在", 404)
		}
		prevHash = str(admin["password_hash"])
	})
	if !passwordValid(prevHash, currentPassword) {
		fail("INVALID_PASSWORD", "当前密码不正确", 401)
	}
	nextHash := passwordHash(newPassword)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, adminID, key, path, reqHash); out != nil {
			clearFailureSubjects(d, subjects...)
			return
		}
		updated := d.Exec("UPDATE admins SET password_hash=? WHERE id=? AND password_hash=?", nextHash, adminID, prevHash)
		if updated == 0 {
			fail("CONFLICT", "管理员密码已变化，请刷新后重试", 409)
		}
		revoked := d.Exec("DELETE FROM sessions WHERE admin_id=? AND token_hash<>?", adminID, curHash)
		d.Exec("DELETE FROM login_failures")
		out = M{"saved": true, "revoked_other_sessions": revoked}
		c.remember(d, adminID, key, path, reqHash, out, 200, false)
		audit(d, adminID, "change_password", adminID, fmt.Sprintf("管理员在控制台修改密码并注销 %d 个其他会话", revoked))
	})
	invalidateSessionCache(c.Settings.ControlDB)
	c.clearEphemeralForActor(adminID)
	return out
}

func (c *Control) RevokeOtherSessions(adminID, currentToken, key string) M {
	path := "/session/revoke-others"
	reqBody := M{"action": "revoke_others"}
	curHash := hash([]byte(currentToken))
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, adminID, key, path, reqBody); out != nil {
			return
		}
		revoked := d.Exec("DELETE FROM sessions WHERE admin_id=? AND token_hash<>?", adminID, curHash)
		out = M{"revoked_sessions": revoked}
		c.remember(d, adminID, key, path, reqBody, out, 200, false)
		audit(d, adminID, "revoke_other_sessions", adminID, fmt.Sprintf("强制注销 %d 个其他活动会话", revoked))
	})
	invalidateSessionCache(c.Settings.ControlDB)
	return out
}
