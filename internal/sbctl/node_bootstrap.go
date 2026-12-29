package sbctl

import (
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"

	"golang.org/x/crypto/curve25519"
)

// This released manifest includes both supported Linux architectures.
const defaultAgentRepo = "ghcr.io/domoxiaojun/sing-box"
const bootstrapImage = defaultAgentRepo + "@sha256:447a2cd35383a146e827c9351e7ced06ec60679cca030e5d609c7966da0a9508"

//go:embed bootstrap/install.sh
var nodeInstallScript string

type BootstrapInboundPreset struct {
	Protocol        string `json:"protocol"`
	Tag             string `json:"tag,omitempty"`
	Port            int    `json:"port"`
	HandshakeServer string `json:"handshake_server,omitempty"`
	HandshakePort   int    `json:"handshake_port,omitempty"`
	Method          string `json:"method,omitempty"`
	UpMbps          int    `json:"up_mbps,omitempty"`
	DownMbps        int    `json:"down_mbps,omitempty"`
	TransportType   string `json:"transport_type,omitempty"`
	TransportPath   string `json:"transport_path,omitempty"`
	PrivateKey      string `json:"private_key,omitempty"`
	ShortID         string `json:"short_id,omitempty"`
	ServerPassword  string `json:"server_password,omitempty"`
}

type NodeBootstrapOptions struct {
	AnyTLS           *BootstrapAnyTLS         `json:"anytls,omitempty"`
	TrafficInterface string                   `json:"traffic_interface,omitempty"`
	Presets          []BootstrapInboundPreset `json:"presets,omitempty"`
}

type BootstrapAnyTLS struct {
	Port            int    `json:"port"`
	CertificatePath string `json:"certificate_path"`
	KeyPath         string `json:"key_path"`
	MountDir        bool   `json:"mount_dir,omitempty"`
}

