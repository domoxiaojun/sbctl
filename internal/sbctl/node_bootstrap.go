package sbctl

import (
	_ "embed"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"path"
	"strconv"
	"strings"

	"golang.org/x/crypto/curve25519"
)

// This released manifest includes both supported Linux architectures (v1.14.4-sbctl.13).
const defaultAgentRepo = "ghcr.io/domoxiaojun/sing-box"
const bootstrapImage = defaultAgentRepo + "@sha256:b13dda0365397ccd4b1162dcffc8a7d7a6a2ea732a1a6bc44d82a97516cbb374"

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
	ObfsPassword    string `json:"obfs_password,omitempty"`
	Masquerade      string `json:"masquerade,omitempty"`
	TransportType   string `json:"transport_type,omitempty"`
	TransportPath   string `json:"transport_path,omitempty"`
	Multiplex       bool   `json:"multiplex,omitempty"`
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
	TLSMode         string `json:"tls_mode,omitempty"` // "files" (default) | "acme"
	CertificatePath string `json:"certificate_path,omitempty"`
	KeyPath         string `json:"key_path,omitempty"`
	ACMEEmail       string `json:"acme_email,omitempty"`
	ACMEDataDir     string `json:"acme_data_dir,omitempty"`
	MountDir        bool   `json:"mount_dir,omitempty"`
}

