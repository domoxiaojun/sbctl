package sbctl

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"golang.org/x/crypto/argon2"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func token(n int) string { return base64.RawURLEncoding.EncodeToString(random(n)) }

type Vault struct {
	key  []byte
	aead cipher.AEAD
}

func CreateKey(path string) {
	check(os.MkdirAll(filepath.Dir(path), 0700))
	f, e := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if os.IsExist(e) {
		fail("KEY_EXISTS", "加密密钥已存在，拒绝覆盖")
	}
	check(e)
	defer f.Close()
	_, e = f.Write([]byte(base64.RawURLEncoding.EncodeToString(random(32)) + "\n"))
	check(e)
	check(f.Sync())
}
func NewVault(path string) *Vault {
	k, e := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(read(path))))
	if e != nil || len(k) != 32 {
		fail("KEY_INVALID", "主密钥格式无效", 503)
	}
	b, e := aes.NewCipher(k)
	check(e)
	a, e := cipher.NewGCM(b)
	check(e)
	return &Vault{k, a}
}
func (v *Vault) Encrypt(value any) string {
	nonce := random(v.aead.NonceSize())
	data := v.aead.Seal(nonce, nonce, canonical(value), []byte("sbctl:v2"))
	return "v2:" + base64.RawURLEncoding.EncodeToString(data)
}
func (v *Vault) Decrypt(value string) any {
	if !strings.HasPrefix(value, "v2:") {
		fail("KEY_MISMATCH", "加密数据版本不匹配", 503)
	}
	data, e := base64.RawURLEncoding.DecodeString(value[3:])
	n := v.aead.NonceSize()
	if e != nil || len(data) < n {
		fail("KEY_MISMATCH", "密钥与数据不匹配", 503)
	}
	plain, e := v.aead.Open(nil, data[:n], data[n:], []byte("sbctl:v2"))
	if e != nil {
		fail("KEY_MISMATCH", "密钥与数据不匹配", 503)
	}
	var r any
	decodeTrusted(plain, &r)
	return r
}
func (v *Vault) CSRF(t string) string {
	h := hmac.New(sha256.New, v.key)
	_, _ = h.Write([]byte("csrf:" + t))
	return fmt.Sprintf("%x", h.Sum(nil))
}
const (
	productionArgon2Time    uint32 = 3
	productionArgon2Memory  uint32 = 64 * 1024
	productionArgon2Threads uint8  = 4
)

type argon2Params struct {
	time    uint32
	memory  uint32
	threads uint8
}

func (p argon2Params) format() string {
	return fmt.Sprintf("m=%d,t=%d,p=%d", p.memory, p.time, p.threads)
}

var activeArgon2Params = argon2Params{
	time:    productionArgon2Time,
	memory:  productionArgon2Memory,
	threads: productionArgon2Threads,
}

