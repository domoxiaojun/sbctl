// Package node provides SSRF-safe public-only network dialers, outbound HTTP
// client guards, ambiguous-host validation, and RFC 9000 QUIC Version Negotiation
// probing for node diagnostics.
package node

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"syscall"
	"time"
)

var blockedPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),     // CGNAT & Alibaba Cloud metadata (100.100.100.200/32)
	netip.MustParsePrefix("192.0.0.0/24"),      // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),      // TEST-NET-1
	netip.MustParsePrefix("192.88.99.0/24"),    // 6to4 relay anycast
	netip.MustParsePrefix("198.18.0.0/15"),     // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"),   // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),    // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),       // Reserved for future use
	netip.MustParsePrefix("::/96"),             // IPv4-compatible IPv6
	netip.MustParsePrefix("::ffff:0:0:0/96"),   // IPv4-translated
	netip.MustParsePrefix("64:ff9b::/96"),      // NAT64 well-known
	netip.MustParsePrefix("64:ff9b:1::/48"),    // NAT64 local-use
	netip.MustParsePrefix("100::/64"),          // Discard-Only
	netip.MustParsePrefix("2001::/23"),         // IETF protocol assignments (incl. Teredo)
	netip.MustParsePrefix("2001:db8::/32"),     // Documentation
	netip.MustParsePrefix("2002::/16"),         // 6to4
	netip.MustParsePrefix("fec0::/10"),         // Deprecated site-local
	netip.MustParsePrefix("fd00:ec2::254/128"), // AWS EC2 IPv6 IMDS
}

func NewPublicOnlyDialer(timeout time.Duration, blockMsg string) *net.Dialer {
	dialer := &net.Dialer{Timeout: timeout}
	dialer.Control = func(network, address string, rawConn syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errors.New("目标地址无效")
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || IsBlockedPublicIP(addr) {
			return errors.New(blockMsg)
		}
		return nil
	}
	return dialer
}

type SafeOutboundClientConfig struct {
	DialTimeout           time.Duration
	TLSHandshakeTimeout   time.Duration
	ResponseHeaderTimeout time.Duration
	Timeout               time.Duration
	BlockMessage          string
	CheckRedirect         func(*http.Request, []*http.Request) error
}

func NewSafeOutboundHTTPClient(customTransport http.RoundTripper, cfg SafeOutboundClientConfig) http.Client {
	transport := customTransport
	if transport == nil {
		dialer := NewPublicOnlyDialer(cfg.DialTimeout, cfg.BlockMessage)
		transport = &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   cfg.TLSHandshakeTimeout,
			ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
		}
	}
	checkRedirect := cfg.CheckRedirect
	if checkRedirect == nil {
		checkRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return http.Client{
		Timeout:       cfg.Timeout,
		Transport:     transport,
		CheckRedirect: checkRedirect,
	}
}

func IsBlockedPublicIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	for _, pfx := range blockedPublicPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// IsAmbiguousNumericHost rejects octal/hex/single-integer IPv4 forms (e.g.
// 0177.0.0.1, 0x7f000001, 2130706433) that could bypass naive IP checks.
func IsAmbiguousNumericHost(host string) bool {
	if host == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return false
	}
	allNumeric := true
	for _, p := range parts {
		if p == "" {
			return false
		}
		if strings.HasPrefix(p, "0x") || strings.HasPrefix(p, "0X") {
			if _, err := strconv.ParseUint(p[2:], 16, 64); err != nil {
				allNumeric = false
				break
			}
			continue
		}
		if _, err := strconv.ParseUint(p, 0, 64); err != nil {
			allNumeric = false
			break
		}
	}
	return allNumeric
}

func IsDisallowedPublicHost(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "%*/\\@# \t\r\n\x00") {
		return true
	}
	host := strings.TrimSuffix(strings.ToLower(strings.Trim(trimmed, "[]")), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if IsAmbiguousNumericHost(host) {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return IsBlockedPublicIP(addr)
	}
	return false
}

const (
	QUICProbeAttempts        = 3
	QUICProbeSize            = 1200
	QUICProbeVersion  uint32 = 0x1a2a3a4a
)

// BuildQUICProbe constructs an RFC 9000 §14.1/§15 padded long-header packet
// with a reserved version so any compliant QUIC server responds with a Version
// Negotiation packet echoing our DCID/SCID without requiring credentials.
func BuildQUICProbe() (packet, dcid, scid []byte, err error) {
	dcid = make([]byte, 8)
	scid = make([]byte, 8)
	if _, err = rand.Read(dcid); err != nil {
		return nil, nil, nil, err
	}
	if _, err = rand.Read(scid); err != nil {
		return nil, nil, nil, err
	}
	packet = make([]byte, QUICProbeSize)
	packet[0] = 0xc0 // Long header, fixed bit set, Initial type
	binary.BigEndian.PutUint32(packet[1:5], QUICProbeVersion)
	packet[5] = byte(len(dcid))
	copy(packet[6:6+len(dcid)], dcid)
	off := 6 + len(dcid)
	packet[off] = byte(len(scid))
	copy(packet[off+1:off+1+len(scid)], scid)
	return packet, dcid, scid, nil
}

func IsValidQUICVersionNegotiation(pkt, expectedDCID, expectedSCID []byte) bool {
	if len(pkt) < 7 {
		return false
	}
	if pkt[0]&0x80 == 0 || binary.BigEndian.Uint32(pkt[1:5]) != 0 {
		return false
	}
	dcidLen := int(pkt[5])
	if len(pkt) < 6+dcidLen+1 {
		return false
	}
	replyDCID := pkt[6 : 6+dcidLen]
	scidLen := int(pkt[6+dcidLen])
	if len(pkt) < 6+dcidLen+1+scidLen {
		return false
	}
	replySCID := pkt[7+dcidLen : 7+dcidLen+scidLen]
	return bytes.Equal(replyDCID, expectedSCID) && bytes.Equal(replySCID, expectedDCID)
}

func ProbeQUICAddress(ctx context.Context, dialer *net.Dialer, addr string) (int64, error) {
	conn, err := dialer.DialContext(ctx, "udp", addr)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	packet, dcid, scid, err := BuildQUICProbe()
	if err != nil {
		return 0, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(4 * time.Second)
	}
	slice := max(300*time.Millisecond, time.Until(deadline)/QUICProbeAttempts)
	buf := make([]byte, 2048)
	var lastErr error
	for attempt := 0; attempt < QUICProbeAttempts; attempt++ {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		sent := time.Now()
		if _, err := conn.Write(packet); err != nil {
			return 0, err
		}
		attemptEnd := sent.Add(slice)
		if attempt == QUICProbeAttempts-1 || attemptEnd.After(deadline) {
			attemptEnd = deadline
		}
		_ = conn.SetReadDeadline(attemptEnd)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				if errors.Is(err, syscall.ECONNREFUSED) {
					return 0, errors.New("UDP 端口不可达（connection refused）")
				}
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					lastErr = errors.New("QUIC 探测超时（未收到 Version Negotiation 响应）")
					break
				}
				return 0, err
			}
			if IsValidQUICVersionNegotiation(buf[:n], dcid, scid) {
				return max(int64(1), time.Since(sent).Milliseconds()), nil
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("QUIC 探测超时")
	}
	return 0, lastErr
}
