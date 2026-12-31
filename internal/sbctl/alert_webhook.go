package sbctl

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const alertWebhookMetaKey = "alert-webhook-config"

type alertWebhookConfig struct {
	Enabled   bool   `json:"enabled"`
	URL       string `json:"url"`
	Format    string `json:"format"`
	ChatID    string `json:"chat_id"`
	Secret    string `json:"secret"`
	UpdatedAt string `json:"updated_at,omitempty"`
}

type NotificationSettingsInput struct {
	Enabled                 *bool                         `json:"enabled,omitempty"`
	Format                  string                        `json:"format,omitempty"`
	URL                     string                        `json:"url,omitempty"`
	BotToken                string                        `json:"bot_token,omitempty"`
	ClearURL                bool                          `json:"clear_url,omitempty"`
	ChatID                  *string                       `json:"chat_id,omitempty"`
	Secret                  string                        `json:"secret,omitempty"`
	ClearSecret             bool                          `json:"clear_secret,omitempty"`
	SubscriptionNaming      string                        `json:"subscription_naming,omitempty"`
	SubscriptionRulePreset  string                        `json:"subscription_rule_preset,omitempty"`
	SubscriptionCustomRules *string                       `json:"subscription_custom_rules,omitempty"`
	SubscriptionNodeOrder   string                        `json:"subscription_node_order,omitempty"`
	NotifyEvents            *NotificationEventPreferences `json:"notify_events,omitempty"`
	DigestHour              *int                          `json:"digest_hour,omitempty"`
	DigestTimezone          string                        `json:"digest_timezone,omitempty"`
	TelegramBotEnabled      *bool                         `json:"telegram_bot_enabled,omitempty"`
}

type alertWebhook struct {
	ctrl       *Control
	dbPath     string
	url        string
	format     string
	chatID     string
	secret     string
	route      string
	client     http.Client
	cfgVersion uint64
	wakeCh     chan struct{}
}

var alertWebhookRegistry = struct {
	sync.Mutex
	configGen map[string]*atomic.Uint64
	wakers    map[string][]chan struct{}
}{
	configGen: map[string]*atomic.Uint64{},
	wakers:    map[string][]chan struct{}{},
}

func notifyAlertWebhook(dbPath string, configChanged bool) {
	if dbPath == "" {
		return
	}
	alertWebhookRegistry.Lock()
	if configChanged {
		gen := alertWebhookRegistry.configGen[dbPath]
		if gen == nil {
			gen = &atomic.Uint64{}
			alertWebhookRegistry.configGen[dbPath] = gen
		}
		gen.Add(1)
	}
	wakers := append([]chan struct{}{}, alertWebhookRegistry.wakers[dbPath]...)
	alertWebhookRegistry.Unlock()
	for _, ch := range wakers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

func currentAlertWebhookConfigGen(dbPath string) uint64 {
	alertWebhookRegistry.Lock()
	gen := alertWebhookRegistry.configGen[dbPath]
	if gen == nil {
		gen = &atomic.Uint64{}
		gen.Store(1)
		alertWebhookRegistry.configGen[dbPath] = gen
	}
	alertWebhookRegistry.Unlock()
	return gen.Load()
}

func alertWebhookRouteHash(urlStr, format, chatID string) string {
	urlStr = strings.TrimSpace(urlStr)
	if urlStr == "" {
		return ""
	}
	routeSource := urlStr
	if format != "" && format != "json" {
		routeSource += "|" + format + "|" + chatID
	}
	return hash([]byte(routeSource))
}

func newAlertWebhookClient(customTransport http.RoundTripper) http.Client {
	transport := customTransport
	if transport == nil {
		dialer := newPublicOnlyDialer(5*time.Second, "禁止向本机或内网保留地址投递告警 Webhook")
		transport = &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 5 * time.Second,
		}
	}
	return http.Client{
		Timeout:       5 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func newAlertWebhook(s Settings) *alertWebhook {
	hook := &alertWebhook{
		dbPath: s.ControlDB,
		url:    s.AlertWebhookURL,
		format: s.AlertWebhookFormat,
		chatID: s.AlertWebhookChatID,
		secret: s.AlertWebhookSecret,
		route:  alertWebhookRouteHash(s.AlertWebhookURL, s.AlertWebhookFormat, s.AlertWebhookChatID),
		client: newAlertWebhookClient(nil),
		wakeCh: make(chan struct{}, 1),
	}
	return hook
}

func newControlAlertWebhook(c *Control) *alertWebhook {
	hook := newAlertWebhook(c.Settings)
	hook.ctrl = c
	if c.alertWebhookTransport != nil {
		hook.client = newAlertWebhookClient(c.alertWebhookTransport)
	}
	_ = Attempt(hook.reloadConfig)
	return hook
}

func (h *alertWebhook) reloadConfig() {
	if h.ctrl == nil {
		return
	}
	gen := currentAlertWebhookConfigGen(h.dbPath)
	if h.cfgVersion == gen && gen != 0 {
		return
	}
	var cfg alertWebhookConfig
	transaction(h.dbPath, false, func(d *DB) {
		cfg, _ = h.ctrl.effectiveAlertWebhookConfig(d)
	})
	h.cfgVersion = gen
	if !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" {
		h.url, h.format, h.chatID, h.secret, h.route = "", "", "", "", ""
		return
	}
	h.url = cfg.URL
	h.format = cfg.Format
	h.chatID = cfg.ChatID
	h.secret = cfg.Secret
	h.route = alertWebhookRouteHash(cfg.URL, cfg.Format, cfg.ChatID)
}

func maskWebhookURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return "••••••"
	}
	path := u.Path
	if path == "" || path == "/" {
		return u.Scheme + "://" + u.Host + path
	}
	if strings.HasPrefix(path, "/bot") {
		if idx := strings.Index(path[4:], "/"); idx >= 0 {
			return u.Scheme + "://" + u.Host + "/bot••••••" + path[4+idx:]
		}
		return u.Scheme + "://" + u.Host + "/bot••••••"
	}
	return u.Scheme + "://" + u.Host + "/••••••"
}

