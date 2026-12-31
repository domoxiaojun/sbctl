package sbctl

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	ipGeoUpdaterMetaKey          = "ip-geo-updater-config"
	defaultGeoCityURL            = "https://github.com/P3TERX/GeoLite.mmdb/raw/download/GeoLite2-City.mmdb"
	defaultGeoASNURL             = "https://github.com/P3TERX/GeoLite.mmdb/raw/download/GeoLite2-ASN.mmdb"
	defaultGeoChinaDualIP        = "https://cdn.jsdelivr.net/npm/qqwry.ipdb/qqwry.ipdb"
	defaultGeoChinaV6URL         = "https://github.com/ljxi/GeoCN/releases/latest/download/GeoCN.mmdb"
	defaultGeoChinaV6XDBFallback = "https://raw.githubusercontent.com/lionsoul2014/ip2region/master/data/ip2region_v6.xdb"
	maxmindDownloadBase          = "https://download.maxmind.com/geoip/databases"
	dbipCityLiteBase             = "https://download.db-ip.com/free"
)

type storedIPGeoUpdaterConfig struct {
	Preset             string `json:"preset"`
	MaxMindEdition     string `json:"maxmind_edition,omitempty"`
	MaxMindAccountID   string `json:"maxmind_account_id,omitempty"`
	MaxMindLicenseKey  string `json:"maxmind_license_key,omitempty"`
	WorldURL           string `json:"world_url,omitempty"`
	ASNURL             string `json:"asn_url,omitempty"`
	ChinaIPv4URL       string `json:"china_ipv4_url,omitempty"`
	ChinaIPv6URL       string `json:"china_ipv6_url,omitempty"`
	AuthHeader         string `json:"auth_header,omitempty"`
	AutoUpdate         bool   `json:"auto_update"`
	UpdateIntervalDays int    `json:"update_interval_days"`
	ManagedOverride    bool   `json:"managed_override"`
	LastUpdateAt       string `json:"last_update_at,omitempty"`
	LastUpdateStatus   string `json:"last_update_status,omitempty"`
	LastUpdateError    string `json:"last_update_error,omitempty"`
	UpdatedAt          string `json:"updated_at,omitempty"`
}

type IPGeoUpdaterConfigInput struct {
	Preset             string  `json:"preset,omitempty"`
	MaxMindEdition     string  `json:"maxmind_edition,omitempty"`
	MaxMindAccountID   *string `json:"maxmind_account_id,omitempty"`
	MaxMindLicenseKey  string  `json:"maxmind_license_key,omitempty"`
	ClearMaxMindKey    bool    `json:"clear_maxmind_key,omitempty"`
	WorldURL           *string `json:"world_url,omitempty"`
	ASNURL             *string `json:"asn_url,omitempty"`
	ChinaIPv4URL       *string `json:"china_ipv4_url,omitempty"`
	ChinaIPv6URL       *string `json:"china_ipv6_url,omitempty"`
	AuthHeader         string  `json:"auth_header,omitempty"`
	ClearAuthHeader    bool    `json:"clear_auth_header,omitempty"`
	AutoUpdate         *bool   `json:"auto_update,omitempty"`
	UpdateIntervalDays *int    `json:"update_interval_days,omitempty"`
}

func defaultIPGeoUpdaterConfig() storedIPGeoUpdaterConfig {
	return storedIPGeoUpdaterConfig{
		Preset:             "high_precision_bundle",
		MaxMindEdition:     "geolite2",
		UpdateIntervalDays: 7,
	}
}

func normalizeIPGeoUpdaterConfig(cfg storedIPGeoUpdaterConfig) storedIPGeoUpdaterConfig {
	if !contains([]string{"high_precision_bundle", "dbip_high_precision", "maxmind_official", "custom_urls"}, cfg.Preset) {
		cfg.Preset = "high_precision_bundle"
	}
	if !contains([]string{"geolite2", "geoip2_city", "geoip2_enterprise"}, cfg.MaxMindEdition) {
		cfg.MaxMindEdition = "geolite2"
	}
	if cfg.UpdateIntervalDays < 1 || cfg.UpdateIntervalDays > 30 {
		cfg.UpdateIntervalDays = 7
	}
	return cfg
}

