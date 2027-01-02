package geoip

import (
	"net/netip"
	"testing"
)

func TestClassifyIPAndChinaDivisionTable(t *testing.T) {
	t.Parallel()
	if got := ClassifyIPAddress(netip.MustParseAddr("127.0.0.1")); got != "loopback" {
		t.Fatalf("expected loopback, got %s", got)
	}
	if got := ClassifyIPAddress(netip.MustParseAddr("100.64.1.1")); got != "cgnat" {
		t.Fatalf("expected cgnat, got %s", got)
	}
	prov, city, dist := ResolveCNDivision(440305)
	if prov == "" || (city == "" && dist == "") {
		t.Fatalf("expected valid Shenzhen Nanshan division for 440305, got %q/%q/%q", prov, city, dist)
	}
}
