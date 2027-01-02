package sbctl

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

func telegramMethodURLFromSendURL(sendURL, method string) (string, bool) {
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
	cp.Path = u.Path[:idx] + "/bot" + tok + "/" + method
	cp.RawQuery = ""
	cp.Fragment = ""
	return cp.String(), true
}

func (c *Control) telegramBotHTTPClient() http.Client {
	return newSafeOutboundHTTPClient(c.alertWebhookTransport, safeOutboundClientConfig{
		DialTimeout:           15 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 35 * time.Second,
		Timeout:               40 * time.Second,
		BlockMessage:          "禁止向本机或内网保留地址发起 Telegram Bot 长轮询",
	})
}

type telegramInlineButton struct {
	Text         string `json:"text"`
	CallbackData string `json:"callback_data"`
}

type telegramBotReply struct {
	HTML    string
	Buttons [][]telegramInlineButton
}

type telegramUpdate struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		Date          int64 `json:"date"`
		ForwardDate   int64 `json:"forward_date"`
		ForwardOrigin any   `json:"forward_origin"`
		Text          string `json:"text"`
		From          *struct {
			ID       int64  `json:"id"`
			IsBot    bool   `json:"is_bot"`
			Username string `json:"username"`
		} `json:"from"`
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
	} `json:"message"`
	CallbackQuery *struct {
		ID   string `json:"id"`
		Data string `json:"data"`
		From *struct {
			ID       int64  `json:"id"`
			IsBot    bool   `json:"is_bot"`
			Username string `json:"username"`
		} `json:"from"`
		Message *struct {
			Date int64 `json:"date"`
			Chat struct {
				ID int64 `json:"id"`
			} `json:"chat"`
		} `json:"message"`
	} `json:"callback_query"`
}

type telegramGetUpdatesResp struct {
	OK     bool             `json:"ok"`
	Result []telegramUpdate `json:"result"`
}

func parseTelegramCommand(text string) (cmd, arg string, ok bool) {
	trimmed := strings.TrimSpace(text)
	if !strings.HasPrefix(trimmed, "/") {
		return "", "", false
	}
	fields := strings.Fields(trimmed)
	if len(fields) == 0 {
		return "", "", false
	}
	rawCmd := fields[0]
	if at := strings.Index(rawCmd, "@"); at > 0 {
		rawCmd = rawCmd[:at]
	}
	cmd = strings.ToLower(strings.TrimSpace(rawCmd))
	if len(fields) > 1 {
		arg = strings.TrimSpace(strings.TrimPrefix(trimmed, fields[0]))
	}
	return cmd, arg, true
}

func formatTelegramRate(bps int64) string {
	if bps <= 0 {
		return "0 B/s"
	}
	return formatHumanBytes(bps) + "/s"
}

func (c *Control) deliverTelegramBotReply(cfg alertWebhookConfig, reply telegramBotReply) {
	if strings.TrimSpace(reply.HTML) == "" {
		return
	}
	if len(reply.Buttons) == 0 {
		_, _, _ = c.deliverNotificationMessage(cfg, "", reply.HTML, reply.HTML, "telegram_bot_reply")
		return
	}
	sendURL, ok := telegramMethodURLFromSendURL(cfg.URL, "sendMessage")
	if !ok {
		_, _, _ = c.deliverNotificationMessage(cfg, "", reply.HTML, reply.HTML, "telegram_bot_reply")
		return
	}
	payload := M{
		"chat_id":                  cfg.ChatID,
		"text":                     reply.HTML,
		"parse_mode":               "HTML",
		"disable_web_page_preview": true,
		"reply_markup":             M{"inline_keyboard": reply.Buttons},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return
	}
	req, err := http.NewRequest(http.MethodPost, sendURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.telegramBotHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
}

func (c *Control) answerTelegramCallback(cfg alertWebhookConfig, callbackID, toastText string) {
	if callbackID == "" {
		return
	}
	answerURL, ok := telegramMethodURLFromSendURL(cfg.URL, "answerCallbackQuery")
	if !ok {
		return
	}
	body, _ := json.Marshal(M{"callback_query_id": callbackID, "text": toastText})
	req, err := http.NewRequest(http.MethodPost, answerURL, bytes.NewReader(body))
	if err != nil {
		return
	}
	req.Header.Set("Content-Type", "application/json")
	client := c.telegramBotHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
}

func (c *Control) lookupUserForBot(query string) (M, string) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, "请提供用户名称或用户 ID。"
	}
	var exact M
	var matches []M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		exact = d.One("SELECT u.id,u.display_name,u.status,u.revision,COALESCE(m.version,0) AS mgmt_version,COALESCE(m.expires_at,'') AS expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(m.quota_reset_day,0) AS quota_reset_day FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE m.archived_at IS NULL AND (u.id=? OR lower(u.display_name)=lower(?)) LIMIT 1", q, q)
		if exact == nil {
			like := "%" + strings.ToLower(q) + "%"
			matches = d.Rows("SELECT u.id,u.display_name,u.status,u.revision,COALESCE(m.version,0) AS mgmt_version,COALESCE(m.expires_at,'') AS expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(m.quota_reset_day,0) AS quota_reset_day FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE m.archived_at IS NULL AND (lower(u.id) LIKE ? OR lower(u.display_name) LIKE ?) ORDER BY u.display_name LIMIT 5", like, like)
		}
	})
	if exact != nil {
		return exact, ""
	}
	if len(matches) == 1 {
		return matches[0], ""
	}
	if len(matches) == 0 {
		return nil, "未找到匹配的用户：" + html.EscapeString(q)
	}
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, fmt.Sprintf("%s (<code>%s</code>)", html.EscapeString(str(m["display_name"])), html.EscapeString(str(m["id"]))))
	}
	return nil, "匹配到多个用户，请指定更精确的名称或 ID：\n• " + strings.Join(names, "\n• ")
}