func loadIPGeoUpdaterConfigTx(d *DB, v *Vault) storedIPGeoUpdaterConfig {
	cfg := defaultIPGeoUpdaterConfig()
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", ipGeoUpdaterMetaKey)); raw != "" {
		if strings.HasPrefix(raw, "enc:") && v != nil {
			_ = Attempt(func() { decode(canonical(v.Decrypt(raw[4:])), &cfg) })
		}
	}
	return normalizeIPGeoUpdaterConfig(cfg)
}

func managedIPGeoOverrideEnabled(s Settings) bool {
	if strings.TrimSpace(s.ControlDB) == "" || !exists(s.ControlDB) || strings.TrimSpace(s.KeyFile) == "" || !exists(s.KeyFile) {
		return false
	}
	enabled := false
	_ = Attempt(func() {
		v := NewVault(s.KeyFile)
		transaction(s.ControlDB, false, func(d *DB) {
			cfg := loadIPGeoUpdaterConfigTx(d, v)
			enabled = cfg.ManagedOverride
		})
	})
	return enabled
}

func formatIPGeoUpdaterView(cfg storedIPGeoUpdaterConfig) M {
	var lastUpdateAt any
	if cfg.LastUpdateAt != "" {
		lastUpdateAt = cfg.LastUpdateAt
	}
	var updatedAt any
	if cfg.UpdatedAt != "" {
		updatedAt = cfg.UpdatedAt
	}
	return M{
		"preset":                  cfg.Preset,
		"maxmind_edition":         cfg.MaxMindEdition,
		"maxmind_account_id":      cfg.MaxMindAccountID,
		"has_maxmind_license_key": cfg.MaxMindLicenseKey != "",
		"world_url":               cfg.WorldURL,
		"asn_url":                 cfg.ASNURL,
		"china_ipv4_url":          cfg.ChinaIPv4URL,
		"china_ipv6_url":          cfg.ChinaIPv6URL,
		"has_auth_header":         cfg.AuthHeader != "",
		"auto_update":             cfg.AutoUpdate,
		"update_interval_days":    cfg.UpdateIntervalDays,
		"last_update_at":          lastUpdateAt,
		"last_update_status":      cfg.LastUpdateStatus,
		"last_update_error":       cfg.LastUpdateError,
		"updated_at":              updatedAt,
	}
}

func (c *Control) loadIPGeoUpdaterConfig() storedIPGeoUpdaterConfig {
	cfg := defaultIPGeoUpdaterConfig()
	if strings.TrimSpace(c.Settings.ControlDB) == "" || !exists(c.Settings.ControlDB) || c.Vault == nil {
		return cfg
	}
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cfg = loadIPGeoUpdaterConfigTx(d, c.Vault)
		})
	})
	return cfg
}

func validateIPGeoSourceURL(raw, label string, allowPrivate bool) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if len(trimmed) > 1024 || strings.ContainsAny(trimmed, "\r\n\x00") {
		fail("INVALID_REQUEST", label+" 链接无效或超过长度限制", 422)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		fail("INVALID_REQUEST", label+" 必须为有效的 HTTPS 下载地址（不含内嵌凭据）", 422)
	}
	if !allowPrivate {
		if addr, err := netip.ParseAddr(u.Hostname()); err == nil && isBlockedTLSProbeIP(addr) {
			fail("INVALID_REQUEST", "安全策略禁止从本机或内网保留地址下载离线 IP 库", 422)
		}
	}
	return trimmed
}

