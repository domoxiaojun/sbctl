package node

import (
	"encoding/binary"
	"net/netip"
	"testing"
)

func TestPublicIPAndHostGuards(t *testing.T) {
	t.Parallel()
	for _, blocked := range []string{"127.0.0.1", "10.0.0.1", "100.100.100.200", "169.254.169.254", "fd00:ec2::254"} {
		if !IsBlockedPublicIP(netip.MustParseAddr(blocked)) {
			t.Fatalf("expected %s to be blocked", blocked)
		}
	}
	if IsBlockedPublicIP(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("expected 1.1.1.1 to be allowed")
	}
	for _, badHost := range []string{"localhost", "0177.0.0.1", "0x7f000001", "2130706433", "api.localhost"} {
		if !IsDisallowedPublicHost(badHost) {
			t.Fatalf("expected host %s to be disallowed", badHost)
		}
	}
	if IsDisallowedPublicHost("hk01.example.com") {
		t.Fatal("expected normal public domain to be allowed")
	}
}

func TestQUICProbePacketAndVersionNegotiation(t *testing.T) {
	t.Parallel()
	pkt, dcid, scid, err := BuildQUICProbe()
	if err != nil || len(pkt) != QUICProbeSize {
		t.Fatalf("unexpected probe packet: len=%d err=%v", len(pkt), err)
	}
	reply := make([]byte, 7+len(scid)+len(dcid)+4)
	reply[0] = 0x80
	binary.BigEndian.PutUint32(reply[1:5], 0)
	reply[5] = byte(len(scid))
	copy(reply[6:6+len(scid)], scid)
	off := 6 + len(scid)
	reply[off] = byte(len(dcid))
	copy(reply[off+1:off+1+len(dcid)], dcid)
	if !IsValidQUICVersionNegotiation(reply, dcid, scid) {
		t.Fatal("expected synthetic Version Negotiation reply to validate")
	}
}