func (c *Control) effectiveAlertWebhookConfig(d *DB) (alertWebhookConfig, string) {
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", alertWebhookMetaKey)); raw != "" {
		if strings.HasPrefix(raw, "enc:") {
			dec := mapping(c.Vault.Decrypt(raw[4:]))
			cfg := alertWebhookConfig{
				Enabled:   boolean(dec["enabled"]),
				URL:       str(dec["url"]),
				Format:    str(dec["format"]),
				ChatID:    str(dec["chat_id"]),
				Secret:    str(dec["secret"]),
				UpdatedAt: str(dec["updated_at"]),
			}
			if cfg.Format == "" {
				cfg.Format = "json"
			}
			return cfg, "panel"
		}
	}
	if strings.TrimSpace(c.Settings.AlertWebhookURL) != "" {
		fmtName := strings.TrimSpace(c.Settings.AlertWebhookFormat)
		if fmtName == "" {
			fmtName = "json"
		}
		return alertWebhookConfig{
			Enabled: true,
			URL:     strings.TrimSpace(c.Settings.AlertWebhookURL),
			Format:  fmtName,
			ChatID:  strings.TrimSpace(c.Settings.AlertWebhookChatID),
			Secret:  c.Settings.AlertWebhookSecret,
		}, "config"
	}
	return alertWebhookConfig{Enabled: false, Format: "json"}, "none"
}

func formatNotificationSettingsView(cfg alertWebhookConfig, source, naming, rulePreset, customRules, nodeOrder string, prefs storedNotificationOpsPrefs, lastDigestAt string) M {
	if naming != "node_name" {
		naming = "node_id"
	}
	if !contains([]string{"balanced", "global", "minimal"}, rulePreset) {
		rulePreset = "balanced"
	}
	if !contains([]string{"default", "region", "latency"}, nodeOrder) {
		nodeOrder = "default"
	}
	fmtName := cfg.Format
	if !contains([]string{"json", "slack", "telegram", "bark"}, fmtName) {
		fmtName = "json"
	}
	var updatedAt any
	if cfg.UpdatedAt != "" {
		updatedAt = cfg.UpdatedAt
	}
	var lastDigest any
	if lastDigestAt != "" {
		lastDigest = lastDigestAt
	}
	return M{
		"enabled":                   cfg.Enabled && strings.TrimSpace(cfg.URL) != "",
		"source":                    source,
		"format":                    fmtName,
		"url_masked":                maskWebhookURL(cfg.URL),
		"has_url":                   strings.TrimSpace(cfg.URL) != "",
		"chat_id":                   cfg.ChatID,
		"has_secret":                cfg.Secret != "",
		"subscription_naming":       naming,
		"subscription_rule_preset":  rulePreset,
		"subscription_custom_rules": customRules,
		"subscription_node_order":   nodeOrder,
		"notify_events":             prefs.Events,
		"digest_hour":               prefs.DigestHour,
		"digest_timezone":           prefs.DigestTimezone,
		"telegram_bot_enabled":      prefs.TelegramBotEnabled,
		"last_digest_at":            lastDigest,
		"updated_at":                updatedAt,
	}
}

