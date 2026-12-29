package sbctl

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTPGzipAndStaticAssetCacheHeaders(t *testing.T) {
	c := testControl(t)
	webDist := t.TempDir()
	assetsDir := filepath.Join(webDist, "assets")
	check(os.MkdirAll(assetsDir, 0755))
	jsBody := strings.Repeat("console.log('sbctl-immutable-asset');\n", 100)
	check(os.WriteFile(filepath.Join(assetsDir, "index-abc123.js"), []byte(jsBody), 0644))
	check(os.WriteFile(filepath.Join(webDist, "index.html"), []byte("<!doctype html><html><body>ok</body></html>"), 0644))
	c.Settings.WebDir = webDist

	server := httptest.NewServer(API(c))
	defer server.Close()
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}

	// 1. Static /assets/ gets immutable Cache-Control and gzip compression.
	req, err := http.NewRequest(http.MethodGet, server.URL+"/assets/index-abc123.js", nil)
	check(err)
	req.Header.Set("Accept-Encoding", "gzip")
	resp, err := client.Do(req)
	check(err)
	defer resp.Body.Close()
	if got := resp.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("expected immutable Cache-Control on /assets/, got %q", got)
	}
	if got := resp.Header.Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("expected gzip Content-Encoding on /assets/*.js, got %q", got)
	}
	gr, err := gzip.NewReader(resp.Body)
	check(err)
	raw, err := io.ReadAll(gr)
	check(err)
	_ = gr.Close()
	if string(raw) != jsBody {
		t.Fatalf("decompressed asset mismatch: len=%d want=%d", len(raw), len(jsBody))
	}

	// 2. /api/v1/session must NOT be gzip-compressed (BREACH protection on CSRF/session responses).
	sessionReq, err := http.NewRequest(http.MethodGet, server.URL+"/api/v1/session", nil)
	check(err)
	sessionReq.Header.Set("Accept-Encoding", "gzip")
	sessionResp, err := client.Do(sessionReq)
	check(err)
	defer sessionResp.Body.Close()
	if got := sessionResp.Header.Get("Content-Encoding"); got != "" {
		t.Fatalf("expected /api/v1/session not to be gzipped, got %q", got)
	}

	// 3. Regular JSON GET endpoint (/healthz) IS gzip-compressed when client accepts gzip.
	healthReq, err := http.NewRequest(http.MethodGet, server.URL+"/healthz", nil)
	check(err)
	healthReq.Header.Set("Accept-Encoding", "gzip")
	healthResp, err := client.Do(healthReq)
	check(err)
	defer healthResp.Body.Close()
	if got := healthResp.Header.Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("expected gzip on /healthz, got %q", got)
	}
	hgr, err := gzip.NewReader(healthResp.Body)
	check(err)
	hBody, err := io.ReadAll(hgr)
	check(err)
	_ = hgr.Close()
	if !strings.Contains(string(hBody), `"status":"ok"`) {
		t.Fatalf("unexpected /healthz body: %s", string(hBody))
	}
}

func TestUserQuotaCycleKeyClamping(t *testing.T) {
	t.Parallel()
	loc := userQuotaTimezone()
	// Normal date before/on reset day.
	if got := userQuotaCycleKey(time.Date(2026, 5, 14, 23, 59, 0, 0, loc), 15); got != "2026-04" {
		t.Fatalf("expected 2026-04 before reset day 15, got %q", got)
	}
	if got := userQuotaCycleKey(time.Date(2026, 5, 15, 0, 1, 0, 0, loc), 15); got != "2026-05" {
		t.Fatalf("expected 2026-05 on reset day 15, got %q", got)
	}
	// Reset day 31 clamps to Feb 28 in non-leap year 2026.
	if got := userQuotaCycleKey(time.Date(2026, 2, 27, 12, 0, 0, 0, loc), 31); got != "2026-01" {
		t.Fatalf("expected 2026-01 on Feb 27 for resetDay 31, got %q", got)
	}
	if got := userQuotaCycleKey(time.Date(2026, 2, 28, 12, 0, 0, 0, loc), 31); got != "2026-02" {
		t.Fatalf("expected 2026-02 on Feb 28 for resetDay 31, got %q", got)
	}
	// Reset day 0 returns empty string.
	if got := userQuotaCycleKey(time.Now(), 0); got != "" {
		t.Fatalf("expected empty cycle key for resetDay 0, got %q", got)
	}
}

