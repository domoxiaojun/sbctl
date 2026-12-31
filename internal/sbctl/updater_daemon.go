package sbctl

import (
	"context"
	"crypto/hmac"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

type UpdaterDaemonConfig struct {
	ListenAddr  string
	Secret      string
	EnvFile     string
	ComposeFile string
	ReadyURL    string
	ProjectDir  string
}

type updaterUpgradePayload struct {
	TargetImage    string `json:"target_image"`
	TargetVersion  string `json:"target_version"`
	BackupSnapshot string `json:"backup_snapshot"`
	RequestedBy    string `json:"requested_by"`
}

func updateEnvFileImage(envContent, newImage string) string {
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

func NewUpdaterHandler(cfg UpdaterDaemonConfig, execUpgrade func(ctx context.Context, targetImage, targetVersion string) error) http.Handler {
	var mu sync.Mutex
	busy := false
	seenReqs := map[string]int64{}
	lastStatus := M{"state": "idle"}
	if execUpgrade == nil {
		execUpgrade = func(ctx context.Context, targetImage, targetVersion string) error {
			return runComposeUpgradeWithRollback(ctx, cfg, targetImage, targetVersion)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, M{"status": "ok", "service": "sbctl-updater", "version": Version})
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		snap := M{}
		for k, v := range lastStatus {
			snap[k] = v
		}
		snap["busy"] = busy
		mu.Unlock()
		jsonResponse(w, 200, snap)
	})
	mux.HandleFunc("POST /upgrade", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 32*1024))
		if err != nil {
			jsonResponse(w, 400, M{"code": "INVALID_BODY", "message": "无法读取请求体"})
			return
		}
		tsRaw := strings.TrimSpace(r.Header.Get("X-Sbctl-Updater-Timestamp"))
		sigRaw := strings.TrimSpace(r.Header.Get("X-Sbctl-Updater-Signature"))
		nowUnix := time.Now().UTC().Unix()
		tsVal, err := strconv.ParseInt(tsRaw, 10, 64)
		if err != nil || absInt64(nowUnix-tsVal) > 300 {
			jsonResponse(w, 401, M{"code": "TIMESTAMP_INVALID", "message": "时间戳无效或已超过 5 分钟防重放窗口"})
			return
		}
		wantSig := signUpdaterPayload(cfg.Secret, tsRaw, rawBody)
		if !hmac.Equal([]byte(sigRaw), []byte(wantSig)) {
			jsonResponse(w, 403, M{"code": "SIGNATURE_INVALID", "message": "HMAC 签名校验失败"})
			return
		}
		var req updaterUpgradePayload
		if err := Attempt(func() { decode(rawBody, &req) }); err != nil {
			jsonResponse(w, 422, M{"code": "INVALID_REQUEST", "message": PublicFault(err).Message})
			return
		}
		if !pinnedControllerImageRE.MatchString(req.TargetImage) || len(req.TargetImage) != len("ghcr.io/domoxiaojun/sbctl@sha256:")+64 {
			jsonResponse(w, 422, M{"code": "INVALID_IMAGE", "message": "仅接受官方固定摘要 ghcr.io/domoxiaojun/sbctl@sha256:..."})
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
			jsonResponse(w, 409, M{"code": "REPLAY_REJECTED", "message": "升级请求签名已被消费，请重新发起"})
			return
		}
		if busy {
			mu.Unlock()
			jsonResponse(w, 409, M{"code": "UPGRADE_IN_PROGRESS", "message": "已有升级任务正在执行中"})
			return
		}
		seenReqs[replayKey] = nowUnix + 360
		busy = true
		lastStatus = M{
			"state":          "running",
			"target_image":   req.TargetImage,
			"target_version": req.TargetVersion,
			"started_at":     now(),
		}
		mu.Unlock()

		syncMode := r.URL.Query().Get("sync") == "1"
		if syncMode {
			_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(6 * time.Minute))
			defer func() { mu.Lock(); busy = false; mu.Unlock() }()
			if err := execUpgrade(r.Context(), req.TargetImage, req.TargetVersion); err != nil {
				mu.Lock()
				lastStatus["state"] = "failed"
				lastStatus["error"] = sanitizeErrorMessage(err.Error())
				lastStatus["finished_at"] = now()
				mu.Unlock()
				jsonResponse(w, 500, M{"code": "UPGRADE_FAILED", "message": err.Error()})
				return
			}
			mu.Lock()
			lastStatus["state"] = "succeeded"
			lastStatus["finished_at"] = now()
			mu.Unlock()
			jsonResponse(w, 200, M{"accepted": true, "completed": true, "target_image": req.TargetImage})
			return
		}

		go func() {
			defer func() { mu.Lock(); busy = false; mu.Unlock() }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if err := execUpgrade(ctx, req.TargetImage, req.TargetVersion); err != nil {
				mu.Lock()
				lastStatus["state"] = "failed"
				lastStatus["error"] = sanitizeErrorMessage(err.Error())
				lastStatus["finished_at"] = now()
				mu.Unlock()
				slog.Error("sbctl_updater_failed", "target", req.TargetVersion, "error", err.Error())
			} else {
				mu.Lock()
				lastStatus["state"] = "succeeded"
				lastStatus["finished_at"] = now()
				mu.Unlock()
				slog.Info("sbctl_updater_succeeded", "target", req.TargetVersion, "image", req.TargetImage)
			}
		}()
		jsonResponse(w, 202, M{"accepted": true, "target_image": req.TargetImage, "target_version": req.TargetVersion})
	})
	return mux
}

