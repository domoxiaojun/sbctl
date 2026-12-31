package sbctl

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	upgradePolicyMetaKey    = "controller-upgrade-policy"
	defaultGitHubReleaseAPI = "https://api.github.com/repos/domoxiaojun/sbctl/releases?per_page=8"
	releaseCacheTTL         = 6 * time.Hour
)

var (
	pinnedControllerImageRE = regexp.MustCompile(`ghcr\.io/domoxiaojun/sbctl@sha256:[a-f0-9]{64}`)
	pinnedAgentImageRE      = regexp.MustCompile(`ghcr\.io/domoxiaojun/sing-box@sha256:[a-f0-9]{64}`)
	stableSemverRE          = regexp.MustCompile(`^v?(\d+)\.(\d+)\.(\d+)$`)
)

type storedUpgradePolicy struct {
	Enabled            bool   `json:"enabled"`
	CheckIntervalHours int    `json:"check_interval_hours"`
	AutoVerifyBackup   bool   `json:"auto_verify_backup"`
	LastUpgradeAt      string `json:"last_upgrade_at,omitempty"`
	LastUpgradeTarget  string `json:"last_upgrade_target,omitempty"`
	LastUpgradeStatus  string `json:"last_upgrade_status,omitempty"`
	LastUpgradeError   string `json:"last_upgrade_error,omitempty"`
}

type UpgradePolicyInput struct {
	Enabled            bool `json:"enabled"`
	CheckIntervalHours int  `json:"check_interval_hours"`
	AutoVerifyBackup   bool `json:"auto_verify_backup"`
}

func (u *UpgradePolicyInput) Validate() {
	if u.CheckIntervalHours != 6 && u.CheckIntervalHours != 12 && u.CheckIntervalHours != 24 && u.CheckIntervalHours != 168 {
		fail("INVALID_REQUEST", "检查间隔仅支持 6、12、24 或 168 小时", 422)
	}
}

type TriggerUpgradeInput struct {
	TargetImage   string `json:"target_image,omitempty"`
	TargetVersion string `json:"target_version,omitempty"`
	VerifyBackup  *bool  `json:"verify_backup,omitempty"`
}

type cachedReleaseInfo struct {
	fetchedAt       time.Time
	latestVersion   string
	releaseURL      string
	publishedAt     string
	controllerImage string
	agentImage      string
	fetchError      string
}

var releaseCache = struct {
	sync.Mutex
	byURL map[string]cachedReleaseInfo
}{byURL: map[string]cachedReleaseInfo{}}

func parseSemverTuple(raw string) ([3]int, bool) {
	m := stableSemverRE.FindStringSubmatch(strings.TrimSpace(raw))
	if m == nil {
		return [3]int{}, false
	}
	a, _ := strconv.Atoi(m[1])
	b, _ := strconv.Atoi(m[2])
	c, _ := strconv.Atoi(m[3])
	return [3]int{a, b, c}, true
}

func semverNewer(candidate, current string) bool {
	a, okA := parseSemverTuple(candidate)
	b, okB := parseSemverTuple(current)
	if !okA || !okB {
		return false
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

func defaultUpgradePolicy() storedUpgradePolicy {
	return storedUpgradePolicy{
		Enabled:            false,
		CheckIntervalHours: 24,
		AutoVerifyBackup:   true,
	}
}

func loadUpgradePolicyTx(d *DB) storedUpgradePolicy {
	p := defaultUpgradePolicy()
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", upgradePolicyMetaKey)); raw != "" {
		_ = Attempt(func() { decode([]byte(raw), &p) })
	}
	if p.CheckIntervalHours != 6 && p.CheckIntervalHours != 12 && p.CheckIntervalHours != 24 && p.CheckIntervalHours != 168 {
		p.CheckIntervalHours = 24
	}
	return p
}

func formatUpgradePolicyView(p storedUpgradePolicy) M {
	out := M{
		"enabled":              p.Enabled,
		"check_interval_hours": p.CheckIntervalHours,
		"auto_verify_backup":   p.AutoVerifyBackup,
		"last_upgrade_at":      nil,
	}
	if p.LastUpgradeAt != "" {
		out["last_upgrade_at"] = p.LastUpgradeAt
	}
	if p.LastUpgradeTarget != "" {
		out["last_upgrade_target"] = p.LastUpgradeTarget
	}
	if p.LastUpgradeStatus != "" {
		out["last_upgrade_status"] = p.LastUpgradeStatus
	}
	if p.LastUpgradeError != "" {
		out["last_upgrade_error"] = p.LastUpgradeError
	}
	return out
}

func (c *Control) effectiveUpgradePolicy() storedUpgradePolicy {
	p := defaultUpgradePolicy()
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			p = loadUpgradePolicyTx(d)
		})
	})
	return p
}

func isLoopbackUpdaterURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host == "localhost" {
		return true
	}
	addr, err := netip.ParseAddr(host)
	return err == nil && addr.Unmap().IsLoopback()
}

func (c *Control) updaterConfigured() bool {
	return isLoopbackUpdaterURL(c.Settings.UpdaterURL) && len(strings.TrimSpace(c.Settings.UpdaterSecret)) >= 24
}

func (c *Control) releaseAPIURL() string {
	if strings.TrimSpace(c.Settings.ReleaseAPIURL) != "" {
		return strings.TrimSpace(c.Settings.ReleaseAPIURL)
	}
	return defaultGitHubReleaseAPI
}

func (c *Control) fetchLatestRelease(forceRefresh bool) (cachedReleaseInfo, string) {
	policy := c.effectiveUpgradePolicy()
	ttl := releaseCacheTTL
	if policy.CheckIntervalHours >= 1 && policy.CheckIntervalHours <= 168 {
		ttl = time.Duration(policy.CheckIntervalHours) * time.Hour
	}
	endpoint := c.releaseAPIURL()
	releaseCache.Lock()
	cached, ok := releaseCache.byURL[endpoint]
	releaseCache.Unlock()
	if !forceRefresh && ok && time.Since(cached.fetchedAt) < ttl {
		if cached.fetchError != "" && cached.latestVersion == "" {
			return cached, "unavailable"
		}
		return cached, "cached"
	}

	client := &http.Client{Timeout: 8 * time.Second}
	if c.alertWebhookTransport != nil {
		client.Transport = c.alertWebhookTransport
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		info := cachedReleaseInfo{fetchedAt: time.Now(), fetchError: "版本检查地址配置无效"}
		return info, "unavailable"
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "sbctl/"+Version)
	resp, err := client.Do(req)
	if err != nil {
		info := cached
		info.fetchedAt = time.Now()
		info.fetchError = "暂无法连接 GitHub Releases API（离线环境可忽略）"
		releaseCache.Lock()
		releaseCache.byURL[endpoint] = info
		releaseCache.Unlock()
		return info, "unavailable"
	}
	defer resp.Body.Close()
	rawBody, readErr := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if readErr != nil || resp.StatusCode < 200 || resp.StatusCode >= 300 {
		info := cached
		info.fetchedAt = time.Now()
		info.fetchError = fmt.Sprintf("GitHub Releases 查询返回 HTTP %d", resp.StatusCode)
		releaseCache.Lock()
		releaseCache.byURL[endpoint] = info
		releaseCache.Unlock()
		return info, "unavailable"
	}
	var releases []struct {
		TagName     string `json:"tag_name"`
		HTMLURL     string `json:"html_url"`
		PublishedAt string `json:"published_at"`
		Draft       bool   `json:"draft"`
		Prerelease  bool   `json:"prerelease"`
		Body        string `json:"body"`
	}
	if err := json.Unmarshal(rawBody, &releases); err != nil {
		info := cachedReleaseInfo{fetchedAt: time.Now(), fetchError: "解析 Release 响应失败"}
		return info, "unavailable"
	}
	var best cachedReleaseInfo
	best.fetchedAt = time.Now()
	for _, rel := range releases {
		if rel.Draft || rel.Prerelease {
			continue
		}
		if _, ok := parseSemverTuple(rel.TagName); !ok {
			continue
		}
		if best.latestVersion == "" || semverNewer(rel.TagName, best.latestVersion) {
			best.latestVersion = strings.TrimPrefix(rel.TagName, "v")
			best.releaseURL = rel.HTMLURL
			best.publishedAt = rel.PublishedAt
			best.controllerImage = pinnedControllerImageRE.FindString(rel.Body)
			best.agentImage = pinnedAgentImageRE.FindString(rel.Body)
		}
	}
	releaseCache.Lock()
	releaseCache.byURL[endpoint] = best
	releaseCache.Unlock()
	if best.latestVersion == "" {
		best.fetchError = "未找到已发布的正式版本"
		return best, "unavailable"
	}
	return best, "github"
}

