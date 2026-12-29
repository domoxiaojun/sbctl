package sbctl

import (
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type idempLockEntry struct {
	mu   sync.Mutex
	refs int
}

type ephemeralIdempEntry struct {
	actor       string
	path        string
	payloadHash string
	response    []byte
	expiresAt   time.Time
}

type Control struct {
	Settings              Settings
	Vault                 *Vault
	Public                PublicStore
	Hub                   *AgentHub
	allowPrivateTLSDial   bool
	alertWebhookTransport http.RoundTripper
	connectionGeo         *connectionGeo
}

func NewControl(s Settings) *Control {
	h := NewAgentHub()
	registerHub(s.ControlDB, h)
	return &Control{
		Settings: s,
		Vault:    NewVault(s.KeyFile),
		Public:   s.publicStore(),
		Hub:      h,
	}
}

func (c *Control) withIdempotencyLock(actor, path, key string, fn func()) {
	if !match(`^[A-Za-z0-9_-]{16,128}$`, key) {
		fail("KEY_REQUIRED", "请求标识无效")
	}
	h := c.hub()
	lockKey := actor + "\x00" + path + "\x00" + key
	h.idempMu.Lock()
	if h.idempLocks == nil {
		h.idempLocks = map[string]*idempLockEntry{}
	}
	entry := h.idempLocks[lockKey]
	if entry == nil {
		entry = &idempLockEntry{}
		h.idempLocks[lockKey] = entry
	}
	entry.refs++
	h.idempMu.Unlock()

	entry.mu.Lock()
	defer func() {
		entry.mu.Unlock()
		h.idempMu.Lock()
		entry.refs--
		if entry.refs == 0 {
			delete(h.idempLocks, lockKey)
		}
		h.idempMu.Unlock()
	}()
	fn()
}

func (c *Control) replayEphemeral(actor, key, path string, body any) M {
	if !match(`^[A-Za-z0-9_-]{16,128}$`, key) {
		fail("KEY_REQUIRED", "请求标识无效")
	}
	h := c.hub()
	nowT := time.Now()
	cacheKey := actor + "\x00" + key
	h.idempMu.Lock()
	defer h.idempMu.Unlock()
	for k, e := range h.ephemeralIdemp {
		if !nowT.Before(e.expiresAt) {
			delete(h.ephemeralIdemp, k)
		}
	}
	entry, ok := h.ephemeralIdemp[cacheKey]
	if !ok {
		return nil
	}
	if entry.path != path || entry.payloadHash != digest(body) {
		fail("HASH_CONFLICT", "同一请求标识不能用于不同操作", 409)
	}
	return object(entry.response)
}

func (c *Control) rememberEphemeral(actor, key, path string, body, result any, ttl time.Duration) {
	if ttl <= 0 {
		ttl = 60 * time.Second
	}
	h := c.hub()
	nowT := time.Now()
	cacheKey := actor + "\x00" + key
	h.idempMu.Lock()
	defer h.idempMu.Unlock()
	if h.ephemeralIdemp == nil {
		h.ephemeralIdemp = map[string]ephemeralIdempEntry{}
	}
	for k, e := range h.ephemeralIdemp {
		if !nowT.Before(e.expiresAt) {
			delete(h.ephemeralIdemp, k)
		}
	}
	if len(h.ephemeralIdemp) >= 128 {
		var oldestKey string
		var oldestTime time.Time
		for k, e := range h.ephemeralIdemp {
			if oldestKey == "" || e.expiresAt.Before(oldestTime) {
				oldestKey = k
				oldestTime = e.expiresAt
			}
		}
		if oldestKey != "" {
			delete(h.ephemeralIdemp, oldestKey)
		}
	}
	h.ephemeralIdemp[cacheKey] = ephemeralIdempEntry{
		actor:       actor,
		path:        path,
		payloadHash: digest(body),
		response:    canonical(result),
		expiresAt:   nowT.Add(ttl),
	}
}

func (c *Control) clearEphemeralForActor(actor string) {
	h := c.hub()
	h.idempMu.Lock()
	defer h.idempMu.Unlock()
	for k, e := range h.ephemeralIdemp {
		if actor == "" || e.actor == actor {
			delete(h.ephemeralIdemp, k)
		}
	}
}
func (c *Control) Initialize() {
	c.initialize(true)
}
func (c *Control) initialize(create bool) {
	initializeDB(c.Settings.ControlDB, "control", create, c.Vault)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		checkMasterKey(d, c.Vault)
		expireStaleAgentCommands(d, timestamp())
	})
}
func (c *Control) replay(d *DB, actor, key, path string, body any) M {
	if !match(`^[A-Za-z0-9_-]{16,128}$`, key) {
		fail("KEY_REQUIRED", "请求标识无效")
	}
	r := d.One("SELECT * FROM idempotency WHERE admin_id=? AND key=?", actor, key)
	if r == nil {
		return nil
	}
	if str(r["method"]) != "POST" || str(r["path"]) != path || str(r["payload_hash"]) != digest(body) {
		fail("HASH_CONFLICT", "同一请求标识不能用于不同操作", 409)
	}
	v := str(r["response_json"])
	if strings.HasPrefix(v, "enc:") {
		return mapping(c.Vault.Decrypt(v[4:]))
	}
	return object([]byte(v))
}
func (c *Control) remember(d *DB, actor, key, path string, body, result any, status int, secret bool) {
	v := string(canonical(result))
	if secret {
		v = "enc:" + c.Vault.Encrypt(result)
	}
	d.Exec("INSERT INTO idempotency VALUES (?,?,?,?,?,?,?,?)", actor, key, "POST", path, digest(body), v, status, now())
}
func unique(in []string) []string {
	m := map[string]bool{}
	for _, s := range in {
		m[s] = true
	}
	out := []string{}
	for s := range m {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
