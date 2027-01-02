package sbctl

import (
	"crypto/rand"
	"encoding/base64"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sbctl/internal/sqlitepool"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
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
	Pool                  *sqlitepool.Pool
	Metrics               *metricsRegistry
	allowPrivateTLSDial   bool
	alertWebhookTransport http.RoundTripper
	connectionGeo         *connectionGeo
	opsNotifyWG           *sync.WaitGroup
}

func NewControl(s Settings) *Control {
	h := NewAgentHub()
	registerHub(s.ControlDB, h)
	return &Control{
		Settings:    s,
		Vault:       NewVault(s.KeyFile),
		Public:      s.publicStore(),
		Hub:         h,
		Pool:        defaultDBPool,
		Metrics:     globalMetrics,
		opsNotifyWG: &sync.WaitGroup{},
	}
}

func (c *Control) Close() {
	if c == nil {
		return
	}
	if c.opsNotifyWG != nil {
		c.opsNotifyWG.Wait()
	}
	if c.connectionGeo != nil {
		c.connectionGeo.Close()
	}
	unregisterHub(c.Settings.ControlDB, c.Hub)
	publicAccessWriter.flushOnce()
	pool := c.Pool
	if pool == nil {
		pool = defaultDBPool
	}
	pool.Invalidate(c.Settings.ControlDB)
	pool.Invalidate(c.Settings.TrafficDB)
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
func groupNodes(d *DB, groups []string) []M {
	groups = unique(groups)
	if len(groups) == 0 {
		fail("GRANT_EMPTY", "至少选择一个节点组")
	}
	args := []any{}
	p := []string{}
	for _, s := range groups {
		args = append(args, s)
		p = append(p, "?")
	}
	q := strings.Join(p, ",")
	if len(d.Rows("SELECT id FROM groups WHERE id IN ("+q+")", args...)) != len(groups) {
		fail("GROUP_UNKNOWN", "节点组不存在")
	}
	return d.Rows("SELECT DISTINCT n.* FROM nodes n JOIN group_nodes g ON g.node_id=n.id WHERE g.group_id IN ("+q+") AND n.enabled=1 ORDER BY n.id", args...)
}
func shadowsocksUserKey(method string) string {
	if strings.HasPrefix(method, "2022-") {
		size := 32
		if strings.Contains(method, "128") {
			size = 16
		}
		buf := make([]byte, size)
		_, e := rand.Read(buf)
		check(e)
		return base64.StdEncoding.EncodeToString(buf)
	}
	return token(32)
}

func (c *Control) credential(d *DB, user string, node M, endpoint Endpoint, existing M) {
	if integer(d.Value("SELECT count(*) FROM credentials WHERE node_id=? AND revoked=0", node["id"])) >= maxNodeCredentials {
		fail("NODE_CREDENTIAL_LIMIT", "目标节点已达到有效凭据容量上限", 409)
	}
	var password string
	var u *string
	switch endpoint.Protocol {
	case "tuic":
		password = token(32)
		s := uuid.NewString()
		u = &s
	case "vless", "vmess":
		s := uuid.NewString()
		u = &s
	case "shadowsocks":
		password = shadowsocksUserKey(endpoint.Method)
	default:
		password = token(32)
	}
	if existing != nil {
		password = str(existing["password"])
		u = nullable(str(existing["uuid"]))
	}
	generation := integer(d.Value("SELECT COALESCE(MAX(generation),0)+1 FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=?", user, node["id"], endpoint.InboundID))
	cred := Credential{UserID: user, Protocol: endpoint.Protocol, CredentialID: identifier("cred"), Generation: generation, Password: password, UUID: u, InboundID: endpoint.InboundID}
	cred.Validate()
	d.Exec("INSERT INTO credentials(id,user_id,node_id,inbound_id,protocol,generation,secret_ciphertext,fingerprint) VALUES (?,?,?,?,?,?,?,?)", cred.CredentialID, user, node["id"], endpoint.InboundID, endpoint.Protocol, generation, c.Vault.Encrypt(M{"password": cred.Password, "uuid": cred.UUID}), cred.Fingerprint())
}
func operation(d *DB, kind, user, subject string, nodes []string, priority int) string {
	id := identifier("op")
	d.Exec("INSERT INTO operations VALUES (?,?,?,?,?,?,?)", id, kind, user, subject, "queued", priority, now())
	revision := integer(d.Value("SELECT revision FROM users WHERE id=?", user))
	putMeta(d, "operation-revision:"+id, str(revision))
	// Pre-snapshot unfinished operations also predate this mutation. They must
	// not be mistaken for the new intent when an upgraded worker resumes them.
	d.Exec("INSERT OR IGNORE INTO meta(key,value) SELECT 'operation-revision:'||id,? FROM operations WHERE user_id=? AND id<>? AND state NOT IN ('completed','superseded')", str(revision-1), user, id)
	for _, n := range unique(nodes) {
		d.Exec("INSERT INTO operation_targets VALUES (?,?,?,?,NULL)", id, n, "queued", "等待执行")
		d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,?,?,?)", identifier("task"), id, n, priority, "queued", timestamp())
	}
	return id
}
func operationCurrent(d *DB, op M) bool {
	revision := d.Value("SELECT value FROM meta WHERE key=?", "operation-revision:"+str(op["id"]))
	// Older operations predate revision snapshots; retain their existing goal checks.
	return revision == nil || integer(revision) == integer(d.Value("SELECT revision FROM users WHERE id=?", op["user_id"]))
}
func audit(d *DB, actor, action, target, summary string) {
	d.Exec("INSERT INTO audit(actor,action,target_id,summary,created_at) VALUES (?,?,?,?,?)", actor, action, target, summary, now())
}
func (c *Control) CreateUser(actor, key string, req CreateUser, imported M) M {
	req.Validate()
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, "/users", req); result != nil {
			return
		}
		if integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'")) >= int64(c.Settings.MaxUsers) {
			fail("USER_LIMIT", "已达到当前用户容量上限", 409)
		}
		nodeRows, wantedByNode, orderedNodeIDs := resolveSelectionTargets(d, req.GroupIDs, req.Endpoints, true)
		nodes := []M{}
		for _, nid := range orderedNodeIDs {
			if len(wantedByNode[nid]) > 0 {
				nodes = append(nodes, nodeRows[nid])
			}
		}
		if len(nodes) == 0 {
			fail("GRANT_EMPTY", "所选节点或分组没有通过当前配置验证的授权入口")
		}
		for _, n := range nodes {
			if hasMutatingNodeJob(d, str(n["id"])) {
				fail("NODE_BUSY", "所选节点正在更新管理配置，请稍后添加用户", 409)
			}
		}
		uid := identifier("usr")
		d.Exec("INSERT INTO users VALUES (?,?,?,?,?,?)", uid, req.DisplayName, req.Note, "provisioning", 1, now())
		if req.MaxOnlineIPs < 0 || req.MaxOnlineIPs > 1000 {
			fail("INVALID_REQUEST", "并发在线 IP 上限须在 0 至 1000 之间", 422)
		}
		ipAct := strings.ToLower(strings.TrimSpace(req.IPLimitAction))
		if ipAct == "" {
			ipAct = "alert"
		}
		if ipAct != "alert" && ipAct != "disable" {
			fail("INVALID_REQUEST", "超限处置策略仅支持 alert 或 disable", 422)
		}
		if req.ExpiresAt != nil || (req.QuotaLimitBytes != "" && req.QuotaLimitBytes != "0") || req.QuotaResetDay > 0 || req.MaxOnlineIPs > 0 || ipAct != "alert" {
			var expVal any
			if req.ExpiresAt != nil {
				expVal = *req.ExpiresAt
			}
			cycle := userQuotaCycleKey(time.Now(), req.QuotaResetDay)
			d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes,quota_reset_day,quota_reset_cycle,max_online_ips,ip_limit_action) VALUES (?,0,?,?,?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET expires_at=excluded.expires_at,quota_limit_bytes=excluded.quota_limit_bytes,quota_reset_day=excluded.quota_reset_day,quota_reset_cycle=excluded.quota_reset_cycle,max_online_ips=excluded.max_online_ips,ip_limit_action=excluded.ip_limit_action", uid, expVal, req.QuotaLimitBytes, req.QuotaResetDay, cycle, req.MaxOnlineIPs, ipAct)
		}
		for _, g := range unique(req.GroupIDs) {
			d.Exec("INSERT INTO grants VALUES (?,?)", uid, g)
		}
		for _, ep := range req.Endpoints {
			d.Exec("INSERT INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, ep.NodeID, ep.InboundID)
		}
		nodeIDs := []string{}
		for _, n := range nodes {
			nid := str(n["id"])
			nodeIDs = append(nodeIDs, nid)
			endpoints := sortedEndpointSlice(wantedByNode[nid])
			for _, ep := range endpoints {
				var old M
				if imported != nil {
					v := mapping(imported[nid])[ep.InboundID]
					protocolCount := 0
					for _, candidate := range endpoints {
						if candidate.Protocol == ep.Protocol {
							protocolCount++
						}
					}
					if v == nil && protocolCount == 1 {
						v = mapping(imported[nid])[ep.Protocol]
					}
					if v == nil {
						fail("IMPORT_INCOMPLETE", "导入缺少节点协议凭据")
					}
					old = mapping(v)
				}
				c.credential(d, uid, n, ep, old)
			}
		}
		t := token(48)
		d.Exec("INSERT INTO subscriptions VALUES (?,?,?,?,?,0)", uid, hash([]byte(t)), c.Vault.Encrypt(t), 1, "pending")
		if req.ExpiresAt != nil && *req.ExpiresAt != "" {
			reconcileUserExpiryAlert(d, uid, req.DisplayName, "provisioning", *req.ExpiresAt, time.Now().UTC())
		}
		id := operation(d, "create_user", uid, req.DisplayName, nodeIDs, 10)
		result = M{"operation_id": id}
		c.remember(d, actor, key, "/users", req, result, 202, false)
		audit(d, actor, "create_user", uid, "创建独立身份并提交节点授权")
	})
	c.hub().NotifyWork()
	return result
}
func disableUserCredentials(d *DB, user, displayName string) string {
	nodes := []string{}
	for _, r := range d.Rows("SELECT * FROM credentials WHERE user_id=?", user) {
		nodes = append(nodes, str(r["node_id"]))
		d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", r["node_id"], r["fingerprint"], r["id"], now())
	}
	d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE user_id=?", user)
	d.Exec("UPDATE users SET status='disabled',revision=revision+1 WHERE id=?", user)
	d.Exec("UPDATE subscriptions SET state='revoke_pending' WHERE user_id=?", user)
	return operation(d, "disable_user", user, displayName, nodes, 100)
}

