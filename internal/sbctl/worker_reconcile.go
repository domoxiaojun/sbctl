package sbctl

import (
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

type reconcileExpiryUser struct {
	id          string
	displayName string
	status      string
	expiresAt   string
	soon        bool
}

type reconcileQuotaItem struct {
	id   string
	view UserQuotaView
}

type publishCandidate struct {
	uid         string
	fingerprint string
	revision    int64
	pubRev      int64
	state       string
}

type userinfoSyncCandidate struct {
	uid       string
	tokenHash string
	userinfo  string
}

func (w *Worker) Reconcile() {
	c := w.Control
	c.reconcileNodeFailover()
	rawTotals, totalsErr := loadManagedUserTotals(c.Settings.TrafficDB)
	if totalsErr != nil {
		logInternalError("reconcile_user_quota", totalsErr)
	} else {
		c.reconcileMonthlyUserQuotas(time.Now(), rawTotals)
	}

	nowTime := time.Now()
	quotaViews := w.reconcileUserLifecycles(rawTotals, totalsErr, nowTime)
	w.reconcilePublicSubscriptions(quotaViews)

	v := Views{c.Settings}
	toDrain, toResume := w.reconcileOperationsAndNodeBilling(v.Telemetry(), v.Nodes())
	for _, item := range toDrain {
		autoDrainNode(c, str(item["id"]), fmt.Sprintf("本周期用量已达 %v%%（熔断阈值 %d%%），系统自动暂停并排空节点凭据", item["percent"], integer(item["threshold"])))
	}
	for _, nid := range toResume {
		autoResumeDrainedNode(c, nid, "进入新计费周期或配额阈值调整，自动恢复已熔断节点并补发用户凭据")
	}
}

func (w *Worker) reconcileUserLifecycles(rawTotals map[string]rawManagedTraffic, totalsErr error, nowTime time.Time) map[string]UserQuotaView {
	c := w.Control
	var expiredUsers []string
	var expiryUsers []reconcileExpiryUser
	var quotaExceeded []reconcileQuotaItem
	var quotaAlerts []reconcileQuotaItem
	var quotaViews map[string]UserQuotaView
	if totalsErr == nil {
		quotaViews = map[string]UserQuotaView{}
	}
	nowISO := now()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		var baselines map[string]userQuotaBaseline
		if totalsErr == nil {
			baselines = loadUserQuotaBaselines(d, "")
		}
		for _, r := range d.Rows("SELECT u.id,u.display_name,u.status,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes FROM users u LEFT JOIN user_management m ON m.user_id=u.id") {
			uid := str(r["id"])
			status := str(r["status"])
			expRaw := str(r["expires_at"])
			var q UserQuotaView
			if totalsErr == nil {
				q = computeUserQuotaView(rawTotals[uid], baselines[uid], str(r["quota_limit_bytes"]))
				quotaViews[uid] = q
			}
			if status == "disabled" {
				expiryUsers = append(expiryUsers, reconcileExpiryUser{uid, str(r["display_name"]), status, expRaw, false})
				continue
			}
			expired := false
			expiringSoon := false
			if expRaw != "" {
				if exp, err := time.Parse(time.RFC3339Nano, expRaw); err == nil {
					if !stamp(nowISO).Before(exp) {
						expiredUsers = append(expiredUsers, uid)
						expired = true
					} else if exp.Sub(nowTime.UTC()) <= userExpiryWarningWindow {
						expiringSoon = true
					}
				}
			}
			expiryUsers = append(expiryUsers, reconcileExpiryUser{uid, str(r["display_name"]), status, expRaw, expiringSoon})
			if totalsErr != nil {
				continue
			}
			if !expired && q.State == "exceeded" {
				quotaExceeded = append(quotaExceeded, reconcileQuotaItem{uid, q})
				continue
			}
			quotaAlerts = append(quotaAlerts, reconcileQuotaItem{uid, q})
		}
	})
	for _, uid := range expiredUsers {
		c.autoDisableExpiredUser(uid, "已到达设定到期时间，系统自动禁用并吊销订阅")
	}
	for _, item := range quotaExceeded {
		c.autoDisableQuotaUser(item.id, item.view)
	}
	var pendingRevokes []M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		pendingRevokes = d.Rows("SELECT user_id FROM subscriptions WHERE state='revoke_pending'")
	})
	for _, r := range pendingRevokes {
		c.RevokeSubscription(str(r["user_id"]))
	}

	var openQuotaAlerts map[string]bool
	var openExpiryAlerts map[string]bool
	needQuotaSync := false
	needExpirySync := false
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		openQuotaAlerts = map[string]bool{}
		for _, a := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key >= 'user-quota:' AND dedupe_key < 'user-quota;' AND state<>'resolved'") {
			openQuotaAlerts[str(a["dedupe_key"])] = true
		}
		for _, item := range quotaAlerts {
			if item.view.State == "warning" || openQuotaAlerts["user-quota:"+item.id] {
				needQuotaSync = true
				break
			}
		}
		openExpiryAlerts = map[string]bool{}
		for _, a := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key >= 'user-expiry:' AND dedupe_key < 'user-expiry;' AND state<>'resolved'") {
			openExpiryAlerts[str(a["dedupe_key"])] = true
		}
		for _, item := range expiryUsers {
			if item.soon || openExpiryAlerts["user-expiry:"+item.id] {
				needExpirySync = true
				break
			}
		}
	})
	if needQuotaSync || needExpirySync {
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if needQuotaSync {
				for _, item := range quotaAlerts {
					if item.view.State == "warning" || openQuotaAlerts["user-quota:"+item.id] {
						reconcileSampledQuotaNotice(d, item.id, rawTotals[item.id])
					}
				}
			}
			if needExpirySync {
				for _, item := range expiryUsers {
					if item.soon || openExpiryAlerts["user-expiry:"+item.id] {
						row := d.One("SELECT u.display_name,u.status,m.expires_at FROM users u LEFT JOIN user_management m ON m.user_id=u.id WHERE u.id=?", item.id)
						if row != nil {
							reconcileUserExpiryAlert(d, item.id, str(row["display_name"]), str(row["status"]), str(row["expires_at"]), nowTime)
						}
					}
				}
			}
		})
	}
	return quotaViews
}

