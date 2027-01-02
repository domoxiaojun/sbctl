// Package agent implements node agent CIDR access allowlists, peer validation,
// cluster join configuration persistence, and offline GeoIP/hostname region inference.
package agent

import (
	"fmt"
	"net"
	"net/netip"
	"sbctl/internal/geoip"
	"sbctl/internal/kernel"
	"sbctl/internal/sqlitepool"
	"sbctl/internal/vault"
	"sort"
	"strings"
)

type M = kernel.M
type DB = sqlitepool.DB
type Vault = vault.Vault

const (
	AccessMetaKey      = "agent-access-settings"
	ClusterJoinMetaKey = "cluster-join-settings"
)

type StoredAccessSettings struct {
	AllowAnyIP               *bool    `json:"allow_any_ip,omitempty"`
	AutoAllowRegisteredNodes bool     `json:"auto_allow_registered_nodes"`
	ExtraCIDRs               []string `json:"extra_cidrs"`
	UpdatedAt                string   `json:"updated_at,omitempty"`
}

type AccessSettingsInput struct {
	AllowAnyIP               *bool    `json:"allow_any_ip,omitempty"`
	AutoAllowRegisteredNodes bool     `json:"auto_allow_registered_nodes"`
	ExtraCIDRs               []string `json:"extra_cidrs"`
}

type AllowlistSnapshot struct {
	AllowAnyIP     bool
	AutoAllowNodes bool
	ExtraPrefixes  []netip.Prefix
	NodeIPs        map[netip.Addr]bool
}

func IsDefaultLoopbackAllowlist(cidrs []string) bool {
	if cidrs == nil {
		return true
	}
	return len(cidrs) == 2 && cidrs[0] == "127.0.0.0/8" && cidrs[1] == "::1/128"
}

func NormalizeAllowCIDR(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		kernel.Fail("INVALID_REQUEST", "白名单条目不能为空", 422)
	}
	p, ok := kernel.ProxyPrefix(s)
	if !ok {
		kernel.Fail("INVALID_REQUEST", "Agent 白名单 IP/CIDR 格式无效: "+s, 422)
	}
	if p.Bits() == 0 {
		kernel.Fail("INVALID_REQUEST", "安全策略禁止将全网段 (0.0.0.0/0 或 ::/0) 加入 Agent 白名单", 422)
	}
	return p.Masked().String()
}

func (a *AccessSettingsInput) Validate() {
	if len(a.ExtraCIDRs) > 200 {
		kernel.Fail("INVALID_REQUEST", "动态 Agent 白名单最多配置 200 条 CIDR", 422)
	}
	seen := map[string]bool{}
	clean := make([]string, 0, len(a.ExtraCIDRs))
	for _, raw := range a.ExtraCIDRs {
		if strings.TrimSpace(raw) == "" {
			continue
		}
		norm := NormalizeAllowCIDR(raw)
		if !seen[norm] {
			seen[norm] = true
			clean = append(clean, norm)
		}
	}
	if (seen["0.0.0.0/1"] && seen["128.0.0.0/1"]) || (seen["::/1"] && seen["8000::/1"]) {
		kernel.Fail("INVALID_REQUEST", "安全策略禁止通过拆分 /1 网段变相放行全网段", 422)
	}
	sort.Strings(clean)
	a.ExtraCIDRs = clean
}

func LoadAccessTx(d *DB) StoredAccessSettings {
	out := StoredAccessSettings{ExtraCIDRs: []string{}}
	if raw := kernel.Str(d.Value("SELECT value FROM meta WHERE key=?", AccessMetaKey)); raw != "" {
		if err := kernel.Attempt(func() { kernel.Decode([]byte(raw), &out) }); err != nil {
			// Fail closed if persisted access settings are corrupted or incompatible.
			f := false
			out.AllowAnyIP = &f
		}
	}
	if out.ExtraCIDRs == nil {
		out.ExtraCIDRs = []string{}
	}
	return out
}

func AllowsPeer(rawAddr string, snap AllowlistSnapshot, staticAllows func(string) bool) bool {
	host := rawAddr
	if h, _, err := net.SplitHostPort(rawAddr); err == nil {
		host = h
	}
	a, err := netip.ParseAddr(strings.TrimSpace(host))
	if err != nil {
		return false
	}
	a = a.WithZone("").Unmap()
	if snap.AllowAnyIP {
		return true
	}
	if staticAllows != nil && staticAllows(rawAddr) {
		return true
	}
	for _, p := range snap.ExtraPrefixes {
		if p.Contains(a) {
			return true
		}
	}
	if snap.AutoAllowNodes && snap.NodeIPs[a] {
		return true
	}
	return false
}

