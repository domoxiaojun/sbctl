// Package ops implements secret-redacting structured loggers, SQLite transaction
// latency quantile ring buffers, Prometheus label escaping, and the self-hosted
// Docker Compose HMAC-authenticated updater daemon.
package ops

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sbctl/internal/kernel"
	"sbctl/internal/sqlitepool"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

type M = kernel.M

var (
	bearerRE                = regexp.MustCompile(`(?i)(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	tokenQP                 = regexp.MustCompile(`(?i)([?&](?:token|key|secret|password|code|auth|obfs-password)=)[^&\s]+`)
	telegramBotPath         = regexp.MustCompile(`(/bot)[0-9]{5,}:[A-Za-z0-9_-]{20,}(/)`)
	urlUserInfoRE           = regexp.MustCompile(`(https?://)[^/\s@]+@`)
	PinnedControllerImageRE = regexp.MustCompile(`^ghcr\.io/domoxiaojun/sbctl@sha256:[a-f0-9]{64}$`)
	PinnedAgentImageRE      = regexp.MustCompile(`^ghcr\.io/domoxiaojun/sing-box@sha256:[a-f0-9]{64}$`)
)

func BuildLogger() *slog.Logger {
	level := slog.LevelInfo
	switch strings.ToLower(strings.TrimSpace(os.Getenv("SBCTL_LOG_LEVEL"))) {
	case "debug":
		level = slog.LevelDebug
	case "warn", "warning":
		level = slog.LevelWarn
	case "error":
		level = slog.LevelError
	}
	opts := &slog.HandlerOptions{Level: level}
	format := strings.ToLower(strings.TrimSpace(os.Getenv("SBCTL_LOG_FORMAT")))
	if format == "text" {
		return slog.New(slog.NewTextHandler(os.Stderr, opts))
	}
	return slog.New(slog.NewJSONHandler(os.Stderr, opts))
}

func truncateUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	for maxBytes > 0 && !utf8.RuneStart(s[maxBytes]) {
		maxBytes--
	}
	return s[:maxBytes]
}

func SanitizeLogPath(rawPath string) string {
	if rawPath == "/s" || strings.HasPrefix(rawPath, "/s/") {
		rest := strings.TrimPrefix(rawPath, "/s")
		rest = strings.TrimPrefix(rest, "/")
		if rest == "" {
			return "/s/[redacted]"
		}
		if idx := strings.IndexByte(rest, '/'); idx >= 0 {
			suffix := truncateUTF8(rest[idx+1:], 64)
			return "/s/[redacted]/" + suffix
		}
		return "/s/[redacted]"
	}
	return truncateUTF8(rawPath, 256)
}

func SanitizeErrorMessage(raw string) string {
	s := bearerRE.ReplaceAllString(raw, "${1}[redacted]")
	s = tokenQP.ReplaceAllString(s, "${1}[redacted]")
	s = telegramBotPath.ReplaceAllString(s, "${1}[redacted]${2}")
	s = urlUserInfoRE.ReplaceAllString(s, "${1}[redacted]@")
	return truncateUTF8(s, 1024)
}

func SanitizeExternalError(err error) string {
	if err == nil {
		return ""
	}
	var ue *url.Error
	if errors.As(err, &ue) && ue.Err != nil {
		return SanitizeErrorMessage(ue.Op + " 失败: " + ue.Err.Error())
	}
	return SanitizeErrorMessage(err.Error())
}

func PromEscape(s string) string {
	s = strings.ReplaceAll(s, "\\", "\\\\")
	s = strings.ReplaceAll(s, "\n", "\\n")
	return strings.ReplaceAll(s, "\"", "\\\"")
}

const DBLatencyWindowSize = 1024

type DBLatencyBucket struct {
	count      uint64
	connWaitUs uint64
	lockWaitUs uint64
	execUs     uint64
	commitUs   uint64
	totalRing  []uint64
	waitRing   []uint64
	ringIdx    int
}

func (b *DBLatencyBucket) Record(t sqlitepool.TxTiming) {
	totalUs := uint64(max(int64(0), t.Total.Microseconds()))
	connUs := uint64(max(int64(0), t.ConnWait.Microseconds()))
	lockUs := uint64(max(int64(0), t.LockWait.Microseconds()))
	execUs := uint64(max(int64(0), t.Exec.Microseconds()))
	commitUs := uint64(max(int64(0), t.Commit.Microseconds()))
	waitUs := connUs + lockUs

	b.count++
	b.connWaitUs += connUs
	b.lockWaitUs += lockUs
	b.execUs += execUs
	b.commitUs += commitUs

	if len(b.totalRing) < DBLatencyWindowSize {
		b.totalRing = append(b.totalRing, totalUs)
		b.waitRing = append(b.waitRing, waitUs)
	} else {
		b.totalRing[b.ringIdx] = totalUs
		b.waitRing[b.ringIdx] = waitUs
		b.ringIdx = (b.ringIdx + 1) % DBLatencyWindowSize
	}
}

type DBLatencySummary struct {
	Count      uint64
	ConnWaitUs uint64
	LockWaitUs uint64
	ExecUs     uint64
	CommitUs   uint64
	TotalP50Us uint64
	TotalP95Us uint64
	TotalP99Us uint64
	WaitP50Us  uint64
	WaitP95Us  uint64
	WaitP99Us  uint64
}

func QuantileUint64(samples []uint64, q float64) uint64 {
	if len(samples) == 0 {
		return 0
	}
	cp := make([]uint64, len(samples))
	copy(cp, samples)
	sort.Slice(cp, func(i, j int) bool { return cp[i] < cp[j] })
	idx := int(float64(len(cp)-1) * q)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(cp) {
		idx = len(cp) - 1
	}
	return cp[idx]
}

func (b *DBLatencyBucket) Summary() DBLatencySummary {
	return DBLatencySummary{
		Count:      b.count,
		ConnWaitUs: b.connWaitUs,
		LockWaitUs: b.lockWaitUs,
		ExecUs:     b.execUs,
		CommitUs:   b.commitUs,
		TotalP50Us: QuantileUint64(b.totalRing, 0.50),
		TotalP95Us: QuantileUint64(b.totalRing, 0.95),
		TotalP99Us: QuantileUint64(b.totalRing, 0.99),
		WaitP50Us:  QuantileUint64(b.waitRing, 0.50),
		WaitP95Us:  QuantileUint64(b.waitRing, 0.95),
		WaitP99Us:  QuantileUint64(b.waitRing, 0.99),
	}
}

type UpdaterDaemonConfig struct {
	ListenAddr   string
	Secret       string
	EnvFile      string
	ComposeFile  string
	ComposeFiles []string
	ReadyURL     string
	ProjectDir   string
	Version      string
}

type updaterUpgradePayload struct {
	TargetImage    string `json:"target_image"`
	TargetVersion  string `json:"target_version"`
	BackupSnapshot string `json:"backup_snapshot"`
	RequestedBy    string `json:"requested_by"`
}

func SignUpdaterPayload(secret, ts string, payload []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	_, _ = mac.Write([]byte(ts))
	_, _ = mac.Write([]byte("."))
	_, _ = mac.Write(payload)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func UpdateEnvFileImage(envContent, newImage string) string {
	lines := strings.Split(strings.ReplaceAll(envContent, "\r\n", "\n"), "\n")
	replaced := false
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "SBCTL_IMAGE=") {
			lines[i] = "SBCTL_IMAGE=" + newImage
			replaced = true
		}
	}
	if !replaced {
		if len(lines) > 0 && lines[len(lines)-1] == "" {
			lines = append(lines[:len(lines)-1], "SBCTL_IMAGE="+newImage, "")
		} else {
			lines = append(lines, "SBCTL_IMAGE="+newImage)
		}
	}
	return strings.Join(lines, "\n")
}

