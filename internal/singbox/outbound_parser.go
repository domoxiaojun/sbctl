package singbox

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"unicode"

	"go.yaml.in/yaml/v3"
)

const (
	maxOutboundImportBytes   = 1 << 20 // 1 MiB
	maxOutboundImportItems   = 256
	maxOutboundImportSkipped = 100
)

type ParsedOutboundItem struct {
	Name     string   `json:"name"`
	Tag      string   `json:"tag"`
	Protocol string   `json:"protocol"`
	Server   string   `json:"server"`
	Port     int      `json:"port"`
	Outbound M        `json:"outbound"`
	Warnings []string `json:"warnings,omitempty"`
}

type OutboundParseResult struct {
	SourceType string               `json:"source_type"`
	Items      []ParsedOutboundItem `json:"items"`
	Skipped    []M                  `json:"skipped"`
}

func sanitizeOutboundTag(name, fallbackProto, server string, port int) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.TrimSpace(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-':
			b.WriteRune(r)
			prevDash = false
		case unicode.IsSpace(r) || r == '.' || r == ':' || r == '/' || r == '|':
			if b.Len() > 0 && !prevDash {
				b.WriteByte('-')
				prevDash = true
			}
		}
		if b.Len() >= 64 {
			break
		}
	}
	tag := strings.Trim(b.String(), "-_")
	if tag == "" || tag == "direct" || tag == "block" || tag == "dns-out" {
		base := fallbackProto
		if base == "" {
			base = "ext"
		}
		hostSlug := strings.NewReplacer(".", "-", ":", "-").Replace(strings.Trim(server, "[]"))
		if len(hostSlug) > 24 {
			hostSlug = hostSlug[:24]
		}
		if hostSlug != "" && port > 0 {
			tag = fmt.Sprintf("%s-%s-%d", base, hostSlug, port)
		} else {
			tag = base + "-out"
		}
	}
	if len(tag) > 72 {
		tag = tag[:72]
	}
	tag = strings.TrimRight(tag, "-_")
	if !validStatName(tag) {
		tag = "ext-" + hash([]byte(name+server+strconv.Itoa(port)))[:10]
	}
	return tag
}

func deduplicateParsedTags(items []ParsedOutboundItem) {
	used := map[string]bool{"direct": true, "block": true, "dns-out": true}
	for i := range items {
		base := items[i].Tag
		if base == "" {
			base = sanitizeOutboundTag(items[i].Name, items[i].Protocol, items[i].Server, items[i].Port)
		}
		cand := base
		for n := 2; used[cand]; n++ {
			suffix := "-" + strconv.Itoa(n)
			prefix := base
			if len(prefix)+len(suffix) > 78 {
				prefix = prefix[:78-len(suffix)]
			}
			cand = prefix + suffix
		}
		used[cand] = true
		items[i].Tag = cand
		if items[i].Outbound != nil {
			items[i].Outbound["tag"] = cand
		}
	}
}

func ParseMultiFormatOutbounds(rawText string) OutboundParseResult {
	raw := bytes.TrimSpace(bytes.TrimPrefix([]byte(rawText), []byte{0xef, 0xbb, 0xbf}))
	if len(raw) == 0 {
		fail("INVALID_REQUEST", "请输入节点链接、Base64 订阅、Clash YAML 或 sing-box JSON", 422)
	}
	if len(raw) > maxOutboundImportBytes {
		fail("INPUT_TOO_LARGE", "导入文本超过 1 MiB 限制", 413)
	}
	res := parseOutboundBytesDepth(raw, 0)
	if len(res.Items) > maxOutboundImportItems {
		res.Items = res.Items[:maxOutboundImportItems]
	}
	deduplicateParsedTags(res.Items)
	if res.Items == nil {
		res.Items = []ParsedOutboundItem{}
	}
	if res.Skipped == nil {
		res.Skipped = []M{}
	}
	return res
}

func parseOutboundBytesDepth(raw []byte, depth int) OutboundParseResult {
	trimmed := bytes.TrimSpace(bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf}))
	if len(trimmed) == 0 || depth > 2 {
		return OutboundParseResult{SourceType: "uri", Items: []ParsedOutboundItem{}, Skipped: []M{}}
	}

	// 1) JSON: sing-box full config, outbounds array, single outbound, or Clash JSON.
	if trimmed[0] == '{' || trimmed[0] == '[' {
		var root any
		dec := json.NewDecoder(bytes.NewReader(trimmed))
		dec.UseNumber()
		if err := dec.Decode(&root); err == nil {
			switch x := root.(type) {
			case map[string]any:
				if _, hasProxies := x["proxies"]; hasProxies {
					return parseClashProxiesMap(x)
				}
				if obs, ok := x["outbounds"].([]any); ok {
					return parseSingBoxOutboundSlice(obs)
				}
				if str(x["type"]) != "" && (str(x["server"]) != "" || str(x["type"]) == "wireguard") {
					return parseSingBoxOutboundSlice([]any{x})
				}
			case []any:
				return parseSingBoxOutboundSlice(x)
			}
		}
	}

	// 2) Clash / Mihomo YAML (proxies: [...] or single proxy YAML mapping).
	if trimmed[0] != '{' && trimmed[0] != '[' && !looksLikeURIList(trimmed) {
		var yamlRoot map[string]any
		if err := yaml.Unmarshal(trimmed, &yamlRoot); err == nil && yamlRoot != nil {
			if _, ok := yamlRoot["proxies"]; ok {
				return parseClashProxiesMap(yamlRoot)
			}
			if str(yamlRoot["type"]) != "" && str(yamlRoot["server"]) != "" {
				return parseClashProxiesMap(map[string]any{"proxies": []any{yamlRoot}})
			}
		}
	}

	// 3) Base64-encoded subscription (standard or URL-safe, padded or unpadded).
	if !looksLikeURIList(trimmed) {
		if decoded, ok := tryDecodeSubscriptionBase64(trimmed); ok {
			sub := parseOutboundBytesDepth(decoded, depth+1)
			if len(sub.Items) > 0 || len(sub.Skipped) > 0 {
				if sub.SourceType == "uri" {
					sub.SourceType = "base64"
				}
				return sub
			}
		}
	}

	// 4) Plain share-link URI list.
	return parseShareURILines(trimmed)
}

