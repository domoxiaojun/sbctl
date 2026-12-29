package sbctl

import (
	"encoding/base64"
	"strings"

	"golang.org/x/crypto/curve25519"
)

var managedProtocols = []string{"anytls", "tuic", "vless", "vmess", "trojan", "hysteria2", "shadowsocks"}

func isManagedProtocol(p string) bool { return contains(managedProtocols, p) }

func protocolDisplayName(p string) string {
	switch p {
	case "anytls":
		return "AnyTLS"
	case "tuic":
		return "TUIC v5"
	case "vless":
		return "VLESS"
	case "vmess":
		return "VMess"
	case "trojan":
		return "Trojan"
	case "hysteria2":
		return "Hysteria2"
	case "shadowsocks":
		return "Shadowsocks"
	default:
		return strings.ToUpper(p)
	}
}

func isGrantableInbound(in M) bool {
	p := str(in["type"])
	if !isManagedProtocol(p) {
		return false
	}
	switch p {
	case "anytls", "tuic", "hysteria2":
		return boolean(mapping(in["tls"])["enabled"])
	case "shadowsocks":
		method := str(in["method"])
		if strings.HasPrefix(method, "2022-") {
			return str(in["password"]) != "" || len(array(in["users"])) > 0
		}
		return boolean(in["managed"]) || len(array(in["users"])) > 0
	default:
		return true
	}
}

func deriveRealityPublicKey(privateKey string) string {
	privateKey = strings.TrimSpace(privateKey)
	if privateKey == "" {
		return ""
	}
	var priv []byte
	for _, enc := range []*base64.Encoding{base64.RawURLEncoding, base64.URLEncoding, base64.RawStdEncoding, base64.StdEncoding} {
		if b, err := enc.DecodeString(privateKey); err == nil && len(b) == 32 {
			priv = b
			break
		}
	}
	if len(priv) != 32 {
		return ""
	}
	pub, err := curve25519.X25519(priv, curve25519.Basepoint)
	if err != nil {
		return ""
	}
	return base64.RawURLEncoding.EncodeToString(pub)
}

func firstNonEmptyString(v any) string {
	switch x := v.(type) {
	case string:
		return strings.TrimSpace(x)
	case []any:
		for _, item := range x {
			if s := strings.TrimSpace(str(item)); s != "" {
				return s
			}
		}
	case []string:
		for _, item := range x {
			if s := strings.TrimSpace(item); s != "" {
				return s
			}
		}
	}
	return ""
}

func populateEndpointFromInbound(ep *Endpoint, in M, preferCurrentSNI bool) {
	p := str(in["type"])
	ep.Protocol = p
	ep.Port = int(integer(in["listen_port"]))
	tlsObj := mapping(in["tls"])
	tlsEnabled := boolean(tlsObj["enabled"])
	if p == "anytls" || p == "tuic" {
		ep.TLS = nil
	} else {
		ep.TLS = &tlsEnabled
	}
	inSNI := str(tlsObj["server_name"])
	if inSNI == "" {
		inSNI = str(mapping(mapping(tlsObj["reality"])["handshake"])["server"])
	}
	if !preferCurrentSNI && inSNI != "" {
		ep.SNI = inSNI
	}
	if ep.SNI == "" && inSNI != "" {
		ep.SNI = inSNI
	}
	if ep.SNI == "" && tlsEnabled {
		ep.SNI = ep.Server
	}
	if !tlsEnabled && p != "anytls" && p != "tuic" {
		ep.SNI = ""
	}
	if tlsObj["alpn"] != nil {
		var alpn []string
		if s, ok := tlsObj["alpn"].(string); ok && s != "" {
			alpn = []string{s}
		} else {
			for _, it := range array(tlsObj["alpn"]) {
				if s := str(it); s != "" {
					alpn = append(alpn, s)
				}
			}
		}
		ep.ALPN = alpn
	} else if p != "anytls" && p != "tuic" {
		ep.ALPN = nil
	}

	ep.RealityPublicKey = ""
	ep.RealityShortID = ""
	if reality := mapping(tlsObj["reality"]); boolean(reality["enabled"]) {
		ep.RealityPublicKey = deriveRealityPublicKey(str(reality["private_key"]))
		ep.RealityShortID = firstNonEmptyString(reality["short_id"])
	}

	ep.Flow = ""
	if p == "vless" {
		for _, ru := range array(in["users"]) {
			if flow := str(mapping(ru)["flow"]); flow != "" {
				ep.Flow = flow
				break
			}
		}
	}

	ep.Method = ""
	ep.ServerPassword = ""
	if p == "shadowsocks" {
		ep.Method = str(in["method"])
		if strings.HasPrefix(ep.Method, "2022-") {
			ep.ServerPassword = str(in["password"])
		}
	}

	ep.ObfsType = ""
	ep.ObfsPassword = ""
	ep.UpMbps = 0
	ep.DownMbps = 0
	if p == "hysteria2" {
		obfs := mapping(in["obfs"])
		ep.ObfsType = str(obfs["type"])
		ep.ObfsPassword = str(obfs["password"])
		ep.UpMbps = int(integer(in["up_mbps"]))
		ep.DownMbps = int(integer(in["down_mbps"]))
	}

	ep.TransportType = ""
	ep.TransportPath = ""
	ep.TransportHost = ""
	ep.TransportServiceName = ""
	if p == "vless" || p == "vmess" || p == "trojan" {
		if tr := mapping(in["transport"]); str(tr["type"]) != "" {
			ep.TransportType = str(tr["type"])
			ep.TransportPath = str(tr["path"])
			ep.TransportServiceName = str(tr["service_name"])
			ep.TransportHost = firstNonEmptyString(tr["host"])
			if ep.TransportHost == "" {
				headers := mapping(tr["headers"])
				ep.TransportHost = firstNonEmptyString(headers["Host"])
				if ep.TransportHost == "" {
					ep.TransportHost = firstNonEmptyString(headers["host"])
				}
			}
		}
	}
}
