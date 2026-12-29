package sbctl

import (
	"fmt"
	"path/filepath"
)

type publishSharedContext struct {
	routes        map[string]M
	namingMode    string
	rulePreset    string
	nodeEndpoints map[string][]M
}

type preRenderedPublication struct {
	tokenHash   string
	rev         int64
	filesDigest string
	files       map[string]string
	entries     []M
	needsWrite  bool
}

func loadPublishSharedContext(d *DB) *publishSharedContext {
	routes := map[string]M{}
	for _, rt := range d.Rows("SELECT node_id,inbound_id,route_label,server_override,port_override FROM node_subscription_routes") {
		routes[str(rt["node_id"])+"\x00"+str(rt["inbound_id"])] = rt
	}
	return &publishSharedContext{
		routes:        routes,
		namingMode:    subscriptionNamingMode(d),
		rulePreset:    subscriptionRulePreset(d),
		nodeEndpoints: map[string][]M{},
	}
}

func (c *Control) preparePublishUserOutsideTx(d *DB, u M, live M, ctx *publishSharedContext) *preRenderedPublication {
	if ctx == nil {
		ctx = loadPublishSharedContext(d)
	}
	tokenHash := str(u["token_hash"])
	eps := []M{}
	for _, r := range d.Rows("SELECT c.*,n.name AS node_name,n.region AS node_region,n.public_host,n.public_ipv4,n.public_ipv6,n.subscription_address_mode,n.endpoints_json FROM credentials c JOIN nodes n ON n.id=c.node_id WHERE c.user_id=? AND c.revoked=0 AND c.verified_revision IS NOT NULL ORDER BY c.node_id,c.inbound_id", u["id"]) {
		if e := subscriptionEndpointWithCache(r, ctx.nodeEndpoints); e != nil {
			secret := mapping(c.Vault.Decrypt(str(r["secret_ciphertext"])))
			ep := merge(e, pick(secret, "password", "uuid"))
			ep["naming_mode"] = ctx.namingMode
			ep["region"] = str(r["node_region"])
			nid, iid := str(ep["node_id"]), str(ep["inbound_id"])
			rt := ctx.routes[nid+"\x00"+iid]
			if rt == nil {
				rt = ctx.routes[nid+"\x00*"]
			}
			if rt == nil {
				rt = ctx.routes[nid+"\x00"]
			}
			eps = append(eps, expandSubscriptionEndpoints(ep, r, rt)...)
		}
	}
	if len(eps) == 0 {
		return nil
	}
	files, entries := renderSubscriptions(eps, ctx.rulePreset)
	filesDigest := digest(M{"files": files})
	rev := integer(u["publish_revision"])
	liveRev := integer(live["revision"])
	liveFilesMatch := digest(live["files"]) == digest(publicationManifest(files))
	pubDirOK := liveRev > 0 && exists(filepath.Join(c.Public.Root, "data", tokenHash, fmt.Sprint(liveRev)))
	needsPublish := u["state"] != "published" || liveRev != rev || !liveFilesMatch || !pubDirOK
	if !needsPublish && d.Value("SELECT 1 FROM subscription_publications WHERE user_id=? AND revision=?", str(u["id"]), rev) == nil {
		needsPublish = !liveFilesMatch
	}
	nextRev := rev
	if needsPublish {
		nextRev = max(rev, liveRev) + 1
	}
	return &preRenderedPublication{
		tokenHash:   tokenHash,
		rev:         nextRev,
		filesDigest: filesDigest,
		files:       files,
		entries:     entries,
		needsWrite:  needsPublish,
	}
}

// Stage index mutations only after the user's SQL changes have succeeded.
// The caller must flush the index before committing the enclosing transaction.
func (c *Control) publishUserWithBatch(d *DB, u M, batch *PublicIndexBatch, usage ...map[string]UserQuotaView) func() {
	return c.publishUserWithBatchContext(d, u, batch, nil, nil, usage...)
}