func writeUpdaterJSON(w http.ResponseWriter, code int, body M) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(body)
}

func NewUpdaterHandler(cfg UpdaterDaemonConfig, execUpgrade func(ctx context.Context, targetImage, targetVersion string) error) http.Handler {
	var mu sync.Mutex
	busy := false
	seenReqs := map[string]int64{}
	lastStatus := M{"state": "idle"}
	if execUpgrade == nil {
		execUpgrade = func(ctx context.Context, targetImage, targetVersion string) error {
			return RunComposeUpgradeWithRollback(ctx, cfg, targetImage, targetVersion)
		}
	}
	ver := cfg.Version
	if ver == "" {
		ver = "0.35.0"
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeUpdaterJSON(w, 200, M{"status": "ok", "service": "sbctl-updater", "version": ver})
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		snap := M{}
		for k, v := range lastStatus {
			snap[k] = v
		}
		snap["busy"] = busy
		mu.Unlock()
		writeUpdaterJSON(w, 200, snap)
	})
	mux.HandleFunc("POST /upgrade", func(w http.ResponseWriter, r *http.Request) {
		if strings.TrimSpace(cfg.Secret) == "" {
			writeUpdaterJSON(w, 503, M{"code": "UPDATER_UNCONFIGURED", "message": "更新守护进程未配置签名密钥"})
			return
		}
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 32*1024))
		if err != nil {
			writeUpdaterJSON(w, 400, M{"code": "INVALID_BODY", "message": "无法读取请求体"})
			return
		}
		tsRaw := strings.TrimSpace(r.Header.Get("X-Sbctl-Updater-Timestamp"))
		sigRaw := strings.TrimSpace(r.Header.Get("X-Sbctl-Updater-Signature"))
		nowUnix := time.Now().UTC().Unix()
		tsVal, err := strconv.ParseInt(tsRaw, 10, 64)
		if err != nil || tsVal <= 0 || tsVal > nowUnix+300 || tsVal < nowUnix-300 {
			writeUpdaterJSON(w, 401, M{"code": "TIMESTAMP_INVALID", "message": "时间戳无效或已超过 5 分钟防重放窗口"})
			return
		}
		wantSig := SignUpdaterPayload(cfg.Secret, tsRaw, rawBody)
		if !hmac.Equal([]byte(sigRaw), []byte(wantSig)) {
			writeUpdaterJSON(w, 403, M{"code": "SIGNATURE_INVALID", "message": "HMAC 签名校验失败"})
			return
		}
		var req updaterUpgradePayload
		if err := kernel.Attempt(func() { kernel.Decode(rawBody, &req) }); err != nil {
			writeUpdaterJSON(w, 422, M{"code": "INVALID_REQUEST", "message": kernel.PublicFault(err).Message})
			return
		}
		if !PinnedControllerImageRE.MatchString(req.TargetImage) || len(req.TargetImage) != len("ghcr.io/domoxiaojun/sbctl@sha256:")+64 {
			writeUpdaterJSON(w, 422, M{"code": "INVALID_IMAGE", "message": "仅接受官方固定摘要 ghcr.io/domoxiaojun/sbctl@sha256:..."})
			return
		}
		replayKey := tsRaw + ":" + sigRaw
		mu.Lock()
		for k, exp := range seenReqs {
			if exp < nowUnix {
				delete(seenReqs, k)
			}
		}
		if _, dup := seenReqs[replayKey]; dup {
			mu.Unlock()
			writeUpdaterJSON(w, 409, M{"code": "REPLAY_REJECTED", "message": "升级请求签名已被消费，请重新发起"})
			return
		}
		if busy {
			mu.Unlock()
			writeUpdaterJSON(w, 409, M{"code": "UPGRADE_IN_PROGRESS", "message": "已有升级任务正在执行中"})
			return
		}
		seenReqs[replayKey] = nowUnix + 360
		busy = true
		lastStatus = M{
			"state":          "running",
			"target_image":   req.TargetImage,
			"target_version": req.TargetVersion,
			"started_at":     kernel.Now(),
		}
		mu.Unlock()

		syncMode := r.URL.Query().Get("sync") == "1"
		if syncMode {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(6 * time.Minute))
			defer func() { mu.Lock(); busy = false; mu.Unlock() }()
			if err := execUpgrade(r.Context(), req.TargetImage, req.TargetVersion); err != nil {
				sanitized := SanitizeErrorMessage(err.Error())
				mu.Lock()
				lastStatus["state"] = "failed"
				lastStatus["error"] = sanitized
				lastStatus["finished_at"] = kernel.Now()
				mu.Unlock()
				writeUpdaterJSON(w, 500, M{"code": "UPGRADE_FAILED", "message": sanitized})
				return
			}
			mu.Lock()
			lastStatus["state"] = "succeeded"
			lastStatus["finished_at"] = kernel.Now()
			mu.Unlock()
			writeUpdaterJSON(w, 200, M{"accepted": true, "completed": true, "target_image": req.TargetImage})
			return
		}

		go func() {
			defer func() {
				if rec := recover(); rec != nil {
					sanitized := SanitizeErrorMessage(fmt.Sprint(rec))
					mu.Lock()
					lastStatus["state"] = "failed"
					lastStatus["error"] = sanitized
					lastStatus["finished_at"] = kernel.Now()
					busy = false
					mu.Unlock()
					slog.Error("sbctl_updater_panic", "target", req.TargetVersion, "error", sanitized)
					return
				}
				mu.Lock()
				busy = false
				mu.Unlock()
			}()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if err := execUpgrade(ctx, req.TargetImage, req.TargetVersion); err != nil {
				sanitized := SanitizeErrorMessage(err.Error())
				mu.Lock()
				lastStatus["state"] = "failed"
				lastStatus["error"] = sanitized
				lastStatus["finished_at"] = kernel.Now()
				mu.Unlock()
				slog.Error("sbctl_updater_failed", "target", req.TargetVersion, "error", sanitized)
			} else {
				mu.Lock()
				lastStatus["state"] = "succeeded"
				lastStatus["finished_at"] = kernel.Now()
				mu.Unlock()
				slog.Info("sbctl_updater_succeeded", "target", req.TargetVersion, "image", req.TargetImage)
			}
		}()
		writeUpdaterJSON(w, 202, M{"accepted": true, "target_image": req.TargetImage, "target_version": req.TargetVersion})
	})
	return mux
}

