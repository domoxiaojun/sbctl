// Package singbox isolates sing-box configuration parsing, URI/Clash/JSON
// outbound conversion, secret redaction, and cryptographic protocol keygen
// inside a dedicated Anti-Corruption Layer.
package singbox

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"sbctl/internal/kernel"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
)

type M = kernel.M
type Fault = kernel.Fault

func fail(code, message string, status ...int)            { kernel.Fail(code, message, status...) }
func check(err error)                                     { kernel.Check(err) }
func Attempt(fn func()) error                             { return kernel.Attempt(fn) }
func now() string                                         { return kernel.Now() }
func hash(b []byte) string                                { return kernel.Hash(b) }
func canonical(v any) []byte                              { return kernel.Canonical(v) }
func prettyJSON(v any) []byte                             { return kernel.PrettyJSON(v) }
func digest(v any) string                                 { return kernel.Digest(v) }
func decode(data []byte, target any)                      { kernel.Decode(data, target) }
func decodeLimited(data []byte, target any, limit int)    { kernel.DecodeLimited(data, target, limit) }
func decodeTrusted(data []byte, target any)               { kernel.DecodeTrusted(data, target) }
func object(data []byte) M                                { return kernel.Object(data) }
func objectTrusted(data []byte) M                         { return kernel.ObjectTrusted(data) }
func read(path string) []byte                             { return kernel.Read(path) }
func readLimited(path string, limit int) []byte           { return kernel.ReadLimited(path, limit) }
func atomicWrite(path string, data []byte, m os.FileMode) { kernel.AtomicWrite(path, data, m) }
func atomicWriteNoDirSync(p string, d []byte, m os.FileMode) { kernel.AtomicWriteNoDirSync(p, d, m) }
func syncDir(dir string)                                  { kernel.SyncDir(dir) }
func fileLock(path string, timeout time.Duration) func()  { return kernel.FileLock(path, timeout) }
func exists(path string) bool                             { return kernel.Exists(path) }
func inode(info os.FileInfo) uint64                       { return kernel.FileInode("", info) }
func str(v any) string                                    { return kernel.Str(v) }
func integer(v any) int64                                 { return kernel.Integer(v) }
func boolean(v any) bool                                  { return kernel.Boolean(v) }
func mapping(v any) M                                     { return kernel.Mapping(v) }
func array(v any) []any                                   { return kernel.Array(v) }
func stringsOf(v any) []string                            { return kernel.StringsOf(v) }
func contains(a []string, s string) bool                  { return kernel.Contains(a, s) }

var _ = time.Second
var _ = os.ModePerm

var allowedOutboundTypes = []string{
	"direct", "block", "socks", "http", "wireguard", "ssh",
	"vless", "vmess", "trojan", "hysteria2", "hysteria", "shadowsocks",
	"shadowtls", "naive", "tuic", "anytls", "urltest", "selector",
}

var AllowedOutboundTypes = allowedOutboundTypes

var forbiddenOutboundKeys = map[string]bool{
	"executable_path":  true,
	"extra_args":       true,
	"data_directory":   true,
	"private_key_path": true,
	"certificate_path": true,
	"key_path":         true,
	"config_path":      true,
	"bind_interface":   true,
}

var allowedShadowsocksPlugins = map[string]bool{
	"obfs-local":   true,
	"v2ray-plugin": true,
}

