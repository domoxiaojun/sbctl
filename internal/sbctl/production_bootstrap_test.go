package sbctl

import (
	"fmt"
	"regexp"
	"strings"
	"testing"
)

func TestProdReadyAsyncGroupAndResetSubscriptionRefresh(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()

	// 插入 node_sg 并写入可用入站，用于触发组内节点变更刷新
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		hkEps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))
		sgEps := make([]Endpoint, 0, len(hkEps))
		for i, ep := range hkEps {
			ep.InboundID = fmt.Sprintf("inb_sg_%d", i+1)
			ep.Tag = fmt.Sprintf("sg-%s", ep.Tag)
			sgEps = append(sgEps, ep)
		}
		zeros := strings.Repeat("0", 64)
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,enabled,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,1,?)",
			"node_sg", "SG测试节点", "sg", "新加坡", "100.64.0.29", "sg.example.test", `{"address":"100.64.0.29","version":"1.14.4-sbctl.3"}`, string(canonical(sgEps)), zeros, "sha256:"+zeros, now())
	})

	// 1. <= 10 名用户：SaveGroup 同步刷新
	c.SaveGroup("admin", "grp-sync-init-001", SaveGroupInput{ID: "grp_sync", Name: "同步测试组", NodeIDs: []string{"node_hk", "node_sg"}})
	for i := 1; i <= 2; i++ {
		c.CreateUser("admin", fmt.Sprintf("sync-user-%02d-00001", i), CreateUser{DisplayName: fmt.Sprintf("同步用户%d", i), GroupIDs: []string{"grp_sync"}}, nil)
	}
	w := NewWorker(c, &fakeTransport{})
	for w.Step() {
	}

	c.SaveGroup("admin", "grp-sync-trim-001", SaveGroupInput{ID: "grp_sync", Name: "同步测试组", NodeIDs: []string{"node_hk"}})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		pending := integer(d.Value("SELECT count(*) FROM subscriptions s JOIN grants g ON g.user_id=s.user_id WHERE g.group_id='grp_sync' AND s.state<>'published'"))
		if pending != 0 {
			t.Fatalf("expected <=10 affected users to publish synchronously on SaveGroup, pending=%d", pending)
		}
	})

	// 2. > 10 名用户（12 名）：SaveGroup 异步交由 Worker 刷新，不阻塞请求
	c.SaveGroup("admin", "grp-async-init-01", SaveGroupInput{ID: "grp_async", Name: "异步测试组", NodeIDs: []string{"node_hk", "node_sg"}})
	for i := 1; i <= 12; i++ {
		c.CreateUser("admin", fmt.Sprintf("async-user-%02d-0001", i), CreateUser{DisplayName: fmt.Sprintf("异步用户%d", i), GroupIDs: []string{"grp_async"}}, nil)
	}
	for w.Step() {
	}

	c.SaveGroup("admin", "grp-async-trim-01", SaveGroupInput{ID: "grp_async", Name: "异步测试组", NodeIDs: []string{"node_hk"}})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		pending := integer(d.Value("SELECT count(*) FROM subscriptions s JOIN grants g ON g.user_id=s.user_id WHERE g.group_id='grp_async' AND s.state='pending'"))
		if pending != 12 {
			t.Fatalf("expected >10 affected users to defer publication asynchronously, got pending=%d", pending)
		}
	})
	for w.Step() {
	}
	w.Reconcile()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		pending := integer(d.Value("SELECT count(*) FROM subscriptions s JOIN grants g ON g.user_id=s.user_id WHERE g.group_id='grp_async' AND s.state<>'published'"))
		if pending != 0 {
			t.Fatalf("expected worker reconcile to publish all deferred async group users, remaining=%d", pending)
		}
	})

	// 3. ResetSubscription 立即吊销旧链接并同步发布新链接
	var uid string
	var rev, gen int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT u.id,u.revision,s.generation FROM users u JOIN subscriptions s ON s.user_id=u.id JOIN grants g ON g.user_id=u.id WHERE g.group_id='grp_sync' LIMIT 1")
		uid, rev, gen = str(row["id"]), integer(row["revision"]), integer(row["generation"])
	})
	oldTok := strings.Split(str(c.SubscriptionLink("admin", "reset-sub-old-001", uid)["url"]), "/")[4]
	resetRes := c.ResetSubscription("admin", "reset-sub-act-001", uid, ResetSubscription{Revision: &rev, Generation: &gen, Reason: "轮换订阅链接"})
	if integer(resetRes["generation"]) != gen+1 {
		t.Fatalf("expected generation %d, got %v", gen+1, resetRes["generation"])
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(oldTok, "surge.conf") })
	newTok := strings.Split(str(c.SubscriptionLink("admin", "reset-sub-new-001", uid)["url"]), "/")[4]
	if newTok == oldTok || len(c.Public.Read(newTok, "surge.conf")) == 0 {
		t.Fatal("expected new subscription token published immediately after ResetSubscription")
	}
}

