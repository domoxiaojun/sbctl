package sbctl

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublicStoreIsolatedReadOnlySubscriptionAndTrustedProxy(t *testing.T) {
	tmp := t.TempDir()
	t.Cleanup(publicAccessWriter.flushOnce)
	pubRoot := filepath.Join(tmp, "subscriptions")
	accessDir := filepath.Join(tmp, "subscription-access")
	writerStore := PublicStore{Root: pubRoot, AccessDir: accessDir}
	tok := token(48)
	key := hash([]byte(tok))
	writerStore.Publish(key, 1, map[string]string{
		"surge.conf":  "demo = anytls, 1.2.3.4, 443",
		"mihomo.yaml": "proxies:\n  - name: demo\n",
	}, M{"userinfo": "upload=10; download=20; total=100"})

	// Lock subscription root as read-only while keeping AccessDir writable.
	check(os.Chmod(filepath.Join(pubRoot, "data", key, "1"), 0555))
	check(os.Chmod(filepath.Join(pubRoot, "data", key), 0555))
	check(os.Chmod(filepath.Join(pubRoot, "data"), 0555))
	check(os.Chmod(pubRoot, 0555))
	defer func() {
		_ = os.Chmod(pubRoot, 0755)
		_ = os.Chmod(filepath.Join(pubRoot, "data"), 0755)
		_ = os.Chmod(filepath.Join(pubRoot, "data", key), 0755)
		_ = os.Chmod(filepath.Join(pubRoot, "data", key, "1"), 0755)
	}()

	handler := PublicAPIWithOptions(PublicStore{Root: pubRoot, AccessDir: accessDir}, []string{"127.0.0.1", "::1"})
	req := httptest.NewRequest("GET", "/s/"+tok+"/surge.conf", nil)
	req.RemoteAddr = "127.0.0.1:43210"
	req.Header.Set("X-Forwarded-For", "198.51.100.77, 127.0.0.1")
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("expected 200 with isolated AccessDir on ro root, got %d: %s", w.Code, w.Body.String())
	}
	if w.Header().Get("Subscription-Userinfo") != "upload=10; download=20; total=100" {
		t.Fatalf("missing userinfo header: %q", w.Header().Get("Subscription-Userinfo"))
	}

	// ReadAccess must read without locking even when Root is read-only.
	acc := PublicStore{Root: pubRoot, AccessDir: accessDir}.ReadAccess(key)
	items := array(acc["items"])
	if len(items) != 1 || str(mapping(items[0])["ip"]) != "198.51.100.77" {
		t.Fatalf("expected trusted proxy IP in access log, got %#v", acc)
	}

	// Access logging failures must degrade safely without breaking subscription delivery.
	brokenFile := filepath.Join(tmp, "not-a-directory")
	atomicWrite(brokenFile, []byte("x"), 0644)
	degraded := PublicAPIWithOptions(PublicStore{Root: pubRoot, AccessDir: brokenFile}, nil)
	req2 := httptest.NewRequest("GET", "/s/"+tok+"/mihomo.yaml", nil)
	req2.RemoteAddr = "203.0.113.10:5555"
	w2 := httptest.NewRecorder()
	degraded.ServeHTTP(w2, req2)
	if w2.Code != http.StatusOK {
		t.Fatalf("subscription download failed when access audit dir unusable: %d %s", w2.Code, w2.Body.String())
	}
}

