package sbctl

import (
	"bytes"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestDatabaseReadWritePoolSeparationAndMigrations(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(dir) })
	dbPath := filepath.Join(dir, "control.db")
	initialize(dbPath, "control")

	// Simulate an older control.db missing agent_commands.expires_at and migration metadata.
	invalidatePooledDB(dbPath)
	rawDB, rawConn := connectMode(dbPath, "rw")
	d := newConnDB(rawConn)
	d.Exec("DROP INDEX IF EXISTS agent_commands_ready")
	d.Exec("DROP TABLE agent_commands")
	d.Exec(`CREATE TABLE agent_commands (
 id TEXT PRIMARY KEY, node_id TEXT NOT NULL REFERENCES nodes(id), action TEXT NOT NULL,
 body_ciphertext TEXT NOT NULL, state TEXT NOT NULL DEFAULT 'queued', response_ciphertext TEXT,
 error_code TEXT, created_at TEXT NOT NULL, updated_at TEXT NOT NULL,
 lease_until REAL NOT NULL DEFAULT 0
)`)
	d.Exec("DELETE FROM meta WHERE key='migration:agent-commands-expires-at'")
	rawConn.Close()
	rawDB.Close()

	initialize(dbPath, "control")
	initialize(dbPath, "control")
	transaction(dbPath, false, func(d *DB) {
		if d.Value("SELECT 1 FROM pragma_table_info('agent_commands') WHERE name='expires_at'") == nil {
			t.Fatal("migration did not restore agent_commands.expires_at")
		}
		if str(d.Value("SELECT value FROM meta WHERE key='migration:agent-commands-expires-at'")) != "1" {
			t.Fatal("migration metadata not recorded")
		}
	})

	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	// Read-only pool must reject write statements at SQLite connection level.
	if err := Attempt(func() {
		transaction(tr.Path, false, func(d *DB) {
			d.Exec("INSERT INTO observations VALUES ('ro_probe',NULL,?)", now())
		})
	}); err == nil {
		t.Fatal("read pool unexpectedly permitted write statement")
	}

	// Concurrent multi-node telemetry writes alongside heavy read queries must not hit SQLITE_BUSY.
	base := time.Now().UTC().Add(-2 * time.Minute)
	for n := range 4 {
		nodeID := fmt.Sprintf("node_w%d", n)
		snap := historySnapshot(1, base.Format(time.RFC3339Nano), "10", "20")
		snap.NodeID = nodeID
		snap.LedgerID = "ledger_" + nodeID
		snap.Seal()
		tr.Ingest(nodeID, snap)
	}
	var wg sync.WaitGroup
	errs := make(chan error, 64)
	for w := range 4 {
		wg.Add(1)
		go func(workerID int) {
			defer wg.Done()
			nodeID := fmt.Sprintf("node_w%d", workerID)
			for step := 2; step <= 12; step++ {
				at := base.Add(time.Duration(step) * time.Second)
				snap := historySnapshot(int64(step), at.Format(time.RFC3339Nano), fmt.Sprint(step*100), fmt.Sprint(step*200))
				snap.NodeID = nodeID
				snap.LedgerID = "ledger_" + nodeID
				snap.Seal()
				if err := Attempt(func() {
					sample := &liveSample{SampledAt: at, RateValid: true, UploadBps: int64(step * 10), DownloadBps: int64(step * 20), ActiveConnections: 1}
					conns := []TrafficConnection{{ID: fmt.Sprintf("c_%d_%d", workerID, step), Inbound: "anytls-in", InboundType: "anytls", Domain: "pool.example.test", Destination: "93.184.216.34:443", Outbound: "direct", OutboundType: "direct", Upload: "10", Download: "20", StartedAt: at.Format(time.RFC3339Nano), ClosedAt: at.Format(time.RFC3339Nano)}}
					transaction(tr.Path, true, func(d *DB) {
						tr.ingestSampleTx(d, nodeID, snap, "", sample, at)
						ingestConnectionBatchTx(d, nodeID, snap.LedgerID, int64(step-2), int64(step-1), false, conns)
					})
				}); err != nil {
					errs <- err
					return
				}
			}
		}(w)
	}
	views := Views{c.Settings}
	today := time.Now().In(trafficZone).Format(time.DateOnly)
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 12 {
				if err := Attempt(func() {
					views.TrafficReport(url.Values{"from": {today}, "to": {today}})
					views.liveMinutes(url.Values{"minutes": {"60"}}, time.Now())
					views.TrafficConnections(url.Values{"from": {today}, "to": {today}})
				}); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent read/write failed: %v", err)
	}
}