func (b *BootstrapAnyTLS) validate(draft NodeDraft, allowZeroPort ...bool) {
	if b == nil {
		return
	}
	zeroOK := len(allowZeroPort) > 0 && allowZeroPort[0]
	host := draft.ServerName
	if host == "" {
		host = draft.PublicHost
	}
	portValid := (b.Port >= 1 && b.Port <= 65535) || (zeroOK && b.Port == 0)
	if draft.PublicHost == "" || !match(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z][A-Za-z0-9-]{0,61}[A-Za-z0-9]$`, host) || len(host) > 253 || !portValid || b.CertificatePath == b.KeyPath {
		fail("INVALID_REQUEST", "TLS 入口需要公网地址、有效证书域名、端口和独立的 PEM 证书与私钥路径", 422)
	}
	for _, path := range []string{b.CertificatePath, b.KeyPath} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || len(path) > 1024 || strings.IndexFunc(path, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			fail("INVALID_REQUEST", "请填写 VPS 上证书与私钥文件的绝对路径", 422)
		}
	}
}

func (b *BootstrapAnyTLS) containerCertPaths() (string, string) {
	if b == nil {
		return "", ""
	}
	if !b.MountDir {
		return "/run/sbctl-tls/cert.pem", "/run/sbctl-tls/key.pem"
	}
	cert := filepath.Clean(b.CertificatePath)
	key := filepath.Clean(b.KeyPath)
	if strings.HasPrefix(cert, "/etc/letsencrypt/") && strings.HasPrefix(key, "/etc/letsencrypt/") {
		return cert, key
	}
	if filepath.Dir(cert) == filepath.Dir(key) {
		return "/run/sbctl-tls/" + filepath.Base(cert), "/run/sbctl-tls/" + filepath.Base(key)
	}
	return "/run/sbctl-tls/certdir/" + filepath.Base(cert), "/run/sbctl-tls/keydir/" + filepath.Base(key)
}

func (b *BootstrapAnyTLS) mounts() string {
	if b == nil {
		return ""
	}
	var mounts strings.Builder
	emit := func(source, target string) {
		fmt.Fprintf(&mounts, "      - type: bind\n        source: %s\n        target: %s\n        read_only: true\n        bind:\n          create_host_path: false\n", strconv.Quote(strings.ReplaceAll(source, "$", "$$")), target)
	}
	if !b.MountDir {
		emit(b.CertificatePath, "/run/sbctl-tls/cert.pem")
		emit(b.KeyPath, "/run/sbctl-tls/key.pem")
		return mounts.String()
	}
	cert := filepath.Clean(b.CertificatePath)
	key := filepath.Clean(b.KeyPath)
	if strings.HasPrefix(cert, "/etc/letsencrypt/") && strings.HasPrefix(key, "/etc/letsencrypt/") {
		emit("/etc/letsencrypt", "/etc/letsencrypt")
		return mounts.String()
	}
	if filepath.Dir(cert) == filepath.Dir(key) {
		emit(filepath.Dir(cert), "/run/sbctl-tls")
		return mounts.String()
	}
	emit(filepath.Dir(cert), "/run/sbctl-tls/certdir")
	emit(filepath.Dir(key), "/run/sbctl-tls/keydir")
	return mounts.String()
}

func generateRealityKeypair() (privEncoded, shortID string) {
	priv := random(32)
	priv[0] &= 248
	priv[31] &= 127
	priv[31] |= 64
	_, err := curve25519.X25519(priv, curve25519.Basepoint)
	check(err)
	return base64.RawURLEncoding.EncodeToString(priv), hex.EncodeToString(random(8))
}

func prepareBootstrapOptions(draft NodeDraft, options NodeBootstrapOptions) NodeBootstrapOptions {
	if options.TrafficInterface != "" && !validInterfaceName(options.TrafficInterface) {
		fail("INVALID_REQUEST", "网卡名须为 1 至 15 个有效字符", 422)
	}
	if len(options.Presets) > 16 {
		fail("INVALID_REQUEST", "单次开箱最多支持 16 个协议预设", 422)
	}
	if options.AnyTLS != nil {
		options.AnyTLS.validate(draft, len(options.Presets) > 0)
	}
	if len(options.Presets) > 0 && draft.PublicHost == "" {
		fail("INVALID_REQUEST", "配置首启协议预设需要填写节点公网地址", 422)
	}

	usedTags := map[string]bool{}
	usedTCP := map[int]bool{}
	usedUDP := map[int]bool{}
	if options.AnyTLS != nil && options.AnyTLS.Port > 0 {
		usedTags["anytls-in"] = true
		usedTCP[options.AnyTLS.Port] = true
	}

	resolved := make([]BootstrapInboundPreset, 0, len(options.Presets))
	for _, raw := range options.Presets {
		p := raw
		p.Protocol = strings.ToLower(strings.TrimSpace(p.Protocol))
		p.Tag = strings.TrimSpace(p.Tag)
		p.HandshakeServer = strings.TrimSpace(p.HandshakeServer)
		p.Method = strings.TrimSpace(p.Method)
		p.TransportType = strings.ToLower(strings.TrimSpace(p.TransportType))
		p.TransportPath = strings.TrimSpace(p.TransportPath)

		var defaultTag string
		usesTCP, usesUDP, needsTLS := true, false, false
		switch p.Protocol {
		case "vless_reality":
			defaultTag = "vless-reality-in"
			if p.HandshakeServer == "" {
				p.HandshakeServer = "www.microsoft.com"
			}
			if !match(`^[a-zA-Z0-9.-]{1,253}$`, p.HandshakeServer) {
				fail("INVALID_REQUEST", "Reality 伪装域名格式无效", 422)
			}
			if p.HandshakePort == 0 {
				p.HandshakePort = 443
			}
			if p.HandshakePort < 1 || p.HandshakePort > 65535 {
				fail("INVALID_REQUEST", "Reality 回落端口无效", 422)
			}
			if p.PrivateKey == "" || p.ShortID == "" {
				p.PrivateKey, p.ShortID = generateRealityKeypair()
			}
		case "shadowsocks_2022":
			defaultTag = "ss2022-in"
			usesUDP = true
			if p.Method == "" {
				p.Method = "2022-blake3-aes-128-gcm"
			}
			var keyLen int
			switch p.Method {
			case "2022-blake3-aes-128-gcm":
				keyLen = 16
			case "2022-blake3-aes-256-gcm":
				keyLen = 32
			default:
				fail("INVALID_REQUEST", "Shadowsocks 2022 加密方式仅支持 2022-blake3-aes-128-gcm 或 2022-blake3-aes-256-gcm", 422)
			}
			if p.ServerPassword == "" {
				p.ServerPassword = base64.StdEncoding.EncodeToString(random(keyLen))
			}
		case "tuic":
			defaultTag = "tuic-in"
			usesTCP, usesUDP, needsTLS = false, true, true
		case "hysteria2":
			defaultTag = "hy2-in"
			usesTCP, usesUDP, needsTLS = false, true, true
			if p.UpMbps < 0 || p.DownMbps < 0 {
				fail("INVALID_REQUEST", "Hysteria2 带宽限制不能为负数", 422)
			}
		case "trojan":
			defaultTag = "trojan-in"
			needsTLS = true
		case "vmess":
			defaultTag = "vmess-in"
		default:
			fail("INVALID_REQUEST", "不支持的首启协议预设: "+p.Protocol, 422)
		}

		if p.Port < 1 || p.Port > 65535 {
			fail("INVALID_REQUEST", "预设协议端口须在 1 到 65535 之间", 422)
		}
		if needsTLS && options.AnyTLS == nil {
			fail("INVALID_REQUEST", p.Protocol+" 需要提供服务器 PEM 证书与私钥路径", 422)
		}
		if p.TransportType != "" && !contains([]string{"ws", "grpc", "httpupgrade"}, p.TransportType) {
			fail("INVALID_REQUEST", "传输层仅支持 ws、grpc 或 httpupgrade", 422)
		}
		if p.Tag == "" {
			p.Tag = defaultTag
			if usedTags[p.Tag] {
				p.Tag = fmt.Sprintf("%s-%d", defaultTag, p.Port)
			}
		}
		if !match(`^[a-zA-Z0-9_-]{1,64}$`, p.Tag) || usedTags[p.Tag] {
			fail("INVALID_REQUEST", "预设入口标签无效或重复: "+p.Tag, 422)
		}
		if (usesTCP && usedTCP[p.Port]) || (usesUDP && usedUDP[p.Port]) {
			fail("INVALID_REQUEST", fmt.Sprintf("预设端口冲突: %d", p.Port), 422)
		}
		usedTags[p.Tag] = true
		if usesTCP {
			usedTCP[p.Port] = true
		}
		if usesUDP {
			usedUDP[p.Port] = true
		}
		resolved = append(resolved, p)
	}
	options.Presets = resolved
	return options
}
