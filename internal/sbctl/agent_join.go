package sbctl

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"fmt"
	"net"
	"net/netip"
	"sbctl/internal/agent"
	"strings"
)

const clusterJoinMetaKey = agent.ClusterJoinMetaKey

type storedClusterJoinSettings = agent.StoredClusterJoinSettings
type ClusterJoinSettingsInput = agent.ClusterJoinSettingsInput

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

func isUnknownRegion(region string) bool                     { return agent.IsUnknownRegion(region) }
func isGenericLocation(loc string) bool                      { return agent.IsGenericLocation(loc) }
func loadClusterJoinTx(d *DB, v *Vault) storedClusterJoinSettings { return agent.LoadClusterJoinTx(d, v) }
func saveClusterJoinTx(d *DB, v *Vault, cfg storedClusterJoinSettings) { agent.SaveClusterJoinTx(d, v, cfg) }
func normalizeClusterJoinRegion(raw string) string           { return agent.NormalizeClusterJoinRegion(raw) }
func regionDefaultLocation(region string) string             { return agent.RegionDefaultLocation(region) }
func formatGeoLocationLabel(region string, loc ipLocation) string {
	return agent.FormatGeoLocationLabel(region, loc)
}
func inferRegionFromText(texts ...string) string             { return agent.InferRegionFromText(texts...) }
func inferNodeRegionAndLocation(geo *connectionGeo, explicitRegion string, ips []string, texts []string, fallbackRegion string) (string, string) {
	return agent.InferNodeRegionAndLocation(geo, explicitRegion, ips, texts, fallbackRegion)
}
func cleanDisplayHostname(raw string) string                 { return agent.CleanDisplayHostname(raw) }
func sanitizeAutoNodeID(raw string) string                   { return agent.SanitizeAutoNodeID(raw) }
func renderClusterJoinEnvSnippet(controlURL, joinToken string) string {
	return agent.RenderClusterJoinEnvSnippet(controlURL, joinToken)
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
      # 可选：自定义显示名称与地区（不填则自动通过 IP / 主机名识别）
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

	// Resolve source IP before entering the DB write lock so GeoIP lookup runs lock-free.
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
	publicHost := strings.TrimSpace(req.PublicHost)
	if publicHost != "" && (len(publicHost) > 253 || strings.ContainsAny(publicHost, "\r\n\x00 /")) {
		publicHost = ""
	}
	publicIPv4 := ""
	publicIPv6 := ""
	publicHostAutoInferred := false
	if peerIP != "" && !parsedPeer.IsLoopback() && !parsedPeer.IsPrivate() && !parsedPeer.IsLinkLocalUnicast() && !parsedPeer.IsUnspecified() {
		if parsedPeer.Is4() {
			publicIPv4 = peerIP
		} else if parsedPeer.Is6() {
			publicIPv6 = peerIP
		}
		if publicHost == "" {
			publicHost = peerIP
			publicHostAutoInferred = true
		}
	}
	geo, releaseGeo := c.acquireGeo()
	defer releaseGeo()

	subjects := reserveAgentRegisterAttempt(c.Settings, "cluster_join", source)
	agentToken := token(48)
	var assignedNodeID string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cfg := loadClusterJoinTx(d, c.Vault)
		if !cfg.Enabled || cfg.TokenHash == "" || subtle.ConstantTimeCompare([]byte(hashToken(req.JoinToken)), []byte(cfg.TokenHash)) != 1 {
			fail("AGENT_JOIN_INVALID", "集群通用接入码未开启或无效", 409)
		}
		d.Exec("DELETE FROM login_failures WHERE subject IN (?,?)", subjects...)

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

		// Prevent zombie node proliferation when a container without a persistent state
		// volume restarts from the same public IP: reuse the existing enabled offline node record.
		zeros := strings.Repeat("0", 64)
		if existing := d.One("SELECT n.id,n.name,n.region,n.location,n.management_address,n.public_host,n.template_hash,COALESCE(a.state,'') AS agent_state,COALESCE(a.last_seen,'') AS last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id WHERE n.id=? AND n.enabled=1", baseID); existing != nil {
			samePeer := peerIP != "" && str(existing["management_address"]) == peerIP
			wasOnline := agentOnline(str(existing["agent_state"]), str(existing["last_seen"]))
			if samePeer && !wasOnline {
				assignedNodeID = baseID
				d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,public_key=excluded.public_key,version=excluded.version,capabilities_json=excluded.capabilities_json,last_seen=excluded.last_seen,state='online'",
					assignedNodeID, hashToken(agentToken), req.PublicKey, req.Version, string(canonical(req.Capabilities)), now(), "online")
				if req.EngineBuildID != "" {
					d.Exec("UPDATE nodes SET image_digest=? WHERE id=?", "sha256:"+req.EngineBuildID, assignedNodeID)
				}
				if isUnknownRegion(str(existing["region"])) {
					reg, loc := inferNodeRegionAndLocation(geo, req.Region, []string{peerIP, publicHost}, []string{req.Name, req.Hostname, str(existing["name"]), assignedNodeID}, cfg.DefaultRegion)
					if !isUnknownRegion(reg) {
						if isGenericLocation(str(existing["location"])) {
							d.Exec("UPDATE nodes SET region=?,location=? WHERE id=?", reg, loc, assignedNodeID)
						} else {
							d.Exec("UPDATE nodes SET region=? WHERE id=?", reg, assignedNodeID)
						}
					}
				}
				if str(existing["template_hash"]) == zeros || str(existing["template_hash"]) == "" {
					hasPendingAdopt := d.One("SELECT id FROM node_jobs WHERE node_id=? AND kind='auto_adopt' AND state IN ('queued','running')", assignedNodeID) != nil
					if !hasPendingAdopt {
						if draft, _, ok := loadNodeDraftAndVersionTx(d, assignedNodeID); ok {
							jobID := identifier("njob")
							d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,'auto_adopt',?,'queued',?,?,?)",
								jobID, assignedNodeID, encodeNodeInput(c, NodeJobInput{Kind: "auto_adopt", Draft: draft}), now(), now())
						}
					}
				}
				audit(d, "agent", "agent_join_reconnect", assignedNodeID, "同来源 IP 节点通过集群接入码重连复用原记录")
				return
			}
		}

		// Check global capacity and pending auto_adopt queue depth before admitting a new node.
		const maxClusterNodes = 500
		if integer(d.Value("SELECT count(*) FROM nodes")) >= maxClusterNodes {
			fail("NODE_LIMIT", "已达到当前节点容量上限", 409)
		}
		if integer(d.Value("SELECT count(*) FROM node_jobs WHERE state IN ('queued','running')")) >= 20 {
			fail("QUEUE_BUSY", "节点管理任务队列繁忙，请稍后重试", 429)
		}

		// Pick a clean unique node ID without overwriting existing nodes.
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

		mgmtAddr := peerIP
		if mgmtAddr == "" {
			fail("CONNECTION_INVALID", "无法识别有效的节点来源 IP，拒绝自动注册", 422)
		}
		if existingOwner := d.One("SELECT id FROM nodes WHERE management_address=?", mgmtAddr); existingOwner != nil {
			fail("MANAGEMENT_ADDRESS_CONFLICT", "来源 IP 已被现有节点 "+str(existingOwner["id"])+" 占用，请避免重复接入或先清理旧节点", 409)
		}

		displayName := strings.TrimSpace(req.Name)
		if displayName == "" {
			displayName = cleanDisplayHostname(req.Hostname)
		}
		if displayName == "" {
			displayName = assignedNodeID
		}
		if len(displayName) > 64 {
			displayName = displayName[:64]
		}
		region, location := inferNodeRegionAndLocation(geo, req.Region, []string{peerIP, publicHost}, []string{displayName, req.Hostname, assignedNodeID}, cfg.DefaultRegion)

		groupID := strings.TrimSpace(cfg.DefaultGroupID)
		groupName := strings.TrimSpace(cfg.DefaultGroupName)
		if groupID == "" {
			groupID = "grp_default"
		}
		if groupName == "" {
			groupName = "默认分组"
		}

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
			PublicIPv4:              publicIPv4,
			PublicIPv6:              publicIPv6,
			SubscriptionAddressMode: "dual_stack",
			Connection:              conn,
			Container:               "sing-box",
			ConfigDir:               "/etc/sing-box",
		}
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,public_ipv4,public_ipv6,subscription_address_mode,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?)",
			draft.ID, draft.Name, draft.Region, draft.Location, mgmtAddr, publicHost, publicIPv4, publicIPv6, "dual_stack", string(canonical(conn)), "[]", zeros, imageDigest, now())
		d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", groupID, groupName)
		d.Exec("INSERT INTO group_nodes VALUES (?,?)", groupID, draft.ID)
		binding := M{"auto_joined": true, "config_dir": draft.ConfigDir}
		if publicHostAutoInferred {
			binding["public_host_auto_inferred"] = true
		}
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,0,?)", draft.ID, string(canonical(binding)))
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET token_hash=excluded.token_hash,public_key=excluded.public_key,version=excluded.version,capabilities_json=excluded.capabilities_json,last_seen=excluded.last_seen,state='online'",
			draft.ID, hashToken(agentToken), req.PublicKey, req.Version, string(canonical(req.Capabilities)), now(), "online")

		jobID := identifier("njob")
		jobInput := NodeJobInput{Kind: "auto_adopt", Draft: draft}
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,'auto_adopt',?,'queued',?,?,?)",
			jobID, draft.ID, encodeNodeInput(c, jobInput), now(), now())
		audit(d, "agent", "agent_join", draft.ID, fmt.Sprintf("节点通过集群通用接入码自动注册（地区=%s）并排入自动纳管", region))
	})

	c.hub().resetNode(assignedNodeID, true)
	c.invalidateAgentAllowlist()
	NewWorker(c, nil).ExportInventory()
	c.hub().NotifyWork()
	return M{"node_id": assignedNodeID, "agent_token": agentToken, "control_path": "/api/v1/agent/poll"}
}

