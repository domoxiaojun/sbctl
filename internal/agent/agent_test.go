package agent

import (
	"net/netip"
	"testing"
)

func TestAllowlistAndRegionInference(t *testing.T) {
	t.Parallel()
	if got := NormalizeAllowCIDR("203.0.113.10"); got != "203.0.113.10/32" {
		t.Fatalf("unexpected normalized CIDR: %s", got)
	}
	snap := AllowlistSnapshot{
		ExtraPrefixes: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")},
	}
	if !AllowsPeer("198.51.100.42:54321", snap, nil) || AllowsPeer("192.0.2.9:1234", snap, nil) {
		t.Fatal("unexpected AllowsPeer verdict")
	}
	for _, brand := range []string{"vultr-edge", "linode-node", "america-01"} {
		if r := InferRegionFromText(brand); r != "" {
			t.Fatalf("expected empty region for brand %q, got %q", brand, r)
		}
	}
	if r := InferRegionFromText("dmitjp-01"); r != "jp" {
		t.Fatalf("expected jp, got %q", r)
	}
	if id := SanitizeAutoNodeID("HK-Edge-01.local"); id != "hk_edge_01" {
		t.Fatalf("unexpected auto node ID: %q", id)
	}
}