func syncAlertWebhookRouteTx(d *DB, route string) {
	if str(d.Value("SELECT value FROM meta WHERE key='alert-webhook-route'")) == route {
		return
	}
	d.Exec("DELETE FROM alert_webhook_events")
	d.Exec("DELETE FROM alert_webhook_incidents")
	if route == "" {
		d.Exec("DELETE FROM meta WHERE key='alert-webhook-route'")
		return
	}
	putMeta(d, "alert-webhook-route", route)
	d.Exec("INSERT INTO alert_webhook_incidents(alert_id) SELECT id FROM alerts WHERE state IN ('open','acknowledged')")
	d.Exec("INSERT INTO alert_webhook_events(alert_id,category,node_id,severity,state,started_at) SELECT * FROM alert_webhook_current ORDER BY alert_id")
}

func (c *Control) NotificationSettings() M {
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		cfg, source := c.effectiveAlertWebhookConfig(d)
		_, lastDigestAt := loadLastDigestAtTx(d)
		out = formatNotificationSettingsView(cfg, source, subscriptionNamingMode(d), subscriptionRulePreset(d), subscriptionCustomRules(d), subscriptionNodeOrder(d), loadNotificationOpsPrefsTx(d), lastDigestAt)
	})
	return out
}

func (c *Control) SaveNotificationSettings(actor, key string, req NotificationSettingsInput) M {
	path := "/settings/notifications"
	if strings.ContainsAny(req.Secret, "\r\n\x00") || len(req.Secret) > 256 {
		fail("INVALID_REQUEST", "Webhook 签名密钥格式无效或超过 256 字符", 400)
	}
	if req.ChatID != nil && (strings.ContainsAny(*req.ChatID, "\r\n\x00") || len(*req.ChatID) > 128) {
		fail("INVALID_REQUEST", "Chat ID 格式无效或超过 128 字符", 400)
	}
	if req.Format != "" && !contains([]string{"json", "slack", "telegram", "bark"}, req.Format) {
		fail("INVALID_REQUEST", "通知格式必须为 json、telegram、slack 或 bark", 400)
	}
	if req.SubscriptionNaming != "" && !contains([]string{"node_id", "node_name"}, req.SubscriptionNaming) {
		fail("INVALID_REQUEST", "订阅节点命名方式必须为 node_id 或 node_name", 400)
	}
	if req.SubscriptionRulePreset != "" && !contains([]string{"balanced", "global", "minimal"}, req.SubscriptionRulePreset) {
		fail("INVALID_REQUEST", "完整订阅分流策略必须为 balanced、global 或 minimal", 400)
	}
	if req.SubscriptionNodeOrder != "" && !contains([]string{"default", "region", "latency"}, req.SubscriptionNodeOrder) {
		fail("INVALID_REQUEST", "订阅节点排序必须为 default、region 或 latency", 400)
	}
	if req.DigestHour != nil && (*req.DigestHour < 0 || *req.DigestHour > 23) {
		fail("INVALID_REQUEST", "每日简报推送小时须在 0 至 23 之间", 400)
	}
	if strings.TrimSpace(req.DigestTimezone) != "" {
		if _, err := time.LoadLocation(strings.TrimSpace(req.DigestTimezone)); err != nil {
			fail("INVALID_REQUEST", "每日简报时区无效", 400)
		}
	}
	var normalizedCustomRules string
	if req.SubscriptionCustomRules != nil {
		_, normalizedCustomRules = parseCustomSubscriptionRules(*req.SubscriptionCustomRules)
	}
	trimmedURL := strings.TrimSpace(req.URL)
	if trimmedURL == "" && strings.TrimSpace(req.BotToken) != "" {
		trimmedURL = normalizeTelegramBotTokenToURL(req.BotToken)
	}
	if trimmedURL != "" {
		if len(trimmedURL) > 512 || strings.ContainsAny(trimmedURL, "\r\n\x00") {
			fail("INVALID_REQUEST", "Webhook 地址长度或格式无效", 400)
		}
		u, err := url.Parse(trimmedURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			fail("INVALID_REQUEST", "告警通知 Webhook 必须使用有效的 HTTPS 地址", 400)
		}
		if !c.allowPrivateTLSDial {
			if addr, err := netip.ParseAddr(u.Hostname()); err == nil && isBlockedTLSProbeIP(addr) {
				fail("INVALID_REQUEST", "禁止向本机或内网保留地址投递告警 Webhook", 400)
			}
		}
	}

	var out M
	var affectedUsers []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		curCfg, _ := c.effectiveAlertWebhookConfig(d)
		prevNaming := subscriptionNamingMode(d)
		prevRulePreset := subscriptionRulePreset(d)
		prevCustomRules := subscriptionCustomRules(d)
		prevNodeOrder := subscriptionNodeOrder(d)
		nextPrefs := loadNotificationOpsPrefsTx(d)
		_, lastDigestAt := loadLastDigestAtTx(d)
		nextCfg := curCfg

		if req.Format != "" {
			nextCfg.Format = req.Format
		}
		if nextCfg.Format == "" {
			nextCfg.Format = "json"
		}
		if req.ClearURL {
			nextCfg.URL = ""
		} else if trimmedURL != "" {
			nextCfg.URL = trimmedURL
		}
		if req.ChatID != nil {
			nextCfg.ChatID = strings.TrimSpace(*req.ChatID)
		}
		if req.ClearSecret {
			nextCfg.Secret = ""
		} else if req.Secret != "" {
			nextCfg.Secret = req.Secret
		}
		if req.Enabled != nil {
			nextCfg.Enabled = *req.Enabled
		} else if req.ClearURL {
			nextCfg.Enabled = false
		} else if trimmedURL != "" {
			nextCfg.Enabled = true
		}

		if nextCfg.Enabled && strings.TrimSpace(nextCfg.URL) == "" {
			fail("INVALID_REQUEST", "请先填写有效的 HTTPS Webhook 地址再启用告警通知", 400)
		}
		if nextCfg.Enabled && nextCfg.Format == "telegram" && strings.TrimSpace(nextCfg.ChatID) == "" {
			fail("INVALID_REQUEST", "Telegram 通知必须填写 Chat ID", 400)
		}
		nextCfg.UpdatedAt = now()
		putMeta(d, alertWebhookMetaKey, "enc:"+c.Vault.Encrypt(nextCfg))

		route := ""
		if nextCfg.Enabled && strings.TrimSpace(nextCfg.URL) != "" {
			route = alertWebhookRouteHash(nextCfg.URL, nextCfg.Format, nextCfg.ChatID)
		}
		syncAlertWebhookRouteTx(d, route)

		nextNaming := prevNaming
		if req.SubscriptionNaming != "" {
			nextNaming = req.SubscriptionNaming
			putMeta(d, subscriptionNamingMetaKey, nextNaming)
		}
		nextRulePreset := prevRulePreset
		if req.SubscriptionRulePreset != "" {
			nextRulePreset = req.SubscriptionRulePreset
			putMeta(d, subscriptionRulePresetMetaKey, nextRulePreset)
		}
		nextCustomRules := prevCustomRules
		if req.SubscriptionCustomRules != nil {
			nextCustomRules = normalizedCustomRules
			putMeta(d, subscriptionCustomRulesMetaKey, nextCustomRules)
		}
		nextNodeOrder := prevNodeOrder
		if req.SubscriptionNodeOrder != "" {
			nextNodeOrder = req.SubscriptionNodeOrder
			putMeta(d, subNodeOrderMetaKey, nextNodeOrder)
		}
		if req.NotifyEvents != nil {
			nextPrefs.Events = *req.NotifyEvents
		}
		if req.DigestHour != nil {
			nextPrefs.DigestHour = *req.DigestHour
		}
		if tz := strings.TrimSpace(req.DigestTimezone); tz != "" {
			nextPrefs.DigestTimezone = tz
		}
		if req.TelegramBotEnabled != nil {
			nextPrefs.TelegramBotEnabled = *req.TelegramBotEnabled
		}
		putMeta(d, notifyPrefsMetaKey, string(canonical(nextPrefs)))
		if nextNaming != prevNaming || nextRulePreset != prevRulePreset || nextCustomRules != prevCustomRules || nextNodeOrder != prevNodeOrder {
			for _, r := range d.Rows("SELECT id FROM users WHERE status<>'disabled'") {
				affectedUsers = append(affectedUsers, str(r["id"]))
			}
		}

		out = formatNotificationSettingsView(nextCfg, "panel", nextNaming, nextRulePreset, nextCustomRules, nextNodeOrder, nextPrefs, lastDigestAt)
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "update_notification_settings", "controller", fmt.Sprintf("更新告警通知与订阅配置（通知=%v，格式=%s，命名=%s，策略=%s）", nextCfg.Enabled, nextCfg.Format, nextNaming, nextRulePreset))
	})
	if !replayed {
		if len(affectedUsers) > 0 {
			c.refreshAffectedUsers(affectedUsers)
		} else {
			c.hub().NotifyWork()
		}
		notifyAlertWebhook(c.Settings.ControlDB, true)
	}
	return out
}

