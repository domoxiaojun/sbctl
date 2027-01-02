package sbctl

import (
	"fmt"
	"strings"
	"testing"
	"time"
)

type countingConfigTransport struct {
	calls int
	resp  M
}

func (t *countingConfigTransport) Call(_ NodeConnection, body M, _ bool) M {
	if body["action"] == "config_snapshot" {
		t.calls++
		return t.resp
	}
	fail("ACTION_REJECTED", "unexpected action")
	return nil
}

func TestConfigSyncSkipsUnchangedPendingRestartAndConflict(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	epoch := "2026-12-24T00:00:00Z"
	cfg := M{"inbounds": []any{}}
	semHash := digest(cfg)
	tr := &countingConfigTransport{
		resp: M{
			"node_id":       "node_hk",
			"event_seq":     int64(3),
			"semantic_hash": semHash,
			"config_hash":   strings.Repeat("a", 64),
			"runtime_epoch": epoch,
			"node_revision": int64(1),
			"template_hash": strings.Repeat("b", 64),
			"applied":       false,
			"external":      true,
			"config":        cfg,
			"projection":    M{},
		},
	}
	w := NewWorker(c, tr)
	for _, state := range []string{"pending_restart", "conflict"} {
		tr.calls = 0
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			d.Exec(`INSERT INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,error_code,checked_at,updated_at)
VALUES ('node_hk',3,?,?,?,?,?,'',?,?)
ON CONFLICT(node_id) DO UPDATE SET event_seq=excluded.event_seq,semantic_hash=excluded.semantic_hash,runtime_epoch=excluded.runtime_epoch,state=excluded.state,error_code='',checked_at=excluded.checked_at,updated_at=excluded.updated_at`,
				semHash, epoch, c.Vault.Encrypt(cfg), c.Vault.Encrypt(M{}), state, now(), now())
		})
		// Same runtime_epoch + event_seq + semantic_hash within the 5m window should skip polling.
		c.hub().applyLive("node_hk", liveSample{}, false, time.Now(), 3, semHash, epoch, true)
		w.SyncConfigSnapshots()
		if tr.calls != 0 {
			t.Fatalf("state=%s: expected unchanged pending node to skip config_snapshot poll, got %d calls", state, tr.calls)
		}

		// Once runtime_epoch changes (e.g. node restarted), sync must run immediately.
		c.hub().applyLive("node_hk", liveSample{}, false, time.Now(), 3, semHash, "2026-12-24T01:00:00Z", true)
		w.SyncConfigSnapshots()
		if tr.calls != 1 {
			t.Fatalf("state=%s: expected runtime_epoch change to trigger config_snapshot poll, got %d calls", state, tr.calls)
		}
	}
}

func TestAgentTransportClearsConsumedResponseCiphertext(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tok := token(32)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES ('node_hk',?,'pk','1.0','{}',?,'online')", hash([]byte(tok)), now())
	})
	tr := AgentTransport{Control: c, Timeout: 5 * time.Second}

	done := make(chan M, 1)
	go func() {
		done <- tr.Call(NodeConnection{}, M{"action": "config_snapshot", "node_id": "node_hk"}, false)
	}()

	var cmdID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cmdID = str(d.Value("SELECT id FROM agent_commands WHERE node_id='node_hk' ORDER BY created_at DESC LIMIT 1"))
		})
		if cmdID != "" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if cmdID == "" {
		t.Fatal("expected queued agent command")
	}

	largePayload := M{"ok": true, "blob": strings.Repeat("x", 16384)}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE agent_commands SET state='done',error_code=NULL,response_ciphertext=?,updated_at=?,lease_until=0 WHERE id=?", c.Vault.Encrypt(largePayload), now(), cmdID)
	})
	c.hub().notifyReceipt(cmdID)

	got := <-done
	if str(got["blob"]) != strings.Repeat("x", 16384) {
		t.Fatalf("unexpected decoded payload length: %d", len(str(got["blob"])))
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,response_ciphertext FROM agent_commands WHERE id=?", cmdID)
		if row == nil || row["state"] != "done" {
			t.Fatalf("expected done command row preserved, got %#v", row)
		}
		if row["response_ciphertext"] != nil {
			t.Fatalf("expected response_ciphertext cleared after caller consumed result, got %d bytes", len(str(row["response_ciphertext"])))
		}
	})
}

