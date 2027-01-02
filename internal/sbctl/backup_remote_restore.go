package sbctl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

type RemoteBackupSnapshotItem struct {
	Name       string `json:"name"`
	FileName   string `json:"file_name"`
	SizeBytes  int64  `json:"size_bytes"`
	ModifiedAt string `json:"modified_at,omitempty"`
}

type RemoteBackupPullInput struct {
	FileName string `json:"file_name"`
	Verify   bool   `json:"verify,omitempty"`
}

type s3ListBucketResult struct {
	Contents []struct {
		Key          string `xml:"Key"`
		LastModified string `xml:"LastModified"`
		Size         int64  `xml:"Size"`
	} `xml:"Contents"`
}

type davMultistatus struct {
	Responses []struct {
		Href     string `xml:"href"`
		Propstat []struct {
			Prop struct {
				ContentLength int64  `xml:"getcontentlength"`
				LastModified  string `xml:"getlastmodified"`
			} `xml:"prop"`
		} `xml:"propstat"`
	} `xml:"response"`
}

func (c *Control) listS3Backups(ctx context.Context, cfg storedRemoteBackupConfig) ([]RemoteBackupSnapshotItem, error) {
	endpoint := strings.TrimRight(cfg.S3Endpoint, "/")
	q := url.Values{}
	q.Set("list-type", "2")
	if cfg.S3Prefix != "" {
		q.Set("prefix", cfg.S3Prefix)
	}
	targetURL := endpoint + "/" + url.PathEscape(cfg.S3Bucket) + "?" + q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	emptyHash := sha256.Sum256(nil)
	signS3RequestV4(req, hex.EncodeToString(emptyHash[:]), cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Region, time.Now().UTC())
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("S3 列举对象返回 HTTP %d", resp.StatusCode)
	}
	var parsed s3ListBucketResult
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 S3 列表 XML 失败: %w", err)
	}
	items := make([]RemoteBackupSnapshotItem, 0)
	for _, obj := range parsed.Contents {
		base := path.Base(obj.Key)
		if !strings.HasSuffix(base, ".tar.gz") {
			continue
		}
		name := strings.TrimSuffix(base, ".tar.gz")
		items = append(items, RemoteBackupSnapshotItem{
			Name:       name,
			FileName:   base,
			SizeBytes:  obj.Size,
			ModifiedAt: obj.LastModified,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].FileName > items[j].FileName })
	return items, nil
}

func (c *Control) listWebDAVBackups(ctx context.Context, cfg storedRemoteBackupConfig) ([]RemoteBackupSnapshotItem, error) {
	targetURL := strings.TrimRight(cfg.WebDAVURL, "/") + "/"
	req, err := http.NewRequestWithContext(ctx, "PROPFIND", targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Depth", "1")
	if cfg.WebDAVUsername != "" || cfg.WebDAVPassword != "" {
		req.SetBasicAuth(cfg.WebDAVUsername, cfg.WebDAVPassword)
	}
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("WebDAV PROPFIND 返回 HTTP %d", resp.StatusCode)
	}
	var parsed davMultistatus
	if err := xml.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("解析 WebDAV 目录失败: %w", err)
	}
	items := make([]RemoteBackupSnapshotItem, 0)
	for _, r := range parsed.Responses {
		decoded, _ := url.PathUnescape(strings.TrimRight(r.Href, "/"))
		base := path.Base(decoded)
		if !strings.HasSuffix(base, ".tar.gz") {
			continue
		}
		var size int64
		var mod string
		if len(r.Propstat) > 0 {
			size = r.Propstat[0].Prop.ContentLength
			mod = r.Propstat[0].Prop.LastModified
		}
		items = append(items, RemoteBackupSnapshotItem{
			Name:       strings.TrimSuffix(base, ".tar.gz"),
			FileName:   base,
			SizeBytes:  size,
			ModifiedAt: mod,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i].FileName > items[j].FileName })
	return items, nil
}

