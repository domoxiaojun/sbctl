package sbctl

import (
	"fmt"
	"strings"
	"time"
)

func (w *Worker) checkSubscriptionLeaks() {
	_ = Attempt(func() {
		var rows []M
		transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
			rows = d.Rows("SELECT s.user_id,s.token_hash,u.display_name FROM subscriptions s JOIN users u ON u.id=s.user_id WHERE s.state='published' AND u.status='active'")
		})
		if len(rows) == 0 {
			return
		}
		flagged := map[string]M{}
		for _, r := range rows {
			uid := str(r["user_id"])
			acc := w.Control.Public.ReadAccess(str(r["token_hash"]))
			if boolean(acc["leak_warning"]) {
				flagged[uid] = M{"display_name": str(r["display_name"]), "unique_ips_24h": integer(acc["unique_ips_24h"])}
			}
		}
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			for uid, info := range flagged {
				alert(d, "subscription-leak:"+uid, "用户订阅疑似多端泄露", fmt.Sprintf("用户「%s」过去 24 小时出现 %d 个独立拉取 IP，请核对或重置订阅链接", info["display_name"], info["unique_ips_24h"]), "medium", nil)
			}
			for _, open := range d.Rows("SELECT dedupe_key FROM alerts WHERE dedupe_key LIKE 'subscription-leak:%' AND state<>'resolved'") {
				dk := str(open["dedupe_key"])
				uid := strings.TrimPrefix(dk, "subscription-leak:")
				if flagged[uid] == nil {
					d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", dk)
				}
			}
		})
	})
}

func (w *Worker) pruneControlHistory() {
	w.pruneControlHistoryWithLimits(5000, 50, 20, 10000)
}

func (w *Worker) pruneControlHistoryWithLimits(maxRevocations, maxNodeJobs, maxNodeRequests, maxAudit int) {
	if err := Attempt(func() {
		jobCutoff := nowMinus(14 * 86400)
		outboxCutoff := nowMinus(30 * 86400)
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			d.Exec("DELETE FROM outbox WHERE state='done' AND operation_id IN (SELECT id FROM operations WHERE state IN ('completed','superseded') AND created_at<?)", outboxCutoff)
			for _, n := range d.Rows("SELECT id,revision,applied_revision FROM nodes") {
				nid := str(n["id"])
				d.Exec(`DELETE FROM node_jobs WHERE node_id=? AND state IN ('completed','failed') AND updated_at<? AND id NOT IN (SELECT job_id FROM inbound_retirements) AND id NOT IN (SELECT id FROM node_jobs WHERE node_id=? ORDER BY updated_at DESC, id DESC LIMIT ?)`, nid, jobCutoff, nid, maxNodeJobs)
				d.Exec(`DELETE FROM node_requests WHERE node_id=? AND created_at<? AND id NOT IN (SELECT request_id FROM outbox WHERE request_id IS NOT NULL AND state<>'done') AND id NOT IN (SELECT request_id FROM operation_targets WHERE request_id IS NOT NULL AND state NOT IN ('verified','superseded')) AND revision NOT IN (SELECT revision FROM node_requests WHERE node_id=? ORDER BY revision DESC LIMIT ?)`, nid, jobCutoff, nid, maxNodeRequests)
				if integer(n["applied_revision"]) == integer(n["revision"]) && integer(d.Value("SELECT count(*) FROM outbox WHERE node_id=? AND state<>'done'", nid)) == 0 {
					if integer(d.Value("SELECT count(*) FROM revocations WHERE node_id=?", nid)) > int64(maxRevocations) {
						d.Exec(`DELETE FROM revocations WHERE node_id=? AND fingerprint NOT IN (SELECT fingerprint FROM revocations WHERE node_id=? ORDER BY created_at DESC, fingerprint DESC LIMIT ?)`, nid, nid, maxRevocations)
					}
				}
			}
			d.Exec("DELETE FROM audit WHERE id <= (SELECT COALESCE(MAX(id),0)-? FROM audit)", maxAudit)
			ts := timestamp()
			d.Exec("DELETE FROM sessions WHERE expires_at<?", ts)
			d.Exec("DELETE FROM login_failures WHERE attempted_at<?", ts-loginWindow)
			d.Exec("DELETE FROM idempotency WHERE created_at<?", nowMinus(7*86400))
			d.Exec("DELETE FROM agent_registrations WHERE expires_at<? OR (used_at IS NOT NULL AND used_at<?)", ts, nowMinus(86400))
			d.Exec("DELETE FROM agent_commands WHERE state IN ('done','completed','failed','expired') AND (updated_at<? OR (action IN ('config_snapshot','protocols') AND updated_at<?))", nowMinus(86400), nowMinus(3600))
			d.Exec(`DELETE FROM subscription_publications WHERE revision < COALESCE((SELECT publish_revision FROM subscriptions s WHERE s.user_id=subscription_publications.user_id), 0) AND revision NOT IN (SELECT sp2.revision FROM subscription_publications sp2 WHERE sp2.user_id=subscription_publications.user_id ORDER BY sp2.revision DESC LIMIT 20)`)
			historyCutoff := nowMinus(90 * 86400)
			d.Exec("DELETE FROM meta WHERE key LIKE 'operation-revision:%' AND substr(key,20) IN (SELECT id FROM operations WHERE state IN ('completed','superseded','failed') AND created_at<? AND id NOT IN (SELECT operation_id FROM outbox WHERE state<>'done') AND id NOT IN (SELECT operation_id FROM inbound_retirements))", historyCutoff)
			d.Exec("DELETE FROM meta WHERE key LIKE 'batch-users:%' AND substr(key,13) IN (SELECT id FROM operations WHERE state IN ('completed','superseded','failed') AND created_at<? AND id NOT IN (SELECT operation_id FROM outbox WHERE state<>'done') AND id NOT IN (SELECT operation_id FROM inbound_retirements))", historyCutoff)
			d.Exec("DELETE FROM operation_targets WHERE operation_id IN (SELECT id FROM operations WHERE state IN ('completed','superseded','failed') AND created_at<? AND id NOT IN (SELECT operation_id FROM outbox WHERE state<>'done') AND id NOT IN (SELECT operation_id FROM inbound_retirements))", historyCutoff)
			d.Exec("DELETE FROM operations WHERE state IN ('completed','superseded','failed') AND created_at<? AND id NOT IN (SELECT operation_id FROM outbox WHERE state<>'done') AND id NOT IN (SELECT operation_id FROM inbound_retirements) AND id NOT IN (SELECT operation_id FROM operation_targets)", historyCutoff)
			d.Exec("DELETE FROM alerts WHERE state='resolved' AND created_at<? AND id NOT IN (SELECT alert_id FROM alert_webhook_events)", historyCutoff)
		})
		incrementalVacuum(w.Control.Settings.ControlDB, 2048)
	}); err != nil {
		logInternalError("prune_control_history", err)
	}
}
func (w *Worker) ExportInventory() {
	// Different node jobs and CLI processes publish the same file. Serialize
	// the database read as well as the rename so an older snapshot cannot win.
	unlock := fileLock(w.Control.Settings.InventoryFile+".lock", 5*time.Second)
	defer unlock()
	nodes := []M{}
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id,connection_json FROM nodes WHERE enabled=1") {
			nodes = append(nodes, M{"id": r["id"], "connection": object([]byte(str(r["connection_json"])))})
		}
	})
	atomicWrite(w.Control.Settings.InventoryFile, canonical(M{"nodes": nodes}), 0644)
}