func (c *Control) TestNotificationSettings(actor, key string) M {
	path := "/settings/notifications/test"
	reqBody := M{"action": "test_notification"}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		var cfg alertWebhookConfig
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
			if out == nil {
				cfg, _ = c.effectiveAlertWebhookConfig(d)
			}
		})
		if out != nil {
			return
		}
		if !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" {
			fail("WEBHOOK_NOT_CONFIGURED", "请先启用并保存有效的 HTTPS 告警通知地址，再发送测试消息", 400)
		}
		if cfg.Format == "telegram" && strings.TrimSpace(cfg.ChatID) == "" {
			fail("INVALID_REQUEST", "Telegram 通知缺少 Chat ID，请先补充并保存", 400)
		}

		eventID := identifier("test")
		var body M
		switch cfg.Format {
		case "telegram":
			body = M{"chat_id": cfg.ChatID, "text": "[sbctl] 告警通道测试通知\n配置正常，已可接收节点离线、证书到期、流量配额等告警。"}
		case "slack":
			body = M{"text": "[sbctl] 告警通道测试通知 | 配置正常，已可接收系统告警。"}
		case "bark":
			body = M{"title": "[sbctl] 告警通道测试通知", "body": "配置正常，已可接收系统告警。", "group": "sbctl"}
		default:
			body = M{
				"event_id":         eventID,
				"state":            "open",
				"type":             "test",
				"severity":         "low",
				"occurred_at":      now(),
				"duration_seconds": 0,
				"message":          "sbctl 告警通道连通性测试",
			}
		}
		payload := canonical(body)
		client := newAlertWebhookClient(c.alertWebhookTransport)
		ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()

		delivered := false
		statusCode := 0
		msg := ""
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(payload))
		if err != nil {
			msg = "通知地址格式无效，无法构建请求"
		} else {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Idempotency-Key", eventID)
			if cfg.Secret != "" {
				mac := hmac.New(sha256.New, []byte(cfg.Secret))
				_, _ = mac.Write(payload)
				req.Header.Set("X-Sbctl-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
			}
			resp, reqErr := client.Do(req)
			if reqErr != nil {
				msg = "投递失败：" + sanitizeExternalError(reqErr)
			} else {
				defer resp.Body.Close()
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
				statusCode = resp.StatusCode
				if resp.StatusCode >= 200 && resp.StatusCode < 300 {
					delivered = true
					msg = fmt.Sprintf("测试通知已成功送达（HTTP %d）", resp.StatusCode)
				} else {
					msg = fmt.Sprintf("目标服务返回异常状态（HTTP %d），请检查地址、Chat ID 或签名密钥", resp.StatusCode)
				}
			}
		}

		out = M{
			"delivered":   delivered,
			"status_code": statusCode,
			"message":     msg,
			"tested_at":   now(),
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "test_notification_settings", "controller", msg)
		})
	})
	return out
}