func (c *Control) ReleaseStatus(forceRefresh bool) M {
	info, source := c.fetchLatestRelease(forceRefresh)
	policy := c.effectiveUpgradePolicy()
	var latest, releaseURL, publishedAt, controllerImg, agentImg any
	if info.latestVersion != "" {
		latest = info.latestVersion
	}
	if info.releaseURL != "" {
		releaseURL = info.releaseURL
	}
	if info.publishedAt != "" {
		publishedAt = info.publishedAt
	}
	if info.controllerImage != "" {
		controllerImg = info.controllerImage
	}
	if info.agentImage != "" {
		agentImg = info.agentImage
	}
	out := M{
		"current_version":    Version,
		"latest_version":     latest,
		"update_available":   info.latestVersion != "" && semverNewer(info.latestVersion, Version),
		"release_url":        releaseURL,
		"published_at":       publishedAt,
		"controller_image":   controllerImg,
		"agent_image":        agentImg,
		"checked_at":         info.fetchedAt.UTC().Format(time.RFC3339),
		"source":             source,
		"updater_configured": c.updaterConfigured(),
		"policy":             formatUpgradePolicyView(policy),
	}
	if info.fetchError != "" {
		out["error"] = info.fetchError
	}
	return out
}

func (c *Control) UpdateUpgradePolicy(actor, key string, req UpgradePolicyInput) M {
	req.Validate()
	path := "/system/upgrade/policy"
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			return
		}
		cur := loadUpgradePolicyTx(d)
		cur.Enabled = req.Enabled
		cur.CheckIntervalHours = req.CheckIntervalHours
		cur.AutoVerifyBackup = req.AutoVerifyBackup
		putMeta(d, upgradePolicyMetaKey, string(canonical(cur)))
		out = formatUpgradePolicyView(cur)
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "update_upgrade_policy", "controller", fmt.Sprintf("更新自动升级策略（自动升级=%v，检查周期=%dh，升级前校验备份=%v）", req.Enabled, req.CheckIntervalHours, req.AutoVerifyBackup))
	})
	return out
}

