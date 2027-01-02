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
	"sbctl/internal/kernel"
	"syscall"
	"time"
)

func NewPublicOnlyDialer(timeout time.Duration, blockMsg string) *net.Dialer {
	dialer := &net.Dialer{Timeout: timeout}
	dialer.Control = func(network, address string, rawConn syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errors.New("目标地址无效")
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || addr.Zone() != "" || IsBlockedPublicIP(addr) {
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
			IdleConnTimeout:       30 * time.Second,
			DisableKeepAlives:     true,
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
	return kernel.IsBlockedPublicIP(addr)
}

func IsAmbiguousNumericHost(host string) bool {
	return kernel.IsAmbiguousNumericHost(host)
}

func IsDisallowedPublicHost(raw string) bool {
	return kernel.IsDisallowedPublicHost(raw)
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
	hdrLen := 7 + dcidLen + scidLen
	if len(pkt) < hdrLen+4 || (len(pkt)-hdrLen)%4 != 0 {
		return false
	}
	replySCID := pkt[7+dcidLen : hdrLen]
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
		if !sent.Before(deadline) {
			break
		}
		if _, err := conn.Write(packet); err != nil {
			return 0, err
		}
		attemptEnd := sent.Add(slice)
		if attempt == QUICProbeAttempts-1 || attemptEnd.After(deadline) {
			attemptEnd = deadline
		}
		_ = conn.SetReadDeadline(attemptEnd)
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		for reads := 0; reads < 32; reads++ {
			n, err := conn.Read(buf)
			if err != nil {
				if ctx.Err() != nil {
					return 0, ctx.Err()
				}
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
