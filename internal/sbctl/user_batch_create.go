package sbctl

import (
	"fmt"
	"time"
)

type BatchUserItem struct {
	DisplayName string `json:"display_name"`
	Note        string `json:"note"`
}

type BatchCreateUsersInput struct {
	Users           []BatchUserItem `json:"users"`
	GroupIDs        []string        `json:"group_ids,omitempty"`
	Endpoints       []EndpointGrant `json:"endpoints,omitempty"`
	ExpiresAt       *string         `json:"expires_at,omitempty"`
	QuotaLimitBytes string          `json:"quota_limit_bytes,omitempty"`
	QuotaResetDay   int             `json:"quota_reset_day,omitempty"`
}

func (b *BatchCreateUsersInput) Validate() {
	if len(b.Users) < 1 || len(b.Users) > 50 {
		fail("INVALID_REQUEST", "每次批量创建请填写 1 至 50 位用户", 422)
	}
	base := CreateUser{DisplayName: "validate", GroupIDs: b.GroupIDs, Endpoints: b.Endpoints, ExpiresAt: b.ExpiresAt, QuotaLimitBytes: b.QuotaLimitBytes, QuotaResetDay: b.QuotaResetDay}
	base.Validate()
	b.GroupIDs = base.GroupIDs
	b.Endpoints = base.Endpoints
	b.ExpiresAt = base.ExpiresAt
	b.QuotaLimitBytes = base.QuotaLimitBytes
	b.QuotaResetDay = base.QuotaResetDay
	for i := range b.Users {
		item := CreateUser{DisplayName: b.Users[i].DisplayName, Note: b.Users[i].Note, GroupIDs: b.GroupIDs, Endpoints: b.Endpoints}
		item.Validate()
		b.Users[i].DisplayName = item.DisplayName
		b.Users[i].Note = item.Note
	}
}

func (c *Control) BatchCreateUsers(actor, key string, req BatchCreateUsersInput) M {
	req.Validate()
	path := "/users/batch"
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, req); result != nil {
			return
		}
		activeCount := integer(d.Value("SELECT count(*) FROM users WHERE status<>'disabled'"))
		if activeCount+int64(len(req.Users)) > int64(c.Settings.MaxUsers) {
			fail("USER_LIMIT", "批量新增后将超过当前用户容量上限", 409)
		}
		nodeRows, wantedByNode, orderedNodeIDs := resolveSelectionTargets(d, req.GroupIDs, req.Endpoints, true)
		uniqueNodes := make([]string, 0, len(orderedNodeIDs))
		nodes := make([]M, 0, len(orderedNodeIDs))
		nodeEndpoints := make([][]Endpoint, 0, len(orderedNodeIDs))
		for _, nid := range orderedNodeIDs {
			eps := sortedEndpointSlice(wantedByNode[nid])
			if len(eps) == 0 {
				continue
			}
			if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", nid)) > 0 {
				fail("NODE_BUSY", "所选节点正在更新管理配置，请稍后添加用户", 409)
			}
			uniqueNodes = append(uniqueNodes, nid)
			nodes = append(nodes, nodeRows[nid])
			nodeEndpoints = append(nodeEndpoints, eps)
		}
		if len(nodes) == 0 {
			fail("GRANT_EMPTY", "所选节点或分组没有通过当前配置验证的授权入口")
		}
		createdIDs := make([]string, 0, len(req.Users))
		createdAt := now()
		for _, item := range req.Users {
			uid := identifier("usr")
			createdIDs = append(createdIDs, uid)
			d.Exec("INSERT INTO users VALUES (?,?,?,?,?,?)", uid, item.DisplayName, item.Note, "provisioning", 1, createdAt)
			if req.ExpiresAt != nil || (req.QuotaLimitBytes != "" && req.QuotaLimitBytes != "0") || req.QuotaResetDay > 0 {
				var expVal any
				if req.ExpiresAt != nil {
					expVal = *req.ExpiresAt
				}
				cycle := userQuotaCycleKey(time.Now(), req.QuotaResetDay)
				d.Exec("INSERT INTO user_management(user_id,version,expires_at,quota_limit_bytes,quota_reset_day,quota_reset_cycle) VALUES (?,0,?,?,?,?) ON CONFLICT(user_id) DO UPDATE SET expires_at=excluded.expires_at,quota_limit_bytes=excluded.quota_limit_bytes,quota_reset_day=excluded.quota_reset_day,quota_reset_cycle=excluded.quota_reset_cycle", uid, expVal, req.QuotaLimitBytes, req.QuotaResetDay, cycle)
			}
			for _, g := range unique(req.GroupIDs) {
				d.Exec("INSERT INTO grants VALUES (?,?)", uid, g)
			}
			for _, ep := range req.Endpoints {
				d.Exec("INSERT INTO user_inbound_grants(user_id,node_id,inbound_id) VALUES (?,?,?)", uid, ep.NodeID, ep.InboundID)
			}
			for i, n := range nodes {
				for _, ep := range nodeEndpoints[i] {
					c.credential(d, uid, n, ep, nil)
				}
			}
			t := token(48)
			d.Exec("INSERT INTO subscriptions VALUES (?,?,?,?,?,0)", uid, hash([]byte(t)), c.Vault.Encrypt(t), 1, "pending")
		}
		opID := identifier("op")
		subject := fmt.Sprintf("批量创建 %d 位用户", len(createdIDs))
		d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES (?,'batch_create_users',NULL,?,'queued',10,?)", opID, subject, createdAt)
		putMeta(d, "batch-users:"+opID, string(canonical(createdIDs)))
		for _, nid := range unique(uniqueNodes) {
			d.Exec("INSERT INTO operation_targets VALUES (?,?,?,?,NULL)", opID, nid, "queued", "等待执行")
			d.Exec("INSERT INTO outbox(id,operation_id,node_id,priority,state,next_attempt_at) VALUES (?,?,?,?,?,?)", identifier("task"), opID, nid, 10, "queued", timestamp())
		}
		result = M{"operation_id": opID, "user_ids": createdIDs, "count": len(createdIDs)}
		c.remember(d, actor, key, path, req, result, 202, false)
		audit(d, actor, "batch_create_users", opID, fmt.Sprintf("批量创建 %d 位用户并提交 %d 台节点聚合下发", len(createdIDs), len(unique(uniqueNodes))))
	})
	c.hub().NotifyWork()
	return result
}