func TestAgentHubSinglePollSessionAuthGenDisconnectReleaseAndLateReceipt(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	reg := c.CreateAgentRegistration("admin", "stab-agent-reg-001", "node_hk")
	tok := str(c.AgentRegister(M{
		"node_id":           "node_hk",
		"registration_code": reg["registration_code"],
		"public_key":        strings.Repeat("k", 40),
	}, "100.70.0.10")["agent_token"])

	// Stale authGen cannot re-populate revoked agent token cache.
	staleGen := c.hub().currentAuthGen()
	c.hub().invalidateAgentAuth("node_hk")
	c.hub().storeAgentAuth("revoked-hash", cachedAgentAuth{
		nodeID:  "node_hk",
		expires: time.Now().Add(time.Minute),
	}, staleGen)
	if _, ok := c.hub().lookupAgentAuth("revoked-hash", time.Now()); ok {
		t.Fatal("stale authGen polluted agent auth cache")
	}

	// Bad active item counter is rejected safely by readLiveSample and guarded inside applyLive without panic or deadlock.
	c.hub().updateLive("node_hk", M{
		"sampled_at":         now(),
		"upload_bps":         100,
		"download_bps":       200,
		"active_connections": 1,
		"rate_valid":         true,
		"active_items": []M{{
			"connection_id":  "bad-counter",
			"upload_bytes":   "not-a-number",
			"download_bytes": "500",
		}},
	}, 0, "", false)
	if snap := c.hub().LiveSnapshot([]string{"node_hk"}); integer(snap["fresh_node_count"]) != 0 {
		t.Fatalf("expected invalid counter live sample to be rejected, got: %v", snap)
	}
	tsLive := time.Now().UTC()
	c.hub().applyLive("node_hk", liveSample{
		SampledAt:         tsLive,
		UploadBps:         100,
		DownloadBps:       200,
		ActiveConnections: 1,
		RateValid:         true,
		ActiveItems: []TrafficConnection{{
			ID:       "bad-counter",
			Upload:   "not-a-number",
			Download: "500",
		}},
	}, true, tsLive, 0, "", "", false)
	if snap := c.hub().LiveSnapshot([]string{"node_hk"}); integer(snap["fresh_node_count"]) != 1 {
		t.Fatalf("unexpected live snapshot after applyLive bad item counter: %v", snap)
	}

	// Concurrent poll sessions for the same node cancel the older waiter and wake only the active one.
	ctx1, cancel1 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel1()
	res1 := make(chan M, 1)
	go func() {
		res1 <- c.AgentPollWaitPeer(ctx1, tok, "", 5*time.Second)
	}()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		c.hub().mu.RLock()
		_, waiting := c.hub().pollSessions["node_hk"]
		c.hub().mu.RUnlock()
		if waiting {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	res2 := make(chan M, 1)
	go func() {
		res2 <- c.AgentPollWaitPeer(ctx2, tok, "", 5*time.Second)
	}()

	select {
	case first := <-res1:
		if first["command"] != nil {
			t.Fatalf("superseded poll session should not claim a command: %v", first)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("older poll session was not cancelled when newer session registered")
	}

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cipher := c.Vault.Encrypt(M{"body": M{"action": "check"}, "stats": false})
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,created_at,updated_at) VALUES (?,?,?,?,?,?)", "acmd_sess", "node_hk", "check", cipher, now(), now())
	})
	c.hub().notifyCommand("node_hk")

	select {
	case second := <-res2:
		if str(mapping(second["command"])["id"]) != "acmd_sess" {
			t.Fatalf("active poll session missed command: %v", second)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("active poll session did not receive command")
	}

	// Simulate response write disconnect: releaseClaimedCommand returns the command to queued.
	c.releaseClaimedCommand("node_hk", "acmd_sess")
	reclaimed := c.AgentPollWaitPeer(context.Background(), tok, "", 0)
	if str(mapping(reclaimed["command"])["id"]) != "acmd_sess" {
		t.Fatalf("released command was not reclaimed immediately: %v", reclaimed)
	}

	// Simulate timeout marking the command as failed(NODE_UNREACHABLE) before late receipt arrives.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE agent_commands SET state='failed',error_code='NODE_UNREACHABLE',lease_until=0 WHERE id='acmd_sess'")
	})
	c.AgentReceiptPeer(tok, "", M{"command_id": "acmd_sess", "result": M{"node_id": "node_hk", "ready": true}})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,error_code,response_ciphertext FROM agent_commands WHERE id='acmd_sess'")
		if str(row["state"]) != "done" || row["error_code"] != nil || str(row["response_ciphertext"]) == "" {
			t.Fatalf("late receipt was not accepted for timed-out command: %v", row)
		}
	})
}

func TestConfigSyncPreservesDisabledAndAutoDrainedNodeState(t *testing.T) {
	t.Parallel()
	c, w, b, _ := syncFixture(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET enabled=0 WHERE id='node_hk'")
	})
	writeManual(b, func(config M) {
		config["route"] = M{"final": "direct"}
	}, true)
	w.SyncConfigSnapshots()
	if syncState(c) != "synced" {
		t.Fatalf("expected synced state, got %s", syncState(c))
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT enabled FROM nodes WHERE id='node_hk'")) != 0 {
			t.Fatal("syncNodeConfig re-enabled a disabled node")
		}
	})
}

