package sbctl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"html"
	"io"
	"mime/multipart"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"
)

const (
	remoteBackupConfigMetaKey = "remote-backup-config"
	remoteBackupPushedMetaKey = "remote-backup-pushed-list"
	telegramMaxDocumentBytes  = 49 * 1024 * 1024 // Telegram Bot API 50 MiB limit with headroom
)

type storedRemoteBackupConfig struct {
	Enabled                 bool   `json:"enabled"`
	Provider                string `json:"provider"`
	AutoPush                bool   `json:"auto_push"`
	UseNotificationTelegram bool   `json:"use_notification_telegram"`
	TelegramChatID          string `json:"telegram_chat_id"`
	TelegramToken           string `json:"telegram_token"`
	WebDAVURL               string `json:"webdav_url"`
	WebDAVUsername          string `json:"webdav_username"`
	WebDAVPassword          string `json:"webdav_password"`
	S3Endpoint              string `json:"s3_endpoint"`
	S3Region                string `json:"s3_region"`
	S3Bucket                string `json:"s3_bucket"`
	S3Prefix                string `json:"s3_prefix"`
	S3AccessKey             string `json:"s3_access_key"`
	S3SecretKey             string `json:"s3_secret_key"`
	KeepRemote              int    `json:"keep_remote"`
	LastSyncAt              string `json:"last_sync_at,omitempty"`
	LastSyncSnapshot        string `json:"last_sync_snapshot,omitempty"`
	LastSyncStatus          string `json:"last_sync_status,omitempty"`
	LastSyncError           string `json:"last_sync_error,omitempty"`
	UpdatedAt               string `json:"updated_at,omitempty"`
}

type RemoteBackupSettingsInput struct {
	Enabled                 bool   `json:"enabled"`
	Provider                string `json:"provider"`
	AutoPush                *bool  `json:"auto_push,omitempty"`
	UseNotificationTelegram *bool  `json:"use_notification_telegram,omitempty"`
	TelegramChatID          string `json:"telegram_chat_id,omitempty"`
	TelegramToken           string `json:"telegram_token,omitempty"`
	ClearTelegramToken      bool   `json:"clear_telegram_token,omitempty"`
	WebDAVURL               string `json:"webdav_url,omitempty"`
	WebDAVUsername          string `json:"webdav_username,omitempty"`
	WebDAVPassword          string `json:"webdav_password,omitempty"`
	ClearWebDAVPassword     bool   `json:"clear_webdav_password,omitempty"`
	S3Endpoint              string `json:"s3_endpoint,omitempty"`
	S3Region                string `json:"s3_region,omitempty"`
	S3Bucket                string `json:"s3_bucket,omitempty"`
	S3Prefix                string `json:"s3_prefix,omitempty"`
	S3AccessKey             string `json:"s3_access_key,omitempty"`
	S3SecretKey             string `json:"s3_secret_key,omitempty"`
	ClearS3SecretKey        bool   `json:"clear_s3_secret_key,omitempty"`
	KeepRemote              *int   `json:"keep_remote,omitempty"`
}

type RemoteBackupSyncInput struct {
	Snapshot string `json:"snapshot,omitempty"`
}

func defaultRemoteBackupConfig() storedRemoteBackupConfig {
	return storedRemoteBackupConfig{
		Enabled:                 false,
		Provider:                "none",
		AutoPush:                true,
		UseNotificationTelegram: true,
		S3Region:                "auto",
		S3Prefix:                "sbctl-backups/",
		KeepRemote:              14,
	}
}

func loadRemoteBackupConfigTx(d *DB, v *Vault) storedRemoteBackupConfig {
	cfg := defaultRemoteBackupConfig()
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", remoteBackupConfigMetaKey)); raw != "" {
		if strings.HasPrefix(raw, "enc:") {
			_ = Attempt(func() { decode(canonical(v.Decrypt(raw[4:])), &cfg) })
		}
	}
	if !contains([]string{"none", "telegram", "webdav", "s3"}, cfg.Provider) {
		cfg.Provider = "none"
	}
	if cfg.KeepRemote < 0 || cfg.KeepRemote > 60 {
		cfg.KeepRemote = 14
	}
	return cfg
}