func looksLikeURIList(raw []byte) bool {
	prefixes := []string{
		"vless://", "vmess://", "trojan://", "ss://",
		"hysteria2://", "hy2://", "hysteria://", "hy1://",
		"tuic://", "anytls://", "socks5://", "socks://",
		"http://", "https://",
	}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 4096), maxOutboundImportBytes)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "- "))
		lower := strings.ToLower(line)
		for _, p := range prefixes {
			if strings.HasPrefix(lower, p) {
				return true
			}
		}
		return false
	}
	return false
}

func tryDecodeSubscriptionBase64(raw []byte) ([]byte, bool) {
	compact := strings.Map(func(r rune) rune {
		if r == '\r' || r == '\n' || r == ' ' || r == '\t' {
			return -1
		}
		return r
	}, string(raw))
	if len(compact) < 16 {
		return nil, false
	}
	for _, r := range compact {
		if !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '+' || r == '/' || r == '-' || r == '_' || r == '=') {
			return nil, false
		}
	}
	encodings := []*base64.Encoding{
		base64.StdEncoding,
		base64.RawStdEncoding,
		base64.URLEncoding,
		base64.RawURLEncoding,
	}
	for _, enc := range encodings {
		decoded, err := enc.DecodeString(compact)
		if err == nil && len(bytes.TrimSpace(decoded)) > 0 {
			return decoded, true
		}
	}
	return nil, false
}

func normalizeJSONNumbers(v any) any {
	switch x := v.(type) {
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return i
		}
		if f, err := x.Float64(); err == nil {
			return f
		}
		return x.String()
	case map[string]any:
		out := make(M, len(x))
		for k, val := range x {
			out[k] = normalizeJSONNumbers(val)
		}
		return out
	case []any:
		out := make([]any, len(x))
		for i, val := range x {
			out[i] = normalizeJSONNumbers(val)
		}
		return out
	default:
		return v
	}
}

func safeInt(v any) (int, bool) {
	if v == nil {
		return 0, false
	}
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if float64(int(n)) == n {
			return int(n), true
		}
		return 0, false
	case json.Number:
		if i, err := n.Int64(); err == nil {
			return int(i), true
		}
		return 0, false
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		if i, err := strconv.Atoi(s); err == nil {
			return i, true
		}
		return 0, false
	default:
		return 0, false
	}
}

func safeSlice(v any) []any {
	if v == nil {
		return nil
	}
	switch a := v.(type) {
	case []any:
		return a
	case []M:
		out := make([]any, len(a))
		for i, m := range a {
			out[i] = map[string]any(m)
		}
		return out
	default:
		return nil
	}
}

func parseSingBoxOutboundSlice(obs []any) OutboundParseResult {
	res := OutboundParseResult{SourceType: "sing-box", Items: []ParsedOutboundItem{}, Skipped: []M{}}
	for idx, raw := range obs {
		m := mapping(normalizeJSONNumbers(raw))
		if len(m) == 0 {
			continue
		}
		typ := strings.ToLower(strings.TrimSpace(str(m["type"])))
		tag := strings.TrimSpace(str(m["tag"]))
		if typ == "" || typ == "direct" || typ == "block" || typ == "dns" || typ == "selector" || typ == "urltest" {
			continue
		}
		if !contains(allowedOutboundTypes, typ) {
			appendSkipped(&res.Skipped, fmt.Sprintf("#%d %s", idx+1, tag), "不支持的出站类型: "+typ)
			continue
		}
		if err := ValidateSafeOutboundMap(m); err != nil {
			appendSkipped(&res.Skipped, fmt.Sprintf("#%d %s", idx+1, tag), err.Error())
			continue
		}
		server := strings.TrimSpace(str(m["server"]))
		port, _ := safeInt(m["server_port"])
		if typ == "wireguard" && server == "" {
			if peers := safeSlice(m["peers"]); len(peers) > 0 {
				p0 := mapping(peers[0])
				server = strings.TrimSpace(str(p0["server"]))
				if server == "" {
					server = strings.TrimSpace(str(p0["address"]))
				}
				port, _ = safeInt(p0["server_port"])
				if port == 0 {
					port, _ = safeInt(p0["port"])
				}
			}
		}
		if server == "" || port < 1 || port > 65535 {
			appendSkipped(&res.Skipped, fmt.Sprintf("#%d %s", idx+1, tag), "缺少有效的 server 或 server_port")
			continue
		}
		name := tag
		if name == "" {
			name = fmt.Sprintf("%s-%s-%d", typ, server, port)
		}
		cleanTag := sanitizeOutboundTag(name, typ, server, port)
		m["type"] = typ
		m["tag"] = cleanTag
		res.Items = append(res.Items, ParsedOutboundItem{
			Name:     name,
			Tag:      cleanTag,
			Protocol: typ,
			Server:   server,
			Port:     port,
			Outbound: m,
		})
	}
	return res
}

