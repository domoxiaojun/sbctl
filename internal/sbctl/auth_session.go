package sbctl

import (
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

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
	invalidateSessionCache(s.ControlDB)
}

type cachedSessionEntry struct {
	adminID     string
	displayName string
	expiresAt   float64
	cachedUntil time.Time
}

var adminSessionCache = struct {
	sync.RWMutex
	entries map[string]cachedSessionEntry
}{entries: map[string]cachedSessionEntry{}}

func invalidateSessionCache(controlDB string) {
	adminSessionCache.Lock()
	if controlDB == "" {
		clear(adminSessionCache.entries)
	} else {
		prefix := controlDB + "\x00"
		for k := range adminSessionCache.entries {
			if strings.HasPrefix(k, prefix) {
				delete(adminSessionCache.entries, k)
			}
		}
	}
	adminSessionCache.Unlock()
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
	tokHash := hash([]byte(t))
	cacheKey := s.ControlDB + "\x00" + tokHash
	nowTime := time.Now()
	nowUnix := timestamp()
	adminSessionCache.RLock()
	if entry, ok := adminSessionCache.entries[cacheKey]; ok && nowTime.Before(entry.cachedUntil) && entry.expiresAt > nowUnix {
		adminSessionCache.RUnlock()
		return M{"admin_id": entry.adminID, "display_name": entry.displayName}
	}
	adminSessionCache.RUnlock()
	var a M
	transaction(s.ControlDB, false, func(d *DB) {
		a = d.One("SELECT a.id,a.display_name,s.expires_at FROM sessions s JOIN admins a ON a.id=s.admin_id WHERE s.token_hash=? AND s.expires_at>? AND a.enabled=1", tokHash, nowUnix)
	})
	if a == nil {
		adminSessionCache.Lock()
		delete(adminSessionCache.entries, cacheKey)
		adminSessionCache.Unlock()
		fail("UNAUTHENTICATED", "请重新登录", 401)
	}
	exp := float64(0)
	if f, ok := a["expires_at"].(float64); ok {
		exp = f
	}
	adminSessionCache.Lock()
	if len(adminSessionCache.entries) >= 256 {
		clear(adminSessionCache.entries)
	}
	adminSessionCache.entries[cacheKey] = cachedSessionEntry{
		adminID:     str(a["id"]),
		displayName: str(a["display_name"]),
		expiresAt:   exp,
		cachedUntil: nowTime.Add(5 * time.Second),
	}
	adminSessionCache.Unlock()
	return M{"admin_id": a["id"], "display_name": a["display_name"]}
}
func Logout(s Settings, t string) {
	tokHash := hash([]byte(t))
	transaction(s.ControlDB, true, func(d *DB) { d.Exec("DELETE FROM sessions WHERE token_hash=?", tokHash) })
	adminSessionCache.Lock()
	delete(adminSessionCache.entries, s.ControlDB+"\x00"+tokHash)
	adminSessionCache.Unlock()
}
