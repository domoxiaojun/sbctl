package sbctl

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"strings"
)

const clusterJoinMetaKey = "cluster-join-settings"

type storedClusterJoinSettings struct {
	Enabled          bool   `json:"enabled"`
	Token            string `json:"token,omitempty"`
	TokenHash        string `json:"token_hash,omitempty"`
	DefaultGroupID   string `json:"default_group_id,omitempty"`
	DefaultGroupName string `json:"default_group_name,omitempty"`
	DefaultRegion    string `json:"default_region,omitempty"`
	ControlURL       string `json:"control_url,omitempty"`
	UpdatedAt        string `json:"updated_at,omitempty"`
}

type ClusterJoinSettingsInput struct {
	Enabled          bool   `json:"enabled"`
	Rotate           bool   `json:"rotate,omitempty"`
	DefaultGroupID   string `json:"default_group_id,omitempty"`
	DefaultGroupName string `json:"default_group_name,omitempty"`
	DefaultRegion    string `json:"default_region,omitempty"`
	ControlURL       string `json:"control_url,omitempty"`
}

type agentJoinInput struct {
	JoinToken     string `json:"join_token"`
	NodeID        string `json:"node_id,omitempty"`
	Name          string `json:"name,omitempty"`
	Hostname      string `json:"hostname,omitempty"`
	Region        string `json:"region,omitempty"`
	PublicHost    string `json:"public_host,omitempty"`
	PublicKey     string `json:"public_key"`
	Version       string `json:"version,omitempty"`
	EngineBuildID string `json:"engine_build_id,omitempty"`
	Capabilities  M      `json:"capabilities,omitempty"`
}

func loadClusterJoinTx(d *DB, v *Vault) storedClusterJoinSettings {
	var out storedClusterJoinSettings
	raw := str(d.Value("SELECT value FROM meta WHERE key=?", clusterJoinMetaKey))
	if raw == "" {
		return out
	}
	if strings.HasPrefix(raw, "enc:") {
		if v != nil {
			_ = Attempt(func() {
				decode(canonical(v.Decrypt(strings.TrimPrefix(raw, "enc:"))), &out)
			})
		}
		return out
	}
	_ = Attempt(func() { decode([]byte(raw), &out) })
	return out
}

func saveClusterJoinTx(d *DB, v *Vault, cfg storedClusterJoinSettings) {
	putMeta(d, clusterJoinMetaKey, "enc:"+v.Encrypt(cfg))
}

func normalizeClusterJoinRegion(raw string) string {
	r := strings.ToLower(strings.TrimSpace(raw))
	if r == "" {
		return "zz"
	}
	if !match(`^[a-z]{2,8}$`, r) {
		fail("INVALID_REQUEST", "默认地区代码须为 2-8 位小写字母（如 hk、jp、sg、us、zz）", 422)
	}
	return r
}

func regionDefaultLocation(region string) string {
	switch strings.ToLower(strings.TrimSpace(region)) {
	case "hk":
		return "中国香港"
	case "tw":
		return "中国台湾"
	case "mo":
		return "中国澳门"
	case "jp":
		return "日本"
	case "sg":
		return "新加坡"
	case "us":
		return "美国"
	case "uk", "gb":
		return "英国"
	case "de":
		return "德国"
	case "kr":
		return "韩国"
	case "nl":
		return "荷兰"
	case "fr":
		return "法国"
	case "ca":
		return "加拿大"
	case "au":
		return "澳大利亚"
	default:
		return "自动接入"
	}
}

func sanitizeAutoNodeID(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	var b strings.Builder
	prevSep := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevSep = false
		case r == '-' || r == '_' || r == '.' || r == ' ':
			if b.Len() > 0 && !prevSep {
				b.WriteByte('_')
				prevSep = true
			}
		}
		if b.Len() >= 40 {
			break
		}
	}
	out := strings.Trim(b.String(), "_-")
	if len(out) < 2 {
		return "node"
	}
	if !identityRE.MatchString(out) {
		return "node"
	}
	return out
}