func (c *Control) DisableUser(actor, key, user string, req DisableUser) M {
	req.Validate()
	path := "/users/" + user + "/disable"
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, req); result != nil {
			return
		}
		u := d.One("SELECT * FROM users WHERE id=?", user)
		if u == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		if integer(u["revision"]) != *req.Revision {
			fail("STALE_REVISION", "用户状态已变化，请刷新后重试", 409)
		}
		if str(u["status"]) == "disabled" {
			fail("ALREADY_DISABLED", "用户已经禁用", 409)
		}
		id := disableUserCredentials(d, user, str(u["display_name"]))
		result = M{"operation_id": id}
		c.remember(d, actor, key, path, req, result, 202, false)
		audit(d, actor, "disable_user", user, req.Reason)
	})
	c.RevokeSubscription(user)
	c.hub().NotifyWork()
	return result
}

func (c *Control) autoDisableUser(user, auditAction, reason string, beforeDisable func(*DB) (bool, string)) {
	disabled := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		u := d.One("SELECT * FROM users WHERE id=?", user)
		if u == nil || str(u["status"]) == "disabled" {
			return
		}
		finalReason := reason
		if beforeDisable != nil {
			ok, overrideReason := beforeDisable(d)
			if !ok {
				return
			}
			if overrideReason != "" {
				finalReason = overrideReason
			}
		}
		disableUserCredentials(d, user, str(u["display_name"]))
		audit(d, "system", auditAction, user, finalReason)
		disabled = true
	})
	if disabled {
		c.RevokeSubscription(user)
		c.hub().NotifyWork()
	}
}