func (c *Control) UpdateIPGeoUpdaterConfig(in IPGeoUpdaterConfigInput, actor, key string) M {
	allowPrivate := c.alertWebhookTransport != nil
	path := "/settings/ip-geo/config"
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if key != "" {
			if out = c.replay(d, actor, key, path, in); out != nil {
				return
			}
		}
		cfg := loadIPGeoUpdaterConfigTx(d, c.Vault)
		if p := strings.TrimSpace(in.Preset); p != "" {
			if !contains([]string{"high_precision_bundle", "dbip_high_precision", "maxmind_official", "custom_urls"}, p) {
				fail("INVALID_REQUEST", "离线 IP 库更新预设无效", 422)
			}
			cfg.Preset = p
		}
		if ed := strings.TrimSpace(in.MaxMindEdition); ed != "" {
			if !contains([]string{"geolite2", "geoip2_city", "geoip2_enterprise"}, ed) {
				fail("INVALID_REQUEST", "MaxMind 版本选择无效（仅支持 geolite2 / geoip2_city / geoip2_enterprise 高精度版本）", 422)
			}
			cfg.MaxMindEdition = ed
		}
		if in.MaxMindAccountID != nil {
			acc := strings.TrimSpace(*in.MaxMindAccountID)
			if acc != "" && (len(acc) > 64 || strings.ContainsAny(acc, "\r\n\x00 :")) {
				fail("INVALID_REQUEST", "MaxMind Account ID 格式无效", 422)
			}
			cfg.MaxMindAccountID = acc
		}
		if in.ClearMaxMindKey {
			cfg.MaxMindLicenseKey = ""
		} else if lk := strings.TrimSpace(in.MaxMindLicenseKey); lk != "" {
			if len(lk) > 256 || strings.ContainsAny(lk, "\r\n\x00 ") {
				fail("INVALID_REQUEST", "MaxMind License Key 格式无效", 422)
			}
			cfg.MaxMindLicenseKey = lk
		}
		if in.WorldURL != nil {
			cfg.WorldURL = validateIPGeoSourceURL(*in.WorldURL, "全球高精度城市库", allowPrivate)
		}
		if in.ASNURL != nil {
			cfg.ASNURL = validateIPGeoSourceURL(*in.ASNURL, "全球 ASN/机房库", allowPrivate)
		}
		if in.ChinaIPv4URL != nil {
			cfg.ChinaIPv4URL = validateIPGeoSourceURL(*in.ChinaIPv4URL, "国内高精度 IPv4 库", allowPrivate)
		}
		if in.ChinaIPv6URL != nil {
			cfg.ChinaIPv6URL = validateIPGeoSourceURL(*in.ChinaIPv6URL, "国内高精度 IPv6 库", allowPrivate)
		}
		if in.ClearAuthHeader {
			cfg.AuthHeader = ""
		} else if ah := strings.TrimSpace(in.AuthHeader); ah != "" {
			if len(ah) > 512 || strings.ContainsAny(ah, "\r\n\x00") {
				fail("INVALID_REQUEST", "自定义鉴权 Header 格式无效", 422)
			}
			cfg.AuthHeader = ah
		}
		if in.AutoUpdate != nil {
			cfg.AutoUpdate = *in.AutoUpdate
		}
		if in.UpdateIntervalDays != nil {
			days := *in.UpdateIntervalDays
			if days < 1 || days > 30 {
				fail("INVALID_REQUEST", "自动更新周期必须为 1 至 30 天", 422)
			}
			cfg.UpdateIntervalDays = days
		}
		if cfg.Preset == "maxmind_official" && (cfg.MaxMindAccountID == "" || cfg.MaxMindLicenseKey == "") {
			fail("INVALID_REQUEST", "MaxMind 官方直连模式需要提供 Account ID 与 License Key", 422)
		}
		if cfg.Preset == "custom_urls" && cfg.WorldURL == "" && cfg.ASNURL == "" && cfg.ChinaIPv4URL == "" && cfg.ChinaIPv6URL == "" {
			fail("INVALID_REQUEST", "自定义商业直链模式至少需要填写一个离线库下载地址", 422)
		}
		cfg.UpdatedAt = now()
		putMeta(d, ipGeoUpdaterMetaKey, "enc:"+c.Vault.Encrypt(cfg))
		audit(d, actor, "update_ip_geo_config", "controller", fmt.Sprintf("更新高精度离线 IP 库更新配置（preset=%s, auto_update=%v, interval=%dd）", cfg.Preset, cfg.AutoUpdate, cfg.UpdateIntervalDays))
		// Build settings snapshot using the newly saved updater config directly without nested DB reads.
		out = c.ipGeoSettingsWithUpdater(cfg)
		if key != "" {
			c.remember(d, actor, key, path, in, out, 200, false)
		}
	})
	return out
}

