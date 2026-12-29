package sbctl

import "strings"

// Sections of the sing-box configuration that can be replaced as a whole.
// Inbounds belong to protocol management. Outbounds carry credentials, so they
// are listed without them and modified individually via OutboundChange.
var configSections = []string{"log", "dns", "ntp", "route", "endpoints", "certificate"}

const (
	maxConfigSection  = 200 * 1024
	maxOutboundChange = 64 * 1024
)

var allowedOutboundTypes = []string{
	"direct", "block", "socks", "http", "wireguard", "ssh", "tor",
	"vless", "vmess", "trojan", "hysteria2", "hysteria", "shadowsocks",
	"shadowtls", "naive", "tuic", "anytls", "urltest", "selector",
}

type ConfigChange struct {
	BaseHash string `json:"base_hash"`
	Section  string `json:"section"`
	Content  M      `json:"content"`
}

func (c ConfigChange) Validate() {
	if !hashRE.MatchString(c.BaseHash) || !contains(configSections, c.Section) || c.Content == nil {
		fail("INVALID_REQUEST", "配置片段或版本无效", 422)
	}
	if len(canonical(c.Content)) > maxConfigSection {
		fail("INVALID_REQUEST", "配置片段超过 200 KiB", 422)
	}
}

type OutboundChange struct {
	Action      string `json:"action"`
	BaseHash    string `json:"base_hash"`
	Tag         string `json:"tag"`
	Outbound    M      `json:"outbound,omitempty"`
	OutboundEnc string `json:"outbound_enc,omitempty"`
}

func (o *OutboundChange) Validate() {
	if !contains([]string{"upsert", "delete"}, o.Action) || !hashRE.MatchString(o.BaseHash) || !validStatName(o.Tag) || len(o.Tag) > 80 {
		fail("INVALID_REQUEST", "出站操作、配置版本或出站标签无效", 422)
	}
	if o.OutboundEnc != "" {
		fail("INVALID_REQUEST", "不允许直接提交内部加密字段", 422)
	}
	if o.Action == "delete" {
		if o.Tag == "direct" || o.Tag == "block" {
			fail("INVALID_REQUEST", "系统内置出站 direct / block 不可删除", 422)
		}
		if o.Outbound != nil {
			fail("INVALID_REQUEST", "删除出站不需要携带 outbound 对象", 422)
		}
		return
	}
	if len(o.Outbound) == 0 {
		fail("INVALID_REQUEST", "新增或更新出站必须提供 outbound 配置对象", 422)
	}
	rawBytes := canonical(o.Outbound)
	if len(rawBytes) > maxOutboundChange {
		fail("INVALID_REQUEST", "出站配置片段超过 64 KiB", 422)
	}
	if strings.ContainsRune(string(rawBytes), '\x00') {
		fail("INVALID_REQUEST", "出站配置包含非法控制字符", 422)
	}
	obType := strings.ToLower(strings.TrimSpace(str(o.Outbound["type"])))
	if !contains(allowedOutboundTypes, obType) {
		fail("INVALID_REQUEST", "不支持的出站类型: "+obType, 422)
	}
	rawTag := strings.TrimSpace(str(o.Outbound["tag"]))
	if rawTag == "" {
		o.Outbound["tag"] = o.Tag
	} else if rawTag != o.Tag {
		fail("INVALID_REQUEST", "出站配置中的 tag 必须与提交标签一致", 422)
	}
}