func redactSkippedInput(input string) string {
	s := strings.TrimSpace(input)
	if strings.HasPrefix(strings.ToLower(s), "vmess://") {
		return "vmess://[redacted]"
	}
	if idx := strings.Index(s, "://"); idx > 0 {
		rest := s[idx+3:]
		if at := strings.IndexByte(rest, '@'); at >= 0 {
			s = s[:idx+3] + "[redacted]" + rest[at:]
		}
		if qIdx := strings.IndexByte(s, '?'); qIdx >= 0 {
			s = s[:qIdx] + "?[redacted]"
		}
	}
	runes := []rune(s)
	if len(runes) > 120 {
		s = string(runes[:120]) + "…"
	}
	return s
}

func appendSkipped(skipped *[]M, input, reason string) {
	if len(*skipped) >= maxOutboundImportSkipped {
		return
	}
	*skipped = append(*skipped, M{"input": redactSkippedInput(input), "error": reason})
}

func yamlMapToM(v any) M {
	switch x := v.(type) {
	case map[string]any:
		out := make(M, len(x))
		for k, val := range x {
			out[k] = yamlValNormalize(val)
		}
		return out
	case map[any]any:
		out := make(M, len(x))
		for k, val := range x {
			out[fmt.Sprint(k)] = yamlValNormalize(val)
		}
		return out
	default:
		return nil
	}
}

func yamlValNormalize(v any) any {
	switch x := v.(type) {
	case map[string]any, map[any]any:
		return yamlMapToM(x)
	case []any:
		out := make([]any, len(x))
		for i, item := range x {
			out[i] = yamlValNormalize(item)
		}
		return out
	default:
		return normalizeJSONNumbers(v)
	}
}

func parseClashProxiesMap(root map[string]any) OutboundParseResult {
	res := OutboundParseResult{SourceType: "clash", Items: []ParsedOutboundItem{}, Skipped: []M{}}
	rawProxies := safeSlice(root["proxies"])
	for idx, item := range rawProxies {
		p := yamlMapToM(item)
		if len(p) == 0 {
			continue
		}
		name := strings.TrimSpace(str(p["name"]))
		parsed, err := convertClashProxyToSingBox(p)
		if err != nil {
			label := name
			if label == "" {
				label = fmt.Sprintf("#%d", idx+1)
			}
			appendSkipped(&res.Skipped, label, err.Error())
			continue
		}
		res.Items = append(res.Items, parsed)
	}
	return res
}

func clashBool(p M, keys ...string) bool {
	for _, k := range keys {
		if v, ok := p[k]; ok && v != nil {
			return boolean(v)
		}
	}
	return false
}

func clashStr(p M, keys ...string) string {
	for _, k := range keys {
		if s := strings.TrimSpace(str(p[k])); s != "" {
			return s
		}
	}
	return ""
}

func clashInt(p M, keys ...string) int {
	for _, k := range keys {
		if v, ok := p[k]; ok && v != nil {
			if n, okInt := safeInt(v); okInt && n > 0 {
				return n
			}
			if s := strings.TrimSpace(str(v)); s != "" {
				s = strings.TrimSpace(strings.TrimSuffix(strings.ToLower(s), "mbps"))
				if n, err := strconv.Atoi(s); err == nil && n > 0 {
					return n
				}
			}
		}
	}
	return 0
}

