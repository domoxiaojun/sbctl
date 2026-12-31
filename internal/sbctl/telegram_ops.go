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
	"net/url"
	"regexp"
	"strings"
	"time"
)

const (
	notifyPrefsMetaKey    = "notification-ops-prefs"
	lastDigestMetaKey     = "notification-last-digest"
	subNodeOrderMetaKey   = "subscription-node-order"
	lastReleaseAlertKey   = "release-radar-notified-version"
)

var telegramBotTokenRE = regexp.MustCompile(`^[0-9]{5,20}:[A-Za-z0-9_-]{20,128}$`)

type NotificationEventPreferences struct {
	Alerts   bool `json:"alerts"`
	Failover bool `json:"failover"`
	Backups  bool `json:"backups"`
	Upgrades bool `json:"upgrades"`
	Digest   bool `json:"digest"`
}

type storedNotificationOpsPrefs struct {
	Events             NotificationEventPreferences `json:"events"`
	DigestHour         int                          `json:"digest_hour"`
	DigestTimezone     string                       `json:"digest_timezone"`
	TelegramBotEnabled bool                         `json:"telegram_bot_enabled"`
}

type storedDigestReceipt struct {
	Date   string `json:"date"`
	SentAt string `json:"sent_at"`
}

func defaultNotificationOpsPrefs() storedNotificationOpsPrefs {
	return storedNotificationOpsPrefs{
		Events: NotificationEventPreferences{
			Alerts:   true,
			Failover: true,
			Backups:  true,
			Upgrades: true,
			Digest:   false,
		},
		DigestHour:     9,
		DigestTimezone: "Asia/Shanghai",
	}
}

func loadNotificationOpsPrefsTx(d *DB) storedNotificationOpsPrefs {
	p := defaultNotificationOpsPrefs()
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", notifyPrefsMetaKey)); raw != "" {
		_ = Attempt(func() { decode([]byte(raw), &p) })
	}
	if p.DigestHour < 0 || p.DigestHour > 23 {
		p.DigestHour = 9
	}
	if strings.TrimSpace(p.DigestTimezone) == "" {
		p.DigestTimezone = "Asia/Shanghai"
	} else if _, err := time.LoadLocation(p.DigestTimezone); err != nil {
		p.DigestTimezone = "Asia/Shanghai"
	}
	return p
}

func loadLastDigestAtTx(d *DB) (dateStr, sentAt string) {
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", lastDigestMetaKey)); raw != "" {
		var rec storedDigestReceipt
		if Attempt(func() { decode([]byte(raw), &rec) }) == nil {
			return rec.Date, rec.SentAt
		}
	}
	return "", ""
}

func subscriptionNodeOrder(d *DB) string {
	v := str(d.Value("SELECT value FROM meta WHERE key=?", subNodeOrderMetaKey))
	if contains([]string{"default", "region", "latency"}, v) {
		return v
	}
	return "default"
}

func normalizeTelegramBotTokenToURL(rawToken string) string {
	tok := strings.TrimSpace(rawToken)
	tok = strings.TrimPrefix(tok, "bot")
	if !telegramBotTokenRE.MatchString(tok) {
		fail("INVALID_REQUEST", "Telegram Bot Token 格式无效（应为类似 123456789:AAH...）", 400)
	}
	return "https://api.telegram.org/bot" + tok + "/sendMessage"
}

// telegramDocumentURLFromSendURL turns a Telegram sendMessage URL (or base bot URL)
// into the matching sendDocument endpoint without ever leaking the token in logs.
func telegramDocumentURLFromSendURL(sendURL string) (string, bool) {
	u, err := url.Parse(strings.TrimSpace(sendURL))
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return "", false
	}
	idx := strings.Index(u.Path, "/bot")
	if idx < 0 {
		return "", false
	}
	rest := u.Path[idx+4:]
	tok := rest
	if slash := strings.Index(rest, "/"); slash >= 0 {
		tok = rest[:slash]
	}
	if tok == "" {
		return "", false
	}
	cp := *u
	cp.Path = u.Path[:idx] + "/bot" + tok + "/sendDocument"
	cp.RawQuery = ""
	cp.Fragment = ""
	return cp.String(), true
}

