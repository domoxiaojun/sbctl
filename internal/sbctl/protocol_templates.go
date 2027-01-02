package sbctl

import (
	"crypto/rand"
	"fmt"
	"sbctl/internal/singbox"
	"sort"
	"strings"
)

const protocolTemplatesMetaKey = "protocol-templates-custom"

type ProtocolKeygenInput struct {
	Kind string `json:"kind"` // "reality" | "wireguard" | "ss2022_128" | "ss2022_256" | "uuid" | "password"
}

type ProtocolTemplate struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Category    string `json:"category"` // "inbound" | "outbound"
	Protocol    string `json:"protocol"`
	Description string `json:"description"`
	Config      M      `json:"config"`
	BuiltIn     bool   `json:"built_in"`
	CreatedAt   string `json:"created_at,omitempty"`
}

type SaveProtocolTemplateInput struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Category    string `json:"category"` // "inbound" | "outbound"
	Protocol    string `json:"protocol"`
	Description string `json:"description,omitempty"`
	Config      M      `json:"config"`
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		fail("INTERNAL_ERROR", "随机数生成失败", 500)
	}
	return b
}

// GenerateProtocolKeypair generates cryptographically valid keys matching sing-box formats:
// - reality: base64.RawURLEncoding X25519 keypair + 8-byte hex short_id + UUIDv4
// - wireguard: base64.StdEncoding X25519 keypair
// - ss2022_128 / ss2022_256: 16-byte / 32-byte base64.StdEncoding PSK
func (c *Control) GenerateProtocolKeypair(in ProtocolKeygenInput) M {
	return singbox.GenerateKeypair(in.Kind)
}

func builtInProtocolTemplates() []ProtocolTemplate {
	return []ProtocolTemplate{
		{
			ID:          "builtin-vless-reality",
			Name:        "VLESS + Vision + Reality（免证书主力）",
			Category:    "inbound",
			Protocol:    "vless",
			Description: "无需域名证书，强伪装抗主动探测，适合作为主节点 TCP 入口。",
			BuiltIn:     true,
			Config: M{
				"type":        "vless",
				"tag":         "vless-reality-in",
				"listen":      "::",
				"listen_port": 443,
				"users":       []M{{"name": "default", "uuid": "<UUID>", "flow": "xtls-rprx-vision"}},
				"tls": M{
					"enabled":     true,
					"server_name": "www.microsoft.com",
					"reality": M{
						"enabled":     true,
						"handshake":   M{"server": "www.microsoft.com", "server_port": 443},
						"private_key": "<REALITY_PRIVATE_KEY>",
						"short_id":    []string{"<REALITY_SHORT_ID>"},
					},
				},
			},
		},
		{
			ID:          "builtin-hysteria2-acme",
			Name:        "Hysteria2（QUIC 高吞吐 · 原生 ACME）",
			Category:    "inbound",
			Protocol:    "hysteria2",
			Description: "UDP/QUIC 拥塞控制，弱网高丢包链路加速首选，支持 sing-box 原生 ACME 自动签发证书。",
			BuiltIn:     true,
			Config: M{
				"type":        "hysteria2",
				"tag":         "hy2-in",
				"listen":      "::",
				"listen_port": 8443,
				"up_mbps":     100,
				"down_mbps":   100,
				"users":       []M{{"name": "default", "password": "<PASSWORD>"}},
				"tls": M{
					"enabled":     true,
					"server_name": "example.com",
					"acme": M{
						"domain":         []string{"example.com"},
						"data_directory": "/etc/sing-box/acme",
					},
				},
			},
		},
		{
			ID:          "builtin-ss2022-128",
			Name:        "Shadowsocks 2022（AES-128-GCM 多用户）",
			Category:    "inbound",
			Protocol:    "shadowsocks",
			Description: "极低 CPU 开销、支持中转与多用户独立密钥计费，兼容全平台客户端。",
			BuiltIn:     true,
			Config: M{
				"type":        "shadowsocks",
				"tag":         "ss2022-in",
				"listen":      "::",
				"listen_port": 8388,
				"method":      "2022-blake3-aes-128-gcm",
				"password":    "<SS2022_SERVER_PSK>",
				"users":       []M{{"name": "default", "password": "<SS2022_USER_PSK>"}},
			},
		},
		{
			ID:          "builtin-anytls",
			Name:        "AnyTLS（动态填充抗特征）",
			Category:    "inbound",
			Protocol:    "anytls",
			Description: "轻量级 TLS 代理协议，内置灵活填充方案并支持多用户独立密码统计。",
			BuiltIn:     true,
			Config: M{
				"type":        "anytls",
				"tag":         "anytls-in",
				"listen":      "::",
				"listen_port": 9443,
				"users":       []M{{"name": "default", "password": "<PASSWORD>"}},
				"tls": M{
					"enabled":          true,
					"server_name":      "example.com",
					"certificate_path": "/etc/sing-box/fullchain.pem",
					"key_path":         "/etc/sing-box/privkey.pem",
				},
			},
		},
		{
			ID:          "builtin-outbound-socks5",
			Name:        "SOCKS5 住宅代理落地出站",
			Category:    "outbound",
			Protocol:    "socks",
			Description: "将 AI / 流媒体等敏感流量转发至独立住宅 SOCKS5 落地出口。",
			BuiltIn:     true,
			Config: M{
				"type":        "socks",
				"tag":         "residential-socks-out",
				"server":      "127.0.0.1",
				"server_port": 1080,
				"version":     "5",
				"username":    "<USERNAME>",
				"password":    "<PASSWORD>",
			},
		},
		{
			ID:          "builtin-outbound-wireguard",
			Name:        "WireGuard / WARP 落地端点",
			Category:    "outbound",
			Protocol:    "wireguard",
			Description: "通过 WireGuard 或 Cloudflare WARP 隧道清洗出口 IP（sing-box 1.11+ endpoints[] 格式，解锁 AI / 流媒体）。",
			BuiltIn:     true,
			Config: M{
				"type":        "wireguard",
				"tag":         "warp-out",
				"address":     []string{"172.16.0.2/32", "2606:4700:110::2/128"},
				"private_key": "<WG_PRIVATE_KEY>",
				"mtu":         1280,
				"peers": []M{
					{
						"address":     "engage.cloudflareclient.com",
						"port":        2408,
						"public_key":  "<WG_PEER_PUBLIC_KEY>",
						"allowed_ips": []string{"0.0.0.0/0", "::/0"},
					},
				},
			},
		},
	}
}