var ipGeoUpdateMu sync.Mutex

func (c *Control) ipGeoHTTPClient() http.Client {
	allowPrivate := c.alertWebhookTransport != nil
	return newSafeOutboundHTTPClient(c.alertWebhookTransport, safeOutboundClientConfig{
		DialTimeout:           20 * time.Second,
		TLSHandshakeTimeout:   15 * time.Second,
		ResponseHeaderTimeout: 30 * time.Second,
		Timeout:               4 * time.Minute,
		BlockMessage:          "禁止从本机或内网保留地址下载离线 IP 库",
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 6 {
				return fmt.Errorf("重定向次数过多")
			}
			if req.URL.Scheme != "https" {
				return fmt.Errorf("重定向目标必须使用 HTTPS")
			}
			if !allowPrivate {
				if addr, err := netip.ParseAddr(req.URL.Hostname()); err == nil && isBlockedTLSProbeIP(addr) {
					return fmt.Errorf("重定向目标为内网保留地址")
				}
			}
			// Never leak Authorization headers across origins (e.g. MaxMind Basic Auth -> R2 signed URL).
			if len(via) > 0 && !strings.EqualFold(req.URL.Host, via[0].URL.Host) {
				req.Header.Del("Authorization")
			}
			return nil
		},
	})
}

type geoDownloadTarget struct {
	slot       string
	urls       []string
	authHeader string
	ext        string // ".mmdb" or ".ipdb"
	destFile   string
}

func dbipCityLiteCandidateURLs(ref time.Time) []string {
	cur := ref.UTC()
	prev := cur.AddDate(0, -1, 0)
	return []string{
		fmt.Sprintf("%s/dbip-city-lite-%04d-%02d.mmdb.gz", dbipCityLiteBase, cur.Year(), int(cur.Month())),
		fmt.Sprintf("%s/dbip-city-lite-%04d-%02d.mmdb.gz", dbipCityLiteBase, prev.Year(), int(prev.Month())),
	}
}

