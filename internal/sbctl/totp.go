package sbctl

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const (
	totpPeriod = 30
	totpDigits = 6
	totpWindow = 1
)

func generateTOTPSecret() string {
	raw := make([]byte, 20)
	_, err := rand.Read(raw)
	check(err)
	return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString(raw)
}

func totpCodeAt(secret string, step int64) string {
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(strings.ToUpper(strings.TrimSpace(secret)))
	if err != nil || len(key) == 0 {
		return ""
	}
	var msg [8]byte
	binary.BigEndian.PutUint64(msg[:], uint64(step))
	mac := hmac.New(sha1.New, key)
	_, _ = mac.Write(msg[:])
	sum := mac.Sum(nil)
	offset := sum[len(sum)-1] & 0x0f
	code := binary.BigEndian.Uint32(sum[offset:offset+4]) & 0x7fffffff
	mod := uint32(1)
	for range totpDigits {
		mod *= 10
	}
	return fmt.Sprintf("%0*d", totpDigits, code%mod)
}

func matchTOTPCode(secret, code string, at time.Time) (int64, bool) {
	clean := strings.ReplaceAll(strings.TrimSpace(code), " ", "")
	if len(clean) != totpDigits {
		return 0, false
	}
	for _, ch := range clean {
		if ch < '0' || ch > '9' {
			return 0, false
		}
	}
	step := at.Unix() / totpPeriod
	for delta := -totpWindow; delta <= totpWindow; delta++ {
		cand := step + int64(delta)
		expected := totpCodeAt(secret, cand)
		if expected != "" && hmac.Equal([]byte(clean), []byte(expected)) {
			return cand, true
		}
	}
	return 0, false
}

func totpLastStepKey(adminID string) string { return "totp-last-step:" + adminID }

func consumeTOTPStep(d *DB, adminID string, step int64, status int) {
	key := totpLastStepKey(adminID)
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", key)); raw != "" {
		if last := integer(raw); step <= last {
			fail("TOTP_INVALID", "动态验证码已使用，请等待下一组验证码", status)
		}
	}
	putMeta(d, key, fmt.Sprint(step))
}

func resetTOTPStep(d *DB, adminID string) {
	d.Exec("DELETE FROM meta WHERE key=?", totpLastStepKey(adminID))
}

func generateRecoveryCodes(count int) (plain []string, hashes []string) {
	plain = make([]string, 0, count)
	hashes = make([]string, 0, count)
	for range count {
		buf := make([]byte, 8)
		_, err := rand.Read(buf)
		check(err)
		raw := strings.ToUpper(hex.EncodeToString(buf))
		formatted := raw[:4] + "-" + raw[4:8] + "-" + raw[8:12] + "-" + raw[12:]
		plain = append(plain, formatted)
		hashes = append(hashes, hash([]byte("totp-recovery:"+raw)))
	}
	return plain, hashes
}

var totpChallengeRate = struct {
	mu      sync.Mutex
	buckets map[string][]time.Time
}{buckets: map[string][]time.Time{}}

func allowTOTPChallengePrompt(client string) bool {
	key := strings.TrimSpace(client)
	if key == "" {
		key = "unknown"
	}
	nowT := time.Now()
	cutoff := nowT.Add(-time.Minute)
	totpChallengeRate.mu.Lock()
	defer totpChallengeRate.mu.Unlock()
	if len(totpChallengeRate.buckets) > 1024 {
		totpChallengeRate.buckets = map[string][]time.Time{}
	}
	list := totpChallengeRate.buckets[key]
	kept := list[:0]
	for _, ts := range list {
		if ts.After(cutoff) {
			kept = append(kept, ts)
		}
	}
	if len(kept) >= 10 {
		totpChallengeRate.buckets[key] = kept
		return false
	}
	totpChallengeRate.buckets[key] = append(kept, nowT)
	return true
}

func reserveArgon2Slot() func() {
	select {
	case loginSlots <- struct{}{}:
		return func() { <-loginSlots }
	default:
		fail("TOO_MANY_REQUESTS", "安全验证请求繁忙，请稍后再试", 429)
		return func() {}
	}
}

func normalizeRecoveryCode(code string) string {
	s := strings.ToUpper(strings.TrimSpace(code))
	s = strings.ReplaceAll(s, "-", "")
	s = strings.ReplaceAll(s, " ", "")
	return s
}

