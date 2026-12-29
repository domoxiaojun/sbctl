package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
)

func TestEvalUpdateInboundUsersLastEndpointRevokesAndGuardsErrors(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	w := NewWorker(c, &fakeTransport{})

	var inb1, inb2 string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		eps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))
		inb1, inb2 = eps[0].InboundID, eps[1].InboundID
	})

	// Create user granted only inb1 directly.
	c.CreateUser("admin", "eval-inb-u1-000001", CreateUser{
		DisplayName: "单入口用户",
		Endpoints:   []EndpointGrant{{NodeID: "node_hk", InboundID: inb1}},
	}, nil)
	c.CreateUser("admin", "eval-inb-u2-000001", CreateUser{
		DisplayName: "禁用测试用户",
		Endpoints:   []EndpointGrant{{NodeID: "node_hk", InboundID: inb2}},
	}, nil)
	w.Step()

	var u1, u2 string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		u1 = str(d.Value("SELECT id FROM users WHERE display_name='单入口用户'"))
		u2 = str(d.Value("SELECT id FROM users WHERE display_name='禁用测试用户'"))
	})

	// 1. INBOUND_NOT_GRANTABLE error guard.
	expectFault(t, "INBOUND_NOT_GRANTABLE", func() {
		c.UpdateInboundUsers("admin", "eval-inb-err-0001", "node_hk", "inb_missing", UpdateInboundUsersInput{AddUserIDs: []string{u1}})
	})

	// 2. USER_DISABLED error guard.
	u2Rev := integer((Views{c.Settings}).User(u2)["revision"])
	c.DisableUser("admin", "eval-inb-dis-u2-01", u2, DisableUser{Revision: &u2Rev, Reason: "禁用"})
	expectFault(t, "USER_DISABLED", func() {
		c.UpdateInboundUsers("admin", "eval-inb-err-0002", "node_hk", inb1, UpdateInboundUsersInput{AddUserIDs: []string{u2}})
	})

	// 3. Removing user's last remaining endpoint transitions subscription to 'revoked'.
	c.UpdateInboundUsers("admin", "eval-inb-rm-last-1", "node_hk", inb1, UpdateInboundUsersInput{RemoveUserIDs: []string{u1}, Reason: "移除唯一入口"})
	w.Step()
	var subState string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		subState = str(d.Value("SELECT state FROM subscriptions WHERE user_id=?", u1))
	})
	if subState != "revoked" {
		t.Fatalf("expected subscription state 'revoked' after removing last endpoint, got %q", subState)
	}

	// 4. NODE_DISABLED error guard.
	nVer := integer(c.NodeConfig("node_hk")["version"])
	c.DisableNode("admin", "eval-inb-dis-node1", "node_hk", NodeDisableInput{Version: &nVer, Reason: "维护"})
	expectFault(t, "NODE_DISABLED", func() {
		c.UpdateInboundUsers("admin", "eval-inb-err-0003", "node_hk", inb1, UpdateInboundUsersInput{AddUserIDs: []string{u1}})
	})
}