type StoredClusterJoinSettings struct {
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

func IsUnknownRegion(region string) bool {
	r := strings.ToLower(strings.TrimSpace(region))
	return r == "" || r == "zz" || r == "unassigned" || r == "unknown"
}

func IsGenericLocation(loc string) bool {
	l := strings.TrimSpace(loc)
	return l == "" || l == "自动接入" || l == "待设置" || strings.EqualFold(l, "zz") || strings.EqualFold(l, "unassigned")
}

func LoadClusterJoinTx(d *DB, v *Vault) StoredClusterJoinSettings {
	var out StoredClusterJoinSettings
	raw := kernel.Str(d.Value("SELECT value FROM meta WHERE key=?", ClusterJoinMetaKey))
	if raw == "" {
		return out
	}
	if strings.HasPrefix(raw, "enc:") {
		if v != nil {
			_ = kernel.Attempt(func() {
				kernel.Decode(kernel.Canonical(v.Decrypt(strings.TrimPrefix(raw, "enc:"))), &out)
			})
		}
		return out
	}
	_ = kernel.Attempt(func() { kernel.Decode([]byte(raw), &out) })
	return out
}

func SaveClusterJoinTx(d *DB, v *Vault, cfg StoredClusterJoinSettings) {
	d.Exec("INSERT INTO meta(key,value) VALUES (?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", ClusterJoinMetaKey, "enc:"+v.Encrypt(cfg))
}

func NormalizeClusterJoinRegion(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	if r == "" {
		return "zz"
	}
	if !kernel.Match(`^[a-z]{2,8}$`, r) {
		kernel.Fail("INVALID_REQUEST", "默认地区代码须为 2-8 位小写字母（如 hk、jp、sg、us、zz）", 422)
	}
	return r
}

func RegionDefaultLocation(region string) string {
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

func FormatGeoLocationLabel(region string, loc geoip.Location) string {
	base := RegionDefaultLocation(region)
	if base == "自动接入" {
		base = strings.TrimSpace(loc.Country)
	}
	city := strings.TrimSpace(loc.City)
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

func InferRegionFromText(texts ...string) string {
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
		parts := strings.FieldsFunc(lower, func(r rune) bool {
			return !(r >= 'a' && r <= 'z')
		})
		for _, tok := range parts {
			if r, ok := regionTokenHints[tok]; ok {
				return r
			}
		}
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

func InferNodeRegionAndLocation(geo *geoip.Engine, explicitRegion string, ips []string, texts []string, fallbackRegion string) (string, string) {
	explicit := strings.ToLower(strings.TrimSpace(explicitRegion))
	if explicit == "uk" {
		explicit = "gb"
	}
	if !IsUnknownRegion(explicit) && kernel.Match(`^[a-z]{2,8}$`, explicit) {
		return explicit, RegionDefaultLocation(explicit)
	}
	if geo != nil {
		for _, raw := range ips {
			raw = strings.TrimSpace(raw)
			if raw == "" {
				continue
			}
			loc := geo.LookupLocation(raw)
			cc := strings.ToLower(strings.TrimSpace(loc.CountryCode))
			if cc == "uk" {
				cc = "gb"
			}
			if !IsUnknownRegion(cc) && kernel.Match(`^[a-z]{2,8}$`, cc) {
				return cc, FormatGeoLocationLabel(cc, loc)
			}
		}
	}
	if guessed := InferRegionFromText(texts...); guessed != "" {
		return guessed, RegionDefaultLocation(guessed)
	}
	fb := strings.ToLower(strings.TrimSpace(fallbackRegion))
	if fb == "" || !kernel.Match(`^[a-z]{2,8}$`, fb) {
		fb = "zz"
	}
	return fb, RegionDefaultLocation(fb)
}

func CleanDisplayHostname(raw string) string {
	s := strings.TrimSpace(raw)
	for _, suffix := range []string{".localdomain", ".local", ".internal", ".lan"} {
		if len(s) > len(suffix) && strings.HasSuffix(strings.ToLower(s), suffix) {
			s = s[:len(s)-len(suffix)]
			break
		}
	}
	return strings.TrimSpace(s)
}

func SanitizeAutoNodeID(raw string) string {
	s := strings.ToLower(CleanDisplayHostname(raw))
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
	if len(out) < 2 || !kernel.IsValidIdentity(out) {
		return "node"
	}
	return out
}

func RenderClusterJoinEnvSnippet(controlURL, joinToken string) string {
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