// ValidateSafeOutboundMap rejects outbound fields that can execute binaries,
// read arbitrary host/container files, or bind host interfaces.
func ValidateSafeOutboundMap(ob M) error {
	typ := strings.ToLower(strings.TrimSpace(str(ob["type"])))
	if typ == "tor" {
		return fmt.Errorf("出于安全限制，不允许配置 tor 出站")
	}
	if typ == "shadowsocks" {
		if plugin := strings.TrimSpace(str(ob["plugin"])); plugin != "" && !allowedShadowsocksPlugins[plugin] {
			return fmt.Errorf("不支持的 Shadowsocks 插件: %s", plugin)
		}
	}
	var walk func(v any) error
	walk = func(v any) error {
		switch x := v.(type) {
		case map[string]any:
			for k, child := range x {
				lk := strings.ToLower(strings.TrimSpace(k))
				if forbiddenOutboundKeys[lk] {
					if child != nil && strings.TrimSpace(str(child)) != "" {
						return fmt.Errorf("出于安全限制，出站配置不允许包含字段: %s", k)
					}
				}
				if err := walk(child); err != nil {
					return err
				}
			}
		case []any:
			for _, item := range x {
				if err := walk(item); err != nil {
					return err
				}
			}
		case []M:
			for _, item := range x {
				if err := walk(map[string]any(item)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk(map[string]any(ob))
}

func ValidStatName(s string) bool {
	if s == "" || len(s) > 256 || strings.Contains(s, ">>>") {
		return false
	}
	for _, r := range s {
		if unicode.IsControl(r) {
			return false
		}
	}
	return true
}

func validStatName(s string) bool { return ValidStatName(s) }

func parseCommaList(raw string) []string {
	var out []string
	for _, item := range strings.Split(raw, ",") {
		if v := strings.TrimSpace(item); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func SanitizeOutboundTag(name, fallbackProto, server string, port int) string {
	return sanitizeOutboundTag(name, fallbackProto, server, port)
}

func FirstNonEmptyStr(vals ...string) string {
	return firstNonEmptyStr(vals...)
}

var sensitiveConfigKeys = map[string]bool{
	"password":        true,
	"passwd":          true,
	"uuid":            true,
	"private_key":     true,
	"secret":          true,
	"secret_key":      true,
	"token":           true,
	"auth":            true,
	"auth_str":        true,
	"auth_key":        true,
	"hmac_key":        true,
	"api_key":         true,
	"api_token":       true,
	"access_key":      true,
	"pre_shared_key":  true,
	"preshared_key":   true,
	"shared_key":      true,
	"certificate_key": true,
	"tls_key":         true,
	"encryption_key":  true,
	"signing_key":     true,
	"key":             true,
	"short_id":        true,
	"short_ids":       true,
	"obfs_password":       true,
	"server_password":     true,
	"authorization":       true,
	"proxy_authorization": true,
	"cookie":              true,
	"set_cookie":          true,
	"credential":          true,
	"credentials":         true,
}

var safeConfigKeyAllowlist = map[string]bool{
	"public_key":        true,
	"server_public_key": true,
	"peer_public_key":   true,
	"key_path":          true,
	"key_file":          true,
	"key_id":            true,
	"key_type":          true,
	"key_usage":         true,
	"key_exchange":      true,
	"auth_type":         true,
	"auth_method":       true,
	"short_id_length":   true,
}

func isSensitiveConfigKey(key string) bool {
	lower := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "-", "_")
	if lower == "" || safeConfigKeyAllowlist[lower] {
		return false
	}
	if sensitiveConfigKeys[lower] {
		return true
	}
	for _, suffix := range []string{"_password", "_passwd", "_secret", "_token", "_private_key", "_auth_key", "_api_key", "_hmac_key", "_preshared_key", "_pre_shared_key", "_shared_key", "_encryption_key", "_signing_key", "_access_key", "_secret_key", "_tls_key", "_certificate_key", "_key", "_authorization", "_credential", "_credentials", "_cookie"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	for _, sub := range []string{"secret", "password", "passwd", "private_key", "api_token", "access_key_secret", "authorization"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func sanitizeURLString(s string) string {
	if !strings.Contains(s, "://") {
		return s
	}
	u, err := url.Parse(s)
	if err != nil {
		return s
	}
	changed := false
	if u.User != nil {
		u.User = url.User("REDACTED")
		changed = true
	}
	if u.RawQuery != "" {
		q := u.Query()
		for k := range q {
			if isSensitiveConfigKey(k) {
				q.Set(k, "REDACTED")
				changed = true
			}
		}
		if changed {
			u.RawQuery = q.Encode()
		}
	}
	if !changed {
		return s
	}
	return strings.ReplaceAll(u.String(), "REDACTED", "••••••")
}

func sanitizeConfigValue(key string, v any) any {
	lowerKey := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(key)), "-", "_")
	// Hysteria v1 uses string "obfs" directly as the obfuscation password (unlike Hysteria2 object obfs).
	if lowerKey == "obfs" {
		if s, ok := v.(string); ok {
			if s == "" {
				return ""
			}
			return "••••••"
		}
	}
	if isSensitiveConfigKey(key) {
		switch s := v.(type) {
		case string:
			if s == "" {
				return ""
			}
			return "••••••"
		case json.Number, int, int64, uint64, float64:
			if strings.TrimSpace(str(s)) == "" {
				return ""
			}
			return "••••••"
		case []string:
			if len(s) == 0 {
				return []string{}
			}
			out := make([]string, len(s))
			for i := range s {
				out[i] = "••••••"
			}
			return out
		case []any:
			if len(s) == 0 {
				return []any{}
			}
			out := make([]any, len(s))
			for i := range s {
				out[i] = "••••••"
			}
			return out
		}
	}
	switch typed := v.(type) {
	case string:
		return sanitizeURLString(typed)
	case map[string]any:
		out := make(M, len(typed))
		for k, child := range typed {
			out[k] = sanitizeConfigValue(k, child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = sanitizeConfigValue("", item)
		}
		return out
	case []M:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = sanitizeConfigValue("", map[string]any(item))
		}
		return out
	default:
		return v
	}
}

func sanitizeNodeConfig(cfg M) M {
	if cfg == nil {
		return M{}
	}
	sanitized, _ := sanitizeConfigValue("", cfg).(M)
	if sanitized == nil {
		return M{}
	}
	return sanitized
}


func SanitizeConfig(cfg M) M {
	return sanitizeNodeConfig(cfg)
}

func randomKeyBytes(n int) []byte {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		fail("INTERNAL_ERROR", "随机数生成失败", 500)
	}
	return b
}

func GenerateKeypair(rawKind string) M {
	kind := strings.ToLower(strings.TrimSpace(rawKind))
	if kind == "" {
		kind = "reality"
	}
	switch kind {
	case "reality":
		priv, err := ecdh.X25519().GenerateKey(rand.Reader)
		check(err)
		return M{
			"kind":        "reality",
			"private_key": base64.RawURLEncoding.EncodeToString(priv.Bytes()),
			"public_key":  base64.RawURLEncoding.EncodeToString(priv.PublicKey().Bytes()),
			"short_id":    hex.EncodeToString(randomKeyBytes(8)),
			"uuid":        uuid.NewString(),
		}
	case "wireguard":
		priv, err := ecdh.X25519().GenerateKey(rand.Reader)
		check(err)
		return M{
			"kind":        "wireguard",
			"private_key": base64.StdEncoding.EncodeToString(priv.Bytes()),
			"public_key":  base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()),
		}
	case "ss2022_128":
		return M{"kind": "ss2022_128", "password": base64.StdEncoding.EncodeToString(randomKeyBytes(16))}
	case "ss2022_256":
		return M{"kind": "ss2022_256", "password": base64.StdEncoding.EncodeToString(randomKeyBytes(32))}
	case "uuid":
		return M{"kind": "uuid", "uuid": uuid.NewString()}
	case "password":
		return M{"kind": "password", "password": base64.RawURLEncoding.EncodeToString(randomKeyBytes(18))}
	default:
		fail("INVALID_REQUEST", "密钥类型仅支持 reality、wireguard、ss2022_128、ss2022_256、uuid 或 password", 422)
		return nil
	}
}