func clashStringSlice(v any) []string {
	if s, ok := v.(string); ok {
		return parseCommaList(s)
	}
	var out []string
	for _, it := range safeSlice(v) {
		if s := strings.TrimSpace(str(it)); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func buildClashTLS(p M, forceEnabled bool) M {
	enabled := forceEnabled || clashBool(p, "tls")
	realityOpts := yamlMapToM(p["reality-opts"])
	if len(realityOpts) > 0 {
		enabled = true
	}
	if !enabled {
		return nil
	}
	tls := M{"enabled": true}
	if sni := clashStr(p, "servername", "sni", "peer"); sni != "" {
		tls["server_name"] = sni
	}
	if clashBool(p, "skip-cert-verify") {
		tls["insecure"] = true
	}
	if alpn := clashStringSlice(p["alpn"]); len(alpn) > 0 {
		tls["alpn"] = alpn
	}
	if fp := clashStr(p, "client-fingerprint"); fp != "" {
		tls["utls"] = M{"enabled": true, "fingerprint": fp}
	}
	if len(realityOpts) > 0 {
		pub := clashStr(realityOpts, "public-key")
		sid := clashStr(realityOpts, "short-id")
		if pub != "" {
			r := M{"enabled": true, "public_key": pub}
			if sid != "" {
				r["short_id"] = sid
			}
			tls["reality"] = r
			if tls["utls"] == nil {
				tls["utls"] = M{"enabled": true, "fingerprint": "chrome"}
			}
		}
	}
	return tls
}

func buildClashTransport(p M) M {
	netType := strings.ToLower(clashStr(p, "network"))
	switch netType {
	case "ws":
		opts := yamlMapToM(p["ws-opts"])
		if clashBool(opts, "v2ray-http-upgrade") {
			tr := M{"type": "httpupgrade"}
			if path := clashStr(opts, "path"); path != "" {
				tr["path"] = path
			}
			if hdr := yamlMapToM(opts["headers"]); len(hdr) > 0 {
				if h := clashStr(hdr, "Host", "host"); h != "" {
					tr["host"] = h
				}
			}
			return tr
		}
		tr := M{"type": "ws"}
		if path := clashStr(opts, "path"); path != "" {
			tr["path"] = path
		}
		if hdr := yamlMapToM(opts["headers"]); len(hdr) > 0 {
			tr["headers"] = hdr
		}
		return tr
	case "grpc":
		tr := M{"type": "grpc"}
		opts := yamlMapToM(p["grpc-opts"])
		if svc := clashStr(opts, "grpc-service-name", "service-name"); svc != "" {
			tr["service_name"] = svc
		}
		return tr
	case "h2", "http":
		tr := M{"type": "http"}
		opts := yamlMapToM(p["h2-opts"])
		if len(opts) == 0 {
			opts = yamlMapToM(p["http-opts"])
		}
		if path := clashStr(opts, "path"); path != "" {
			tr["path"] = path
		} else if paths := clashStringSlice(opts["path"]); len(paths) > 0 {
			tr["path"] = paths[0]
		}
		if hosts := clashStringSlice(opts["host"]); len(hosts) > 0 {
			tr["host"] = hosts
		} else if hdr := yamlMapToM(opts["headers"]); len(hdr) > 0 {
			if hosts := clashStringSlice(hdr["Host"]); len(hosts) > 0 {
				tr["host"] = hosts
			} else if hosts := clashStringSlice(hdr["host"]); len(hosts) > 0 {
				tr["host"] = hosts
			}
		}
		return tr
	case "httpupgrade":
		tr := M{"type": "httpupgrade"}
		opts := yamlMapToM(p["ws-opts"])
		if path := clashStr(opts, "path"); path != "" {
			tr["path"] = path
		}
		if hdr := yamlMapToM(opts["headers"]); len(hdr) > 0 {
			if h := clashStr(hdr, "Host", "host"); h != "" {
				tr["host"] = h
			}
		}
		return tr
	}
	return nil
}

func convertClashProxyToSingBox(p M) (ParsedOutboundItem, error) {
	rawType := strings.ToLower(clashStr(p, "type"))
	server := strings.Trim(clashStr(p, "server"), "[]")
	port := clashInt(p, "port")
	name := clashStr(p, "name")
	if server == "" || port < 1 || port > 65535 {
		return ParsedOutboundItem{}, fmt.Errorf("缺少有效 server 或 port")
	}

	var proto string
	var ob M
	switch rawType {
	case "vless":
		proto = "vless"
		uuid := clashStr(p, "uuid")
		if uuid == "" {
			return ParsedOutboundItem{}, fmt.Errorf("VLESS 缺少 uuid")
		}
		ob = M{"type": "vless", "server": server, "server_port": port, "uuid": uuid}
		if flow := clashStr(p, "flow"); flow != "" {
			ob["flow"] = flow
		}
		if tls := buildClashTLS(p, false); tls != nil {
			ob["tls"] = tls
		}
		if tr := buildClashTransport(p); tr != nil {
			ob["transport"] = tr
		}
	case "vmess":
		proto = "vmess"
		uuid := clashStr(p, "uuid")
		if uuid == "" {
			return ParsedOutboundItem{}, fmt.Errorf("VMess 缺少 uuid")
		}
		sec := clashStr(p, "cipher")
		if sec == "" {
			sec = "auto"
		}
		aid, _ := safeInt(p["alterId"])
		ob = M{"type": "vmess", "server": server, "server_port": port, "uuid": uuid, "security": sec, "alter_id": aid}
		if tls := buildClashTLS(p, false); tls != nil {
			ob["tls"] = tls
		}
		if tr := buildClashTransport(p); tr != nil {
			ob["transport"] = tr
		}
	case "trojan":
		proto = "trojan"
		pass := clashStr(p, "password")
		if pass == "" {
			return ParsedOutboundItem{}, fmt.Errorf("Trojan 缺少 password")
		}
		ob = M{"type": "trojan", "server": server, "server_port": port, "password": pass}
		if tls := buildClashTLS(p, true); tls != nil {
			ob["tls"] = tls
		}
		if tr := buildClashTransport(p); tr != nil {
			ob["transport"] = tr
		}
	case "ss", "shadowsocks":
		proto = "shadowsocks"
		method := clashStr(p, "cipher", "method")
		pass := clashStr(p, "password")
		if method == "" || pass == "" {
			return ParsedOutboundItem{}, fmt.Errorf("Shadowsocks 缺少 cipher 或 password")
		}
		ob = M{"type": "shadowsocks", "server": server, "server_port": port, "method": method, "password": pass}
	case "hysteria2", "hy2":
		proto = "hysteria2"
		pass := clashStr(p, "password")
		if pass == "" {
			return ParsedOutboundItem{}, fmt.Errorf("Hysteria2 缺少 password")
		}
		ob = M{"type": "hysteria2", "server": server, "server_port": port, "password": pass, "tls": buildClashTLS(p, true)}
		if up := clashInt(p, "up"); up > 0 {
			ob["up_mbps"] = up
		}
		if down := clashInt(p, "down"); down > 0 {
			ob["down_mbps"] = down
		}
		if obfs := clashStr(p, "obfs"); obfs != "" {
			obfsObj := M{"type": obfs}
			if op := clashStr(p, "obfs-password"); op != "" {
				obfsObj["password"] = op
			}
			ob["obfs"] = obfsObj
		}
	case "hysteria", "hy1":
		proto = "hysteria"
		auth := clashStr(p, "auth-str", "auth_str")
		ob = M{"type": "hysteria", "server": server, "server_port": port, "tls": buildClashTLS(p, true)}
		if auth != "" {
			ob["auth_str"] = auth
		}
		if up := clashInt(p, "up"); up > 0 {
			ob["up_mbps"] = up
		}
		if down := clashInt(p, "down"); down > 0 {
			ob["down_mbps"] = down
		}
	case "tuic":
		proto = "tuic"
		uuid := clashStr(p, "uuid")
		pass := clashStr(p, "password")
		if uuid == "" {
			return ParsedOutboundItem{}, fmt.Errorf("TUIC 缺少 uuid")
		}
		ob = M{"type": "tuic", "server": server, "server_port": port, "uuid": uuid, "password": pass, "tls": buildClashTLS(p, true)}
		if cc := clashStr(p, "congestion-controller"); cc != "" {
			ob["congestion_control"] = cc
		}
	case "anytls":
		proto = "anytls"
		pass := clashStr(p, "password")
		if pass == "" {
			return ParsedOutboundItem{}, fmt.Errorf("AnyTLS 缺少 password")
		}
		ob = M{"type": "anytls", "server": server, "server_port": port, "password": pass, "tls": buildClashTLS(p, true)}
	case "socks5", "socks":
		proto = "socks"
		ob = M{"type": "socks", "server": server, "server_port": port, "version": "5"}
		if u := clashStr(p, "username"); u != "" {
			ob["username"] = u
		}
		if pw := clashStr(p, "password"); pw != "" {
			ob["password"] = pw
		}
	case "http", "https":
		proto = "http"
		ob = M{"type": "http", "server": server, "server_port": port}
		if u := clashStr(p, "username"); u != "" {
			ob["username"] = u
		}
		if pw := clashStr(p, "password"); pw != "" {
			ob["password"] = pw
		}
		if tls := buildClashTLS(p, rawType == "https"); tls != nil {
			ob["tls"] = tls
		}
	default:
		return ParsedOutboundItem{}, fmt.Errorf("暂不支持 Clash 协议类型: %s", rawType)
	}

	if name == "" {
		name = fmt.Sprintf("%s-%s-%d", proto, server, port)
	}
	tag := sanitizeOutboundTag(name, proto, server, port)
	ob["tag"] = tag
	return ParsedOutboundItem{
		Name:     name,
		Tag:      tag,
		Protocol: proto,
		Server:   server,
		Port:     port,
		Outbound: ob,
	}, nil
}

func parseShareURILines(raw []byte) OutboundParseResult {
	res := OutboundParseResult{SourceType: "uri", Items: []ParsedOutboundItem{}, Skipped: []M{}}
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 4096), maxOutboundImportBytes)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), "\ufeff"))
		if line == "" || strings.HasPrefix(line, "#") || strings.HasPrefix(line, ";") {
			continue
		}
		line = strings.TrimSpace(strings.TrimPrefix(line, "- "))
		item, err := parseShareURI(line)
		if err != nil {
			appendSkipped(&res.Skipped, line, err.Error())
			continue
		}
		res.Items = append(res.Items, item)
	}
	return res
}