func formatRemoteBackupView(cfg storedRemoteBackupConfig) M {
	var lastSyncAt any
	if cfg.LastSyncAt != "" {
		lastSyncAt = cfg.LastSyncAt
	}
	var updatedAt any
	if cfg.UpdatedAt != "" {
		updatedAt = cfg.UpdatedAt
	}
	return M{
		"enabled":                   cfg.Enabled && cfg.Provider != "none",
		"provider":                  cfg.Provider,
		"auto_push":                 cfg.AutoPush,
		"use_notification_telegram": cfg.UseNotificationTelegram,
		"telegram_chat_id":          cfg.TelegramChatID,
		"has_telegram_token":        cfg.TelegramToken != "",
		"webdav_url":                cfg.WebDAVURL,
		"webdav_username":           cfg.WebDAVUsername,
		"has_webdav_password":       cfg.WebDAVPassword != "",
		"s3_endpoint":               cfg.S3Endpoint,
		"s3_region":                 cfg.S3Region,
		"s3_bucket":                 cfg.S3Bucket,
		"s3_prefix":                 cfg.S3Prefix,
		"s3_access_key":             cfg.S3AccessKey,
		"has_s3_secret_key":         cfg.S3SecretKey != "",
		"keep_remote":               cfg.KeepRemote,
		"last_sync_at":              lastSyncAt,
		"last_sync_snapshot":        cfg.LastSyncSnapshot,
		"last_sync_status":          cfg.LastSyncStatus,
		"last_sync_error":           cfg.LastSyncError,
		"updated_at":                updatedAt,
	}
}

func validatePublicHTTPSURL(raw, fieldLabel string, allowPrivate bool) string {
	trimmed := strings.TrimRight(strings.TrimSpace(raw), "/")
	if trimmed == "" || len(trimmed) > 512 || strings.ContainsAny(trimmed, "\r\n\x00") {
		fail("INVALID_REQUEST", fieldLabel+" 无效或超过长度限制", 422)
	}
	u, err := url.Parse(trimmed)
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		fail("INVALID_REQUEST", fieldLabel+" 必须为有效的 HTTPS 地址（不含内嵌凭据）", 422)
	}
	if !allowPrivate {
		if addr, err := netip.ParseAddr(u.Hostname()); err == nil && isBlockedTLSProbeIP(addr) {
			fail("INVALID_REQUEST", "安全策略禁止将异地备份推送至本机或内网保留地址", 422)
		}
	}
	return trimmed
}

func (c *Control) RemoteBackupSettings() M {
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		out = formatRemoteBackupView(loadRemoteBackupConfigTx(d, c.Vault))
	})
	return out
}

