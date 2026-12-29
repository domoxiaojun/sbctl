package sbctl

import (
	"errors"
	"net"
	"net/netip"
	"syscall"
	"time"
)

var tlsProbeCGNAT = netip.MustParsePrefix("100.64.0.0/10")

func newPublicOnlyDialer(timeout time.Duration, blockMsg string) *net.Dialer {
	dialer := &net.Dialer{Timeout: timeout}
	dialer.Control = func(network, address string, rawConn syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errors.New("目标地址无效")
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || isBlockedTLSProbeIP(addr) {
			return errors.New(blockMsg)
		}
		return nil
	}
	return dialer
}

func isBlockedTLSProbeIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	return !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		tlsProbeCGNAT.Contains(addr)
}