func buildGeoDownloadTargets(cfg storedIPGeoUpdaterConfig, dir string, ref time.Time) []geoDownloadTarget {
	targets := []geoDownloadTarget{}
	cn4URLs := []string{defaultGeoChinaDualIP}
	if cfg.ChinaIPv4URL != "" {
		cn4URLs = []string{cfg.ChinaIPv4URL}
	}
	cn6URLs := []string{defaultGeoChinaV6URL, defaultGeoChinaV6XDBFallback}
	if cfg.ChinaIPv6URL != "" {
		cn6URLs = []string{cfg.ChinaIPv6URL}
	}
	cn4Dest := filepath.Join(dir, "china_ipv4.db")
	cn6Dest := filepath.Join(dir, "china_ipv6.db")
	switch cfg.Preset {
	case "dbip_high_precision":
		targets = append(targets,
			geoDownloadTarget{slot: "world", urls: dbipCityLiteCandidateURLs(ref), ext: ".mmdb", destFile: filepath.Join(dir, "world.mmdb")},
			geoDownloadTarget{slot: "asn", urls: []string{defaultGeoASNURL}, ext: ".mmdb", destFile: filepath.Join(dir, "asn.mmdb")},
			geoDownloadTarget{slot: "china_ipv4", urls: cn4URLs, ext: "china", destFile: cn4Dest},
			geoDownloadTarget{slot: "china_ipv6", urls: cn6URLs, ext: "china", destFile: cn6Dest},
		)
	case "maxmind_official":
		basic := "Basic " + base64.StdEncoding.EncodeToString([]byte(cfg.MaxMindAccountID+":"+cfg.MaxMindLicenseKey))
		switch cfg.MaxMindEdition {
		case "geoip2_enterprise":
			targets = append(targets,
				geoDownloadTarget{slot: "world", urls: []string{maxmindDownloadBase + "/GeoIP2-Enterprise/download?suffix=tar.gz"}, authHeader: basic, ext: ".mmdb", destFile: filepath.Join(dir, "world.mmdb")},
			)
		case "geoip2_city":
			targets = append(targets,
				geoDownloadTarget{slot: "world", urls: []string{maxmindDownloadBase + "/GeoIP2-City/download?suffix=tar.gz"}, authHeader: basic, ext: ".mmdb", destFile: filepath.Join(dir, "world.mmdb")},
				geoDownloadTarget{slot: "asn", urls: []string{maxmindDownloadBase + "/GeoIP2-ISP/download?suffix=tar.gz"}, authHeader: basic, ext: ".mmdb", destFile: filepath.Join(dir, "asn.mmdb")},
			)
		default: // geolite2
			targets = append(targets,
				geoDownloadTarget{slot: "world", urls: []string{maxmindDownloadBase + "/GeoLite2-City/download?suffix=tar.gz"}, authHeader: basic, ext: ".mmdb", destFile: filepath.Join(dir, "world.mmdb")},
				geoDownloadTarget{slot: "asn", urls: []string{maxmindDownloadBase + "/GeoLite2-ASN/download?suffix=tar.gz"}, authHeader: basic, ext: ".mmdb", destFile: filepath.Join(dir, "asn.mmdb")},
			)
		}
		targets = append(targets,
			geoDownloadTarget{slot: "china_ipv4", urls: cn4URLs, ext: "china", destFile: cn4Dest},
			geoDownloadTarget{slot: "china_ipv6", urls: cn6URLs, ext: "china", destFile: cn6Dest},
		)
	case "custom_urls":
		if cfg.WorldURL != "" {
			targets = append(targets, geoDownloadTarget{slot: "world", urls: []string{cfg.WorldURL}, authHeader: cfg.AuthHeader, ext: ".mmdb", destFile: filepath.Join(dir, "world.mmdb")})
		}
		if cfg.ASNURL != "" {
			targets = append(targets, geoDownloadTarget{slot: "asn", urls: []string{cfg.ASNURL}, authHeader: cfg.AuthHeader, ext: ".mmdb", destFile: filepath.Join(dir, "asn.mmdb")})
		}
		if cfg.ChinaIPv4URL != "" {
			targets = append(targets, geoDownloadTarget{slot: "china_ipv4", urls: []string{cfg.ChinaIPv4URL}, authHeader: cfg.AuthHeader, ext: "china", destFile: cn4Dest})
		}
		if cfg.ChinaIPv6URL != "" && cfg.ChinaIPv6URL != cfg.ChinaIPv4URL {
			targets = append(targets, geoDownloadTarget{slot: "china_ipv6", urls: []string{cfg.ChinaIPv6URL}, authHeader: cfg.AuthHeader, ext: "china", destFile: cn6Dest})
		}
	default: // high_precision_bundle
		targets = append(targets,
			geoDownloadTarget{slot: "world", urls: []string{defaultGeoCityURL}, ext: ".mmdb", destFile: filepath.Join(dir, "world.mmdb")},
			geoDownloadTarget{slot: "asn", urls: []string{defaultGeoASNURL}, ext: ".mmdb", destFile: filepath.Join(dir, "asn.mmdb")},
			geoDownloadTarget{slot: "china_ipv4", urls: cn4URLs, ext: "china", destFile: cn4Dest},
			geoDownloadTarget{slot: "china_ipv6", urls: cn6URLs, ext: "china", destFile: cn6Dest},
		)
	}
	return targets
}