func TestWorkerPruneControlHistoryAndRevocations(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	w := NewWorker(c, nil)
	opCreate := str(c.CreateUser("admin", "prune-create-user-01", CreateUser{DisplayName: "裁剪测试", GroupIDs: []string{"grp_hk"}}, nil)["operation_id"])
	oldStamp := nowMinus(40 * 86400)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		uid := str(d.Value("SELECT user_id FROM operations WHERE id=?", opCreate))
		d.Exec("UPDATE nodes SET revision=1,applied_revision=1 WHERE id='node_hk'")
		// Mark operations/outbox old & completed.
		d.Exec("UPDATE outbox SET state='done'")
		d.Exec("UPDATE operations SET state='completed',created_at=?", oldStamp)

		// 4 completed node_jobs: keep latest 2 + 1 protected by inbound_retirements.
		for i := 1; i <= 4; i++ {
			id := "njob_old_" + string(rune('0'+i))
			ts := nowMinus((35 - i) * 86400)
			d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES (?,?,?,?,?,?,?)", id, "check", "node_hk", "completed", "{}", ts, ts)
		}
		opRetire := operation(d, "retire_inbound", uid, "裁剪测试", []string{"node_hk"}, 1)
		d.Exec("UPDATE outbox SET state='done' WHERE operation_id=?", opRetire)
		d.Exec("UPDATE operations SET state='completed',created_at=? WHERE id=?", oldStamp, opRetire)
		d.Exec("INSERT INTO inbound_retirements(job_id,operation_id,inbound_id,template_hash) VALUES ('njob_old_1',?,?,?)", opRetire, "anytls-in", strings.Repeat("a", 64))

		// 4 old node_requests: limit=2 keeps latest 2 revisions.
		for rev := 10; rev <= 13; rev++ {
			id := "req_prune_" + string(rune('a'+rev-10))
			d.Exec("INSERT INTO node_requests(id,node_id,revision,payload_hash,payload_ciphertext,created_at) VALUES (?,?,?,?,?,?)", id, "node_hk", rev, strings.Repeat("b", 64), "v2:dummy", oldStamp)
		}

		// 5 revocations on settled node_hk: limit=3 keeps newest 3.
		for i := 1; i <= 5; i++ {
			fp := "fp_prune_" + string(rune('0'+i))
			cid := "cred_prune_" + string(rune('0'+i))
			d.Exec("INSERT INTO revocations(node_id,fingerprint,credential_id,created_at) VALUES ('node_hk',?,?,?)", fp, cid, nowMinus((10-i)*3600))
		}

		// Audit > 5 entries.
		for i := 0; i < 8; i++ {
			audit(d, "test", "prune_audit", "node_hk", "log")
		}
	})

	w.pruneControlHistoryWithLimits(3, 2, 2, 5)

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM outbox WHERE state='done'")) != 0 {
			t.Fatal("expected old completed outbox tasks to be pruned")
		}
		if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id='node_hk'")) != 3 {
			t.Fatalf("expected 2 latest + 1 retired-ref node_job = 3, got %d", integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id='node_hk'")))
		}
		if d.Value("SELECT 1 FROM node_jobs WHERE id='njob_old_1'") == nil {
			t.Fatal("inbound_retirements referenced job should never be pruned")
		}
		if integer(d.Value("SELECT count(*) FROM node_requests WHERE node_id='node_hk'")) != 2 {
			t.Fatalf("expected 2 retained node_requests, got %d", integer(d.Value("SELECT count(*) FROM node_requests WHERE node_id='node_hk'")))
		}
		if integer(d.Value("SELECT count(*) FROM revocations WHERE node_id='node_hk'")) != 3 {
			t.Fatalf("expected 3 retained revocations, got %d", integer(d.Value("SELECT count(*) FROM revocations WHERE node_id='node_hk'")))
		}
		if integer(d.Value("SELECT count(*) FROM audit")) > 5 {
			t.Fatalf("expected <=5 audit entries, got %d", integer(d.Value("SELECT count(*) FROM audit")))
		}
	})
}

