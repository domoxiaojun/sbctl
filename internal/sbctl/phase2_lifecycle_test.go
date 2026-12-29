package sbctl

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

func registerSecondHKNode(c *Control, id, addr string) {
	host := strings.ReplaceAll(id, "_", "-") + ".example.test"
	c.Register(M{
		"id":         id,
		"name":       "香港备用 " + id,
		"region":     "hk",
		"location":   "香港",
		"connection": M{"address": addr},
		"endpoints": []Endpoint{
			{Protocol: "anytls", Tag: "anytls-in", Server: host, Port: 443, SNI: host},
			{Protocol: "tuic", Tag: "tuic-in", Server: host, Port: 8443, SNI: host},
		},
		"template_hash": strings.Repeat("a", 64),
		"image_digest":  "sha256:" + strings.Repeat("b", 64),
		"group_id":      "grp_hk",
		"group_name":    "香港",
	})
	markTestEndpointsVerified(c)
}

func TestNodePauseResumeAndGroupReconcileLifecycle(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	f := &fakeTransport{}
	w := NewWorker(c, f)

	c.CreateUser("admin", "p2-create-u1-00001", CreateUser{DisplayName: "主号", GroupIDs: []string{"grp_hk"}}, nil)
	for w.Step() {
	}
	v := Views{c.Settings}
	u1 := v.Users()[0]
	u1ID := str(u1["id"])
	tok := strings.Split(str(c.SubscriptionLink("admin", "p2-link-u1-00001", u1ID)["url"]), "/")[4]

	registerSecondHKNode(c, "node_hk2", "100.70.0.11")

	// 1. One-click reconcile issues missing credentials on node_hk2 for existing grp_hk users.
	rec := c.ReconcileNodeGrants("admin", "p2-rec-hk2-00001", "node_hk2", NodeReconcileInput{Reason: "新节点加入对账"})
	if integer(rec["reconciled_users"]) != 1 || len(rec["operation_ids"].([]string)) != 1 {
		t.Fatalf("unexpected reconcile result: %#v", rec)
	}
	if digest(rec) != digest(c.ReconcileNodeGrants("admin", "p2-rec-hk2-00001", "node_hk2", NodeReconcileInput{Reason: "新节点加入对账"})) {
		t.Fatal("reconcile not idempotent")
	}
	for w.Step() {
	}
	if !bytes.Contains(c.Public.Read(tok, "surge.conf"), []byte("node_hk2-ANYTLS")) || !bytes.Contains(c.Public.Read(tok, "surge.conf"), []byte("node_hk-ANYTLS")) {
		t.Fatal("subscription missing reconciled node")
	}
	noopRec := c.ReconcileNodeGrants("admin", "p2-rec-hk2-00002", "node_hk2", NodeReconcileInput{})
	if integer(noopRec["reconciled_users"]) != 0 || len(noopRec["operation_ids"].([]string)) != 0 {
		t.Fatalf("expected noop second reconcile, got %#v", noopRec)
	}

	// 2. Disable node: removes from public subscription immediately, excludes from new users, hides internal retire_node op.
	cfgVer := integer(c.NodeConfig("node_hk2")["version"])
	paused := c.DisableNode("admin", "p2-dis-hk2-00001", "node_hk2", NodeDisableInput{Version: &cfgVer, Reason: "节点维护"})
	if integer(paused["revoked_users"]) != 1 || integer(paused["version"]) != cfgVer+1 {
		t.Fatalf("unexpected disable result: %#v", paused)
	}
	if boolean(v.Node("node_hk2")["enabled"]) {
		t.Fatal("node_hk2 should report enabled=false")
	}
	expectFault(t, "ALREADY_DISABLED", func() {
		nextVer := cfgVer + 1
		c.DisableNode("admin", "p2-dis-hk2-00002", "node_hk2", NodeDisableInput{Version: &nextVer, Reason: "重复"})
	})
	expectFault(t, "NODE_DISABLED", func() {
		c.ReconcileNodeGrants("admin", "p2-rec-hk2-00003", "node_hk2", NodeReconcileInput{Reason: "暂停时不允许对账"})
	})
	if bytes.Contains(c.Public.Read(tok, "surge.conf"), []byte("node_hk2")) || !bytes.Contains(c.Public.Read(tok, "surge.conf"), []byte("node_hk-ANYTLS")) {
		t.Fatal("paused node was not withdrawn from live subscription immediately")
	}
	for _, op := range v.Operations() {
		if str(op["kind"]) == "retire_node" {
			t.Fatal("internal retire_node operation leaked to user Operations view")
		}
	}

	c.CreateUser("admin", "p2-create-u2-00001", CreateUser{DisplayName: "次号", GroupIDs: []string{"grp_hk"}}, nil)
	for w.Step() {
	}
	var lastHK2 NodeRequest
	for _, req := range f.Requests {
		if req.NodeID == "node_hk2" {
			lastHK2 = req
		}
	}
	if len(lastHK2.Users) != 0 || len(lastHK2.Revoked) != 2 {
		t.Fatalf("paused node should have 0 active users and 2 revoked fingerprints, got users=%d revoked=%d", len(lastHK2.Users), len(lastHK2.Revoked))
	}

	// 3. Enable node with ReconcileGrants=true re-issues fresh credentials to all grp_hk active users.
	nextVer := integer(paused["version"])
	expectFault(t, "STALE_REVISION", func() {
		stale := int64(0)
		if nextVer == 0 {
			stale = 1
		}
		c.EnableNode("admin", "p2-ena-hk2-stale", "node_hk2", NodeEnableInput{Version: &stale, Reason: "过期"})
	})
	resumed := c.EnableNode("admin", "p2-ena-hk2-00001", "node_hk2", NodeEnableInput{Version: &nextVer, Reason: "恢复上线", ReconcileGrants: true})
	if integer(resumed["reconciled_users"]) != 2 || len(resumed["operation_ids"].([]string)) != 2 {
		t.Fatalf("expected both active grp_hk users reconciled on enable, got %#v", resumed)
	}
	if !boolean(v.Node("node_hk2")["enabled"]) {
		t.Fatal("node_hk2 should report enabled=true")
	}
	for w.Step() {
	}
	if !bytes.Contains(c.Public.Read(tok, "surge.conf"), []byte("node_hk2-ANYTLS")) {
		t.Fatal("resumed node missing from subscription")
	}
}

