package sbctl

import (
	"fmt"
	"strings"
	"time"
)

type UpgradeInboundUserItem struct {
	LocalName       string   `json:"local_name,omitempty"`
	Action          string   `json:"action"`
	DisplayName     string   `json:"display_name,omitempty"`
	Note            string   `json:"note,omitempty"`
	GroupIDs        []string `json:"group_ids,omitempty"`
	ExpiresAt       *string  `json:"expires_at,omitempty"`
	QuotaLimitBytes string   `json:"quota_limit_bytes,omitempty"`
	QuotaResetDay   int      `json:"quota_reset_day,omitempty"`
	TargetUserID    string   `json:"target_user_id,omitempty"`
}

type UpgradeInboundUsersInput struct {
	Items  []UpgradeInboundUserItem `json:"items"`
	Reason string                   `json:"reason,omitempty"`
}

func (u *UpgradeInboundUsersInput) Validate() {
	if len(u.Items) < 1 || len(u.Items) > 50 {
		fail("INVALID_REQUEST", "每次升级请选择 1 至 50 条本地密码或用户项", 422)
	}
	u.Reason = strings.TrimSpace(u.Reason)
	if len(u.Reason) > 160 {
		fail("INVALID_REQUEST", "升级备注不能超过 160 个字符", 422)
	}
	for i := range u.Items {
		item := &u.Items[i]
		item.LocalName = strings.TrimSpace(item.LocalName)
		item.Action = strings.TrimSpace(item.Action)
		switch item.Action {
		case "create_user":
			checkCreate := CreateUser{
				DisplayName:     item.DisplayName,
				Note:            item.Note,
				GroupIDs:        item.GroupIDs,
				Endpoints:       []EndpointGrant{{NodeID: "node_check", InboundID: "*"}},
				ExpiresAt:       item.ExpiresAt,
				QuotaLimitBytes: item.QuotaLimitBytes,
				QuotaResetDay:   item.QuotaResetDay,
			}
			checkCreate.Validate()
			item.DisplayName = checkCreate.DisplayName
			item.Note = checkCreate.Note
			item.GroupIDs = checkCreate.GroupIDs
			item.ExpiresAt = checkCreate.ExpiresAt
			item.QuotaLimitBytes = checkCreate.QuotaLimitBytes
			item.QuotaResetDay = checkCreate.QuotaResetDay
		case "attach_user":
			item.TargetUserID = strings.TrimSpace(item.TargetUserID)
			validIdentity(item.TargetUserID)
		default:
			fail("INVALID_REQUEST", "升级动作仅支持 create_user 或 attach_user", 422)
		}
	}
}

// extractInboundLocalEntries inspects a sing-box inbound object from node_config_snapshots
// and returns safe metadata for every local password/UUID entry (including legacy single-password
// inbounds) without ever exposing plaintext credentials.
func extractInboundLocalEntries(in M) ([]string, []M) {
	names := []string{}
	entries := []M{}
	unnamed := 0
	for _, rawUser := range array(in["users"]) {
		u := mapping(rawUser)
		name := strings.TrimSpace(str(u["name"]))
		if strings.HasPrefix(name, "usr_") || name == "sys_probe" {
			continue
		}
		kind := "named"
		if name == "" {
			unnamed++
			name = fmt.Sprintf("未命名 #%d", unnamed)
			kind = "unnamed"
		}
		hasPass := strings.TrimSpace(str(u["password"])) != ""
		hasUUID := strings.TrimSpace(str(u["uuid"])) != ""
		names = append(names, name)
		entries = append(entries, M{
			"index":        len(entries),
			"name":         name,
			"kind":         kind,
			"has_password": hasPass,
			"has_uuid":     hasUUID,
		})
	}
	// Detect legacy single-password inbound (e.g. Shadowsocks / Trojan / AnyTLS with top-level password and no users[]).
	if len(array(in["users"])) == 0 && strings.TrimSpace(str(in["password"])) != "" {
		names = append(names, "单密码入口")
		entries = append(entries, M{
			"index":        0,
			"name":         "单密码入口",
			"kind":         "single_password",
			"has_password": true,
			"has_uuid":     false,
		})
	}
	return names, entries
}