func (c *Control) autoDisableExpiredUser(user, reason string) {
	c.autoDisableUser(user, "expire_user", reason, func(d *DB) (bool, string) {
		expRaw := str(d.Value("SELECT expires_at FROM user_management WHERE user_id=?", user))
		if expRaw == "" {
			return false, ""
		}
		exp, err := time.Parse(time.RFC3339Nano, expRaw)
		return err == nil && !time.Now().UTC().Before(exp), ""
	})
}

func (c *Control) autoDisableQuotaUser(user string, q UserQuotaView) {
	freshTotals, err := loadManagedUserTotals(c.Settings.TrafficDB)
	if err != nil {
		return
	}
	c.autoDisableUser(user, "quota_exceeded_user", "", func(d *DB) (bool, string) {
		limitStr := str(d.Value("SELECT COALESCE(quota_limit_bytes,'0') FROM user_management WHERE user_id=?", user))
		if limitStr == "" {
			limitStr = "0"
		}
		baselines := loadUserQuotaBaselines(d, user)
		latest := computeUserQuotaView(freshTotals[user], baselines[user], limitStr)
		if latest.State != "exceeded" {
			return false, ""
		}
		reconcileUserQuotaAlert(d, user, latest)
		return true, fmt.Sprintf("已用流量 %s 达到或超过配额上限 %s，系统自动禁用并吊销订阅", formatQuotaBytes(latest.Used), formatQuotaBytes(latest.Limit))
	})
}
func (c *Control) RevokeSubscription(user string) {
	err := Attempt(func() {
		unlock := c.Public.Lock()
		defer unlock()
		batch := c.Public.NewIndexBatch()
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			r := d.One("SELECT s.token_hash,s.publish_revision,s.generation,u.status FROM subscriptions s JOIN users u ON s.user_id=u.id WHERE user_id=?", user)
			if r != nil && str(r["status"]) == "disabled" {
				c.withdrawPublicationWithBatch(d, user, r, batch.CurrentEntry(str(r["token_hash"])), batch)
				d.Exec("UPDATE subscriptions SET state='revoked' WHERE user_id=?", user)
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+user)
			}
			batch.Commit()
		})
	})
	if err != nil {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			alert(d, "subscription:"+user, "订阅撤销待重试", "用户已禁用，公开订阅索引更新失败，等待重试", "high", nil)
		})
	} else {
		c.hub().invalidatePublish(user)
	}
}
const userExpiryWarningWindow = 72 * time.Hour

func reconcileUserExpiryAlert(d *DB, userID, displayName, status, expiresAtRaw string, nowTime time.Time) {
	dedupeKey := "user-expiry:" + userID
	if status == "disabled" || strings.TrimSpace(expiresAtRaw) == "" {
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=? AND state<>'resolved'", dedupeKey)
		return
	}
	exp, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(expiresAtRaw))
	if err != nil {
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=? AND state<>'resolved'", dedupeKey)
		return
	}
	remaining := exp.Sub(nowTime.UTC())
	if remaining <= 0 || remaining > userExpiryWarningWindow {
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=? AND state<>'resolved'", dedupeKey)
		return
	}
	hours := int(remaining.Hours())
	var remLabel string
	if hours >= 24 {
		remLabel = fmt.Sprintf("约 %d 天 %d 小时", hours/24, hours%24)
	} else if hours >= 1 {
		remLabel = fmt.Sprintf("约 %d 小时", hours)
	} else {
		remLabel = "不足 1 小时"
	}
	name := strings.TrimSpace(displayName)
	if name == "" {
		name = userID
	}
	alert(d, dedupeKey, "用户账号即将到期", fmt.Sprintf("用户「%s」将在 %s后到期（%s），请提前续期以免自动停用", name, remLabel, exp.In(trafficZone).Format("2006-01-02 15:04 UTC+8")), "medium", nil)
}

