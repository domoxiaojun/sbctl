package sbctl

import (
	"net/netip"
	"strings"

	"github.com/google/uuid"
)

type ProtocolChange struct {
	Action            string `json:"action"`
	BaseHash          string `json:"base_hash"`
	Tag               string `json:"tag"`
	SourceTag         string `json:"source_tag,omitempty"`
	NewTag            string `json:"new_tag,omitempty"`
	PublicHost        string `json:"subscription_host,omitempty"`
	ServerName        string `json:"server_name,omitempty"`
	Listen            string `json:"listen,omitempty"`
	Port              int    `json:"port,omitempty"`
	TargetHost        string `json:"target_host,omitempty"`
	TargetPort        int    `json:"target_port,omitempty"`
	Username          string `json:"username,omitempty"`
	Password          string `json:"password,omitempty"`
	UUID              string `json:"uuid,omitempty"`
	RawInbound        M      `json:"raw_inbound,omitempty"`
	RawInboundEnc     string `json:"raw_inbound_enc,omitempty"`
	RetireID          string `json:"retire_id,omitempty"`
	RevokedAtRevision int64  `json:"revoked_at_revision,omitempty"`
	TemplateHash      string `json:"retirement_template_hash,omitempty"`
}

const maxRawInboundBytes = 64 * 1024

var allowedRawInboundTypes = []string{
	"anytls", "tuic", "vless", "vmess", "trojan", "hysteria2", "hysteria",
	"shadowsocks", "naive", "shadowtls", "socks", "http", "mixed", "direct",
}

func (p *ProtocolChange) Validate() {
	p.Action = strings.TrimSpace(p.Action)
	p.BaseHash = strings.TrimSpace(p.BaseHash)
	p.Tag = strings.TrimSpace(p.Tag)
	p.SourceTag = strings.TrimSpace(p.SourceTag)
	p.NewTag = strings.TrimSpace(p.NewTag)
	p.PublicHost = strings.TrimSpace(p.PublicHost)
	p.ServerName = strings.TrimSpace(p.ServerName)
	p.Listen = strings.TrimSpace(p.Listen)
	p.TargetHost = strings.TrimSpace(p.TargetHost)
	p.Username = strings.TrimSpace(p.Username)
	if !contains([]string{"create", "create_raw", "edit", "enable", "disable", "delete"}, p.Action) || (p.BaseHash != "" && !hashRE.MatchString(p.BaseHash)) || !validStatName(p.Tag) || len(p.Tag) > 80 {
		fail("INVALID_REQUEST", "协议操作、配置版本或入口标签无效", 422)
	}
	if p.RawInboundEnc != "" {
		fail("INVALID_REQUEST", "不允许直接提交内部加密字段", 422)
	}
	if p.NewTag != "" && (p.Action != "edit" || len(p.NewTag) > 80 || !validStatName(p.NewTag)) {
		fail("INVALID_REQUEST", "新入口标签无效", 422)
	}
	for _, host := range []string{p.PublicHost, p.ServerName} {
		if host != "" && (!contains([]string{"create", "create_raw", "edit"}, p.Action) || !match(`^[a-zA-Z0-9.:-]{1,253}$`, host)) {
			fail("INVALID_REQUEST", "订阅地址或 TLS 域名无效", 422)
		}
	}
	if p.Action == "create_raw" {
		if len(p.RawInbound) == 0 {
			fail("INVALID_REQUEST", "从零新增协议必须提供完整 inbound 配置对象", 422)
		}
		rawBytes := canonical(p.RawInbound)
		if len(rawBytes) > maxRawInboundBytes {
			fail("INVALID_REQUEST", "入站配置片段超过 64 KiB", 422)
		}
		if strings.ContainsRune(string(rawBytes), '\x00') {
			fail("INVALID_REQUEST", "入站配置包含非法控制字符", 422)
		}
		inType := strings.ToLower(strings.TrimSpace(str(p.RawInbound["type"])))
		if !contains(allowedRawInboundTypes, inType) {
			fail("INVALID_REQUEST", "不支持的入站协议类型: "+inType, 422)
		}
		rawTag := strings.TrimSpace(str(p.RawInbound["tag"]))
		if rawTag == "" {
			p.RawInbound["tag"] = p.Tag
		} else if rawTag != p.Tag {
			fail("INVALID_REQUEST", "入站配置中的 tag 必须与提交标签一致", 422)
		}
		port := int(integer(p.RawInbound["listen_port"]))
		if port < 1 || port > 65535 {
			fail("INVALID_REQUEST", "入站配置中的 listen_port 须在 1 到 65535 之间", 422)
		}
		listen := strings.TrimSpace(str(p.RawInbound["listen"]))
		if listen == "" {
			listen = "::"
			p.RawInbound["listen"] = listen
		}
		if _, err := netip.ParseAddr(listen); err != nil {
			fail("INVALID_REQUEST", "入站配置中的 listen 必须是有效的 IPv4 或 IPv6 地址", 422)
		}
		for _, rawUser := range array(p.RawInbound["users"]) {
			um := mapping(rawUser)
			for _, field := range []string{"name", "username"} {
				uName := strings.TrimSpace(str(um[field]))
				if strings.HasPrefix(uName, "usr_") || uName == "sys_probe" {
					fail("INVALID_REQUEST", "raw_inbound.users 不允许使用主控保留用户前缀 usr_* 或 sys_probe", 422)
				}
			}
		}
		if tlsMap := mapping(p.RawInbound["tls"]); len(tlsMap) > 0 {
			for _, pf := range []string{"certificate_path", "key_path"} {
				if pVal := strings.TrimSpace(str(tlsMap[pf])); pVal != "" && strings.Contains(pVal, "..") {
					fail("INVALID_REQUEST", "入站 TLS 证书路径不允许包含 ..", 422)
				}
			}
		}
		return
	}
	if p.RawInbound != nil {
		fail("INVALID_REQUEST", "仅 create_raw 操作允许携带 raw_inbound", 422)
	}
	if p.Action == "create" || p.Action == "edit" {
		if p.Port < 1 || p.Port > 65535 {
			fail("INVALID_REQUEST", "监听端口须为 1 至 65535", 422)
		}
		if _, err := netip.ParseAddr(p.Listen); err != nil {
			fail("INVALID_REQUEST", "监听地址必须是 IPv4 或 IPv6 地址", 422)
		}
		if p.TargetHost != "" && !match(`^[a-zA-Z0-9.:-]{1,253}$`, p.TargetHost) {
			fail("INVALID_REQUEST", "转发目标地址无效", 422)
		}
		if p.TargetPort < 0 || p.TargetPort > 65535 {
			fail("INVALID_REQUEST", "转发目标端口无效", 422)
		}
	}
	if p.Action == "create" && (!validStatName(p.SourceTag) || !validStatName(p.Username) || strings.HasPrefix(p.Username, "usr_") || strings.HasPrefix(p.Username, "sys_")) {
		fail("INVALID_REQUEST", "请选择配置模板并填写独立的本地用户名", 422)
	}
	if len(p.Password) > 256 || strings.ContainsAny(p.Password, "\x00\r\n") {
		fail("INVALID_REQUEST", "密码格式无效", 422)
	}
	if p.UUID != "" {
		if _, err := uuid.Parse(p.UUID); err != nil {
			fail("INVALID_REQUEST", "UUID 无效", 422)
		}
	}
}

