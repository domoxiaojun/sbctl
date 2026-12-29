package sbctl

import (
	"github.com/pelletier/go-toml/v2"

	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestPhase3LiveConnectionRateAndSorting(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	reg := c.CreateAgentRegistration("admin", "phase3-live-reg-001", "node_hk")
	tok := str(c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        strings.Repeat("k", 40),
	}, "100.70.0.10")["agent_token"])

	t2 := time.Now().UTC().Truncate(time.Millisecond)
	t1 := t2.Add(-4 * time.Second)

	sendLive := func(sampledAt time.Time, seq int64, items []TrafficConnection) {
		snap := historySnapshot(seq, sampledAt.Format(time.RFC3339Nano), "1000", "2000")
		c.AgentTelemetry(tok, M{
			"node_id":  "node_hk",
			"snapshot": snap,
			"live": M{
				"sampled_at":         sampledAt.Format(time.RFC3339Nano),
				"upload_bps":         600,
				"download_bps":       1200,
				"active_connections": len(items),
				"rate_valid":         true,
				"active_items":       items,
			},
		})
	}

	sendLive(t1, 1, []TrafficConnection{
		{ID: "c-slow", Inbound: "anytls-in", Upload: "1000", Download: "1000", StartedAt: t1.Add(-10 * time.Second).Format(time.RFC3339Nano)},
		{ID: "c-fast", Inbound: "tuic-in", Upload: "500", Download: "500", StartedAt: t1.Add(-10 * time.Second).Format(time.RFC3339Nano)},
		{ID: "c-idle", Inbound: "anytls-in", Upload: "5000000", Download: "9000000", StartedAt: t1.Add(-60 * time.Second).Format(time.RFC3339Nano)},
	})
	sendLive(t2, 2, []TrafficConnection{
		{ID: "c-slow", Inbound: "anytls-in", Upload: "1400", Download: "1800", StartedAt: t1.Add(-10 * time.Second).Format(time.RFC3339Nano)},
		{ID: "c-fast", Inbound: "tuic-in", Upload: "2500", Download: "4500", StartedAt: t1.Add(-10 * time.Second).Format(time.RFC3339Nano)},
		{ID: "c-idle", Inbound: "anytls-in", Upload: "5000000", Download: "9000000", StartedAt: t1.Add(-60 * time.Second).Format(time.RFC3339Nano)},
	})

	snap := c.hub().LiveSnapshot([]string{"node_hk"})
	raw := object(canonical(snap))
	active := array(raw["active_items"])
	if len(active) != 3 {
		t.Fatalf("expected 3 active items, got %d", len(active))
	}
	first := mapping(active[0])
	second := mapping(active[1])
	third := mapping(active[2])
	if str(first["connection_id"]) != "c-fast" || integer(first["upload_bps"]) != 500 || integer(first["download_bps"]) != 1000 {
		t.Fatalf("unexpected fastest connection: %v", first)
	}
	if str(second["connection_id"]) != "c-slow" || integer(second["upload_bps"]) != 100 || integer(second["download_bps"]) != 200 {
		t.Fatalf("unexpected second connection: %v", second)
	}
	if str(third["connection_id"]) != "c-idle" || integer(third["upload_bps"]) != 0 || integer(third["download_bps"]) != 0 {
		t.Fatalf("idle high-byte connection should sort after active-rate items: %v", third)
	}
}

func TestPhase3RichAlertWebhooksAndAutoDrainCategory(t *testing.T) {
	c := testControl(t)
	var mu sync.Mutex
	var payloads []M
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		payloads = append(payloads, object(b))
		mu.Unlock()
		w.WriteHeader(200)
	}))
	defer srv.Close()

	// 验证 Settings 合法格式校验与拒绝非法格式
	cfgPath := filepath.Join(t.TempDir(), "server.toml")
	cfgSettings := c.Settings
	cfgSettings.AlertWebhookURL = "https://hooks.example.com/notify"
	cfgSettings.AlertWebhookFormat = "telegram"
	cfgSettings.AlertWebhookChatID = "-100123456"
	cfgBytes, err := toml.Marshal(cfgSettings)
	check(err)
	atomicWrite(cfgPath, cfgBytes, 0600)
	t.Setenv("SBCTL_CONFIG", cfgPath)
	loaded := LoadSettings()
	if loaded.AlertWebhookFormat != "telegram" || loaded.AlertWebhookChatID != "-100123456" {
		t.Fatalf("unexpected loaded webhook settings: %+v", loaded)
	}
	cfgSettings.AlertWebhookFormat = "discord"
	badBytes, err := toml.Marshal(cfgSettings)
	check(err)
	atomicWrite(cfgPath, badBytes, 0600)
	expectFault(t, "CONFIG_INVALID", func() { LoadSettings() })

	event := M{
		"event_id":    int64(101),
		"alert_id":    "alert_1",
		"category":    "auto-drain",
		"node_id":     "node_hk",
		"severity":    "high",
		"state":       "open",
		"started_at":  int64(1735689540),
		"occurred_at": int64(1735689600),
	}

	for _, tc := range []struct {
		format string
		chatID string
		check  func(M)
	}{
		{
			format: "",
			check: func(m M) {
				if len(m) != 7 || str(m["type"]) != "auto-drain" {
					t.Fatalf("default json payload must keep exact 7 fields: %v", m)
				}
			},
		},
		{
			format: "slack",
			check: func(m M) {
				if !strings.Contains(str(m["text"]), "香港") {
					t.Fatalf("slack payload missing node human name: %v", m)
				}
			},
		},
		{
			format: "bark",
			check: func(m M) {
				if str(m["group"]) != "sbctl" || !strings.Contains(str(m["body"]), "auto-drain") {
					t.Fatalf("unexpected bark payload: %v", m)
				}
			},
		},
		{
			format: "telegram",
			chatID: "-100999",
			check: func(m M) {
				if str(m["chat_id"]) != "-100999" || !strings.Contains(str(m["text"]), "香港") {
					t.Fatalf("unexpected telegram payload: %v", m)
				}
			},
		},
	} {
		s := c.Settings
		s.AlertWebhookURL = srv.URL
		s.AlertWebhookFormat = tc.format
		s.AlertWebhookChatID = tc.chatID
		hook := newAlertWebhook(s)
		hook.client = *srv.Client()
		hook.url = srv.URL
		if errCode := hook.deliver(context.Background(), event); errCode != "" {
			t.Fatalf("format %q deliver failed: %s", tc.format, errCode)
		}
		mu.Lock()
		got := payloads[len(payloads)-1]
		mu.Unlock()
		tc.check(got)
	}
}
