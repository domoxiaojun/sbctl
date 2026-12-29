package sbctl

import (
	"bytes"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"

	"github.com/pelletier/go-toml/v2"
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
	LegacySSHDir              string   `toml:"ssh_dir,omitempty"`
	WebDir                    string   `toml:"web_dir"`
	InventoryFile             string   `toml:"inventory_file"`
	DiscoveryFile             string   `toml:"discovery_file"`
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
	IPGeoChina4XDB            string   `toml:"ip_geo_china_ipv4_xdb,omitempty"`
	IPGeoChina6XDB            string   `toml:"ip_geo_china_ipv6_xdb,omitempty"`
	IPGeoChinaIPv4            string   `toml:"ip_geo_china_ipv4_ipdb,omitempty"`
	IPGeoChinaIPv6            string   `toml:"ip_geo_china_ipv6_ipdb,omitempty"`
}

func DefaultSettings() Settings {
	return Settings{
		ControlDB:               "/data/control/control.db",
		TrafficDB:               "/data/traffic/traffic.db",
		TrafficSnapshot:         "/data/telemetry/traffic.json",
		PublicDir:               "/data/publication/subscriptions",
		BackupDir:               "/data/backups",
		KeyFile:                 "/run/secrets/master.key",
		SessionSeconds:          28800,
		SecureCookie:            true,
		MaxUsers:                100,
		StaleSeconds:            180,
		SyncSeconds:             30,
		ConnectionRetentionDays: 90,
		MaxConnectionRows:       500000,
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
		return 500000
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
	if len(s.AllowedOrigins) == 0 || s.SessionSeconds < 300 || s.SessionSeconds > 86400 || s.MaxUsers < 1 || s.MaxUsers > 5000 || s.StaleSeconds < 30 || s.StaleSeconds > 3600 || s.SyncSeconds < 5 || s.SyncSeconds > 300 {
		fail("CONFIG_INVALID", "主控配置超出范围")
	}
	for _, rawPrefix := range s.AllowedAgentImagePrefixes {
		prefix := strings.TrimSpace(rawPrefix)
		if prefix == "" || strings.ContainsAny(prefix, ":@\r\n\x00") || strings.Contains(prefix, "..") || !match(`^[a-z0-9][a-z0-9._/-]{1,200}$`, prefix) {
			fail("CONFIG_INVALID", "allowed_agent_image_prefixes 须为合法的镜像仓库前缀（不含 tag 或 digest）")
		}
	}
	if (s.IPGeoChinaIPv4 != "" && s.IPGeoChina4XDB != "") || (s.IPGeoChinaIPv6 != "" && s.IPGeoChina6XDB != "") {
		fail("CONFIG_INVALID", "同一地址族请选择一个中国大陆定位库（IPDB 或 XDB）")
	}
	for _, dbPath := range []string{s.IPGeoWorldMMDB, s.IPGeoChinaIPv4, s.IPGeoChinaIPv6, s.IPGeoChina4XDB, s.IPGeoChina6XDB} {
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