func verifyAndConsumeRecoveryCode(hashes []string, code string) (bool, []string) {
	norm := normalizeRecoveryCode(code)
	if len(norm) < 6 {
		return false, hashes
	}
	target := hash([]byte("totp-recovery:" + norm))
	idx := -1
	for i, h := range hashes {
		if hmac.Equal([]byte(h), []byte(target)) {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, hashes
	}
	next := make([]string, 0, len(hashes)-1)
	next = append(next, hashes[:idx]...)
	next = append(next, hashes[idx+1:]...)
	return true, next
}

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
	select {
	case loginSlots <- struct{}{}:
		defer func() { <-loginSlots }()
	default:
		fail("LOGIN_BUSY", "登录请求繁忙，请稍后再试", 429)
	}
	subjects := reserveLoginAttempt(s, name, client)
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
		trimmedCode := strings.TrimSpace(totpCode)
		if trimmedCode == "" {
			// Password succeeded; avoid burning password failure quota while capping repeated empty-TOTP prompts per client.
			if allowTOTPChallengePrompt(client) {
				refundLoginAttemptOne(s, subjects)
			}
			fail("TOTP_REQUIRED", "账号已启用两步验证，请输入动态验证码或备用恢复码", 401)
		}
		totpAccountSubj = reserveAccountTOTPLimit(s, str(admin["id"]))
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
			fail("TOTP_INVALID", "动态验证码或备用恢复码无效", 401)
		}
	}

	t := token(48)
	ttl := effectiveSessionSeconds(s)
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
		clearFailureSubjects(d, subjects...)
		if totpAccountSubj != "" {
			clearFailureSubjects(d, totpAccountSubj)
		}
		d.Exec("INSERT INTO sessions VALUES (?,?,?,?)", hash([]byte(t)), admin["id"], ts+float64(ttl), now())
	})
	return t, M{"admin_id": admin["id"], "display_name": admin["display_name"]}
}

func (c *Control) AdminSecurity(adminID, currentToken string) M {
	curHash := hash([]byte(currentToken))
	ttl := effectiveSessionSeconds(c.Settings)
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
		var curExp any
		if expVal := d.Value("SELECT expires_at FROM sessions WHERE token_hash=?", curHash); expVal != nil {
			if exp := floatVal(expVal); exp > 0 {
				curExp = time.Unix(int64(exp), 0).UTC().Format(time.RFC3339)
			}
		}
		out = M{
			"admin_id":           admin["id"],
			"login_name":         admin["login_name"],
			"display_name":       admin["display_name"],
			"totp_enabled":       enabled,
			"recovery_remaining": remaining,
			"active_sessions":    activeSessions,
			"other_sessions":     otherSessions,
			"updated_at":         updatedAt,
			"session_seconds":    ttl,
			"session_expires_at": curExp,
			"sliding_expiration": true,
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
		clearFailureSubjects(d, append(subjects, hash([]byte("totp-account:"+adminID)))...)
		if ln := str(d.Value("SELECT login_name FROM admins WHERE id=?", adminID)); ln != "" {
			clearFailureSubjects(d, hash([]byte("login-account:"+ln)))
		}
		out = M{"saved": true, "revoked_other_sessions": revoked}
		c.remember(d, adminID, key, path, reqHash, out, 200, false)
		audit(d, adminID, "change_password", adminID, fmt.Sprintf("管理员在控制台修改密码并注销 %d 个其他会话", revoked))
	})
	c.clearEphemeralForActor(adminID)
	invalidateSessionCacheForDB(c.Settings.ControlDB)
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
	invalidateSessionCacheForDB(c.Settings.ControlDB)
	return out
}

func (c *Control) UpdateSessionPolicy(adminID, currentToken, key string, sessionSeconds int) M {
	if sessionSeconds < minSessionSeconds || sessionSeconds > maxSessionSeconds {
		fail("INVALID_REQUEST", "会话有效期须在 5 分钟至 365 天之间", 422)
	}
	path := "/session/policy"
	reqBody := M{"session_seconds": sessionSeconds}
	curHash := hash([]byte(currentToken))
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, adminID, key, path, reqBody); out != nil {
			return
		}
		ts := timestamp()
		newExp := ts + float64(sessionSeconds)
		putMeta(d, sessionSecondsMetaKey, strconv.Itoa(sessionSeconds))
		d.Exec("UPDATE sessions SET expires_at=? WHERE token_hash=? AND expires_at>?", newExp, curHash, ts)
		d.Exec("UPDATE sessions SET expires_at=? WHERE admin_id=? AND token_hash<>? AND expires_at>?", newExp, adminID, curHash, newExp)
		out = M{
			"session_seconds":    sessionSeconds,
			"session_expires_at": time.Unix(int64(newExp), 0).UTC().Format(time.RFC3339),
			"sliding_expiration": true,
		}
		c.remember(d, adminID, key, path, reqBody, out, 200, false)
		audit(d, adminID, "update_session_policy", adminID, fmt.Sprintf("调整管理员登录保持时长为 %d 秒（活跃自动续期）", sessionSeconds))
	})
	invalidateSessionCacheForDB(c.Settings.ControlDB)
	return out
}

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