func (c *Control) SaveRemoteBackupSettings(actor, key string, req RemoteBackupSettingsInput) M {
	if !contains([]string{"none", "telegram", "webdav", "s3"}, req.Provider) {
		fail("INVALID_REQUEST", "异地备份类型仅支持 none、telegram、webdav 或 s3", 422)
	}
	if req.KeepRemote != nil && (*req.KeepRemote < 0 || *req.KeepRemote > 60) {
		fail("INVALID_REQUEST", "远端保留份数须在 0 至 60 之间", 422)
	}
	path := "/system/backup/remote"
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			return
		}
		cur := loadRemoteBackupConfigTx(d, c.Vault)
		next := cur
		next.Provider = req.Provider
		next.Enabled = req.Enabled && req.Provider != "none"
		if req.AutoPush != nil {
			next.AutoPush = *req.AutoPush
		}
		if req.UseNotificationTelegram != nil {
			next.UseNotificationTelegram = *req.UseNotificationTelegram
		}
		if req.KeepRemote != nil {
			next.KeepRemote = *req.KeepRemote
		}

		// Telegram fields
		if req.TelegramChatID != "" || req.Provider == "telegram" {
			next.TelegramChatID = strings.TrimSpace(req.TelegramChatID)
		}
		if req.ClearTelegramToken {
			next.TelegramToken = ""
		} else if tok := strings.TrimSpace(req.TelegramToken); tok != "" {
			tok = strings.TrimPrefix(tok, "bot")
			if !telegramBotTokenRE.MatchString(tok) {
				fail("INVALID_REQUEST", "Telegram Bot Token 格式无效", 422)
			}
			next.TelegramToken = tok
		}

		// WebDAV fields
		if req.WebDAVURL != "" {
			next.WebDAVURL = validatePublicHTTPSURL(req.WebDAVURL, "WebDAV 地址", c.allowPrivateTLSDial)
		} else if req.Provider == "webdav" && next.WebDAVURL == "" {
			next.WebDAVURL = ""
		}
		if req.WebDAVUsername != "" || req.Provider == "webdav" {
			next.WebDAVUsername = strings.TrimSpace(req.WebDAVUsername)
		}
		if req.ClearWebDAVPassword {
			next.WebDAVPassword = ""
		} else if req.WebDAVPassword != "" {
			next.WebDAVPassword = req.WebDAVPassword
		}

		// S3 / R2 fields
		if req.S3Endpoint != "" {
			next.S3Endpoint = validatePublicHTTPSURL(req.S3Endpoint, "S3 / R2 Endpoint", c.allowPrivateTLSDial)
		}
		if req.S3Region != "" {
			next.S3Region = strings.TrimSpace(req.S3Region)
		}
		if next.S3Region == "" {
			next.S3Region = "auto"
		}
		if req.S3Bucket != "" || req.Provider == "s3" {
			next.S3Bucket = strings.TrimSpace(req.S3Bucket)
		}
		if req.S3Prefix != "" || req.Provider == "s3" {
			prefix := strings.Trim(strings.TrimSpace(req.S3Prefix), "/")
			if prefix != "" {
				prefix += "/"
			}
			next.S3Prefix = prefix
		}
		if req.S3AccessKey != "" || req.Provider == "s3" {
			next.S3AccessKey = strings.TrimSpace(req.S3AccessKey)
		}
		if req.ClearS3SecretKey {
			next.S3SecretKey = ""
		} else if req.S3SecretKey != "" {
			next.S3SecretKey = req.S3SecretKey
		}

		if next.Enabled {
			switch next.Provider {
			case "telegram":
				if next.UseNotificationTelegram {
					notifCfg, _ := c.effectiveAlertWebhookConfig(d)
					if notifCfg.Format != "telegram" || strings.TrimSpace(notifCfg.URL) == "" || strings.TrimSpace(notifCfg.ChatID) == "" {
						fail("INVALID_REQUEST", "复用通知通道时，请先在「通知与订阅」配置并保存 Telegram Bot 与 Chat ID，或关闭复用并独立填写", 422)
					}
				} else if next.TelegramToken == "" || next.TelegramChatID == "" {
					fail("INVALID_REQUEST", "请填写 Telegram Bot Token 与目标 Chat ID", 422)
				}
			case "webdav":
				if next.WebDAVURL == "" {
					fail("INVALID_REQUEST", "请填写有效的 HTTPS WebDAV 目录地址", 422)
				}
			case "s3":
				if next.S3Endpoint == "" || next.S3Bucket == "" || next.S3AccessKey == "" || next.S3SecretKey == "" {
					fail("INVALID_REQUEST", "S3 / Cloudflare R2 备份需要完整填写 Endpoint、Bucket、Access Key 与 Secret Key", 422)
				}
			}
		}

		next.UpdatedAt = now()
		putMeta(d, remoteBackupConfigMetaKey, "enc:"+c.Vault.Encrypt(next))
		out = formatRemoteBackupView(next)
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "update_remote_backup", "controller", fmt.Sprintf("更新异地容灾备份配置（启用=%v，目标=%s，自动推送=%v）", next.Enabled, next.Provider, next.AutoPush))
	})
	return out
}

