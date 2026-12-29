package sbctl

import (
	"fmt"
	"net/netip"
	"net/url"
	"strings"
)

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

func formatNotificationSettingsView(cfg alertWebhookConfig, source, naming, rulePreset string) M {
	if naming != "node_name" {
		naming = "node_id"
	}
	if !contains([]string{"balanced", "global", "minimal"}, rulePreset) {
		rulePreset = "balanced"
	}
	fmtName := cfg.Format
	if !contains([]string{"json", "slack", "telegram", "bark"}, fmtName) {
		fmtName = "json"
	}
	var updatedAt any
	if cfg.UpdatedAt != "" {
		updatedAt = cfg.UpdatedAt
	}
	return M{
		"enabled":                  cfg.Enabled && strings.TrimSpace(cfg.URL) != "",
		"source":                   source,
		"format":                   fmtName,
		"url_masked":               maskWebhookURL(cfg.URL),
		"has_url":                  strings.TrimSpace(cfg.URL) != "",
		"chat_id":                  cfg.ChatID,
		"has_secret":               cfg.Secret != "",
		"subscription_naming":      naming,
		"subscription_rule_preset": rulePreset,
		"updated_at":               updatedAt,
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
		out = formatNotificationSettingsView(cfg, source, subscriptionNamingMode(d), subscriptionRulePreset(d))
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
	trimmedURL := strings.TrimSpace(req.URL)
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
		if nextNaming != prevNaming || nextRulePreset != prevRulePreset {
			for _, r := range d.Rows("SELECT id FROM users WHERE status<>'disabled'") {
				affectedUsers = append(affectedUsers, str(r["id"]))
			}
		}

		out = formatNotificationSettingsView(nextCfg, "panel", nextNaming, nextRulePreset)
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
