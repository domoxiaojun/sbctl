package kernel

import (
	"net/netip"
	"strconv"
	"strings"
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

// IsBlockedPublicIP returns true when addr is invalid, loopback, private,
// link-local, multicast, unspecified, or in a reserved/transition prefix.
// Any IPv6 zone ID is stripped first so prefix matching cannot be bypassed.
func IsBlockedPublicIP(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	addr = addr.WithZone("").Unmap()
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

// IsDisallowedPublicHost blocks non-public hostnames, loopback/internal suffixes,
// ambiguous numeric IP encodings, and non-public IP literals (including zoned IPv6).
func IsDisallowedPublicHost(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "%*/\\@# \t\r\n\x00") {
		return true
	}
	host := strings.TrimSuffix(strings.ToLower(strings.Trim(trimmed, "[]")), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasSuffix(host, ".internal") {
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
