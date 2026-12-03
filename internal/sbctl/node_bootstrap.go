package sbctl

import (
	_ "embed"
	"fmt"
	"path/filepath"
	"strconv"
	"strings"
)

// This released manifest includes both supported Linux architectures.
const bootstrapImage = "ghcr.io/domoxiaojun/sing-box@sha256:08665846f88a6a63dc085ade8e13a420eb1da287b804a9e7292b88f2118082d8"

//go:embed bootstrap/install.sh
var nodeInstallScript string

type NodeBootstrapOptions struct {
	AnyTLS           *BootstrapAnyTLS `json:"anytls,omitempty"`
	TrafficInterface string           `json:"traffic_interface,omitempty"`
}

type BootstrapAnyTLS struct {
	Port            int    `json:"port"`
	CertificatePath string `json:"certificate_path"`
	KeyPath         string `json:"key_path"`
}

func (b *BootstrapAnyTLS) validate(draft NodeDraft) {
	if b == nil {
		return
	}
	host := draft.ServerName
	if host == "" {
		host = draft.PublicHost
	}
	if draft.PublicHost == "" || !match(`^([A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?\.)+[A-Za-z][A-Za-z0-9-]{0,61}[A-Za-z0-9]$`, host) || len(host) > 253 || b.Port < 1 || b.Port > 65535 || b.CertificatePath == b.KeyPath {
		fail("INVALID_REQUEST", "首个 AnyTLS 入口需要公网地址、有效证书域名、端口和独立的 PEM 证书与私钥路径", 422)
	}
	for _, path := range []string{b.CertificatePath, b.KeyPath} {
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || path == "/" || len(path) > 1024 || strings.IndexFunc(path, func(r rune) bool { return r < 32 || r == 127 }) >= 0 {
			fail("INVALID_REQUEST", "请填写 VPS 上证书与私钥文件的绝对路径", 422)
		}
	}
}

func (b *BootstrapAnyTLS) mounts() string {
	if b == nil {
		return ""
	}
	var mounts strings.Builder
	for _, m := range []struct{ source, target string }{{b.CertificatePath, "/run/sbctl-tls/cert.pem"}, {b.KeyPath, "/run/sbctl-tls/key.pem"}} {
		fmt.Fprintf(&mounts, "      - type: bind\n        source: %s\n        target: %s\n        read_only: true\n        bind:\n          create_host_path: false\n", strconv.Quote(strings.ReplaceAll(m.source, "$", "$$")), m.target)
	}
	return mounts.String()
}

func initialNodeConfig(draft NodeDraft, tls *BootstrapAnyTLS) M {
	config := M{"outbounds": []M{{"type": "direct", "tag": "direct"}}}
	if tls != nil {
		host := draft.ServerName
		if host == "" {
			host = draft.PublicHost
		}
		config["inbounds"] = []M{{"type": "anytls", "tag": "anytls-in", "listen": "::", "listen_port": tls.Port, "users": []any{}, "tls": M{"enabled": true, "server_name": host, "certificate_path": "/run/sbctl-tls/cert.pem", "key_path": "/run/sbctl-tls/key.pem", "alpn": []string{"http/1.1"}}}}
	}
	return config
}

func pinnedNodeImage(image string) string {
	if image == "" {
		return bootstrapImage
	}
	const prefix = "ghcr.io/domoxiaojun/sing-box@sha256:"
	if !strings.HasPrefix(image, prefix) || !hashRE.MatchString(strings.TrimPrefix(image, prefix)) {
		fail("CONFIG_INVALID", "agent_image 须为 ghcr.io/domoxiaojun/sing-box 仓库的固定 SHA-256 镜像摘要")
	}
	return image
}

func nodeInstallCommand(controlURL, code string, draft NodeDraft, options NodeBootstrapOptions, image string) string {
	tls := options.AnyTLS
	quote := func(s string) string { return "'" + strings.ReplaceAll(s, "'", "'\"'\"'") + "'" }
	container := draft.Container
	if container == "" {
		container = "sing-box"
	}
	owner := digest([]string{draft.ID, controlURL, draft.Connection.Address, draft.ConfigDir, container})
	compose := renderSingleContainerCompose(controlURL, draft.ID, "${SBCTL_REGISTRATION_CODE:-}", draft, options, image)
	certPath, keyPath, serverName := "", "", ""
	if tls != nil {
		certPath, keyPath, serverName = tls.CertificatePath, tls.KeyPath, draft.ServerName
		if serverName == "" {
			serverName = draft.PublicHost
		}
	}
	var out strings.Builder
	out.WriteString("sh <<'SBCTL_NODE_INSTALL'\nproject_dir=/opt/sbctl/node-deployment\nstate_dir=/var/lib/sing-box/sbctl\n")
	for _, p := range []struct{ name, value string }{{"config_dir", draft.ConfigDir}, {"container_name", container}, {"management_address", draft.Connection.Address}, {"install_owner", owner}, {"registration_code", code}, {"cert_path", certPath}, {"key_path", keyPath}, {"server_name", serverName}, {"initial_config", string(canonical(initialNodeConfig(draft, tls)))}} {
		fmt.Fprintf(&out, "%s=%s\n", p.name, quote(p.value))
	}
	fmt.Fprintf(&out, "write_compose() {\ncat <<'SBCTL_COMPOSE'\n%sSBCTL_COMPOSE\n}\n%srun_bootstrap\nSBCTL_NODE_INSTALL\n", compose, nodeInstallScript)
	return out.String()
}

// Retain the recipe until the first confirmed binding so code renewal and the
// first read-only inspection can recover without creating another identity.
type bootstrapDeployment struct {
	Draft            NodeDraft        `json:"bootstrap_draft"`
	ControlURL       string           `json:"bootstrap_control_url"`
	InspectionID     string           `json:"bootstrap_inspection_id,omitempty"`
	AnyTLS           *BootstrapAnyTLS `json:"bootstrap_anytls,omitempty"`
	Image            string           `json:"bootstrap_image,omitempty"`
	TrafficInterface string           `json:"bootstrap_interface,omitempty"`
}

func bootstrapDeploymentFor(d *DB, nodeID string) (deployment bootstrapDeployment) {
	raw := str(d.Value("SELECT binding_json FROM node_management WHERE node_id=?", nodeID))
	if raw != "" {
		b := object([]byte(raw))
		if b["bootstrap_draft"] != nil {
			decode(canonical(pick(b, "bootstrap_draft", "bootstrap_control_url", "bootstrap_inspection_id", "bootstrap_anytls", "bootstrap_image", "bootstrap_interface")), &deployment)
		}
	}
	return deployment
}

func rejectComposeChange(input NodeJobInput) {
	if input.DesiredContainer != "" || input.DesiredImage != "" {
		fail("COMPOSE_CHANGE_REQUIRED", "镜像和容器名称由 VPS 上的 Compose 管理，变更后请重新检查并确认绑定", 422)
	}
}
