package sbctl

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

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
				msg = "投递失败：" + reqErr.Error()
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