func (c *Control) autoFillUnknownNodeRegions(actor string) (updated int, remaining int, changedIDs []string) {
	geo, releaseGeo := c.acquireGeo()
	defer releaseGeo()
	var candidates []M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		candidates = d.Rows("SELECT id,name,region,location,management_address,public_host,public_ipv4,public_ipv6 FROM nodes WHERE enabled=1")
	})
	type regionPatch struct {
		id              string
		region          string
		location        string
		replaceLocation bool
	}
	patches := []regionPatch{}
	for _, n := range candidates {
		curRegion := str(n["region"])
		curLoc := str(n["location"])
		if !isUnknownRegion(curRegion) && !isGenericLocation(curLoc) {
			continue
		}
		if !isUnknownRegion(curRegion) && isGenericLocation(curLoc) {
			loc := regionDefaultLocation(curRegion)
			if !isGenericLocation(loc) {
				patches = append(patches, regionPatch{
					id:              str(n["id"]),
					region:          strings.ToLower(strings.TrimSpace(curRegion)),
					location:        loc,
					replaceLocation: true,
				})
			}
			continue
		}
		reg, loc := inferNodeRegionAndLocation(
			geo,
			"",
			[]string{str(n["management_address"]), str(n["public_ipv4"]), str(n["public_ipv6"]), str(n["public_host"])},
			[]string{str(n["name"]), str(n["id"])},
			"zz",
		)
		if !isUnknownRegion(reg) {
			patches = append(patches, regionPatch{
				id:              str(n["id"]),
				region:          reg,
				location:        loc,
				replaceLocation: isGenericLocation(curLoc),
			})
		} else {
			remaining++
		}
	}
	if len(patches) == 0 {
		return 0, remaining, []string{}
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for _, p := range patches {
			var affected int64
			if p.replaceLocation {
				affected = d.Exec(
					"UPDATE nodes SET region=?,location=? WHERE id=? AND (lower(trim(region)) IN ('','zz','unassigned','unknown') OR lower(trim(location)) IN ('','自动接入','待设置','zz','unassigned'))",
					p.region, p.location, p.id,
				)
			} else {
				affected = d.Exec(
					"UPDATE nodes SET region=? WHERE id=? AND lower(trim(region)) IN ('','zz','unassigned','unknown')",
					p.region, p.id,
				)
			}
			if affected > 0 {
				changedIDs = append(changedIDs, p.id)
			}
		}
		if len(changedIDs) > 0 {
			audit(d, actor, "auto_detect_regions", "controller", fmt.Sprintf("自动识别并补全 %d 台节点地区信息", len(changedIDs)))
		}
	})
	for _, id := range changedIDs {
		c.hub().invalidateAgentAuth(id)
	}
	return len(changedIDs), remaining, changedIDs
}

func (c *Control) AutoDetectNodeRegions(actor, key string) M {
	path := "/nodes/auto-regions"
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		out = c.replay(d, actor, key, path, M{})
	})
	if out != nil {
		return out
	}
	updated, remaining, changedIDs := c.autoFillUnknownNodeRegions(actor)
	if changedIDs == nil {
		changedIDs = []string{}
	}
	out = M{
		"updated_count":   updated,
		"remaining_count": remaining,
		"updated_ids":     changedIDs,
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if prev := c.replay(d, actor, key, path, M{}); prev != nil {
			out = prev
			return
		}
		c.remember(d, actor, key, path, M{}, out, 200, false)
	})
	return out
}