func TestProdReadyEncryptedBindingPresetsAndBootstrapping(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	draft := draftFor(c)
	draft.ID = "node_enc_preset"
	draft.Name = "加密预设节点"
	draft.Connection.Address = "100.64.0.99"
	draft.PublicHost = "enc-preset.example.test"

	plainPriv := "super-secret-reality-priv-key"
	plainPass := "cGxhaW4tc3MyMDIyLXNlY3JldC1wYXNzd29yZA=="

	c.EnrollNode("admin", "enroll-enc-preset-1", draft, nil, "https://ctrl.example.com", NodeBootstrapOptions{
		Presets: []BootstrapInboundPreset{
			{Protocol: "vless_reality", Port: 443, HandshakeServer: "www.microsoft.com", PrivateKey: plainPriv, ShortID: "0102030405060708"},
			{Protocol: "shadowsocks_2022", Port: 8388, Method: "2022-blake3-aes-128-gcm", ServerPassword: plainPass},
		},
	})

	var rawBinding string
	var decoded bootstrapDeployment
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rawBinding = str(d.Value("SELECT binding_json FROM node_management WHERE node_id=?", draft.ID))
		decoded = bootstrapDeploymentFor(d, draft.ID, c.Vault)
	})

	if strings.Contains(rawBinding, plainPriv) || strings.Contains(rawBinding, plainPass) {
		t.Fatal("binding_json stored plaintext secrets instead of enc: ciphertext")
	}
	rawPresets := array(object([]byte(rawBinding))["bootstrap_presets"])
	if len(rawPresets) != 2 ||
		!strings.HasPrefix(str(mapping(rawPresets[0])["private_key"]), "enc:") ||
		!strings.HasPrefix(str(mapping(rawPresets[1])["server_password"]), "enc:") {
		t.Fatalf("expected enc: prefixes in raw stored presets: %#v", rawPresets)
	}
	if len(decoded.Presets) != 2 || decoded.Presets[0].PrivateKey != plainPriv || decoded.Presets[1].ServerPassword != plainPass {
		t.Fatalf("expected bootstrapDeploymentFor to decrypt presets cleanly, got %+v", decoded.Presets)
	}
}

func TestProdReadyArgon2OutsideTxAndRecoveryCodes16Hex(t *testing.T) {
	c := testControl(t)
	CreateAdmin(c.Settings, "admin", "管理员", "initial-password-1")

	plain, hashes := generateRecoveryCodes(4)
	if len(plain) != 4 || len(hashes) != 4 {
		t.Fatalf("unexpected recovery codes count: plain=%d hashes=%d", len(plain), len(hashes))
	}
	codeRe := regexp.MustCompile(`^[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}-[0-9A-F]{4}$`)
	for _, code := range plain {
		if !codeRe.MatchString(code) {
			t.Fatalf("expected 16-hex recovery code format, got %q", code)
		}
	}
	normalizedInput := strings.ToLower(strings.ReplaceAll(plain[0], "-", ""))
	ok, rem := verifyAndConsumeRecoveryCode(hashes, normalizedInput)
	if !ok || len(rem) != 3 {
		t.Fatalf("expected recovery code consume success, ok=%v rem=%d", ok, len(rem))
	}
	if okReuse, _ := verifyAndConsumeRecoveryCode(rem, plain[0]); okReuse {
		t.Fatal("consumed recovery code succeeded a second time")
	}

	// 兼容旧版 8-hex 格式（不带或带连字符同样通过归一化校验）
	legacyPlain := "A1B2-C3D4"
	okLegacy, _ := verifyAndConsumeRecoveryCode([]string{hash([]byte("totp-recovery:A1B2C3D4"))}, legacyPlain)
	if !okLegacy {
		t.Fatal("expected legacy 8-hex recovery code format to remain verifiable")
	}

	// ChangeAdminPassword + LoginWithTOTP（Argon2id 在写事务外运行）
	tok1, admin1 := LoginWithTOTP(c, "admin", "initial-password-1", "", "127.0.0.1")
	if tok1 == "" || str(admin1["admin_id"]) == "" {
		t.Fatal("expected initial login success")
	}
	c.ChangeAdminPassword(str(admin1["admin_id"]), tok1, "chg-pw-req-00001", "initial-password-1", "updated-password-2", "127.0.0.1")
	expectFault(t, "LOGIN_FAILED", func() {
		LoginWithTOTP(c, "admin", "initial-password-1", "", "127.0.0.1")
	})
	tok2, _ := LoginWithTOTP(c, "admin", "updated-password-2", "", "127.0.0.1")
	if tok2 == "" {
		t.Fatal("expected login with updated password to succeed")
	}
}