func (c *Control) ListRemoteBackupSnapshots() M {
	var cfg storedRemoteBackupConfig
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		cfg = loadRemoteBackupConfigTx(d, c.Vault)
	})
	if !cfg.Enabled || cfg.Provider == "none" {
		return M{"provider": cfg.Provider, "supported": false, "items": []RemoteBackupSnapshotItem{}, "message": "未启用异地远端备份"}
	}
	if cfg.Provider == "telegram" {
		return M{"provider": "telegram", "supported": false, "items": []RemoteBackupSnapshotItem{}, "message": "Telegram 通道仅支持推送归档，请在 Telegram 对话中下载历史快照"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var items []RemoteBackupSnapshotItem
	var err error
	switch cfg.Provider {
	case "s3":
		items, err = c.listS3Backups(ctx, cfg)
	case "webdav":
		items, err = c.listWebDAVBackups(ctx, cfg)
	default:
		fail("INVALID_REQUEST", "不支持的远端备份提供商", 422)
	}
	if err != nil {
		fail("REMOTE_BACKUP_FAILED", "拉取远端快照清单失败："+sanitizeExternalError(err), 502)
	}
	if items == nil {
		items = []RemoteBackupSnapshotItem{}
	}
	return M{"provider": cfg.Provider, "supported": true, "items": items}
}

func (c *Control) downloadRemoteArchiveToFile(ctx context.Context, cfg storedRemoteBackupConfig, fileName, tmpPath string) (int64, error) {
	var targetURL string
	var req *http.Request
	var err error
	switch cfg.Provider {
	case "s3":
		targetURL = s3ObjectURL(cfg, fileName)
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return 0, err
		}
		emptyHash := sha256.Sum256(nil)
		signS3RequestV4(req, hex.EncodeToString(emptyHash[:]), cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Region, time.Now().UTC())
	case "webdav":
		targetURL = strings.TrimRight(cfg.WebDAVURL, "/") + "/" + url.PathEscape(fileName)
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return 0, err
		}
		if cfg.WebDAVUsername != "" || cfg.WebDAVPassword != "" {
			req.SetBasicAuth(cfg.WebDAVUsername, cfg.WebDAVPassword)
		}
	default:
		return 0, fmt.Errorf("提供商 %s 不支持在线拉回", cfg.Provider)
	}
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, fmt.Errorf("远端下载返回 HTTP %d", resp.StatusCode)
	}
	const maxPullBytes = 512 * 1024 * 1024
	f, err := os.OpenFile(tmpPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		return 0, err
	}
	written, copyErr := io.Copy(f, io.LimitReader(resp.Body, maxPullBytes+1))
	closeErr := f.Close()
	if copyErr != nil {
		return 0, copyErr
	}
	if closeErr != nil {
		return 0, closeErr
	}
	if written > maxPullBytes {
		return 0, fmt.Errorf("远端备份归档超过 512 MiB 上限")
	}
	return written, nil
}