func (c *Control) deliverNotificationMessage(cfg alertWebhookConfig, title, htmlBody, plainBody, eventType string) (bool, int, string) {
	if !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" {
		return false, 0, "未启用或未配置通知推送地址"
	}
	if cfg.Format == "telegram" && strings.TrimSpace(cfg.ChatID) == "" {
		return false, 0, "Telegram 通知缺少 Chat ID"
	}
	var body M
	switch cfg.Format {
	case "telegram":
		text := htmlBody
		if title != "" {
			text = "<b>" + html.EscapeString(title) + "</b>\n" + htmlBody
		}
		body = M{
			"chat_id":                  cfg.ChatID,
			"text":                     text,
			"parse_mode":               "HTML",
			"disable_web_page_preview": true,
		}
	case "slack":
		body = M{"text": title + "\n" + plainBody}
	case "bark":
		body = M{"title": title, "body": plainBody, "group": "sbctl"}
	default:
		body = M{
			"event_id":    identifier("ops"),
			"type":        eventType,
			"title":       title,
			"message":     plainBody,
			"occurred_at": now(),
		}
	}
	payload := canonical(body)
	client := newAlertWebhookClient(c.alertWebhookTransport)
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, bytes.NewReader(payload))
	if err != nil {
		return false, 0, "通知地址格式无效"
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", identifier("ops"))
	if cfg.Secret != "" {
		mac := hmac.New(sha256.New, []byte(cfg.Secret))
		_, _ = mac.Write(payload)
		req.Header.Set("X-Sbctl-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := client.Do(req)
	if err != nil {
		return false, 0, "推送失败：" + sanitizeExternalError(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, resp.StatusCode, fmt.Sprintf("消息已成功送达（HTTP %d）", resp.StatusCode)
	}
	return false, resp.StatusCode, fmt.Sprintf("推送服务返回异常状态（HTTP %d）", resp.StatusCode)
}

func (c *Control) notifyOpsEvent(category, title, htmlBody, plainBody string) {
	var cfg alertWebhookConfig
	var prefs storedNotificationOpsPrefs
	if err := Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cfg, _ = c.effectiveAlertWebhookConfig(d)
			prefs = loadNotificationOpsPrefsTx(d)
		})
	}); err != nil {
		return
	}
	if !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" {
		return
	}
	switch category {
	case "failover":
		if !prefs.Events.Failover {
			return
		}
	case "backups":
		if !prefs.Events.Backups {
			return
		}
	case "upgrades":
		if !prefs.Events.Upgrades {
			return
		}
	case "digest":
		if !prefs.Events.Digest {
			return
		}
	}
	_, _, _ = c.deliverNotificationMessage(cfg, title, htmlBody, plainBody, category)
}

func (c *Control) notifyOpsEventAsync(category, title, htmlBody, plainBody string) {
	wg := c.opsNotifyWG
	if wg != nil {
		wg.Add(1)
	}
	go func() {
		if wg != nil {
			defer wg.Done()
		}
		defer recoverRuntimePanic("ops_notify")
		c.notifyOpsEvent(category, title, htmlBody, plainBody)
	}()
}

func (c *Control) buildDailyDigest(nowTime time.Time) (title, htmlBody, plainBody string) {
	v := Views{c.Settings}
	ov := v.Overview()
	nodesTotal := integer(ov["node_count"])
	nodesOnline := integer(ov["online_count"])
	nodesOffline := integer(ov["offline_count"])
	nodesDegraded := integer(ov["degraded_count"])
	activeConns := integer(ov["active_connections"])
	openAlerts := 0
	var isolatedCount int
	var backupSummary string
	var remoteSummary string
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			openAlerts = int(integer(d.Value("SELECT count(*) FROM alerts WHERE state='open'")))
			isolatedCount = len(loadIsolatedNodesTx(d))
			remCfg := loadRemoteBackupConfigTx(d, c.Vault)
			if remCfg.Enabled && remCfg.Provider != "none" {
				if remCfg.LastSyncStatus == "ok" && remCfg.LastSyncAt != "" {
					remoteSummary = fmt.Sprintf("%s 已同步 (%s)", strings.ToUpper(remCfg.Provider), remCfg.LastSyncSnapshot)
				} else if remCfg.LastSyncStatus == "failed" {
					remoteSummary = fmt.Sprintf("%s 同步失败: %s", strings.ToUpper(remCfg.Provider), remCfg.LastSyncError)
				} else {
					remoteSummary = fmt.Sprintf("%s 已启用（待首次推送）", strings.ToUpper(remCfg.Provider))
				}
			}
		})
	})
	backups := listControllerBackups(c.Settings.backupDir(), c.Vault)
	if len(backups) > 0 {
		backupSummary = fmt.Sprintf("共 %d 份，最新 %s (%s)", len(backups), str(backups[0]["name"]), formatHumanBytes(integer(backups[0]["size_bytes"])))
	} else {
		backupSummary = "暂无本地快照"
	}
	if receipt, err := lastVerifiedRecoveryPoint(c.Settings.backupDir(), c.Vault); err == nil && receipt.VerifiedAt != "" {
		backupSummary += " · 恢复点已验证"
	}

	dateLabel := nowTime.Format("2006-01-02")
	title = fmt.Sprintf("📊 sbctl 每日运维简报 · %s", dateLabel)
	plainLines := []string{
		fmt.Sprintf("主控版本：v%s", Version),
		fmt.Sprintf("节点健康：在线 %d / 总 %d（降级 %d · 离线 %d · 订阅隔离 %d）", nodesOnline, nodesTotal, nodesDegraded, nodesOffline, isolatedCount),
		fmt.Sprintf("实时活跃连接：%d", activeConns),
		fmt.Sprintf("待处理告警：%d 条", openAlerts),
		fmt.Sprintf("本地备份：%s", backupSummary),
	}
	htmlLines := []string{
		fmt.Sprintf("• <b>主控版本</b>：<code>v%s</code>", html.EscapeString(Version)),
		fmt.Sprintf("• <b>节点健康</b>：在线 <b>%d</b> / 总 %d（降级 %d · 离线 %d · 订阅隔离 %d）", nodesOnline, nodesTotal, nodesDegraded, nodesOffline, isolatedCount),
		fmt.Sprintf("• <b>实时活跃连接</b>：%d", activeConns),
		fmt.Sprintf("• <b>待处理告警</b>：%d 条", openAlerts),
		fmt.Sprintf("• <b>本地备份</b>：%s", html.EscapeString(backupSummary)),
	}
	if remoteSummary != "" {
		plainLines = append(plainLines, "异地容灾："+remoteSummary)
		htmlLines = append(htmlLines, "• <b>异地容灾</b>："+html.EscapeString(remoteSummary))
	}
	costSummary := v.FleetCostSummary(nowTime)
	if boolean(costSummary["has_configured"]) {
		totals, _ := costSummary["totals_by_currency"].([]M)
		if len(totals) > 0 {
			parts := make([]string, 0, len(totals))
			for _, t := range totals {
				parts = append(parts, fmt.Sprintf("%.2f %s/月(%d台)", floatVal(t["monthly_total"]), str(t["currency"]), integer(t["node_count"])))
			}
			line := strings.Join(parts, " + ")
			plainLines = append(plainLines, "月度成本："+line)
			htmlLines = append(htmlLines, "• <b>月度成本</b>："+html.EscapeString(line))
		}
		upcoming, _ := costSummary["upcoming_renewals"].([]M)
		soon := []string{}
		for _, u := range upcoming {
			d := int(integer(u["days_until_renew"]))
			if d <= 7 && !boolean(u["auto_renew"]) {
				soon = append(soon, fmt.Sprintf("%s(%s · %d天)", str(u["name"]), str(u["renew_at"]), d))
			}
		}
		if len(soon) > 0 {
			plainLines = append(plainLines, "近期续费："+strings.Join(soon, "、"))
			htmlLines = append(htmlLines, "• <b>近期续费提醒</b>："+html.EscapeString(strings.Join(soon, "、")))
		}
	}
	return title, strings.Join(htmlLines, "\n"), strings.Join(plainLines, "\n")
}

