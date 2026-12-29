package sbctl

import (
	"fmt"
	"strings"
)

func alert(d *DB, key, title, description, severity string, node any) {
	d.Exec("INSERT INTO alerts(id,dedupe_key,title,description,severity,state,node_id,created_at) VALUES (?,?,?,?,?,'open',?,?) ON CONFLICT(dedupe_key) DO UPDATE SET title=excluded.title,description=excluded.description,severity=excluded.severity,state=CASE WHEN alerts.state='resolved' OR alerts.severity<>excluded.severity THEN 'open' ELSE alerts.state END", identifier("alert"), key, title, description, severity, node, now())
	notifyAlertWebhook(d.path, false)
}
func (c *Control) SubscriptionLink(actor, key, user string) M {
	var result M
	path := "/users/" + user + "/subscription-link"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		r := d.One("SELECT s.*,u.status FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE user_id=?", user)
		if r == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		if str(r["state"]) != "published" || str(r["status"]) != "active" {
			fail("NOT_READY", "订阅尚未发布或已撤销", 409)
		}
		t := str(c.Vault.Decrypt(str(r["token_ciphertext"])))
		base := c.Settings.PublicBaseURL + "/s/" + t + "/"
		if result = c.replay(d, actor, key, path, M{}); result != nil {
			if str(result["url"]) != base+"surge.conf" {
				fail("LINK_EXPIRED", "该请求对应的订阅链接已吊销，请重新获取", 409)
			}
			return
		}
		result = M{
			"url":                 base + "surge.conf",
			"adaptive_url":        strings.TrimSuffix(base, "/"),
			"mihomo_url":          base + "mihomo.yaml",
			"clash_url":           base + "clash.yaml",
			"proxies_url":         base + "proxies.yaml",
			"singbox_url":         base + "sing-box.json",
			"singbox_profile_url": base + "sing-box-profile.json",
			"v2ray_url":           base + "v2ray.txt",
		}
		var nodes []M
		_ = Attempt(func() {
			rawV2ray := c.Public.Read(t, "v2ray.txt")
			nodes = extractSubscriptionNodeURIs(rawV2ray)
		})
		if len(nodes) > 0 {
			result["nodes"] = nodes
		}
		c.remember(d, actor, key, path, M{}, result, 200, true)
		audit(d, actor, "subscription_link", user, "管理员显式获取订阅链接")
	})
	return result
}
func (c *Control) FindRequest(actor, key string) M {
	var r M
	transaction(c.Settings.ControlDB, false, func(d *DB) { r = d.One("SELECT response_json FROM idempotency WHERE admin_id=? AND key=?", actor, key) })
	if r == nil || strings.HasPrefix(str(r["response_json"]), "enc:") {
		fail("NOT_FOUND", "没有找到对应操作", 404)
	}
	result := object([]byte(str(r["response_json"])))
	if result["operation_id"] == nil {
		fail("NOT_FOUND", "请求没有异步操作", 404)
	}
	return result
}
func (c *Control) Acknowledge(actor, key, id string) M {
	var result M
	path := "/alerts/" + id + "/ack"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, M{}); result != nil {
			return
		}
		result = d.One("SELECT id,title,description,severity,state,node_id,created_at FROM alerts WHERE id=?", id)
		if result == nil {
			fail("NOT_FOUND", "告警不存在", 404)
		}
		if str(result["state"]) == "open" {
			d.Exec("UPDATE alerts SET state='acknowledged',ack_by=? WHERE id=?", actor, id)
			result["state"] = "acknowledged"
		}
		c.remember(d, actor, key, path, M{}, result, 200, false)
		audit(d, actor, "acknowledge", id, "确认告警；未更改故障状态")
	})
	return result
}

type AckAlertsBatchInput struct {
	AlertIDs []string `json:"alert_ids"`
	AckAll   bool     `json:"ack_all"`
	Reason   string   `json:"reason"`
}

func (a *AckAlertsBatchInput) Validate() {
	a.Reason = strings.TrimSpace(a.Reason)
	if len(a.Reason) > 256 {
		fail("INVALID_REQUEST", "批量确认原因长度不能超过 256 个字符", 422)
	}
	if a.AckAll {
		a.AlertIDs = nil
		return
	}
	if len(a.AlertIDs) < 1 || len(a.AlertIDs) > 200 {
		fail("INVALID_REQUEST", "请至少选择 1 条且不超过 200 条告警进行批量确认", 422)
	}
	for i := range a.AlertIDs {
		a.AlertIDs[i] = strings.TrimSpace(a.AlertIDs[i])
		validIdentity(a.AlertIDs[i])
	}
	a.AlertIDs = unique(a.AlertIDs)
}

func (c *Control) AcknowledgeBatch(actor, key string, req AckAlertsBatchInput) M {
	req.Validate()
	path := "/alerts/ack-batch"
	var result M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if result = c.replay(d, actor, key, path, req); result != nil {
			return
		}
		var acked int64
		if req.AckAll {
			acked = d.Exec("UPDATE alerts SET state='acknowledged',ack_by=? WHERE state='open'", actor)
		} else {
			for _, id := range req.AlertIDs {
				acked += d.Exec("UPDATE alerts SET state='acknowledged',ack_by=? WHERE id=? AND state='open'", actor, id)
			}
		}
		summary := req.Reason
		if summary == "" {
			if req.AckAll {
				summary = fmt.Sprintf("一键批量确认全部 %d 条未处理告警", acked)
			} else {
				summary = fmt.Sprintf("批量确认 %d 条未处理告警", acked)
			}
		}
		result = M{"acknowledged": acked}
		c.remember(d, actor, key, path, req, result, 200, false)
		audit(d, actor, "acknowledge_batch", "alerts", summary)
	})
	return result
}