func TestDatabaseCompactIncrementalVacuumAndPruneLimits(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	// Verify redundant & high write-amplification indexes are not present in fresh traffic.db and dropped on legacy migration.
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_domain ON connections(started_at,domain)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_outbound ON connections(started_at,outbound)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_rule ON connections(started_at,rule)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_started ON connections(started_at)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_node_started ON connections(node_id,started_at DESC)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_upload_sort ON connections(upload,started_at,connection_id,node_id)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_download_sort ON connections(download,started_at,connection_id,node_id)")
		d.Exec("CREATE INDEX IF NOT EXISTS traffic_connections_bytes_sort ON connections(((upload>>1)+(download>>1)+(upload&download&1)),((upload&1)<>(download&1)),started_at,connection_id,node_id)")
		d.Exec("DELETE FROM meta WHERE key IN ('migration:drop-redundant-connection-indexes','migration:drop-redundant-and-sort-connection-indexes-v35')")
	})
	tr.initialize(false)
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		for _, idx := range []string{
			"traffic_connections_domain", "traffic_connections_outbound", "traffic_connections_rule",
			"traffic_connections_started", "traffic_connections_node_started",
			"traffic_connections_upload_sort", "traffic_connections_download_sort", "traffic_connections_bytes_sort",
		} {
			if d.Value("SELECT 1 FROM sqlite_master WHERE type='index' AND name=?", idx) != nil {
				t.Fatalf("expected redundant/sort index %s to be dropped by migration", idx)
			}
		}
		for _, keep := range []string{"traffic_connections_started_order", "traffic_connections_node_started_order", "traffic_connections_user_time"} {
			if d.Value("SELECT 1 FROM sqlite_master WHERE type='index' AND name=?", keep) == nil {
				t.Fatalf("expected required index %s to remain", keep)
			}
		}
	})

	// Simulate a legacy DB stuck on auto_vacuum=0 with a large freelist, then verify compactDB reclaims it.
	invalidatePooledDB(c.Settings.TrafficDB)
	rawDB, rawConn := connectMode(c.Settings.TrafficDB, "rw")
	rawD := newConnDB(rawConn)
	rawD.Exec("PRAGMA auto_vacuum=NONE")
	rawD.Exec("VACUUM")
	rawConn.Close()
	rawDB.Close()

	baseTime := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		blob := strings.Repeat("a", 512)
		for i := range 400 {
			ts := baseTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
			d.Exec("INSERT INTO connections(node_id,connection_id,domain,destination,started_at,observed_at) VALUES ('node_hk',?,?,?, ?,?)",
				fmt.Sprintf("conn_compact_%d", i), blob, blob, ts, ts)
		}
	})
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("DELETE FROM connections")
	})

	var freeBefore int64
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		if av := integer(d.Value("PRAGMA auto_vacuum")); av != 0 {
			t.Fatalf("expected auto_vacuum=0 before compact, got %d", av)
		}
		freeBefore = integer(d.Value("PRAGMA freelist_count"))
	})
	if freeBefore == 0 {
		t.Fatal("expected non-zero freelist before compact")
	}

	report := compactDB(c.Settings.TrafficDB, "traffic")
	if integer(report["auto_vacuum_after"]) != 2 || integer(report["freelist_pages_after"]) != 0 {
		t.Fatalf("expected auto_vacuum=2 and freelist=0 after compact, got %#v", report)
	}
	if integer(report["bytes_after"]) >= integer(report["bytes_before"]) {
		t.Fatalf("expected file size to shrink after compact, got %#v", report)
	}

	// Verify incrementalVacuum reclaims freelist even when pruneConnectionHistoryWithCap deletes 0 new rows.
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		blob := strings.Repeat("b", 512)
		for i := range 200 {
			ts := baseTime.Add(time.Duration(i) * time.Second).Format(time.RFC3339Nano)
			d.Exec("INSERT INTO connections(node_id,connection_id,domain,destination,started_at,observed_at) VALUES ('node_hk',?,?,?,?,?)",
				fmt.Sprintf("conn_inc_%d", i), blob, blob, ts, ts)
		}
	})
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("DELETE FROM connections")
	})
	tr.pruneConnectionHistoryWithCap(90, 500000, baseTime)
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		if fc := integer(d.Value("PRAGMA freelist_count")); fc != 0 {
			t.Fatalf("expected incrementalVacuum to reclaim freelist even with 0 deleted rows, remaining=%d", fc)
		}
	})

	// Verify pruneControlHistory trims old config_snapshot commands (>1h) and subscription_publications (>20 revisions).
	w := NewWorker(c, &fakeTransport{})
	old2h := nowMinus(2 * 3600)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at) VALUES ('acmd_snap_2h','node_hk','config_snapshot','{}','done',?,?)", old2h, old2h)
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at) VALUES ('acmd_check_2h','node_hk','check','{}','done',?,?)", old2h, old2h)
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES ('usr_pub','pub','','active',1,?)", now())
		d.Exec("INSERT INTO subscriptions(user_id,token_hash,token_ciphertext,generation,state,publish_revision) VALUES ('usr_pub',?,'cipher',1,'published',25)", strings.Repeat("c", 64))
		for rev := 1; rev <= 25; rev++ {
			d.Exec("INSERT INTO subscription_publications(user_id,revision,generation,kind,published_at,entries_json) VALUES ('usr_pub',?,1,'published',?,'[]')", rev, now())
		}
	})
	w.pruneControlHistory()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.Value("SELECT id FROM agent_commands WHERE id='acmd_snap_2h'") != nil {
			t.Fatal("expected 2h-old config_snapshot command to be pruned")
		}
		if d.Value("SELECT id FROM agent_commands WHERE id='acmd_check_2h'") == nil {
			t.Fatal("expected 2h-old non-snapshot command to remain within 24h window")
		}
		if cnt := integer(d.Value("SELECT count(*) FROM subscription_publications WHERE user_id='usr_pub'")); cnt != 20 {
			t.Fatalf("expected subscription_publications trimmed to 20 revisions, got %d", cnt)
		}
		if d.Value("SELECT revision FROM subscription_publications WHERE user_id='usr_pub' AND revision=25") == nil {
			t.Fatal("expected current published revision 25 preserved")
		}
	})
}

