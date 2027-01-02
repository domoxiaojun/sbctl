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