// Current incidents seed a newly configured destination. Unsent events never move between endpoints.
func (h *alertWebhook) configure() {
	transaction(h.dbPath, true, func(d *DB) {
		syncAlertWebhookRouteTx(d, h.route)
	})
}

func (h *alertWebhook) step(ctx context.Context) bool {
	if h.ctrl != nil {
		h.reloadConfig()
	}
	if h.route == "" || h.url == "" {
		return false
	}
	var event M
	lease := identifier("notice")
	const eventSQL = `SELECT e.* FROM alert_webhook_events e WHERE e.available_at<=unixepoch()
   AND EXISTS(SELECT 1 FROM meta WHERE key='alert-webhook-route' AND value=?)
   AND NOT EXISTS(SELECT 1 FROM alert_webhook_events earlier WHERE earlier.alert_id=e.alert_id AND earlier.seq<e.seq)
   ORDER BY e.seq LIMIT 1`
	hasCandidate := false
	transaction(h.dbPath, false, func(d *DB) {
		hasCandidate = d.One(eventSQL, h.route) != nil
	})
	if !hasCandidate {
		return false
	}
	transaction(h.dbPath, true, func(d *DB) {
		event = d.One(eventSQL, h.route)
		if event != nil {
			d.Exec("UPDATE alert_webhook_events SET lease=?,available_at=unixepoch()+30,attempts=attempts+1 WHERE event_id=?", lease, event["event_id"])
		}
	})
	if event == nil {
		return false
	}
	// The destination may receive a duplicate if the reply or the local acknowledgement is lost.
	failure := h.deliver(ctx, event)
	transaction(h.dbPath, true, func(d *DB) {
		if failure == "" {
			d.Exec("DELETE FROM alert_webhook_events WHERE event_id=? AND lease=?", event["event_id"], lease)
			return
		}
		attempts := integer(event["attempts"])
		ageSec := time.Now().Unix() - integer(event["occurred_at"])
		permanent := strings.HasPrefix(failure, "permanent:")
		if permanent || attempts >= 24 || ageSec >= 24*3600 {
			slog.Warn("alert_webhook_event_dropped", "event_id", str(event["event_id"]), "attempts", attempts, "error", sanitizeErrorMessage(failure))
			d.Exec("DELETE FROM alert_webhook_events WHERE event_id=? AND lease=?", event["event_id"], lease)
			return
		}
		baseDelay := min(int64(900), 5<<min(attempts, 8))
		jitter := int64(time.Now().UnixNano() % max(int64(1), baseDelay/4+1))
		d.Exec("UPDATE alert_webhook_events SET lease='',available_at=unixepoch()+?,last_error=? WHERE event_id=? AND lease=?", baseDelay+jitter, sanitizeErrorMessage(failure), event["event_id"], lease)
	})
	return true
}

