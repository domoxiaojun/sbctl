package sbctl

import (
	"bytes"
	"encoding/base64"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
	"golang.org/x/crypto/curve25519"
)

var identityRE = regexp.MustCompile(`^[a-z][a-z0-9_-]{2,79}$`)
var hashRE = regexp.MustCompile(`^[a-f0-9]{64}$`)
var compiledRegexCache sync.Map

func validIdentity(s string) {
	if !identityRE.MatchString(s) {
		fail("INVALID_REQUEST", "身份标识无效", 422)
	}
}
func match(pattern, s string) bool {
	if cached, ok := compiledRegexCache.Load(pattern); ok {
		return cached.(*regexp.Regexp).MatchString(s)
	}
	re := regexp.MustCompile(pattern)
	compiledRegexCache.Store(pattern, re)
	return re.MatchString(s)
}

type Settings struct {
	ControlDB                 string   `toml:"control_db"`
	TrafficDB                 string   `toml:"traffic_db"`
	TrafficSnapshot           string   `toml:"traffic_snapshot"`
	PublicDir                 string   `toml:"public_dir"`
	PublicAccessDir           string   `toml:"public_access_dir,omitempty"`
	BackupDir                 string   `toml:"backup_dir,omitempty"`
	KeyFile                   string   `toml:"key_file"`
	PublicBaseURL             string   `toml:"public_base_url"`
	AllowedOrigins            []string `toml:"allowed_origins"`
	SessionSeconds            int      `toml:"session_seconds"`
	SecureCookie              bool     `toml:"secure_cookie"`
	MaxUsers                  int      `toml:"max_users"`
	StaleSeconds              int      `toml:"stale_seconds"`
	SyncSeconds               int      `toml:"sync_seconds"`
	LegacySSHDir              string   `toml:"ssh_dir,omitempty"`        // Deprecated: kept only for legacy server.toml DisallowUnknownFields compatibility.
	WebDir                    string   `toml:"web_dir"`
	InventoryFile             string   `toml:"inventory_file"`
	DiscoveryFile             string   `toml:"discovery_file,omitempty"` // Deprecated: kept only for legacy server.toml DisallowUnknownFields compatibility.
	TrustedProxies            []string `toml:"trusted_proxies"`
	AgentAllowedCIDRs         []string `toml:"agent_allowed_cidrs"`
	AgentListen               string   `toml:"agent_listen,omitempty"`
	AgentControlURL           string   `toml:"agent_control_url,omitempty"`
	AgentImage                string   `toml:"agent_image,omitempty"`
	AllowedAgentImagePrefixes []string `toml:"allowed_agent_image_prefixes,omitempty"`
	AlertWebhookURL           string   `toml:"alert_webhook_url,omitempty"`
	AlertWebhookFormat        string   `toml:"alert_webhook_format,omitempty"`
	AlertWebhookChatID        string   `toml:"alert_webhook_chat_id,omitempty"`
	AlertWebhookSecret        string   `toml:"alert_webhook_secret,omitempty"`
	ConnectionRetentionDays   int      `toml:"connection_retention_days"`
	MaxConnectionRows         int      `toml:"max_connection_rows,omitempty"`
	TLSAutoCheckHours         int      `toml:"tls_auto_check_hours,omitempty"`
	IPGeoWorldMMDB            string   `toml:"ip_geo_world_mmdb,omitempty"`
	IPGeoASNMMDB              string   `toml:"ip_geo_asn_mmdb,omitempty"`
	IPGeoChinaIPv4            string   `toml:"ip_geo_china_ipv4_ipdb,omitempty"`
	IPGeoChinaIPv6            string   `toml:"ip_geo_china_ipv6_ipdb,omitempty"`
	UpdaterURL                string   `toml:"updater_url,omitempty"`
	UpdaterSecret             string   `toml:"updater_secret,omitempty"`
	ReleaseAPIURL             string   `toml:"release_api_url,omitempty"`
}