// tryAutoReenableUserTx re-enables a disabled, non-archived user inside an
// active control write transaction while c.Public.Lock() is held. Returns
// (operationID, true) when re-enabled, or ("", false) when not eligible.
func (c *Control) tryAutoReenableUserTx(d *DB, actor, user, reason string, rawTotals map[string]rawManagedTraffic, totalsErr error) (string, bool) {
	u := d.One("SELECT * FROM users WHERE id=?", user)
	if u == nil || str(u["status"]) != "disabled" {
		return "", false
	}
	mgmt := userManagement(d, user)
	if mgmt["archived_at"] != nil {
		return "", false
	}
	if expRaw := str(mgmt["expires_at"]); expRaw != "" {
		if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil && !time.Now().UTC().Before(exp) {
			return "", false
		}
	}
	quotaLimit := strings.TrimSpace(str(mgmt["quota_limit_bytes"]))
	if quotaLimit != "" && quotaLimit != "0" {
		if totalsErr != nil {
			return "", false
		}
		base := loadUserQuotaBaselines(d, user)[user]
		q := computeUserQuotaView(rawTotals[user], base, quotaLimit)
		if q.State == "exceeded" {
			return "", false
		}
		reconcileUserQuotaAlert(d, user, q)
	}
	if integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'")) >= int64(c.Settings.MaxUsers) {
		return "", false
	}
	var nodeRows map[string]M
	var wantedByNode map[string]map[string]Endpoint
	var orderedNodeIDs []string
	if err := Attempt(func() { nodeRows, wantedByNode, orderedNodeIDs = resolveUserSavedTargets(d, user, false) }); err != nil || len(orderedNodeIDs) == 0 {
		return "", false
	}
	for _, nid := range orderedNodeIDs {
		if hasMutatingNodeJob(d, nid) {
			return "", false
		}
	}
	sub := d.One("SELECT token_hash,generation,publish_revision FROM subscriptions WHERE user_id=?", user)
	oldToken := str(sub["token_hash"])
	if oldToken == "" {
		return "", false
	}
	if err := Attempt(func() { c.withdrawPublication(d, user, sub, mapping(c.Public.Current()[oldToken])) }); err != nil {
		return "", false
	}
	for _, r := range d.Rows("SELECT * FROM credentials WHERE user_id=?", user) {
		d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", r["node_id"], r["fingerprint"], r["id"], now())
	}
	d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE user_id=?", user)
	nodeIDs := make([]string, 0, len(orderedNodeIDs))
	for _, nid := range orderedNodeIDs {
		n := nodeRows[nid]
		nodeIDs = append(nodeIDs, nid)
		for _, ep := range sortedEndpointSlice(wantedByNode[nid]) {
			c.credential(d, user, n, ep, nil)
		}
	}
	t := token(48)
	d.Exec("UPDATE subscriptions SET token_hash=?,token_ciphertext=?,generation=generation+1,state='pending' WHERE user_id=?", hash([]byte(t)), c.Vault.Encrypt(t), user)
	d.Exec("UPDATE users SET status='provisioning',revision=revision+1 WHERE id=?", user)
	d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+user)
	reconcileUserExpiryAlert(d, user, str(u["display_name"]), "provisioning", str(mgmt["expires_at"]), time.Now())
	opID := operation(d, "enable_user", user, str(u["display_name"]), nodeIDs, 10)
	audit(d, actor, "enable_user", user, reason)
	return opID, true
}