func (c *Control) publishUserWithBatchContext(d *DB, u M, batch *PublicIndexBatch, ctx *publishSharedContext, pre *preRenderedPublication, usage ...map[string]UserQuotaView) func() {
	tokenHash := str(u["token_hash"])
	live := batch.CurrentEntry(tokenHash)
	uid := str(u["id"])
	var files map[string]string
	var entries []M
	var filesDigest string
	preWritten := false
	if pre != nil && pre.tokenHash == tokenHash {
		files = pre.files
		entries = pre.entries
		filesDigest = pre.filesDigest
		preWritten = pre.needsWrite
	} else {
		if ctx == nil {
			ctx = loadPublishSharedContext(d)
		}
		eps := []M{}
		for _, r := range d.Rows("SELECT c.*,n.name AS node_name,n.region AS node_region,n.public_host,n.public_ipv4,n.public_ipv6,n.subscription_address_mode,n.endpoints_json FROM credentials c JOIN nodes n ON n.id=c.node_id WHERE c.user_id=? AND c.revoked=0 AND c.verified_revision IS NOT NULL ORDER BY c.node_id,c.inbound_id", u["id"]) {
			if e := subscriptionEndpointWithCache(r, ctx.nodeEndpoints); e != nil {
				secret := mapping(c.Vault.Decrypt(str(r["secret_ciphertext"])))
				ep := merge(e, pick(secret, "password", "uuid"))
				ep["naming_mode"] = ctx.namingMode
				ep["region"] = str(r["node_region"])
				nid, iid := str(ep["node_id"]), str(ep["inbound_id"])
				rt := ctx.routes[nid+"\x00"+iid]
				if rt == nil {
					rt = ctx.routes[nid+"\x00*"]
				}
				if rt == nil {
					rt = ctx.routes[nid+"\x00"]
				}
				eps = append(eps, expandSubscriptionEndpoints(ep, r, rt)...)
			}
		}
		if len(eps) == 0 {
			if d.One("SELECT 1 FROM credentials WHERE user_id=? AND revoked=0 LIMIT 1", uid) == nil {
				d.Exec("UPDATE subscriptions SET state='revoked' WHERE user_id=?", uid)
				d.Exec("UPDATE users SET status='active' WHERE id=? AND status='provisioning'", uid)
			} else {
				d.Exec("UPDATE subscriptions SET state='pending' WHERE user_id=?", uid)
			}
			c.withdrawPublicationWithBatch(d, uid, u, live, batch)
			return nil
		}
		files, entries = renderSubscriptions(eps, ctx.rulePreset)
		filesDigest = digest(M{"files": files})
	}
	mgmt := d.One("SELECT expires_at,quota_limit_bytes FROM user_management WHERE user_id=?", uid)
	var qView UserQuotaView
	totalsOK := false
	if len(usage) > 0 && usage[0] != nil {
		prefetched := usage[0][uid]
		// Only raw monotonic counters survive the wait for publication. A quota
		// reset or edit may have committed since the cached view was computed.
		raw := rawManagedTraffic{Upload: prefetched.RawUpload, Download: prefetched.RawDownload}
		qView = computeUserQuotaView(raw, loadUserQuotaBaselines(d, uid)[uid], str(mgmt["quota_limit_bytes"]))
		totalsOK = true
	} else {
		rawTotals, err := loadManagedUserTotals(c.Settings.TrafficDB)
		if err == nil {
			qView = computeUserQuotaView(rawTotals[uid], loadUserQuotaBaselines(d, uid)[uid], str(mgmt["quota_limit_bytes"]))
			totalsOK = true
		}
	}
	var userinfo string
	if totalsOK {
		userinfo = buildSubscriptionUserinfo(qView, mgmt)
	} else {
		// Preserve previously published upload/download counters if traffic.db is temporarily unreadable.
		prevUp, prevDown, _, _ := parseSubscriptionUserinfo(str(live["userinfo"]))
		var preserved rawManagedTraffic
		if prevUp != "" || prevDown != "" {
			_ = Attempt(func() {
				preserved = rawManagedTraffic{Upload: bytesInt(prevUp), Download: bytesInt(prevDown)}
			})
		}
		userinfo = buildSubscriptionUserinfo(computeUserQuotaView(preserved, userQuotaBaseline{}, str(mgmt["quota_limit_bytes"])), mgmt)
	}

	prev := d.Value("SELECT value FROM meta WHERE key=?", "publication:"+uid)
	rev := integer(u["publish_revision"])
	liveRev := integer(live["revision"])
	liveFilesMatch := digest(live["files"]) == digest(publicationManifest(files))
	pubDirOK := liveRev > 0 && exists(filepath.Join(c.Public.Root, "data", tokenHash, fmt.Sprint(liveRev)))
	needsPublish := u["state"] != "published" || liveRev != rev || !liveFilesMatch || !pubDirOK
	if !needsPublish && d.Value("SELECT 1 FROM subscription_publications WHERE user_id=? AND revision=?", uid, rev) == nil {
		// Adopt a legacy release only if all public file digests match. A mismatch needs a new release.
		needsPublish = !liveFilesMatch
		if !needsPublish {
			recordPublication(d, uid, rev, u["generation"], "published", nil, entries)
		}
	}
	var stage func()
	if needsPublish {
		rev = max(rev, liveRev) + 1
		// Prepare immutable files without changing the live index. Skip disk
		// rewrite when already prepared outside the write transaction for the same rev.
		if !preWritten || pre.rev != rev {
			c.Public.PreparePublishFiles(tokenHash, rev, files)
		}
		recordPublication(d, uid, rev, u["generation"], "published", now(), entries)
		d.Exec("UPDATE subscriptions SET state='published',publish_revision=? WHERE user_id=?", rev, uid)
		putMeta(d, "publication:"+uid, filesDigest)
		putMeta(d, "userinfo_sync:"+uid, now())
		stage = func() { batch.StageSet(tokenHash, rev, files, userinfo) }
	} else {
		if str(prev) != filesDigest {
			putMeta(d, "publication:"+uid, filesDigest)
		}
		if shouldSyncUserinfo(d, uid, str(live["userinfo"]), userinfo) {
			putMeta(d, "userinfo_sync:"+uid, now())
			stage = func() { batch.StageUserinfo(tokenHash, userinfo) }
		}
	}
	d.Exec("UPDATE users SET status='active' WHERE id=? AND status='provisioning'", uid)
	d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "subscription:"+uid)
	return stage
}