// extractGeoPayload transparently handles raw .mmdb/.ipdb, gzip (.gz), and tar.gz (.tar.gz/.tgz)
// archives with a strict 256 MiB decompressed cap to guard against decompression bombs.
func extractGeoPayload(body io.Reader, wantExt, dstPath string) (int64, error) {
	br := bufio.NewReaderSize(body, 32*1024)
	magic, err := br.Peek(2)
	if err != nil && err != io.EOF {
		return 0, err
	}
	writeLimited := func(src io.Reader) (int64, error) {
		f, err := os.OpenFile(dstPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			return 0, err
		}
		defer f.Close()
		n, copyErr := io.Copy(f, io.LimitReader(src, maxGeoDBBytes+1))
		if copyErr != nil {
			return 0, copyErr
		}
		if n > maxGeoDBBytes {
			return 0, fmt.Errorf("解压后文件超过 256 MiB 安全上限")
		}
		if n < 16 {
			return 0, fmt.Errorf("下载文件体积异常过小（%d B）", n)
		}
		if err := f.Sync(); err != nil {
			return 0, err
		}
		return n, nil
	}
	// Check gzip magic header 0x1f 0x8b
	if len(magic) >= 2 && magic[0] == 0x1f && magic[1] == 0x8b {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return 0, fmt.Errorf("gzip 解压失败: %w", err)
		}
		defer gz.Close()
		// Peek tar ustar magic at offset 257 (512-byte header) to distinguish .tar.gz from raw .mmdb.gz.
		// Wrap gzip output with a 512 MiB total decompression cap and 256-entry limit against zip/tar bombs.
		limitedGZ := io.LimitReader(gz, 2*maxGeoDBBytes+1)
		gzBuf := bufio.NewReaderSize(limitedGZ, 1024)
		hdr, _ := gzBuf.Peek(265)
		if len(hdr) >= 263 && string(hdr[257:262]) == "ustar" {
			tr := tar.NewReader(gzBuf)
			for entries := 0; ; entries++ {
				if entries > 256 {
					return 0, fmt.Errorf("tar.gz 条目数量超过 256 上限")
				}
				th, err := tr.Next()
				if err == io.EOF {
					return 0, fmt.Errorf("tar.gz 压缩包内未找到 %s 数据库文件", wantExt)
				}
				if err != nil {
					return 0, fmt.Errorf("读取 tar.gz 失败: %w", err)
				}
				if th.Typeflag != tar.TypeReg {
					continue
				}
				lowerName := strings.ToLower(th.Name)
				matched := strings.HasSuffix(lowerName, wantExt)
				if wantExt == "china" {
					matched = strings.HasSuffix(lowerName, ".mmdb") || strings.HasSuffix(lowerName, ".xdb") || strings.HasSuffix(lowerName, ".ipdb")
				}
				if matched {
					return writeLimited(tr)
				}
			}
		}
		return writeLimited(gzBuf)
	}
	return writeLimited(br)
}

func validateDownloadedGeoFile(slot, path string) (dbType, dbDate, precision string, size int64, err error) {
	switch slot {
	case "world":
		r, status := openGeoWorld(path)
		if status != "ready" || r == nil {
			return "", "", "", 0, fmt.Errorf("全球库校验失败（状态：%s，需双栈 MMDB）", status)
		}
		defer r.close()
		return r.dbType, r.dbDate, r.precision, r.fileSize, nil
	case "asn":
		r, status := openGeoASN(path)
		if status != "ready" || r == nil {
			return "", "", "", 0, fmt.Errorf("ASN/ISP 库校验失败（状态：%s，需双栈 ASN/ISP MMDB）", status)
		}
		defer r.close()
		return r.dbType, r.dbDate, "asn", r.fileSize, nil
	case "china_ipv4":
		db, readErr := openGeoChina(path, maxGeoDBBytes)
		if readErr != nil || db == nil {
			return "", "", "", 0, fmt.Errorf("国内 IPv4 库校验失败: %v", readErr)
		}
		defer db.close()
		if !db.isIPv4() {
			return "", "", "", 0, fmt.Errorf("该数据库不包含 IPv4 地址段")
		}
		return db.dbType, db.dbDate, "high", db.size, nil
	case "china_ipv6":
		db, readErr := openGeoChina(path, maxGeoDBBytes)
		if readErr != nil || db == nil {
			return "", "", "", 0, fmt.Errorf("国内 IPv6 库校验失败: %v", readErr)
		}
		defer db.close()
		if !db.isIPv6() {
			return "", "", "", 0, fmt.Errorf("该数据库不包含 IPv6 地址段")
		}
		return db.dbType, db.dbDate, "high", db.size, nil
	default:
		return "", "", "", 0, fmt.Errorf("未知库槽位: %s", slot)
	}
}