func renderClusterJoinEnvSnippet(controlURL, joinToken string) string {
	if controlURL == "" {
		controlURL = "https://your-controller.example.com"
	}
	if joinToken == "" {
		joinToken = "<enable-cluster-join-token-first>"
	}
	return fmt.Sprintf(`environment:
  SBCTL_CONTROL_URL: %q
  SBCTL_JOIN_TOKEN: %q
  # 可选：自定义显示名称与地区（不填则自动取主机名）
  # SBCTL_NODE_NAME: "香港 01"
  # SBCTL_NODE_REGION: "hk"
volumes:
  - ./sbctl-state:/var/lib/sing-box/sbctl`, controlURL, joinToken)
}

func renderClusterJoinCompose(controlURL, joinToken, image string) string {
	if controlURL == "" {
		controlURL = "https://your-controller.example.com"
	}
	if joinToken == "" {
		joinToken = "<enable-cluster-join-token-first>"
	}
	return fmt.Sprintf(`services:
  sing-box:
    image: %s
    container_name: sing-box
    restart: unless-stopped
    network_mode: host
    cap_add:
      - NET_ADMIN
      - NET_BIND_SERVICE
    environment:
      SBCTL_CONTROL_URL: %q
      SBCTL_JOIN_TOKEN: %q
      SBCTL_STATE_DIR: /var/lib/sing-box/sbctl
      # 可选：自定义显示名称与地区（不填则自动取主机名）
      # SBCTL_NODE_NAME: "香港 01"
      # SBCTL_NODE_REGION: "hk"
    volumes:
      - ./config.json:/etc/sing-box/config.json
      - ./sbctl-state:/var/lib/sing-box/sbctl
    command: ["-c", "/etc/sing-box/config.json", "run"]
`, image, controlURL, joinToken)
}

func (c *Control) clusterJoinResponse(cfg storedClusterJoinSettings, origin string) M {
	controlURL := strings.TrimRight(strings.TrimSpace(cfg.ControlURL), "/")
	if controlURL == "" {
		controlURL = strings.TrimRight(strings.TrimSpace(c.Settings.AgentControlURL), "/")
	}
	if controlURL == "" {
		controlURL = strings.TrimRight(strings.TrimSpace(origin), "/")
	}
	if controlURL == "" && len(c.Settings.AllowedOrigins) > 0 {
		controlURL = strings.TrimRight(strings.TrimSpace(c.Settings.AllowedOrigins[0]), "/")
	}
	groupID := strings.TrimSpace(cfg.DefaultGroupID)
	groupName := strings.TrimSpace(cfg.DefaultGroupName)
	if groupID == "" {
		groupID = "grp_default"
	}
	if groupName == "" {
		groupName = "默认分组"
	}
	region := strings.TrimSpace(cfg.DefaultRegion)
	if region == "" {
		region = "zz"
	}
	image := pinnedNodeImageWithPrefixes(c.Settings.AgentImage, c.Settings.AllowedAgentImagePrefixes)
	tok := ""
	if cfg.Enabled {
		tok = cfg.Token
	}
	var updatedAt any
	if cfg.UpdatedAt != "" {
		updatedAt = cfg.UpdatedAt
	}
	return M{
		"enabled":             cfg.Enabled,
		"join_token":          tok,
		"control_url":         controlURL,
		"default_group_id":    groupID,
		"default_group_name":  groupName,
		"default_region":      region,
		"agent_image":         image,
		"compose_env_snippet": renderClusterJoinEnvSnippet(controlURL, tok),
		"compose_yaml":        renderClusterJoinCompose(controlURL, tok, image),
		"updated_at":          updatedAt,
	}
}

func (c *Control) ClusterJoinSettings(origin string) M {
	var cfg storedClusterJoinSettings
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		cfg = loadClusterJoinTx(d, c.Vault)
	})
	return c.clusterJoinResponse(cfg, origin)
}