func TestHotReloadPreservesShortIntervalDailyAndBillingTotals(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()

	t1 := "2026-03-01T10:00:00Z"
	t2 := "2026-03-01T10:00:15Z"
	nowAt := time.Date(2026, 3, 1, 10, 1, 0, 0, time.UTC)

	s1 := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "led_reload",
		Seq:           1,
		StartedAt:     t1,
		SampledAt:     &t1,
		Inbounds:      []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Port: 443, Upload: "100", Download: "200", StartedAt: t1, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok", Gaps: 0},
	}
	s1.Seal()
	tr.Ingest("node_hk", s1)

	s2 := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "led_reload",
		Seq:           2,
		StartedAt:     t1,
		SampledAt:     &t2,
		Inbounds:      []LedgerInbound{{Tag: "anytls-in", Protocol: "anytls", Port: 443, Upload: "500", Download: "1000", StartedAt: t1, Active: true}},
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok", HasGap: true, Gaps: 1},
	}
	s2.Seal()
	tr.Ingest("node_hk", s2)

	views := Views{c.Settings}
	daily := views.TrafficReport(url.Values{"from": {"2026-03-01"}, "to": {"2026-03-01"}})
	node := mapping(array(daily["nodes"])[0])
	if str(node["inbound_upload_bytes"]) != "400" || str(node["inbound_download_bytes"]) != "800" {
		t.Fatalf("short-interval hot reload delta lost in daily history: %v", node)
	}
	if str(mapping(array(daily["periods"])[0])["status"]) != "partial" {
		t.Fatalf("hot reload period should remain marked partial: %v", daily["periods"])
	}

	hourly := views.TrafficReport(url.Values{"from": {"2026-03-01"}, "to": {"2026-03-01"}, "granularity": {"hour"}})
	upSum, downSum := new(big.Int), new(big.Int)
	for _, raw := range array(hourly["trend"]) {
		p := mapping(raw)
		if p["upload_bytes"] != nil {
			upSum.Add(upSum, bytesInt(p["upload_bytes"]))
			downSum.Add(downSum, bytesInt(p["download_bytes"]))
		}
	}
	if upSum.String() != "400" || downSum.String() != "800" {
		t.Fatalf("hourly sum mismatch after hot reload: up=%s down=%s", upSum, downSum)
	}

	billing := computeNodeBillingView(c.Settings, "node_hk", NodeBilling{QuotaBytes: "2000", ResetDay: 1, AccountingMode: "both", WarnPercent: 50}, nowAt)
	if str(billing["used_bytes"]) != "1200" || str(billing["state"]) != "warning" || str(billing["completeness"]) != "partial" {
		t.Fatalf("hot reload delta lost in billing view: %v", billing)
	}
}

func TestOrphanedQueuedAgentCommandsExpireAcrossRestart(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	reg := c.CreateAgentRegistration("admin", "orphan-cmd-reg-0001", "node_hk")
	tok := str(c.AgentRegister(M{"node_id": "node_hk", "registration_code": reg["registration_code"], "public_key": strings.Repeat("k", 40)}, "100.70.0.10")["agent_token"])

	link := parseConnection(M{"address": "100.70.0.10"})
	short := AgentTransport{Control: c, Timeout: 80 * time.Millisecond}
	expectFault(t, "NODE_UNREACHABLE", func() { short.Call(link, M{"action": "restart"}, false) })

	// Simulate an in-flight command orphaned in queued state when the controller restarts.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		cipher := c.Vault.Encrypt(M{"body": M{"action": "restart"}, "stats": false})
		d.Exec("INSERT INTO agent_commands(id,node_id,action,body_ciphertext,state,created_at,updated_at,expires_at) VALUES (?,?,?,?,?,?,?,?)", "acmd_orphan", "node_hk", "restart", cipher, "queued", now(), now(), timestamp()-10)
	})

	c2 := NewControl(c.Settings)
	c2.Initialize()

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT state,error_code FROM agent_commands WHERE id='acmd_orphan'")
		if row == nil || row["state"] != "failed" || row["error_code"] != "NODE_UNREACHABLE" {
			t.Fatalf("orphaned queued command did not expire on restart: %v", row)
		}
	})
	if poll := c2.AgentPoll(tok); poll["command"] != nil {
		t.Fatalf("expired orphaned command was delivered on poll: %v", poll)
	}
}