func (c *Control) EnableUser(actor, key, user string, req EnableUser) M {
	req.Validate()
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	path := "/users/" + user + "/enable"
	var result M
	// Use the same lock order as publication. Remove the old public entry before
	// committing a new token, so a crash can never make the old link live again.
	unlock := c.Public.Lock()
	defer unlock()
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, req); result != nil {
			return
		}
		u := d.One("SELECT * FROM users WHERE id=?", user)
		if u == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		if integer(u["revision"]) != *req.Revision {
			fail("STALE_REVISION", "用户状态已变化，请刷新后重试", 409)
		}
		mgmt := userManagement(d, user)
		if mgmt["archived_at"] != nil {
			fail("USER_ARCHIVED", "请先恢复归档用户，再重新启用", 409)
		}
		if mgmt["expires_at"] != nil && str(mgmt["expires_at"]) != "" {
			if exp, err := time.Parse(time.RFC3339Nano, str(mgmt["expires_at"])); err == nil && !time.Now().UTC().Before(exp) {
				fail("USER_EXPIRED", "用户有效期已届满，请先修改或清空到期时间再重新启用", 409)
			}
		}
		quotaLimit := strings.TrimSpace(str(mgmt["quota_limit_bytes"]))
		if totalsErr != nil && quotaLimit != "" && quotaLimit != "0" {
			fail("TRAFFIC_UNAVAILABLE", "流量统计库暂不可用，无法校验用户配额状态，请稍后重试", 503)
		}
		if totalsErr == nil {
			base := loadUserQuotaBaselines(d, user)[user]
			q := computeUserQuotaView(rawTotals[user], base, quotaLimit)
			if q.State == "exceeded" {
				fail("USER_QUOTA_EXCEEDED", "用户流量配额已用尽，请先重置已用流量或提高配额上限后再重新启用", 409)
			}
			reconcileUserQuotaAlert(d, user, q)
		}
		if u["status"] != "disabled" {
			fail("NOT_DISABLED", "只能重新启用已禁用的用户", 409)
		}
		if integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'")) >= int64(c.Settings.MaxUsers) {
			fail("USER_LIMIT", "已达到当前用户容量上限", 409)
		}
		nodeRows, wantedByNode, orderedNodeIDs := resolveUserSavedTargets(d, user, false)
		for _, nid := range orderedNodeIDs {
			if hasMutatingNodeJob(d, nid) {
				fail("NODE_BUSY", "所选节点正在更新管理配置，请稍后重新启用", 409)
			}
		}
		// A disabled identity must never regain any previous credential, including
		// when a node has not yet acknowledged the preceding revocation.
		for _, r := range d.Rows("SELECT * FROM credentials WHERE user_id=?", user) {
			d.Exec("INSERT OR IGNORE INTO revocations VALUES (?,?,?,?)", r["node_id"], r["fingerprint"], r["id"], now())
		}
		d.Exec("UPDATE credentials SET revoked=1,verified_revision=NULL WHERE user_id=?", user)
		nodeIDs := []string{}
		for _, nid := range orderedNodeIDs {
			n := nodeRows[nid]
			nodeIDs = append(nodeIDs, nid)
			for _, ep := range sortedEndpointSlice(wantedByNode[nid]) {
				c.credential(d, user, n, ep, nil)
			}
		}
		sub := d.One("SELECT token_hash,generation,publish_revision FROM subscriptions WHERE user_id=?", user)
		oldToken := str(sub["token_hash"])
		if oldToken == "" {
			fail("SUBSCRIPTION_MISSING", "用户订阅记录缺失，需维护处理", 409)
		}
		if err := Attempt(func() { c.withdrawPublication(d, user, sub, mapping(c.Public.Current()[oldToken])) }); err != nil {
			fail("SUBSCRIPTION_REVOKE_PENDING", "旧订阅链接暂时无法吊销，重新启用未提交，请稍后重试", 409)
		}
		t := token(48)
		d.Exec("UPDATE subscriptions SET token_hash=?,token_ciphertext=?,generation=generation+1,state='pending' WHERE user_id=?", hash([]byte(t)), c.Vault.Encrypt(t), user)
		d.Exec("UPDATE users SET status='provisioning',revision=revision+1 WHERE id=?", user)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+user)
		reconcileUserExpiryAlert(d, user, str(u["display_name"]), "provisioning", str(mgmt["expires_at"]), time.Now().UTC())
		id := operation(d, "enable_user", user, str(u["display_name"]), nodeIDs, 10)
		result = M{"operation_id": id}
		c.remember(d, actor, key, path, req, result, 202, false)
		audit(d, actor, "enable_user", user, req.Reason)
	})
	c.hub().invalidatePublish(user)
	c.hub().NotifyWork()
	return result
}
func alert(d *DB, key, title, description, severity string, node any) {
	d.Exec("INSERT INTO alerts(id,dedupe_key,title,description,severity,state,node_id,created_at) VALUES (?,?,?,?,?,'open',?,?) ON CONFLICT(dedupe_key) DO UPDATE SET title=excluded.title,description=excluded.description,severity=excluded.severity,state=CASE WHEN alerts.state='resolved' OR alerts.severity<>excluded.severity THEN 'open' ELSE alerts.state END", identifier("alert"), key, title, description, severity, node, now())
	notifyAlertWebhook(d.Path(), false)
}
func (c *Control) SubscriptionLink(actor, key, user string) M {
	var result M
	path := "/users/" + user + "/subscription-link"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		r := d.One("SELECT s.*,u.status FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE user_id=?", user)
		if r == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		if str(r["state"]) != "published" || str(r["status"]) != "active" {
			fail("NOT_READY", "订阅尚未发布或已撤销", 409)
		}
		t := str(c.Vault.Decrypt(str(r["token_ciphertext"])))
		base := c.Settings.PublicBaseURL + "/s/" + t + "/"
		if result = c.replay(d, actor, key, path, M{}); result != nil {
			if str(result["url"]) != base+"surge.conf" {
				fail("LINK_EXPIRED", "该请求对应的订阅链接已吊销，请重新获取", 409)
			}
			return
		}
		result = M{
			"url":                 base + "surge.conf",
			"surge_profile_url":   base + "surge-profile.conf",
			"adaptive_url":        strings.TrimSuffix(base, "/"),
			"mihomo_url":          base + "mihomo.yaml",
			"clash_url":           base + "clash.yaml",
			"proxies_url":         base + "proxies.yaml",
			"singbox_url":         base + "sing-box.json",
			"singbox_profile_url": base + "sing-box-profile.json",
			"v2ray_url":           base + "v2ray.txt",
			"portal_url":          base + "portal",
		}
		var nodes []M
		_ = Attempt(func() {
			rawV2ray := c.Public.Read(t, "v2ray.txt")
			nodes = extractSubscriptionNodeURIs(rawV2ray)
		})
		if len(nodes) > 0 {
			result["nodes"] = nodes
		}
		c.remember(d, actor, key, path, M{}, result, 200, true)
		audit(d, actor, "subscription_link", user, "管理员显式获取订阅链接")
	})
	return result
}
func (c *Control) FindRequest(actor, key string) M {
	var r M
	transaction(c.Settings.ControlDB, false, func(d *DB) { r = d.One("SELECT response_json FROM idempotency WHERE admin_id=? AND key=?", actor, key) })
	if r == nil || strings.HasPrefix(str(r["response_json"]), "enc:") {
		fail("NOT_FOUND", "没有找到对应操作", 404)
	}
	result := object([]byte(str(r["response_json"])))
	if result["operation_id"] == nil {
		fail("NOT_FOUND", "请求没有异步操作", 404)
	}
	return result
}
func (c *Control) Acknowledge(actor, key, id string) M {
	var result M
	path := "/alerts/" + id + "/ack"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, M{}); result != nil {
			return
		}
		result = d.One("SELECT id,title,description,severity,state,node_id,created_at FROM alerts WHERE id=?", id)
		if result == nil {
			fail("NOT_FOUND", "告警不存在", 404)
		}
		if str(result["state"]) == "open" {
			d.Exec("UPDATE alerts SET state='acknowledged',ack_by=? WHERE id=?", actor, id)
			result["state"] = "acknowledged"
		}
		c.remember(d, actor, key, path, M{}, result, 200, false)
		audit(d, actor, "acknowledge", id, "确认告警；未更改故障状态")
	})
	return result
}

