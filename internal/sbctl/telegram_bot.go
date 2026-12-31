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
	"path/filepath"
	"sort"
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
	transport := c.alertWebhookTransport
	if transport == nil {
		dialer := newPublicOnlyDialer(15*time.Second, "禁止向本机或内网保留地址发起 Telegram Bot 长轮询")
		transport = &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 35 * time.Second,
		}
	}
	return http.Client{
		Timeout:       40 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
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
		Date int64  `json:"date"`
		Text string `json:"text"`
		From *struct {
			ID       int64  `json:"id"`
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

func (c *Control) handleTelegramBotCommandRich(cmd, arg string) telegramBotReply {
	switch cmd {
	case "/start", "/help":
		return telegramBotReply{
			HTML: strings.Join([]string{
				"🤖 <b>sbctl 双向掌上运维控制台</b>",
				"<b>巡检与观测：</b>",
				"• <code>/status</code> — 舰队在线率、实时速率、活跃连接与快捷操作按钮",
				"• <code>/nodes</code> — 各节点在线状态、延迟与故障隔离状态",
				"• <code>/users</code> — 活跃用户概览与近 30 天用量 Top 5",
				"• <code>/user &lt;名称或ID&gt;</code> — 查单用户配额/到期并带快捷按钮",
				"• <code>/alerts</code> / <code>/ackall</code> — 查看或一键确认全部待处理告警",
				"• <code>/costs</code> — 舰队月度 VPS 成本、每 GiB 成本与近期续费提醒",
				"• <code>/ip &lt;地址&gt;</code> — 调用主控四槽高精度离线库查归属地与 ASN",
				"<b>远程控制与处置：</b>",
				"• <code>/probe</code> — 立即触发全节点延迟巡检",
				"• <code>/backup</code> — 立即创建双库加密快照（联动异地容灾）",
				"• <code>/block &lt;域名|*.后缀|IP|端口&gt; [节点ID]</code> — 一键审计封禁并热同步",
				"• <code>/reset &lt;用户&gt;</code> — 重置用户当月已用流量并自动恢复",
				"• <code>/enable &lt;user|node&gt; &lt;名称或ID&gt;</code> — 远程启用用户或节点",
				"• <code>/disable &lt;user|node&gt; &lt;名称或ID&gt;</code> — 远程停用用户或节点",
			}, "\n"),
			Buttons: [][]telegramInlineButton{
				{
					{Text: "📊 舰队状态", CallbackData: "cb:status"},
					{Text: "📡 立即巡检", CallbackData: "cb:probe"},
					{Text: "💰 成本续费", CallbackData: "cb:costs"},
				},
			},
		}

	case "/status":
		views := Views{c.Settings}
		var totalNodes, enabledNodes, onlineNodes, isolatedNodes, activeUsers, openAlerts int
		onlineMap := map[string]bool{}
		for _, n := range views.Nodes() {
			onlineMap[str(n["id"])] = str(n["status"]) == "online"
		}
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			iso := loadIsolatedNodesTx(d)
			for _, n := range d.Rows("SELECT id,enabled FROM nodes") {
				totalNodes++
				if integer(n["enabled"]) == 1 {
					enabledNodes++
					nid := str(n["id"])
					if onlineMap[nid] {
						onlineNodes++
					}
					if _, ok := iso[nid]; ok {
						isolatedNodes++
					}
				}
			}
			activeUsers = int(integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'")))
			openAlerts = int(integer(d.Value("SELECT count(*) FROM alerts WHERE state='open'")))
		})
		live := c.hub().LiveSnapshot(views.liveNodeIDs(""))
		upBps := integer(live["upload_bps"])
		downBps := integer(live["download_bps"])
		activeConns := integer(live["active_connections"])
		geoSt := c.IPGeoSettings()
		geoState := "未加载"
		if boolean(geoSt["enabled"]) {
			wType := str(mapping(geoSt["world"])["database_type"])
			aType := str(mapping(geoSt["asn"])["database_type"])
			parts := []string{}
			if wType != "" {
				parts = append(parts, wType)
			}
			if aType != "" {
				parts = append(parts, aType)
			}
			if len(parts) > 0 {
				geoState = strings.Join(parts, " + ")
			} else {
				geoState = "已就绪"
			}
		}
		return telegramBotReply{
			HTML: strings.Join([]string{
				fmt.Sprintf("📊 <b>sbctl 舰队实时状态</b>（v%s）", html.EscapeString(Version)),
				fmt.Sprintf("• 节点在线：<b>%d / %d</b>（总计 %d，故障隔离 %d）", onlineNodes, enabledNodes, totalNodes, isolatedNodes),
				fmt.Sprintf("• 实时速率：↑ %s · ↓ %s", html.EscapeString(formatTelegramRate(upBps)), html.EscapeString(formatTelegramRate(downBps))),
				fmt.Sprintf("• 活跃连接：<b>%d</b> · 启用用户：<b>%d</b>", activeConns, activeUsers),
				fmt.Sprintf("• 待处理告警：<b>%d</b> 条", openAlerts),
				fmt.Sprintf("• 高精 IP 库：%s", html.EscapeString(geoState)),
			}, "\n"),
			Buttons: [][]telegramInlineButton{
				{
					{Text: "📡 测延迟", CallbackData: "cb:probe"},
					{Text: "🚨 查告警", CallbackData: "cb:alerts"},
				},
				{
					{Text: "💰 成本续费", CallbackData: "cb:costs"},
					{Text: "💾 立即备份", CallbackData: "cb:backup"},
				},
			},
		}

	case "/nodes":
		views := Views{c.Settings}
		onlineMap := map[string]bool{}
		for _, n := range views.Nodes() {
			onlineMap[str(n["id"])] = str(n["status"]) == "online"
		}
		hostMetrics := c.hub().AllLatestHostMetrics()
		lines := []string{"🖥 <b>节点运行一览</b>"}
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			iso := loadIsolatedNodesTx(d)
			rows := d.Rows("SELECT id,name,region,enabled,endpoints_json FROM nodes ORDER BY enabled DESC,name,id")
			if len(rows) == 0 {
				lines = append(lines, "暂无已登记节点。")
				return
			}
			for _, n := range rows {
				nid := str(n["id"])
				enabled := integer(n["enabled"]) == 1
				icon := "🟢"
				stateText := "在线"
				if !enabled {
					icon = "⚪"
					stateText = "已停用"
				} else if _, ok := iso[nid]; ok {
					icon = "⚠️"
					stateText = "故障隔离"
				} else if !onlineMap[nid] {
					icon = "🔴"
					stateText = "离线"
				}
				extra := ""
				if p := d.One("SELECT min_latency_ms,reachable_count,total_tcp_count FROM node_probe_history WHERE node_id=? ORDER BY id DESC LIMIT 1", nid); p != nil {
					if integer(p["reachable_count"]) > 0 && integer(p["min_latency_ms"]) > 0 {
						extra += fmt.Sprintf(" · %dms", integer(p["min_latency_ms"]))
					} else if integer(p["total_tcp_count"]) > 0 && integer(p["reachable_count"]) == 0 {
						extra += " · 探测失败"
					}
				}
				if hm, ok := hostMetrics[nid]; ok && hm.MemTotalBytes > 0 {
					extra += fmt.Sprintf(" · CPU %.0f%% / MEM %.0f%%", hm.CPUPercent, hm.MemPercent)
				}
				lines = append(lines, fmt.Sprintf("%s <b>%s</b> [%s] %s%s",
					icon, html.EscapeString(str(n["name"])), html.EscapeString(str(n["region"])), stateText, extra))
			}
		})
		return telegramBotReply{HTML: strings.Join(lines, "\n")}

	case "/users":
		views := Views{c.Settings}
		var activeCnt, disabledCnt int64
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			activeCnt = integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'"))
			disabledCnt = integer(d.Value("SELECT count(*) FROM users WHERE status='disabled'"))
		})
		report := views.ManagedUserTraffic(url.Values{})
		items, _ := report["rows"].([]M)
		if len(items) == 0 {
			items, _ = report["items"].([]M)
		}
		lines := []string{fmt.Sprintf("👥 <b>用户概览</b>（启用 %d / 停用 %d）", activeCnt, disabledCnt)}
		if len(items) == 0 {
			lines = append(lines, "当前统计周期暂无授权用户流量记录。")
		} else {
			lines = append(lines, "<b>用量排行 Top 5：</b>")
			sort.Slice(items, func(i, j int) bool {
				ti := integer(items[i]["upload_bytes"]) + integer(items[i]["download_bytes"])
				tj := integer(items[j]["upload_bytes"]) + integer(items[j]["download_bytes"])
				return ti > tj
			})
			limit := min(5, len(items))
			for i := 0; i < limit; i++ {
				u := items[i]
				tot := integer(u["upload_bytes"]) + integer(u["download_bytes"])
				name := str(u["name"])
				if name == "" {
					name = str(u["display_name"])
				}
				if name == "" {
					name = str(u["user_id"])
				}
				lines = append(lines, fmt.Sprintf("%d. %s — <b>%s</b>（↑%s / ↓%s）",
					i+1, html.EscapeString(name),
					html.EscapeString(formatHumanBytes(tot)),
					html.EscapeString(formatHumanBytes(integer(u["upload_bytes"]))),
					html.EscapeString(formatHumanBytes(integer(u["download_bytes"])))))
			}
		}
		return telegramBotReply{HTML: strings.Join(lines, "\n")}

	case "/user":
		if strings.TrimSpace(arg) == "" {
			return telegramBotReply{HTML: "用法：<code>/user &lt;用户名或ID&gt;</code>"}
		}
		u, errMsg := c.lookupUserForBot(arg)
		if u == nil {
			return telegramBotReply{HTML: "❌ " + errMsg}
		}
		uid := str(u["id"])
		name := str(u["display_name"])
		status := str(u["status"])
		quotaLimit, _ := strconv.ParseInt(strings.TrimSpace(str(u["quota_limit_bytes"])), 10, 64)
		resetDay := integer(u["quota_reset_day"])
		expiresAt := str(u["expires_at"])
		var usedBytes, credNodes int64
		views := Views{c.Settings}
		userViews := views.Users()
		for _, uv := range userViews {
			if str(uv["id"]) == uid {
				if ub := strings.TrimSpace(str(uv["quota_used_bytes"])); ub != "" {
					usedBytes, _ = strconv.ParseInt(ub, 10, 64)
				} else if q := mapping(uv["quota"]); q != nil {
					if ub := strings.TrimSpace(str(q["used_bytes"])); ub != "" {
						usedBytes, _ = strconv.ParseInt(ub, 10, 64)
					}
				}
				break
			}
		}
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			credNodes = integer(d.Value("SELECT count(DISTINCT node_id) FROM credentials WHERE user_id=? AND revoked=0", uid))
		})
		quotaText := formatHumanBytes(usedBytes) + " / 不限"
		if quotaLimit > 0 {
			pct := float64(usedBytes) * 100 / float64(quotaLimit)
			quotaText = fmt.Sprintf("%s / %s (%.1f%%)", formatHumanBytes(usedBytes), formatHumanBytes(quotaLimit), pct)
		}
		expText := "永久有效"
		if expiresAt != "" {
			expText = expiresAt
		}
		resetText := "未设置"
		if resetDay > 0 {
			resetText = fmt.Sprintf("每月 %d 日", resetDay)
		}
		icon := "🟢"
		if status == "disabled" {
			icon = "⏸"
		}
		toggleBtn := telegramInlineButton{Text: "⏸ 禁用用户", CallbackData: "cb:u_disable:" + uid}
		if status == "disabled" {
			toggleBtn = telegramInlineButton{Text: "▶️ 启用用户", CallbackData: "cb:u_enable:" + uid}
		}
		return telegramBotReply{
			HTML: strings.Join([]string{
				fmt.Sprintf("%s <b>用户详情 · %s</b> (<code>%s</code>)", icon, html.EscapeString(name), html.EscapeString(uid)),
				fmt.Sprintf("• 状态：<b>%s</b> · 生效节点数：<b>%d</b>", html.EscapeString(status), credNodes),
				fmt.Sprintf("• 流量配额：<b>%s</b>（重置日：%s）", html.EscapeString(quotaText), html.EscapeString(resetText)),
				fmt.Sprintf("• 到期时间：%s", html.EscapeString(expText)),
			}, "\n"),
			Buttons: [][]telegramInlineButton{
				{
					{Text: "🔄 重置流量", CallbackData: "cb:u_reset:" + uid},
					toggleBtn,
				},
			},
		}

	case "/reset":
		if strings.TrimSpace(arg) == "" {
			return telegramBotReply{HTML: "用法：<code>/reset &lt;用户名或ID&gt;</code>"}
		}
		u, errMsg := c.lookupUserForBot(arg)
		if u == nil {
			return telegramBotReply{HTML: "❌ " + errMsg}
		}
		uid := str(u["id"])
		ver := integer(u["mgmt_version"])
		var err error
		err = Attempt(func() {
			c.ResetUserQuota("telegram-bot", "tg-reset-"+identifier("qr"), uid, ResetUserQuota{
				Version:      &ver,
				Reason:       "Telegram 机器人远程重置月度流量",
				AutoReenable: true,
			})
		})
		if err != nil {
			return telegramBotReply{HTML: "❌ 重置流量失败：" + html.EscapeString(PublicFault(err).Message)}
		}
		return telegramBotReply{HTML: fmt.Sprintf("✅ 已重置用户 <b>%s</b> (<code>%s</code>) 的配额计数，如此前因超额被禁用将自动恢复启用。", html.EscapeString(str(u["display_name"])), html.EscapeString(uid))}

	case "/enable", "/disable":
		fields := strings.Fields(strings.TrimSpace(arg))
		if len(fields) < 2 {
			return telegramBotReply{HTML: fmt.Sprintf("用法：<code>%s user &lt;用户名或ID&gt;</code> 或 <code>%s node &lt;节点名或ID&gt;</code>", cmd, cmd)}
		}
		targetType := strings.ToLower(fields[0])
		targetQuery := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(arg), fields[0]))
		enabling := cmd == "/enable"
		switch targetType {
		case "user", "u":
			u, errMsg := c.lookupUserForBot(targetQuery)
			if u == nil {
				return telegramBotReply{HTML: "❌ " + errMsg}
			}
			uid := str(u["id"])
			rev := integer(u["revision"])
			err := Attempt(func() {
				if enabling {
					c.EnableUser("telegram-bot", "tg-en-u-"+identifier("eu"), uid, EnableUser{Revision: &rev, Reason: "Telegram 机器人远程启用"})
				} else {
					c.DisableUser("telegram-bot", "tg-dis-u-"+identifier("du"), uid, DisableUser{Revision: &rev, Reason: "Telegram 机器人远程禁用"})
				}
			})
			if err != nil {
				return telegramBotReply{HTML: "❌ 操作失败：" + html.EscapeString(PublicFault(err).Message)}
			}
			verb := "启用"
			if !enabling {
				verb = "禁用"
			}
			return telegramBotReply{HTML: fmt.Sprintf("✅ 已提交%s用户 <b>%s</b> (<code>%s</code>)，凭据与订阅正在后台热同步。", verb, html.EscapeString(str(u["display_name"])), html.EscapeString(uid))}
		case "node", "n":
			n, errMsg := c.lookupNodeForBot(targetQuery)
			if n == nil {
				return telegramBotReply{HTML: "❌ " + errMsg}
			}
			nid := str(n["id"])
			ver := integer(n["mgmt_version"])
			err := Attempt(func() {
				if enabling {
					c.EnableNode("telegram-bot", "tg-en-n-"+identifier("en"), nid, NodeEnableInput{Version: &ver, Reason: "Telegram 机器人远程启用节点", ReconcileGrants: true})
				} else {
					c.DisableNode("telegram-bot", "tg-dis-n-"+identifier("dn"), nid, NodeDisableInput{Version: &ver, Reason: "Telegram 机器人远程停用节点"})
				}
			})
			if err != nil {
				return telegramBotReply{HTML: "❌ 操作失败：" + html.EscapeString(PublicFault(err).Message)}
			}
			verb := "启用"
			if !enabling {
				verb = "停用"
			}
			return telegramBotReply{HTML: fmt.Sprintf("✅ 已%s节点 <b>%s</b> (<code>%s</code>)。", verb, html.EscapeString(str(n["name"])), html.EscapeString(nid))}
		default:
			return telegramBotReply{HTML: fmt.Sprintf("目标类型仅支持 <code>user</code> 或 <code>node</code>，例如：<code>%s user alice</code>", cmd)}
		}

	case "/block":
		fields := strings.Fields(strings.TrimSpace(arg))
		if len(fields) == 0 {
			return telegramBotReply{HTML: "用法：<code>/block &lt;域名|*.主域|IP/CIDR|端口&gt; [节点ID]</code>\n示例：<code>/block ads.example.com</code> 或 <code>/block 25</code>"}
		}
		kind, val := inferQuickBlockKindAndValue(fields[0])
		if kind == "" || val == "" {
			return telegramBotReply{HTML: "❌ 无法识别封禁目标，请输入有效域名、IP/CIDR 或端口。"}
		}
		in := TrafficQuickBlockInput{Kind: kind, Value: val, Scope: "all"}
		if len(fields) >= 2 {
			in.Scope = "node"
			in.NodeID = strings.TrimSpace(fields[1])
		}
		var res M
		err := Attempt(func() {
			res = c.QuickBlockTrafficTarget("telegram-bot", "tg-blk-"+identifier("bk"), in)
		})
		if err != nil {
			return telegramBotReply{HTML: "❌ 封禁失败：" + html.EscapeString(PublicFault(err).Message)}
		}
		jobs, _ := res["submitted_jobs"].([]M)
		scopeLabel := "全网已启用节点"
		if in.Scope == "node" {
			scopeLabel = "节点 " + in.NodeID
		}
		return telegramBotReply{HTML: fmt.Sprintf("🛡 <b>已加入审计封禁并热同步</b>\n• 规则：<code>%s = %s</code>\n• 范围：%s（已下发 %d 台节点任务）",
			html.EscapeString(kind), html.EscapeString(val), html.EscapeString(scopeLabel), len(jobs))}

	case "/costs":
		summary := (Views{c.Settings}).FleetCostSummary(time.Now())
		if !boolean(summary["has_configured"]) {
			return telegramBotReply{HTML: "💰 尚未为任何节点配置费用或续费日期。可在控制台「节点编辑 → 代理入口月配额与费用续费」中录入。"}
		}
		lines := []string{"💰 <b>舰队月度成本与续费雷达</b>"}
		totals, _ := summary["totals_by_currency"].([]M)
		if len(totals) > 0 {
			parts := make([]string, 0, len(totals))
			for _, t := range totals {
				parts = append(parts, fmt.Sprintf("<b>%.2f %s</b>/月（%d 台）", floatVal(t["monthly_total"]), html.EscapeString(str(t["currency"])), integer(t["node_count"])))
			}
			lines = append(lines, "• 折合月总支出："+strings.Join(parts, " + "))
		}
		nodes, _ := summary["nodes"].([]M)
		if len(nodes) > 0 {
			lines = append(lines, "<b>各节点成本与单价：</b>")
			limit := min(8, len(nodes))
			for i := 0; i < limit; i++ {
				n := nodes[i]
				costPart := ""
				if cEq := floatVal(n["monthly_equivalent_cost"]); cEq > 0 {
					costPart = fmt.Sprintf("%.2f %s/月", cEq, str(n["currency"]))
					if cpg := floatVal(n["cost_per_gib"]); cpg > 0 {
						costPart += fmt.Sprintf("（%.3f/GiB · 已用 %.1f GiB）", cpg, floatVal(n["used_gib"]))
					}
				}
				renewPart := ""
				if r := str(n["renew_at"]); r != "" {
					renewPart = fmt.Sprintf(" · 续费 %s(%d天)", r, integer(n["days_until_renew"]))
				}
				lines = append(lines, fmt.Sprintf("• <b>%s</b>：%s%s", html.EscapeString(str(n["name"])), html.EscapeString(costPart), html.EscapeString(renewPart)))
			}
		}
		upcoming, _ := summary["upcoming_renewals"].([]M)
		if len(upcoming) > 0 {
			lines = append(lines, "<b>⏰ 30 天内待续费：</b>")
			for _, u := range upcoming {
				autoTag := ""
				if boolean(u["auto_renew"]) {
					autoTag = " [自动续费]"
				}
				lines = append(lines, fmt.Sprintf("• %s — <code>%s</code>（剩余 <b>%d</b> 天%s）",
					html.EscapeString(str(u["name"])), html.EscapeString(str(u["renew_at"])), integer(u["days_until_renew"]), autoTag))
			}
		}
		return telegramBotReply{HTML: strings.Join(lines, "\n")}

	case "/alerts":
		lines := []string{}
		var totalOpen int64
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			totalOpen = integer(d.Value("SELECT count(*) FROM alerts WHERE state='open'"))
			rows := d.Rows("SELECT severity,title,description,node_id FROM alerts WHERE state='open' ORDER BY created_at DESC LIMIT 10")
			for _, r := range rows {
				sev := strings.ToUpper(str(r["severity"]))
				nodePart := ""
				if nid := str(r["node_id"]); nid != "" {
					nodePart = " [" + html.EscapeString(nid) + "]"
				}
				lines = append(lines, fmt.Sprintf("• [%s]%s <b>%s</b> — %s",
					html.EscapeString(sev), nodePart, html.EscapeString(str(r["title"])), html.EscapeString(str(r["description"]))))
			}
		})
		if totalOpen == 0 {
			return telegramBotReply{HTML: "✅ 当前无未处理告警，舰队状态健康。"}
		}
		header := fmt.Sprintf("🚨 <b>待处理告警（共 %d 条，展示最近 %d 条）</b>", totalOpen, len(lines))
		return telegramBotReply{
			HTML: header + "\n" + strings.Join(lines, "\n"),
			Buttons: [][]telegramInlineButton{
				{{Text: "✅ 一键确认全部告警", CallbackData: "cb:ackall"}},
			},
		}

	case "/ackall":
		var acked int64
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			acked = integer(d.Value("SELECT count(*) FROM alerts WHERE state='open'"))
			if acked > 0 {
				d.Exec("UPDATE alerts SET state='acknowledged',ack_by=? WHERE state='open'", "telegram-bot")
				audit(d, "telegram-bot", "ack_all_alerts", "alerts", fmt.Sprintf("通过 Telegram 机器人一键确认 %d 条告警", acked))
			}
		})
		if acked == 0 {
			return telegramBotReply{HTML: "✅ 当前没有待确认的告警。"}
		}
		return telegramBotReply{HTML: fmt.Sprintf("✅ 已确认全部 <b>%d</b> 条待处理告警。", acked)}

	case "/probe":
		var nodes []M
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			nodes = d.Rows("SELECT id,name FROM nodes WHERE enabled=1 ORDER BY name,id")
		})
		if len(nodes) == 0 {
			return telegramBotReply{HTML: "暂无已启用节点可供巡检。"}
		}
		lines := []string{"📡 <b>全节点即时延迟巡检结果</b>"}
		for _, n := range nodes {
			nid := str(n["id"])
			var res M
			err := Attempt(func() {
				res = c.ProbeNodeEndpoints("telegram-bot", "tg-probe-"+identifier("pr"), nid)
			})
			if err != nil {
				lines = append(lines, fmt.Sprintf("• %s — 巡检失败：%s", html.EscapeString(str(n["name"])), html.EscapeString(PublicFault(err).Message)))
				continue
			}
			eps, _ := res["endpoints"].([]M)
			reachable, total := 0, 0
			bestLat := int64(0)
			for _, ep := range eps {
				st := str(ep["status"])
				if st == "skipped" || st == "udp_skipped" {
					continue
				}
				total++
				if boolean(ep["reachable"]) {
					reachable++
					if l := integer(ep["latency_ms"]); l > 0 && (bestLat == 0 || l < bestLat) {
						bestLat = l
					}
				}
			}
			if reachable > 0 {
				lines = append(lines, fmt.Sprintf("🟢 <b>%s</b> — 可达 %d/%d · 延迟 <b>%dms</b>", html.EscapeString(str(n["name"])), reachable, total, bestLat))
			} else {
				lines = append(lines, fmt.Sprintf("🔴 <b>%s</b> — 不可达（0/%d）", html.EscapeString(str(n["name"])), total))
			}
		}
		return telegramBotReply{HTML: strings.Join(lines, "\n")}

	case "/backup":
		var res M
		err := Attempt(func() {
			res = c.TriggerBackup("telegram-bot", "tg-backup-"+identifier("bk"))
		})
		if err != nil {
			return telegramBotReply{HTML: "❌ 创建主控备份失败：" + html.EscapeString(PublicFault(err).Message)}
		}
		snapName := str(res["snapshot"])
		if snapName == "" && str(res["directory"]) != "" {
			snapName = filepath.Base(str(res["directory"]))
		}
		sizeBytes := integer(res["size_bytes"])
		if sizeBytes == 0 {
			if bks, ok := res["backups"].([]M); ok {
				for _, bk := range bks {
					if str(bk["name"]) == snapName {
						sizeBytes = integer(bk["size_bytes"])
						break
					}
				}
			}
		}
		return telegramBotReply{HTML: fmt.Sprintf("🗄 <b>主控双库加密快照已创建</b>\n• 快照名：<code>%s</code>\n• 大小：%s（如已开启异地备份将自动后台推送）",
			html.EscapeString(snapName), html.EscapeString(formatHumanBytes(sizeBytes)))}

	case "/ip":
		if strings.TrimSpace(arg) == "" {
			return telegramBotReply{HTML: "用法：<code>/ip 1.1.1.1</code> 或 <code>/ip 2400:3200::1</code>"}
		}
		var res M
		err := Attempt(func() {
			res = c.LookupIPGeo(arg)
		})
		if err != nil {
			return telegramBotReply{HTML: "❌ IP 查询失败：" + html.EscapeString(PublicFault(err).Message)}
		}
		norm := str(res["normalized_ip"])
		fam := strings.ToUpper(str(res["family"]))
		lbl := str(res["label"])
		if lbl == "" {
			lbl = "离线库未命中（请先在控制台拉取高精度库）"
		}
		lines := []string{
			"🌍 <b>离线高精度 IP 查询</b>",
			fmt.Sprintf("• 地址：<code>%s</code> (%s)", html.EscapeString(norm), html.EscapeString(fam)),
			fmt.Sprintf("• 归属：<b>%s</b>", html.EscapeString(lbl)),
		}
		if geo := mapping(res["geo"]); geo != nil {
			metaParts := []string{}
			if s := str(geo["source"]); s != "" {
				metaParts = append(metaParts, s)
			}
			if d := str(geo["database_date"]); d != "" {
				metaParts = append(metaParts, d)
			}
			if r := integer(geo["accuracy_radius_km"]); r > 0 {
				metaParts = append(metaParts, fmt.Sprintf("半径 %dkm", r))
			}
			if boolean(geo["is_anycast"]) {
				metaParts = append(metaParts, "Anycast")
			}
			if len(metaParts) > 0 {
				lines = append(lines, "• 来源："+html.EscapeString(strings.Join(metaParts, " · ")))
			}
		}
		return telegramBotReply{HTML: strings.Join(lines, "\n")}

	default:
		return telegramBotReply{HTML: "未识别指令 <code>" + html.EscapeString(cmd) + "</code>，发送 <code>/help</code> 查看可用运维命令。"}
	}
}