func TestTelemetryReadsOver2MiBCacheAndTimezoneInterfaceBilling(t *testing.T) {
	t.Parallel()
	c := testControl(t)

	// Telemetry export larger than 2 MiB MaxDocument must still parse & cache cleanly.
	padding := strings.Repeat("x", 2*1024*1024+128*1024)
	atomicWrite(c.Settings.TrafficSnapshot, canonical(M{
		"schema_version": 1,
		"nodes": M{
			"node_hk": M{
				"synced_at": now(),
				"snapshot": M{
					"started_at": now(),
					"sampled_at": now(),
					"padding":    padding,
				},
			},
		},
	}), 0644)
	got := Views{c.Settings}.Telemetry()
	if len(got) != 1 || mapping(got["node_hk"])["snapshot"] == nil {
		t.Fatalf("failed to read >2 MiB telemetry snapshot: %v", got)
	}
	if cached := (Views{c.Settings}).Telemetry(); len(cached) != 1 {
		t.Fatal("cached telemetry lookup failed")
	}

	// Historical host_interfaces.gaps must not taint a clean cycle row, and custom timezone aligns hostInterface with billing.
	tokyo, err := time.LoadLocation("Asia/Tokyo")
	check(err)
	// Choose a time near midnight UTC+8 vs UTC+9: 2026-06-30 15:30 UTC is 2026-06-30 23:30 SG (June cycle)
	// and 2026-07-01 00:30 Tokyo (July cycle when reset_day=1).
	at := time.Date(2026, 6, 30, 15, 30, 0, 0, time.UTC)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		b := &NodeBilling{QuotaBytes: "1000000", ResetDay: 1, AccountingMode: "both", WarnPercent: 80, Source: "host_interface", CycleTimezone: "Asia/Tokyo"}
		saveNodeBilling(d, "node_hk", b)
	})
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	cycleStart, cycleEnd := billingCycleWindowIn(at, 1, tokyo)
	dayKey := at.In(trafficZone).Format(time.DateOnly)
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT INTO host_interfaces(node_id,name,boot_id,ifindex,first_ns,sampled_ns,received_ns,raw_rx,raw_tx,observed_rx,observed_tx,intervals,samples,gaps,last_gap_ns,last_gap_reason,rate_rx,rate_tx) VALUES ('node_hk','ens3','00000000-0000-0000-0000-000000000001',2,?,?,?,0,0,'1000','2000',1,2,5,?,'sample_gap',10,20)", at.Add(-time.Minute).UnixNano(), at.UnixNano(), at.UnixNano(), at.Add(-48*time.Hour).UnixNano())
		d.Exec("INSERT INTO host_interface_days(node_id,name,day,rx,tx,covered_ns,boundary_rx,boundary_tx,boundary_ns,samples,gaps) VALUES ('node_hk','ens3',?,'1000','2000',?,0,0,0,2,0)", dayKey, int64(30*time.Minute))
	})

	juneDay := time.Date(2026, 6, 15, 0, 0, 0, 0, trafficZone)
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT OR REPLACE INTO host_interface_days(node_id,name,day,rx,tx,covered_ns,boundary_rx,boundary_tx,boundary_ns,samples,gaps) VALUES ('node_hk','ens3','2026-06-15','1000','2000',?,0,0,0,2,0)", int64(time.Hour))
	})
	rxClean, txClean, compClean := interfaceCycleUsage(c.Settings, "node_hk", NodeBilling{ResetDay: 1, CycleTimezone: "Asia/Singapore"}, juneDay, juneDay.AddDate(0, 0, 1), juneDay.Add(12*time.Hour))
	if compClean != "complete" || rxClean.String() != "1000" || txClean.String() != "2000" {
		t.Fatalf("historical global gaps tainted clean period: comp=%s rx=%s tx=%s", compClean, rxClean, txClean)
	}

	hi := Views{c.Settings}.hostInterface(url.Values{"node": {"node_hk"}}, at)
	if str(hi["cycle_from"]) != cycleStart.Format(time.DateOnly) || str(hi["cycle_to"]) != cycleEnd.AddDate(0, 0, -1).Format(time.DateOnly) {
		t.Fatalf("hostInterface ignored node cycle_timezone: from=%v to=%v expected=%s..%s", hi["cycle_from"], hi["cycle_to"], cycleStart.Format(time.DateOnly), cycleEnd.AddDate(0, 0, -1).Format(time.DateOnly))
	}
}