func (c *Control) buildBackupArchiveBuffer(name string) ([]byte, string, string) {
	parent, err := filepath.Abs(c.Settings.backupDir())
	check(err)
	dir := filepath.Join(parent, name)
	files := []string{"manifest.enc", "control.db", "traffic.db"}
	type openedFile struct {
		name string
		file *os.File
		info os.FileInfo
	}
	opened := make([]openedFile, 0, len(files))
	defer func() {
		for _, item := range opened {
			_ = item.file.Close()
		}
	}()
	var manifest backupManifest
	lock := fileLock(filepath.Join(parent, ".backup.lock"), 10*time.Second)
	func() {
		defer lock()
		info, statErr := os.Lstat(dir)
		if statErr != nil || !info.IsDir() {
			fail("NOT_FOUND", "指定的备份快照不存在", 404)
		}
		manifest, _ = readBackupManifest(dir, c.Vault)
		if _, incomplete := backupFileStatus(dir, manifest); incomplete {
			fail("BACKUP_INVALID", "该备份快照不完整或已损坏，无法推送", 409)
		}
		for _, fn := range files {
			p := filepath.Join(dir, fn)
			st, err := os.Lstat(p)
			check(err)
			f, err := os.Open(p)
			check(err)
			opened = append(opened, openedFile{name: fn, file: f, info: st})
		}
	}()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, item := range opened {
		check(tw.WriteHeader(&tar.Header{
			Name:    name + "/" + item.name,
			Mode:    0600,
			Size:    item.info.Size(),
			ModTime: item.info.ModTime().UTC(),
		}))
		_, copyErr := io.Copy(tw, item.file)
		check(copyErr)
	}
	check(tw.Close())
	check(gz.Close())
	raw := buf.Bytes()
	sum := sha256.Sum256(raw)
	return raw, hex.EncodeToString(sum[:]), manifest.Version
}

func (c *Control) remoteHTTPClient() http.Client {
	transport := c.alertWebhookTransport
	if transport == nil {
		dialer := newPublicOnlyDialer(15*time.Second, "禁止向本机或内网保留地址推送异地备份")
		transport = &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   10 * time.Second,
			ResponseHeaderTimeout: 30 * time.Second,
		}
	}
	return http.Client{
		Timeout:       90 * time.Second,
		Transport:     transport,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *Control) pushArchiveToTelegram(ctx context.Context, docURL, chatID, snapshot, version, sumHex string, archive []byte) error {
	if len(archive) > telegramMaxDocumentBytes {
		return fmt.Errorf("备份压缩包 %.1f MiB 超过 Telegram 机器人单文件 49 MiB 上限，请改用 S3/R2 或 WebDAV", float64(len(archive))/(1024*1024))
	}
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("chat_id", chatID)
	caption := fmt.Sprintf("🗄 sbctl 加密备份 %s\n版本: v%s | 大小: %s\nSHA256: %s\n（含 control.db + traffic.db + 加密 manifest，恢复需主控 master.key）",
		snapshot, version, formatHumanBytes(int64(len(archive))), sumHex[:16]+"…")
	_ = mw.WriteField("caption", caption)
	part, err := mw.CreateFormFile("document", snapshot+".tar.gz")
	if err != nil {
		return err
	}
	if _, err := part.Write(archive); err != nil {
		return err
	}
	if err := mw.Close(); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, docURL, &body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", mw.FormDataContentType())
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Telegram 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return nil
}

func (c *Control) pushArchiveToWebDAV(ctx context.Context, cfg storedRemoteBackupConfig, fileName string, archive []byte) (string, error) {
	targetURL := strings.TrimRight(cfg.WebDAVURL, "/") + "/" + url.PathEscape(fileName)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, bytes.NewReader(archive))
	if err != nil {
		return targetURL, err
	}
	req.Header.Set("Content-Type", "application/gzip")
	if cfg.WebDAVUsername != "" || cfg.WebDAVPassword != "" {
		req.SetBasicAuth(cfg.WebDAVUsername, cfg.WebDAVPassword)
	}
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return targetURL, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return targetURL, fmt.Errorf("WebDAV 返回 HTTP %d", resp.StatusCode)
	}
	return targetURL, nil
}