func passwordHashWithParams(password string, params argon2Params) string {
	salt := random(16)
	key := argon2.IDKey([]byte(password), salt, params.time, params.memory, params.threads, 32)
	return "$argon2id$v=19$" + params.format() + "$" + base64.RawStdEncoding.EncodeToString(salt) + "$" + base64.RawStdEncoding.EncodeToString(key)
}
func passwordValidWithParams(encoded, password string, params argon2Params) bool {
	p := strings.Split(encoded, "$")
	if len(p) != 6 || p[1] != "argon2id" || p[2] != "v=19" || p[3] != params.format() {
		return false
	}
	s, e := base64.RawStdEncoding.DecodeString(p[4])
	if e != nil || len(s) != 16 {
		return false
	}
	k, e := base64.RawStdEncoding.DecodeString(p[5])
	if e != nil || len(k) != 32 {
		return false
	}
	actual := argon2.IDKey([]byte(password), s, params.time, params.memory, params.threads, 32)
	return subtle.ConstantTimeCompare(k, actual) == 1
}
func passwordHash(password string) string {
	return passwordHashWithParams(password, activeArgon2Params)
}
func parseArgon2Params(raw string) (argon2Params, bool) {
	var m, t uint32
	var p uint8
	var mVal, tVal, pVal uint64
	parts := strings.Split(raw, ",")
	if len(parts) != 3 {
		return argon2Params{}, false
	}
	var err error
	if !strings.HasPrefix(parts[0], "m=") || !strings.HasPrefix(parts[1], "t=") || !strings.HasPrefix(parts[2], "p=") {
		return argon2Params{}, false
	}
	if mVal, err = strconv.ParseUint(parts[0][2:], 10, 32); err != nil {
		return argon2Params{}, false
	}
	if tVal, err = strconv.ParseUint(parts[1][2:], 10, 32); err != nil {
		return argon2Params{}, false
	}
	if pVal, err = strconv.ParseUint(parts[2][2:], 10, 8); err != nil {
		return argon2Params{}, false
	}
	m, t, p = uint32(mVal), uint32(tVal), uint8(pVal)
	minMem := min(uint32(8192), activeArgon2Params.memory)
	if m < minMem || m > 512*1024 || t < 1 || t > 10 || p < 1 || p > 16 {
		return argon2Params{}, false
	}
	return argon2Params{time: t, memory: m, threads: p}, true
}
func passwordValid(encoded, password string) bool {
	p := strings.Split(encoded, "$")
	if len(p) == 6 && p[1] == "argon2id" && p[2] == "v=19" {
		if parsed, ok := parseArgon2Params(p[3]); ok {
			return passwordValidWithParams(encoded, password, parsed)
		}
	}
	return passwordValidWithParams(encoded, password, activeArgon2Params)
}

// Argon2id uses substantial memory. Limit concurrent hashes independently of
// the database-backed attempt budget, which is shared by API processes.
var loginSlots = make(chan struct{}, 2)

// Attempts are counted in a 15 minute window against three budgets. One source
// can spend only its own allowance on an account, so guessing from one address
// cannot lock the administrator out of every other address. The account-wide
// ceiling still bounds guessing that is spread over many sources.
const (
	loginWindow       = 900
	loginPairLimit    = 10
	loginSourceLimit  = 30
	loginAccountLimit = 100
)

// loginSource groups an IPv6 client with its /64, which a single subscriber controls.
func loginSource(client string) string {
	a, err := netip.ParseAddr(client)
	if err != nil {
		return client
	}
	if a = a.Unmap(); a.Is6() {
		if p, err := a.WithZone("").Prefix(64); err == nil {
			return p.String()
		}
	}
	return a.String()
}
type rateBudget struct {
	subject string
	limit   int64
}

func reserveRateBudgets(s Settings, budgets []rateBudget, errCode, errMsg string) []any {
	subjects := make([]any, 0, len(budgets))
	ts := timestamp()
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM login_failures WHERE attempted_at<?", ts-loginWindow)
		for _, b := range budgets {
			if integer(d.Value("SELECT count(*) FROM login_failures WHERE subject=?", b.subject)) >= b.limit {
				fail(errCode, errMsg, 429)
			}
		}
		// Reserve before hashing so parallel requests cannot all pass the same limit.
		for _, b := range budgets {
			d.Exec("INSERT INTO login_failures VALUES (?,?)", b.subject, ts)
		}
	})
	for _, b := range budgets {
		subjects = append(subjects, b.subject)
	}
	return subjects
}

func reserveLoginAttempt(s Settings, name, client string) []any {
	source := loginSource(client)
	return reserveRateBudgets(s, []rateBudget{
		{hash([]byte("login-pair:" + name + "\x00" + source)), loginPairLimit},
		{hash([]byte("login-source:" + source)), loginSourceLimit},
		{hash([]byte("login-account:" + name)), loginAccountLimit},
	}, "LOGIN_RATE_LIMIT", "登录尝试过多，请稍后再试")
}

func reserveAgentRegisterAttempt(s Settings, nodeID, client string) []any {
	source := loginSource(client)
	return reserveRateBudgets(s, []rateBudget{
		{hash([]byte("agent-reg-source:" + source)), 20},
		{hash([]byte("agent-reg-node:" + nodeID)), 20},
	}, "AGENT_RATE_LIMIT", "Agent 注册尝试过多，请稍后再试")
}