func TestNodeDeleteCascadeForeignKeysAndPreserveTrafficHistory(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	registerSecondHKNode(c, "node_hk2", "100.70.0.11")

	f := &fakeTransport{}
	w := NewWorker(c, f)
	c.CreateUser("admin", "p2-del-u1-000001", CreateUser{DisplayName: "删节用户", GroupIDs: []string{"grp_hk"}}, nil)
	for w.Step() {
	}

	// Populate ancillary control tables and durable traffic history for node_hk2.
	snap1 := historySnapshot(1, "2026-11-15T10:00:00Z", "100", "200")
	snap1.NodeID, snap1.LedgerID = "node_hk2", "ledger_node_hk2"
	snap1.Seal()
	snap2 := historySnapshot(2, "2026-11-15T10:01:00Z", "1100", "2200")
	snap2.NodeID, snap2.LedgerID = "node_hk2", "ledger_node_hk2"
	snap2.Seal()
	tr.Ingest("node_hk2", snap1)
	tr.Ingest("node_hk2", snap2)

	reg := c.CreateAgentRegistration("admin", "p2-del-areg-0001", "node_hk2")
	c.AgentRegister(M{"node_id": "node_hk2", "registration_code": reg["registration_code"], "public_key": strings.Repeat("k", 32), "version": "1.14.4-sbctl.2"}, "100.70.0.11:12345")
	c.hub().updateLive("node_hk2", M{"sampled_at": now(), "upload_bps": 100, "download_bps": 200, "active_connections": 1}, 1, strings.Repeat("d", 64), false)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		saveNodeBilling(d, "node_hk2", &NodeBilling{QuotaBytes: "1000000", ResetDay: 1, AccountingMode: "both", WarnPercent: 80})
		d.Exec("INSERT INTO node_catalog VALUES ('node_hk2','{}',?)", now())
		d.Exec("INSERT INTO node_config_snapshots VALUES ('node_hk2',1,'"+strings.Repeat("a", 64)+"','epoch@1','c','p','synced','',?,?)", now(), now())
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES ('njob_done_hk2','check','node_hk2','completed','{}',?,?)", now(), now())
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at) VALUES ('acmd_hk2','node_hk2','inspect','cipher','completed',?,?)", now(), now())
		alert(d, "telemetry:node_hk2", "节点告警", "待清理", "high", "node_hk2")
	})

	cfgVer := integer(c.NodeConfig("node_hk2")["version"])
	expectFault(t, "DELETE_NOT_READY", func() {
		c.DeleteNode("admin", "p2-del-enabled-01", "node_hk2", NodeDeleteInput{Version: &cfgVer, Reason: "未暂停"})
	})

	paused := c.DisableNode("admin", "p2-del-dis-hk2-01", "node_hk2", NodeDisableInput{Version: &cfgVer, Reason: "VPS即将下线"})
	cfgVer = integer(paused["version"])

	// Pending outbox revocation blocks normal DeleteNode without ForceOffline.
	expectFault(t, "NODE_REVOKE_PENDING", func() {
		c.DeleteNode("admin", "p2-del-noforce-1", "node_hk2", NodeDeleteInput{Version: &cfgVer, Reason: "尝试非强制删"})
	})

	// ForceOffline=true removes control rows cleanly without violating FKs and preserves traffic.db history.
	deleted := c.DeleteNode("admin", "p2-del-force-001", "node_hk2", NodeDeleteInput{Version: &cfgVer, Reason: "VPS已销毁", ForceOffline: true})
	if !boolean(deleted["deleted"]) || str(deleted["node_id"]) != "node_hk2" {
		t.Fatalf("unexpected delete response: %#v", deleted)
	}
	expectFault(t, "NOT_FOUND", func() {
		Views{c.Settings}.Node("node_hk2")
	})
	if bytes.Contains(read(c.Settings.InventoryFile), []byte("node_hk2")) {
		t.Fatal("deleted node remained in exported inventory")
	}
	if len(array(c.hub().LiveSnapshot([]string{"node_hk2"})["nodes"])) != 0 {
		t.Fatal("deleted node remained in AgentHub live snapshot")
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, table := range []string{"nodes", "group_nodes", "credentials", "revocations", "node_requests", "outbox", "operation_targets", "node_management", "node_billing", "node_catalog", "node_config_snapshots", "node_jobs", "agent_commands", "agent_registrations", "agents"} {
			col := "node_id"
			if table == "nodes" {
				col = "id"
			}
			if integer(d.Value("SELECT count(*) FROM "+table+" WHERE "+col+"=?", "node_hk2")) != 0 {
				t.Fatalf("leftover rows in %s", table)
			}
		}
		if str(d.Value("SELECT state FROM alerts WHERE dedupe_key=?", "telemetry:node_hk2")) != "resolved" || integer(d.Value("SELECT count(*) FROM alerts WHERE node_id=?", "node_hk2")) != 0 {
			t.Fatal("alerts for deleted node were not resolved and detached")
		}
	})
	// Durable billing history in traffic.db must survive node deletion.
	billView := computeNodeBillingView(c.Settings, "node_hk2", NodeBilling{QuotaBytes: "1000000", ResetDay: 1, AccountingMode: "both", WarnPercent: 80}, time.Date(2026, 11, 20, 12, 0, 0, 0, trafficZone))
	if str(billView["used_bytes"]) != "3000" {
		t.Fatalf("traffic history lost after node delete: %#v", billView)
	}
}

