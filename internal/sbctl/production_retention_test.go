package sbctl

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProdReadyWorkerHistoryPruneAndTrafficConnectionCap(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	w := NewWorker(c, &fakeTransport{})

	old30d := nowMinus(30 * 86400)
	old2d := nowMinus(2 * 86400)
	old95d := nowMinus(95 * 86400)

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET revision=5,applied_revision=5 WHERE id='node_hk'")
		for i := 1; i <= 5; i++ {
			ts := nowMinus((35 - i) * 86400)
			d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,?,?,?,?,?,?)",
				fmt.Sprintf("njob_old_%d", i), "check", "node_hk", "completed", "{}", ts, ts)
			d.Exec("INSERT INTO node_requests(id,node_id,revision,payload_hash,payload_ciphertext,created_at) VALUES (?,?,?,?,?,?)",
				fmt.Sprintf("nreq_old_%d", i), "node_hk", i, strings.Repeat("b", 64), "cipher", ts)
			d.Exec("INSERT INTO revocations(node_id,fingerprint,credential_id,created_at) VALUES ('node_hk',?,?,?)",
				fmt.Sprintf("fp_old_%d", i), fmt.Sprintf("cred_old_%d", i), ts)
			audit(d, "admin", "test", "node_hk", fmt.Sprintf("audit_%d", i))
		}
		audit(d, "admin", "test", "node_hk", "audit_6")

		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at) VALUES ('acmd_done_old','node_hk','check','{}','done',?,?)", old2d, old2d)
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at) VALUES ('acmd_queued_old','node_hk','check','{}','queued',?,?)", old2d, old2d)

		d.Exec("INSERT INTO operations(id,kind,user_id,subject,state,priority,created_at) VALUES ('op_hist_95d','create_user',NULL,'subj','completed',10,?)", old95d)
		d.Exec("INSERT INTO operation_targets(operation_id,node_id,state,message,request_id) VALUES ('op_hist_95d','node_hk','verified','done',NULL)")
		putMeta(d, "operation-revision:op_hist_95d", "1")
		putMeta(d, "batch-users:op_hist_95d", `["u1"]`)
		_ = old30d
	})

	w.pruneControlHistoryWithLimits(2, 2, 2, 3)

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if n := integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id='node_hk'")); n != 2 {
			t.Fatalf("expected 2 node_jobs after prune, got %d", n)
		}
		if n := integer(d.Value("SELECT count(*) FROM node_requests WHERE node_id='node_hk'")); n != 2 {
			t.Fatalf("expected 2 node_requests after prune, got %d", n)
		}
		if n := integer(d.Value("SELECT count(*) FROM revocations WHERE node_id='node_hk'")); n != 2 {
			t.Fatalf("expected 2 revocations after prune, got %d", n)
		}
		if n := integer(d.Value("SELECT count(*) FROM audit")); n != 3 {
			t.Fatalf("expected 3 audit rows after prune, got %d", n)
		}
		if d.Value("SELECT id FROM agent_commands WHERE id='acmd_done_old'") != nil {
			t.Fatal("expected old done agent_command deleted")
		}
		if d.Value("SELECT id FROM agent_commands WHERE id='acmd_queued_old'") == nil {
			t.Fatal("expected queued agent_command preserved")
		}
		if d.Value("SELECT id FROM operations WHERE id='op_hist_95d'") != nil {
			t.Fatal("expected 95d completed operation pruned")
		}
		if integer(d.Value("SELECT count(*) FROM operation_targets WHERE operation_id='op_hist_95d'")) != 0 {
			t.Fatal("expected 95d operation_targets pruned")
		}
		if d.Value("SELECT value FROM meta WHERE key='operation-revision:op_hist_95d'") != nil || d.Value("SELECT value FROM meta WHERE key='batch-users:op_hist_95d'") != nil {
			t.Fatal("expected 95d operation meta entries pruned")
		}
	})

	baseTime := time.Date(2026, 12, 10, 12, 0, 0, 0, time.UTC)
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		expiredAt := baseTime.AddDate(0, 0, -100).Format(time.RFC3339Nano)
		d.Exec("INSERT INTO connections(node_id,connection_id,started_at,observed_at) VALUES ('node_hk','conn_expired',?,?)", expiredAt, expiredAt)
		for i := 1; i <= 10; i++ {
			st := baseTime.Add(-time.Duration(11-i) * time.Minute).Format(time.RFC3339Nano)
			d.Exec("INSERT INTO connections(node_id,connection_id,started_at,observed_at) VALUES ('node_hk',?,?,?)",
				fmt.Sprintf("conn_recent_%02d", i), st, st)
		}
	})
	tr.pruneConnectionHistoryWithCap(90, 5, baseTime)
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		if n := integer(d.Value("SELECT count(*) FROM connections")); n != 5 {
			t.Fatalf("expected connections capped at 5 rows, got %d", n)
		}
		if d.Value("SELECT connection_id FROM connections WHERE connection_id='conn_expired'") != nil {
			t.Fatal("expected expired connection deleted")
		}
		if d.Value("SELECT connection_id FROM connections WHERE connection_id='conn_recent_10'") == nil ||
			d.Value("SELECT connection_id FROM connections WHERE connection_id='conn_recent_05'") != nil {
			t.Fatal("expected newest 5 recent connections retained and oldest 5 evicted")
		}
	})
}