func inboundUpgradeCapability(item M, rawInbound M, localCount int) string {
	enabled := boolean(item["enabled"])
	protocol := str(item["protocol"])
	if !enabled || !isManagedProtocol(protocol) || item["retirement"] != nil {
		return "none"
	}
	managed := boolean(item["managed"])
	if managed {
		if localCount > 0 {
			return "ready_to_promote"
		}
		return "none"
	}
	grantable := false
	if rawInbound != nil {
		grantable = isGrantableInbound(rawInbound)
	} else {
		switch protocol {
		case "anytls", "tuic", "hysteria2", "trojan", "vless":
			grantable = boolean(item["tls"])
		case "vmess":
			grantable = true
		case "shadowsocks":
			grantable = strings.HasPrefix(str(item["method"]), "2022-")
		}
	}
	if grantable {
		return "auto_join_and_promote"
	}
	if localCount > 0 || protocol == "shadowsocks" {
		return "needs_multiuser_config"
	}
	return "none"
}

// UpgradeInboundUsers promotes existing local passwords on a managed inbound into
// first-class sbctl panel users (creating new user accounts or attaching to existing users),
// issuing unique per-user credentials so each user gains independent traffic accounting,
// quotas, expiry enforcement, subscription links and self-service portal access.
func (c *Control) UpgradeInboundUsers(actor, key, nodeID, inboundID string, req UpgradeInboundUsersInput) M {
	validIdentity(nodeID)
	validIdentity(inboundID)
	req.Validate()
	path := "/nodes/" + nodeID + "/inbounds/" + inboundID + "/upgrade-users"
	var out M
	var affectedUsers []string
	replayed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, req); out != nil {
			replayed = true
			return
		}
		node := d.One("SELECT * FROM nodes WHERE id=?", nodeID)
		if node == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		if integer(node["enabled"]) == 0 {
			fail("NODE_DISABLED", "节点已暂停，请先恢复启用再升级协议用户", 409)
		}
		if hasMutatingNodeJob(d, nodeID) {
			fail("NODE_BUSY", "节点正在更新管理配置，请完成后再升级用户", 409)
		}
		var targetEP Endpoint
		found := false
		for _, ep := range grantableEndpoints(d, node) {
			if ep.InboundID == inboundID {
				targetEP = ep
				found = true
				break
			}
		}
		if !found {
			fail("INBOUND_NOT_GRANTABLE", "该协议入口尚未加入订阅托管、不存在或正在退役，请先加入订阅后再升级用户", 409)
		}

		// Capacity check for newly created users.
		createCount := int64(0)
		for _, item := range req.Items {
			if item.Action == "create_user" {
				createCount++
			}
		}
		if createCount > 0 {
			activeCount := integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'"))
			if activeCount+createCount > int64(c.Settings.MaxUsers) {
				fail("USER_LIMIT", "升级创建后将超过当前用户容量上限", 409)
			}
		}

		createdUsers := []M{}
		attachedUsers := []M{}
		opIDs := []string{}
		createdAt := now()
		summaryReason := req.Reason
		if summaryReason == "" {
			summaryReason = fmt.Sprintf("将节点 %s 入口 %s 的本地密码升级为用户级托管", nodeID, targetEP.Tag)
		}

		for _, item := range req.Items {
			if item.Action == "create_user" {
				endpoints := []EndpointGrant{{NodeID: nodeID, InboundID: inboundID}}
				nodeRows, wantedByNode, orderedNodeIDs := resolveSelectionTargets(d, item.GroupIDs, endpoints, true)
				targetNodes := make([]string, 0, len(orderedNodeIDs))
				for _, nid := range orderedNodeIDs {
					if len(wantedByNode[nid]) == 0 {
						continue
					}
					if hasMutatingNodeJob(d, nid) {
						fail("NODE_BUSY", "所选节点正在更新管理配置，请稍后重试", 409)
					}
					targetNodes = append(targetNodes, nid)
				}
				uid := identifier("usr")
				note := item.Note
				if note == "" && item.LocalName != "" {
					note = fmt.Sprintf("升级自本地入口 %s (%s)", targetEP.Tag, item.LocalName)
				}
				d.Exec("INSERT INTO users VALUES (?,?,?,?,?,?)", uid, item.DisplayName, note, "provisioning", 1, createdAt)
				if item.ExpiresAt != nil || (item.QuotaLimitBytes != "" && item.QuotaLimitBytes != "0") || item.QuotaResetDay > 0 {
					var expVal any
					if item.ExpiresAt != nil {
						expVal = *item.ExpiresAt
					}
					cycle := userQuotaCycleKey(time.Now(), item.QuotaResetDay)
					d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes,quota_reset_day,quota_reset_cycle) VALUES (?,0,?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET expires_at=excluded.expires_at,quota_limit_bytes=excluded.quota_limit_bytes,quota_reset_day=excluded.quota_reset_day,quota_reset_cycle=excluded.quota_reset_cycle",
						uid, expVal, item.QuotaLimitBytes, item.QuotaResetDay, cycle)
				}
				for _, gid := range unique(item.GroupIDs) {
					d.Exec("INSERT OR IGNORE INTO grants VALUES (?,?)", uid, gid)
				}
				d.Exec("INSERT OR IGNORE INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, nodeID, inboundID)
				for _, nid := range targetNodes {
					n := nodeRows[nid]
					for _, ep := range sortedEndpointSlice(wantedByNode[nid]) {
						c.credential(d, uid, n, ep, nil)
					}
				}
				t := token(48)
				d.Exec("INSERT INTO subscriptions VALUES (?,?,?,?,?,0)", uid, hash([]byte(t)), c.Vault.Encrypt(t), 1, "pending")
				opID := operation(d, "create_user", uid, item.DisplayName, targetNodes, 10)
				audit(d, actor, "upgrade_inbound_user", uid, summaryReason)
				createdUsers = append(createdUsers, M{
					"id":           uid,
					"display_name": item.DisplayName,
					"note":         note,
					"operation_id": opID,
				})
				opIDs = append(opIDs, opID)
				affectedUsers = append(affectedUsers, uid)
				continue
			}

			// attach_user
			uid := item.TargetUserID
			u := userManagement(d, uid)
			if u["archived_at"] != nil {
				fail("USER_ARCHIVED", "目标用户已归档，请先恢复后再绑定: "+str(u["display_name"]), 409)
			}
			if str(u["status"]) == "disabled" {
				fail("USER_DISABLED", "目标用户已禁用，请先启用后再绑定: "+str(u["display_name"]), 409)
			}
			d.Exec("INSERT OR IGNORE INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, nodeID, inboundID)
			opID := ""
			if d.One("SELECT 1 FROM credentials WHERE user_id=? AND node_id=? AND inbound_id=? AND revoked=0", uid, nodeID, inboundID) == nil {
				c.credential(d, uid, node, targetEP, nil)
				d.Exec("UPDATE users SET revision=revision+1,status='provisioning' WHERE id=?", uid)
				d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
				opID = operation(d, "update_grants", uid, str(u["display_name"]), []string{nodeID}, 10)
				audit(d, actor, "upgrade_inbound_user", uid, summaryReason)
				opIDs = append(opIDs, opID)
				affectedUsers = append(affectedUsers, uid)
			}
			attachedUsers = append(attachedUsers, M{
				"id":           uid,
				"display_name": str(u["display_name"]),
				"operation_id": opID,
			})
		}

		out = M{
			"node_id":        nodeID,
			"inbound_id":     inboundID,
			"created_users":  createdUsers,
			"attached_users": attachedUsers,
			"operation_ids":  opIDs,
		}
		c.remember(d, actor, key, path, req, out, 200, false)
		audit(d, actor, "upgrade_inbound_users", nodeID, fmt.Sprintf("%s（新建 %d 位，绑定 %d 位）", summaryReason, len(createdUsers), len(attachedUsers)))
	})
	if !replayed {
		for _, uid := range affectedUsers {
			c.hub().invalidatePublish(uid)
		}
		c.hub().NotifyWork()
	}
	return out
}
