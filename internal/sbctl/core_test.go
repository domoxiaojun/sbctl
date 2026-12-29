package sbctl

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func expectFault(t *testing.T, code string, fn func()) {
	t.Helper()
	err := Attempt(fn)
	if err == nil {
		t.Fatalf("expected %s", code)
	}
	f := PublicFault(err)
	if f.Code != code {
		t.Fatalf("expected %s, got %s (%T)", code, f.Code, err)
	}
}
func testControl(t *testing.T) *Control {
	t.Helper()
	dir := t.TempDir()
	t.Cleanup(publicAccessWriter.flushOnce)
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.KeyFile = filepath.Join(dir, "key")
	s.PublicDir = filepath.Join(dir, "publication", "subscriptions")
	s.TrafficSnapshot = filepath.Join(dir, "traffic.json")
	s.TrafficDB = filepath.Join(dir, "traffic.db")
	t.Cleanup(func() {
		invalidatePooledDB(s.ControlDB)
		invalidatePooledDB(s.TrafficDB)
	})
	s.InventoryFile = filepath.Join(dir, "inventory.json")
	s.PublicBaseURL = "https://sub.test"
	s.AllowedOrigins = []string{"https://admin.test"}
	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	c.Register(M{"id": "node_hk", "name": "香港", "region": "hk", "location": "香港", "connection": M{"address": "100.70.0.10"}, "endpoints": []Endpoint{{Protocol: "anytls", Tag: "anytls-in", Server: "example.test", Port: 443, SNI: "example.test"}, {Protocol: "tuic", Tag: "tuic-in", Server: "example.test", Port: 443, SNI: "example.test"}}, "template_hash": strings.Repeat("a", 64), "image_digest": "sha256:" + strings.Repeat("b", 64), "group_id": "grp_hk", "group_name": "香港"})
	markTestEndpointsVerified(c)
	return c
}

func markTestEndpointsVerified(c *Control) {
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for _, n := range d.Rows("SELECT id,template_hash,endpoints_json FROM nodes") {
			endpoints := decodeEndpoints(n["endpoints_json"])
			proof := M{"template_hash": n["template_hash"], "endpoints_hash": digest(endpoints), "config_hash": n["template_hash"], "runtime_epoch": "fixture@1", "checked_at": now()}
			saveProbeVerification(d, str(n["id"]), M{"template_hash": n["template_hash"], "endpoints": endpoints, "probe_verification": proof})
		}
	})
}

type fakeTransport struct {
	Requests []NodeRequest
	State    string
}