func safeExtractTarGzReaderToDir(r io.Reader, destDir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return fmt.Errorf("无效的 gzip 归档: %w", err)
	}
	defer gz.Close()
	const (
		maxTotalExtractBytes = 1024 * 1024 * 1024 // 1 GiB uncompressed budget
		maxFileBytes         = 512 * 1024 * 1024
		maxArchiveEntries    = 32
	)
	limitedGZ := io.LimitReader(gz, maxTotalExtractBytes+1)
	tr := tar.NewReader(limitedGZ)
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return err
	}
	cleanRoot := filepath.Clean(destDir) + string(os.PathSeparator)
	allowed := map[string]bool{
		"manifest.enc": true,
		"control.db":   true,
		"traffic.db":   true,
	}
	extracted := map[string]bool{}
	var entries int
	var totalBytes int64
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar 归档失败: %w", err)
		}
		entries++
		if entries > maxArchiveEntries {
			return fmt.Errorf("归档条目数量超过安全上限")
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		if hdr.Typeflag != tar.TypeReg {
			return fmt.Errorf("归档包含非法非普通文件条目: %s", hdr.Name)
		}
		// Strip top-level snapshot directory if present so files land directly inside destDir.
		rel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(hdr.Name)), "./")
		if strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") {
			return fmt.Errorf("归档包含非法路径: %s", hdr.Name)
		}
		if parts := strings.SplitN(rel, "/", 2); len(parts) == 2 && parts[1] != "" {
			rel = parts[1]
		}
		if strings.Contains(rel, "/") || !allowed[rel] {
			return fmt.Errorf("归档包含未授权文件: %s", rel)
		}
		if extracted[rel] {
			return fmt.Errorf("归档包含重复文件: %s", rel)
		}
		target := filepath.Join(destDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(filepath.Clean(target), cleanRoot) {
			return fmt.Errorf("归档路径越界: %s", hdr.Name)
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			return err
		}
		n, copyErr := io.Copy(f, io.LimitReader(tr, maxFileBytes+1))
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		if n > maxFileBytes {
			return fmt.Errorf("归档单文件超过 512 MiB 上限: %s", rel)
		}
		totalBytes += n
		if totalBytes > maxTotalExtractBytes {
			return fmt.Errorf("归档解压总大小超过 1 GiB 上限")
		}
		extracted[rel] = true
	}
	for reqFile := range allowed {
		if !extracted[reqFile] {
			return fmt.Errorf("拉回快照缺少必需文件 %s，无法作为合法恢复点", reqFile)
		}
	}
	return nil
}

func safeExtractTarGzToDir(archive []byte, destDir string) error {
	return safeExtractTarGzReaderToDir(bytes.NewReader(archive), destDir)
}