func isTelegramWriteCommand(cmd string) bool {
	return contains([]string{"/disable", "/enable", "/block", "/reset", "/backup", "/ackall"}, strings.ToLower(strings.TrimSpace(cmd)))
}

func isTelegramWriteCallback(cbData string) bool {
	cb := strings.TrimSpace(cbData)
	return strings.HasPrefix(cb, "cb:u_") || cb == "cb:backup" || cb == "cb:ackall"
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
			reply.HTML = reply.HTML[:3900] + "\n…（消息过长已截断）"
		}
		c.deliverTelegramBotReply(cfg, reply)
	}
	startedAt := time.Now().Unix()
	var cmdWG sync.WaitGroup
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
				if strconv.FormatInt(upd.CallbackQuery.Message.Chat.ID, 10) != allowedChatID {
					continue
				}
				cbData := strings.TrimSpace(upd.CallbackQuery.Data)
				if isGroupChat && isTelegramWriteCallback(cbData) {
					c.answerTelegramCallback(cfg, upd.CallbackQuery.ID, "群聊模式禁止执行写操作，请改用私聊 Bot")
					continue
				}
				// Acknowledge callback immediately so Telegram client stops spinner before long tasks.
				c.answerTelegramCallback(cfg, upd.CallbackQuery.ID, "已接收指令，正在处理…")
				cmdWG.Add(1)
				go func(data string, cCopy alertWebhookConfig) {
					defer cmdWG.Done()
					defer recoverRuntimePanic("telegram_bot_callback")
					_, reply := c.handleTelegramBotCallback(data)
					deliverSafe(cCopy, reply)
				}(cbData, cfg)
				continue
			}
			if upd.Message == nil {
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
				deliverSafe(cfg, telegramBotReply{HTML: "🔒 安全策略：群聊模式（负 Chat ID）仅允许只读查询指令，写操作请私聊 Bot 或在控制台执行。"})
				continue
			}
			cmdWG.Add(1)
			go func(cName, cArg string, cCopy alertWebhookConfig) {
				defer cmdWG.Done()
				defer recoverRuntimePanic("telegram_bot_cmd")
				reply := c.handleTelegramBotCommandRich(cName, cArg)
				deliverSafe(cCopy, reply)
			}(cmd, arg, cfg)
		}
	}
}