func absInt64(v int64) int64 {
	if v < 0 {
		return -v
	}
	return v
}

func runComposeUpgradeWithRollback(ctx context.Context, cfg UpdaterDaemonConfig, targetImage, targetVersion string) error {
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
	if err := Attempt(func() { atomicWrite(backupEnv, origEnv, envMode) }); err != nil {
		return fmt.Errorf("backup env file: %w", err)
	}
	nextEnv := updateEnvFileImage(string(origEnv), targetImage)
	if err := Attempt(func() { atomicWrite(cfg.EnvFile, []byte(nextEnv), envMode) }); err != nil {
		return fmt.Errorf("write env file: %w", err)
	}
	composeWith := func(runCtx context.Context, args ...string) error {
		cmdArgs := append([]string{"compose", "-f", cfg.ComposeFile, "--env-file", cfg.EnvFile}, args...)
		cmd := exec.CommandContext(runCtx, "docker", cmdArgs...)
		if cfg.ProjectDir != "" {
			cmd.Dir = cfg.ProjectDir
		} else {
			cmd.Dir = filepath.Dir(cfg.ComposeFile)
		}
		out, runErr := cmd.CombinedOutput()
		if runErr != nil {
			return fmt.Errorf("docker %v: %v (%s)", args, runErr, strings.TrimSpace(string(out)))
		}
		return nil
	}
	restoreEnvOnly := func(cause error) error {
		slog.Warn("sbctl_updater_rollback_env_only", "target", targetVersion, "cause", cause.Error())
		if rbErr := Attempt(func() { atomicWrite(cfg.EnvFile, origEnv, envMode) }); rbErr != nil {
			return fmt.Errorf("upgrade pull failed (%w) and failed to restore .env (%v)", cause, rbErr)
		}
		return fmt.Errorf("upgrade failed before container swap (env restored): %w", cause)
	}
	rollbackContainers := func(cause error) error {
		slog.Warn("sbctl_updater_rollback", "target", targetVersion, "cause", cause.Error())
		// Always use a fresh context for rollback so an expired/cancelled upgrade ctx never aborts recovery.
		rbCtx, rbCancel := context.WithTimeout(context.Background(), 2*time.Minute)
		defer rbCancel()
		if rbErr := Attempt(func() { atomicWrite(cfg.EnvFile, origEnv, envMode) }); rbErr != nil {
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
	// Recreate only api & subscriptions without tearing down the whole project (prevents self-termination).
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
			resp, reqErr := client.Get(cfg.ReadyURL)
			if reqErr == nil {
				_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1024))
				resp.Body.Close()
				if resp.StatusCode == 200 {
					ready = true
					break
				}
			}
			time.Sleep(2 * time.Second)
		}
		if !ready {
			return rollbackContainers(fmt.Errorf("controller readyz did not return 200 within 45s"))
		}
	}
	return nil
}