func (f *fakeTransport) Call(n NodeConnection, body M, stats bool) M {
	r := parseRequest(body["request"])
	f.Requests = append(f.Requests, r)
	state := f.State
	if state == "" {
		state = "verified"
	}
	return M{"node_id": r.NodeID, "latest": M{"id": r.RequestID, "revision": r.NodeRevision, "payload_hash": r.PayloadHash, "state": state}}
}
func TestAuthenticationAndVault(t *testing.T) {
	c := testControl(t)
	s := c.Settings
	password := "unit-test-admin-password"
	CreateAdmin(s, "admin", "管理员", password)
	expectFault(t, "LOGIN_FAILED", func() { Login(s, "admin", "wrong", "test") })
	tok, admin := Login(s, "admin", password, "test")
	if digest(Authenticate(s, tok)) != digest(admin) {
		t.Fatal("session mismatch")
	}
	if bytes.Contains(read(s.ControlDB), []byte(password)) || bytes.Contains(read(s.ControlDB), []byte(tok)) {
		t.Fatal("plaintext authentication material in database")
	}
	Logout(s, tok)
	expectFault(t, "UNAUTHENTICATED", func() { Authenticate(s, tok) })
	for range 10 {
		expectFault(t, "LOGIN_FAILED", func() { Login(s, "admin", "wrong", "limited") })
	}
	expectFault(t, "LOGIN_RATE_LIMIT", func() { Login(s, "admin", password, "limited") })
	encrypted := c.Vault.Encrypt(M{"password": "proxy-secret"})
	if strings.Contains(encrypted, "proxy-secret") || mapping(c.Vault.Decrypt(encrypted))["password"] != "proxy-secret" {
		t.Fatal("vault round trip")
	}
	expectFault(t, "KEY_MISMATCH", func() { c.Vault.Decrypt(encrypted[:len(encrypted)-6] + "wrong!") })
	if c.Vault.CSRF("one") == c.Vault.CSRF("two") {
		t.Fatal("unbound csrf")
	}
	expectFault(t, "KEY_EXISTS", func() { CreateKey(s.KeyFile) })
}
func TestControlPublishRevokeAndLateTask(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	req := CreateUser{DisplayName: "用户 & <> ", GroupIDs: []string{"grp_hk"}}
	created := c.CreateUser("admin", "request-create-0001", req, nil)
	if digest(created) != digest(c.CreateUser("admin", "request-create-0001", req, nil)) {
		t.Fatal("non-idempotent create")
	}
	expectFault(t, "HASH_CONFLICT", func() {
		c.CreateUser("admin", "request-create-0001", CreateUser{DisplayName: "other", GroupIDs: []string{"grp_hk"}}, nil)
	})
	f := &fakeTransport{}
	w := NewWorker(c, f)
	if !w.Step() {
		t.Fatal("not processed")
	}
	views := Views{c.Settings}
	u := views.Users()[0]
	if u["status"] != "active" || one(views.Operations(), str(created["operation_id"]))["state"] != "completed" {
		t.Fatal("publication incomplete")
	}
	links := c.SubscriptionLink("admin", "request-link-00001", str(u["id"]))
	tok := strings.Split(str(links["url"]), "/")[4]
	for _, name := range []string{"surge.conf", "mihomo.yaml"} {
		if len(c.Public.Read(tok, name)) == 0 {
			t.Fatal("empty subscription")
		}
	}
	rev := integer(u["revision"])
	disabled := c.DisableUser("admin", "request-disable-01", str(u["id"]), DisableUser{&rev, "test"})
	for _, name := range []string{"surge.conf", "mihomo.yaml"} {
		expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok, name) })
	}
	w.Step()
	last := f.Requests[len(f.Requests)-1]
	if len(last.Users) != 0 || len(last.Revoked) != 2 {
		t.Fatal("revocations missing")
	}
	if one(views.Operations(), str(disabled["operation_id"]))["state"] != "completed" {
		t.Fatal("disable incomplete")
	}
	expectFault(t, "NOT_READY", func() { c.SubscriptionLink("admin", "request-link-00001", str(u["id"])) })
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE outbox SET state='queued',next_attempt_at=? WHERE operation_id=?", timestamp()-1, created["operation_id"])
	})
	w.Step()
	if len(f.Requests[len(f.Requests)-1].Users) != 0 || views.Users()[0]["status"] != "disabled" {
		t.Fatal("late task restored revoked user")
	}
	if integer(views.Overview()["user_count"]) != 0 {
		t.Fatal("active count")
	}
}
func TestConcurrentIdempotentCreateAndClaims(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	var wg sync.WaitGroup
	out := make(chan M, 6)
	errs := make(chan error, 6)
	for range 6 {
		wg.Go(func() {
			var r M
			e := Attempt(func() {
				r = c.CreateUser("admin", "concurrent-request-01", CreateUser{DisplayName: "concurrent", GroupIDs: []string{"grp_hk"}}, nil)
			})
			if e != nil {
				errs <- e
			} else {
				out <- r
			}
		})
	}
	wg.Wait()
	close(errs)
	close(out)
	for e := range errs {
		t.Fatal(e)
	}
	id := ""
	for r := range out {
		if id != "" && id != str(r["operation_id"]) {
			t.Fatal("duplicate operation")
		}
		id = str(r["operation_id"])
	}
	if len(Views{c.Settings}.Users()) != 1 {
		t.Fatal("duplicate user")
	}
	claims := make(chan M, 2)
	for range 2 {
		wg.Go(func() { claims <- NewWorker(c, &fakeTransport{}).Claim() })
	}
	wg.Wait()
	close(claims)
	count := 0
	for v := range claims {
		if v != nil {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("concurrent claims %d", count)
	}
}
func TestJSONAndWireValidation(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{`{"a":1,"a":2}`, `{"a":{"b":1,"b":2}}`, `{} {}`, `{"a":NaN}`, "{\"a\":\"\xff\"}"} {
		expectFault(t, "INVALID_JSON", func() { object([]byte(raw)) })
	}
	expectFault(t, "INVALID_REQUEST", func() { var c CreateUser; decode([]byte(`{"display_name":"x","unexpected":true}`), &c) })
	r := NodeRequest{SchemaVersion: 1, NodeID: "node_hk", RequestID: "req_1", NodeRevision: 1, TemplateHash: strings.Repeat("a", 64), EngineBuildID: strings.Repeat("b", 64), Users: []Credential{{"usr_alice", "anytls", "cred_alice", 1, "password", nil, 0, ""}}, Revoked: []string{}}
	r.Seal()
	r.Verify()
	r.Users[0].Password = "changed"
	expectFault(t, "HASH_MISMATCH", r.Verify)
	r.Revoked = []string{r.Users[0].Fingerprint()}
	expectFault(t, "REQUEST_INVALID", r.Seal)
	for _, addr := range []string{"127.0.0.1", "0.0.0.0", "224.0.0.1", "169.254.1.1", "-oProxyCommand=x"} {
		expectFault(t, "CONNECTION_INVALID", func() { parseConnection(M{"address": addr}) })
	}
	if got := parseConnection(M{"address": "203.0.113.10"}); got.Address != "203.0.113.10" {
		t.Fatalf("expected public IPv4 accepted, got %+v", got)
	}
	if got := parseConnection(M{"address": "2001:db8::10"}); got.Address != "2001:db8::10" {
		t.Fatalf("expected public IPv6 accepted, got %+v", got)
	}
}
func testRuntime() Runtime {
	return Runtime{ContainerID: "container", StartedAt: "epoch-1", Running: true, ConfigHash: strings.Repeat("a", 64), NodeRevision: 1, Users: []string{"usr_alice"}, ImageDigest: "sha256:" + strings.Repeat("b", 64)}
}
func counters(up, down string) []M {
	return []M{{"name": "inbound>>>relay>>>traffic>>>uplink", "value": up}, {"name": "inbound>>>relay>>>traffic>>>downlink", "value": down}}
}
func TestPublicationTamperAndTraversal(t *testing.T) {
	t.Parallel()
	p := PublicStore{Root: t.TempDir()}
	tok := token(48)
	key := hash([]byte(tok))
	p.Publish(key, 1, map[string]string{"surge.conf": "test", "mihomo.yaml": "test"})
	atomicWrite(filepath.Join(p.Root, "data", key, "1", "surge.conf"), []byte("tampered"), 0644)
	expectFault(t, "PUBLICATION_INVALID", func() { p.Read(tok, "surge.conf") })
	expectFault(t, "NOT_FOUND", func() { p.Read(tok, "../../etc/passwd") })
}
func TestFreshnessAndLargeTotals(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	snapshot := M{"started_at": now(), "sampled_at": now(), "inbounds": []M{{"tag": "relay", "protocol": "direct", "upload_bytes": "9223372036854775807", "download_bytes": "9223372036854775807", "started_at": now(), "active": true}}, "data_quality": M{"integrity_state": "ok", "gap_count": 0, "has_historical_gap": false}}
	atomicWrite(c.Settings.TrafficSnapshot, canonical(M{"nodes": M{"node_hk": M{"snapshot": snapshot, "synced_at": now()}}}), 0644)
	v := Views{c.Settings}
	r := v.Nodes()[0]
	if r["status"] != "online" || r["agent_state"] != "unregistered" || r["live_fresh"] != false {
		t.Fatal("legacy node with fresh cumulative statistics can still lack live telemetry")
	}
	if str(r["inbound_upload_bytes"]) != "9223372036854775807" {
		t.Fatal("integer precision")
	}
	snapshot["sampled_at"] = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	atomicWrite(c.Settings.TrafficSnapshot, canonical(M{"nodes": M{"node_hk": M{"snapshot": snapshot, "synced_at": now()}}}), 0644)
	if v.Nodes()[0]["status"] != "offline" {
		t.Fatal("stale")
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES (?,?,?,?,?,?,?)", "node_hk", hashToken("test-agent"), strings.Repeat("k", 40), Version, "{}", now(), "online")
	})
	if r := v.Nodes()[0]; r["status"] != "degraded" || r["agent_state"] != "online" {
		t.Fatal("online agent with stale telemetry must be degraded")
	}
	if r := v.nodesFrom(M{})[0]; r["status"] != "degraded" || r["agent_state"] != "online" || r["live_fresh"] != false {
		t.Fatal("online agent can still be waiting for its first telemetry sample")
	}
	snapshot["sampled_at"] = now()
	atomicWrite(c.Settings.TrafficSnapshot, canonical(M{"nodes": M{"node_hk": M{"snapshot": snapshot, "synced_at": now()}}}), 0644)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE agents SET last_seen=? WHERE node_id=?", nowMinus(120), "node_hk")
	})
	if r := v.Nodes()[0]; r["status"] != "offline" || r["agent_state"] != "offline" {
		t.Fatal("offline agent must remain offline with fresh telemetry")
	}
}
func readDBWithWAL(path string) []byte {
	b, err := os.ReadFile(path)
	check(err)
	if wal, err := os.ReadFile(path + "-wal"); err == nil {
		b = append(append([]byte(nil), b...), wal...)
	}
	return b
}