func (c *Control) lookupNodeForBot(query string) (M, string) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, "请提供节点名称或节点 ID。"
	}
	var exact M
	var matches []M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		exact = d.One("SELECT n.id,n.name,n.region,n.enabled,COALESCE(m.version,0) AS mgmt_version FROM nodes n LEFT JOIN node_management m ON m.node_id=n.id WHERE n.id=? OR lower(n.name)=lower(?) LIMIT 1", q, q)
		if exact == nil {
			like := "%" + strings.ToLower(q) + "%"
			matches = d.Rows("SELECT n.id,n.name,n.region,n.enabled,COALESCE(m.version,0) AS mgmt_version FROM nodes n LEFT JOIN node_management m ON m.node_id=n.id WHERE lower(n.id) LIKE ? OR lower(n.name) LIKE ? ORDER BY n.name LIMIT 5", like, like)
		}
	})
	if exact != nil {
		return exact, ""
	}
	if len(matches) == 1 {
		return matches[0], ""
	}
	if len(matches) == 0 {
		return nil, "未找到匹配的节点：" + html.EscapeString(q)
	}
	names := make([]string, 0, len(matches))
	for _, m := range matches {
		names = append(names, fmt.Sprintf("%s (<code>%s</code>)", html.EscapeString(str(m["name"])), html.EscapeString(str(m["id"]))))
	}
	return nil, "匹配到多个节点，请指定更精确的名称或 ID：\n• " + strings.Join(names, "\n• ")
}

func inferQuickBlockKindAndValue(raw string) (kind, value string) {
	v := strings.TrimSpace(raw)
	if v == "" {
		return "", ""
	}
	if port, err := strconv.Atoi(v); err == nil && port >= 1 && port <= 65535 {
		return "port", strconv.Itoa(port)
	}
	if strings.Contains(v, "/") {
		if _, err := netip.ParsePrefix(v); err == nil {
			return "ip_cidr", v
		}
	}
	if addr, err := netip.ParseAddr(stripIPv6Brackets(v)); err == nil {
		u := addr.Unmap()
		if u.Is4() {
			return "ip_cidr", u.String() + "/32"
		}
		return "ip_cidr", u.String() + "/128"
	}
	low := strings.ToLower(v)
	if strings.HasPrefix(low, "*.") || strings.HasPrefix(low, ".") {
		return "domain_suffix", strings.TrimPrefix(strings.TrimPrefix(low, "*."), ".")
	}
	return "domain", low
}

func (c *Control) handleTelegramBotCommand(cmd, arg string) string {
	return c.handleTelegramBotCommandRich(cmd, arg).HTML
}

