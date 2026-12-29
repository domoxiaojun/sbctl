package sbctl

import (
	"net"
	"net/netip"
	"net/url"
	"strings"
)

// proxyPrefix accepts a single address or a CIDR range.
func proxyPrefix(value string) (netip.Prefix, bool) {
	if p, err := netip.ParsePrefix(value); err == nil {
		return p.Masked(), true
	}
	if a, err := netip.ParseAddr(value); err == nil {
		a = a.Unmap()
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}
func (s Settings) trustsProxy(a netip.Addr) bool {
	for _, proxy := range s.TrustedProxies {
		if p, ok := proxyPrefix(proxy); ok && p.Contains(a) {
			return true
		}
	}
	return false
}
func (s Settings) allowsAgentPeer(rawAddr string) bool {
	host := rawAddr
	if h, _, err := net.SplitHostPort(rawAddr); err == nil {
		host = h
	}
	a, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}
	a = a.Unmap()
	cidrs := s.AgentAllowedCIDRs
	if cidrs == nil {
		cidrs = []string{"127.0.0.0/8", "::1/128"}
	}
	for _, cidr := range cidrs {
		if p, ok := proxyPrefix(cidr); ok && p.Contains(a) {
			return true
		}
	}
	return false
}

var privateControlPrefixes = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fc00::/7"),
}

func isPrivateOrLoopbackHost(host string) bool {
	h := strings.TrimSpace(strings.ToLower(host))
	if h == "localhost" {
		return true
	}
	a, err := netip.ParseAddr(h)
	if err != nil {
		return false
	}
	a = a.Unmap()
	if a.IsLoopback() {
		return true
	}
	for _, p := range privateControlPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func validateAgentControlURL(raw string) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || !match(`^[A-Za-z0-9.:-]+$`, u.Hostname()) || u.Path != "" || u.ForceQuery || u.RawQuery != "" || u.Fragment != "" {
		fail("INVALID_REQUEST", "请填写节点可访问的 HTTP 或 HTTPS 主控地址", 422)
	}
	if u.Scheme == "http" && !isPrivateOrLoopbackHost(u.Hostname()) {
		fail("INVALID_REQUEST", "公网主控访问地址必须使用 HTTPS", 422)
	}
}
