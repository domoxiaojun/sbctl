package sbctl

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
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

type telegramUpdate struct {
	UpdateID int64 `json:"update_id"`
	Message  *struct {
		Date int64  `json:"date"`
		Text string `json:"text"`
		Chat struct {
			ID int64 `json:"id"`
		} `json:"chat"`
	} `json:"message"`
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

func (c *Control) handleTelegramBotCommand(cmd, arg string) string {
	switch cmd {
	case "/start", "/help":
		return strings.Join([]string{
			"🤖 <b>sbctl 双向运维机器人</b>",
			"• <code>/status</code> — 舰队在线率、实时速率、活跃连接与告警概览",
			"• <code>/nodes</code> — 各节点在线状态、延迟、流量与隔离状态",
			"• <code>/users</code> — 活跃用户概览与近 30 天用量 Top 5",
			"• <code>/alerts</code> — 查看当前未处理告警",
			"• <code>/ackall</code> — 一键确认全部未处理告警",
			"• <code>/probe</code> — 立即触发全节点延迟巡检并回传",
			"• <code>/backup</code> — 立即创建主控双库加密快照",
			"• <code>/ip &lt;地址&gt;</code> — 调用主控高精度离线库查归属地与 ASN",
		}, "\n")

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
		return strings.Join([]string{
			fmt.Sprintf("📊 <b>sbctl 舰队实时状态</b>（v%s）", html.EscapeString(Version)),
			fmt.Sprintf("• 节点在线：<b>%d / %d</b>（总计 %d，故障隔离 %d）", onlineNodes, enabledNodes, totalNodes, isolatedNodes),
			fmt.Sprintf("• 实时速率：↑ %s · ↓ %s", html.EscapeString(formatTelegramRate(upBps)), html.EscapeString(formatTelegramRate(downBps))),
			fmt.Sprintf("• 活跃连接：<b>%d</b> · 启用用户：<b>%d</b>", activeConns, activeUsers),
			fmt.Sprintf("• 待处理告警：<b>%d</b> 条", openAlerts),
			fmt.Sprintf("• 高精 IP 库：%s", html.EscapeString(geoState)),
		}, "\n")

	case "/nodes":
		views := Views{c.Settings}
		onlineMap := map[string]bool{}
		for _, n := range views.Nodes() {
			onlineMap[str(n["id"])] = str(n["status"]) == "online"
		}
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
				latStr := ""
				if p := d.One("SELECT min_latency_ms,reachable_count,total_tcp_count FROM node_probe_history WHERE node_id=? ORDER BY id DESC LIMIT 1", nid); p != nil {
					if integer(p["reachable_count"]) > 0 && integer(p["min_latency_ms"]) > 0 {
						latStr = fmt.Sprintf(" · %dms", integer(p["min_latency_ms"]))
					} else if integer(p["total_tcp_count"]) > 0 && integer(p["reachable_count"]) == 0 {
						latStr = " · 探测失败"
					}
				}
				lines = append(lines, fmt.Sprintf("%s <b>%s</b> [%s] %s%s",
					icon, html.EscapeString(str(n["name"])), html.EscapeString(str(n["region"])), stateText, latStr))
			}
		})
		return strings.Join(lines, "\n")

	case "/users":
		views := Views{c.Settings}
		var activeCnt, disabledCnt int64
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			activeCnt = integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'"))
			disabledCnt = integer(d.Value("SELECT count(*) FROM users WHERE status='disabled'"))
		})
		report := views.ManagedUserTraffic(url.Values{})
		items, _ := report["items"].([]M)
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
				name := str(u["display_name"])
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
		return strings.Join(lines, "\n")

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
			return "✅ 当前无未处理告警，舰队状态健康。"
		}
		header := fmt.Sprintf("🚨 <b>待处理告警（共 %d 条，展示最近 %d 条）</b>\n回复 <code>/ackall</code> 可一键确认全部：", totalOpen, len(lines))
		return header + "\n" + strings.Join(lines, "\n")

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
			return "✅ 当前没有待确认的告警。"
		}
		return fmt.Sprintf("✅ 已确认全部 <b>%d</b> 条待处理告警。", acked)

	case "/probe":
		var nodes []M
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			nodes = d.Rows("SELECT id,name FROM nodes WHERE enabled=1 ORDER BY name,id")
		})
		if len(nodes) == 0 {
			return "暂无已启用节点可供巡检。"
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
				if str(ep["status"]) == "skipped" {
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
		return strings.Join(lines, "\n")

	case "/backup":
		var res M
		err := Attempt(func() {
			res = c.TriggerBackup("telegram-bot", "tg-backup-"+identifier("bk"))
		})
		if err != nil {
			return "❌ 创建主控备份失败：" + html.EscapeString(PublicFault(err).Message)
		}
		return fmt.Sprintf("🗄 <b>主控双库加密快照已创建</b>\n• 快照名：<code>%s</code>\n• 大小：%s（如已开启异地备份将自动后台推送）",
			html.EscapeString(str(res["snapshot"])), html.EscapeString(formatHumanBytes(integer(res["size_bytes"]))))

	case "/ip":
		if strings.TrimSpace(arg) == "" {
			return "用法：<code>/ip 1.1.1.1</code> 或 <code>/ip 2400:3200::1</code>"
		}
		var res M
		err := Attempt(func() {
			res = c.LookupIPGeo(arg)
		})
		if err != nil {
			return "❌ IP 查询失败：" + html.EscapeString(PublicFault(err).Message)
		}
		norm := str(res["normalized_ip"])
		fam := strings.ToUpper(str(res["family"]))
		lbl := str(res["label"])
		if lbl == "" {
			lbl = "离线库未命中（请先在控制台拉取高精度库）"
		}
		lines := []string{
			fmt.Sprintf("🌍 <b>离线高精度 IP 查询</b>"),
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
		return strings.Join(lines, "\n")

	default:
		return "未识别指令 <code>" + html.EscapeString(cmd) + "</code>，发送 <code>/help</code> 查看可用运维命令。"
	}
}

func (c *Control) runTelegramBotLoop(ctx context.Context) {
	defer recoverRuntimePanic("telegram_bot_loop")
	var offset int64
	startedAt := time.Now().Unix()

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
		q.Set("allowed_updates", `["message"]`)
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
		for _, upd := range parsed.Result {
			if upd.UpdateID >= offset {
				offset = upd.UpdateID + 1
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
			reply := c.handleTelegramBotCommand(cmd, arg)
			if reply != "" {
				_, _, _ = c.deliverNotificationMessage(cfg, "", reply, reply, "telegram_bot_reply")
			}
		}
	}
}