func (c *Control) loadCustomProtocolTemplatesTx(d *DB) []ProtocolTemplate {
	out := []ProtocolTemplate{}
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", protocolTemplatesMetaKey)); raw != "" {
		_ = Attempt(func() {
			if strings.HasPrefix(raw, "enc:") {
				decode(canonical(c.Vault.Decrypt(strings.TrimPrefix(raw, "enc:"))), &out)
			} else {
				decode([]byte(raw), &out)
			}
		})
	}
	return out
}

func (c *Control) ListProtocolTemplates() M {
	items := builtInProtocolTemplates()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		custom := c.loadCustomProtocolTemplatesTx(d)
		sort.Slice(custom, func(i, j int) bool {
			return custom[i].CreatedAt > custom[j].CreatedAt
		})
		items = append(items, custom...)
	})
	return M{"items": items}
}

func (c *Control) SaveProtocolTemplate(actor, key string, in SaveProtocolTemplateInput) M {
	name := strings.TrimSpace(in.Name)
	if name == "" || len(name) > 80 {
		fail("INVALID_REQUEST", "模板名称须为 1 至 80 字符", 422)
	}
	cat := strings.TrimSpace(in.Category)
	if !contains([]string{"inbound", "outbound"}, cat) {
		fail("INVALID_REQUEST", "模板类别须为 inbound 或 outbound", 422)
	}
	proto := strings.ToLower(strings.TrimSpace(in.Protocol))
	if proto == "" || len(proto) > 40 || !match(`^[a-z0-9_-]+$`, proto) {
		fail("INVALID_REQUEST", "协议类型标识无效", 422)
	}
	if in.Config == nil || len(in.Config) == 0 {
		fail("INVALID_REQUEST", "模板配置 JSON 不能为空", 422)
	}
	if len(canonical(in.Config)) > 32*1024 {
		fail("INVALID_REQUEST", "单个协议模板不得超过 32 KiB", 422)
	}
	desc := strings.TrimSpace(in.Description)
	if len(desc) > 200 {
		desc = desc[:200]
	}

	path := "/protocol-templates"
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, in); out != nil {
			return
		}
		custom := c.loadCustomProtocolTemplatesTx(d)
		tplID := strings.TrimSpace(in.ID)
		if strings.HasPrefix(tplID, "builtin-") {
			fail("INVALID_REQUEST", "不能覆盖内置模板，请另存为自定义模板", 422)
		}
		var saved ProtocolTemplate
		updated := false
		for i := range custom {
			if tplID != "" && custom[i].ID == tplID {
				custom[i].Name = name
				custom[i].Category = cat
				custom[i].Protocol = proto
				custom[i].Description = desc
				custom[i].Config = in.Config
				saved = custom[i]
				updated = true
				break
			}
		}
		if !updated {
			if len(custom) >= 50 {
				fail("INVALID_REQUEST", "自定义协议模板最多保存 50 个", 422)
			}
			saved = ProtocolTemplate{
				ID:          identifier("tpl"),
				Name:        name,
				Category:    cat,
				Protocol:    proto,
				Description: desc,
				Config:      in.Config,
				BuiltIn:     false,
				CreatedAt:   now(),
			}
			custom = append(custom, saved)
		}
		putMeta(d, protocolTemplatesMetaKey, "enc:"+c.Vault.Encrypt(custom))
		audit(d, actor, "save_protocol_template", saved.ID, fmt.Sprintf("保存协议模板 %s（%s/%s）", saved.Name, saved.Category, saved.Protocol))
		out = M{"item": saved}
		c.remember(d, actor, key, path, in, out, 200, false)
	})
	return out
}

func (c *Control) DeleteProtocolTemplate(actor, id string) M {
	id = strings.TrimSpace(id)
	if id == "" || strings.HasPrefix(id, "builtin-") {
		fail("INVALID_REQUEST", "内置模板不可删除", 422)
	}
	var deleted bool
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		custom := c.loadCustomProtocolTemplatesTx(d)
		next := make([]ProtocolTemplate, 0, len(custom))
		for _, item := range custom {
			if item.ID == id {
				deleted = true
				continue
			}
			next = append(next, item)
		}
		if !deleted {
			fail("NOT_FOUND", "指定的自定义模板不存在", 404)
		}
		putMeta(d, protocolTemplatesMetaKey, "enc:"+c.Vault.Encrypt(next))
		audit(d, actor, "delete_protocol_template", id, "删除自定义协议模板")
	})
	return M{"id": id, "deleted": true}
}