type AckAlertsBatchInput struct {
	AlertIDs []string `json:"alert_ids"`
	AckAll   bool     `json:"ack_all"`
	Reason   string   `json:"reason"`
}

func (a *AckAlertsBatchInput) Validate() {
	a.Reason = strings.TrimSpace(a.Reason)
	if len(a.Reason) > 256 {
		fail("INVALID_REQUEST", "批量确认原因长度不能超过 256 个字符", 422)
	}
	if a.AckAll {
		a.AlertIDs = nil
		return
	}
	if len(a.AlertIDs) < 1 || len(a.AlertIDs) > 200 {
		fail("INVALID_REQUEST", "请至少选择 1 条且不超过 200 条告警进行批量确认", 422)
	}
	for i := range a.AlertIDs {
		a.AlertIDs[i] = strings.TrimSpace(a.AlertIDs[i])
		validIdentity(a.AlertIDs[i])
	}
	a.AlertIDs = unique(a.AlertIDs)
}

func (c *Control) AcknowledgeBatch(actor, key string, req AckAlertsBatchInput) M {
	req.Validate()
	path := "/alerts/ack-batch"
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, req); result != nil {
			return
		}
		var acked int64
		if req.AckAll {
			acked = d.Exec("UPDATE alerts SET state='acknowledged',ack_by=? WHERE state='open'", actor)
		} else {
			for _, id := range req.AlertIDs {
				acked += d.Exec("UPDATE alerts SET state='acknowledged',ack_by=? WHERE id=? AND state='open'", actor, id)
			}
		}
		summary := req.Reason
		if summary == "" {
			if req.AckAll {
				summary = fmt.Sprintf("一键批量确认全部 %d 条未处理告警", acked)
			} else {
				summary = fmt.Sprintf("批量确认 %d 条未处理告警", acked)
			}
		}
		result = M{"acknowledged": acked}
		c.remember(d, actor, key, path, req, result, 200, false)
		audit(d, actor, "acknowledge_batch", "alerts", summary)
	})
	return result
}
func (c *Control) Register(v M) {
	id := str(v["id"])
	validIdentity(id)
	link := parseConnection(v["connection"])
	eps := decodeEndpoints(v["endpoints"])
	if !hashRE.MatchString(str(v["template_hash"])) || !match(`^sha256:[a-f0-9]{64}$`, str(v["image_digest"])) {
		fail("NODE_BUILD", "模板或镜像摘要无效")
	}
	g := str(v["group_id"])
	if g == "" {
		g = "grp_pilot"
	}
	validIdentity(g)
	gn := str(v["group_name"])
	if gn == "" {
		gn = "试点"
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=?", id) != nil {
			fail("NODE_EXISTS", "节点已登记，拒绝覆盖")
		}
		if d.One("SELECT 1 FROM nodes WHERE management_address=?", link.Address) != nil {
			fail("NODE_EXISTS", "该管理地址已绑定其他节点", 409)
		}
		publicHost := str(v["public_host"])
		if publicHost == "" && len(eps) > 0 {
			publicHost = eps[0].Server
		}
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)", id, str(v["name"]), str(v["region"]), str(v["location"]), link.Address, publicHost, string(canonical(link)), string(canonical(eps)), v["template_hash"], v["image_digest"], now())
		d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", g, gn)
		d.Exec("INSERT INTO group_nodes VALUES (?,?)", g, id)
	})
	c.hub().invalidateAgentAuth(id)
	c.invalidateAgentAllowlist()
	NewWorker(c, nil).ExportInventory()
}