func TestAgentPeerAddressBindingRejectsLateralSpoofing(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.AgentAllowedCIDRs = []string{"100.64.0.0/10", "127.0.0.0/8", "::1/128"}
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	handler := API(c)

	reg := c.CreateAgentRegistration("admin", "lateral-bind-reg-001", "node_hk")
	code := str(reg["registration_code"])

	call := func(method, path string, body any, peer, tok string) *httptest.ResponseRecorder {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, path, bytes.NewReader(canonical(body)))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		r.RemoteAddr = peer
		if tok != "" {
			r.Header.Set("Authorization", "Bearer "+tok)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}

	pubKey := strings.Repeat("p", 40)
	// Another Tailnet peer attempting to register as node_hk must be rejected without consuming the code.
	spoofReg := call("POST", "/api/v1/agent/register", M{"node_id": "node_hk", "registration_code": code, "public_key": pubKey}, "100.70.0.99:5000", "")
	if spoofReg.Code != http.StatusForbidden || str(object(spoofReg.Body.Bytes())["code"]) != "AGENT_ORIGIN_REJECTED" {
		t.Fatalf("expected 403 AGENT_ORIGIN_REJECTED for spoofed register, got %d %s", spoofReg.Code, spoofReg.Body.String())
	}

	realReg := call("POST", "/api/v1/agent/register", M{"node_id": "node_hk", "registration_code": code, "public_key": pubKey}, "100.70.0.10:5000", "")
	if realReg.Code != http.StatusCreated {
		t.Fatalf("expected real peer register 201, got %d %s", realReg.Code, realReg.Body.String())
	}
	tok := str(object(realReg.Body.Bytes())["agent_token"])

	for _, tc := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/agent/poll?wait=0", nil},
		{"POST", "/api/v1/agent/receipt", M{"command_id": "acmd_none", "result": M{}}},
		{"POST", "/api/v1/agent/telemetry", M{"live": M{"upload_bps": 1, "download_bps": 2, "active_connections": 0, "sampled_at": now()}}},
	} {
		w := call(tc.method, tc.path, tc.body, "100.70.0.99:5001", tok)
		if w.Code != http.StatusForbidden || str(object(w.Body.Bytes())["code"]) != "AGENT_ORIGIN_REJECTED" {
			t.Fatalf("expected 403 AGENT_ORIGIN_REJECTED on %s from wrong tailnet peer, got %d %s", tc.path, w.Code, w.Body.String())
		}
	}

	for _, peer := range []string{"100.70.0.10:5001", "127.0.0.1:5001"} {
		if w := call("GET", "/api/v1/agent/poll?wait=0", nil, peer, tok); w.Code != http.StatusOK {
			t.Fatalf("expected poll 200 for %s, got %d %s", peer, w.Code, w.Body.String())
		}
		if w := call("POST", "/api/v1/agent/telemetry", M{"live": M{"upload_bps": 1, "download_bps": 2, "active_connections": 0, "sampled_at": now()}}, peer, tok); w.Code != http.StatusOK {
			t.Fatalf("expected telemetry 200 for %s, got %d %s", peer, w.Code, w.Body.String())
		}
	}
}

func TestVLESSClonePreservesVisionFlowAndSubscriptionCleanup(t *testing.T) {
	t.Parallel()
	s := NodeSettings{
		NodeID:       "node_vless",
		StateDir:     t.TempDir(),
		ConfigDir:    t.TempDir(),
		TemplateHash: strings.Repeat("a", 64),
	}
	config := M{
		"inbounds": []any{
			M{
				"type":        "vless",
				"tag":         "vless-in",
				"listen":      "::",
				"listen_port": 443,
				"users": []any{
					M{"name": "seed", "uuid": uuid.NewString(), "flow": "xtls-rprx-vision"},
				},
			},
		},
		"outbounds": []any{M{"type": "direct", "tag": "direct"}},
	}
	template := object(canonical(config))
	disabled := M{"inbounds": []any{}}
	p := ProtocolChange{
		Action:    "create",
		BaseHash:  catalogFor(s, config, disabled).Hash,
		Tag:       "vless-2",
		SourceTag: "vless-in",
		Listen:    "0.0.0.0",
		Port:      20443,
		Username:  "local_vless",
		UUID:      uuid.NewString(),
	}
	_, nextConfig, _, _ := planProtocol(s, config, template, disabled, p)
	cloned := findInbound(nextConfig, "vless-2")
	users := array(cloned["users"])
	if len(users) != 1 || str(mapping(users[0])["flow"]) != "xtls-rprx-vision" {
		t.Fatalf("cloned VLESS inbound lost flow attribute: %v", cloned)
	}

	store := PublicStore{Root: t.TempDir()}
	rawToken := token(48)
	key := hash([]byte(rawToken))
	for rev := int64(1); rev <= 4; rev++ {
		files := map[string]string{
			"surge.conf":  fmt.Sprintf("[General]\n# rev %d\n", rev),
			"mihomo.yaml": fmt.Sprintf("mixed-port: %d\n", 7890+rev),
		}
		store.Publish(key, rev, files)
	}
	for _, stale := range []string{"1", "2"} {
		if exists(filepath.Join(store.Root, "data", key, stale)) {
			t.Fatalf("stale subscription revision %s was not pruned", stale)
		}
	}
	for _, kept := range []string{"3", "4"} {
		if !exists(filepath.Join(store.Root, "data", key, kept)) {
			t.Fatalf("expected subscription revision %s to remain", kept)
		}
	}
	if !bytes.Contains(store.Read(rawToken, "surge.conf"), []byte("rev 4")) {
		t.Fatal("latest published subscription unreadable")
	}

	store.Revoke(key)
	if exists(filepath.Join(store.Root, "data", key)) {
		t.Fatal("revoked subscription files remained on disk")
	}
	expectFault(t, "NOT_FOUND", func() { store.Read(rawToken, "surge.conf") })
}