func parseShareURI(uri string) (ParsedOutboundItem, error) {
	lower := strings.ToLower(uri)
	switch {
	case strings.HasPrefix(lower, "vmess://"):
		return parseVMessURI(uri)
	case strings.HasPrefix(lower, "vless://"):
		return parseVLESSURI(uri)
	case strings.HasPrefix(lower, "trojan://"):
		return parseTrojanURI(uri)
	case strings.HasPrefix(lower, "ss://"):
		return parseShadowsocksURI(uri)
	case strings.HasPrefix(lower, "hysteria2://"), strings.HasPrefix(lower, "hy2://"):
		return parseHysteria2URI(uri)
	case strings.HasPrefix(lower, "hysteria://"), strings.HasPrefix(lower, "hy1://"):
		return parseHysteria1URI(uri)
	case strings.HasPrefix(lower, "tuic://"):
		return parseTUICURI(uri)
	case strings.HasPrefix(lower, "anytls://"):
		return parseAnyTLSURI(uri)
	case strings.HasPrefix(lower, "socks5://"), strings.HasPrefix(lower, "socks://"):
		return parseSocksURI(uri)
	case strings.HasPrefix(lower, "http://"), strings.HasPrefix(lower, "https://"):
		return parseHTTPURI(uri)
	default:
		return ParsedOutboundItem{}, fmt.Errorf("不支持的协议前缀")
	}
}

func uriHostPort(u *url.URL, defaultPort int) (string, int, error) {
	host := strings.TrimSpace(u.Hostname())
	if host == "" {
		return "", 0, fmt.Errorf("缺少主机地址")
	}
	port := defaultPort
	if p := u.Port(); p != "" {
		n, err := strconv.Atoi(p)
		if err != nil || n < 1 || n > 65535 {
			return "", 0, fmt.Errorf("无效端口: %s", p)
		}
		port = n
	}
	return host, port, nil
}

func uriName(u *url.URL, proto, host string, port int) string {
	// url.Parse already percent-decodes Fragment; avoid QueryUnescape which turns '+' into space.
	name := strings.TrimSpace(u.Fragment)
	if name == "" {
		name = fmt.Sprintf("%s-%s-%d", proto, host, port)
	}
	return name
}

func uriTLS(q url.Values, forceEnabled bool) M {
	sec := strings.ToLower(strings.TrimSpace(q.Get("security")))
	enabled := forceEnabled || sec == "tls" || sec == "reality"
	if !enabled {
		return nil
	}
	tls := M{"enabled": true}
	if sni := firstNonEmptyStr(q.Get("sni"), q.Get("peer"), q.Get("host")); sni != "" {
		tls["server_name"] = sni
	}
	if alpn := parseCommaList(q.Get("alpn")); len(alpn) > 0 {
		tls["alpn"] = alpn
	}
	if q.Get("insecure") == "1" || strings.EqualFold(q.Get("insecure"), "true") || q.Get("allowInsecure") == "1" {
		tls["insecure"] = true
	}
	if fp := strings.TrimSpace(q.Get("fp")); fp != "" {
		tls["utls"] = M{"enabled": true, "fingerprint": fp}
	}
	if sec == "reality" || strings.TrimSpace(q.Get("pbk")) != "" {
		pub := strings.TrimSpace(q.Get("pbk"))
		if pub != "" {
			r := M{"enabled": true, "public_key": pub}
			if sid := strings.TrimSpace(q.Get("sid")); sid != "" {
				r["short_id"] = sid
			}
			tls["reality"] = r
			if tls["utls"] == nil {
				tls["utls"] = M{"enabled": true, "fingerprint": "chrome"}
			}
		}
	}
	return tls
}

