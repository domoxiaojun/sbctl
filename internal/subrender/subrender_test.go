package subrender

import (
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestProfileRenderingNegotiationAndRedaction(t *testing.T) {
	t.Parallel()
	req := httptest.NewRequest("GET", "/s/tok", nil)
	req.Header.Set("User-Agent", "Surge iOS/3200")
	if got := NegotiateFile(req); got != "surge.conf" {
		t.Fatalf("expected surge.conf for Surge UA, got %s", got)
	}
	proxies := []M{{"name": "HK-01", "type": "ss", "server": "198.51.100.1", "port": 443, "cipher": "aes-256-gcm", "password": "secret-password"}}
	clash := BuildClashFullProfile(proxies, "balanced")
	if !ValidateSyntax("clash.yaml", []byte(clash)) {
		t.Fatal("generated clash profile failed syntax validation")
	}
	redacted := RedactContent("clash.yaml", []byte(clash))
	if strings.Contains(redacted, "secret-password") {
		t.Fatalf("expected secret password redacted: %s", redacted)
	}
	f := ParseFilter(url.Values{"region": {"hk"}, "protocol": {"ss"}})
	if !f.Active() || DetectClient("Clash.Meta/1.18") != "Mihomo" {
		t.Fatalf("unexpected filter or UA detection")
	}
}

func TestSubrenderAuditRegressions(t *testing.T) {
	t.Parallel()
	// H-12: v2ray.txt redaction must strip query secrets & vmess/legacy ss secrets cleanly.
	raw := "hysteria2://pass123@198.51.100.1:443?obfs=salamander&obfs-password=salamander_secret&sni=a.example#HK\n" +
		"ss://YWVzLTI1Ni1nY206bGVnYWN5c2VjcmV0QDE5OC41MS4xMDAuMTo4Mzg4#LegacySS\n"
	redacted := RedactContent("v2ray.txt", []byte(raw))
	for _, leaked := range []string{"pass123", "salamander_secret", "YWVzLTI1Ni1nY206"} {
		if strings.Contains(redacted, leaked) {
			t.Fatalf("secret %q leaked in redacted v2ray.txt: %s", leaked, redacted)
		}
	}
	// H-12: Empty node list in BuildSingBoxFullProfile must not panic on tags[0].
	for _, preset := range []string{"minimal", "balanced", "global"} {
		out := BuildSingBoxFullProfile(nil, preset)
		if !ValidateSyntax("sing-box-profile.json", []byte(out)) {
			t.Fatalf("empty sing-box profile preset=%s invalid: %s", preset, out)
		}
	}
}