// reserveSensitiveAuthAttempt bounds authenticated password / TOTP checks per
// source IP and account-wide so a stolen session rotating IPs cannot brute-force
// 6-digit TOTP codes or the current administrator password.
func reserveSensitiveAuthAttempt(s Settings, adminID, action, client string) []any {
	source := loginSource(client)
	return reserveRateBudgets(s, []rateBudget{
		{hash([]byte("auth-pair:" + action + "\x00" + adminID + "\x00" + source)), 10},
		{hash([]byte("auth-account:" + action + "\x00" + adminID)), 20},
	}, "AUTH_RATE_LIMIT", "安全校验尝试过多，请稍后再试")
}

func reserveAccountTOTPLimit(s Settings, adminID string) string {
	subj := hash([]byte("totp-account:" + adminID))
	reserveRateBudgets(s, []rateBudget{{subj, 15}}, "LOGIN_RATE_LIMIT", "两步验证尝试过多，请稍后再试")
	return subj
}

func refundLoginAttemptOne(s Settings, subjects []any) {
	if len(subjects) == 0 {
		return
	}
	_ = Attempt(func() {
		transaction(s.ControlDB, true, func(d *DB) {
			for _, subj := range subjects {
				d.Exec("DELETE FROM login_failures WHERE rowid = (SELECT rowid FROM login_failures WHERE subject=? ORDER BY attempted_at DESC LIMIT 1)", subj)
			}
		})
	})
}

func clearFailureSubjects(d *DB, subjects ...any) {
	if len(subjects) == 0 {
		return
	}
	ph := make([]string, len(subjects))
	for i := range subjects {
		ph[i] = "?"
	}
	d.Exec("DELETE FROM login_failures WHERE subject IN ("+strings.Join(ph, ",")+")", subjects...)
}
func CreateAdmin(s Settings, name, display, password string) string {
	if utf8.RuneCountInString(password) < 12 || utf8.RuneCountInString(password) > 1024 || utf8.RuneCountInString(name) < 1 || utf8.RuneCountInString(name) > 80 {
		fail("ADMIN_INVALID", "管理员密码至少需要 12 个字符")
	}
	h := passwordHash(password)
	id := identifier("adm")
	transaction(s.ControlDB, true, func(d *DB) {
		if d.One("SELECT 1 FROM admins LIMIT 1") != nil {
			fail("ADMIN_EXISTS", "管理员已经初始化", 409)
		}
		d.Exec("INSERT INTO admins(id,login_name,display_name,password_hash) VALUES (?,?,?,?)", id, name, display, h)
	})
	return id
}

// ResetAdminPassword replaces an administrator's password, ends every session
// of that account and clears the login throttle. It is a maintenance action:
// there is no HTTP route for it.
func ResetAdminPassword(s Settings, name, password string) {
	if utf8.RuneCountInString(password) < 12 || utf8.RuneCountInString(password) > 1024 {
		fail("ADMIN_INVALID", "管理员密码至少需要 12 个字符")
	}
	h := passwordHash(password)
	transaction(s.ControlDB, true, func(d *DB) {
		admin := d.One("SELECT id FROM admins WHERE login_name=?", name)
		if admin == nil {
			fail("NOT_FOUND", "管理员不存在", 404)
		}
		d.Exec("UPDATE admins SET password_hash=? WHERE id=?", h, admin["id"])
		d.Exec("DELETE FROM sessions WHERE admin_id=?", admin["id"])
		d.Exec("DELETE FROM login_failures")
		audit(d, "maintenance", "reset_password", str(admin["id"]), "维护命令重置管理员密码并结束该账号的全部会话")
	})
	invalidateSessionCacheForDB(s.ControlDB)
}

type sessionCacheKey struct {
	controlDB string
	sum       [32]byte
}

type cachedSessionEntry struct {
	adminID     string
	displayName string
	sessionExp  float64
	cacheUntil  int64
}