func TestNodeConfigProtocolCatalogIncludesLocalAndManagedUsers(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	var inboundID string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		eps := decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))
		inboundID = eps[0].InboundID
		cat := ProtocolCatalog{
			NodeID:    "node_hk",
			Hash:      strings.Repeat("a", 64),
			CheckedAt: now(),
			Items: []ProtocolItem{
				{InboundID: inboundID, Tag: eps[0].Tag, Protocol: eps[0].Protocol, Listen: "::", Port: eps[0].Port, Enabled: true, Managed: true, UserCount: 3, TLS: true},
			},
		}
		d.Exec("INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES ('node_hk',?,?) ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at", string(canonical(cat)), now())
		cfg := M{"inbounds": []any{
			M{"tag": eps[0].Tag, "type": eps[0].Protocol, "users": []any{
				M{"name": "alice_local", "password": "secret-do-not-expose"},
				M{"name": "usr_managed1", "password": "secret-managed"},
				M{"name": "sys_probe", "password": "secret-probe"},
				M{"password": "unnamed-secret"},
			}},
		}}
		d.Exec("INSERT INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,error_code,checked_at,updated_at) VALUES ('node_hk',1,?,?,?,?, 'synced','',?,?)",
			digest(cfg), "epoch1", c.Vault.Encrypt(cfg), c.Vault.Encrypt(M{}), now(), now())
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES ('usr_m1','受管小明','','active',1,?)", now())
		d.Exec("INSERT INTO credentials(id,user_id,node_id,inbound_id,protocol,generation,secret_ciphertext,fingerprint,revoked) VALUES ('cred_m1','usr_m1','node_hk',?,?,1,'cipher','fp_m1',0)", inboundID, eps[0].Protocol)
	})

	cfg := c.NodeConfig("node_hk")
	items := array(mapping(cfg["protocol_catalog"])["items"])
	if len(items) != 1 {
		t.Fatalf("expected 1 catalog item, got %d", len(items))
	}
	item := mapping(items[0])
	locals := array(item["local_users"])
	if len(locals) != 2 || str(locals[0]) != "alice_local" || str(locals[1]) != "未命名 #1" {
		t.Fatalf("unexpected local_users: %#v", locals)
	}
	managed := array(item["managed_users"])
	if len(managed) != 1 || str(mapping(managed[0])["id"]) != "usr_m1" || str(mapping(managed[0])["display_name"]) != "受管小明" {
		t.Fatalf("unexpected managed_users: %#v", managed)
	}
	if strings.Contains(string(canonical(cfg)), "secret-do-not-expose") {
		t.Fatal("protocol catalog leaked credential secret")
	}
}