func (h *alertWebhook) deliver(ctx context.Context, event M) string {
	// Respect alert event toggle if configured.
	alertPushEnabled := true
	_ = Attempt(func() {
		transaction(h.dbPath, false, func(d *DB) {
			alertPushEnabled = loadNotificationOpsPrefsTx(d).Events.Alerts
		})
	})
	if !alertPushEnabled {
		return ""
	}
	// Allowlist fields before they cross the operator-configured delivery boundary.
	kind := str(event["category"])
	if !contains([]string{"telemetry", "billing", "node-operation", "config-sync", "subscription", "auto-drain", "user-quota", "user-expiry", "user-ip-limit", "subscription-leak", "endpoint-probe", "tls-expiry", "controller-backup", "controller-failover", "controller-upgrade", "controller-ip-geo", "audit-policy", "node-resource", "node-renewal"}, kind) {
		kind = "other"
	}
	severity := str(event["severity"])
	if !contains([]string{"info", "low", "medium", "high", "critical"}, severity) {
		severity = "unknown"
	}
	start, end := integer(event["started_at"]), integer(event["occurred_at"])
	dur := max(int64(0), end-start)
	body := M{"event_id": event["event_id"], "state": event["state"], "type": kind, "severity": severity, "occurred_at": time.Unix(end, 0).UTC().Format(time.RFC3339), "duration_seconds": dur}
	node := str(event["node_id"])
	if identityRE.MatchString(node) {
		body["node_id"] = node
	}
	if h.format == "slack" || h.format == "bark" || h.format == "telegram" {
		resolved := str(event["state"]) == "resolved"
		stateLabel := "告警触发"
		emoji := "🚨"
		if resolved {
			stateLabel = "告警已恢复"
			emoji = "✅"
		}
		nodeLabel := "全局系统"
		alertTitle := ""
		alertDesc := ""
		_ = Attempt(func() {
			transaction(h.dbPath, false, func(d *DB) {
				if identityRE.MatchString(node) {
					nodeLabel = node
					if name := str(d.Value("SELECT name FROM nodes WHERE id=?", node)); name != "" {
						nodeLabel = fmt.Sprintf("%s (%s)", name, node)
					}
				}
				if aid := str(event["alert_id"]); aid != "" {
					if row := d.One("SELECT title,description FROM alerts WHERE id=?", aid); row != nil {
						alertTitle = str(row["title"])
						alertDesc = str(row["description"])
					}
				}
			})
		})
		title := fmt.Sprintf("[sbctl] %s · %s", stateLabel, kind)
		if alertTitle != "" {
			title = fmt.Sprintf("[sbctl] %s · %s", stateLabel, alertTitle)
		}
		summary := fmt.Sprintf("%s | 节点: %s | 类别: %s | 级别: %s | 持续: %ds", stateLabel, nodeLabel, kind, severity, dur)
		if alertDesc != "" {
			summary = alertDesc + "\n" + summary
		}
		switch h.format {
		case "slack":
			body = M{"text": title + "\n" + summary}
		case "bark":
			body = M{"title": title, "body": summary, "group": "sbctl"}
		case "telegram":
			lines := []string{
				fmt.Sprintf("%s <b>%s</b>", emoji, html.EscapeString(title)),
				fmt.Sprintf("• <b>节点</b>：%s", html.EscapeString(nodeLabel)),
				fmt.Sprintf("• <b>类别 / 级别</b>：<code>%s</code> / <code>%s</code>", html.EscapeString(kind), html.EscapeString(severity)),
			}
			if alertDesc != "" {
				lines = append(lines, "• <b>详情</b>："+html.EscapeString(alertDesc))
			}
			if resolved && dur > 0 {
				lines = append(lines, fmt.Sprintf("• <b>持续时长</b>：%d 秒", dur))
			}
			body = M{
				"chat_id":                  h.chatID,
				"text":                     strings.Join(lines, "\n"),
				"parse_mode":               "HTML",
				"disable_web_page_preview": true,
			}
		}
	}
	payload := canonical(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, h.url, bytes.NewReader(payload))
	if err != nil {
		return "INVALID_ENDPOINT"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", str(event["event_id"]))
	if h.secret != "" {
		mac := hmac.New(sha256.New, []byte(h.secret))
		_, _ = mac.Write(payload)
		req.Header.Set("X-Sbctl-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	response, err := h.client.Do(req)
	if err != nil {
		return "DELIVERY_FAILED"
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, 4096))
	if response.StatusCode >= 400 && response.StatusCode < 500 && response.StatusCode != 429 && response.StatusCode != 408 {
		return fmt.Sprintf("permanent:HTTP_%d", response.StatusCode)
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Sprintf("HTTP_%d", response.StatusCode)
	}
	return ""
}

func (h *alertWebhook) run(ctx context.Context) {
	if h.wakeCh == nil {
		h.wakeCh = make(chan struct{}, 1)
	}
	alertWebhookRegistry.Lock()
	alertWebhookRegistry.wakers[h.dbPath] = append(alertWebhookRegistry.wakers[h.dbPath], h.wakeCh)
	alertWebhookRegistry.Unlock()
	defer func() {
		alertWebhookRegistry.Lock()
		list := alertWebhookRegistry.wakers[h.dbPath]
		for i, ch := range list {
			if ch == h.wakeCh {
				alertWebhookRegistry.wakers[h.dbPath] = append(list[:i], list[i+1:]...)
				break
			}
		}
		alertWebhookRegistry.Unlock()
	}()
	for ctx.Err() == nil {
		worked := false
		if err := Attempt(func() { worked = h.step(ctx) }); err != nil {
			logInternalError("alert_webhook", err)
		}
		if worked {
			continue
		}
		timer := time.NewTimer(15 * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-h.wakeCh:
			timer.Stop()
		case <-timer.C:
		}
	}
}
