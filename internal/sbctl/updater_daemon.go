package sbctl

import (
	"context"
	"net/http"
	"sbctl/internal/ops"
)

type UpdaterDaemonConfig = ops.UpdaterDaemonConfig

func updateEnvFileImage(envContent, newImage string) string {
	return ops.UpdateEnvFileImage(envContent, newImage)
}

func NewUpdaterHandler(cfg UpdaterDaemonConfig, execUpgrade func(ctx context.Context, targetImage, targetVersion string) error) http.Handler {
	if cfg.Version == "" {
		cfg.Version = Version
	}
	return ops.NewUpdaterHandler(cfg, execUpgrade)
}