func (w *Worker) reconcilePublicSubscriptions(quotaViews map[string]UserQuotaView) {
	c := w.Control
	var liveIndex M
	indexErr := Attempt(func() { liveIndex = c.Public.Current() })
	var usersToPublish []M
	var staleRevocations []M
	var globalPubSig string
	credsByUser := map[string][]M{}
	grantsByUser := map[string][]string{}
	directGrantsByUser := map[string][]string{}
	openSubAlerts := map[string]bool{}
	mgmtByUser := map[string]M{}
	lastSyncByUser := map[string]string{}
	var sharedPubCtx *publishSharedContext

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		usersToPublish = d.Rows("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.status<>'disabled'")
		// Older versions could mark a disable complete before switching
		// the public index. Repair leftover links without duplicating history.
		if indexErr == nil && len(liveIndex) > 0 {
			for _, row := range d.Rows("SELECT s.user_id,s.token_hash FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE u.status='disabled' AND s.state='revoked'") {
				key := str(row["token_hash"])
				if liveIndex[key] != nil {
					staleRevocations = append(staleRevocations, M{"user_id": str(row["user_id"]), "token_hash": key})
				}
			}
		}
		if indexErr == nil && len(usersToPublish) > 0 {
			sharedPubCtx = loadPublishSharedContext(d)
			globalPubSig = digest(M{
				"nodes":        d.Rows("SELECT id,name,region,location,enabled,public_host,public_ipv4,public_ipv6,subscription_address_mode,endpoints_json,applied_revision FROM nodes ORDER BY id"),
				"group_nodes":  d.Rows("SELECT group_id,node_id FROM group_nodes ORDER BY group_id,node_id"),
				"routes":       d.Rows("SELECT node_id,inbound_id,route_label,server_override,port_override,updated_at FROM node_subscription_routes ORDER BY node_id,inbound_id"),
				"probes":       d.Rows("SELECT key,value FROM meta WHERE key >= 'inbound-probe:' AND key < 'inbound-probe;' ORDER BY key"),
				"probe_lat":    d.Rows("SELECT node_id,min_latency_ms FROM node_probe_history WHERE id IN (SELECT max(id) FROM node_probe_history GROUP BY node_id) ORDER BY node_id"),
				"isolated":     sharedPubCtx.isolatedNodes,
				"node_order":   sharedPubCtx.nodeOrder,
				"naming_mode":  sharedPubCtx.namingMode,
				"rule_preset":  sharedPubCtx.rulePreset,
				"custom_rules": sharedPubCtx.customRules,
			})
			for _, cr := range d.Rows("SELECT id,user_id,node_id,inbound_id,protocol,generation,verified_revision FROM credentials WHERE revoked=0 ORDER BY id") {
				uid := str(cr["user_id"])
				credsByUser[uid] = append(credsByUser[uid], cr)
			}
			for _, gr := range d.Rows("SELECT user_id,group_id FROM grants ORDER BY user_id,group_id") {
				uid := str(gr["user_id"])
				grantsByUser[uid] = append(grantsByUser[uid], str(gr["group_id"]))
			}
			for _, dg := range d.Rows("SELECT user_id,node_id,inbound_id FROM user_inbound_grants ORDER BY user_id,node_id,inbound_id") {
				uid := str(dg["user_id"])
				directGrantsByUser[uid] = append(directGrantsByUser[uid], str(dg["node_id"])+"/"+str(dg["inbound_id"]))
			}
			for _, a := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key >= 'subscription:' AND dedupe_key < 'subscription;' AND state<>'resolved'") {
				openSubAlerts[str(a["dedupe_key"])] = true
			}
			for _, m := range d.Rows("SELECT user_id,expires_at,COALESCE(quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(quota_reset_day,0) AS quota_reset_day FROM user_management") {
				mgmtByUser[str(m["user_id"])] = m
			}
			for _, r := range d.Rows("SELECT key,value FROM meta WHERE key >= 'userinfo_sync:' AND key < 'userinfo_sync;'") {
				lastSyncByUser[strings.TrimPrefix(str(r["key"]), "userinfo_sync:")] = str(r["value"])
			}
		}
	})

	hub := c.hub()
	var pending []publishCandidate
	var userinfoOnly []userinfoSyncCandidate
	for i, u := range usersToPublish {
		if i > 0 && i%50 == 0 {
			hub.beatWorker()
		}
		uid := str(u["id"])
		fp := ""
		if indexErr == nil {
			tokenHash := str(u["token_hash"])
			pubRev := integer(u["publish_revision"])
			liveEntry := mapping(liveIndex[tokenHash])
			liveRev := integer(liveEntry["revision"])
			// Content fingerprint intentionally excludes live byte counters so minor
			// traffic increments never defeat caching or trigger YAML re-renders.
			fp = digest(M{
				"global":        globalPubSig,
				"display_name":  u["display_name"],
				"status":        u["status"],
				"revision":      u["revision"],
				"sub_state":     u["state"],
				"generation":    u["generation"],
				"token_hash":    tokenHash,
				"pub_rev":       pubRev,
				"mgmt":          mgmtByUser[uid],
				"grants":        grantsByUser[uid],
				"direct_grants": directGrantsByUser[uid],
				"creds":         credsByUser[uid],
				"live_rev":      liveRev,
				"live_files":    liveEntry["files"],
			})
			if str(u["state"]) == "published" && !openSubAlerts["subscription:"+uid] && hub.shouldSkipPublish(uid, fp) &&
				liveRev > 0 && exists(filepath.Join(c.Public.Root, "data", tokenHash, fmt.Sprint(liveRev))) {
				if quotaViews != nil {
					if qv, ok := quotaViews[uid]; ok {
						nextUI := buildSubscriptionUserinfo(qv, mgmtByUser[uid])
						if shouldSyncUserinfoWithLast(lastSyncByUser[uid], str(liveEntry["userinfo"]), nextUI) {
							userinfoOnly = append(userinfoOnly, userinfoSyncCandidate{uid: uid, tokenHash: tokenHash, userinfo: nextUI})
						}
					}
				}
				continue
			}
		}
		pending = append(pending, publishCandidate{
			uid:         uid,
			fingerprint: fp,
			revision:    integer(u["revision"]),
			pubRev:      integer(u["publish_revision"]),
			state:       str(u["state"]),
		})
	}

	w.commitUserinfoOnlyChunks(hub, userinfoOnly)
	w.commitPendingPublicationChunks(hub, liveIndex, indexErr, sharedPubCtx, quotaViews, pending, staleRevocations)
}

