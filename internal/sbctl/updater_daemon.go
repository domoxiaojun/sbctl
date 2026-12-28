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
	if execUpgrade == nil {
		execUpgrade = func(ctx context.Context, targetImage, targetVersion string) error {
			return runComposeUpgradeWithRollback(ctx, cfg, targetImage, targetVersion)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, M{"status": "ok", "service": "sbctl-updater", "version": Version})
	})
	mux.HandleFunc("POST /upgrade", func(w http.ResponseWriter, r *http.Request) {
		rawBody, err := io.ReadAll(io.LimitReader(r.Body, 32*1024))
		if err != nil {
			jsonResponse(w, 400, M{"code": "INVALID_BODY", "message": "无法读取请求体"})
			return
		}
		tsRaw := strings.TrimSpace(r.Header.Get("X-Sbctl-Updater-Timestamp"))
		sigRaw := strings.TrimSpace(r.Header.Get("X-Sbctl-Updater-Signature"))
		tsVal, err := strconv.ParseInt(tsRaw, 10, 64)
		if err != nil || absInt64(time.Now().UTC().Unix()-tsVal) > 300 {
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
		mu.Lock()
		if busy {
			mu.Unlock()
			jsonResponse(w, 409, M{"code": "UPGRADE_IN_PROGRESS", "message": "已有升级任务正在执行中"})
			return
		}
		busy = true
		mu.Unlock()

		syncMode := r.URL.Query().Get("sync") == "1"
		if syncMode {
			defer func() { mu.Lock(); busy = false; mu.Unlock() }()
			if err := execUpgrade(r.Context(), req.TargetImage, req.TargetVersion); err != nil {
				jsonResponse(w, 500, M{"code": "UPGRADE_FAILED", "message": err.Error()})
				return
			}
			jsonResponse(w, 200, M{"accepted": true, "completed": true, "target_image": req.TargetImage})
			return
		}

		go func() {
			defer func() { mu.Lock(); busy = false; mu.Unlock() }()
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
			defer cancel()
			if err := execUpgrade(ctx, req.TargetImage, req.TargetVersion); err != nil {
				slog.Error("sbctl_updater_failed", "target", req.TargetVersion, "error", err.Error())
			} else {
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
	origEnv, err := os.ReadFile(cfg.EnvFile)
	if err != nil {
		return fmt.Errorf("read env file: %w", err)
	}
	backupEnv := cfg.EnvFile + ".bak." + time.Now().UTC().Format("20060102T150405Z")
	if err := os.WriteFile(backupEnv, origEnv, 0600); err != nil {
		return fmt.Errorf("backup env file: %w", err)
	}
	nextEnv := updateEnvFileImage(string(origEnv), targetImage)
	if err := os.WriteFile(cfg.EnvFile, []byte(nextEnv), 0600); err != nil {
		return fmt.Errorf("write env file: %w", err)
	}
	compose := func(args ...string) error {
		cmdArgs := append([]string{"compose", "-f", cfg.ComposeFile, "--env-file", cfg.EnvFile}, args...)
		cmd := exec.CommandContext(ctx, "docker", cmdArgs...)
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
	rollback := func(cause error) error {
		slog.Warn("sbctl_updater_rollback", "target", targetVersion, "cause", cause.Error())
		_ = os.WriteFile(cfg.EnvFile, origEnv, 0600)
		_ = compose("down")
		_ = compose("up", "-d")
		return fmt.Errorf("upgrade failed and rolled back: %w", cause)
	}
	if err := compose("pull"); err != nil {
		return rollback(err)
	}
	if err := compose("down"); err != nil {
		return rollback(err)
	}
	if err := compose("up", "-d"); err != nil {
		return rollback(err)
	}
	if cfg.ReadyURL != "" {
		client := &http.Client{Timeout: 4 * time.Second}
		deadline := time.Now().Add(45 * time.Second)
		ready := false
		for time.Now().Before(deadline) {
			if ctx.Err() != nil {
				return rollback(ctx.Err())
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
			return rollback(fmt.Errorf("controller readyz did not return 200 within 45s"))
		}
	}
	return nil
}
