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
		fail("REMOTE_BACKUP_FAILED", "拉取远端快照清单失败："+err.Error(), 502)
	}
	if items == nil {
		items = []RemoteBackupSnapshotItem{}
	}
	return M{"provider": cfg.Provider, "supported": true, "items": items}
}

func (c *Control) downloadRemoteArchive(ctx context.Context, cfg storedRemoteBackupConfig, fileName string) ([]byte, error) {
	var targetURL string
	var req *http.Request
	var err error
	switch cfg.Provider {
	case "s3":
		targetURL = s3ObjectURL(cfg, fileName)
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		emptyHash := sha256.Sum256(nil)
		signS3RequestV4(req, hex.EncodeToString(emptyHash[:]), cfg.S3AccessKey, cfg.S3SecretKey, cfg.S3Region, time.Now().UTC())
	case "webdav":
		targetURL = strings.TrimRight(cfg.WebDAVURL, "/") + "/" + url.PathEscape(fileName)
		req, err = http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
		if err != nil {
			return nil, err
		}
		if cfg.WebDAVUsername != "" || cfg.WebDAVPassword != "" {
			req.SetBasicAuth(cfg.WebDAVUsername, cfg.WebDAVPassword)
		}
	default:
		return nil, fmt.Errorf("提供商 %s 不支持在线拉回", cfg.Provider)
	}
	client := c.remoteHTTPClient()
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("远端下载返回 HTTP %d", resp.StatusCode)
	}
	const maxPullBytes = 512 * 1024 * 1024
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxPullBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxPullBytes {
		return nil, fmt.Errorf("远端备份归档超过 512 MiB 上限")
	}
	return data, nil
}

func safeExtractTarGzToDir(archive []byte, destDir string) error {
	gz, err := gzip.NewReader(bytes.NewReader(archive))
	if err != nil {
		return fmt.Errorf("无效的 gzip 归档: %w", err)
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	if err := os.MkdirAll(destDir, 0700); err != nil {
		return err
	}
	cleanRoot := filepath.Clean(destDir) + string(os.PathSeparator)
	var files int
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("读取 tar 归档失败: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		// Strip top-level snapshot directory if present so files land directly inside destDir.
		rel := strings.TrimPrefix(filepath.ToSlash(filepath.Clean(hdr.Name)), "./")
		if strings.HasPrefix(rel, "/") || strings.Contains(rel, "..") {
			return fmt.Errorf("归档包含非法路径: %s", hdr.Name)
		}
		if parts := strings.SplitN(rel, "/", 2); len(parts) == 2 && parts[1] != "" {
			rel = parts[1]
		}
		target := filepath.Join(destDir, filepath.FromSlash(rel))
		if !strings.HasPrefix(filepath.Clean(target), cleanRoot) {
			return fmt.Errorf("归档路径越界: %s", hdr.Name)
		}
		if err := os.MkdirAll(filepath.Dir(target), 0700); err != nil {
			return err
		}
		f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
		if err != nil {
			return err
		}
		_, copyErr := io.Copy(f, io.LimitReader(tr, 512*1024*1024))
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
		files++
	}
	if files == 0 {
		return fmt.Errorf("归档中未包含有效备份文件")
	}
	if _, err := os.Stat(filepath.Join(destDir, "manifest.json")); err != nil {
		return fmt.Errorf("拉回快照缺少 manifest.json，无法作为合法恢复点")
	}
	return nil
}

func (c *Control) PullRemoteBackupSnapshot(actor, key string, req RemoteBackupPullInput) M {
	fileName := strings.TrimSpace(req.FileName)
	if fileName == "" || strings.ContainsAny(fileName, "/\\ \t\r\n") || !strings.HasSuffix(fileName, ".tar.gz") {
		fail("INVALID_REQUEST", "远端快照文件名无效（必须为合法 .tar.gz 文件名）", 422)
	}
	snapName := strings.TrimSuffix(fileName, ".tar.gz")
	if !match(`^[a-zA-Z0-9._-]{3,120}$`, snapName) {
		fail("INVALID_REQUEST", "快照名称格式无效", 422)
	}
	var cfg storedRemoteBackupConfig
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		cfg = loadRemoteBackupConfigTx(d, c.Vault)
	})
	if !cfg.Enabled || (cfg.Provider != "s3" && cfg.Provider != "webdav") {
		fail("INVALID_REQUEST", "仅 S3 与 WebDAV 远端备份支持在线拉回", 422)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	archive, err := c.downloadRemoteArchive(ctx, cfg, fileName)
	if err != nil {
		fail("REMOTE_BACKUP_FAILED", "拉回远端快照失败："+err.Error(), 502)
	}
	destDir := filepath.Join(c.Settings.BackupDir, snapName)
	stageDir := destDir + ".pull-" + hex.EncodeToString(random(4))
	if err := safeExtractTarGzToDir(archive, stageDir); err != nil {
		_ = os.RemoveAll(stageDir)
		fail("REMOTE_BACKUP_INVALID", "校验或解压远端快照失败："+err.Error(), 422)
	}
	_ = os.RemoveAll(destDir)
	if err := os.Rename(stageDir, destDir); err != nil {
		_ = os.RemoveAll(stageDir)
		fail("IO_ERROR", "写入本地备份目录失败："+err.Error(), 500)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		audit(d, actor, "pull_remote_backup", snapName, fmt.Sprintf("从 %s 拉回备份快照 %s（%s）", strings.ToUpper(cfg.Provider), snapName, formatHumanBytes(int64(len(archive)))))
	})
	out := M{
		"pulled":     true,
		"provider":   cfg.Provider,
		"snapshot":   snapName,
		"directory":  destDir,
		"size_bytes": int64(len(archive)),
		"verified":   false,
	}
	if req.Verify {
		verifyRes := c.VerifyBackup(actor, key+"-verify", BackupVerifyInput{Snapshot: snapName, CreateFresh: false})
		out["verified"] = true
		out["verification"] = verifyRes
	}
	return out
}
