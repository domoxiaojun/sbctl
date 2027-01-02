package sbctl

import (
	"net/url"
	"path"
	"path/filepath"
	"sbctl/internal/kernel"
	"sbctl/internal/singbox"
	"strings"
)

func validateConfigDir(dir string) {
	if dir != "/etc/sing-box" && dir != "/opt/sing-box" && !strings.HasPrefix(dir, "/opt/sbctl/managed/") {
		fail("CONFIG_PATH", "配置目录须为 /etc/sing-box、/opt/sing-box 或 /opt/sbctl/managed 下的目录", 422)
	}
	if strings.Contains(dir, `\`) || path.Clean(dir) != dir || strings.ContainsAny(dir, "\r\n\x00") {
		fail("CONFIG_PATH", "配置路径无效", 422)
	}
}

func inspectionALPN(v any) []string {
	if value, ok := v.(string); ok {
		return []string{value}
	}
	return stringsOf(v)
}

// Sections of the sing-box configuration that can be replaced as a whole.
// Inbounds belong to protocol management. Outbounds carry credentials, so they
// are listed without them and modified individually via OutboundChange.
var configSections = []string{"log", "dns", "ntp", "route", "endpoints", "certificate"}

const (
	maxConfigSection  = 200 * 1024
	maxOutboundChange = 64 * 1024
)

var allowedOutboundTypes = []string{
	"direct", "block", "socks", "http", "wireguard", "ssh",
	"vless", "vmess", "trojan", "hysteria2", "hysteria", "shadowsocks",
	"shadowtls", "naive", "tuic", "anytls", "urltest", "selector",
}

type ConfigChange struct {
	BaseHash   string `json:"base_hash"`
	Section    string `json:"section"`
	Content    any    `json:"content"`
	ContentEnc string `json:"content_enc,omitempty"`
}

func configSectionValue(section string, raw any) any {
	if section == "endpoints" {
		if arr, ok := raw.([]any); ok {
			return arr
		}
		if arr, ok := raw.([]M); ok {
			out := make([]any, 0, len(arr))
			for _, item := range arr {
				out = append(out, item)
			}
			return out
		}
	}
	return mapping(raw)
}

func configSectionsMap(cfg M) M {
	sections := M{}
	for _, name := range configSections {
		if cfg == nil {
			sections[name] = nil
			continue
		}
		sections[name] = configSectionValue(name, cfg[name])
	}
	return sections
}

func configSectionsHash(cfg M) string {
	return digest(configSectionsMap(cfg))
}

func configSectionEmpty(v any) bool {
	if v == nil {
		return true
	}
	switch x := v.(type) {
	case M:
		return len(x) == 0
	case []any:
		return len(x) == 0
	case []M:
		return len(x) == 0
	default:
		return false
	}
}

func (c ConfigChange) Validate() {
	if c.ContentEnc != "" {
		fail("INVALID_REQUEST", "不允许直接提交内部加密字段", 422)
	}
	if (c.BaseHash != "" && !hashRE.MatchString(c.BaseHash)) || !contains(configSections, c.Section) || c.Content == nil {
		fail("INVALID_REQUEST", "配置片段或版本无效", 422)
	}
	if c.Section == "endpoints" {
		switch c.Content.(type) {
		case []any, []M, M:
		default:
			fail("INVALID_REQUEST", "endpoints 配置片段必须为数组或对象", 422)
		}
	} else {
		switch c.Content.(type) {
		case M:
		default:
			fail("INVALID_REQUEST", "配置片段内容必须为 JSON 对象", 422)
		}
	}
	raw := canonical(c.Content)
	if len(raw) > maxConfigSection {
		fail("INVALID_REQUEST", "配置片段超过 200 KiB", 422)
	}
	if strings.ContainsRune(string(raw), '\x00') {
		fail("INVALID_REQUEST", "配置片段包含非法控制字符", 422)
	}
	switch c.Section {
	case "log":
		if m, ok := c.Content.(M); ok {
			if outPath := strings.TrimSpace(str(m["output"])); outPath != "" {
				cleaned := path.Clean(filepath.ToSlash(outPath))
				if strings.Contains(outPath, "..") ||
					cleaned == "/etc/sing-box" || strings.HasPrefix(cleaned, "/etc/sing-box/") ||
					cleaned == "/var/lib/sing-box" || strings.HasPrefix(cleaned, "/var/lib/sing-box/") {
					fail("INVALID_REQUEST", "log.output 不允许指向 sing-box 配置或状态目录", 422)
				}
			}
		}
	case "route":
		if m, ok := c.Content.(M); ok {
			for _, rawRS := range array(m["rule_set"]) {
				rs := mapping(rawRS)
				rsType := strings.ToLower(strings.TrimSpace(str(rs["type"])))
				if rsType == "remote" || (rsType == "" && str(rs["url"]) != "") {
					uStr := strings.TrimSpace(str(rs["url"]))
					u, err := url.Parse(uStr)
					if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || kernel.IsDisallowedPublicHost(u.Hostname()) {
						fail("INVALID_REQUEST", "route.rule_set 远程地址无效或指向受限内网/保留地址", 422)
					}
				} else if rsType == "local" || str(rs["path"]) != "" {
					pStr := strings.TrimSpace(str(rs["path"]))
					cleaned := path.Clean(filepath.ToSlash(pStr))
					if pStr == "" || strings.Contains(pStr, "..") ||
						(!strings.HasPrefix(cleaned, "/etc/sing-box/") && !strings.HasPrefix(cleaned, "/var/lib/sing-box/")) ||
						cleaned == "/var/lib/sing-box/sbctl" || strings.HasPrefix(cleaned, "/var/lib/sing-box/sbctl/") {
						fail("INVALID_REQUEST", "route.rule_set 本地路径超出允许目录范围", 422)
					}
				}
			}
		}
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
	if !contains([]string{"upsert", "delete"}, o.Action) || (o.BaseHash != "" && !hashRE.MatchString(o.BaseHash)) || !validStatName(o.Tag) || len(o.Tag) > 80 {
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
	if err := singbox.ValidateSafeOutboundMap(o.Outbound); err != nil {
		fail("INVALID_REQUEST", err.Error(), 422)
	}
	rawTag := strings.TrimSpace(str(o.Outbound["tag"]))
	if rawTag == "" {
		o.Outbound["tag"] = o.Tag
	} else if rawTag != o.Tag {
		fail("INVALID_REQUEST", "出站配置中的 tag 必须与提交标签一致", 422)
	}
}