func (c *Control) SendDailyDigestNow(actor, key string) M {
	path := "/settings/notifications/digest"
	reqBody := M{"action": "send_digest"}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		var cfg alertWebhookConfig
		var tzName string
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
			if out == nil {
				cfg, _ = c.effectiveAlertWebhookConfig(d)
				tzName = loadNotificationOpsPrefsTx(d).DigestTimezone
			}
		})
		if out != nil {
			return
		}
		if !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" {
			fail("WEBHOOK_NOT_CONFIGURED", "请先启用并保存推送通道，再发送运维简报", 400)
		}
		loc, err := time.LoadLocation(tzName)
		if err != nil {
			loc = time.FixedZone("CST", 8*3600)
		}
		nowLocal := time.Now().In(loc)
		title, htmlBody, plainBody := c.buildDailyDigest(nowLocal)
		delivered, statusCode, msg := c.deliverNotificationMessage(cfg, title, htmlBody, plainBody, "digest")
		sentAt := now()
		out = M{
			"delivered":   delivered,
			"status_code": statusCode,
			"message":     msg,
			"tested_at":   sentAt,
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			if delivered {
				putMeta(d, lastDigestMetaKey, string(canonical(storedDigestReceipt{Date: nowLocal.Format("2006-01-02"), SentAt: sentAt})))
			}
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "send_daily_digest", "controller", "手动推送每日运维简报："+msg)
		})
	})
	return out
}

func (c *Control) maybeSendScheduledDigest(nowTime time.Time) {
	var cfg alertWebhookConfig
	var prefs storedNotificationOpsPrefs
	var lastDate string
	if err := Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cfg, _ = c.effectiveAlertWebhookConfig(d)
			prefs = loadNotificationOpsPrefsTx(d)
			lastDate, _ = loadLastDigestAtTx(d)
		})
	}); err != nil {
		return
	}
	if !cfg.Enabled || strings.TrimSpace(cfg.URL) == "" || !prefs.Events.Digest {
		return
	}
	loc, err := time.LoadLocation(prefs.DigestTimezone)
	if err != nil {
		loc = time.FixedZone("CST", 8*3600)
	}
	localNow := nowTime.In(loc)
	today := localNow.Format("2006-01-02")
	if lastDate == today || localNow.Hour() < prefs.DigestHour {
		return
	}
	title, htmlBody, plainBody := c.buildDailyDigest(localNow)
	delivered, _, msg := c.deliverNotificationMessage(cfg, title, htmlBody, plainBody, "digest")
	if delivered {
		sentAt := now()
		_ = Attempt(func() {
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				putMeta(d, lastDigestMetaKey, string(canonical(storedDigestReceipt{Date: today, SentAt: sentAt})))
				audit(d, "system", "send_daily_digest", "controller", "定时推送每日运维简报："+msg)
			})
		})
	} else {
		slog.Warn("scheduled_daily_digest_failed", "date", today, "error", sanitizeErrorMessage(msg))
	}
}