const (
	sessionCacheTTL        = int64(5 * time.Second)
	maxCachedSessionTokens = 512
)

var sessionAuthCache = struct {
	mu      sync.RWMutex
	gen     uint64
	entries map[sessionCacheKey]cachedSessionEntry
}{entries: map[sessionCacheKey]cachedSessionEntry{}}

func invalidateSessionToken(controlDB string, sum [32]byte) {
	sessionAuthCache.mu.Lock()
	sessionAuthCache.gen++
	delete(sessionAuthCache.entries, sessionCacheKey{controlDB: controlDB, sum: sum})
	sessionAuthCache.mu.Unlock()
}

func invalidateSessionCacheForDB(controlDB string) {
	sessionAuthCache.mu.Lock()
	sessionAuthCache.gen++
	for k := range sessionAuthCache.entries {
		if k.controlDB == controlDB {
			delete(sessionAuthCache.entries, k)
		}
	}
	sessionAuthCache.mu.Unlock()
}

// Login is the password-only entry point. Follow the same credential and
// second-factor policy as the HTTP login path; an enabled factor requires a code.
func Login(s Settings, name, password, client string) (string, M) {
	return LoginWithTOTP(&Control{Settings: s, Vault: NewVault(s.KeyFile)}, name, password, "", client)
}
func Authenticate(s Settings, t string) M {
	if t == "" || len(t) > 256 {
		fail("UNAUTHENTICATED", "请登录管理后台", 401)
	}
	var raw [256]byte
	n := copy(raw[:], t)
	sum := sha256.Sum256(raw[:n])
	cacheKey := sessionCacheKey{controlDB: s.ControlDB, sum: sum}
	nowNano := time.Now().UnixNano()
	nowUnix := float64(nowNano) / 1e9

	sessionAuthCache.mu.RLock()
	entry, ok := sessionAuthCache.entries[cacheKey]
	gen := sessionAuthCache.gen
	sessionAuthCache.mu.RUnlock()
	if ok && nowNano < entry.cacheUntil && nowUnix < entry.sessionExp {
		return M{"admin_id": entry.adminID, "display_name": entry.displayName}
	}

	tokHash := hex.EncodeToString(sum[:])
	var a M
	transaction(s.ControlDB, false, func(d *DB) {
		a = d.One("SELECT a.id,a.display_name,s.expires_at FROM sessions s JOIN admins a ON a.id=s.admin_id WHERE s.token_hash=? AND s.expires_at>? AND a.enabled=1", tokHash, nowUnix)
	})
	if a == nil {
		fail("UNAUTHENTICATED", "请重新登录", 401)
	}
	adminID := str(a["id"])
	displayName := str(a["display_name"])
	sessExp := floatVal(a["expires_at"])
	if sessExp > nowUnix {
		sessionAuthCache.mu.Lock()
		if sessionAuthCache.gen == gen {
			if len(sessionAuthCache.entries) >= maxCachedSessionTokens {
				for k, v := range sessionAuthCache.entries {
					if nowNano >= v.cacheUntil {
						delete(sessionAuthCache.entries, k)
					}
				}
				if len(sessionAuthCache.entries) >= maxCachedSessionTokens {
					sessionAuthCache.entries = map[sessionCacheKey]cachedSessionEntry{}
				}
			}
			sessionAuthCache.entries[cacheKey] = cachedSessionEntry{
				adminID:     adminID,
				displayName: displayName,
				sessionExp:  sessExp,
				cacheUntil:  nowNano + sessionCacheTTL,
			}
		}
		sessionAuthCache.mu.Unlock()
	}
	return M{"admin_id": adminID, "display_name": displayName}
}
func Logout(s Settings, t string) {
	sum := sha256.Sum256([]byte(t))
	tokHash := hex.EncodeToString(sum[:])
	transaction(s.ControlDB, true, func(d *DB) { d.Exec("DELETE FROM sessions WHERE token_hash=?", tokHash) })
	invalidateSessionToken(s.ControlDB, sum)
}