func (c *Control) SaveClusterJoinSettings(actor, key string, input ClusterJoinSettingsInput, origin string) M {
	region := normalizeClusterJoinRegion(input.DefaultRegion)
	groupID := strings.TrimSpace(input.DefaultGroupID)
	if groupID == "" {
		groupID = "grp_default"
	} else {
		validIdentity(groupID)
	}
	groupName := strings.TrimSpace(input.DefaultGroupName)
	if len(groupName) > 64 {
		fail("INVALID_REQUEST", "默认分组名称过长", 422)
	}
	controlURL := strings.TrimRight(strings.TrimSpace(input.ControlURL), "/")
	if controlURL != "" {
		validateAgentControlURL(controlURL)
	}
	path := "/cluster/join-token"
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, input); out != nil {
			return
		}
		cur := loadClusterJoinTx(d, c.Vault)
		if groupName == "" {
			if row := d.One("SELECT name FROM groups WHERE id=?", groupID); row != nil {
				groupName = str(row["name"])
			}
		}
		if groupName == "" {
			groupName = "默认分组"
		}
		next := storedClusterJoinSettings{
			Enabled:          input.Enabled,
			Token:            cur.Token,
			TokenHash:        cur.TokenHash,
			DefaultGroupID:   groupID,
			DefaultGroupName: groupName,
			DefaultRegion:    region,
			ControlURL:       controlURL,
			UpdatedAt:        now(),
		}
		if (next.Enabled && next.Token == "") || input.Rotate {
			fresh := token(32)
			next.Token = fresh
			next.TokenHash = hashToken(fresh)
		}
		saveClusterJoinTx(d, c.Vault, next)
		out = c.clusterJoinResponse(next, origin)
		c.remember(d, actor, key, path, input, out, 200, true)
		actionNote := fmt.Sprintf("更新集群通用接入配置（启用=%v，轮换接入码=%v）", next.Enabled, input.Rotate)
		audit(d, actor, "update_cluster_join", "controller", actionNote)
	})
	return out
}