func TestUserMonthlyQuotaAutoResetAndReenable(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	traffic := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	traffic.Initialize()
	tr := &fakeTransport{}
	w := NewWorker(c, tr)

	// Create three users with 100 MiB quota and monthly reset on day 15:
	// u1: exceeded quota (auto-disabled -> should auto-reset & auto-reenable on new cycle)
	// u2: manually disabled (should reset quota baseline, must NOT auto-reenable)
	// u3: expired + quota-disabled (should reset quota baseline, must NOT auto-reenable)
	c.CreateUser("admin", "mreset-create-u1-001", CreateUser{DisplayName: "超额用户", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "1000", QuotaResetDay: 15}, nil)
	c.CreateUser("admin", "mreset-create-u2-001", CreateUser{DisplayName: "手动禁用", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "1000", QuotaResetDay: 15}, nil)
	pastExpiry := time.Now().UTC().Add(-2 * time.Hour).Format(time.RFC3339)
	c.CreateUser("admin", "mreset-create-u3-001", CreateUser{DisplayName: "已过期", GroupIDs: []string{"grp_hk"}, QuotaLimitBytes: "1000", QuotaResetDay: 15}, nil)
	for w.Step() {
	}
	w.Reconcile()

	usersByName := map[string]M{}
	for _, u := range (Views{c.Settings}).Users() {
		usersByName[str(u["display_name"])] = u
	}
	u1ID := str(usersByName["超额用户"]["id"])
	u2ID := str(usersByName["手动禁用"]["id"])
	u3ID := str(usersByName["已过期"]["id"])

	// Record traffic snapshot showing all three used 1500 bytes (> 1000 byte quota).
	snap := Snapshot{
		SchemaVersion: 1,
		NodeID:        "node_hk",
		LedgerID:      "ledger_mreset_1",
		Seq:           1,
		StartedAt:     now(),
		SampledAt:     nullable(now()),
		SourceEpoch:   nullable("epoch-mreset"),
		ConfigHash:    nullable(hash([]byte("cfg"))),
		ManagedUsers: []LedgerLocalUser{
			{Name: u1ID, Upload: "500", Download: "1000", StartedAt: now(), Active: true},
			{Name: u2ID, Upload: "500", Download: "1000", StartedAt: now(), Active: true},
			{Name: u3ID, Upload: "500", Download: "1000", StartedAt: now(), Active: true},
		},
		Quality: DataQuality{Integrity: "ok"},
	}
	snap.Seal()
	traffic.Ingest("node_hk", snap)

	// Manually disable u2 first, then let Reconcile auto-disable u1 & u3 due to quota.
	u2Rev := integer(usersByName["手动禁用"]["revision"])
	c.DisableUser("admin", "mreset-disable-u2-01", u2ID, DisableUser{Revision: &u2Rev, Reason: "手动暂停"})
	w.Reconcile()
	for w.Step() {
	}

	// Mark u3 as expired now (even though its latest disable audit was quota_exceeded_user).
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE user_management SET expires_at=? WHERE user_id=?", pastExpiry, u3ID)
		// Simulate previous month cycle so the next reconcile triggers a rollover.
		d.Exec("UPDATE user_management SET quota_reset_cycle='2020-01' WHERE user_id IN (?,?,?)", u1ID, u2ID, u3ID)
	})

	if str(Views{c.Settings}.User(u1ID)["status"]) != "disabled" {
		t.Fatalf("expected u1 to be auto-disabled after quota exceeded")
	}

	// Trigger monthly quota rollover via Reconcile.
	w.Reconcile()
	for w.Step() {
	}
	w.Reconcile()

	// u1: quota reset to 0 AND auto-reenabled -> active!
	u1After := Views{c.Settings}.User(u1ID)
	if str(u1After["quota_used_bytes"]) != "0" || str(u1After["status"]) != "active" {
		t.Fatalf("expected u1 quota reset and auto-reenabled, got status=%v used=%v", u1After["status"], u1After["quota_used_bytes"])
	}
	// u2: quota reset to 0, MUST stay disabled because manually disabled.
	u2After := Views{c.Settings}.User(u2ID)
	if str(u2After["quota_used_bytes"]) != "0" || str(u2After["status"]) != "disabled" {
		t.Fatalf("expected manually disabled u2 to stay disabled, got status=%v used=%v", u2After["status"], u2After["quota_used_bytes"])
	}
	// u3: quota reset to 0, MUST stay disabled because expired.
	u3After := Views{c.Settings}.User(u3ID)
	if str(u3After["quota_used_bytes"]) != "0" || str(u3After["status"]) != "disabled" {
		t.Fatalf("expected expired u3 to stay disabled, got status=%v used=%v", u3After["status"], u3After["quota_used_bytes"])
	}

	// Idempotency check: running Reconcile again in the same cycle does not create a second auto_reset_user_quota audit.
	var auditCountBefore int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		auditCountBefore = integer(d.Value("SELECT count(*) FROM audit WHERE target_id=? AND action='auto_reset_user_quota'", u1ID))
	})
	w.Reconcile()
	var auditCountAfter int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		auditCountAfter = integer(d.Value("SELECT count(*) FROM audit WHERE target_id=? AND action='auto_reset_user_quota'", u1ID))
	})
	if auditCountBefore != 1 || auditCountAfter != 1 {
		t.Fatalf("expected exactly 1 auto_reset_user_quota audit, got before=%d after=%d", auditCountBefore, auditCountAfter)
	}
}