func (c *Control) downloadAndInstallGeoTarget(ctx context.Context, client *http.Client, target geoDownloadTarget) M {
	tmpPath := target.destFile + ".tmp-" + identifier("geo")
	defer os.Remove(tmpPath)

	var lastErr error
	for _, rawURL := range target.urls {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("User-Agent", "sbctl/"+Version)
		if target.authHeader != "" {
			req.Header.Set("Authorization", target.authHeader)
		}
		resp, err := client.Do(req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode != http.StatusOK {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		_, extractErr := extractGeoPayload(resp.Body, target.ext, tmpPath)
		resp.Body.Close()
		if extractErr != nil {
			lastErr = extractErr
			continue
		}
		dbType, dbDate, prec, size, valErr := validateDownloadedGeoFile(target.slot, tmpPath)
		if valErr != nil {
			lastErr = valErr
			continue
		}
		if err := os.Chmod(tmpPath, 0644); err != nil {
			lastErr = err
			continue
		}
		if err := os.Rename(tmpPath, target.destFile); err != nil {
			lastErr = err
			continue
		}
		// Clean up legacy extension variants for the same managed slot so resolveGeoPaths never picks a stale copy.
		if target.slot == "china_ipv4" || target.slot == "china_ipv6" {
			dir := filepath.Dir(target.destFile)
			for _, oldExt := range []string{".ipdb", ".mmdb", ".xdb"} {
				stale := filepath.Join(dir, target.slot+oldExt)
				if stale != target.destFile {
					_ = os.Remove(stale)
				}
			}
		}
		msg := fmt.Sprintf("已更新 %s", dbType)
		if prec == "country_only" {
			msg += "（注意：该库仅含国家粒度，建议改用高精度城市库）"
		}
		return M{
			"slot":            target.slot,
			"status":          "updated",
			"database_type":   dbType,
			"database_date":   dbDate,
			"file_size_bytes": size,
			"message":         msg,
		}
	}
	errMsg := "下载失败"
	if lastErr != nil {
		errMsg = lastErr.Error()
	}
	return M{
		"slot":            target.slot,
		"status":          "failed",
		"database_type":   "",
		"database_date":   "",
		"file_size_bytes": int64(0),
		"message":         errMsg,
	}
}

func (c *Control) UpdateIPGeoNow(actor, key string) M {
	if !ipGeoUpdateMu.TryLock() {
		fail("CONFLICT", "离线 IP 库正在同步更新中，请稍候片刻再试", 409)
	}
	defer ipGeoUpdateMu.Unlock()

	dir := managedIPGeoDir(c.Settings)
	if dir == "" {
		fail("INVALID_REQUEST", "控制器未配置持久化数据目录，无法托管离线 IP 库", 422)
	}
	if err := os.MkdirAll(dir, 0750); err != nil {
		fail("INTERNAL_ERROR", fmt.Sprintf("无法创建离线 IP 库目录: %v", err), 500)
	}
	cfg := c.loadIPGeoUpdaterConfig()
	if cfg.Preset == "maxmind_official" && (cfg.MaxMindAccountID == "" || cfg.MaxMindLicenseKey == "") {
		fail("INVALID_REQUEST", "请先填写并保存 MaxMind Account ID 与 License Key", 422)
	}
	targets := buildGeoDownloadTargets(cfg, dir, time.Now())
	if len(targets) == 0 {
		fail("INVALID_REQUEST", "当前更新配置未包含任何有效的离线库下载地址", 422)
	}

	client := c.ipGeoHTTPClient()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	results := make([]M, 0, len(targets))
	updatedCount, failedCount := 0, 0
	var errSummary []string
	for _, t := range targets {
		res := c.downloadAndInstallGeoTarget(ctx, &client, t)
		results = append(results, res)
		if str(res["status"]) == "updated" {
			updatedCount++
		} else {
			failedCount++
			errSummary = append(errSummary, fmt.Sprintf("%s: %s", t.slot, str(res["message"])))
		}
	}

	// Clean stale managed DB files only for slots that are no longer part of the active target set.
	// Slots that ARE in targets but failed this run keep their previous working database intact.
	if updatedCount > 0 {
		activeSlots := map[string]bool{}
		for _, t := range targets {
			activeSlots[t.slot] = true
		}
		slotFiles := map[string][]string{
			"world":      {"world.mmdb"},
			"asn":        {"asn.mmdb"},
			"china_ipv4": {"china_ipv4.db", "china_ipv4.mmdb", "china_ipv4.xdb", "china_ipv4.ipdb"},
			"china_ipv6": {"china_ipv6.db", "china_ipv6.mmdb", "china_ipv6.xdb", "china_ipv6.ipdb"},
		}
		for slot, files := range slotFiles {
			if !activeSlots[slot] {
				for _, fname := range files {
					_ = os.Remove(filepath.Join(dir, fname))
				}
			}
		}
	}

	statusStr := "ok"
	if updatedCount == 0 {
		statusStr = "failed"
	} else if failedCount > 0 {
		statusStr = "partial"
	}
	errText := strings.Join(errSummary, "; ")
	if len(errText) > 400 {
		errText = errText[:400]
	}

	if exists(c.Settings.ControlDB) && c.Vault != nil {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			latest := loadIPGeoUpdaterConfigTx(d, c.Vault)
			if updatedCount > 0 {
				latest.ManagedOverride = true
			}
			latest.LastUpdateAt = now()
			latest.LastUpdateStatus = statusStr
			latest.LastUpdateError = errText
			putMeta(d, ipGeoUpdaterMetaKey, "enc:"+c.Vault.Encrypt(latest))
			if statusStr == "failed" {
				alert(d, "controller-ip-geo:update", "离线 IP 归属地库更新失败", errText, "info", nil)
			} else {
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "controller-ip-geo:update")
			}
			audit(d, actor, "update_ip_geo_db", "controller", fmt.Sprintf("同步高精度离线 IP 库（preset=%s, 成功=%d, 失败=%d）", latest.Preset, updatedCount, failedCount))
		})
	}

	if updatedCount > 0 {
		c.ReloadIPGeo(actor, "")
	}

	return M{
		"status":   statusStr,
		"results":  results,
		"settings": c.IPGeoSettings(),
	}
}