func (c *Control) AgentJoin(input M, source string) M {
	var req agentJoinInput
	decode(canonical(input), &req)
	req.JoinToken = strings.TrimSpace(req.JoinToken)
	req.PublicKey = strings.TrimSpace(req.PublicKey)
	if len(req.JoinToken) < 32 || len(req.JoinToken) > 128 || len(req.PublicKey) < 32 || len(req.PublicKey) > 512 || strings.ContainsAny(req.PublicKey, "\r\n\x00") {
		fail("INVALID_REQUEST", "集群接入材料无效", 422)
	}
	req.Version = strings.TrimSpace(req.Version)
	if req.Version == "" {
		req.Version = "unknown"
	}
	if len(req.Version) > 80 || strings.ContainsAny(req.Version, "\r\n\x00") {
		fail("INVALID_REQUEST", "Agent 版本信息无效", 422)
	}
	req.EngineBuildID = strings.TrimSpace(req.EngineBuildID)
	if req.EngineBuildID != "" && !hashRE.MatchString(req.EngineBuildID) {
		fail("INVALID_REQUEST", "Agent 构建指纹无效", 422)
	}
	if req.Capabilities == nil {
		req.Capabilities = M{}
	}

	subjects := reserveAgentRegisterAttempt(c.Settings, "cluster_join", source)
	agentToken := token(48)
	var assignedNodeID string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cfg := loadClusterJoinTx(d, c.Vault)
		if !cfg.Enabled || cfg.TokenHash == "" || subtle.ConstantTimeCompare([]byte(hashToken(req.JoinToken)), []byte(cfg.TokenHash)) != 1 {
			fail("AGENT_JOIN_INVALID", "集群通用接入码未开启或无效", 409)
		}
		d.Exec("DELETE FROM login_failures WHERE subject IN (?,?)", subjects...)

		// Pick a clean unique node ID without overwriting existing nodes.
		baseID := ""
		if candidate := strings.TrimSpace(req.NodeID); candidate != "" && identityRE.MatchString(candidate) {
			baseID = candidate
		} else if candidate := strings.TrimSpace(req.Hostname); candidate != "" {
			baseID = sanitizeAutoNodeID(candidate)
		} else if candidate := strings.TrimSpace(req.Name); candidate != "" {
			baseID = sanitizeAutoNodeID(candidate)
		} else {
			baseID = "node"
		}
		assignedNodeID = baseID
		for tries := 0; d.One("SELECT id FROM nodes WHERE id=?", assignedNodeID) != nil; tries++ {
			if tries > 16 {
				fail("NODE_EXISTS", "无法分配唯一节点 ID", 409)
			}
			var rnd [2]byte
			_, _ = rand.Read(rnd[:])
			prefix := baseID
			if len(prefix) > 40 {
				prefix = prefix[:40]
			}
			assignedNodeID = prefix + "_" + hex.EncodeToString(rnd[:])
		}

		// Resolve source IP and public host automatically.
		peerIP := ""
		var parsedPeer netip.Addr
		if source != "" {
			host := source
			if h, _, err := net.SplitHostPort(source); err == nil {
				host = h
			}
			if a, err := netip.ParseAddr(strings.TrimSpace(host)); err == nil {
				parsedPeer = a.Unmap()
				peerIP = parsedPeer.String()
			}
		}
		mgmtAddr := peerIP
		if mgmtAddr != "" && d.One("SELECT id FROM nodes WHERE management_address=?", mgmtAddr) != nil {
			mgmtAddr = ""
		}
		publicHost := strings.TrimSpace(req.PublicHost)
		if publicHost != "" && (len(publicHost) > 253 || strings.ContainsAny(publicHost, "\r\n\x00 /")) {
			publicHost = ""
		}
		if publicHost == "" && peerIP != "" && !parsedPeer.IsLoopback() && !parsedPeer.IsPrivate() {
			publicHost = peerIP
		}

		region := strings.ToLower(strings.TrimSpace(req.Region))
		if !match(`^[a-z]{2,8}$`, region) {
			region = cfg.DefaultRegion
			if !match(`^[a-z]{2,8}$`, region) {
				region = "zz"
			}
		}
		displayName := strings.TrimSpace(req.Name)
		if displayName == "" {
			displayName = strings.TrimSpace(req.Hostname)
		}
		if displayName == "" {
			displayName = assignedNodeID
		}
		if len(displayName) > 64 {
			displayName = displayName[:64]
		}
		location := regionDefaultLocation(region)
		groupID := strings.TrimSpace(cfg.DefaultGroupID)
		groupName := strings.TrimSpace(cfg.DefaultGroupName)
		if groupID == "" {
			groupID = "grp_default"
		}
		if groupName == "" {
			groupName = "默认分组"
		}

		zeros := strings.Repeat("0", 64)
		imageDigest := "sha256:" + zeros
		if req.EngineBuildID != "" {
			imageDigest = "sha256:" + req.EngineBuildID
		}
		conn := NodeConnection{Address: mgmtAddr, Version: req.Version}
		draft := NodeDraft{
			ID:                      assignedNodeID,
			Name:                    displayName,
			Region:                  region,
			Location:                location,
			GroupID:                 groupID,
			GroupName:               groupName,
			PublicHost:              publicHost,
			SubscriptionAddressMode: "auto",
			Connection:              conn,
			Container:               "sing-box",
			ConfigDir:               "/etc/sing-box",
		}
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,public_ipv6,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			draft.ID, draft.Name, draft.Region, draft.Location, mgmtAddr, publicHost, "", "", "auto", string(canonical(conn)), "[]", zeros, imageDigest, now())
		d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", groupID, groupName)
		d.Exec("INSERT INTO group_nodes VALUES (?,?)", groupID, draft.ID)
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,0,?)", draft.ID, string(canonical(M{"auto_joined": true, "config_dir": draft.ConfigDir})))
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,public_key=excluded.public_key,version=excluded.version,capabilities_json=excluded.capabilities_json,last_seen=excluded.last_seen,state='online'",
			draft.ID, hashToken(agentToken), req.PublicKey, req.Version, string(canonical(req.Capabilities)), now(), "online")

		jobID := identifier("njob")
		jobInput := NodeJobInput{Kind: "auto_adopt", Draft: draft}
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,'auto_adopt',?,'queued',?,?,?)",
			jobID, draft.ID, encodeNodeInput(c, jobInput), now(), now())
		audit(d, "agent", "agent_join", draft.ID, "节点通过集群通用接入码自动注册并排入自动纳管")
	})

	c.hub().resetNode(assignedNodeID, true)
	c.invalidateAgentAllowlist()
	NewWorker(c, nil).ExportInventory()
	c.hub().NotifyWork()
	return M{"node_id": assignedNodeID, "agent_token": agentToken, "control_path": "/api/v1/agent/poll"}
}