func TestEvalSubscriptionTransportsAndDelimiterInjection(t *testing.T) {
	t.Parallel()
	base := func(proto, id, trType, path, host, svc string) M {
		return M{
			"node_id":                "node_hk",
			"node_name":              "香港节点",
			"inbound_id":             id,
			"protocol":               proto,
			"server":                 "hk.example.test",
			"port":                   int64(443),
			"sni":                    "hk.example.test",
			"tls":                    true,
			"uuid":                   "11111111-2222-4333-8444-555555555555",
			"password":               "safe-secret-pass",
			"transport_type":         trType,
			"transport_path":         path,
			"transport_host":         host,
			"transport_service_name": svc,
		}
	}
	eps := []M{
		base("vless", "inb_ws", "ws", "/ws-path", "cdn.example.test", ""),
		base("vless", "inb_up", "httpupgrade", "/up-path", "cdn.example.test", ""),
		base("vless", "inb_vless_grpc", "grpc", "", "", "vless-svc"),
		base("vmess", "inb_grpc", "grpc", "", "", "tun-svc"),
		base("trojan", "inb_h2", "http", "/h2-path", "cdn.example.test", ""),
	}

	files, _ := renderSubscriptions(eps)
	mihomo := files["mihomo.yaml"]
	for _, want := range []string{"ws-opts", "v2ray-http-upgrade: true", "grpc-service-name: tun-svc", "h2-opts", "/ws-path", "/h2-path"} {
		if !strings.Contains(mihomo, want) {
			t.Fatalf("expected mihomo.yaml to contain %q\n%s", want, mihomo)
		}
	}
	var sbDoc M
	if err := json.Unmarshal([]byte(files["sing-box.json"]), &sbDoc); err != nil {
		t.Fatalf("invalid sing-box.json: %v", err)
	}
	rawV2, err := base64.StdEncoding.DecodeString(strings.TrimSpace(files["v2ray.txt"]))
	if err != nil {
		t.Fatalf("invalid base64 v2ray.txt: %v", err)
	}
	v2Text := string(rawV2)
	for _, want := range []string{"type=ws", "type=httpupgrade", "serviceName=vless-svc", "type=http", "vmess://"} {
		if !strings.Contains(v2Text, want) {
			t.Fatalf("expected decoded v2ray.txt to contain %q\n%s", want, v2Text)
		}
	}

	// Delimiter injection guard across critical fields.
	for _, tc := range []struct {
		field, bad string
	}{
		{"route_label", "HK=01"},
		{"server", "bad,host.test"},
		{"password", "pass;word"},
		{"transport_path", "/bad\npath"},
	} {
		injected := base("vless", "inb_bad", "ws", "/ok", "cdn.example.test", "")
		injected[tc.field] = tc.bad
		expectFault(t, "SUBSCRIPTION_INVALID", func() { renderSubscriptions([]M{injected}) })
	}
}

func TestEvalProbeNodeEndpointsSSRFBlockAndIdempotency(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	// Point node_hk TCP endpoint to loopback while keeping production allowPrivateTLSDial=false.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		eps := []Endpoint{
			{InboundID: "inb_loop", Protocol: "anytls", Tag: "anytls-in", Server: "127.0.0.1", Port: 443, SNI: "127.0.0.1"},
			{InboundID: "inb_udp", Protocol: "tuic", Tag: "tuic-in", Server: "127.0.0.1", Port: 443, SNI: "127.0.0.1"},
		}
		d.Exec("UPDATE nodes SET endpoints_json=? WHERE id='node_hk'", string(canonical(eps)))
	})

	first := c.ProbeNodeEndpoints("admin", "eval-probe-ssrf-01", "node_hk")
	if str(first["status"]) != "error" {
		t.Fatalf("expected loopback TCP probe blocked as error, got %#v", first)
	}
	entries := array(first["entries"])
	if len(entries) != 2 {
		t.Fatalf("expected 2 probe entries, got %d", len(entries))
	}
	tcpEntry := mapping(entries[0])
	if boolean(tcpEntry["reachable"]) || !strings.Contains(str(tcpEntry["error"]), "保留地址") {
		t.Fatalf("expected SSRF block message on loopback endpoint, got %#v", tcpEntry)
	}
	if str(mapping(entries[1])["status"]) != "udp_skipped" {
		t.Fatalf("expected UDP endpoint skipped, got %#v", entries[1])
	}

	// Idempotency replay returns identical checked_at timestamp without re-probing.
	second := c.ProbeNodeEndpoints("admin", "eval-probe-ssrf-01", "node_hk")
	if str(second["checked_at"]) != str(first["checked_at"]) {
		t.Fatalf("expected idempotent replay with matching checked_at, got %q vs %q", second["checked_at"], first["checked_at"])
	}
}
