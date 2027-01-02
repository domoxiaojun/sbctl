package sbctl

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestIndexFailureKeepsPublicationAndRevocationRetryable(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX read-only directory mode test")
	}
	t.Parallel()
	c := testControl(t)
	w := NewWorker(c, &fakeTransport{})
	create := c.CreateUser("admin", "review-create-001", CreateUser{DisplayName: "sample", GroupIDs: []string{"grp_hk"}}, nil)
	check(os.MkdirAll(filepath.Join(c.Public.Root, "data"), 0755))
	defer os.Chmod(c.Public.Root, 0755)
	assertState := func(op M, want string, completed bool, history int64) {
		t.Helper()
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			state := d.Value("SELECT state FROM subscriptions LIMIT 1")
			done := d.Value("SELECT state FROM operations WHERE id=?", op["operation_id"]) == "completed"
			revisions := integer(d.Value("SELECT count(*) FROM subscription_publications"))
			if state != want || done != completed || revisions != history {
				t.Fatalf("state=%v completed=%v history=%d", state, done, revisions)
			}
		})
	}
	check(os.Chmod(c.Public.Root, 0555))
	w.Step()
	assertState(create, "pending", false, 0)
	check(os.Chmod(c.Public.Root, 0755))
	w.Reconcile()
	assertState(create, "published", true, 1)
	user := (Views{c.Settings}).Users()[0]
	uid, rev := str(user["id"]), integer(user["revision"])
	link := c.SubscriptionLink("admin", "review-link-00001", uid)
	tok := strings.Split(str(link["url"]), "/")[4]
	check(os.Chmod(c.Public.Root, 0555))
	disable := c.DisableUser("admin", "review-disable-0001", uid, DisableUser{&rev, "review"})
	w.Step()
	assertState(disable, "revoke_pending", false, 1)
	c.Public.Read(tok, "mihomo.yaml")
	check(os.Chmod(c.Public.Root, 0755))
	NewWorker(NewControl(c.Settings), &fakeTransport{}).Reconcile()
	assertState(disable, "revoked", true, 2)
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok, "mihomo.yaml") })
	// Simulate a stale index from the old write order, with no pending work.
	c.Public.Publish(hash([]byte(tok)), 1, map[string]string{"surge.conf": "old", "mihomo.yaml": "old"})
	w.Reconcile()
	expectFault(t, "NOT_FOUND", func() { c.Public.Read(tok, "mihomo.yaml") })
	assertState(disable, "revoked", true, 2)
}

func TestPublicIndexAtMaxUsers(t *testing.T) {
	t.Parallel()
	p := PublicStore{Root: t.TempDir()}
	batch := p.NewIndexBatch()
	files := map[string]string{}
	for _, name := range subscriptionFiles {
		files[name] = "test"
	}
	for i := 0; i < 5000; i++ {
		batch.StageSet(hash([]byte(fmt.Sprint(i))), 1, files, "upload=0; download=0; total=1024; expire=1893456000")
	}
	batch.Commit()
	if len(p.Current()) != 5000 || len(p.CachedCurrent()) != 5000 {
		t.Fatal("incomplete index")
	}
	expectFault(t, "INPUT_TOO_LARGE", func() { read(filepath.Join(p.Root, "index.json")) })
}

func TestSubscriptionMetricsFromSharedVolume(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	public := &metricsRegistry{subReqs: map[string]uint64{}}
	public.observeSub("mihomo.yaml", "delivered")
	public.accessDrops.Add(3)
	public.writeSubscriptionMetrics(c.Public)
	body := renderPrometheus(c)
	for _, want := range []string{"sbctl_subscription_metrics_up 1", "sbctl_subscription_access_dropped_total 3", `sbctl_subscription_requests_total{format="mihomo.yaml",status="delivered"} 1`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s", want)
		}
	}
	stale := subscriptionMetrics{At: 1, Requests: map[string]uint64{}, Dropped: 3}
	atomicWrite(filepath.Join(c.Public.EffectiveAccessDir(), ".metrics.json"), canonical(stale), 0644)
	body = renderPrometheus(c)
	if !strings.Contains(body, "sbctl_subscription_metrics_up 0") || strings.Contains(body, "sbctl_subscription_access_dropped_total") {
		t.Fatal("stale public counters reported as live")
	}
}

func TestAuditQueueDropCounters(t *testing.T) {
	w := newStoppedAccessWriter()
	store := PublicStore{Root: t.TempDir()}
	before := globalMetrics.accessDrops.Load()
	for i := 0; i < 51; i++ {
		w.Enqueue(store, "user", "", "delivered", "record")
	}
	for i := 0; i < 463; i++ {
		w.Enqueue(store, fmt.Sprint(i), "", "delivered", "record")
	}
	if w.TotalPending() != 512 || globalMetrics.accessDrops.Load()-before != 2 {
		t.Fatal("per-token and global queue drops must both be counted")
	}
}
