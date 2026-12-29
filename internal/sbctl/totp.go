package sbctl

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base32"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"strings"
	"time"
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