func (c *Control) PullRemoteBackupSnapshot(actor, key string, req RemoteBackupPullInput) M {
	fileName := strings.TrimSpace(req.FileName)
	if fileName == "" || strings.ContainsAny(fileName, "/\\ \t\r\n") || !strings.HasSuffix(fileName, ".tar.gz") {
		fail("INVALID_REQUEST", "远端快照文件名无效（必须为合法 .tar.gz 文件名）", 422)
	}
	snapName := strings.TrimSuffix(fileName, ".tar.gz")
	if !match(backupSnapshotName, snapName) || filepath.Base(snapName) != snapName {
		fail("INVALID_REQUEST", "快照名称格式无效", 422)
	}
	path := "/system/backup/remote/pull"
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		var cfg storedRemoteBackupConfig
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, req)
			if out == nil {
				cfg = loadRemoteBackupConfigTx(d, c.Vault)
			}
		})
		if out != nil {
			return
		}
		if !cfg.Enabled || (cfg.Provider != "s3" && cfg.Provider != "webdav") {
			fail("INVALID_REQUEST", "仅 S3 与 WebDAV 远端备份支持在线拉回", 422)
		}
		parent, err := filepath.Abs(c.Settings.backupDir())
		check(err)
		check(os.MkdirAll(parent, 0700))

		destDir := filepath.Join(parent, snapName)
		if _, err := os.Lstat(destDir); err == nil {
			fail("BACKUP_EXISTS", "本地已存在同名备份快照，为防止覆盖受保护恢复点已拒绝覆写", 409)
		}

		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
		defer cancel()
		tmpTar := filepath.Join(parent, ".pull-"+hex.EncodeToString(random(6))+".tar.gz")
		defer func() { _ = os.Remove(tmpTar) }()
		sizeBytes, err := c.downloadRemoteArchiveToFile(ctx, cfg, fileName, tmpTar)
		if err != nil {
			fail("REMOTE_BACKUP_FAILED", "拉回远端快照失败："+sanitizeExternalError(err), 502)
		}
		stageDir := filepath.Join(parent, ".pull-stage-"+hex.EncodeToString(random(6)))
		defer func() { _ = os.RemoveAll(stageDir) }()

		tf, err := os.Open(tmpTar)
		if err != nil {
			fail("IO_ERROR", "无法读取已下载的远端归档", 500)
		}
		extractErr := safeExtractTarGzReaderToDir(tf, stageDir)
		_ = tf.Close()
		if extractErr != nil {
			fail("REMOTE_BACKUP_INVALID", "校验或解压远端快照失败："+extractErr.Error(), 422)
		}
		var manifest backupManifest
		if err := Attempt(func() { manifest, _ = readBackupManifest(stageDir, c.Vault) }); err != nil {
			fail("REMOTE_BACKUP_INVALID", "拉回快照的 manifest.enc 无法使用当前主密钥解密或格式无效", 422)
		}
		if _, incomplete := backupFileStatus(stageDir, manifest); incomplete {
			fail("REMOTE_BACKUP_INVALID", "拉回快照不完整或格式无效，已丢弃", 422)
		}
		// Compute actual SHA-256 and validate SQLite + Vault readability BEFORE moving into backups/.
		for _, dbName := range []string{"control.db", "traffic.db"} {
			dbPath := filepath.Join(stageDir, dbName)
			expected := strings.TrimSpace(manifest.Files[dbName])
			if expected == "" || backupDigest(dbPath, io.Discard) != expected {
				fail("REMOTE_BACKUP_INVALID", "拉回快照 "+dbName+" 的 SHA-256 哈希与加密清单不一致，已丢弃", 422)
			}
			if err := Attempt(func() { validateBackupDB(dbPath, dbName, c.Vault) }); err != nil {
				fail("REMOTE_BACKUP_INVALID", "拉回快照 "+dbName+" 校验失败："+PublicFault(err).Message, 422)
			}
		}

		lock := fileLock(filepath.Join(parent, ".backup.lock"), 15*time.Second)
		func() {
			defer lock()
			if _, err := os.Lstat(destDir); err == nil {
				fail("BACKUP_EXISTS", "本地已存在同名备份快照，为防止覆盖受保护恢复点已拒绝覆写", 409)
			}
			if err := os.Rename(stageDir, destDir); err != nil {
				fail("IO_ERROR", "写入本地备份目录失败："+err.Error(), 500)
			}
			syncBackupDir(parent)
		}()

		out = M{
			"pulled":     true,
			"provider":   cfg.Provider,
			"snapshot":   snapName,
			"directory":  destDir,
			"size_bytes": sizeBytes,
			"verified":   false,
		}
		if req.Verify {
			policy := c.effectiveBackupPolicy()
			verifyRoot := filepath.Join(parent, ".verify-tmp")
			check(os.MkdirAll(verifyRoot, 0700))
			tmpBase, err := os.MkdirTemp(verifyRoot, "sbctl-verify-*")
			check(err)
			defer func() { _ = os.RemoveAll(tmpBase) }()
			var sealed string
			if vErr := Attempt(func() {
				sealed = verifyControllerBackup(destDir, filepath.Join(tmpBase, "restore"), c.Settings.KeyFile)
			}); vErr != nil {
				_ = os.RemoveAll(destDir)
				panic(vErr)
			}
			recorded := recordBackupVerification(parent, snapName, sealed, policy.KeepCount, c.Vault)
			var proof backupVerificationProof
			decode(canonical(c.Vault.Decrypt(sealed)), &proof)
			out["verified"] = true
			out["verification"] = M{
				"snapshot":        snapName,
				"backup_at":       proof.BackupAt,
				"verified_at":     proof.VerifiedAt,
				"duration_millis": proof.DurationMillis,
				"recorded":        recorded,
				"created_new":     false,
			}
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, req); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, req, out, 200, false)
			audit(d, actor, "pull_remote_backup", snapName, fmt.Sprintf("从 %s 拉回备份快照 %s（%s）", strings.ToUpper(cfg.Provider), snapName, formatHumanBytes(sizeBytes)))
		})
	})
	return out
}
