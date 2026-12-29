package sbctl

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

func renderSingleContainerCompose(controlURL, nodeID, code string, draft NodeDraft, options NodeBootstrapOptions, image string) string {
	iface := ""
	if options.TrafficInterface != "" {
		iface = "      SBCTL_TRAFFIC_INTERFACE: " + strconv.Quote(options.TrafficInterface) + "\n"
	}
	container := draft.Container
	if container == "" {
		container = "sing-box"
	}
	return fmt.Sprintf(`services:
  sing-box:
    image: %s
    container_name: %s
    network_mode: host
    restart: unless-stopped
    security_opt:
      - no-new-privileges:true
    cap_drop:
      - ALL
    cap_add:
      - NET_BIND_SERVICE
    mem_limit: 512m
    pids_limit: 256
    ulimits:
      nofile:
        soft: 65536
        hard: 65536
    logging:
      driver: json-file
      options:
        max-size: "10m"
        max-file: "3"
    environment:
      SBCTL_CONTROL_URL: %s
      SBCTL_NODE_ID: %s
      SBCTL_REGISTRATION_CODE: %s
%s    volumes:
      - type: bind
        source: %s
        target: /etc/sing-box
      - /var/lib/sing-box/sbctl:/var/lib/sing-box/sbctl
%s    command: ["-c", "/etc/sing-box/config.json", "run"]
`, pinnedDigestImage(image), strconv.Quote(container), strconv.Quote(controlURL), strconv.Quote(nodeID), strconv.Quote(code), iface, strconv.Quote(strings.ReplaceAll(draft.ConfigDir, "$", "$$")), options.AnyTLS.mounts())
}

func (c *Control) EnrollNode(actor, key string, draft NodeDraft, billing *NodeBilling, controlURL string, options NodeBootstrapOptions) M {
	draft.Validate()
	validateNodeLabels(draft)
	resolved := prepareBootstrapOptions(draft, options)
	tls := resolved.AnyTLS
	if billing != nil {
		billing.NormalizeAndValidate()
	}
	code := token(32)
	nowUnix := timestamp()
	path := "/nodes/enroll"
	baseURL := strings.TrimRight(controlURL, "/")
	if baseURL == "" {
		baseURL = c.Settings.AgentControlURL
	}
	if baseURL == "" && len(c.Settings.AllowedOrigins) > 0 {
		baseURL = strings.TrimRight(c.Settings.AllowedOrigins[0], "/")
	}
	validateAgentControlURL(baseURL)
	reqBody := M{"draft": draft, "billing": billing, "control_url": baseURL}
	if options.TrafficInterface != "" {
		reqBody["traffic_interface"] = options.TrafficInterface
	}
	if options.AnyTLS != nil {
		reqBody["anytls"] = options.AnyTLS
	}
	if len(options.Presets) > 0 {
		reqBody["presets"] = options.Presets
	}
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, reqBody); out != nil {
			if out["install_command"] == nil {
				out["install_command"] = nodeInstallCommand(baseURL, str(out["registration_code"]), draft, resolved, bootstrapImage)
			}
			return
		}
		if other := d.One("SELECT id FROM nodes WHERE management_address=? AND id<>?", draft.Connection.Address, draft.ID); other != nil {
			fail("NODE_EXISTS", "该管理地址已绑定其他节点", 409)
		}
		existing := d.One("SELECT id FROM nodes WHERE id=?", draft.ID)
		if existing != nil {
			fail("NODE_EXISTS", "该节点 ID 已登记，请在节点详情生成新注册码", 409)
		}
		zeros := strings.Repeat("0", 64)
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,public_ipv6,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			draft.ID, draft.Name, draft.Region, draft.Location, draft.Connection.Address, draft.PublicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, string(canonical(draft.Connection)), "[]", zeros, "sha256:"+zeros, now())
		d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", draft.GroupID, draft.GroupName)
		d.Exec("INSERT INTO group_nodes VALUES (?,?)", draft.GroupID, draft.ID)
		image := pinnedNodeImageWithPrefixes(c.Settings.AgentImage, c.Settings.AllowedAgentImagePrefixes)
		storedPresets := encryptBindingPresets(c.Vault, resolved.Presets)
		binding := M{"bootstrap_image": image, "bootstrap_interface": resolved.TrafficInterface, "bootstrap_draft": draft, "bootstrap_control_url": baseURL, "bootstrap_anytls": tls, "bootstrap_presets": storedPresets, "config_dir": draft.ConfigDir}
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,0,?)", draft.ID, string(canonical(binding)))
		if billing != nil {
			saveNodeBilling(d, draft.ID, billing)
		}
		d.Exec("DELETE FROM agent_registrations WHERE node_id=? OR expires_at<?", draft.ID, nowUnix)
		d.Exec("INSERT INTO agent_registrations(id,node_id,code_hash,expires_at,created_at) VALUES (?,?,?,?,?)",
			identifier("areg"), draft.ID, hashToken(code), nowUnix+agentRegistrationLifetime.Seconds(), now())
		out = M{
			"node_id":           draft.ID,
			"registration_code": code,
			"expires_at":        time.Now().UTC().Add(agentRegistrationLifetime).Format(time.RFC3339Nano),
			"compose_yaml":      renderSingleContainerCompose(baseURL, draft.ID, code, draft, resolved, image),
			"install_command":   nodeInstallCommand(baseURL, code, draft, resolved, image),
		}
		c.remember(d, actor, key, path, reqBody, out, 201, true)
		audit(d, actor, "enroll_node", draft.ID, "登记单容器节点并签发注册码")
	})
	NewWorker(c, nil).ExportInventory()
	return out
}