func DefaultSettings() Settings {
	return Settings{
		ControlDB:               "/data/control/control.db",
		TrafficDB:               "/data/traffic/traffic.db",
		TrafficSnapshot:         "/data/telemetry/traffic.json",
		PublicDir:               "/data/publication/subscriptions",
		BackupDir:               "/data/backups",
		KeyFile:                 "/run/secrets/master.key",
		SessionSeconds:          defaultSessionSeconds,
		SecureCookie:            true,
		MaxUsers:                100,
		StaleSeconds:            180,
		SyncSeconds:             30,
		ConnectionRetentionDays: 14,
		MaxConnectionRows:       200000,
		TLSAutoCheckHours:       24,
		WebDir:                  "/opt/sbctl/web",
		InventoryFile:           "/data/inventory/nodes.json",
		DiscoveryFile:           "/data/discovery/tailscale.json",
		AgentImage:              bootstrapImage,
		AgentAllowedCIDRs:       []string{"127.0.0.0/8", "::1/128"},
	}
}
func env(name, fallback string) string {
	if s := os.Getenv(name); s != "" {
		return s
	}
	return fallback
}
func (s Settings) maxConnectionRows() int {
	if s.MaxConnectionRows <= 0 {
		return 200000
	}
	return s.MaxConnectionRows
}
func (s Settings) backupDir() string {
	dir := strings.TrimSpace(s.BackupDir)
	if dir == "" {
		dir = env("SBCTL_BACKUP_DIR", "/data/backups")
	}
	return filepath.Clean(dir)
}
func (s Settings) publicStore() PublicStore {
	accessDir := s.PublicAccessDir
	if accessDir == "" {
		accessDir = env("SBCTL_ACCESS_DIR", "")
	}
	return PublicStore{Root: s.PublicDir, AccessDir: accessDir}
}
func parseCommaList(raw string) []string {
	var out []string
	for _, item := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(item); v != "" {
			out = append(out, v)
		}
	}
	return out
}
func LoadSettings() Settings {
	s := DefaultSettings()
	check(toml.NewDecoder(bytes.NewReader(read(env("SBCTL_CONFIG", "/opt/sbctl/config/server.host.toml")))).DisallowUnknownFields().Decode(&s))
	u, e := url.Parse(s.PublicBaseURL)
	if e != nil || u.Scheme != "https" || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		fail("CONFIG_INVALID", "订阅基础地址必须为 HTTPS")
	}
	s.PublicBaseURL = strings.TrimRight(s.PublicBaseURL, "/")
	if s.ConnectionRetentionDays < 1 || s.ConnectionRetentionDays > 90 {
		fail("CONFIG_INVALID", "连接明细保留期必须为 1 到 90 天")
	}
	if s.MaxConnectionRows < 0 || (s.MaxConnectionRows > 0 && (s.MaxConnectionRows < 10000 || s.MaxConnectionRows > 5000000)) {
		fail("CONFIG_INVALID", "连接明细最大留存行数必须为 0 或 10000 到 5000000")
	}
	if s.TLSAutoCheckHours < 0 || s.TLSAutoCheckHours > 168 {
		fail("CONFIG_INVALID", "TLS 自动巡检周期必须为 0 到 168 小时")
	}
	if strings.ContainsAny(s.AlertWebhookSecret, "\r\n\x00") || len(s.AlertWebhookSecret) > 512 {
		fail("CONFIG_INVALID", "告警 Webhook 签名密钥无效")
	}
	if s.AlertWebhookURL != "" {
		u, err := url.Parse(s.AlertWebhookURL)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
			fail("CONFIG_INVALID", "告警 Webhook 需要有效的 HTTPS 接收地址")
		}
	}
	if !contains([]string{"", "json", "slack", "telegram", "bark"}, s.AlertWebhookFormat) {
		fail("CONFIG_INVALID", "告警 Webhook 格式必须为 json、slack、telegram 或 bark")
	}
	if s.AlertWebhookFormat == "telegram" && s.AlertWebhookURL != "" && strings.TrimSpace(s.AlertWebhookChatID) == "" {
		fail("CONFIG_INVALID", "Telegram 告警需要设置 alert_webhook_chat_id")
	}
	if len(s.AllowedOrigins) == 0 || s.SessionSeconds < minSessionSeconds || s.SessionSeconds > maxSessionSeconds || s.MaxUsers < 1 || s.MaxUsers > 5000 || s.StaleSeconds < 30 || s.StaleSeconds > 3600 || s.SyncSeconds < 5 || s.SyncSeconds > 300 {
		fail("CONFIG_INVALID", "主控配置超出范围")
	}
	for _, rawPrefix := range s.AllowedAgentImagePrefixes {
		prefix := strings.TrimSpace(rawPrefix)
		if prefix == "" || strings.ContainsAny(prefix, ":@\r\n\x00") || strings.Contains(prefix, "..") || !match(`^[a-z0-9][a-z0-9._/-]{1,200}$`, prefix) {
			fail("CONFIG_INVALID", "allowed_agent_image_prefixes 须为合法的镜像仓库前缀（不含 tag 或 digest）")
		}
	}
	for _, dbPath := range []string{s.IPGeoWorldMMDB, s.IPGeoASNMMDB, s.IPGeoChinaIPv4, s.IPGeoChinaIPv6} {
		if strings.ContainsAny(dbPath, "\r\n\x00") || len(dbPath) > 4096 {
			fail("CONFIG_INVALID", "离线 IP 库路径无效")
		}
	}
	if strings.ContainsAny(s.BackupDir, "\r\n\x00") {
		fail("CONFIG_INVALID", "backup_dir 路径无效")
	}
	if s.AgentListen = strings.TrimSpace(s.AgentListen); s.AgentListen != "" {
		if _, _, err := net.SplitHostPort(s.AgentListen); err != nil {
			fail("CONFIG_INVALID", "agent_listen 必须为有效的 host:port 地址")
		}
	}
	s.AgentImage = pinnedNodeImageWithPrefixes(s.AgentImage, s.AllowedAgentImagePrefixes)
	for _, proxy := range s.TrustedProxies {
		p, ok := proxyPrefix(proxy)
		if !ok {
			fail("CONFIG_INVALID", "受信任反代必须是 IP 地址或 CIDR 网段")
		}
		if p.Bits() == 0 {
			fail("CONFIG_INVALID", "受信任反代不允许配置 0.0.0.0/0 或 ::/0 全网放行")
		}
	}
	if raw := strings.TrimSpace(os.Getenv("SBCTL_AGENT_ALLOWED_CIDRS")); raw != "" {
		s.AgentAllowedCIDRs = parseCommaList(raw)
	}
	if raw := strings.TrimSpace(os.Getenv("SBCTL_UPDATER_URL")); raw != "" {
		s.UpdaterURL = raw
	}
	if raw := strings.TrimSpace(os.Getenv("SBCTL_UPDATER_SECRET")); raw != "" {
		s.UpdaterSecret = raw
	}
	if raw := strings.TrimSpace(os.Getenv("SBCTL_RELEASE_API_URL")); raw != "" {
		s.ReleaseAPIURL = raw
	}
	s.UpdaterURL = strings.TrimRight(strings.TrimSpace(s.UpdaterURL), "/")
	if s.UpdaterURL != "" {
		uu, err := url.Parse(s.UpdaterURL)
		if err != nil || (uu.Scheme != "http" && uu.Scheme != "https") || uu.Hostname() == "" || uu.User != nil {
			fail("CONFIG_INVALID", "updater_url 必须是有效的本机 HTTP/HTTPS 地址")
		}
		h := uu.Hostname()
		if !strings.EqualFold(h, "localhost") {
			addr, parseErr := netip.ParseAddr(h)
			if parseErr != nil || !addr.Unmap().IsLoopback() {
				fail("CONFIG_INVALID", "安全策略要求 updater_url 仅指向本机回环地址 (127.0.0.1 / ::1 / localhost)")
			}
		}
	}
	if strings.ContainsAny(s.UpdaterSecret, "\r\n\x00") || len(s.UpdaterSecret) > 512 {
		fail("CONFIG_INVALID", "updater_secret 格式无效")
	}
	if s.AgentControlURL = strings.TrimRight(strings.TrimSpace(s.AgentControlURL), "/"); s.AgentControlURL != "" {
		validateAgentControlURL(s.AgentControlURL)
	}
	for _, cidr := range s.AgentAllowedCIDRs {
		p, ok := proxyPrefix(cidr)
		if !ok {
			fail("CONFIG_INVALID", "Agent 来源网段必须是 IP 地址或 CIDR 网段")
		}
		if p.Bits() == 0 {
			fail("CONFIG_INVALID", "Agent 来源白名单不允许配置 0.0.0.0/0 或 ::/0 全网放行")
		}
	}
	return s
}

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
		_, hasUsers := in["users"]
		if strings.HasPrefix(method, "2022-") {
			if method != "2022-blake3-aes-128-gcm" && method != "2022-blake3-aes-256-gcm" {
				return false
			}
			return str(in["password"]) != "" && (hasUsers || boolean(in["managed"]))
		}
		return boolean(in["managed"]) || hasUsers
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
	if inSNI == "" && !boolean(mapping(tlsObj["reality"])["enabled"]) {
		if acmeObj := mapping(tlsObj["acme"]); len(acmeObj) > 0 {
			inSNI = firstNonEmptyString(acmeObj["domain"])
		}
	}
	if _, parseErr := netip.ParseAddr(inSNI); parseErr == nil {
		inSNI = ""
	}
	if _, parseErr := netip.ParseAddr(ep.SNI); parseErr == nil {
		ep.SNI = ""
	}
	if !preferCurrentSNI && inSNI != "" {
		ep.SNI = inSNI
	}
	if ep.SNI == "" && inSNI != "" {
		ep.SNI = inSNI
	}
	if ep.SNI == "" && tlsEnabled {
		if _, parseErr := netip.ParseAddr(ep.Server); parseErr != nil {
			ep.SNI = ep.Server
		}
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

	ep.CongestionControl = ""
	ep.ZeroRTTHandshake = false
	ep.UDPRelayMode = ""
	if p == "tuic" {
		ep.CongestionControl = strings.ToLower(strings.TrimSpace(str(in["congestion_control"])))
		ep.ZeroRTTHandshake = boolean(in["zero_rtt_handshake"])
		ep.UDPRelayMode = strings.ToLower(strings.TrimSpace(str(in["udp_relay_mode"])))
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
	if p == "hysteria2" || p == "hysteria" {
		if rawObfs, ok := in["obfs"].(string); ok {
			ep.ObfsPassword = strings.TrimSpace(rawObfs)
		} else {
			obfs := mapping(in["obfs"])
			ep.ObfsType = str(obfs["type"])
			ep.ObfsPassword = str(obfs["password"])
		}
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
	// XTLS Vision flow is only valid over raw TCP; clear it if a non-TCP transport is configured.
	if p == "vless" && ep.TransportType != "" && ep.TransportType != "tcp" {
		ep.Flow = ""
	}
}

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
	CongestionControl    string   `json:"congestion_control,omitempty" toml:"congestion_control,omitempty"`
	ZeroRTTHandshake     bool     `json:"zero_rtt_handshake,omitempty" toml:"zero_rtt_handshake,omitempty"`
	UDPRelayMode         string   `json:"udp_relay_mode,omitempty" toml:"udp_relay_mode,omitempty"`
}

func (e *Endpoint) Validate() {
	if !isManagedProtocol(e.Protocol) || !match(`^[a-zA-Z0-9_-]{1,64}$`, e.Tag) || !match(`^[a-zA-Z0-9.:-]{1,253}$`, e.Server) || e.Port < 1 || e.Port > 65535 || len(e.ALPN) > 4 {
		fail("ENDPOINT_INVALID", "入口配置无效")
	}
	if e.SNI != "" {
		if _, err := netip.ParseAddr(e.SNI); err == nil {
			// Legacy rows or older agents may have persisted an IPv4/IPv6 literal as SNI;
			// clear it transparently instead of failing reads or adoption.
			e.SNI = ""
		} else if !match(`^[a-zA-Z0-9.-]{1,253}$`, e.SNI) {
			fail("ENDPOINT_INVALID", "入口配置无效")
		}
	}
	if e.InboundID != "" {
		validIdentity(e.InboundID)
	}
	if e.ALPN == nil && e.Protocol == "tuic" {
		e.ALPN = []string{"h3"}
	}
	for _, a := range e.ALPN {
		if !match(`^[A-Za-z0-9./_-]{1,32}$`, a) {
			fail("ENDPOINT_INVALID", "ALPN 无效")
		}
	}
	for _, s := range []string{e.Flow, e.Method, e.ObfsType, e.TransportType, e.CongestionControl, e.UDPRelayMode} {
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

// sanitizeAdoptedEndpoints defensively filters and cleans endpoints returned by
// older or heterogeneous agents during node adoption/configuration:
//   - skips unsupported protocols (e.g. local socks/http/mixed/shadowtls/naive)
//   - skips entries missing valid tags, server addresses, or ports
//   - clears IPv4/IPv6 literals erroneously populated as TLS SNI
func sanitizeAdoptedEndpoints(value any) ([]Endpoint, int) {
	var rawEps []Endpoint
	switch raw := value.(type) {
	case []byte:
		decode(raw, &rawEps)
	case string:
		decode([]byte(raw), &rawEps)
	default:
		decode(canonical(value), &rawEps)
	}
	clean := make([]Endpoint, 0, len(rawEps))
	seenTags := map[string]bool{}
	seenIDs := map[string]bool{}
	skipped := 0
	for _, ep := range rawEps {
		ep.Protocol = strings.ToLower(strings.TrimSpace(ep.Protocol))
		ep.Tag = strings.TrimSpace(ep.Tag)
		ep.Server = strings.TrimSpace(ep.Server)
		ep.SNI = strings.TrimSpace(ep.SNI)
		if !isManagedProtocol(ep.Protocol) || !match(`^[a-zA-Z0-9_-]{1,64}$`, ep.Tag) || !match(`^[a-zA-Z0-9.:-]{1,253}$`, ep.Server) || ep.Port < 1 || ep.Port > 65535 {
			skipped++
			continue
		}
		if ep.SNI != "" {
			if _, err := netip.ParseAddr(ep.SNI); err == nil || !match(`^[a-zA-Z0-9.-]{1,253}$`, ep.SNI) {
				ep.SNI = ""
			}
		}
		if len(ep.ALPN) > 4 {
			ep.ALPN = ep.ALPN[:4]
		}
		if ep.InboundID == "" || !identityRE.MatchString(ep.InboundID) {
			ep.InboundID = legacyInboundID(ep)
		}
		if seenTags[ep.Tag] || seenIDs[ep.InboundID] {
			skipped++
			continue
		}
		if Attempt(func() { ep.Validate() }) != nil {
			skipped++
			continue
		}
		seenTags[ep.Tag] = true
		seenIDs[ep.InboundID] = true
		clean = append(clean, ep)
	}
	return normalizeEndpoints(clean), skipped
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