// Fast path: update Subscription-Userinfo headers without decrypting credentials or rendering YAML.
func (w *Worker) commitUserinfoOnlyChunks(hub *AgentHub, userinfoOnly []userinfoSyncCandidate) {
	c := w.Control
	for len(userinfoOnly) > 0 {
		hub.beatWorker()
		chunk := userinfoOnly[:min(100, len(userinfoOnly))]
		userinfoOnly = userinfoOnly[len(chunk):]
		if err := Attempt(func() {
			unlock := c.Public.Lock()
			defer unlock()
			batch := c.Public.NewIndexBatch()
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				for _, item := range chunk {
					row := d.One("SELECT u.status,s.token_hash FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", item.uid)
					if row == nil || str(row["token_hash"]) != item.tokenHash {
						continue
					}
					putMeta(d, "userinfo_sync:"+item.uid, now())
					batch.StageUserinfo(item.tokenHash, item.userinfo)
				}
				batch.Commit()
			})
		}); err != nil {
			hub.invalidatePublish("")
			logInternalError("public_index_userinfo_commit", err)
			break
		}
	}
}

// Keep writes bounded. Pre-render and fsync immutable revision files OUTSIDE
// both the control.db write lock and c.Public.Lock() so concurrent admin
// revocations/enables are never starved by batch YAML rendering or disk fsyncs.
func (w *Worker) commitPendingPublicationChunks(
	hub *AgentHub,
	liveIndex M,
	indexErr error,
	sharedPubCtx *publishSharedContext,
	quotaViews map[string]UserQuotaView,
	pending []publishCandidate,
	staleRevocations []M,
) {
	c := w.Control
	for len(pending) > 0 || len(staleRevocations) > 0 {
		hub.beatWorker()
		chunk := pending[:min(50, len(pending))]
		pending = pending[len(chunk):]
		preRendered := map[string]*preRenderedPublication{}
		if indexErr == nil && len(chunk) > 0 {
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				for _, item := range chunk {
					row := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", item.uid)
					if row == nil {
						continue
					}
					var pre *preRenderedPublication
					if err := Attempt(func() {
						pre = c.preparePublishUserOutsideTx(d, row, mapping(liveIndex[str(row["token_hash"])]), sharedPubCtx)
					}); err == nil && pre != nil {
						preRendered[item.uid] = pre
					}
				}
			})
			for uid, pre := range preRendered {
				if pre.needsWrite {
					if err := Attempt(func() {
						c.Public.PreparePublishFiles(pre.tokenHash, pre.rev, pre.files)
					}); err != nil {
						delete(preRendered, uid)
					}
				}
			}
		}
		if err := Attempt(func() {
			unlock := c.Public.Lock()
			defer unlock()
			var batch *PublicIndexBatch
			chunkIndexErr := Attempt(func() { batch = c.Public.NewIndexBatch() })
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				chunkSharedCtx := loadPublishSharedContext(d)
				if chunkIndexErr == nil && len(staleRevocations) > 0 {
					for _, sr := range staleRevocations {
						key := str(sr["token_hash"])
						if batch.Has(key) {
							batch.StageRevoke(key)
						}
					}
				}
				for _, item := range chunk {
					uid := item.uid
					row := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=? AND u.status<>'disabled'", uid)
					if row == nil {
						continue
					}
					pre := preRendered[uid]
					if pre != nil && (integer(row["revision"]) != item.revision || integer(row["publish_revision"]) != item.pubRev || str(row["state"]) != item.state) {
						pre = nil
					}
					d.Exec("SAVEPOINT publish_user")
					var stage func()
					if err := Attempt(func() {
						check(chunkIndexErr)
						stage = c.publishUserWithBatchContext(d, row, batch, chunkSharedCtx, pre, quotaViews)
					}); err != nil {
						d.Exec("ROLLBACK TO publish_user")
						alert(d, "subscription:"+uid, "订阅更新待重试", "授权意图已保存，订阅更新失败；旧内容可能仍可读取，节点撤销独立执行", "high", nil)
						hub.invalidatePublish(uid)
					} else {
						if stage != nil {
							stage()
						}
						if str(row["state"]) == "published" && item.fingerprint != "" {
							liveEntry := batch.CurrentEntry(str(row["token_hash"]))
							if integer(liveEntry["revision"]) == item.pubRev && item.state == "published" {
								hub.rememberPublish(uid, item.fingerprint)
							} else if integer(liveEntry["revision"]) > 0 {
								hub.invalidatePublish(uid)
							}
						}
					}
					d.Exec("RELEASE publish_user")
				}
				if batch != nil {
					batch.Commit()
					for _, sr := range staleRevocations {
						d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+str(sr["user_id"]))
					}
					staleRevocations = nil
					d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key='subscription:index' AND state<>'resolved'")
				}
			})
		}); err != nil {
			hub.invalidatePublish("")
			logInternalError("public_index_batch_commit", err)
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				alert(d, "subscription:index", "订阅索引写入待重试", "公开索引更新未完成，等待下轮重试", "high", nil)
			})
			break
		}
	}
}

