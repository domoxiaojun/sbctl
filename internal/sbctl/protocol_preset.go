package sbctl

import (
	"encoding/base64"
	"path"
	"strings"
)

// ProtocolPreset is deliberately narrower than a raw sing-box inbound. The
// same create job, revision guards and per-entry authorization apply to both.
type ProtocolPreset struct {
	Kind            string `json:"kind"`
	Method          string `json:"method,omitempty"`
	HandshakeServer string `json:"handshake_server,omitempty"`
	HandshakePort   int    `json:"handshake_port,omitempty"`
	ShortID         string `json:"short_id,omitempty"`
	Certificate     string `json:"certificate_path,omitempty"`
	Key             string `json:"key_path,omitempty"`
	WSPath          string `json:"ws_path,omitempty"`
	Up              int    `json:"up_mbps,omitempty"`
	Down            int    `json:"down_mbps,omitempty"`
}

func (p ProtocolChange) validatePreset() {
	v := p.Preset
	if v == nil {
		if p.PresetSecret != "" {
			fail("INVALID_REQUEST", "缺少入口预设", 422)
		}
		return
	}
	invalid := func() { fail("INVALID_REQUEST", "入口预设参数、证书路径或初始凭据无效", 422) }
	if p.Action != "create" || p.SourceTag != "" || p.TargetHost != "" || p.TargetPort != 0 {
		invalid()
	}
	if v.Kind == "vless_reality" || v.Kind == "vmess" || v.Kind == "tuic" {
		if p.UUID == "" {
			invalid()
		}
	}
	if v.Kind != "vless_reality" && v.Kind != "vmess" && p.Password == "" {
		invalid()
	}
	switch v.Kind {
	case "vless_reality":
		key, err := base64.RawURLEncoding.DecodeString(p.PresetSecret)
		if err != nil || len(key) != 32 || !match(`^[0-9a-f]{16}$`, v.ShortID) || !match(`^[a-zA-Z0-9.-]{1,253}$`, v.HandshakeServer) || v.HandshakePort < 1 || v.HandshakePort > 65535 {
			invalid()
		}
	case "shadowsocks_2022":
		size := map[string]int{"2022-blake3-aes-128-gcm": 16, "2022-blake3-aes-256-gcm": 32}[v.Method]
		for _, raw := range []string{p.PresetSecret, p.Password} {
			key, err := base64.StdEncoding.DecodeString(raw)
			if size == 0 || err != nil || len(key) != size {
				invalid()
			}
		}
	case "anytls", "tuic", "vmess", "trojan", "hysteria2":
		if p.PresetSecret != "" || v.Up < 0 || v.Down < 0 || v.Up > 1000000 || v.Down > 1000000 {
			invalid()
		}
		if v.Kind == "vmess" && (!strings.HasPrefix(v.WSPath, "/") || len(v.WSPath) > 1024 || strings.ContainsAny(v.WSPath, "\x00\r\n")) {
			invalid()
		}
		if v.Kind == "vmess" && v.Certificate == "" && v.Key == "" {
			return
		}
		if v.Certificate == v.Key {
			invalid()
		}
		for _, s := range []string{v.Certificate, v.Key} {
			if !path.IsAbs(s) || path.Clean(s) != s || s == "/" || len(s) > 1024 || strings.ContainsAny(s, "\x00\r\n") {
				invalid()
			}
		}
	default:
		invalid()
	}
}
