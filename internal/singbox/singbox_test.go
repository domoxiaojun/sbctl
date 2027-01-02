package singbox

import "testing"

func TestParseOutboundsSanitizeAndKeygen(t *testing.T) {
	t.Parallel()
	res := ParseMultiFormatOutbounds("ss://YWVzLTI1Ni1nY206c2VjcmV0@198.51.100.10:8388#HK-Landing")
	if len(res.Items) != 1 || res.Items[0].Protocol != "shadowsocks" || res.Items[0].Port != 8388 {
		t.Fatalf("unexpected parsed outbound: %+v", res)
	}
	redacted := SanitizeConfig(res.Items[0].Outbound)
	if str(redacted["password"]) != "••••••" {
		t.Fatalf("expected redacted password, got %+v", redacted)
	}
	kp := GenerateKeypair("reality")
	if str(kp["private_key"]) == "" || str(kp["public_key"]) == "" {
		t.Fatalf("expected valid reality keypair, got %+v", kp)
	}
}

func TestSingboxAuditRegressions(t *testing.T) {
	t.Parallel()
	// H-10: Clash string bandwidth like "500 Mbps" must not panic or abort batch parsing.
	clashYAML := "proxies:\n  - name: Hy2-A\n    type: hysteria2\n    server: 198.51.100.1\n    port: 443\n    password: secret\n    up: 100 Mbps\n    down: 500 Mbps\n"
	res := ParseMultiFormatOutbounds(clashYAML)
	if len(res.Items) != 1 || res.Items[0].Protocol != "hysteria2" {
		t.Fatalf("expected hysteria2 parsed cleanly, got %+v", res)
	}
	// P0-3: ValidateSafeOutboundMap rejects tor and host path fields.
	for _, bad := range []M{
		{"type": "tor", "tag": "t"},
		{"type": "ssh", "tag": "s", "server": "198.51.100.1", "server_port": 22, "private_key_path": "/etc/shadow"},
	} {
		if err := ValidateSafeOutboundMap(bad); err == nil {
			t.Fatalf("expected dangerous outbound rejected: %+v", bad)
		}
	}
	// H-11: SanitizeConfig keeps peer_public_key while redacting private keys and URL query secrets.
	san := SanitizeConfig(M{
		"peer_public_key": "pub-wg-123",
		"private_key":     "priv-wg-secret",
		"obfs":            "legacy-hy1-pass",
		"url":             "https://user:pass@example.com/hook?token=abc",
	})
	if str(san["peer_public_key"]) != "pub-wg-123" || str(san["private_key"]) != "••••••" || str(san["obfs"]) != "••••••" {
		t.Fatalf("unexpected sanitize result: %+v", san)
	}
	if str(san["url"]) != "https://••••••@example.com/hook?token=••••••" {
		t.Fatalf("expected URL credentials redacted, got %q", str(san["url"]))
	}
}
