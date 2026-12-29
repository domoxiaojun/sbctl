package sbctl

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestNotificationSettingsEncryptedAndSubscriptionNamingAndNodeURIs(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := &fakeTransport{}
	w := NewWorker(c, tr)

	// Reject loopback/private IP when SSRF guard is active.
	enabled := true
	chatID := "-100999888"
	expectFault(t, "INVALID_REQUEST", func() {
		c.SaveNotificationSettings("admin", "notif-ssrf-reject-01", NotificationSettingsInput{
			Enabled: &enabled,
			Format:  "json",
			URL:     "https://127.0.0.1/hook",
		})
	})

	// Spin up local TLS test receiver and allow test transport.
	var receivedBody []byte
	var receivedSig string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		receivedSig = r.Header.Get("X-Sbctl-Signature")
		receivedBody, _ = io.ReadAll(r.Body)
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()
	c.allowPrivateTLSDial = true
	c.alertWebhookTransport = srv.Client().Transport

	secretToken := "super-secret-bot-token-xyz"
	hmacSecret := "super-secret-hmac-key-999"
	tgURL := srv.URL + "/bot" + secretToken + "/sendMessage"

	// Create user first and publish default (node_id) subscription.
	c.CreateUser("admin", "naming-user-create-1", CreateUser{DisplayName: "命名测试", GroupIDs: []string{"grp_hk"}}, nil)
	uid := str(Views{c.Settings}.Users()[0]["id"])
	for w.Step() {
	}
	w.Reconcile()

	// Default subscription uses node_id naming and includes single-node URIs.
	linkBefore := c.SubscriptionLink("admin", "naming-link-before-1", uid)
	rawNodesBefore, ok := linkBefore["nodes"].([]M)
	if !ok || len(rawNodesBefore) == 0 {
		t.Fatalf("expected non-empty nodes array in SubscriptionLink, got %#v", linkBefore["nodes"])
	}
	if !strings.HasPrefix(str(rawNodesBefore[0]["name"]), "node_hk-") {
		t.Fatalf("expected default node_id naming, got %q", str(rawNodesBefore[0]["name"]))
	}

	// Save Telegram notification config + switch subscription_naming to node_name.
	saved := c.SaveNotificationSettings("admin", "notif-save-tg-00001", NotificationSettingsInput{
		Enabled:            &enabled,
		Format:             "telegram",
		URL:                tgURL,
		ChatID:             &chatID,
		Secret:             hmacSecret,
		SubscriptionNaming: "node_name",
	})
	if !boolean(saved["enabled"]) || str(saved["source"]) != "panel" || str(saved["subscription_naming"]) != "node_name" {
		t.Fatalf("unexpected saved notification settings: %#v", saved)
	}
	if strings.Contains(str(saved["url_masked"]), secretToken) {
		t.Fatalf("url_masked leaked bot token: %q", str(saved["url_masked"]))
	}
	if !strings.Contains(str(saved["url_masked"]), "/bot••••••/sendMessage") {
		t.Fatalf("expected masked telegram path, got %q", str(saved["url_masked"]))
	}

	// Verify secrets are encrypted at rest in SQLite meta table (never plaintext).
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rawMeta := str(d.Value("SELECT value FROM meta WHERE key=?", alertWebhookMetaKey))
		if !strings.HasPrefix(rawMeta, "enc:") {
			t.Fatalf("expected encrypted meta value, got %q", rawMeta)
		}
		if strings.Contains(rawMeta, secretToken) || strings.Contains(rawMeta, hmacSecret) {
			t.Fatalf("plaintext secret leaked in SQLite meta!")
		}
	})

	// Test notification delivery and verify HMAC-SHA256 signature & Telegram payload.
	testRes := c.TestNotificationSettings("admin", "notif-test-send-0001")
	if !boolean(testRes["delivered"]) || integer(testRes["status_code"]) != 200 {
		t.Fatalf("expected delivered test notification, got %#v", testRes)
	}
	mac := hmac.New(sha256.New, []byte(hmacSecret))
	_, _ = mac.Write(receivedBody)
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if receivedSig != wantSig {
		t.Fatalf("HMAC signature mismatch: got %q want %q", receivedSig, wantSig)
	}
	if !strings.Contains(string(receivedBody), `"chat_id":"-100999888"`) {
		t.Fatalf("expected telegram chat_id in payload, got %s", string(receivedBody))
	}

	// Subscription link now reflects friendly node_name ("香港 · AnyTLS" / "香港 · TUIC")!
	linkAfter := c.SubscriptionLink("admin", "naming-link-after-01", uid)
	rawNodesAfter, ok := linkAfter["nodes"].([]M)
	if !ok || len(rawNodesAfter) == 0 {
		t.Fatalf("expected non-empty nodes array after naming switch, got %#v", linkAfter["nodes"])
	}
	if !strings.Contains(str(rawNodesAfter[0]["name"]), " · ") || strings.HasPrefix(str(rawNodesAfter[0]["name"]), "node_hk-") {
		t.Fatalf("expected friendly node_name format, got %q", str(rawNodesAfter[0]["name"]))
	}
	if !strings.Contains(str(rawNodesAfter[0]["uri"]), "://") {
		t.Fatalf("expected valid node URI, got %q", str(rawNodesAfter[0]["uri"]))
	}
}