func (c *Control) handleTelegramBotCallback(data string) (toast string, reply telegramBotReply) {
	switch {
	case data == "cb:status":
		return "已拉取舰队状态", c.handleTelegramBotCommandRich("/status", "")
	case data == "cb:probe":
		return "正在执行延迟巡检…", c.handleTelegramBotCommandRich("/probe", "")
	case data == "cb:alerts":
		return "已拉取最新告警", c.handleTelegramBotCommandRich("/alerts", "")
	case data == "cb:ackall":
		return "已确认全部告警", c.handleTelegramBotCommandRich("/ackall", "")
	case data == "cb:backup":
		return "正在创建加密备份…", c.handleTelegramBotCommandRich("/backup", "")
	case data == "cb:costs":
		return "已拉取成本与续费账单", c.handleTelegramBotCommandRich("/costs", "")
	case strings.HasPrefix(data, "cb:u_reset:"):
		uid := strings.TrimPrefix(data, "cb:u_reset:")
		return "正在重置流量…", c.handleTelegramBotCommandRich("/reset", uid)
	case strings.HasPrefix(data, "cb:u_disable:"):
		uid := strings.TrimPrefix(data, "cb:u_disable:")
		return "正在禁用用户…", c.handleTelegramBotCommandRich("/disable", "user "+uid)
	case strings.HasPrefix(data, "cb:u_enable:"):
		uid := strings.TrimPrefix(data, "cb:u_enable:")
		return "正在启用用户…", c.handleTelegramBotCommandRich("/enable", "user "+uid)
	default:
		return "未知快捷按钮", telegramBotReply{}
	}
}

func isTelegramWriteCommand(cmd string) bool {
	return contains([]string{"/disable", "/enable", "/block", "/reset", "/backup", "/ackall", "/probe"}, strings.ToLower(strings.TrimSpace(cmd)))
}

func isTelegramWriteCallback(cbData string) bool {
	cb := strings.TrimSpace(cbData)
	return strings.HasPrefix(cb, "cb:u_") || cb == "cb:backup" || cb == "cb:ackall" || cb == "cb:probe"
}