func TestWorkerCoalescesBatchGroupReconcileToSingleRPC(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	f := &fakeTransport{}
	w := NewWorker(c, f)

	for i := 1; i <= 5; i++ {
		c.CreateUser("admin", fmt.Sprintf("p2-batch-u%d-00001", i), CreateUser{
			DisplayName: fmt.Sprintf("批量用户%d", i),
			GroupIDs:    []string{"grp_hk"},
		}, nil)
	}
	for w.Step() {
	}

	registerSecondHKNode(c, "node_batch", "100.70.0.22")
	rec := c.ReconcileNodeGrants("admin", "p2-batch-rec-00001", "node_batch", NodeReconcileInput{Reason: "5用户同时下发"})
	if integer(rec["reconciled_users"]) != 5 {
		t.Fatalf("expected 5 reconciled users, got %#v", rec)
	}

	beforeBatchCalls := 0
	for _, r := range f.Requests {
		if r.NodeID == "node_batch" {
			beforeBatchCalls++
		}
	}
	if beforeBatchCalls != 0 {
		t.Fatal("unexpected pre-reconcile RPC")
	}

	for w.Step() {
	}

	batchCalls := 0
	for _, r := range f.Requests {
		if r.NodeID == "node_batch" {
			batchCalls++
		}
	}
	if batchCalls != 1 {
		t.Fatalf("expected exactly 1 RPC for 5 users reconciled together on node_batch, got %d", batchCalls)
	}
	v := Views{c.Settings}
	for _, opID := range rec["operation_ids"].([]string) {
		if str(v.Operation(opID)["state"]) != "completed" {
			t.Fatalf("operation %s did not converge to completed", opID)
		}
	}
	for _, u := range v.Users() {
		if str(u["subscription_state"]) != "published" || integer(u["node_count"]) != 2 {
			t.Fatalf("user %s did not publish with 2 nodes: %#v", u["id"], u)
		}
	}
}
