package sbctl

import (
	"fmt"
	"strings"
)

func pinnedNodeImage(image string) string {
	return pinnedNodeImageWithPrefixes(image, nil)
}

func pinnedDigestImage(image string) string {
	if image == "" {
		return bootstrapImage
	}
	idx := strings.LastIndex(image, "@sha256:")
	if idx <= 0 || strings.ContainsAny(image, "\r\n\x00 \t") || !hashRE.MatchString(image[idx+len("@sha256:"):]) {
		fail("CONFIG_INVALID", "agent_image 须为固定 SHA-256 镜像摘要")
	}
	return image
}

func pinnedNodeImageWithPrefixes(image string, allowedPrefixes []string) string {
	if image == "" {
		return bootstrapImage
	}
	prefixes := []string{defaultAgentRepo}
	for _, raw := range allowedPrefixes {
		if p := strings.TrimSpace(raw); p != "" {
			prefixes = append(prefixes, p)
		}
	}
	for _, prefix := range prefixes {
		fullPrefix := prefix + "@sha256:"
		if strings.HasPrefix(image, fullPrefix) && hashRE.MatchString(strings.TrimPrefix(image, fullPrefix)) {
			return image
		}
	}
	fail("CONFIG_INVALID", "agent_image 须为受信任 sing-box 仓库的固定 SHA-256 镜像摘要")
	return ""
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
	for _, p := range []struct{ name, value string }{{"config_dir", draft.ConfigDir}, {"container_name", container}, {"management_address", draft.Connection.Address}, {"install_owner", owner}, {"registration_code", code}, {"cert_path", certPath}, {"key_path", keyPath}, {"server_name", serverName}, {"initial_config", string(canonical(initialNodeConfig(draft, options)))}} {
		fmt.Fprintf(&out, "%s=%s\n", p.name, quote(p.value))
	}
	fmt.Fprintf(&out, "write_compose() {\ncat <<'SBCTL_COMPOSE'\n%sSBCTL_COMPOSE\n}\n%srun_bootstrap\nSBCTL_NODE_INSTALL\n", compose, nodeInstallScript)
	return out.String()
}

// Retain the recipe until the first confirmed binding so code renewal and the
// first read-only inspection can recover without creating another identity.
type bootstrapDeployment struct {
	Draft            NodeDraft                `json:"bootstrap_draft"`
	ControlURL       string                   `json:"bootstrap_control_url"`
	InspectionID     string                   `json:"bootstrap_inspection_id,omitempty"`
	AnyTLS           *BootstrapAnyTLS         `json:"bootstrap_anytls,omitempty"`
	Presets          []BootstrapInboundPreset `json:"bootstrap_presets,omitempty"`
	Image            string                   `json:"bootstrap_image,omitempty"`
	TrafficInterface string                   `json:"bootstrap_interface,omitempty"`
}

func encryptBindingPresets(v *Vault, presets []BootstrapInboundPreset) []BootstrapInboundPreset {
	if len(presets) == 0 {
		return nil
	}
	out := make([]BootstrapInboundPreset, len(presets))
	copy(out, presets)
	if v == nil {
		return out
	}
	for i := range out {
		if out[i].PrivateKey != "" && !strings.HasPrefix(out[i].PrivateKey, "enc:") {
			out[i].PrivateKey = "enc:" + v.Encrypt(out[i].PrivateKey)
		}
		if out[i].ServerPassword != "" && !strings.HasPrefix(out[i].ServerPassword, "enc:") {
			out[i].ServerPassword = "enc:" + v.Encrypt(out[i].ServerPassword)
		}
	}
	return out
}

func decryptBindingPresets(v *Vault, presets []BootstrapInboundPreset) []BootstrapInboundPreset {
	if len(presets) == 0 || v == nil {
		return presets
	}
	out := make([]BootstrapInboundPreset, len(presets))
	copy(out, presets)
	for i := range out {
		if strings.HasPrefix(out[i].PrivateKey, "enc:") {
			out[i].PrivateKey = str(v.Decrypt(strings.TrimPrefix(out[i].PrivateKey, "enc:")))
		}
		if strings.HasPrefix(out[i].ServerPassword, "enc:") {
			out[i].ServerPassword = str(v.Decrypt(strings.TrimPrefix(out[i].ServerPassword, "enc:")))
		}
	}
	return out
}

func bootstrapDeploymentFor(d *DB, nodeID string, vaults ...*Vault) (deployment bootstrapDeployment) {
	raw := str(d.Value("SELECT binding_json FROM node_management WHERE node_id=?", nodeID))
	if raw != "" {
		b := object([]byte(raw))
		if b["bootstrap_draft"] != nil {
			decode(canonical(pick(b, "bootstrap_draft", "bootstrap_control_url", "bootstrap_inspection_id", "bootstrap_anytls", "bootstrap_presets", "bootstrap_image", "bootstrap_interface")), &deployment)
			if len(vaults) > 0 && vaults[0] != nil {
				deployment.Presets = decryptBindingPresets(vaults[0], deployment.Presets)
			}
		}
	}
	return deployment
}

func rejectComposeChange(input NodeJobInput) {
	if input.DesiredContainer != "" || input.DesiredImage != "" {
		fail("COMPOSE_CHANGE_REQUIRED", "镜像和容器名称由 VPS 上的 Compose 管理，变更后请重新检查并确认绑定", 422)
	}
}
