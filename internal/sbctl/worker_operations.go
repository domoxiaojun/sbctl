package sbctl

import (
	"fmt"
	"strings"
)

func (c *Control) reconcileOperations(nodeViews []M, telemetryNodes M) {
	var toDrain []M
	var toResume []string
	// Read-only pre-check: avoid opening a BEGIN IMMEDIATE write transaction every 5s when idle.
	needsOpsOrAlertsWrite := false
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.One("SELECT 1 FROM operations WHERE state NOT IN ('completed','superseded') AND kind NOT IN ('retire_inbound','retire_node') LIMIT 1") != nil {
			needsOpsOrAlertsWrite = true
			return
		}
		openAlerts := map[string]string{}
		for _, a := range d.Rows("SELECT dedupe_key,severity FROM alerts WHERE (dedupe_key >= 'telemetry:' AND dedupe_key < 'telemetry;' OR dedupe_key >= 'billing:' AND dedupe_key < 'billing;') AND state<>'resolved'") {
			openAlerts[str(a["dedupe_key"])] = str(a["severity"])
		}
		billingBases := map[string]string{}
		for _, m := range d.Rows("SELECT key,value FROM meta WHERE key >= 'billing-basis:' AND key < 'billing-basis;'") {
			billingBases[strings.TrimPrefix(str(m["key"]), "billing-basis:")] = str(m["value"])
		}
		for _, n := range nodeViews {
			id := str(n["id"])
			b := mapping(n["billing"])
			pct := integer(b["auto_drain_percent"])
			quota := bytesInt(b["quota_bytes"])
			used := bytesInt(b["used_bytes"])
			belowDrain := belowDrainLimit(used, quota, pct)
			if !boolean(n["enabled"]) {
				if openAlerts["telemetry:"+id] != "" {
					needsOpsOrAlertsWrite = true
					return
				}
				if boolean(b["auto_drained"]) && belowDrain && canResumeBilling(b, str(d.Value("SELECT value FROM meta WHERE key=?", "auto-drain:"+id))) {
					toResume = append(toResume, id)
				}
				continue
			}
			q := mapping(n["quality"])
			if q["freshness"] != "current" || q["integrity_state"] != "ok" {
				if str(mapping(telemetryNodes[id])["error_code"]) != "LEDGER_CHANGED" && openAlerts["telemetry:"+id] != "medium" {
					needsOpsOrAlertsWrite = true
					return
				}
			} else if openAlerts["telemetry:"+id] != "" {
				needsOpsOrAlertsWrite = true
				return
			}
			basis, _ := billingBasisHash(b)
			if basis != "" && billingBases[id] != basis {
				needsOpsOrAlertsWrite = true
				return
			}
			curBillingSev := openAlerts["billing:"+id]
			switch str(b["state"]) {
			case "exceeded":
				if curBillingSev != "high" {
					needsOpsOrAlertsWrite = true
					return
				}
			case "warning":
				if curBillingSev == "" {
					needsOpsOrAlertsWrite = true
					return
				}
				if curBillingSev == "high" && b["completeness"] != "partial" {
					needsOpsOrAlertsWrite = true
					return
				}
			case "normal", "unconfigured":
				if curBillingSev != "" {
					needsOpsOrAlertsWrite = true
					return
				}
			}
			if pct >= 50 && !belowDrain {
				toDrain = append(toDrain, M{"id": id, "percent": b["used_percent"], "threshold": pct})
			}
		}
	})
	if needsOpsOrAlertsWrite {
		toDrain = nil
		toResume = nil
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			for _, op := range d.Rows("SELECT o.*,COALESCE(s.state,'') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.state NOT IN ('completed','superseded') AND o.kind NOT IN ('retire_inbound','retire_node')") {
				states := []string{}
				for _, r := range d.Rows("SELECT state FROM operation_targets WHERE operation_id=?", op["id"]) {
					states = append(states, str(r["state"]))
				}
				all := func(allowed ...string) bool {
					if len(states) == 0 {
						return false
					}
					for _, v := range states {
						if !contains(allowed, v) {
							return false
						}
					}
					return true
				}
				subsReady := false
				if op["kind"] == "batch_create_users" {
					var batchUIDs []string
					if raw := str(d.Value("SELECT value FROM meta WHERE key=?", "batch-users:"+str(op["id"]))); raw != "" {
						decode([]byte(raw), &batchUIDs)
					}
					subsReady = len(batchUIDs) > 0
					for _, uid := range batchUIDs {
						uRow := d.One("SELECT u.status,s.state AS sub_state FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=?", uid)
						if uRow == nil || str(uRow["status"]) == "disabled" {
							continue
						}
						wanted := "published"
						if d.One("SELECT 1 FROM credentials WHERE user_id=? AND revoked=0 LIMIT 1", uid) == nil {
							wanted = "revoked"
						}
						if str(uRow["sub_state"]) != wanted {
							subsReady = false
							break
						}
					}
				} else {
					expected := "published"
					if op["kind"] == "disable_user" || d.One("SELECT 1 FROM credentials WHERE user_id=? AND revoked=0 LIMIT 1", op["user_id"]) == nil {
						expected = "revoked"
					}
					subsReady = op["subscription_state"] == expected
				}
				state := "running"
				switch {
				case (all("verified", "superseded") || len(states) == 0) && (contains(states, "superseded") || (op["kind"] != "batch_create_users" && !operationCurrent(d, op))):
					state = "superseded"
				case (all("verified") || len(states) == 0) && subsReady:
					state = "completed"
				case contains(states, "failed") || contains(states, "revoke_blocked"):
					state = "failed"
				case contains(states, "verified"):
					state = "partial"
				}
				d.Exec("UPDATE operations SET state=? WHERE id=?", state, op["id"])
			}
			for _, n := range nodeViews {
				id := str(n["id"])
				b := mapping(n["billing"])
				pct := integer(b["auto_drain_percent"])
				quota := bytesInt(b["quota_bytes"])
				used := bytesInt(b["used_bytes"])
				belowDrain := belowDrainLimit(used, quota, pct)
				if !boolean(n["enabled"]) {
					d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "telemetry:"+id)
					if boolean(b["auto_drained"]) && belowDrain && canResumeBilling(b, str(d.Value("SELECT value FROM meta WHERE key=?", "auto-drain:"+id))) {
						toResume = append(toResume, id)
					}
					continue
				}
				q := mapping(n["quality"])
				if q["freshness"] != "current" || q["integrity_state"] != "ok" {
					if str(mapping(telemetryNodes[id])["error_code"]) != "LEDGER_CHANGED" {
						alert(d, "telemetry:"+id, "节点统计需关注", "统计尚未就绪、过期或累计异常；已记录历史保留", "medium", id)
					}
				} else {
					d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "telemetry:"+id)
				}
				billingKey := "billing:" + id
				allowDowngrade := reconcileBillingBasis(d, id, b)
				sourceLabel := "代理入口"
				if str(b["source"]) == "host_interface" {
					sourceLabel = "宿主机网卡"
				}
				switch str(b["state"]) {
				case "exceeded":
					alert(d, billingKey, sourceLabel+"用量已达月配额", "本周期已记录的"+sourceLabel+"用量已达到或超过设定配额", "high", id)
				case "warning":
					if !allowDowngrade && b["completeness"] == "partial" && d.One("SELECT 1 FROM alerts WHERE dedupe_key=? AND severity='high' AND state<>'resolved'", billingKey) != nil {
						continue
					}
					alert(d, billingKey, sourceLabel+"用量接近月配额", "本周期已记录的"+sourceLabel+"用量已达到预警阈值", "medium", id)
				case "normal", "unconfigured":
					d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", billingKey)
				}
				if pct >= 50 && !belowDrain {
					toDrain = append(toDrain, M{"id": id, "percent": b["used_percent"], "threshold": pct})
				}
			}
		})
	}
	for _, item := range toDrain {
		autoDrainNode(c, str(item["id"]), fmt.Sprintf("本周期用量已达 %v%%（熔断阈值 %d%%），系统自动暂停并排空节点凭据", item["percent"], integer(item["threshold"])))
	}
	for _, nid := range toResume {
		autoResumeDrainedNode(c, nid, "进入新计费周期或配额阈值调整，自动恢复已熔断节点并补发用户凭据")
	}
}