func signUpdaterPayload(secret, ts string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (c *Control) TriggerUpgrade(actor, key string, req TriggerUpgradeInput) M {
	path := "/system/upgrade"
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, req)
		})
		if out != nil {
			return
		}
		if !c.updaterConfigured() {
			fail("UPDATER_NOT_CONFIGURED", "尚未配置本地自动更新服务（SBCTL_UPDATER_URL / SBCTL_UPDATER_SECRET），请按升级助手部署隔离更新守护进程后使用一键升级", 409)
		}
		targetImg := strings.TrimSpace(req.TargetImage)
		targetVer := strings.TrimPrefix(strings.TrimSpace(req.TargetVersion), "v")
		if targetImg == "" {
			info, _ := c.fetchLatestRelease(true)
			if info.controllerImage == "" {
				fail("RELEASE_UNAVAILABLE", "未能获取到官方固定镜像摘要，请稍后重试或手动指定完整 ghcr.io 摘要", 409)
			}
			targetImg = info.controllerImage
			if targetVer == "" {
				targetVer = info.latestVersion
			}
		}
		if !pinnedControllerImageRE.MatchString(targetImg) || len(targetImg) != len("ghcr.io/domoxiaojun/sbctl@sha256:")+64 {
			fail("INVALID_REQUEST", "目标镜像必须为完整的官方固定摘要（ghcr.io/domoxiaojun/sbctl@sha256:...）", 422)
		}
		if targetVer == "" {
			targetVer = "pinned"
		}

		policy := c.effectiveUpgradePolicy()
		doVerify := policy.AutoVerifyBackup
		if req.VerifyBackup != nil {
			doVerify = *req.VerifyBackup
		}
		backupKeep := c.effectiveBackupPolicy().KeepCount
		parent, err := filepath.Abs(c.Settings.backupDir())
		check(err)

		// Probe updater /healthz before creating a full controller backup to avoid
		// repeatedly generating backups when the updater daemon is offline.
		healthCtx, healthCancel := context.WithTimeout(context.Background(), 5*time.Second)
		healthReq, hErr := http.NewRequestWithContext(healthCtx, http.MethodGet, strings.TrimRight(c.Settings.UpdaterURL, "/")+"/healthz", nil)
		check(hErr)
		healthClient := &http.Client{Timeout: 5 * time.Second}
		healthResp, healthErr := healthClient.Do(healthReq)
		healthCancel()
		if healthErr != nil {
			fail("UPDATER_UNREACHABLE", "无法连接本地自动更新服务（/healthz 探测失败），已中止升级并跳过冗余备份", 502)
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(healthResp.Body, 1024))
		healthResp.Body.Close()
		if healthResp.StatusCode < 200 || healthResp.StatusCode >= 300 {
			fail("UPDATER_UNREACHABLE", fmt.Sprintf("本地自动更新服务健康检查异常（HTTP %d）", healthResp.StatusCode), 502)
		}

		backupDir := controllerBackup(c.Settings, parent, backupKeep)
		snapshotName := filepath.Base(backupDir)
		verified := false
		if doVerify {
			vRes := c.VerifyBackup(actor, "pre-upgrade-verify-"+hash([]byte(key+":"+snapshotName))[:24], BackupVerifyInput{Snapshot: snapshotName})
			verified = boolean(vRes["recorded"]) || str(vRes["verified_at"]) != ""
		}

		payload := canonical(M{
			"target_image":    targetImg,
			"target_version":  targetVer,
			"backup_snapshot": snapshotName,
			"requested_by":    actor,
		})
		ts := strconv.FormatInt(time.Now().UTC().Unix(), 10)
		sig := signUpdaterPayload(strings.TrimSpace(c.Settings.UpdaterSecret), ts, payload)
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(c.Settings.UpdaterURL, "/")+"/upgrade", bytes.NewReader(payload))
		check(err)
		httpReq.Header.Set("Content-Type", "application/json")
		httpReq.Header.Set("X-Sbctl-Updater-Timestamp", ts)
		httpReq.Header.Set("X-Sbctl-Updater-Signature", sig)

		client := &http.Client{Timeout: 15 * time.Second}
		resp, err := client.Do(httpReq)
		if err != nil {
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				cur := loadUpgradePolicyTx(d)
				cur.LastUpgradeAt = now()
				cur.LastUpgradeTarget = targetVer
				cur.LastUpgradeStatus = "failed"
				cur.LastUpgradeError = "无法连接本地更新守护进程: " + err.Error()
				putMeta(d, upgradePolicyMetaKey, string(canonical(cur)))
			})
			fail("UPDATER_UNREACHABLE", "无法连接本地自动更新服务，已保留升级前备份 "+snapshotName, 502)
		}
		defer resp.Body.Close()
		respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 8192))
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			errMsg := fmt.Sprintf("更新守护进程拒绝或返回 HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				cur := loadUpgradePolicyTx(d)
				cur.LastUpgradeAt = now()
				cur.LastUpgradeTarget = targetVer
				cur.LastUpgradeStatus = "failed"
				cur.LastUpgradeError = errMsg
				putMeta(d, upgradePolicyMetaKey, string(canonical(cur)))
			})
			fail("UPDATER_REJECTED", errMsg, 409)
		}

		startedAt := now()
		out = M{
			"accepted":        true,
			"target_image":    targetImg,
			"target_version":  targetVer,
			"backup_snapshot": snapshotName,
			"verified":        verified,
			"message":         fmt.Sprintf("已创建升级前备份 %s 并触发自动升级至 %s（如健康检查失败将自动回滚）", snapshotName, targetVer),
			"started_at":      startedAt,
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, req); replayed != nil {
				out = replayed
				return
			}
			cur := loadUpgradePolicyTx(d)
			cur.LastUpgradeAt = startedAt
			cur.LastUpgradeTarget = targetVer
			cur.LastUpgradeStatus = "accepted"
			cur.LastUpgradeError = ""
			putMeta(d, upgradePolicyMetaKey, string(canonical(cur)))
			c.remember(d, actor, key, path, req, out, 200, false)
			audit(d, actor, "trigger_controller_upgrade", "controller", fmt.Sprintf("触发自动升级至 %s（备份 %s，隔离校验=%v）", targetVer, snapshotName, verified))
		})
		c.notifyOpsEventAsync(
			"upgrades",
			fmt.Sprintf("🚀 主控已触发自动升级至 v%s", targetVer),
			fmt.Sprintf("• 目标版本：<code>v%s</code>\n• 升级前备份：<code>%s</code>（隔离校验=%v）\n• 状态：已下发更新守护进程，健康检查失败将自动回滚", html.EscapeString(targetVer), html.EscapeString(snapshotName), verified),
			fmt.Sprintf("主控已触发升级至 v%s，升级前备份 %s（校验=%v）", targetVer, snapshotName, verified),
		)
	})
	return out
}