func (c *Control) shouldRunScheduledIPGeoUpdate(ref time.Time) bool {
	if !exists(c.Settings.ControlDB) {
		return false
	}
	cfg := c.loadIPGeoUpdaterConfig()
	if !cfg.AutoUpdate {
		return false
	}
	if cfg.Preset == "maxmind_official" && (cfg.MaxMindAccountID == "" || cfg.MaxMindLicenseKey == "") {
		return false
	}
	if cfg.Preset == "custom_urls" && cfg.WorldURL == "" && cfg.ASNURL == "" && cfg.ChinaIPv4URL == "" && cfg.ChinaIPv6URL == "" {
		return false
	}
	if cfg.LastUpdateAt == "" {
		return true
	}
	last, err := time.Parse(time.RFC3339Nano, cfg.LastUpdateAt)
	if err != nil {
		last, err = time.Parse(time.RFC3339, cfg.LastUpdateAt)
		if err != nil {
			return true
		}
	}
	interval := time.Duration(cfg.UpdateIntervalDays) * 24 * time.Hour
	if cfg.LastUpdateStatus == "failed" {
		// Retry failed scheduled update after 6 hours instead of waiting a full week.
		interval = min(interval, 6*time.Hour)
	}
	return ref.Sub(last) >= interval
}

func (c *Control) runScheduledIPGeoUpdate() {
	_ = Attempt(func() {
		c.UpdateIPGeoNow("system", "")
	})
}