func (c *Control) deleteFromWebDAV(ctx context.Context, cfg storedRemoteBackupConfig, fileName string) bool {
	targetURL := strings.TrimRight(cfg.WebDAVURL, "/") + "/" + url.PathEscape(fileName)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, targetURL, nil)
	if err != nil {
		return false
	}
	if cfg.WebDAVUsername != "" || cfg.WebDAVPassword != "" {
		req.SetBasicAuth(cfg.WebDAVUsername, cfg.WebDAVPassword)
	}
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300 || resp.StatusCode == 404
}

func hmacSHA256Bytes(key []byte, msg string) []byte {
	m := hmac.New(sha256.New, key)
	_, _ = m.Write([]byte(msg))
	return m.Sum(nil)
}

func signS3RequestV4(req *http.Request, payloadHash, accessKey, secretKey, region string, nowUTC time.Time) {
	amzDate := nowUTC.UTC().Format("20060102T150405Z")
	dateStamp := nowUTC.UTC().Format("20060102")
	req.Header.Set("x-amz-date", amzDate)
	req.Header.Set("x-amz-content-sha256", payloadHash)
	host := req.URL.Host
	req.Header.Set("Host", host)

	canonicalURI := req.URL.EscapedPath()
	if canonicalURI == "" {
		canonicalURI = "/"
	}
	canonicalHeaders := fmt.Sprintf("host:%s\nx-amz-content-sha256:%s\nx-amz-date:%s\n", host, payloadHash, amzDate)
	signedHeaders := "host;x-amz-content-sha256;x-amz-date"
	canonicalRequest := strings.Join([]string{
		req.Method,
		canonicalURI,
		req.URL.RawQuery,
		canonicalHeaders,
		signedHeaders,
		payloadHash,
	}, "\n")
	crHash := sha256.Sum256([]byte(canonicalRequest))
	credentialScope := fmt.Sprintf("%s/%s/s3/aws4_request", dateStamp, region)
	stringToSign := strings.Join([]string{
		"AWS4-HMAC-SHA256",
		amzDate,
		credentialScope,
		hex.EncodeToString(crHash[:]),
	}, "\n")
	kDate := hmacSHA256Bytes([]byte("AWS4"+secretKey), dateStamp)
	kRegion := hmacSHA256Bytes(kDate, region)
	kService := hmacSHA256Bytes(kRegion, "s3")
	kSigning := hmacSHA256Bytes(kService, "aws4_request")
	sig := hex.EncodeToString(hmacSHA256Bytes(kSigning, stringToSign))
	req.Header.Set("Authorization", fmt.Sprintf("AWS4-HMAC-SHA256 Credential=%s/%s, SignedHeaders=%s, Signature=%s", accessKey, credentialScope, signedHeaders, sig))
}

