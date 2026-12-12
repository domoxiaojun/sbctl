package sbctl

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"syscall"
	"time"
)

type alertWebhook struct {
	dbPath string
	url    string
	format string
	chatID string
	secret string
	route  string
	client http.Client
}

func newAlertWebhook(s Settings) *alertWebhook {
	hook := &alertWebhook{
		dbPath: s.ControlDB,
		url:    s.AlertWebhookURL,
		format: s.AlertWebhookFormat,
		chatID: s.AlertWebhookChatID,
		secret: s.AlertWebhookSecret,
	}
	if hook.url != "" {
		routeSource := hook.url
		if hook.format != "" && hook.format != "json" {
			routeSource += "|" + hook.format + "|" + hook.chatID
		}
		hook.route = hash([]byte(routeSource))
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	dialer.Control = func(network, address string, rawConn syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errors.New("目标 Webhook 地址无效")
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || isBlockedTLSProbeIP(addr) {
			return errors.New("禁止向本机或内网保留地址投递告警 Webhook")
		}
		return nil
	}
	hook.client.Timeout = 5 * time.Second
	hook.client.Transport = &http.Transport{
		DialContext:           dialer.DialContext,
		TLSHandshakeTimeout:   5 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
	}
	hook.client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return hook
}

// Current incidents seed a newly configured destination. Unsent events never move between endpoints.
func (h *alertWebhook) configure() {
	transaction(h.dbPath, true, func(d *DB) {
		if str(d.Value("SELECT value FROM meta WHERE key='alert-webhook-route'")) == h.route {
			return
		}
		d.Exec("DELETE FROM alert_webhook_events")
		d.Exec("DELETE FROM alert_webhook_incidents")
		if h.route == "" {
			d.Exec("DELETE FROM meta WHERE key='alert-webhook-route'")
			return
		}
		putMeta(d, "alert-webhook-route", h.route)
		d.Exec("INSERT INTO alert_webhook_incidents(alert_id) SELECT id FROM alerts WHERE state IN ('open','acknowledged')")
		d.Exec("INSERT INTO alert_webhook_events(alert_id,category,node_id,severity,state,started_at) SELECT * FROM alert_webhook_current ORDER BY alert_id")
	})
}

func (h *alertWebhook) step(ctx context.Context) bool {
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
		delay := min(int64(900), 5<<min(integer(event["attempts"]), 8))
		d.Exec("UPDATE alert_webhook_events SET lease='',available_at=unixepoch()+?,last_error=? WHERE event_id=? AND lease=?", delay, failure, event["event_id"], lease)
	})
	return true
}

func (h *alertWebhook) deliver(ctx context.Context, event M) string {
	// Allowlist fields before they cross the operator-configured delivery boundary.
	kind := str(event["category"])
	if !contains([]string{"telemetry", "billing", "node-operation", "config-sync", "subscription", "auto-drain", "user-quota", "tls-expiry"}, kind) {
		kind = "other"
	}
	severity := str(event["severity"])
	if !contains([]string{"low", "medium", "high", "critical"}, severity) {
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
		stateLabel := "告警触发"
		if str(event["state"]) == "resolved" {
			stateLabel = "告警已恢复"
		}
		nodeLabel := "全局系统"
		if identityRE.MatchString(node) {
			nodeLabel = node
			_ = Attempt(func() {
				transaction(h.dbPath, false, func(d *DB) {
					if name := str(d.Value("SELECT name FROM nodes WHERE id=?", node)); name != "" {
						nodeLabel = fmt.Sprintf("%s (%s)", name, node)
					}
				})
			})
		}
		title := fmt.Sprintf("[sbctl] %s · %s", stateLabel, kind)
		summary := fmt.Sprintf("%s | 节点: %s | 类别: %s | 级别: %s | 持续: %ds", stateLabel, nodeLabel, kind, severity, dur)
		switch h.format {
		case "slack":
			body = M{"text": summary}
		case "bark":
			body = M{"title": title, "body": summary, "group": "sbctl"}
		case "telegram":
			body = M{"chat_id": h.chatID, "text": title + "\n" + summary}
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
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return fmt.Sprintf("HTTP_%d", response.StatusCode)
	}
	return ""
}

func (h *alertWebhook) run(ctx context.Context) {
	for ctx.Err() == nil {
		worked := false
		if err := Attempt(func() { worked = h.step(ctx) }); err != nil {
			logInternalError("alert_webhook", err)
		}
		if !worked && stopped(ctx, time.Second) {
			return
		}
	}
}
