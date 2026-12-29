package sbctl

import (
	"net/netip"
	"strings"
)

type Endpoint struct {
	Protocol             string   `json:"protocol" toml:"protocol"`
	Tag                  string   `json:"tag" toml:"tag"`
	Server               string   `json:"server" toml:"server"`
	Port                 int      `json:"port" toml:"port"`
	SNI                  string   `json:"sni" toml:"sni"`
	ALPN                 []string `json:"alpn" toml:"alpn"`
	InboundID            string   `json:"inbound_id,omitempty" toml:"inbound_id,omitempty"`
	TLS                  *bool    `json:"tls,omitempty" toml:"tls,omitempty"`
	Flow                 string   `json:"flow,omitempty" toml:"flow,omitempty"`
	Method               string   `json:"method,omitempty" toml:"method,omitempty"`
	ServerPassword       string   `json:"server_password,omitempty" toml:"server_password,omitempty"`
	RealityPublicKey     string   `json:"reality_public_key,omitempty" toml:"reality_public_key,omitempty"`
	RealityShortID       string   `json:"reality_short_id,omitempty" toml:"reality_short_id,omitempty"`
	ObfsType             string   `json:"obfs_type,omitempty" toml:"obfs_type,omitempty"`
	ObfsPassword         string   `json:"obfs_password,omitempty" toml:"obfs_password,omitempty"`
	UpMbps               int      `json:"up_mbps,omitempty" toml:"up_mbps,omitempty"`
	DownMbps             int      `json:"down_mbps,omitempty" toml:"down_mbps,omitempty"`
	TransportType        string   `json:"transport_type,omitempty" toml:"transport_type,omitempty"`
	TransportPath        string   `json:"transport_path,omitempty" toml:"transport_path,omitempty"`
	TransportHost        string   `json:"transport_host,omitempty" toml:"transport_host,omitempty"`
	TransportServiceName string   `json:"transport_service_name,omitempty" toml:"transport_service_name,omitempty"`
}

func (e *Endpoint) Validate() {
	if !isManagedProtocol(e.Protocol) || !validStatName(e.Tag) || !match(`^[a-zA-Z0-9.:-]{1,253}$`, e.Server) || e.Port < 1 || e.Port > 65535 || len(e.ALPN) > 4 {
		fail("ENDPOINT_INVALID", "入口配置无效")
	}
	if e.SNI != "" && !match(`^[a-zA-Z0-9.-]{1,253}$`, e.SNI) {
		fail("ENDPOINT_INVALID", "入口配置无效")
	}
	if (e.Protocol == "anytls" || e.Protocol == "tuic" || e.Protocol == "hysteria2" || (e.TLS != nil && *e.TLS)) && e.SNI == "" {
		fail("ENDPOINT_INVALID", "启用 TLS 的入口必须配置域名 (SNI)")
	}
	if e.InboundID != "" {
		validIdentity(e.InboundID)
	}
	if e.ALPN == nil && (e.Protocol == "anytls" || e.Protocol == "tuic") {
		e.ALPN = []string{"h3"}
	}
	for _, a := range e.ALPN {
		if !match(`^[A-Za-z0-9./_-]{1,32}$`, a) {
			fail("ENDPOINT_INVALID", "ALPN 无效")
		}
	}
	for _, s := range []string{e.Flow, e.Method, e.ObfsType, e.TransportType} {
		if s != "" && !match(`^[A-Za-z0-9_-]{1,64}$`, s) {
			fail("ENDPOINT_INVALID", "协议传输或加密字段无效")
		}
	}
	for _, s := range []string{e.ServerPassword, e.RealityPublicKey, e.RealityShortID, e.ObfsPassword, e.TransportPath, e.TransportHost, e.TransportServiceName} {
		if len(s) > 512 || strings.ContainsAny(s, "\r\n\x00") {
			fail("ENDPOINT_INVALID", "入口扩展参数无效")
		}
	}
}

func legacyInboundID(e Endpoint) string {
	return "inb_legacy_" + hash([]byte(e.Protocol + ":" + e.Tag))[:24]
}

func normalizeEndpoints(eps []Endpoint) []Endpoint {
	out := append([]Endpoint{}, eps...)
	ids, tags := map[string]bool{}, map[string]bool{}
	for i := range out {
		if out[i].InboundID == "" {
			out[i].InboundID = legacyInboundID(out[i])
		}
		out[i].Validate()
		if ids[out[i].InboundID] || tags[out[i].Tag] {
			fail("CONFIG_INVALID", "入口身份或标签重复")
		}
		ids[out[i].InboundID], tags[out[i].Tag] = true, true
	}
	return out
}

func credentialEndpoint(endpoints []Endpoint, credential Credential) (Endpoint, bool) {
	var found Endpoint
	for _, endpoint := range endpoints {
		legacy := credential.InboundID == "" && strings.HasPrefix(endpoint.InboundID, "inb_legacy_")
		if credential.Protocol != endpoint.Protocol || (!legacy && credential.InboundID != endpoint.InboundID) {
			continue
		}
		if found.InboundID != "" {
			return Endpoint{}, false
		}
		found = endpoint
	}
	return found, found.InboundID != ""
}

func decodeEndpoints(value any) []Endpoint {
	var eps []Endpoint
	switch raw := value.(type) {
	case []byte:
		decode(raw, &eps)
	case string:
		decode([]byte(raw), &eps)
	default:
		decode(canonical(value), &eps)
	}
	return normalizeEndpoints(eps)
}

func endpointMaps(value any) []M {
	eps := decodeEndpoints(value)
	out := make([]M, 0, len(eps))
	for _, ep := range eps {
		var m M
		decodeTrusted(canonical(ep), &m)
		out = append(out, m)
	}
	return out
}

func endpointMapsTrusted(value any) []M {
	var eps []Endpoint
	switch raw := value.(type) {
	case []byte:
		decodeTrusted(raw, &eps)
	case string:
		decodeTrusted([]byte(raw), &eps)
	default:
		decodeTrusted(canonical(value), &eps)
	}
	eps = normalizeEndpoints(eps)
	out := make([]M, 0, len(eps))
	for _, ep := range eps {
		var m M
		decodeTrusted(canonical(ep), &m)
		out = append(out, m)
	}
	return out
}

// NodeConnection identifies a node's management IP address (public IP or private overlay IP).
// All SSH fields have been removed in favor of the embedded sing-box Agent channel.
type NodeConnection struct {
	Address string `json:"address"`
	Version string `json:"version,omitempty"`
}

func parseConnection(v any) NodeConnection {
	m := mapping(object(canonical(v)))
	n := NodeConnection{
		Address: strings.TrimSpace(str(m["address"])),
		Version: strings.TrimSpace(str(m["version"])),
	}
	if n.Version == "" {
		n.Version = "1.14.4-sbctl.6"
	}
	if len(n.Version) > 80 || strings.ContainsAny(n.Version, "\r\n\x00") {
		fail("CONNECTION_INVALID", "内核版本格式无效")
	}
	a, e := netip.ParseAddr(n.Address)
	if e != nil {
		fail("CONNECTION_INVALID", "管理地址必须为有效的 IPv4 或 IPv6 地址")
	}
	a = a.Unmap()
	if !a.IsValid() || a.IsUnspecified() || a.IsLoopback() || a.IsMulticast() || a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() {
		fail("CONNECTION_INVALID", "管理地址必须为有效的单播 IPv4 或 IPv6 地址")
	}
	n.Address = a.String()
	return n
}