type ProtocolItem struct {
	InboundID  string `json:"inbound_id,omitempty"`
	Referenced bool   `json:"referenced,omitempty"`
	Tag        string `json:"tag"`
	Protocol   string `json:"protocol"`
	Listen     string `json:"listen"`
	Port       int    `json:"port"`
	Enabled    bool   `json:"enabled"`
	Managed    bool   `json:"managed"`
	UserCount  int    `json:"user_count"`
	TLS        bool   `json:"tls"`
	Method     string `json:"method"`
	TargetHost string `json:"target_host"`
	TargetPort int    `json:"target_port"`
}
type ProtocolCatalog struct {
	NodeID    string         `json:"node_id"`
	Hash      string         `json:"hash"`
	CheckedAt string         `json:"checked_at"`
	Items     []ProtocolItem `json:"items"`
}

// decodeProtocolCatalog decodes an Agent "protocols" or maintenance catalog payload while
// tolerating forward/backward feature-flag fields (such as supports_presets) returned by
// sing-box agents, producing a strict OpenAPI-compliant ProtocolCatalog for persistence.
func decodeProtocolCatalog(raw any) ProtocolCatalog {
	var wire struct {
		NodeID          string         `json:"node_id"`
		Hash            string         `json:"hash"`
		CheckedAt       string         `json:"checked_at"`
		Items           []ProtocolItem `json:"items"`
		SupportsPresets bool           `json:"supports_presets,omitempty"`
	}
	decodeTrusted(canonical(raw), &wire)
	if wire.Items == nil {
		wire.Items = []ProtocolItem{}
	}
	return ProtocolCatalog{
		NodeID:    wire.NodeID,
		Hash:      wire.Hash,
		CheckedAt: wire.CheckedAt,
		Items:     wire.Items,
	}
}