func (w *Worker) reconcileOperationsAndNodeBilling(telemetryNodes M, nodeViews []M) ([]M, []string) {
	c := w.Control
	var toDrain []M
	var toResume []string
	// Read-only pre-check: avoid opening a BEGIN IMMEDIATE write transaction every 5s when idle.
	needsWrite := false
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		needsWrite, toDrain, toResume = checkNeedsOpsOrBillingWriteTx(d, telemetryNodes, nodeViews)
	})
	if needsWrite {
		toDrain = nil
		toResume = nil
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			reconcilePendingOperationsTx(d)
			toDrain, toResume = reconcileNodeTelemetryAndBillingTx(d, telemetryNodes, nodeViews)
		})
	}
	return toDrain, toResume
}

func checkNeedsOpsOrBillingWriteTx(d *DB, telemetryNodes M, nodeViews []M) (bool, []M, []string) {
	var toDrain []M
	var toResume []string
	if d.One("SELECT 1 FROM operations WHERE state NOT IN ('completed','superseded') AND kind NOT IN ('retire_inbound','retire_node','reconcile_config') LIMIT 1") != nil {
		return true, nil, nil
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
				return true, nil, nil
			}
			if boolean(b["auto_drained"]) && belowDrain && canResumeBilling(b, str(d.Value("SELECT value FROM meta WHERE key=?", "auto-drain:"+id))) {
				toResume = append(toResume, id)
			}
			continue
		}
		q := mapping(n["quality"])
		if q["freshness"] != "current" || q["integrity_state"] != "ok" {
			if str(mapping(telemetryNodes[id])["error_code"]) != "LEDGER_CHANGED" && openAlerts["telemetry:"+id] != "medium" {
				return true, nil, nil
			}
		} else if openAlerts["telemetry:"+id] != "" {
			return true, nil, nil
		}
		basis, _ := billingBasisHash(b)
		if basis != "" && billingBases[id] != basis {
			return true, nil, nil
		}
		curBillingSev := openAlerts["billing:"+id]
		switch str(b["state"]) {
		case "exceeded":
			if curBillingSev != "high" {
				return true, nil, nil
			}
		case "warning":
			if curBillingSev == "" {
				return true, nil, nil
			}
			if curBillingSev == "high" && b["completeness"] != "partial" {
				return true, nil, nil
			}
		case "normal", "unconfigured":
			if curBillingSev != "" {
				return true, nil, nil
			}
		}
		if pct >= 50 && !belowDrain {
			toDrain = append(toDrain, M{"id": id, "percent": b["used_percent"], "threshold": pct})
		}
	}
	return false, toDrain, toResume
}

func reconcilePendingOperationsTx(d *DB) {
	for _, op := range d.Rows("SELECT o.*,COALESCE(s.state,'') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.state NOT IN ('completed','superseded') AND o.kind NOT IN ('retire_inbound','retire_node','reconcile_config')") {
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
}

func reconcileNodeTelemetryAndBillingTx(d *DB, telemetryNodes M, nodeViews []M) ([]M, []string) {
	var toDrain []M
	var toResume []string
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
			if allowDowngrade || b["completeness"] != "partial" || d.One("SELECT 1 FROM alerts WHERE dedupe_key=? AND severity='high' AND state<>'resolved'", billingKey) == nil {
				alert(d, billingKey, sourceLabel+"用量接近月配额", "本周期已记录的"+sourceLabel+"用量已达到预警阈值", "medium", id)
			}
		case "normal", "unconfigured":
			d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", billingKey)
		}
		if pct >= 50 && !belowDrain {
			toDrain = append(toDrain, M{"id": id, "percent": b["used_percent"], "threshold": pct})
		}
	}
	return toDrain, toResume
}
