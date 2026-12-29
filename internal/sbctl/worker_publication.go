package sbctl

import (
	"fmt"
	"path/filepath"
	"strings"
)

func (c *Control) reconcilePublications(quotaViews map[string]UserQuotaView) {
	unlock := c.Public.Lock()
	defer unlock()
	var batch *PublicIndexBatch
	indexErr := Attempt(func() { batch = c.Public.NewIndexBatch() })
	var usersToPublish []M
	var staleRevocations []string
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
		if indexErr == nil && len(batch.idx) > 0 {
			for _, row := range d.Rows("SELECT s.user_id,s.token_hash FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE u.status='disabled' AND s.state='revoked'") {
				key := str(row["token_hash"])
				if batch.idx[key] != nil {
					batch.StageRevoke(key)
					staleRevocations = append(staleRevocations, str(row["user_id"]))
				}
			}
		}
		if indexErr == nil && len(usersToPublish) > 0 {
			sharedPubCtx = loadPublishSharedContext(d)
			globalPubSig = digest(M{
				"nodes":       d.Rows("SELECT id,name,region,location,enabled,public_host,public_ipv4,public_ipv6,subscription_address_mode,endpoints_json,applied_revision FROM nodes ORDER BY id"),
				"group_nodes": d.Rows("SELECT group_id,node_id FROM group_nodes ORDER BY group_id,node_id"),
				"routes":      d.Rows("SELECT node_id,inbound_id,route_label,server_override,port_override,updated_at FROM node_subscription_routes ORDER BY node_id,inbound_id"),
				"probes":      d.Rows("SELECT key,value FROM meta WHERE key >= 'inbound-probe:' AND key < 'inbound-probe;' ORDER BY key"),
				"naming_mode": sharedPubCtx.namingMode,
				"rule_preset": sharedPubCtx.rulePreset,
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
			for _, m := range d.Rows("SELECT user_id,expires_at,COALESCE(quota_limit_bytes,'0') AS quota_limit_bytes FROM user_management") {
				mgmtByUser[str(m["user_id"])] = m
			}
			for _, r := range d.Rows("SELECT key,value FROM meta WHERE key >= 'userinfo_sync:' AND key < 'userinfo_sync;'") {
				lastSyncByUser[strings.TrimPrefix(str(r["key"]), "userinfo_sync:")] = str(r["value"])
			}
		}
	})
	hub := c.hub()
	type candidate struct {
		uid         string
		fingerprint string
		revision    int64
		pubRev      int64
		state       string
	}
	type userinfoCandidate struct {
		uid       string
		tokenHash string
		userinfo  string
	}
	var pending []candidate
	var userinfoOnly []userinfoCandidate
	for i, u := range usersToPublish {
		if i > 0 && i%50 == 0 {
			hub.beatWorker()
		}
		uid := str(u["id"])
		fp := ""
		if indexErr == nil {
			tokenHash := str(u["token_hash"])
			pubRev := integer(u["publish_revision"])
			liveEntry := batch.CurrentEntry(tokenHash)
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
							userinfoOnly = append(userinfoOnly, userinfoCandidate{uid: uid, tokenHash: tokenHash, userinfo: nextUI})
						}
					}
				}
				continue
			}
		}
		pending = append(pending, candidate{
			uid:         uid,
			fingerprint: fp,
			revision:    integer(u["revision"]),
			pubRev:      integer(u["publish_revision"]),
			state:       str(u["state"]),
		})
	}
	// Fast path: update Subscription-Userinfo headers without decrypting credentials or rendering YAML.
	for len(userinfoOnly) > 0 {
		hub.beatWorker()
		chunk := userinfoOnly[:min(100, len(userinfoOnly))]
		userinfoOnly = userinfoOnly[len(chunk):]
		if err := Attempt(func() {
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
	// Keep writes bounded. Pre-render and fsync immutable revision files OUTSIDE
	// the control.db write lock so admin/agent writes are never blocked by disk I/O.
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
						pre = c.preparePublishUserOutsideTx(d, row, batch.CurrentEntry(str(row["token_hash"])), sharedPubCtx)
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
			transaction(c.Settings.ControlDB, true, func(d *DB) {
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
						check(indexErr)
						stage = c.publishUserWithBatchContext(d, row, batch, sharedPubCtx, pre, quotaViews)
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
					for _, uid := range staleRevocations {
						d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+uid)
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
