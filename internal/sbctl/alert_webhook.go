package sbctl

import (
	"net/http"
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
	Enabled                *bool   `json:"enabled,omitempty"`
	Format                 string  `json:"format,omitempty"`
	URL                    string  `json:"url,omitempty"`
	ClearURL               bool    `json:"clear_url,omitempty"`
	ChatID                 *string `json:"chat_id,omitempty"`
	Secret                 string  `json:"secret,omitempty"`
	ClearSecret            bool    `json:"clear_secret,omitempty"`
	SubscriptionNaming     string  `json:"subscription_naming,omitempty"`
	SubscriptionRulePreset string  `json:"subscription_rule_preset,omitempty"`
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