func uriTransport(q url.Values) M {
	t := strings.ToLower(strings.TrimSpace(q.Get("type")))
	switch t {
	case "ws":
		tr := M{"type": "ws"}
		if p := q.Get("path"); p != "" {
			tr["path"] = p
		}
		if h := strings.TrimSpace(q.Get("host")); h != "" {
			tr["headers"] = M{"Host": h}
		}
		return tr
	case "grpc":
		tr := M{"type": "grpc"}
		if svc := strings.TrimSpace(q.Get("serviceName")); svc != "" {
			tr["service_name"] = svc
		}
		return tr
	case "http", "h2":
		tr := M{"type": "http"}
		if p := q.Get("path"); p != "" {
			tr["path"] = p
		}
		if h := strings.TrimSpace(q.Get("host")); h != "" {
			tr["host"] = []string{h}
		}
		return tr
	case "httpupgrade":
		tr := M{"type": "httpupgrade"}
		if p := q.Get("path"); p != "" {
			tr["path"] = p
		}
		if h := strings.TrimSpace(q.Get("host")); h != "" {
			tr["host"] = h
		}
		return tr
	}
	return nil
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if s := strings.TrimSpace(v); s != "" {
			return s
		}
	}
	return ""
}

func parseVLESSURI(uri string) (ParsedOutboundItem, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("VLESS 链接格式错误")
	}
	host, port, err := uriHostPort(u, 443)
	if err != nil {
		return ParsedOutboundItem{}, err
	}
	uuid := ""
	if u.User != nil {
		uuid = u.User.Username()
	}
	if uuid == "" {
		return ParsedOutboundItem{}, fmt.Errorf("VLESS 缺少 UUID")
	}
	q := u.Query()
	name := uriName(u, "vless", host, port)
	tag := sanitizeOutboundTag(name, "vless", host, port)
	ob := M{"type": "vless", "tag": tag, "server": host, "server_port": port, "uuid": uuid}
	if flow := strings.TrimSpace(q.Get("flow")); flow != "" {
		ob["flow"] = flow
	}
	if tls := uriTLS(q, false); tls != nil {
		ob["tls"] = tls
	}
	if tr := uriTransport(q); tr != nil {
		ob["transport"] = tr
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "vless", Server: host, Port: port, Outbound: ob}, nil
}

func parseVMessURI(uri string) (ParsedOutboundItem, error) {
	payload := strings.TrimSpace(uri[len("vmess://"):])
	if hashIdx := strings.IndexByte(payload, '#'); hashIdx >= 0 {
		payload = payload[:hashIdx]
	}
	decoded, ok := tryDecodeSubscriptionBase64([]byte(payload))
	if !ok {
		return ParsedOutboundItem{}, fmt.Errorf("VMess Base64 解码失败")
	}
	var cfg M
	dec := json.NewDecoder(bytes.NewReader(decoded))
	dec.UseNumber()
	if err := dec.Decode(&cfg); err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("VMess JSON 解析失败")
	}
	cfg = mapping(normalizeJSONNumbers(cfg))
	host := strings.TrimSpace(str(cfg["add"]))
	port := clashInt(cfg, "port")
	uuid := strings.TrimSpace(str(cfg["id"]))
	if host == "" || port < 1 || port > 65535 || uuid == "" {
		return ParsedOutboundItem{}, fmt.Errorf("VMess 缺少 add/port/id")
	}
	name := strings.TrimSpace(str(cfg["ps"]))
	if name == "" {
		name = fmt.Sprintf("vmess-%s-%d", host, port)
	}
	tag := sanitizeOutboundTag(name, "vmess", host, port)
	sec := strings.TrimSpace(str(cfg["scy"]))
	if sec == "" {
		sec = "auto"
	}
	aid, _ := safeInt(cfg["aid"])
	ob := M{"type": "vmess", "tag": tag, "server": host, "server_port": port, "uuid": uuid, "security": sec, "alter_id": aid}
	if strings.EqualFold(str(cfg["tls"]), "tls") {
		tls := M{"enabled": true}
		if sni := firstNonEmptyStr(str(cfg["sni"]), str(cfg["host"])); sni != "" {
			tls["server_name"] = sni
		}
		if alpn := parseCommaList(str(cfg["alpn"])); len(alpn) > 0 {
			tls["alpn"] = alpn
		}
		if fp := strings.TrimSpace(str(cfg["fp"])); fp != "" {
			tls["utls"] = M{"enabled": true, "fingerprint": fp}
		}
		ob["tls"] = tls
	}
	netType := strings.ToLower(strings.TrimSpace(str(cfg["net"])))
	switch netType {
	case "ws":
		tr := M{"type": "ws"}
		if p := str(cfg["path"]); p != "" {
			tr["path"] = p
		}
		if h := strings.TrimSpace(str(cfg["host"])); h != "" {
			tr["headers"] = M{"Host": h}
		}
		ob["transport"] = tr
	case "grpc":
		tr := M{"type": "grpc"}
		if p := strings.TrimSpace(str(cfg["path"])); p != "" {
			tr["service_name"] = p
		}
		ob["transport"] = tr
	case "h2", "http":
		tr := M{"type": "http"}
		if p := str(cfg["path"]); p != "" {
			tr["path"] = p
		}
		if h := strings.TrimSpace(str(cfg["host"])); h != "" {
			tr["host"] = []string{h}
		}
		ob["transport"] = tr
	case "httpupgrade":
		tr := M{"type": "httpupgrade"}
		if p := str(cfg["path"]); p != "" {
			tr["path"] = p
		}
		if h := strings.TrimSpace(str(cfg["host"])); h != "" {
			tr["host"] = h
		}
		ob["transport"] = tr
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "vmess", Server: host, Port: port, Outbound: ob}, nil
}