func (c *Control) RetryOperation(actor, key, opID string) M {
	validIdentity(opID)
	path := "/operations/" + opID + "/retry"
	var out M
	var userID string
	var userDisabled bool
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, M{}); out != nil {
			replayed = true
			return
		}
		op := d.One("SELECT * FROM operations WHERE id=?", opID)
		if op == nil {
			fail("NOT_FOUND", "变更任务不存在", 404)
		}
		state := str(op["state"])
		if state == "completed" || state == "superseded" {
			fail("OP_ALREADY_FINISHED", "该任务已结束，无需重新下发", 409)
		}
		userID = str(op["user_id"])
		if userID != "" {
			userDisabled = str(d.Value("SELECT status FROM users WHERE id=?", userID)) == "disabled"
		}
		ts := timestamp()
		targets := d.Rows("SELECT node_id,state FROM operation_targets WHERE operation_id=? AND state NOT IN ('verified','superseded') ORDER BY node_id", opID)
		retried := 0
		for _, t := range targets {
			nid := str(t["node_id"])
			changed := d.Exec("UPDATE outbox SET state='queued',next_attempt_at=?,lease_owner=NULL,lease_until=0,claim_generation=claim_generation+1 WHERE operation_id=? AND node_id=? AND state<>'done'", ts, opID, nid)
			if changed == 0 {
				d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,?,'queued',?)", identifier("task"), opID, nid, integer(op["priority"]), ts)
			}
			d.Exec("UPDATE operation_targets SET state='queued',message='管理员手动触发立即重推' WHERE operation_id=? AND node_id=?", opID, nid)
			retried++
		}
		if retried > 0 {
			d.Exec("UPDATE operations SET state='queued' WHERE id=?", opID)
		}
		out = M{
			"operation_id":           opID,
			"retried_targets":        retried,
			"subscription_refreshed": userID != "",
		}
		c.remember(d, actor, key, path, M{}, out, 200, false)
		audit(d, actor, "retry_operation", opID, fmt.Sprintf("手动立即重推未完成变更任务（目标节点 %d 台）", retried))
	})
	if !replayed {
		if userID != "" {
			if userDisabled {
				c.RevokeSubscription(userID)
			} else {
				c.RefreshSubscription(userID)
			}
		}
		c.hub().NotifyWork()
	}
	return out
}
func (c *Control) Doctor() M {
	r := M{"language": "go", "version": Version}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		counts := M{}
		for _, t := range []string{"nodes", "users", "operations"} {
			counts[t] = d.Value("SELECT count(*) FROM " + t)
		}
		r["counts"] = counts
		r["alert_webhook"] = d.One("SELECT count(*) AS pending, count(NULLIF(last_error,'')) AS retrying, min(occurred_at) AS oldest_event_unix FROM alert_webhook_events")
		r["sqlite"] = d.Value("SELECT sqlite_version()")
		r["journal"] = d.Value("PRAGMA journal_mode")
	})
	return r
}

func (c *Control) Readiness() (bool, M) {
	checks := M{}
	ready := true
	if err := Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			requireControllerDB(d, "control")
		})
	}); err != nil {
		ready = false
		checks["control_db"] = "error:" + PublicFault(err).Code
	} else {
		checks["control_db"] = "ok"
	}
	if err := Attempt(func() {
		transaction(c.Settings.TrafficDB, false, func(d *DB) {
			requireControllerDB(d, "traffic")
		})
	}); err != nil {
		ready = false
		checks["traffic_db"] = "error:" + PublicFault(err).Code
	} else {
		checks["traffic_db"] = "ok"
	}
	running, alive, lastBeat, uptimeSecs := c.hub().workerStatus()
	if running && !alive {
		ready = false
		checks["worker"] = "stale"
	} else if running {
		checks["worker"] = "ok"
	} else {
		checks["worker"] = "disabled"
	}
	status := "ready"
	if !ready {
		status = "degraded"
	}
	out := M{
		"status":         status,
		"version":        Version,
		"uptime_seconds": uptimeSecs,
		"worker_alive":   alive,
		"checks":         checks,
	}
	if lastBeat != "" {
		out["worker_last_beat"] = lastBeat
	}
	return ready, out
}

func fileSizeBytes(path string) int64 {
	if path == "" {
		return 0
	}
	var total int64
	for _, p := range []string{path, path + "-wal"} {
		if st, err := os.Stat(p); err == nil {
			total += st.Size()
		}
	}
	return total
}

