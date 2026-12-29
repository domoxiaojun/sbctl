package sbctl

import (
	"net/netip"
	"strings"

	"github.com/google/uuid"
)

type ProtocolChange struct {
	Preset            *ProtocolPreset `json:"preset,omitempty"`
	PresetSecret      string          `json:"preset_secret,omitempty"`
	Action            string          `json:"action"`
	BaseHash          string          `json:"base_hash"`
	Tag               string          `json:"tag"`
	SourceTag         string          `json:"source_tag,omitempty"`
	NewTag            string          `json:"new_tag,omitempty"`
	PublicHost        string          `json:"subscription_host,omitempty"`
	ServerName        string          `json:"server_name,omitempty"`
	Listen            string          `json:"listen,omitempty"`
	Port              int             `json:"port,omitempty"`
	TargetHost        string          `json:"target_host,omitempty"`
	TargetPort        int             `json:"target_port,omitempty"`
	Username          string          `json:"username,omitempty"`
	Password          string          `json:"password,omitempty"`
	UUID              string          `json:"uuid,omitempty"`
	RetireID          string          `json:"retire_id,omitempty"`
	RevokedAtRevision int64           `json:"revoked_at_revision,omitempty"`
	TemplateHash      string          `json:"retirement_template_hash,omitempty"`
}

func (p ProtocolChange) Validate() {
	p.validatePreset()
	if !contains([]string{"create", "edit", "enable", "disable", "delete"}, p.Action) || !hashRE.MatchString(p.BaseHash) || !validStatName(p.Tag) || len(p.Tag) > 80 {
		fail("INVALID_REQUEST", "协议操作、配置版本或入口标签无效", 422)
	}
	if p.NewTag != "" && (p.Action != "edit" || len(p.NewTag) > 80 || !validStatName(p.NewTag)) {
		fail("INVALID_REQUEST", "新入口标签无效", 422)
	}
	for _, host := range []string{p.PublicHost, p.ServerName} {
		if host != "" && (!contains([]string{"create", "edit"}, p.Action) || !match(`^[a-zA-Z0-9.:-]{1,253}$`, host)) {
			fail("INVALID_REQUEST", "订阅地址或 TLS 域名无效", 422)
		}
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
	if p.Action == "create" && ((p.Preset == nil && !validStatName(p.SourceTag)) || !validStatName(p.Username) || strings.HasPrefix(p.Username, "usr_") || strings.HasPrefix(p.Username, "sys_")) {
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
	SupportsPresets bool           `json:"supports_presets,omitempty"`
	NodeID          string         `json:"node_id"`
	Hash            string         `json:"hash"`
	CheckedAt       string         `json:"checked_at"`
	Items           []ProtocolItem `json:"items"`
}