func (b *BootstrapAnyTLS) isACME() bool {
	return b != nil && strings.EqualFold(strings.TrimSpace(b.TLSMode), "acme")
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
	if b.isACME() {
		if draft.PublicHost == "" || !match(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z][A-Za-z0-9-]{0,61}[A-Za-z0-9]$`, host) || len(host) > 253 || !portValid {
			fail("INVALID_REQUEST", "ACME 自动签发需要有效的公网域名和端口", 422)
		}
		if b.ACMEEmail != "" && (len(b.ACMEEmail) > 160 || !strings.Contains(b.ACMEEmail, "@")) {
			fail("INVALID_REQUEST", "ACME 邮箱格式无效", 422)
		}
		return
	}
	if draft.PublicHost == "" || !match(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z][A-Za-z0-9-]{0,61}[A-Za-z0-9]$`, host) || len(host) > 253 || !portValid || b.CertificatePath == b.KeyPath {
		fail("INVALID_REQUEST", "TLS 入口需要公网地址、有效证书域名、端口和独立的 PEM 证书与私钥路径", 422)
	}
	disallowedMountParents := map[string]bool{
		"/": true, "/etc": true, "/root": true, "/var": true, "/usr": true,
		"/bin": true, "/sbin": true, "/proc": true, "/sys": true, "/dev": true,
		"/boot": true, "/home": true, "/run": true, "/tmp": true, "/opt": true,
	}
	for _, p := range []string{b.CertificatePath, b.KeyPath} {
		if strings.Contains(p, `\`) || !path.IsAbs(p) || path.Clean(p) != p || p == "/" || len(p) > 1024 || strings.IndexFunc(p, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			fail("INVALID_REQUEST", "请填写 VPS 上证书与私钥文件的绝对路径", 422)
		}
		if b.MountDir && disallowedMountParents[path.Dir(p)] {
			fail("INVALID_REQUEST", "开启目录挂载模式时，证书与私钥必须位于专用子目录中（不能直接位于系统顶层目录）", 422)
		}
	}
}

func (b *BootstrapAnyTLS) containerCertPaths() (string, string) {
	if b == nil || b.isACME() {
		return "", ""
	}
	if !b.MountDir {
		return "/run/sbctl-tls/cert.pem", "/run/sbctl-tls/key.pem"
	}
	cert := path.Clean(b.CertificatePath)
	key := path.Clean(b.KeyPath)
	if strings.HasPrefix(cert, "/etc/letsencrypt/") && strings.HasPrefix(key, "/etc/letsencrypt/") {
		return cert, key
	}
	if path.Dir(cert) == path.Dir(key) {
		return "/run/sbctl-tls/" + path.Base(cert), "/run/sbctl-tls/" + path.Base(key)
	}
	return "/run/sbctl-tls/certdir/" + path.Base(cert), "/run/sbctl-tls/keydir/" + path.Base(key)
}

func (b *BootstrapAnyTLS) buildTLSConfig(host string, alpn []string) M {
	if b.isACME() {
		acme := M{
			"domain":         []string{host},
			"data_directory": firstNonEmpty(strings.TrimSpace(b.ACMEDataDir), "/etc/sing-box/acme"),
		}
		if email := strings.TrimSpace(b.ACMEEmail); email != "" {
			acme["email"] = email
		}
		tlsCfg := M{"enabled": true, "server_name": host, "acme": acme}
		if len(alpn) > 0 {
			tlsCfg["alpn"] = alpn
		}
		return tlsCfg
	}
	certPath, keyPath := b.containerCertPaths()
	tlsCfg := M{"enabled": true, "server_name": host, "certificate_path": certPath, "key_path": keyPath}
	if len(alpn) > 0 {
		tlsCfg["alpn"] = alpn
	}
	return tlsCfg
}

func (b *BootstrapAnyTLS) mounts() string {
	if b == nil || b.isACME() {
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
	cert := path.Clean(b.CertificatePath)
	key := path.Clean(b.KeyPath)
	if strings.HasPrefix(cert, "/etc/letsencrypt/") && strings.HasPrefix(key, "/etc/letsencrypt/") {
		emit("/etc/letsencrypt", "/etc/letsencrypt")
		return mounts.String()
	}
	if path.Dir(cert) == path.Dir(key) {
		emit(path.Dir(cert), "/run/sbctl-tls")
		return mounts.String()
	}
	emit(path.Dir(cert), "/run/sbctl-tls/certdir")
	emit(path.Dir(key), "/run/sbctl-tls/keydir")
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
				fail("INVALID_REQUEST", "ShadowTLS 握手端口须为 1 至 65535", 422)
			}
			if p.HandshakePort < 1 || p.HandshakePort > 65535 {
				fail("INVALID_REQUEST", "Reality 回落端口无效", 422)
			}
			if p.PrivateKey == "" || p.ShortID == "" {
				p.PrivateKey, p.ShortID = generateRealityKeypair()
			}
		case "vless_tls":
			defaultTag = "vless-tls-in"
			needsTLS = true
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
				fail("INVALID_REQUEST", "多用户 Shadowsocks 2022 仅支持 2022-blake3-aes-128-gcm 或 2022-blake3-aes-256-gcm", 422)
			}
			if p.ServerPassword == "" {
				p.ServerPassword = base64.StdEncoding.EncodeToString(random(keyLen))
			}
		case "shadowsocks_legacy":
			defaultTag = "ss-in"
			usesUDP = true
			if p.Method == "" {
				p.Method = "aes-256-gcm"
			}
			if !contains([]string{"aes-128-gcm", "aes-256-gcm", "chacha20-ietf-poly1305"}, p.Method) {
				fail("INVALID_REQUEST", "Shadowsocks 经典加密仅支持 aes-128-gcm、aes-256-gcm 或 chacha20-ietf-poly1305", 422)
			}
			if p.ServerPassword == "" {
				p.ServerPassword = base64.RawURLEncoding.EncodeToString(random(18))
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
			if m := strings.TrimSpace(p.Masquerade); m != "" {
				if strings.ContainsAny(m, "\x00\r\n") || strings.HasPrefix(strings.ToLower(m), "file://") {
					fail("INVALID_REQUEST", "Hysteria2 masquerade 不允许使用 file:// 或包含控制字符", 422)
				}
			}
		case "trojan":
			defaultTag = "trojan-in"
			needsTLS = true
		case "vmess":
			defaultTag = "vmess-in"
		case "naive":
			defaultTag = "naive-in"
			needsTLS = true
		case "shadowtls":
			defaultTag = "shadowtls-in"
			if p.HandshakeServer == "" {
				p.HandshakeServer = "www.microsoft.com"
			}
			if !match(`^[a-zA-Z0-9.-]{1,253}$`, p.HandshakeServer) {
				fail("INVALID_REQUEST", "ShadowTLS 握手域名格式无效", 422)
			}
			if p.HandshakePort == 0 {
				p.HandshakePort = 443
			}
			if p.HandshakePort < 1 || p.HandshakePort > 65535 {
				fail("INVALID_REQUEST", "ShadowTLS 握手端口须为 1 至 65535", 422)
			}
		case "socks":
			defaultTag = "socks-in"
			usesUDP = true
		case "mixed":
			defaultTag = "mixed-in"
			usesUDP = true
		default:
			fail("INVALID_REQUEST", "不支持的首启协议预设: "+p.Protocol, 422)
		}

		if p.Port < 1 || p.Port > 65535 {
			fail("INVALID_REQUEST", "预设协议端口须在 1 到 65535 之间", 422)
		}
		if needsTLS && options.AnyTLS == nil {
			fail("INVALID_REQUEST", p.Protocol+" 需要提供服务器 PEM 证书与私钥路径", 422)
		}
		if p.TransportType != "" && !contains([]string{"ws", "grpc", "httpupgrade", "http", "quic"}, p.TransportType) {
			fail("INVALID_REQUEST", "传输层仅支持 ws、grpc、httpupgrade、http 或 quic", 422)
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

func initialNodeConfig(draft NodeDraft, options NodeBootstrapOptions) M {
	config := M{"outbounds": []M{{"type": "direct", "tag": "direct"}}}
	inbounds := []M{}
	host := draft.ServerName
	if host == "" {
		host = draft.PublicHost
	}
	if options.AnyTLS != nil && options.AnyTLS.Port > 0 {
		inbounds = append(inbounds, M{
			"type": "anytls", "tag": "anytls-in", "listen": "::", "listen_port": options.AnyTLS.Port, "users": []any{},
			"tls": options.AnyTLS.buildTLSConfig(host, []string{"http/1.1"}),
		})
	}
	applyTransport := func(in M, p BootstrapInboundPreset) {
		switch p.TransportType {
		case "ws", "httpupgrade", "http":
			path := p.TransportPath
			if path == "" {
				path = "/"
			}
			in["transport"] = M{"type": p.TransportType, "path": path}
		case "grpc":
			svc := strings.TrimPrefix(p.TransportPath, "/")
			if svc == "" {
				svc = "sbctl-grpc"
			}
			in["transport"] = M{"type": "grpc", "service_name": svc}
		case "quic":
			in["transport"] = M{"type": "quic"}
		}
		if p.Multiplex {
			in["multiplex"] = M{"enabled": true, "padding": true}
		}
	}
	for _, p := range options.Presets {
		switch p.Protocol {
		case "vless_reality":
			inbounds = append(inbounds, M{
				"type": "vless", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
				"tls": M{
					"enabled": true, "server_name": p.HandshakeServer,
					"reality": M{"enabled": true, "handshake": M{"server": p.HandshakeServer, "server_port": p.HandshakePort}, "private_key": p.PrivateKey, "short_id": []string{p.ShortID}},
				},
			})
		case "vless_tls":
			in := M{
				"type": "vless", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
				"tls": options.AnyTLS.buildTLSConfig(host, []string{"h2", "http/1.1"}),
			}
			applyTransport(in, p)
			inbounds = append(inbounds, in)
		case "shadowsocks_2022", "shadowsocks_legacy":
			in := M{
				"type": "shadowsocks", "tag": p.Tag, "listen": "::", "listen_port": p.Port,
				"method": p.Method, "password": p.ServerPassword, "users": []any{},
			}
			if p.Multiplex {
				in["multiplex"] = M{"enabled": true, "padding": true}
			}
			inbounds = append(inbounds, in)
		case "tuic":
			inbounds = append(inbounds, M{
				"type": "tuic", "tag": p.Tag, "listen": "::", "listen_port": p.Port,
				"congestion_control": "bbr", "users": []any{},
				"tls": options.AnyTLS.buildTLSConfig(host, []string{"h3"}),
			})
		case "hysteria2":
			in := M{
				"type": "hysteria2", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
				"tls": options.AnyTLS.buildTLSConfig(host, []string{"h3"}),
			}
			if p.UpMbps > 0 {
				in["up_mbps"] = p.UpMbps
			}
			if p.DownMbps > 0 {
				in["down_mbps"] = p.DownMbps
			}
			if strings.TrimSpace(p.ObfsPassword) != "" {
				in["obfs"] = M{"type": "salamander", "password": strings.TrimSpace(p.ObfsPassword)}
			}
			if strings.TrimSpace(p.Masquerade) != "" {
				in["masquerade"] = strings.TrimSpace(p.Masquerade)
			}
			inbounds = append(inbounds, in)
		case "trojan":
			in := M{
				"type": "trojan", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
				"tls": options.AnyTLS.buildTLSConfig(host, []string{"http/1.1"}),
			}
			applyTransport(in, p)
			inbounds = append(inbounds, in)
		case "vmess":
			in := M{"type": "vmess", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{}}
			if options.AnyTLS != nil {
				in["tls"] = options.AnyTLS.buildTLSConfig(host, []string{"http/1.1"})
			}
			applyTransport(in, p)
			inbounds = append(inbounds, in)
		case "naive":
			inbounds = append(inbounds, M{
				"type": "naive", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
				"tls": options.AnyTLS.buildTLSConfig(host, []string{"h2", "http/1.1"}),
			})
		case "shadowtls":
			inbounds = append(inbounds, M{
				"type": "shadowtls", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "version": 3,
				"users":     []any{},
				"handshake": M{"server": p.HandshakeServer, "server_port": p.HandshakePort},
			})
		case "socks":
			inbounds = append(inbounds, M{
				"type": "socks", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
			})
		case "mixed":
			inbounds = append(inbounds, M{
				"type": "mixed", "tag": p.Tag, "listen": "::", "listen_port": p.Port, "users": []any{},
			})
		}
	}
	if len(inbounds) > 0 {
		config["inbounds"] = inbounds
	}
	return config
}

func pinnedNodeImage(image string) string {
	return pinnedNodeImageWithPrefixes(image, nil)
}

func pinnedDigestImage(image string) string {
	if image == "" {
		return bootstrapImage
	}
	idx := strings.LastIndex(image, "@sha256:")
	if idx <= 0 || strings.ContainsAny(image, "\r\n\x00 \t") || !hashRE.MatchString(image[idx+len("@sha256:"):]) {
		fail("CONFIG_INVALID", "agent_image 须为固定 SHA-256 镜像摘要")
	}
	return image
}

func pinnedNodeImageWithPrefixes(image string, allowedPrefixes []string) string {
	if image == "" {
		return bootstrapImage
	}
	prefixes := []string{defaultAgentRepo}
	for _, raw := range allowedPrefixes {
		if p := strings.TrimSpace(raw); p != "" {
			prefixes = append(prefixes, p)
		}
	}
	for _, prefix := range prefixes {
		fullPrefix := prefix + "@sha256:"
		if strings.HasPrefix(image, fullPrefix) && hashRE.MatchString(strings.TrimPrefix(image, fullPrefix)) {
			return image
		}
	}
	fail("CONFIG_INVALID", "agent_image 须为受信任 sing-box 仓库的固定 SHA-256 镜像摘要")
	return ""
}

func nodeInstallCommand(controlURL, code string, draft NodeDraft, options NodeBootstrapOptions, image string) string {
	tls := options.AnyTLS
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	container := draft.Container
	if container == "" {
		container = "sing-box"
	}
	owner := digest([]string{draft.ID, controlURL, draft.Connection.Address, draft.ConfigDir, container})
	compose := renderSingleContainerCompose(controlURL, draft.ID, "${SBCTL_REGISTRATION_CODE:-}", draft, options, image)
	certPath, keyPath, serverName := "", "", ""
	if tls != nil {
		if !tls.isACME() {
			certPath, keyPath = tls.CertificatePath, tls.KeyPath
		}
		serverName = draft.ServerName
		if serverName == "" {
			serverName = draft.PublicHost
		}
	}
	var out strings.Builder
	out.WriteString("sh <<'SBCTL_NODE_INSTALL'\nproject_dir=/opt/sbctl/node-deployment\nstate_dir=/var/lib/sing-box/sbctl\n")
	for _, p := range []struct{ name, value string }{{"config_dir", draft.ConfigDir}, {"container_name", container}, {"management_address", draft.Connection.Address}, {"install_owner", owner}, {"registration_code", code}, {"cert_path", certPath}, {"key_path", keyPath}, {"server_name", serverName}, {"initial_config", string(prettyJSON(initialNodeConfig(draft, options)))}} {
		fmt.Fprintf(&out, "%s=%s\n", p.name, quote(p.value))
	}
	fmt.Fprintf(&out, "write_compose() {\ncat <<'SBCTL_COMPOSE'\n%sSBCTL_COMPOSE\n}\n%srun_bootstrap\nSBCTL_NODE_INSTALL\n", compose, nodeInstallScript)
	return out.String()
}

// Retain the recipe until the first confirmed binding so code renewal and the
// first read-only inspection can recover without creating another identity.
type bootstrapDeployment struct {
	Draft            NodeDraft                `json:"bootstrap_draft"`
	ControlURL       string                   `json:"bootstrap_control_url"`
	InspectionID     string                   `json:"bootstrap_inspection_id,omitempty"`
	AnyTLS           *BootstrapAnyTLS         `json:"bootstrap_anytls,omitempty"`
	Presets          []BootstrapInboundPreset `json:"bootstrap_presets,omitempty"`
	Image            string                   `json:"bootstrap_image,omitempty"`
	TrafficInterface string                   `json:"bootstrap_interface,omitempty"`
}

func encryptBindingPresets(v *Vault, presets []BootstrapInboundPreset) []BootstrapInboundPreset {
	if len(presets) == 0 {
		return nil
	}
	out := make([]BootstrapInboundPreset, len(presets))
	copy(out, presets)
	if v == nil {
		return out
	}
	for i := range out {
		if out[i].PrivateKey != "" && !strings.HasPrefix(out[i].PrivateKey, "enc:") {
			out[i].PrivateKey = "enc:" + v.Encrypt(out[i].PrivateKey)
		}
		if out[i].ServerPassword != "" && !strings.HasPrefix(out[i].ServerPassword, "enc:") {
			out[i].ServerPassword = "enc:" + v.Encrypt(out[i].ServerPassword)
		}
		if out[i].ObfsPassword != "" && !strings.HasPrefix(out[i].ObfsPassword, "enc:") {
			out[i].ObfsPassword = "enc:" + v.Encrypt(out[i].ObfsPassword)
		}
	}
	return out
}

func decryptBindingPresets(v *Vault, presets []BootstrapInboundPreset) []BootstrapInboundPreset {
	if len(presets) == 0 || v == nil {
		return presets
	}
	out := make([]BootstrapInboundPreset, len(presets))
	copy(out, presets)
	for i := range out {
		if strings.HasPrefix(out[i].PrivateKey, "enc:") {
			out[i].PrivateKey = str(v.Decrypt(strings.TrimPrefix(out[i].PrivateKey, "enc:")))
		}
		if strings.HasPrefix(out[i].ServerPassword, "enc:") {
			out[i].ServerPassword = str(v.Decrypt(strings.TrimPrefix(out[i].ServerPassword, "enc:")))
		}
		if strings.HasPrefix(out[i].ObfsPassword, "enc:") {
			out[i].ObfsPassword = str(v.Decrypt(strings.TrimPrefix(out[i].ObfsPassword, "enc:")))
		}
	}
	return out
}

func bootstrapDeploymentFor(d *DB, nodeID string, vaults ...*Vault) (deployment bootstrapDeployment) {
	raw := str(d.Value("SELECT binding_json FROM node_management WHERE node_id=?", nodeID))
	if raw != "" {
		b := object([]byte(raw))
		if b["bootstrap_draft"] != nil {
			decode(canonical(pick(b, "bootstrap_draft", "bootstrap_control_url", "bootstrap_inspection_id", "bootstrap_anytls", "bootstrap_presets", "bootstrap_image", "bootstrap_interface")), &deployment)
			if len(vaults) > 0 && vaults[0] != nil {
				deployment.Presets = decryptBindingPresets(vaults[0], deployment.Presets)
			}
		}
	}
	return deployment
}

func rejectComposeChange(input NodeJobInput) {
	if input.DesiredContainer != "" || input.DesiredImage != "" {
		fail("COMPOSE_CHANGE_REQUIRED", "镜像和容器名称由 VPS 上的 Compose 管理，变更后请重新检查并确认绑定", 422)
	}
}