func RunComposeUpgradeWithRollback(ctx context.Context, cfg UpdaterDaemonConfig, targetImage, targetVersion string) error {
	origInfo, err := os.Stat(cfg.EnvFile)
	if err != nil {
		return fmt.Errorf("stat env file: %w", err)
	}
	envMode := origInfo.Mode().Perm()
	if envMode == 0 {
		envMode = 0600
	}
	origEnv, err := os.ReadFile(cfg.EnvFile)
	if err != nil {
		return fmt.Errorf("read env file: %w", err)
	}
	backupEnv := cfg.EnvFile + ".bak." + time.Now().UTC().Format("20060102T150405Z")
	if err := kernel.Attempt(func() { kernel.AtomicWrite(backupEnv, origEnv, envMode) }); err != nil {
		return fmt.Errorf("backup env file: %w", err)
	}
	if matches, globErr := filepath.Glob(cfg.EnvFile + ".bak.*"); globErr == nil && len(matches) > 5 {
		sort.Strings(matches)
		for _, old := range matches[:len(matches)-5] {
			_ = os.Remove(old)
		}
	}
	nextEnv := UpdateEnvFileImage(string(origEnv), targetImage)
	if err := kernel.Attempt(func() { kernel.AtomicWrite(cfg.EnvFile, []byte(nextEnv), envMode) }); err != nil {
		return fmt.Errorf("write env file: %w", err)
	}
	composeFiles := cfg.ComposeFiles
	if len(composeFiles) == 0 && cfg.ComposeFile != "" {
		composeFiles = []string{cfg.ComposeFile}
	}
	composeWith := func(runCtx context.Context, args ...string) error {
		cmdArgs := []string{"compose"}
		for _, f := range composeFiles {
			if strings.TrimSpace(f) != "" {
				cmdArgs = append(cmdArgs, "-f", f)
			}
		}
		cmdArgs = append(cmdArgs, "--env-file", cfg.EnvFile)
		cmdArgs = append(cmdArgs, args...)
		cmd := exec.CommandContext(runCtx, "docker", cmdArgs...)
		if cfg.ProjectDir != "" {
			cmd.Dir = cfg.ProjectDir
		} else if len(composeFiles) > 0 {
			cmd.Dir = filepath.Dir(composeFiles[0])
		}
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			return fmt.Errorf("docker %v: %v (%s)", args, runErr, SanitizeErrorMessage(strings.TrimSpace(string(out))))
		}
		return nil
	}
	restoreEnvOnly := func(cause error) error {
		slog.Warn("sbctl_updater_rollback_env_only", "target", targetVersion, "cause", SanitizeErrorMessage(cause.Error()))
		if rbErr := kernel.Attempt(func() { kernel.AtomicWrite(cfg.EnvFile, origEnv, envMode) }); rbErr != nil {
			return fmt.Errorf("upgrade pull failed (%w) and failed to restore .env (%v)", cause, rbErr)
		}
		return fmt.Errorf("upgrade failed before container swap (env restored): %w", cause)
	}
	rollbackContainers := func(cause error) error {
		slog.Warn("sbctl_updater_rollback", "target", targetVersion, "cause", SanitizeErrorMessage(cause.Error()))
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer rbCancel()
		if rbErr := kernel.Attempt(func() { kernel.AtomicWrite(cfg.EnvFile, origEnv, envMode) }); rbErr != nil {
			return fmt.Errorf("upgrade failed (%w) and rollback env restore failed (%v)", cause, rbErr)
		}
		if rbErr := composeWith(rbCtx, "up", "-d", "--no-deps", "--force-recreate", "api", "subscriptions"); rbErr != nil {
			return fmt.Errorf("upgrade failed (%w) and container rollback failed (%v)", cause, rbErr)
		}
		return fmt.Errorf("upgrade failed and rolled back: %w", cause)
	}
	if err := composeWith(ctx, "pull", "api", "subscriptions"); err != nil {
		return restoreEnvOnly(err)
	}
	if err := composeWith(ctx, "up", "-d", "--no-deps", "api", "subscriptions"); err != nil {
		return rollbackContainers(err)
	}
	if cfg.ReadyURL != "" {
		client := &http.Client{Timeout: 4 * time.Second}
		deadline := time.Now().Add(45 * time.Second)
		ready := false
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return rollbackContainers(ctx.Err())
			}
			req, reqBuildErr := http.NewRequestWithContext(ctx, http.MethodGet, cfg.ReadyURL, nil)
			if reqBuildErr == nil {
				resp, reqErr := client.Do(req)
				if reqErr == nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
					resp.Body.Close()
					if resp.StatusCode == 200 {
						ready = true
						break
					}
				}
			}
			select {
			case <-ctx.Done():
				return rollbackContainers(ctx.Err())
			case <-time.After(2 * time.Second):
			}
		}
		if !ready {
			return rollbackContainers(fmt.Errorf("controller readyz did not return 200 within 45s"))
		}
	}
	return nil
}
