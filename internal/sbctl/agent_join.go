package sbctl

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

const clusterJoinMetaKey = "cluster-join-settings"

type storedClusterJoinSettings struct {
	Enabled          bool   `json:"enabled"`
	Token            string `json:"token,omitempty"`
	TokenHash        string `json:"token_hash,omitempty"`
	DefaultGroupID   string `json:"default_group_id,omitempty"`
	DefaultGroupName string `json:"default_group_name,omitempty"`
	DefaultRegion    string `json:"default_region,omitempty"`
	ControlURL       string `json:"control_url,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

type ClusterJoinSettingsInput struct {
	Enabled          bool   `json:"enabled"`
	Rotate           bool   `json:"rotate,omitempty"`
	DefaultGroupID   string `json:"default_group_id,omitempty"`
	DefaultGroupName string `json:"default_group_name,omitempty"`
	DefaultRegion    string `json:"default_region,omitempty"`
	ControlURL       string `json:"control_url,omitempty"`
}

type agentJoinInput struct {
	JoinToken     string `json:"join_token"`
	NodeID        string `json:"node_id,omitempty"`
	Name          string `json:"name,omitempty"`
	Hostname      string `json:"hostname,omitempty"`
	Region        string `json:"region,omitempty"`
	PublicHost    string `json:"public_host,omitempty"`
	PublicKey     string `json:"public_key"`
	Version       string `json:"version,omitempty"`
	EngineBuildID string `json:"engine_build_id,omitempty"`
	Capabilities  M      `json:"capabilities,omitempty"`
}

func isUnknownRegion(region string) bool {
	r := strings.ToLower(strings.TrimSpace(region))
	return r == "" || r == "zz" || r == "unassigned" || r == "unknown"
}

func isGenericLocation(loc string) bool {
	l := strings.TrimSpace(loc)
	return l == "" || l == "自动接入" || l == "待设置" || strings.EqualFold(l, "zz") || strings.EqualFold(l, "unassigned")
}

func loadClusterJoinTx(d *DB, v *Vault) storedClusterJoinSettings {
	var out storedClusterJoinSettings
	raw := str(d.Value("SELECT value FROM meta WHERE key=?", clusterJoinMetaKey))
	if raw == "" {
		return out
	}
	if strings.HasPrefix(raw, "enc:") {
		if v != nil {
			_ = Attempt(func() {
				decode(canonical(v.Decrypt(strings.TrimPrefix(raw, "enc:"))), &out)
			})
		}
		return out
	}
	_ = Attempt(func() { decode([]byte(raw), &out) })
	return out
}

func saveClusterJoinTx(d *DB, v *Vault, cfg storedClusterJoinSettings) {
	putMeta(d, clusterJoinMetaKey, "enc:"+v.Encrypt(cfg))
}

func normalizeClusterJoinRegion(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	if r == "" {
		return "zz"
	}
	if !match(`^[a-z]{2,8}$`, r) {
		fail("INVALID_REQUEST", "默认地区代码须为 2-8 位小写字母（如 hk、jp、sg、us、zz）", 422)
	}
	return r
}

func regionDefaultLocation(region string) string {
	switch strings.ToLower(strings.TrimSpace(region)) {
	case "hk":
		return "中国香港"
	case "tw":
		return "中国台湾"
	case "mo":
		return "中国澳门"
	case "jp":
		return "日本"
	case "sg":
		return "新加坡"
	case "us":
		return "美国"
	case "uk", "gb":
		return "英国"
	case "de":
		return "德国"
	case "kr":
		return "韩国"
	case "nl":
		return "荷兰"
	case "fr":
		return "法国"
	case "ca":
		return "加拿大"
	case "au":
		return "澳大利亚"
	case "ru":
		return "俄罗斯"
	case "ch":
		return "瑞士"
	case "fi":
		return "芬兰"
	case "se":
		return "瑞典"
	case "no":
		return "挪威"
	case "pl":
		return "波兰"
	case "it":
		return "意大利"
	case "es":
		return "西班牙"
	case "tr":
		return "土耳其"
	case "in":
		return "印度"
	case "my":
		return "马来西亚"
	case "th":
		return "泰国"
	case "vn":
		return "越南"
	case "ph":
		return "菲律宾"
	case "id":
		return "印度尼西亚"
	case "ae":
		return "阿联酋"
	case "br":
		return "巴西"
	case "cn":
		return "中国大陆"
	case "ie":
		return "爱尔兰"
	case "at":
		return "奥地利"
	case "be":
		return "比利时"
	case "cz":
		return "捷克"
	case "dk":
		return "丹麦"
	case "pt":
		return "葡萄牙"
	case "ro":
		return "罗马尼亚"
	case "ua":
		return "乌克兰"
	case "nz":
		return "新西兰"
	case "za":
		return "南非"
	case "il":
		return "以色列"
	case "kz":
		return "哈萨克斯坦"
	case "mx":
		return "墨西哥"
	case "ar":
		return "阿根廷"
	case "cl":
		return "智利"
	default:
		return "自动接入"
	}
}

func formatGeoLocationLabel(region string, loc ipLocation) string {
	base := regionDefaultLocation(region)
	if base == "自动接入" {
		base = strings.TrimSpace(loc.country)
	}
	city := strings.TrimSpace(loc.city)
	if city != "" && base != "" && !strings.EqualFold(city, base) && !strings.Contains(base, city) {
		return base + " · " + city
	}
	if base != "" {
		return base
	}
	if city != "" {
		return city
	}
	return strings.ToUpper(region)
}

var regionNameSubstringHints = []struct {
	needle string
	region string
}{
	{"香港", "hk"}, {"hongkong", "hk"}, {"hong-kong", "hk"}, {"hong_kong", "hk"},
	{"澳门", "mo"}, {"澳門", "mo"}, {"macau", "mo"}, {"macao", "mo"},
	{"台湾", "tw"}, {"台灣", "tw"}, {"taiwan", "tw"}, {"taipei", "tw"},
	{"日本", "jp"}, {"东京", "jp"}, {"東京", "jp"}, {"大阪", "jp"}, {"tokyo", "jp"}, {"osaka", "jp"}, {"japan", "jp"},
	{"新加坡", "sg"}, {"狮城", "sg"}, {"singapore", "sg"},
	{"韩国", "kr"}, {"韓國", "kr"}, {"首尔", "kr"}, {"seoul", "kr"}, {"korea", "kr"},
	{"美国", "us"}, {"美國", "us"}, {"洛杉矶", "us"}, {"圣何塞", "us"}, {"纽约", "us"}, {"西雅图", "us"}, {"达拉斯", "us"}, {"芝加哥", "us"}, {"迈阿密", "us"},
	{"losangeles", "us"}, {"sanjose", "us"}, {"newyork", "us"}, {"seattle", "us"}, {"dallas", "us"}, {"chicago", "us"}, {"miami", "us"}, {"silicon", "us"}, {"ashburn", "us"}, {"fremont", "us"},
	{"德国", "de"}, {"德國", "de"}, {"法兰克福", "de"}, {"frankfurt", "de"}, {"germany", "de"}, {"berlin", "de"}, {"munich", "de"},
	{"英国", "gb"}, {"英國", "gb"}, {"伦敦", "gb"}, {"london", "gb"}, {"britain", "gb"},
	{"法国", "fr"}, {"法國", "fr"}, {"巴黎", "fr"}, {"paris", "fr"}, {"france", "fr"},
	{"荷兰", "nl"}, {"荷蘭", "nl"}, {"阿姆斯特丹", "nl"}, {"amsterdam", "nl"}, {"netherlands", "nl"},
	{"俄罗斯", "ru"}, {"俄羅斯", "ru"}, {"莫斯科", "ru"}, {"moscow", "ru"}, {"russia", "ru"},
	{"瑞士", "ch"}, {"苏黎世", "ch"}, {"zurich", "ch"}, {"switzerland", "ch"},
	{"芬兰", "fi"}, {"芬蘭", "fi"}, {"赫尔辛基", "fi"}, {"helsinki", "fi"}, {"finland", "fi"},
	{"瑞典", "se"}, {"stockholm", "se"}, {"sweden", "se"},
	{"挪威", "no"}, {"oslo", "no"}, {"norway", "no"},
	{"波兰", "pl"}, {"warsaw", "pl"}, {"poland", "pl"},
	{"意大利", "it"}, {"milan", "it"}, {"italy", "it"},
	{"西班牙", "es"}, {"madrid", "es"}, {"spain", "es"},
	{"土耳其", "tr"}, {"istanbul", "tr"}, {"turkey", "tr"},
	{"加拿大", "ca"}, {"toronto", "ca"}, {"vancouver", "ca"}, {"montreal", "ca"}, {"canada", "ca"},
	{"澳大利亚", "au"}, {"澳洲", "au"}, {"悉尼", "au"}, {"sydney", "au"}, {"melbourne", "au"}, {"australia", "au"},
	{"印度", "in"}, {"mumbai", "in"}, {"india", "in"},
	{"马来", "my"}, {"吉隆坡", "my"}, {"malaysia", "my"},
	{"泰国", "th"}, {"曼谷", "th"}, {"bangkok", "th"}, {"thailand", "th"},
	{"越南", "vn"}, {"vietnam", "vn"},
	{"菲律宾", "ph"}, {"manila", "ph"}, {"philippines", "ph"},
	{"印尼", "id"}, {"jakarta", "id"}, {"indonesia", "id"},
	{"阿联酋", "ae"}, {"迪拜", "ae"}, {"dubai", "ae"},
	{"巴西", "br"}, {"saopaulo", "br"}, {"brazil", "br"},
	{"新西兰", "nz"}, {"auckland", "nz"},
	{"爱尔兰", "ie"}, {"dublin", "ie"}, {"ireland", "ie"},
	{"奥地利", "at"}, {"vienna", "at"}, {"austria", "at"},
	{"捷克", "cz"}, {"prague", "cz"},
	{"罗马尼亚", "ro"}, {"bucharest", "ro"},
	{"乌克兰", "ua"}, {"kyiv", "ua"}, {"ukraine", "ua"},
	{"以色列", "il"}, {"telaviv", "il"}, {"israel", "il"},
	{"南非", "za"}, {"johannesburg", "za"},
}

var regionTokenHints = map[string]string{
	"hk": "hk", "hkg": "hk",
	"mo": "mo", "mfm": "mo",
	"tw": "tw", "tpe": "tw",
	"jp": "jp", "tyo": "jp", "nrt": "jp", "hnd": "jp", "kix": "jp", "osa": "jp",
	"sg": "sg", "sin": "sg", "sgp": "sg",
	"kr": "kr", "sel": "kr", "icn": "kr", "kor": "kr",
	"us": "us", "usa": "us", "lax": "us", "sjc": "us", "sfo": "us", "nyc": "us", "ewr": "us", "iad": "us", "sea": "us", "dfw": "us", "ord": "us", "mia": "us", "atl": "us", "las": "us", "phx": "us",
	"de": "de", "fra": "de", "muc": "de", "ber": "de", "ger": "de",
	"uk": "gb", "gb": "gb", "lon": "gb", "lhr": "gb",
	"fr": "fr", "par": "fr", "cdg": "fr",
	"nl": "nl", "ams": "nl",
	"ru": "ru", "mow": "ru", "led": "ru", "rus": "ru",
	"ch": "ch", "zrh": "ch",
	"fi": "fi", "hel": "fi",
	"se": "se", "arn": "se", "sto": "se",
	"osl": "no",
	"pl": "pl", "waw": "pl",
	"mil": "it", "mxp": "it",
	"mad": "es", "bcn": "es",
	"tr": "tr", "ist": "tr",
	"ca": "ca", "yyz": "ca", "yvr": "ca", "yul": "ca", "tor": "ca",
	"au": "au", "syd": "au", "mel": "au",
	"bom": "in", "del": "in", "blr": "in",
	"kul": "my",
	"th": "th", "bkk": "th",
	"vn": "vn", "sgn": "vn", "han": "vn",
	"ph": "ph", "mnl": "ph",
	"cgk": "id",
	"ae": "ae", "dxb": "ae",
	"br": "br", "gru": "br",
	"nz": "nz", "akl": "nz",
	"ie": "ie", "dub": "ie",
	"vie": "at",
	"cz": "cz", "prg": "cz",
	"otp": "ro",
	"ua": "ua", "kbp": "ua",
	"tlv": "il",
	"za": "za", "jnb": "za",
}

func inferRegionFromText(texts ...string) string {
	for _, raw := range texts {
		lower := strings.ToLower(strings.TrimSpace(raw))
		if lower == "" {
			continue
		}
		for _, h := range regionNameSubstringHints {
			if strings.Contains(lower, h.needle) {
				return h.region
			}
		}
		// Split on non-letters so "vps-jp-01", "stonehk", "yxvmhk", "us_la_2" are matched accurately.
		parts := strings.FieldsFunc(lower, func(r rune) bool {
			return !(r >= 'a' && r <= 'z')
		})
		for _, tok := range parts {
			if r, ok := regionTokenHints[tok]; ok {
				return r
			}
		}
		// Also match high-specificity 2-letter region suffixes attached to provider names like "yxvmhk", "stonehk", "dmitjp", "bwhsg".
		// Avoid common English word endings (de, tr, se, ch, ca, us, fi, mo, au) that collide with hostnames like "linode", "vultr", "america", "enterprise".
		for _, tok := range parts {
			if len(tok) >= 5 {
				for _, code := range []string{"hk", "jp", "sg", "kr", "tw", "uk", "gb", "fr", "nl", "ru"} {
					if strings.HasSuffix(tok, code) {
						if code == "uk" {
							return "gb"
						}
						return code
					}
				}
			}
		}
	}
	return ""
}

func inferNodeRegionAndLocation(geo *connectionGeo, explicitRegion string, ips []string, texts []string, fallbackRegion string) (string, string) {
	explicit := strings.ToLower(strings.TrimSpace(explicitRegion))
	if explicit == "uk" {
		explicit = "gb"
	}
	if !isUnknownRegion(explicit) && match(`^[a-z]{2,8}$`, explicit) {
		return explicit, regionDefaultLocation(explicit)
	}
	// 1. Offline GeoIP lookup on public IP candidates.
	if geo != nil {
		for _, raw := range ips {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			loc := geo.lookupLocation(raw)
			cc := strings.ToLower(strings.TrimSpace(loc.countryCode))
			if cc == "uk" {
				cc = "gb"
			}
			if !isUnknownRegion(cc) && match(`^[a-z]{2,8}$`, cc) {
				return cc, formatGeoLocationLabel(cc, loc)
			}
		}
	}
	// 2. Hostname / display name heuristic fallback when offline GeoIP is unavailable or misses.
	if guessed := inferRegionFromText(texts...); guessed != "" {
		return guessed, regionDefaultLocation(guessed)
	}
	fb := strings.ToLower(strings.TrimSpace(fallbackRegion))
	if fb == "" || !match(`^[a-z]{2,8}$`, fb) {
		fb = "zz"
	}
	return fb, regionDefaultLocation(fb)
}

func cleanDisplayHostname(raw string) string {
	s := strings.TrimSpace(raw)
	for _, suffix := range []string{".localdomain", ".local", ".internal", ".lan"} {
		if len(s) > len(suffix) && strings.HasSuffix(strings.ToLower(s), suffix) {
			s = s[:len(s)-len(suffix)]
			break
		}
	}
	return strings.TrimSpace(s)
}

func sanitizeAutoNodeID(raw string) string {
	s := strings.ToLower(cleanDisplayHostname(raw))
	var b strings.Builder
	prevSep := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevSep = false
		case r == '-' || r == '_' || r == '.' || r == ' ':
			if b.Len() > 0 && !prevSep {
				b.WriteByte('_')
				prevSep = true
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := strings.Trim(b.String(), "_-")
	if len(out) < 2 {
		return "node"
	}
	if !identityRE.MatchString(out) {
		return "node"
	}
	return out
}

func renderClusterJoinEnvSnippet(controlURL, joinToken string) string {
	if controlURL == "" {
		controlURL = "https://your-controller.example.com"
	}
	if joinToken == "" {
		joinToken = "<enable-cluster-join-token-first>"
	}
	return fmt.Sprintf(`environment:
  SBCTL_CONTROL_URL: %q
  SBCTL_JOIN_TOKEN: %q
  # 可选：自定义显示名称与地区（不填则自动通过 IP / 主机名识别）
  # SBCTL_NODE_NAME: "香港 01"
  # SBCTL_NODE_REGION: "hk"
volumes:
  - ./sbctl-state:/var/lib/sing-box/sbctl`, controlURL, joinToken)
}

func renderClusterJoinCompose(controlURL, joinToken, image string) string {
	if controlURL == "" {
		controlURL = "https://your-controller.example.com"
	}
	if joinToken == "" {
		joinToken = "<enable-cluster-join-token-first>"
	}
	return fmt.Sprintf(`services:
  sing-box:
    image: %s
    container_name: sing-box
    restart: unless-stopped
    network_mode: host
    cap_add:
      - NET_ADMIN
      - NET_BIND_SERVICE
    environment:
      SBCTL_CONTROL_URL: %q
      SBCTL_JOIN_TOKEN: %q
      SBCTL_STATE_DIR: /var/lib/sing-box/sbctl
      # 可选：自定义显示名称与地区（不填则自动通过 IP / 主机名识别）
      # SBCTL_NODE_NAME: "香港 01"
      # SBCTL_NODE_REGION: "hk"
    volumes:
      - ./config.json:/etc/sing-box/config.json
      - ./sbctl-state:/var/lib/sing-box/sbctl
    command: ["-c", "/etc/sing-box/config.json", "run"]
`, image, controlURL, joinToken)
}

func (c *Control) clusterJoinResponse(cfg storedClusterJoinSettings, origin string) M {
	controlURL := strings.TrimRight(strings.TrimSpace(cfg.ControlURL), "/")
	if controlURL == "" {
		controlURL = strings.TrimRight(strings.TrimSpace(c.Settings.AgentControlURL), "/")
	}
	if controlURL == "" {
		controlURL = strings.TrimRight(strings.TrimSpace(origin), "/")
	}
	if controlURL == "" && len(c.Settings.AllowedOrigins) > 0 {
		controlURL = strings.TrimRight(strings.TrimSpace(c.Settings.AllowedOrigins[0]), "/")
	}
	groupID := strings.TrimSpace(cfg.DefaultGroupID)
	groupName := strings.TrimSpace(cfg.DefaultGroupName)
	if groupID == "" {
		groupID = "grp_default"
	}
	if groupName == "" {
		groupName = "默认分组"
	}
	region := strings.TrimSpace(cfg.DefaultRegion)
	if region == "" {
		region = "zz"
	}
	image := pinnedNodeImageWithPrefixes(c.Settings.AgentImage, c.Settings.AllowedAgentImagePrefixes)
	tok := ""
	if cfg.Enabled {
		tok = cfg.Token
	}
	var updatedAt any
	if cfg.UpdatedAt != "" {
		updatedAt = cfg.UpdatedAt
	}
	return M{
		"enabled":             cfg.Enabled,
		"join_token":          tok,
		"control_url":         controlURL,
		"default_group_id":    groupID,
		"default_group_name":  groupName,
		"default_region":      region,
		"agent_image":         image,
		"compose_env_snippet": renderClusterJoinEnvSnippet(controlURL, tok),
		"compose_yaml":        renderClusterJoinCompose(controlURL, tok, image),
		"updated_at":          updatedAt,
	}
}

func (c *Control) ClusterJoinSettings(origin string) M {
	var cfg storedClusterJoinSettings
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		cfg = loadClusterJoinTx(d, c.Vault)
	})
	return c.clusterJoinResponse(cfg, origin)
}

func (c *Control) SaveClusterJoinSettings(actor, key string, input ClusterJoinSettingsInput, origin string) M {
	region := normalizeClusterJoinRegion(input.DefaultRegion)
	groupID := strings.TrimSpace(input.DefaultGroupID)
	if groupID == "" {
		groupID = "grp_default"
	} else {
		validIdentity(groupID)
	}
	groupName := strings.TrimSpace(input.DefaultGroupName)
	if len(groupName) > 64 {
		fail("INVALID_REQUEST", "默认分组名称过长", 422)
	}
	controlURL := strings.TrimRight(strings.TrimSpace(input.ControlURL), "/")
	if controlURL != "" {
		validateAgentControlURL(controlURL)
	}
	path := "/cluster/join-token"
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, input); out != nil {
			return
		}
		cur := loadClusterJoinTx(d, c.Vault)
		if groupName == "" {
			if row := d.One("SELECT name FROM groups WHERE id=?", groupID); row != nil {
				groupName = str(row["name"])
			}
		}
		if groupName == "" {
			groupName = "默认分组"
		}
		next := storedClusterJoinSettings{
			Enabled:          input.Enabled,
			Token:            cur.Token,
			TokenHash:        cur.TokenHash,
			DefaultGroupID:   groupID,
			DefaultGroupName: groupName,
			DefaultRegion:    region,
			ControlURL:       controlURL,
			UpdatedAt:        now(),
		}
		if (next.Enabled && next.Token == "") || input.Rotate {
			fresh := token(32)
			next.Token = fresh
			next.TokenHash = hashToken(fresh)
		}
		saveClusterJoinTx(d, c.Vault, next)
		out = c.clusterJoinResponse(next, origin)
		c.remember(d, actor, key, path, input, out, 200, true)
		actionNote := fmt.Sprintf("更新集群通用接入配置（启用=%v，轮换接入码=%v）", next.Enabled, input.Rotate)
		audit(d, actor, "update_cluster_join", "controller", actionNote)
	})
	return out
}

func (c *Control) AgentJoin(input M, source string) M {
	var req agentJoinInput
	decode(canonical(input), &req)
	req.JoinToken = strings.TrimSpace(req.JoinToken)
	req.PublicKey = strings.TrimSpace(req.PublicKey)
	if len(req.JoinToken) < 32 || len(req.JoinToken) > 128 || len(req.PublicKey) < 32 || len(req.PublicKey) > 512 || strings.ContainsAny(req.PublicKey, "\r\n\x00") {
		fail("INVALID_REQUEST", "集群接入材料无效", 422)
	}
	req.Version = strings.TrimSpace(req.Version)
	if req.Version == "" {
		req.Version = "unknown"
	}
	if len(req.Version) > 80 || strings.ContainsAny(req.Version, "\r\n\x00") {
		fail("INVALID_REQUEST", "Agent 版本信息无效", 422)
	}
	req.EngineBuildID = strings.TrimSpace(req.EngineBuildID)
	if req.EngineBuildID != "" && !hashRE.MatchString(req.EngineBuildID) {
		fail("INVALID_REQUEST", "Agent 构建指纹无效", 422)
	}
	if req.Capabilities == nil {
		req.Capabilities = M{}
	}

	// Resolve source IP before entering the DB write lock so GeoIP lookup runs lock-free.
	peerIP := ""
	var parsedPeer netip.Addr
	if source != "" {
		host := source
		if h, _, err := net.SplitHostPort(source); err == nil {
			host = h
		}
		if a, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil {
			parsedPeer = a.Unmap()
			peerIP = parsedPeer.String()
		}
	}
	publicHost := strings.TrimSpace(req.PublicHost)
	if publicHost != "" && (len(publicHost) > 253 || strings.ContainsAny(publicHost, "\r\n\x00 /")) {
		publicHost = ""
	}
	publicIPv4 := ""
	publicIPv6 := ""
	publicHostAutoInferred := false
	if peerIP != "" && !parsedPeer.IsLoopback() && !parsedPeer.IsPrivate() && !parsedPeer.IsLinkLocalUnicast() && !parsedPeer.IsUnspecified() {
		if parsedPeer.Is4() {
			publicIPv4 = peerIP
		} else if parsedPeer.Is6() {
			publicIPv6 = peerIP
		}
		if publicHost == "" {
			publicHost = peerIP
			publicHostAutoInferred = true
		}
	}
	geo := c.geo()

	subjects := reserveAgentRegisterAttempt(c.Settings, "cluster_join", source)
	agentToken := token(48)
	var assignedNodeID string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cfg := loadClusterJoinTx(d, c.Vault)
		if !cfg.Enabled || cfg.TokenHash == "" || subtle.ConstantTimeCompare([]byte(hashToken(req.JoinToken)), []byte(cfg.TokenHash)) != 1 {
			fail("AGENT_JOIN_INVALID", "集群通用接入码未开启或无效", 409)
		}
		d.Exec("DELETE FROM login_failures WHERE subject IN (?,?)", subjects...)

		baseID := ""
		if candidate := strings.TrimSpace(req.NodeID); candidate != "" && identityRE.MatchString(candidate) {
			baseID = candidate
		} else if candidate := strings.TrimSpace(req.Hostname); candidate != "" {
			baseID = sanitizeAutoNodeID(candidate)
		} else if candidate := strings.TrimSpace(req.Name); candidate != "" {
			baseID = sanitizeAutoNodeID(candidate)
		} else {
			baseID = "node"
		}

		// Prevent zombie node proliferation when a container without a persistent state
		// volume restarts from the same public IP: reuse the existing enabled offline node record.
		zeros := strings.Repeat("0", 64)
		if existing := d.One("SELECT n.id,n.name,n.region,n.location,n.management_address,n.public_host,n.template_hash,COALESCE(a.state,'') AS agent_state,COALESCE(a.last_seen,'') AS last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id WHERE n.id=? AND n.enabled=1", baseID); existing != nil {
			samePeer := peerIP != "" && str(existing["management_address"]) == peerIP
			wasOnline := agentOnline(str(existing["agent_state"]), str(existing["last_seen"]))
			if samePeer && !wasOnline {
				assignedNodeID = baseID
				d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,public_key=excluded.public_key,version=excluded.version,capabilities_json=excluded.capabilities_json,last_seen=excluded.last_seen,state='online'",
					assignedNodeID, hashToken(agentToken), req.PublicKey, req.Version, string(canonical(req.Capabilities)), now(), "online")
				if req.EngineBuildID != "" {
					d.Exec("UPDATE nodes SET image_digest=? WHERE id=?", "sha256:"+req.EngineBuildID, assignedNodeID)
				}
				if isUnknownRegion(str(existing["region"])) {
					reg, loc := inferNodeRegionAndLocation(geo, req.Region, []string{peerIP, publicHost}, []string{req.Name, req.Hostname, str(existing["name"]), assignedNodeID}, cfg.DefaultRegion)
					if !isUnknownRegion(reg) {
						if isGenericLocation(str(existing["location"])) {
							d.Exec("UPDATE nodes SET region=?,location=? WHERE id=?", reg, loc, assignedNodeID)
						} else {
							d.Exec("UPDATE nodes SET region=? WHERE id=?", reg, assignedNodeID)
						}
					}
				}
				if str(existing["template_hash"]) == zeros || str(existing["template_hash"]) == "" {
					hasPendingAdopt := d.One("SELECT id FROM node_jobs WHERE node_id=? AND kind='auto_adopt' AND state IN ('queued','running')", assignedNodeID) != nil
					if !hasPendingAdopt {
						if draft, _, ok := loadNodeDraftAndVersionTx(d, assignedNodeID); ok {
							jobID := identifier("njob")
							d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,'auto_adopt',?,'queued',?,?,?)",
								jobID, assignedNodeID, encodeNodeInput(c, NodeJobInput{Kind: "auto_adopt", Draft: draft}), now(), now())
						}
					}
				}
				audit(d, "agent", "agent_join_reconnect", assignedNodeID, "同来源 IP 节点通过集群接入码重连复用原记录")
				return
			}
		}

		// Pick a clean unique node ID without overwriting existing nodes.
		assignedNodeID = baseID
		for tries := 0; d.One("SELECT id FROM nodes WHERE id=?", assignedNodeID) != nil; tries++ {
			if tries > 16 {
				fail("NODE_EXISTS", "无法分配唯一节点 ID", 409)
			}
			var rnd [2]byte
			_, _ = rand.Read(rnd[:])
			prefix := baseID
			if len(prefix) > 40 {
				prefix = prefix[:40]
			}
			assignedNodeID = prefix + "_" + hex.EncodeToString(rnd[:])
		}

		mgmtAddr := peerIP
		if mgmtAddr != "" && d.One("SELECT id FROM nodes WHERE management_address=?", mgmtAddr) != nil {
			mgmtAddr = ""
		}

		displayName := strings.TrimSpace(req.Name)
		if displayName == "" {
			displayName = cleanDisplayHostname(req.Hostname)
		}
		if displayName == "" {
			displayName = assignedNodeID
		}
		if len(displayName) > 64 {
			displayName = displayName[:64]
		}
		region, location := inferNodeRegionAndLocation(geo, req.Region, []string{peerIP, publicHost}, []string{displayName, req.Hostname, assignedNodeID}, cfg.DefaultRegion)

		groupID := strings.TrimSpace(cfg.DefaultGroupID)
		groupName := strings.TrimSpace(cfg.DefaultGroupName)
		if groupID == "" {
			groupID = "grp_default"
		}
		if groupName == "" {
			groupName = "默认分组"
		}

		imageDigest := "sha256:" + zeros
		if req.EngineBuildID != "" {
			imageDigest = "sha256:" + req.EngineBuildID
		}
		conn := NodeConnection{Address: mgmtAddr, Version: req.Version}
		draft := NodeDraft{
			ID:                      assignedNodeID,
			Name:                    displayName,
			Region:                  region,
			Location:                location,
			GroupID:                 groupID,
			GroupName:               groupName,
			PublicHost:              publicHost,
			PublicIPv4:              publicIPv4,
			PublicIPv6:              publicIPv6,
			SubscriptionAddressMode: "dual_stack",
			Connection:              conn,
			Container:               "sing-box",
			ConfigDir:               "/etc/sing-box",
		}
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,public_ipv6,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			draft.ID, draft.Name, draft.Region, draft.Location, mgmtAddr, publicHost, publicIPv4, publicIPv6, "dual_stack", string(canonical(conn)), "[]", zeros, imageDigest, now())
		d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", groupID, groupName)
		d.Exec("INSERT INTO group_nodes VALUES (?,?)", groupID, draft.ID)
		binding := M{"auto_joined": true, "config_dir": draft.ConfigDir}
		if publicHostAutoInferred {
			binding["public_host_auto_inferred"] = true
		}
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,0,?)", draft.ID, string(canonical(binding)))
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,public_key=excluded.public_key,version=excluded.version,capabilities_json=excluded.capabilities_json,last_seen=excluded.last_seen,state='online'",
			draft.ID, hashToken(agentToken), req.PublicKey, req.Version, string(canonical(req.Capabilities)), now(), "online")

		jobID := identifier("njob")
		jobInput := NodeJobInput{Kind: "auto_adopt", Draft: draft}
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,'auto_adopt',?,'queued',?,?,?)",
			jobID, draft.ID, encodeNodeInput(c, jobInput), now(), now())
		audit(d, "agent", "agent_join", draft.ID, fmt.Sprintf("节点通过集群通用接入码自动注册（地区=%s）并排入自动纳管", region))
	})

	c.hub().resetNode(assignedNodeID, true)
	c.invalidateAgentAllowlist()
	NewWorker(c, nil).ExportInventory()
	c.hub().NotifyWork()
	return M{"node_id": assignedNodeID, "agent_token": agentToken, "control_path": "/api/v1/agent/poll"}
}

func (c *Control) autoFillUnknownNodeRegions(actor string) (updated int, remaining int, changedIDs []string) {
	geo := c.geo()
	var candidates []M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		candidates = d.Rows("SELECT id,name,region,location,management_address,public_host,public_ipv4,public_ipv6 FROM nodes WHERE enabled=1")
	})
	type regionPatch struct {
		id              string
		region          string
		location        string
		replaceLocation bool
	}
	patches := []regionPatch{}
	for _, n := range candidates {
		curRegion := str(n["region"])
		curLoc := str(n["location"])
		if !isUnknownRegion(curRegion) && !isGenericLocation(curLoc) {
			continue
		}
		if !isUnknownRegion(curRegion) && isGenericLocation(curLoc) {
			loc := regionDefaultLocation(curRegion)
			if !isGenericLocation(loc) {
				patches = append(patches, regionPatch{
					id:              str(n["id"]),
					region:          strings.ToLower(strings.TrimSpace(curRegion)),
					location:        loc,
					replaceLocation: true,
				})
			}
			continue
		}
		reg, loc := inferNodeRegionAndLocation(
			geo,
			"",
			[]string{str(n["management_address"]), str(n["public_ipv4"]), str(n["public_ipv6"]), str(n["public_host"])},
			[]string{str(n["name"]), str(n["id"])},
			"zz",
		)
		if !isUnknownRegion(reg) {
			patches = append(patches, regionPatch{
				id:              str(n["id"]),
				region:          reg,
				location:        loc,
				replaceLocation: isGenericLocation(curLoc),
			})
		} else {
			remaining++
		}
	}
	if len(patches) == 0 {
		return 0, remaining, []string{}
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for _, p := range patches {
			var affected int64
			if p.replaceLocation {
				affected = d.Exec(
					"UPDATE nodes SET region=?,location=? WHERE id=? AND (lower(trim(region)) IN ('','zz','unassigned','unknown') OR lower(trim(location)) IN ('','自动接入','待设置','zz','unassigned'))",
					p.region, p.location, p.id,
				)
			} else {
				affected = d.Exec(
					"UPDATE nodes SET region=? WHERE id=? AND lower(trim(region)) IN ('','zz','unassigned','unknown')",
					p.region, p.id,
				)
			}
			if affected > 0 {
				changedIDs = append(changedIDs, p.id)
			}
		}
		if len(changedIDs) > 0 {
			audit(d, actor, "auto_detect_regions", "controller", fmt.Sprintf("自动识别并补全 %d 台节点地区信息", len(changedIDs)))
		}
	})
	for _, id := range changedIDs {
		c.hub().invalidateAgentAuth(id)
	}
	return len(changedIDs), remaining, changedIDs
}

func (c *Control) AutoDetectNodeRegions(actor, key string) M {
	path := "/nodes/auto-regions"
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		out = c.replay(d, actor, key, path, M{})
	})
	if out != nil {
		return out
	}
	updated, remaining, changedIDs := c.autoFillUnknownNodeRegions(actor)
	if changedIDs == nil {
		changedIDs = []string{}
	}
	out = M{
		"updated_count":   updated,
		"remaining_count": remaining,
		"updated_ids":     changedIDs,
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if prev := c.replay(d, actor, key, path, M{}); prev != nil {
			out = prev
			return
		}
		c.remember(d, actor, key, path, M{}, out, 200, false)
	})
	return out
}