func parseTrojanURI(uri string) (ParsedOutboundItem, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("Trojan 链接格式错误")
	}
	host, port, err := uriHostPort(u, 443)
	if err != nil {
		return ParsedOutboundItem{}, err
	}
	pass := ""
	if u.User != nil {
		pass = u.User.Username()
		if p2, has := u.User.Password(); has {
			pass = pass + ":" + p2
		}
	}
	if pass == "" {
		return ParsedOutboundItem{}, fmt.Errorf("Trojan 缺少密码")
	}
	q := u.Query()
	name := uriName(u, "trojan", host, port)
	tag := sanitizeOutboundTag(name, "trojan", host, port)
	ob := M{"type": "trojan", "tag": tag, "server": host, "server_port": port, "password": pass}
	if tls := uriTLS(q, true); tls != nil {
		ob["tls"] = tls
	}
	if tr := uriTransport(q); tr != nil {
		ob["transport"] = tr
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "trojan", Server: host, Port: port, Outbound: ob}, nil
}

func parseShadowsocksURI(uri string) (ParsedOutboundItem, error) {
	raw := strings.TrimSpace(uri[len("ss://"):])
	fragment := ""
	if idx := strings.IndexByte(raw, '#'); idx >= 0 {
		fragment = raw[idx+1:]
		raw = raw[:idx]
	}
	pluginRaw := ""
	if idx := strings.IndexByte(raw, '?'); idx >= 0 {
		if qVals, qErr := url.ParseQuery(raw[idx+1:]); qErr == nil {
			pluginRaw = strings.TrimSpace(qVals.Get("plugin"))
		}
		raw = raw[:idx]
	}
	var method, password, host string
	var port int
	if atIdx := strings.LastIndexByte(raw, '@'); atIdx >= 0 {
		userInfo := raw[:atIdx]
		hostPort := raw[atIdx+1:]
		// Use PathUnescape so '+' in SIP022 base64 keys is preserved instead of turning into spaces.
		if unesc, err := url.PathUnescape(userInfo); err == nil {
			userInfo = unesc
		}
		if !strings.Contains(userInfo, ":") {
			if dec, ok := tryDecodeSubscriptionBase64([]byte(userInfo)); ok {
				userInfo = string(dec)
			}
		}
		m, p, ok := strings.Cut(userInfo, ":")
		if !ok || m == "" || p == "" {
			return ParsedOutboundItem{}, fmt.Errorf("SS 凭据格式无效")
		}
		method, password = m, p
		u, err := url.Parse("ss://" + hostPort)
		if err != nil {
			return ParsedOutboundItem{}, fmt.Errorf("SS 地址格式无效")
		}
		host, port, err = uriHostPort(u, 8388)
		if err != nil {
			return ParsedOutboundItem{}, err
		}
	} else {
		dec, ok := tryDecodeSubscriptionBase64([]byte(raw))
		if !ok {
			return ParsedOutboundItem{}, fmt.Errorf("SS Base64 解码失败")
		}
		full := string(dec)
		atIdx := strings.LastIndexByte(full, '@')
		if atIdx < 0 {
			return ParsedOutboundItem{}, fmt.Errorf("SS 链接缺少 @ 分隔符")
		}
		m, p, ok := strings.Cut(full[:atIdx], ":")
		if !ok || m == "" || p == "" {
			return ParsedOutboundItem{}, fmt.Errorf("SS 凭据格式无效")
		}
		method, password = m, p
		u, err := url.Parse("ss://" + full[atIdx+1:])
		if err != nil {
			return ParsedOutboundItem{}, fmt.Errorf("SS 地址格式无效")
		}
		host, port, err = uriHostPort(u, 8388)
		if err != nil {
			return ParsedOutboundItem{}, err
		}
	}
	name := strings.TrimSpace(fragment)
	if unesc, err := url.PathUnescape(name); err == nil && strings.TrimSpace(unesc) != "" {
		name = strings.TrimSpace(unesc)
	}
	if name == "" {
		name = fmt.Sprintf("ss-%s-%d", host, port)
	}
	tag := sanitizeOutboundTag(name, "ss", host, port)
	ob := M{"type": "shadowsocks", "tag": tag, "server": host, "server_port": port, "method": method, "password": password}
	if pluginRaw != "" {
		pName, pOpts, _ := strings.Cut(pluginRaw, ";")
		if pName = strings.TrimSpace(pName); pName != "" {
			if !allowedShadowsocksPlugins[pName] {
				return ParsedOutboundItem{}, fmt.Errorf("不支持的 Shadowsocks 插件: %s", pName)
			}
			ob["plugin"] = pName
			if pOpts = strings.TrimSpace(pOpts); pOpts != "" {
				ob["plugin_opts"] = pOpts
			}
		}
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "shadowsocks", Server: host, Port: port, Outbound: ob}, nil
}