func (c *Control) notifyNewReleaseIfNeeded(info cachedReleaseInfo) {
	if info.latestVersion == "" || !semverNewer(info.latestVersion, Version) {
		return
	}
	shouldSend := false
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if str(d.Value("SELECT value FROM meta WHERE key=?", lastReleaseAlertKey)) == info.latestVersion {
				return
			}
			putMeta(d, lastReleaseAlertKey, info.latestVersion)
			shouldSend = true
		})
	})
	if shouldSend {
		c.notifyOpsEventAsync(
			"upgrades",
			fmt.Sprintf("🆕 检测到 sbctl 新版本 v%s", info.latestVersion),
			fmt.Sprintf("• 当前版本：<code>v%s</code> → 最新版：<code>v%s</code>\n• 发布页：%s", html.EscapeString(Version), html.EscapeString(info.latestVersion), html.EscapeString(info.releaseURL)),
			fmt.Sprintf("检测到新版本 v%s（当前 v%s），可前往控制台「系统与安全 → 运行状态」一键升级。", info.latestVersion, Version),
		)
	}
}

func (c *Control) maybeRunScheduledUpgrade() {
	info, _ := c.fetchLatestRelease(false)
	if info.latestVersion == "" || !semverNewer(info.latestVersion, Version) {
		return
	}
	c.notifyNewReleaseIfNeeded(info)
	if !c.updaterConfigured() || info.controllerImage == "" {
		return
	}
	policy := c.effectiveUpgradePolicy()
	if !policy.Enabled {
		return
	}
	if policy.LastUpgradeTarget == info.latestVersion && policy.LastUpgradeStatus == "accepted" {
		return
	}
	if policy.LastUpgradeAt != "" {
		if t, err := time.Parse(time.RFC3339Nano, policy.LastUpgradeAt); err == nil {
			cooldown := time.Hour
			if policy.LastUpgradeTarget == info.latestVersion && policy.LastUpgradeStatus == "failed" {
				cooldown = 6 * time.Hour
			}
			if time.Since(t) < cooldown {
				return
			}
		}
	}
	_ = Attempt(func() {
		key := "auto-upgrade-" + hash([]byte(info.latestVersion+":"+info.controllerImage))[:24]
		_ = c.TriggerUpgrade("system", key, TriggerUpgradeInput{
			TargetImage:   info.controllerImage,
			TargetVersion: info.latestVersion,
		})
	})
}