func TestProdReadyPublicIndexBatchAndAsyncAccessDedupe(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tokA := token(48)
	keyA := hash([]byte(tokA))
	tokB := token(48)
	keyB := hash([]byte(tokB))

	filesA := map[string]string{"surge.conf": "[Proxy]\nhk = direct", "mihomo.yaml": "proxies: []"}
	filesB := map[string]string{"surge.conf": "[Proxy]\nb = direct", "mihomo.yaml": "proxies: []"}
	c.Public.PreparePublishFiles(keyA, 1, filesA)
	c.Public.PreparePublishFiles(keyB, 1, filesB)

	batch := c.Public.NewIndexBatch()
	batch.StageSet(keyA, 1, filesA, "upload=0; download=0;")
	batch.StageSet(keyB, 1, filesB, "")
	batch.StageUserinfo(keyA, "upload=10; download=20;")
	batch.StageRevoke(keyB)
	batch.Commit()

	if !strings.Contains(string(c.Public.Read(tokA, "surge.conf")), "hk = direct") {
		t.Fatal("expected committed keyA file readable")
	}
	if str(mapping(c.Public.Current()[keyA])["userinfo"]) != "upload=10; download=20;" {
		t.Fatalf("unexpected staged userinfo: %#v", c.Public.Current()[keyA])
	}
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tokB, "surge.conf") })

	// 5 秒内同一 (key, IP) 的 blocked_bot 去重；200 正常记录且 ReadAccess 立即合并内存队列
	for range 3 {
		c.Public.RecordAccessAsync(tokA, "203.0.113.5", "BotCrawler/1.0", "surge.conf", "blocked_bot")
	}
	c.Public.RecordAccessAsync(tokA, "203.0.113.5", "Surge/5", "surge.conf", "200")
	c.Public.RecordAccessAsync(tokA, "203.0.113.5", "Clash/1", "mihomo.yaml", "200")

	report := c.Public.ReadAccess(keyA)
	if integer(report["blocked_count"]) != 1 || len(array(report["items"])) != 3 {
		t.Fatalf("expected 1 blocked_bot (deduped) + 2 OK = 3 items, got %#v", report)
	}

	// 验证异步批写终会落盘到 .jsonl
	accessPath := filepath.Join(c.Public.accessDir(), keyA+".jsonl")
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !exists(accessPath) {
		time.Sleep(15 * time.Millisecond)
	}
	if !exists(accessPath) {
		t.Fatalf("expected async access log flushed to %s", accessPath)
	}
	lines := strings.Split(strings.TrimSpace(string(read(accessPath))), "\n")
	if len(lines) != 3 {
		t.Fatalf("expected 3 flushed jsonl lines, got %d (%v)", len(lines), lines)
	}
}
