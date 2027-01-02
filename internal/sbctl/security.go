package sbctl

import (
	"crypto/sha256"
	"encoding/hex"
	"net/netip"
	"sbctl/internal/vault"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

func token(n int) string { return vault.Token(n) }

type Vault = vault.Vault

func CreateKey(path string)     { vault.CreateKey(path) }
func NewVault(path string) *Vault { return vault.NewVault(path) }

const (
	productionArgon2Time    = vault.ProductionArgon2Time
	productionArgon2Memory  = vault.ProductionArgon2Memory
	productionArgon2Threads = vault.ProductionArgon2Threads
)

type argon2Params = vault.Argon2Params

var activeArgon2Params = vault.DefaultArgon2Params()

func passwordHashWithParams(password string, params argon2Params) string {
	return vault.PasswordHash(password, params)
}

func passwordValidWithParams(encoded, password string, params argon2Params) bool {
	return vault.PasswordValidWithParams(encoded, password, params)
}

func passwordHash(password string) string {
	return vault.PasswordHash(password, activeArgon2Params)
}

func passwordValid(encoded, password string) bool {
	return vault.PasswordValid(encoded, password, activeArgon2Params)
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
	sessionTTLCacheTTL     = int64(30 * time.Second)
	maxCachedSessionTokens = 512

	minSessionSeconds     = 300
	defaultSessionSeconds = 90 * 24 * 3600
	maxSessionSeconds     = 365 * 24 * 3600
	sessionSecondsMetaKey = "session-seconds"
)

type cachedSessionTTL struct {
	hasOverride bool
	overrideSec int
	cacheUntil  int64
}

var sessionAuthCache = struct {
	mu      sync.RWMutex
	gen     uint64
	entries map[sessionCacheKey]cachedSessionEntry
}{entries: map[sessionCacheKey]cachedSessionEntry{}}

var sessionTTLCache = struct {
	mu      sync.RWMutex
	entries map[string]cachedSessionTTL
}{entries: map[string]cachedSessionTTL{}}

func clampSessionSeconds(sec int) int {
	if sec < minSessionSeconds {
		return defaultSessionSeconds
	}
	if sec > maxSessionSeconds {
		return maxSessionSeconds
	}
	return sec
}

func effectiveSessionSeconds(s Settings) int {
	fallback := clampSessionSeconds(s.SessionSeconds)
	if s.ControlDB == "" {
		return fallback
	}
	nowNano := time.Now().UnixNano()
	sessionTTLCache.mu.RLock()
	entry, ok := sessionTTLCache.entries[s.ControlDB]
	sessionTTLCache.mu.RUnlock()
	if ok && nowNano < entry.cacheUntil {
		if entry.hasOverride {
			return entry.overrideSec
		}
		return fallback
	}
	var hasOverride bool
	var overrideSec int
	if err := Attempt(func() {
		transaction(s.ControlDB, false, func(d *DB) {
			if raw := strings.TrimSpace(str(d.Value("SELECT value FROM meta WHERE key=?", sessionSecondsMetaKey))); raw != "" {
				if n, parseErr := strconv.Atoi(raw); parseErr == nil && n >= minSessionSeconds && n <= maxSessionSeconds {
					hasOverride = true
					overrideSec = n
				}
			}
		})
	}); err == nil {
		sessionTTLCache.mu.Lock()
		sessionTTLCache.entries[s.ControlDB] = cachedSessionTTL{
			hasOverride: hasOverride,
			overrideSec: overrideSec,
			cacheUntil:  nowNano + sessionTTLCacheTTL,
		}
		sessionTTLCache.mu.Unlock()
	}
	if hasOverride {
		return overrideSec
	}
	return fallback
}

func sessionRenewInterval(ttlSeconds int) float64 {
	ttlSeconds = clampSessionSeconds(ttlSeconds)
	tenth := float64(ttlSeconds) / 10.0
	if tenth > 12*3600 {
		return 12 * 3600
	}
	if tenth < 1 {
		return 1
	}
	return tenth
}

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
	sessionTTLCache.mu.Lock()
	delete(sessionTTLCache.entries, controlDB)
	sessionTTLCache.mu.Unlock()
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

// renewSessionIfNeeded implements throttled sliding session expiration.
// Hot requests within the renewal window only check the in-memory cache (zero DB writes).
// Once elapsed time since the previous renewal reaches sessionRenewInterval(ttl),
// the active session row is extended to now + ttl and the caller refreshes the browser cookie.
func renewSessionIfNeeded(s Settings, t string) (int, bool) {
	ttl := effectiveSessionSeconds(s)
	if t == "" || len(t) > 256 {
		return ttl, false
	}
	var raw [256]byte
	n := copy(raw[:], t)
	sum := sha256.Sum256(raw[:n])
	cacheKey := sessionCacheKey{controlDB: s.ControlDB, sum: sum}
	nowNano := time.Now().UnixNano()
	nowUnix := float64(nowNano) / 1e9
	targetExp := nowUnix + float64(ttl)
	interval := sessionRenewInterval(ttl)

	sessionAuthCache.mu.RLock()
	entry, ok := sessionAuthCache.entries[cacheKey]
	gen := sessionAuthCache.gen
	sessionAuthCache.mu.RUnlock()

	var sessExp float64
	if ok && nowNano < entry.cacheUntil && nowUnix < entry.sessionExp {
		sessExp = entry.sessionExp
		if targetExp-sessExp < interval {
			return ttl, false
		}
	}

	tokHash := hex.EncodeToString(sum[:])
	if !ok || nowNano >= entry.cacheUntil || nowUnix >= entry.sessionExp {
		var row M
		transaction(s.ControlDB, false, func(d *DB) {
			row = d.One("SELECT s.expires_at,a.id,a.display_name FROM sessions s JOIN admins a ON a.id=s.admin_id WHERE s.token_hash=? AND s.expires_at>? AND a.enabled=1", tokHash, nowUnix)
		})
		if row == nil {
			invalidateSessionToken(s.ControlDB, sum)
			fail("UNAUTHENTICATED", "请重新登录", 401)
		}
		sessExp = floatVal(row["expires_at"])
		entry = cachedSessionEntry{
			adminID:     str(row["id"]),
			displayName: str(row["display_name"]),
			sessionExp:  sessExp,
			cacheUntil:  nowNano + sessionCacheTTL,
		}
		if targetExp-sessExp < interval {
			return ttl, false
		}
	}

	var updated int64
	transaction(s.ControlDB, true, func(d *DB) {
		updated = d.Exec("UPDATE sessions SET expires_at=? WHERE token_hash=? AND expires_at>?", targetExp, tokHash, nowUnix)
	})
	if updated == 0 {
		invalidateSessionToken(s.ControlDB, sum)
		fail("UNAUTHENTICATED", "请重新登录", 401)
	}
	sessionAuthCache.mu.Lock()
	if sessionAuthCache.gen == gen {
		entry.sessionExp = targetExp
		entry.cacheUntil = nowNano + sessionCacheTTL
		sessionAuthCache.entries[cacheKey] = entry
	} else {
		delete(sessionAuthCache.entries, cacheKey)
	}
	sessionAuthCache.mu.Unlock()
	return ttl, true
}

func Logout(s Settings, t string) {
	sum := sha256.Sum256([]byte(t))
	tokHash := hex.EncodeToString(sum[:])
	transaction(s.ControlDB, true, func(d *DB) { d.Exec("DELETE FROM sessions WHERE token_hash=?", tokHash) })
	invalidateSessionToken(s.ControlDB, sum)
}