func s3ObjectURL(cfg storedRemoteBackupConfig, fileName string) string {
	endpoint := strings.TrimRight(cfg.S3Endpoint, "/")
	key := cfg.S3Prefix + fileName
	parts := strings.Split(key, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return endpoint + "/" + url.PathEscape(cfg.S3Bucket) + "/" + strings.Join(parts, "/")
}

func (c *Control) pushArchiveToS3(ctx context.Context, cfg storedRemoteBackupConfig, fileName, payloadHash string, archive []byte) (string, error) {
	targetURL := s3ObjectURL(cfg, fileName)
	req, err := http.NewRequestWithContext(ctx, http.MethodPut, targetURL, bytes.NewReader(archive))
	if err != nil {
		return targetURL, err
	}
	req.Header.Set("Content-Type", "application/gzip")
	signS3RequestV4(req, payloadHash, cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Region, time.Now().UTC())
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return targetURL, err
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return targetURL, fmt.Errorf("S3/R2 返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	return targetURL, nil
}

func (c *Control) deleteFromS3(ctx context.Context, cfg storedRemoteBackupConfig, fileName string) bool {
	targetURL := s3ObjectURL(cfg, fileName)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, targetURL, nil)
	if err != nil {
		return false
	}
	emptyHash := sha256.Sum256(nil)
	signS3RequestV4(req, hex.EncodeToString(emptyHash[:]), cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Region, time.Now().UTC())
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
	resp.Body.Close()
	return resp.StatusCode >= 200 && resp.StatusCode < 300 || resp.StatusCode == 404
}

func (c *Control) executeRemoteBackupPush(snapshotName string) (M, error) {
	var cfg storedRemoteBackupConfig
	var notifCfg alertWebhookConfig
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		cfg = loadRemoteBackupConfigTx(d, c.Vault)
		notifCfg, _ = c.effectiveAlertWebhookConfig(d)
	})
	if !cfg.Enabled || cfg.Provider == "none" {
		fail("REMOTE_BACKUP_DISABLED", "尚未启用异地容灾备份目标", 409)
	}
	if snapshotName == "" {
		for _, item := range listControllerBackups(c.Settings.backupDir(), c.Vault) {
			if !boolean(item["incomplete"]) {
				snapshotName = str(item["name"])
				break
			}
		}
		if snapshotName == "" {
			fail("NOT_FOUND", "当前没有完整的本地备份快照可推送，请先创建备份", 404)
		}
	} else if !match(backupSnapshotName, snapshotName) {
		fail("INVALID_REQUEST", "备份快照名称格式无效", 422)
	}

	archive, sumHex, version := c.buildBackupArchiveBuffer(snapshotName)
	fileName := snapshotName + ".tar.gz"
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var targetLabel string
	var pushErr error
	switch cfg.Provider {
	case "telegram":
		var docURL, chatID string
		if cfg.UseNotificationTelegram {
			u, ok := telegramDocumentURLFromSendURL(notifCfg.URL)
			if !ok || strings.TrimSpace(notifCfg.ChatID) == "" {
				pushErr = fmt.Errorf("未找到可用的 Telegram 通知通道配置")
			} else {
				docURL, chatID = u, notifCfg.ChatID
			}
		} else {
			docURL = "https://api.telegram.org/bot" + cfg.TelegramToken + "/sendDocument"
			chatID = cfg.TelegramChatID
		}
		targetLabel = "Telegram Chat " + chatID
		if pushErr == nil {
			pushErr = c.pushArchiveToTelegram(ctx, docURL, chatID, snapshotName, version, sumHex, archive)
		}
	case "webdav":
		targetLabel, pushErr = c.pushArchiveToWebDAV(ctx, cfg, fileName, archive)
	case "s3":
		targetLabel, pushErr = c.pushArchiveToS3(ctx, cfg, fileName, sumHex, archive)
	default:
		pushErr = fmt.Errorf("不支持的异地备份目标: %s", cfg.Provider)
	}

	syncedAt := now()
	var prunedFiles []string
	scopeKey := remoteBackupPushedMetaKey + ":" + digest([]string{cfg.Provider, cfg.WebDAVURL, cfg.S3Endpoint, cfg.S3Bucket, cfg.S3Prefix})[:16]
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cur := loadRemoteBackupConfigTx(d, c.Vault)
		cur.LastSyncAt = syncedAt
		cur.LastSyncSnapshot = snapshotName
		if pushErr != nil {
			safeErr := sanitizeExternalError(pushErr)
			cur.LastSyncStatus = "failed"
			cur.LastSyncError = safeErr
			putMeta(d, remoteBackupConfigMetaKey, "enc:"+c.Vault.Encrypt(cur))
			alert(d, "controller-backup:remote", "异地容灾备份推送失败", fmt.Sprintf("推送快照 %s 至 %s 失败：%s", snapshotName, strings.ToUpper(cfg.Provider), safeErr), "high", nil)
			return
		}
		cur.LastSyncStatus = "ok"
		cur.LastSyncError = ""
		putMeta(d, remoteBackupConfigMetaKey, "enc:"+c.Vault.Encrypt(cur))
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key='controller-backup:remote'")

		if (cfg.Provider == "webdav" || cfg.Provider == "s3") && cfg.KeepRemote > 0 {
			var pushed []string
			raw := str(d.Value("SELECT value FROM meta WHERE key=?", scopeKey))
			if raw == "" {
				raw = str(d.Value("SELECT value FROM meta WHERE key=?", remoteBackupPushedMetaKey))
			}
			if raw != "" {
				_ = Attempt(func() { decode([]byte(raw), &pushed) })
			}
			filtered := []string{fileName}
			for _, old := range pushed {
				if old != fileName {
					filtered = append(filtered, old)
				}
			}
			if len(filtered) > cfg.KeepRemote {
				prunedFiles = append(prunedFiles, filtered[cfg.KeepRemote:]...)
			}
			putMeta(d, scopeKey, string(canonical(filtered)))
		}
	})
	if len(prunedFiles) > 0 {
		deleted := map[string]bool{}
		for _, oldFile := range prunedFiles {
			if cfg.Provider == "webdav" {
				if c.deleteFromWebDAV(ctx, cfg, oldFile) {
					deleted[oldFile] = true
				}
			} else if cfg.Provider == "s3" {
				if c.deleteFromS3(ctx, cfg, oldFile) {
					deleted[oldFile] = true
				}
			}
		}
		if len(deleted) > 0 {
			_ = Attempt(func() {
				transaction(c.Settings.ControlDB, true, func(d *DB) {
					var pushed []string
					if raw := str(d.Value("SELECT value FROM meta WHERE key=?", scopeKey)); raw != "" {
						_ = Attempt(func() { decode([]byte(raw), &pushed) })
					}
					kept := make([]string, 0, len(pushed))
					for _, f := range pushed {
						if !deleted[f] {
							kept = append(kept, f)
						}
					}
					putMeta(d, scopeKey, string(canonical(kept)))
				})
			})
		}
	}

	if pushErr != nil {
		return nil, fmt.Errorf("%s", sanitizeExternalError(pushErr))
	}
	res := M{
		"synced":        true,
		"provider":      cfg.Provider,
		"snapshot":      snapshotName,
		"size_bytes":    int64(len(archive)),
		"remote_target": targetLabel,
		"message":       fmt.Sprintf("已将加密快照 %s（%s）成功推送至 %s", snapshotName, formatHumanBytes(int64(len(archive))), strings.ToUpper(cfg.Provider)),
		"synced_at":     syncedAt,
	}
	// If pushed to S3/WebDAV (not already Telegram document), send Telegram ops summary when enabled.
	if cfg.Provider != "telegram" {
		plain := fmt.Sprintf("快照 %s (%s) 已同步至 %s", snapshotName, formatHumanBytes(int64(len(archive))), strings.ToUpper(cfg.Provider))
		htmlMsg := fmt.Sprintf("• 快照：<code>%s</code> (%s)\n• 异地目标：%s", html.EscapeString(snapshotName), html.EscapeString(formatHumanBytes(int64(len(archive)))), html.EscapeString(strings.ToUpper(cfg.Provider)))
		c.notifyOpsEventAsync("backups", "🗄 主控异地容灾备份完成", htmlMsg, plain)
	}
	return res, nil
}

func (c *Control) SyncRemoteBackup(actor, key string, req RemoteBackupSyncInput) M {
	path := "/system/backup/remote/sync"
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, req)
		})
		if out != nil {
			return
		}
		res, err := c.executeRemoteBackupPush(strings.TrimSpace(req.Snapshot))
		if err != nil {
			fail("REMOTE_BACKUP_FAILED", "异地备份推送失败："+err.Error(), 502)
		}
		out = res
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, req); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, req, out, 200, false)
			audit(d, actor, "sync_remote_backup", "controller", str(out["message"]))
		})
	})
	return out
}

var remoteBackupPushRunning atomic.Bool

func (c *Control) pushBackupToRemoteAsync(snapshotName string) {
	var shouldPush bool
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cfg := loadRemoteBackupConfigTx(d, c.Vault)
			shouldPush = cfg.Enabled && cfg.AutoPush && cfg.Provider != "none"
		})
	})
	if !shouldPush {
		return
	}
	if !remoteBackupPushRunning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer remoteBackupPushRunning.Store(false)
		defer recoverRuntimePanic("remote_backup_async")
		_ = Attempt(func() {
			_, _ = c.executeRemoteBackupPush(snapshotName)
		})
	}()
}
