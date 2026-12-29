package sbctl

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProdReadyWebhookSSRFBlockAndHMACSignature(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	event := M{"id": "evt_1", "title": "测试告警", "severity": "high", "state": "open", "created_at": now()}

	// 1. 本地与内网目标均应被 dialer.Control 阻断。
	for _, privateURL := range []string{
		"http://127.0.0.1:9999/hook",
		"http://10.0.0.5/hook",
		"http://100.64.0.1/hook",
	} {
		s := c.Settings
		s.AlertWebhookURL = privateURL
		if outcome := newAlertWebhook(s).deliver(context.Background(), event); outcome != "DELIVERY_FAILED" {
			t.Fatalf("expected SSRF private address %s blocked with DELIVERY_FAILED, got %q", privateURL, outcome)
		}
	}

	// 2. 配置 AlertWebhookSecret 并使用 RoundTripper 检查 HMAC-SHA256 签名（零真实监听）
	s := c.Settings
	s.AlertWebhookURL = "https://hooks.example.invalid/alert"
	s.AlertWebhookSecret = "prod-ready-hmac-secret"
	hook := newAlertWebhook(s)

	var gotSig string
	var gotBody []byte
	hook.client.Transport = prodReadyRoundTripper(func(r *http.Request) (*http.Response, error) {
		gotSig = r.Header.Get("X-Sbctl-Signature")
		gotBody, _ = io.ReadAll(r.Body)
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader("ok")),
			Header:     make(http.Header),
		}, nil
	})

	if outcome := hook.deliver(context.Background(), event); outcome != "" {
		t.Fatalf("expected mock webhook delivery success, got %q", outcome)
	}
	mac := hmac.New(sha256.New, []byte(s.AlertWebhookSecret))
	mac.Write(gotBody)
	expectedSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if gotSig != expectedSig {
		t.Fatalf("X-Sbctl-Signature mismatch: got %q expected %q", gotSig, expectedSig)
	}
}

func TestProdReadyRotateMasterKeyEndToEndAndFailSafe(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	CreateAdmin(c.Settings, "admin", "管理员", "only-a-test-password")

	draft := draftFor(c)
	draft.ID = "node_rot1"
	draft.Connection.Address = "100.64.0.88"
	draft.PublicHost = "rot1.example.test"
	c.EnrollNode("admin", "rot-enroll-000001", draft, nil, "https://ctrl.example.com", NodeBootstrapOptions{
		Presets: []BootstrapInboundPreset{
			{Protocol: "vless_reality", Port: 443, HandshakeServer: "www.microsoft.com", PrivateKey: "rot-priv-secret", ShortID: "1122334455667788"},
		},
	})
	c.CreateUser("admin", "rot-user-0000001", CreateUser{DisplayName: "轮换用户", GroupIDs: []string{"grp_hk"}}, nil)
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}
	tokSess, admin := LoginWithTOTP(c, "admin", "only-a-test-password", "", "127.0.0.1")
	if tokSess == "" || str(admin["admin_id"]) == "" {
		t.Fatal("failed to create admin session")
	}
	origKeyBytes := read(c.Settings.KeyFile)

	// 1. 失败安全性：主密钥所在目录不可写，必须前置报错 KEY_NOT_WRITABLE 且不损坏原密钥和数据
	keyDir := filepath.Dir(c.Settings.KeyFile)
	check(os.Chmod(keyDir, 0500))
	t.Cleanup(func() { _ = os.Chmod(keyDir, 0700) })
	expectFault(t, "KEY_NOT_WRITABLE", func() {
		RotateMasterKey(c.Settings, "", true)
	})
	check(os.Chmod(keyDir, 0700))
	if string(read(c.Settings.KeyFile)) != string(origKeyBytes) {
		t.Fatal("failed key rotation modified original key file")
	}

	// 2. 正常密钥轮换（--generate 原地原子切换并备份旧密钥）
	rotRes := RotateMasterKey(c.Settings, "", true)
	if !boolean(rotRes["rotated"]) || !exists(str(rotRes["backup_key"])) {
		t.Fatalf("unexpected RotateMasterKey result: %#v", rotRes)
	}
	if string(read(c.Settings.KeyFile)) == string(origKeyBytes) || string(read(str(rotRes["backup_key"]))) != string(origKeyBytes) {
		t.Fatal("expected new master key written and backup key preserving original bytes")
	}

	c2 := NewControl(c.Settings)
	transaction(c2.Settings.ControlDB, false, func(d *DB) {
		if sessCount := integer(d.Value("SELECT count(*) FROM sessions")); sessCount != 0 {
			t.Fatalf("expected all sessions wiped after key rotation, got %d", sessCount)
		}
		dep := bootstrapDeploymentFor(d, draft.ID, c2.Vault)
		if len(dep.Presets) != 1 || dep.Presets[0].PrivateKey != "rot-priv-secret" {
			t.Fatalf("failed to decrypt presets under new master key: %+v", dep.Presets)
		}
	})
	newTok, _ := LoginWithTOTP(c2, "admin", "only-a-test-password", "", "127.0.0.1")
	if newTok == "" {
		t.Fatal("expected admin login to work after master key rotation")
	}
	uID := str((Views{c2.Settings}).Users()[0]["id"])
	subLink := c2.SubscriptionLink("admin", "rot-link-0000001", uID)
	if !strings.Contains(str(subLink["url"]), "/s/") {
		t.Fatalf("expected valid subscription link after rotation, got %#v", subLink)
	}
}
