package sbctl

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// The listeners, authentication, SQLite stores and public index are real.
// Only the Agent's telemetry and credential transport are synthetic.
func TestTrafficWorkflowHTTPResetWinsOverQueuedPublication(t *testing.T) {
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	const password = "only-a-test-password"
	CreateAdmin(c.Settings, "admin", "管理员", password)
	admin := httptest.NewServer(API(c))
	defer admin.Close()
	agent := httptest.NewServer(AgentAPI(c))
	defer agent.Close()
	public := httptest.NewServer(PublicAPI(c.Settings.PublicDir))
	defer public.Close()
	client := &http.Client{Timeout: 5 * time.Second}
	var session *http.Cookie
	var csrf string
	call := func(server, method, path, key, token string, body any, status int) (http.Header, M) {
		t.Helper()
		var reader io.Reader
		if body != nil {
			reader = bytes.NewReader(canonical(body))
		}
		req, err := http.NewRequest(method, server+path, reader)
		check(err)
		if reader != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		if server == admin.URL {
			req.Header.Set("Origin", "https://admin.test")
			req.Header.Set("X-CSRF-Token", csrf)
			if session != nil {
				req.AddCookie(session)
			}
		}
		if key != "" {
			req.Header.Set("Idempotency-Key", key)
		}
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := client.Do(req)
		check(err)
		defer res.Body.Close()
		data, err := io.ReadAll(res.Body)
		check(err)
		if res.StatusCode != status {
			if server == public.URL {
				t.Fatalf("public subscription: got HTTP %d want %d", res.StatusCode, status)
			}
			t.Fatalf("%s %s: got %d want %d: %s", method, path, res.StatusCode, status, data)
		}
		if path == "/api/v1/session" {
			for _, cookie := range res.Cookies() {
				if cookie.Name == CookieName {
					session = cookie
				}
			}
		}
		if strings.Contains(res.Header.Get("Content-Type"), "application/json") {
			return res.Header, object(data)
		}
		return res.Header, nil
	}
	_, signedIn := call(admin.URL, "POST", "/api/v1/session", "", "", M{"login_name": "admin", "password": password}, 200)
	csrf = str(signedIn["csrf_token"])
	_, registered := call(admin.URL, "POST", "/api/v1/nodes/node_hk/agent-registration", "traffic-http-register", "", nil, 201)
	_, agentAuth := call(agent.URL, "POST", "/api/v1/agent/register", "", "", M{"node_id": "node_hk", "registration_code": registered["registration_code"], "public_key": strings.Repeat("k", 40)}, 201)
	agentToken := str(agentAuth["agent_token"])
	markTestEndpointsVerified(c)
	call(admin.URL, "POST", "/api/v1/users", "traffic-http-create", "", CreateUser{DisplayName: "流量闭环", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "1000"}, 202)
	worker := NewWorker(c, &fakeTransport{})
	if !worker.Step() {
		t.Fatal("expected user's local credential task to be delivered")
	}
	user := (Views{c.Settings}).Users()[0]
	id := str(user["id"])
	userPath := "/api/v1/users/" + id
	link := c.SubscriptionLink("admin", "traffic-http-link", id)
	subURL, err := url.Parse(str(link["url"]))
	check(err)
	subPath := subURL.Path
	readUsage := func(want string) {
		t.Helper()
		hdr, _ := call(public.URL, "GET", subPath, "", "", nil, 200)
		if got := hdr.Get("Subscription-Userinfo"); got != "upload="+want+"; download=0; total=1000" {
			t.Fatalf("client sees %q, should see upload=%s", got, want)
		}
	}
	minute := time.Now().UTC().Truncate(time.Minute).Add(-3 * time.Minute)
	_, cfg := call(admin.URL, "GET", "/api/v1/nodes/node_hk/config", "", "", nil, 200)
	call(admin.URL, "POST", "/api/v1/nodes/node_hk/metadata", "traffic-http-billing", "", M{
		"version": cfg["version"], "draft": cfg["draft"], "billing": NodeBilling{
			Source: "host_interface", ResetDay: minute.In(trafficZone).AddDate(0, 0, -3).Day(), QuotaBytes: "1000",
		},
	}, 200)
	base := minute.Format(time.RFC3339)
	send := func(seq int64, at time.Time, up string, measured bool, raw string) {
		t.Helper()
		snap := historySnapshot(seq, at.Format(time.RFC3339Nano), up, "0")
		snap.StartedAt = base
		snap.Inbounds[0].StartedAt = base
		snap.LocalUsers[0].StartedAt = base
		snap.ManagedUsers = []LedgerLocalUser{{Name: id, Upload: up, Download: "0", Active: true, StartedAt: base}}
		snap.Seal()
		_, receipt := call(agent.URL, "POST", "/api/v1/agent/telemetry", "", agentToken, M{
			"node_id": "node_hk", "snapshot": snap,
			"live":           M{"sampled_at": at, "rate_valid": measured, "upload_bps": 0, "download_bps": 0, "active_connections": 0},
			"host_interface": M{"name": "eth0", "boot_id": ifaceTestBoot, "ifindex": 1, "sampled_at": at, "rx_bytes": raw, "tx_bytes": "0"},
		}, 200)
		if receipt["accepted"] != true || receipt["host_interface_status"] != "recorded" {
			t.Fatal("unexpected receipt", receipt)
		}
	}
	send(1, minute.Add(5*time.Second), "0", false, "2000")
	send(2, minute.Add(65*time.Second), "900", true, "2900")
	params := url.Values{"node": {"node_hk"}, "minutes": {"3"}, "to": {minute.Add(3 * time.Minute).Format(time.RFC3339)}}
	_, minutes := call(admin.URL, "GET", "/api/v1/traffic/live/minutes?"+params.Encode(), "", "", nil, 200)
	points := array(minutes["points"])
	if len(points) != 3 || mapping(points[0])["avg_upload_bps"] != nil || mapping(points[2])["avg_upload_bps"] != nil ||
		integer(mapping(points[1])["rate_nodes"]) != 1 || mapping(points[1])["avg_upload_bps"] == nil || integer(mapping(points[1])["avg_upload_bps"]) != 0 {
		t.Fatal("baseline, measured zero and no data did not stay distinct", minutes)
	}

	_, iface := call(admin.URL, "GET", "/api/v1/traffic/interface?node=node_hk", "", "", nil, 200)
	_, billing := call(admin.URL, "GET", "/api/v1/nodes/node_hk/billing/history?cycles=2", "", "", nil, 200)
	cycles := array(billing["cycles"])
	if len(cycles) != 2 || iface["cycle_rx_bytes"] != "900" || iface["cycle_coverage"] != "partial" {
		t.Fatal("NIC traffic must expose observed bytes with partial coverage", iface, billing)
	}
	current, prior := mapping(cycles[0]), mapping(cycles[1])
	if current["cycle_from"] != iface["cycle_from"] || current["used_bytes"] != "900" ||
		current["state"] != "warning" || current["completeness"] != "partial" || prior["completeness"] != "unavailable" || prior["state"] != "unknown" {
		t.Fatal("monthly threshold or unobserved earlier cycle mislabeled", billing)
	}

	worker.Reconcile()
	readUsage("900")
	_, before := call(admin.URL, "GET", userPath, "", "", nil, 200)
	if before["quota_state"] != "warning" || before["quota_used_bytes"] != "900" {
		t.Fatal("unexpected quota before reset", before)
	}
	// Capture what a reconciliation would already have computed before the
	// operator's HTTP reset, then enter its same per-user publication path.
	raw, err := loadManagedUserTotals(c.Settings.TrafficDB)
	check(err)
	beforeReset := map[string]UserQuotaView{id: computeUserQuotaView(raw[id], userQuotaBaseline{}, "1000")}
	version := integer(before["metadata_version"])
	reset := ResetUserQuota{Version: &version, Reason: "实测开始"}
	_, receipt := call(admin.URL, "POST", userPath+"/quota-reset", "traffic-http-reset", "", reset, 200)
	if receipt["quota_used_bytes"] != "0" {
		t.Fatal("missing verified reset result", receipt)
	}
	readUsage("0")
	func() {
		unlock := c.Public.Lock()
		defer unlock()
		batch := c.Public.NewIndexBatch()
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			row := d.One("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.id=?", id)
			if stage := c.publishUserWithBatch(d, row, batch, beforeReset); stage != nil {
				stage()
			}
			batch.Commit()
		})
	}()
	readUsage("0")
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		reconcileSampledQuotaNotice(d, id, raw[id])
		if state := d.Value("SELECT state FROM alerts WHERE dedupe_key=?", "user-quota:"+id); state != "resolved" {
			t.Errorf("queued warning reopened after HTTP reset: got %v", state)
		}
	})
	_, replay := call(admin.URL, "POST", userPath+"/quota-reset", "traffic-http-reset", "", reset, 200)
	if digest(replay) != digest(receipt) {
		t.Fatal("replayed reset changed its durable response", replay)
	}
	_, currentUser := call(admin.URL, "GET", userPath, "", "", nil, 200)
	if currentUser["quota_state"] != "normal" || currentUser["quota_used_bytes"] != "0" {
		t.Fatal("quota reopened with stale use after reset", currentUser)
	}

	// An operator can also disable a user after a warning was prepared.
	send(3, minute.Add(70*time.Second), "1799", true, "2900")
	pendingWarning, err := loadManagedUserTotals(c.Settings.TrafficDB)
	check(err)
	revision := integer(currentUser["revision"])
	call(admin.URL, "POST", userPath+"/disable", "traffic-http-disable", "", DisableUser{Revision: &revision, Reason: "结束实测"}, 202)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		reconcileSampledQuotaNotice(d, id, pendingWarning[id])
		if state := d.Value("SELECT state FROM alerts WHERE dedupe_key=?", "user-quota:"+id); state != "resolved" {
			t.Fatalf("queued warning reopened after manual disable: got %v", state)
		}
	})
	call(public.URL, "GET", subPath, "", "", nil, 404)
}