func parseHysteria2URI(uri string) (ParsedOutboundItem, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("Hysteria2 链接格式错误")
	}
	host, port, err := uriHostPort(u, 443)
	if err != nil {
		return ParsedOutboundItem{}, err
	}
	pass := ""
	if u.User != nil {
		pass = u.User.Username()
		if p2, has := u.User.Password(); has {
			pass = pass + ":" + p2
		}
	}
	if pass == "" {
		return ParsedOutboundItem{}, fmt.Errorf("Hysteria2 缺少密码")
	}
	q := u.Query()
	name := uriName(u, "hysteria2", host, port)
	tag := sanitizeOutboundTag(name, "hy2", host, port)
	ob := M{"type": "hysteria2", "tag": tag, "server": host, "server_port": port, "password": pass, "tls": uriTLS(q, true)}
	if obfs := strings.TrimSpace(q.Get("obfs")); obfs != "" {
		o := M{"type": obfs}
		if op := strings.TrimSpace(q.Get("obfs-password")); op != "" {
			o["password"] = op
		}
		ob["obfs"] = o
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "hysteria2", Server: host, Port: port, Outbound: ob}, nil
}

func parseHysteria1URI(uri string) (ParsedOutboundItem, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("Hysteria 链接格式错误")
	}
	host, port, err := uriHostPort(u, 443)
	if err != nil {
		return ParsedOutboundItem{}, err
	}
	q := u.Query()
	name := uriName(u, "hysteria", host, port)
	tag := sanitizeOutboundTag(name, "hy1", host, port)
	ob := M{"type": "hysteria", "tag": tag, "server": host, "server_port": port, "tls": uriTLS(q, true)}
	if auth := strings.TrimSpace(q.Get("auth")); auth != "" {
		ob["auth_str"] = auth
	}
	if up, err := strconv.Atoi(strings.TrimSpace(q.Get("upmbps"))); err == nil && up > 0 {
		ob["up_mbps"] = up
	}
	if down, err := strconv.Atoi(strings.TrimSpace(q.Get("downmbps"))); err == nil && down > 0 {
		ob["down_mbps"] = down
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "hysteria", Server: host, Port: port, Outbound: ob}, nil
}

func parseTUICURI(uri string) (ParsedOutboundItem, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("TUIC 链接格式错误")
	}
	host, port, err := uriHostPort(u, 443)
	if err != nil {
		return ParsedOutboundItem{}, err
	}
	if u.User == nil || u.User.Username() == "" {
		return ParsedOutboundItem{}, fmt.Errorf("TUIC 缺少 UUID")
	}
	uuid := u.User.Username()
	pass, _ := u.User.Password()
	q := u.Query()
	name := uriName(u, "tuic", host, port)
	tag := sanitizeOutboundTag(name, "tuic", host, port)
	ob := M{"type": "tuic", "tag": tag, "server": host, "server_port": port, "uuid": uuid, "password": pass, "tls": uriTLS(q, true)}
	if cc := strings.TrimSpace(q.Get("congestion_control")); cc != "" {
		ob["congestion_control"] = cc
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "tuic", Server: host, Port: port, Outbound: ob}, nil
}

func parseAnyTLSURI(uri string) (ParsedOutboundItem, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("AnyTLS 链接格式错误")
	}
	host, port, err := uriHostPort(u, 443)
	if err != nil {
		return ParsedOutboundItem{}, err
	}
	pass := ""
	if u.User != nil {
		pass = u.User.Username()
		if p2, has := u.User.Password(); has {
			pass = pass + ":" + p2
		}
	}
	if pass == "" {
		return ParsedOutboundItem{}, fmt.Errorf("AnyTLS 缺少密码")
	}
	q := u.Query()
	name := uriName(u, "anytls", host, port)
	tag := sanitizeOutboundTag(name, "anytls", host, port)
	ob := M{"type": "anytls", "tag": tag, "server": host, "server_port": port, "password": pass, "tls": uriTLS(q, true)}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "anytls", Server: host, Port: port, Outbound: ob}, nil
}

func parseSocksURI(uri string) (ParsedOutboundItem, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("SOCKS5 链接格式错误")
	}
	host, port, err := uriHostPort(u, 1080)
	if err != nil {
		return ParsedOutboundItem{}, err
	}
	name := uriName(u, "socks", host, port)
	tag := sanitizeOutboundTag(name, "socks", host, port)
	ob := M{"type": "socks", "tag": tag, "server": host, "server_port": port, "version": "5"}
	if u.User != nil {
		if user := u.User.Username(); user != "" {
			ob["username"] = user
		}
		if pass, ok := u.User.Password(); ok && pass != "" {
			ob["password"] = pass
		}
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "socks", Server: host, Port: port, Outbound: ob}, nil
}

func parseHTTPURI(uri string) (ParsedOutboundItem, error) {
	u, err := url.Parse(uri)
	if err != nil {
		return ParsedOutboundItem{}, fmt.Errorf("HTTP(S) 链接格式错误")
	}
	defaultPort := 80
	isTLS := strings.EqualFold(u.Scheme, "https")
	if isTLS {
		defaultPort = 443
	}
	host, port, err := uriHostPort(u, defaultPort)
	if err != nil {
		return ParsedOutboundItem{}, err
	}
	name := uriName(u, "http", host, port)
	tag := sanitizeOutboundTag(name, "http", host, port)
	ob := M{"type": "http", "tag": tag, "server": host, "server_port": port}
	if u.User != nil {
		if user := u.User.Username(); user != "" {
			ob["username"] = user
		}
		if pass, ok := u.User.Password(); ok && pass != "" {
			ob["password"] = pass
		}
	}
	if isTLS {
		ob["tls"] = M{"enabled": true, "server_name": host}
	}
	return ParsedOutboundItem{Name: name, Tag: tag, Protocol: "http", Server: host, Port: port, Outbound: ob}, nil
}
