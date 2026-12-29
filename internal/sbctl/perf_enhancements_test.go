package sbctl

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPublicSubscriptionETagNotModified(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	t.Cleanup(publicAccessWriter.flushOnce)
	w := NewWorker(c, &fakeTransport{})
	res := c.CreateUser("admin", "etag-sub-test-0001", CreateUser{DisplayName: "ETag User", GroupIDs: []string{"grp_hk"}}, nil)
	if !w.Step() {
		t.Fatal("expected worker step to publish user")
	}
	uid := str(res["user_id"])
	if uid == "" {
		uid = str(res["target_id"])
	}
	if uid == "" {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			uid = str(d.Value("SELECT id FROM users ORDER BY created_at DESC LIMIT 1"))
		})
	}
	link := c.SubscriptionLink("admin", "etag-sub-link-0001", uid)
	mihomoURL := str(link["mihomo_url"])
	if mihomoURL == "" {
		mihomoURL = str(link["url"])
	}
	idx := strings.Index(mihomoURL, "/s/")
	if idx < 0 {
		t.Fatalf("unexpected mihomo url: %s", mihomoURL)
	}
	path := mihomoURL[idx:]
	handler := PublicAPIWithOptions(c.Public, nil)

	req1 := httptest.NewRequest(http.MethodGet, path, nil)
	rec1 := httptest.NewRecorder()
	handler.ServeHTTP(rec1, req1)
	if rec1.Code != http.StatusOK {
		t.Fatalf("first fetch status = %d, want 200", rec1.Code)
	}
	if !strings.Contains(rec1.Header().Get("Cache-Control"), "no-store") {
		t.Fatal("subscription responses must not be stored")
	}
	etag := rec1.Header().Get("ETag")
	if etag == "" {
		t.Fatal("expected ETag header on subscription response")
	}

	req2 := httptest.NewRequest(http.MethodGet, path, nil)
	req2.Header.Set("If-None-Match", etag)
	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusNotModified {
		t.Fatalf("conditional fetch status = %d, want 304", rec2.Code)
	}
	if rec2.Body.Len() != 0 {
		t.Fatalf("expected empty body on 304, got %d bytes", rec2.Body.Len())
	}
	if rec2.Header().Get("ETag") != etag {
		t.Fatalf("expected ETag %s preserved on 304, got %s", etag, rec2.Header().Get("ETag"))
	}
}

func TestAdminSessionCacheInvalidatesOnLogoutAndPasswordReset(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	CreateAdmin(c.Settings, "cache_admin", "缓存管理员", "strong-password-1234")
	tok, _ := Login(c.Settings, "cache_admin", "strong-password-1234", "127.0.0.1")

	// Warm cache and verify repeated lookup succeeds.
	a1 := Authenticate(c.Settings, tok)
	a2 := Authenticate(c.Settings, tok)
	if str(a1["admin_id"]) == "" || a1["admin_id"] != a2["admin_id"] {
		t.Fatalf("unexpected cached auth result: %v vs %v", a1, a2)
	}

	// Logout must immediately evict cached token.
	Logout(c.Settings, tok)
	expectFault(t, "UNAUTHENTICATED", func() { Authenticate(c.Settings, tok) })

	// Password reset must also immediately evict cached token.
	tok2, _ := Login(c.Settings, "cache_admin", "strong-password-1234", "127.0.0.1")
	_ = Authenticate(c.Settings, tok2)
	ResetAdminPassword(c.Settings, "cache_admin", "newer-strong-password-5678")
	expectFault(t, "UNAUTHENTICATED", func() { Authenticate(c.Settings, tok2) })
}

func TestDropPrefixRedundantConnectionIndexesMigration(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	transaction(c.Settings.TrafficDB, false, func(d *DB) {
		for _, redundant := range []string{"traffic_connections_started", "traffic_connections_node_started"} {
			if d.Value("SELECT 1 FROM sqlite_master WHERE type='index' AND name=?", redundant) != nil {
				t.Fatalf("expected prefix-redundant index %s to be absent", redundant)
			}
		}
		for _, kept := range []string{"traffic_connections_started_order", "traffic_connections_node_started_order"} {
			if d.Value("SELECT 1 FROM sqlite_master WHERE type='index' AND name=?", kept) == nil {
				t.Fatalf("expected composite sort index %s to remain", kept)
			}
		}
	})
}

func TestRefreshSubscriptionsBatchPublishesMultipleUsers(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	t.Cleanup(publicAccessWriter.flushOnce)
	w := NewWorker(c, &fakeTransport{})
	var uids []string
	for i := range 3 {
		c.CreateUser("admin", fmt.Sprintf("batch-sub-refresh-%04d", i), CreateUser{
			DisplayName: fmt.Sprintf("Batch User %d", i),
			GroupIDs:    []string{"grp_hk"},
		}, nil)
	}
	for w.Step() {
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, r := range d.Rows("SELECT id FROM users ORDER BY id") {
			uids = append(uids, str(r["id"]))
		}
	})
	if len(uids) != 3 {
		t.Fatalf("expected 3 users, got %d", len(uids))
	}
	c.RefreshSubscriptionsBatch(uids)
	if got := len(c.Public.Current()); got != 3 {
		t.Fatalf("expected 3 published entries in public index, got %d", got)
	}
}

func TestHistoryDirCacheReflectsNewFiles(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	p1 := filepath.Join(dir, "2026-12-01.json")
	check(os.WriteFile(p1, []byte("{}"), 0644))
	m1 := readHistoryDirCached(dir)
	if !m1["2026-12-01.json"] || len(m1) != 1 {
		t.Fatalf("unexpected initial dir cache: %v", m1)
	}
	// Ensure directory mtime advances across filesystems with coarse granularity.
	p2 := filepath.Join(dir, "2026-12-02.json")
	check(os.WriteFile(p2, []byte("{}"), 0644))
	nextTime := time.Now().Add(2 * time.Second)
	check(os.Chtimes(dir, nextTime, nextTime))
	m2 := readHistoryDirCached(dir)
	if !m2["2026-12-02.json"] || len(m2) != 2 {
		t.Fatalf("expected dir cache to refresh on mtime change, got %v", m2)
	}
}

func BenchmarkOverview20Nodes(b *testing.B) {
	dir := b.TempDir()
	s := DefaultSettings()
	s.ControlDB = filepath.Join(dir, "control.db")
	s.KeyFile = filepath.Join(dir, "key")
	s.InventoryFile = filepath.Join(dir, "inventory.json")
	s.TrafficSnapshot = filepath.Join(dir, "telemetry.json")
	CreateKey(s.KeyFile)
	c := NewControl(s)
	c.Initialize()
	defer invalidatePooledDB(s.ControlDB)
	for n := range 20 {
		id := fmt.Sprintf("node_%02d", n)
		c.Register(M{"id": id, "name": id, "region": "hk", "location": "中国香港", "connection": M{"address": fmt.Sprintf("100.70.0.%d", n+1)}, "endpoints": []Endpoint{}, "template_hash": strings.Repeat("a", 64), "image_digest": "sha256:" + strings.Repeat("b", 64), "group_id": "grp_test", "group_name": "test"})
		c.hub().updateLive(id, M{"sampled_at": time.Now().UTC(), "upload_bps": 1024, "download_bps": 4096, "active_connections": 12}, 0, "", false)
	}
	v := Views{s}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		ov := v.Overview()
		if integer(ov["node_count"]) != 20 {
			b.Fatalf("unexpected node_count: %v", ov["node_count"])
		}
	}
}