func (c *Control) SystemHealth() M {
	doc := c.Doctor()
	running, alive, lastBeat, uptimeSecs := c.hub().workerStatus()
	var totalNodes, onlineAgents, offlineAgents, openAlerts int64
	cutoff := time.Now().Add(-agentHeartbeatTimeoutSecs * time.Second)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		nodes := d.Rows("SELECT n.id,COALESCE(a.state,'') AS agent_raw_state,a.last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id")
		totalNodes = int64(len(nodes))
		for _, n := range nodes {
			if str(n["agent_raw_state"]) == "" {
				continue
			}
			online := false
			if str(n["last_seen"]) != "" {
				_ = Attempt(func() { online = !stamp(str(n["last_seen"])).Before(cutoff) })
			}
			if online {
				onlineAgents++
			} else {
				offlineAgents++
			}
		}
		openAlerts = integer(d.Value("SELECT count(*) FROM alerts WHERE state='open'"))
	})
	wh := mapping(doc["alert_webhook"])
	configured := strings.TrimSpace(c.Settings.AlertWebhookURL) != ""
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cfg, _ := c.effectiveAlertWebhookConfig(d)
			configured = cfg.Enabled && strings.TrimSpace(cfg.URL) != ""
		})
	})
	wh["configured"] = configured
	backups := listControllerBackups(c.Settings.backupDir(), c.Vault)
	var backupTotalBytes int64
	for _, b := range backups {
		backupTotalBytes += integer(b["size_bytes"])
	}
	var trafficConnCount int64
	retentionDays := c.effectiveConnectionRetentionDays()
	if exists(c.Settings.TrafficDB) {
		_ = Attempt(func() {
			transaction(c.Settings.TrafficDB, false, func(d *DB) {
				trafficConnCount = integer(d.Value("SELECT count(*) FROM connections"))
			})
		})
	}
	out := M{
		"version":        Version,
		"sqlite":         str(doc["sqlite"]),
		"journal":        str(doc["journal"]),
		"uptime_seconds": uptimeSecs,
		"worker_running": running,
		"worker_alive":   alive,
		"counts":         doc["counts"],
		"storage": M{
			"control_db_bytes":          fileSizeBytes(c.Settings.ControlDB),
			"traffic_db_bytes":          fileSizeBytes(c.Settings.TrafficDB),
			"traffic_connections_count": trafficConnCount,
			"connection_retention_days": retentionDays,
			"backup_total_bytes":        backupTotalBytes,
		},
		"agents": M{
			"total":        totalNodes,
			"online":       onlineAgents,
			"offline":      offlineAgents,
			"unregistered": max(int64(0), totalNodes-onlineAgents-offlineAgents),
		},
		"open_alerts":   openAlerts,
		"alert_webhook": wh,
		"backup_dir":    c.Settings.backupDir(),
		"backups":       backups,
		"backup_policy": c.BackupPolicy(),
		"operational":   c.operationalHealth(time.Now()),
	}
	if lastBeat != "" {
		out["worker_last_beat"] = lastBeat
	}
	return out
}

func (c *Control) TriggerBackup(actor, key string) M {
	path := "/system/backup"
	reqBody := M{"action": "backup"}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
		})
		if out != nil {
			return
		}
		keep := c.effectiveBackupPolicy().KeepCount
		dir := controllerBackup(c.Settings, c.Settings.backupDir(), keep)
		backups := listControllerBackups(c.Settings.backupDir(), c.Vault)
		out = M{
			"directory":  dir,
			"created_at": now(),
			"backups":    backups,
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, reqBody, out, 201, false)
			audit(d, actor, "controller_backup", "controller", "在控制台创建主控一致性备份 "+filepath.Base(dir))
		})
		c.pushBackupToRemoteAsync(filepath.Base(dir))
	})
	return out
}

func (c *Control) effectiveConnectionRetentionDays() int {
	days := c.Settings.connectionRetentionDays()
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			if v := integer(d.Value("SELECT value FROM meta WHERE key='connection-retention-days'")); v >= 7 && v <= 365 {
				days = int(v)
			}
		})
	})
	return days
}

func (c *Control) UpdateStorageRetention(actor, key string, days int) M {
	if days < 7 || days > 365 {
		fail("INVALID_REQUEST", "连接明细留存天数须在 7 至 365 天之间", 422)
	}
	path := "/system/storage/retention"
	reqBody := M{"connection_retention_days": days}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
		})
		if out != nil {
			return
		}
		beforeTraffic := fileSizeBytes(c.Settings.TrafficDB)
		var deleted int64
		t := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
		if exists(t.Path) {
			t.setConnectionRetention(days)
			deleted = t.pruneConnectionHistoryWithCapCount(days, c.Settings.maxConnectionRows(), time.Now())
		}
		incrementalVacuum(c.Settings.ControlDB, 2048)
		out = M{
			"connection_retention_days": days,
			"deleted_connections":       deleted,
			"traffic_db_bytes_before":   beforeTraffic,
			"traffic_db_bytes_after":    fileSizeBytes(c.Settings.TrafficDB),
			"control_db_bytes_after":    fileSizeBytes(c.Settings.ControlDB),
			"compacted_at":              now(),
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			putMeta(d, "connection-retention-days", fmt.Sprint(days))
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "update_storage_retention", "controller", fmt.Sprintf("调整连接明细留存期为 %d 天，已清理 %d 条过期记录", days, deleted))
		})
	})
	return out
}

func (c *Control) CompactStorage(actor, key string) M {
	path := "/system/storage/compact"
	reqBody := M{"action": "compact"}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
		})
		if out != nil {
			return
		}
		days := c.effectiveConnectionRetentionDays()
		beforeTraffic := fileSizeBytes(c.Settings.TrafficDB)
		var deleted int64
		t := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
		if exists(t.Path) {
			deleted = t.pruneConnectionHistoryWithCapCount(days, c.Settings.maxConnectionRows(), time.Now())
		}
		incrementalVacuum(c.Settings.ControlDB, 2048)
		out = M{
			"connection_retention_days": days,
			"deleted_connections":       deleted,
			"traffic_db_bytes_before":   beforeTraffic,
			"traffic_db_bytes_after":    fileSizeBytes(c.Settings.TrafficDB),
			"control_db_bytes_after":    fileSizeBytes(c.Settings.ControlDB),
			"compacted_at":              now(),
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "compact_storage", "controller", fmt.Sprintf("执行数据库空间压缩与过期连接清理（清理 %d 条记录）", deleted))
		})
	})
	return out
}