func (c *Control) runTelegramBotLoop(ctx context.Context) {
	defer recoverRuntimePanic("telegram_bot_loop")
	const botOffsetMetaKey = "telegram-bot-last-update-id"
	var offset int64
	_ = Attempt(func() {
		if exists(c.Settings.ControlDB) {
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				if v := integer(d.Value("SELECT value FROM meta WHERE key=?", botOffsetMetaKey)); v > 0 {
					offset = v
				}
			})
		}
	})
	persistOffset := func(next int64) {
		_ = Attempt(func() {
			if exists(c.Settings.ControlDB) {
				transaction(c.Settings.ControlDB, true, func(d *DB) {
					putMeta(d, botOffsetMetaKey, strconv.FormatInt(next, 10))
				})
			}
		})
	}
	deliverSafe := func(cfg alertWebhookConfig, reply telegramBotReply) {
		if reply.HTML == "" {
			return
		}
		if len(reply.HTML) > 3950 {
			// Truncate at line boundary so inline HTML tags (<b>, <code>) are never split mid-tag.
			lines := strings.Split(reply.HTML, "\n")
			var b strings.Builder
			for _, ln := range lines {
				if b.Len()+len(ln)+1 > 3850 {
					break
				}
				if b.Len() > 0 {
					b.WriteByte('\n')
				}
				b.WriteString(ln)
			}
			b.WriteString("\n…（消息过长已截断）")
			reply.HTML = b.String()
		}
		c.deliverTelegramBotReply(cfg, reply)
	}
	startedAt := time.Now().Unix()
	var cmdWG sync.WaitGroup
	cmdSem := make(chan struct{}, 4)
	defer cmdWG.Wait()

	for {
		if ctx.Err() != nil {
			return
		}
		var cfg alertWebhookConfig
		var prefs storedNotificationOpsPrefs
		if err := Attempt(func() {
			if exists(c.Settings.ControlDB) {
				transaction(c.Settings.ControlDB, false, func(d *DB) {
					cfg, _ = c.effectiveAlertWebhookConfig(d)
					prefs = loadNotificationOpsPrefsTx(d)
				})
			}
		}); err != nil || !cfg.Enabled || cfg.Format != "telegram" || strings.TrimSpace(cfg.URL) == "" || strings.TrimSpace(cfg.ChatID) == "" || !prefs.TelegramBotEnabled {
			if stopped(ctx, 5*time.Second) {
				return
			}
			continue
		}
		updatesURL, ok := telegramMethodURLFromSendURL(cfg.URL, "getUpdates")
		if !ok {
			if stopped(ctx, 10*time.Second) {
				return
			}
			continue
		}
		q := url.Values{}
		q.Set("timeout", "25")
		q.Set("allowed_updates", `["message","callback_query"]`)
		if offset > 0 {
			q.Set("offset", strconv.FormatInt(offset, 10))
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, updatesURL+"?"+q.Encode(), nil)
		if err != nil {
			if stopped(ctx, 10*time.Second) {
				return
			}
			continue
		}
		client := c.telegramBotHTTPClient()
		resp, err := client.Do(req)
		if err != nil {
			if stopped(ctx, 6*time.Second) {
				return
			}
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
			if stopped(ctx, 8*time.Second) {
				return
			}
			continue
		}
		var parsed telegramGetUpdatesResp
		if json.Unmarshal(body, &parsed) != nil || !parsed.OK {
			if stopped(ctx, 6*time.Second) {
				return
			}
			continue
		}
		allowedChatID := strings.TrimSpace(cfg.ChatID)
		isGroupChat := strings.HasPrefix(allowedChatID, "-")
		for _, upd := range parsed.Result {
			if upd.UpdateID < offset {
				continue
			}
			offset = upd.UpdateID + 1
			persistOffset(offset)
			if upd.CallbackQuery != nil && upd.CallbackQuery.Message != nil {
				if upd.CallbackQuery.From != nil && upd.CallbackQuery.From.IsBot {
					continue
				}
				if strconv.FormatInt(upd.CallbackQuery.Message.Chat.ID, 10) != allowedChatID {
					continue
				}
				cbData := strings.TrimSpace(upd.CallbackQuery.Data)
				if isGroupChat && isTelegramWriteCallback(cbData) {
					c.answerTelegramCallback(cfg, upd.CallbackQuery.ID, "群聊模式禁止执行写/巡检操作，请改用私聊 Bot")
					continue
				}
				select {
				case cmdSem <- struct{}{}:
				default:
					c.answerTelegramCallback(cfg, upd.CallbackQuery.ID, "指令执行队列繁忙，请稍后再试")
					continue
				}
				// Acknowledge callback immediately so Telegram client stops spinner before long tasks.
				c.answerTelegramCallback(cfg, upd.CallbackQuery.ID, "已接收指令，正在处理…")
				cmdWG.Add(1)
				go func(data string, cCopy alertWebhookConfig) {
					defer func() { <-cmdSem }()
					defer cmdWG.Done()
					defer recoverRuntimePanic("telegram_bot_callback")
					var reply telegramBotReply
					if err := Attempt(func() { _, reply = c.handleTelegramBotCallback(data) }); err != nil {
						reply = telegramBotReply{HTML: "⚠️ 指令执行失败：" + html.EscapeString(PublicFault(err).Message)}
					}
					deliverSafe(cCopy, reply)
				}(cbData, cfg)
				continue
			}
			if upd.Message == nil {
				continue
			}
			if (upd.Message.From != nil && upd.Message.From.IsBot) || upd.Message.ForwardDate > 0 || upd.Message.ForwardOrigin != nil {
				continue
			}
			// Strictly authenticate against configured operator chat_id.
			if strconv.FormatInt(upd.Message.Chat.ID, 10) != allowedChatID {
				continue
			}
			// Skip stale messages queued before controller boot to prevent unintended replays.
			if upd.Message.Date > 0 && upd.Message.Date < startedAt-120 {
				continue
			}
			cmd, arg, isCmd := parseTelegramCommand(upd.Message.Text)
			if !isCmd {
				continue
			}
			if isGroupChat && isTelegramWriteCommand(cmd) {
				deliverSafe(cfg, telegramBotReply{HTML: "🔒 安全策略：群聊模式（负 Chat ID）仅允许只读查询指令，写操作与巡检请私聊 Bot 或在控制台执行。"})
				continue
			}
			select {
			case cmdSem <- struct{}{}:
			default:
				deliverSafe(cfg, telegramBotReply{HTML: "⏳ 指令执行繁忙，请稍后再试。"})
				continue
			}
			cmdWG.Add(1)
			go func(cName, cArg string, cCopy alertWebhookConfig) {
				defer func() { <-cmdSem }()
				defer cmdWG.Done()
				defer recoverRuntimePanic("telegram_bot_cmd")
				var reply telegramBotReply
				if err := Attempt(func() { reply = c.handleTelegramBotCommandRich(cName, cArg) }); err != nil {
					reply = telegramBotReply{HTML: "⚠️ 指令执行失败：" + html.EscapeString(PublicFault(err).Message)}
				}
				deliverSafe(cCopy, reply)
			}(cmd, arg, cfg)
		}
	}
}
