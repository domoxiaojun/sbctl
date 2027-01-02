package sbctl

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestOperationalQueueHealthTracksContinuousPendingWork(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	at := time.Now()
	age := func(path string, expected, oldest int64, queue *queueHealth) {
		t.Helper()
		if queue == nil || queue.Pending != expected {
			t.Fatalf("%s queue: %+v; want %d", path, queue, expected)
		}
		if oldest < 0 && queue.OldestSeconds != nil || oldest >= 0 && (queue.OldestSeconds == nil || *queue.OldestSeconds != oldest) {
			t.Errorf("%s queue: expected age %d (negative is unknown), got %+v", path, oldest, queue.OldestSeconds)
		}
	}
	empty := c.operationalHealth(at)
	age("empty publication", 0, -1, empty.Publication)
	age("empty revoke", 0, -1, empty.Revoke)
	age("empty lifecycle", 0, -1, empty.Lifecycle)

	const pending, revoke, legacy = "user_pending", "user_revoke", "user_legacy"
	stamp := func(seconds int) string {
		return at.Add(-time.Duration(seconds) * time.Second).Format(time.RFC3339Nano)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for _, uid := range []string{pending, revoke, legacy} {
			d.Exec("INSERT INTO users VALUES(?,?,?,'active',1,?)", uid, uid, "", now())
			d.Exec("INSERT INTO subscriptions VALUES(?,?,?,1,'pending',0)", uid, hash([]byte(uid)), "fixture")
		}
		d.Exec("UPDATE subscriptions SET state='revoke_pending' WHERE user_id=?", revoke)
		d.Exec("DELETE FROM subscription_pending_since WHERE user_id=?", legacy)
		d.Exec("UPDATE subscription_pending_since SET since_at=? WHERE user_id=?", stamp(90), pending)
		d.Exec("UPDATE subscription_pending_since SET since_at=? WHERE user_id=?", stamp(55), revoke)
		d.Exec("UPDATE subscriptions SET state='pending',publish_revision=1 WHERE user_id=?", pending)
		d.Exec("UPDATE subscriptions SET publish_revision=1 WHERE user_id=?", legacy)
		o := operation(d, "disable_user", revoke, "fixture", []string{"node_hk"}, 100)
		d.Exec("UPDATE operations SET created_at=? WHERE id=?", stamp(150), o)
		o = operation(d, "update_grants", pending, "fixture", []string{"node_hk"}, 10)
		d.Exec("UPDATE operations SET created_at=? WHERE id=?", stamp(65), o)
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES('job_preflight','inspect','node_hk','running','{}',?,?)", stamp(85), stamp(1))
	})
	h := c.operationalHealth(at)
	age("lifecycle", 2, 85, h.Lifecycle)
	age("revoke", 2, 150, h.Revoke)
	age("publication legacy unknown", 2, -1, h.Publication)
	// Reapplying the schema doesn't backfill unknown ages or reset any valid timestamp.
	c.Initialize()
	age("publication upgrade", 2, -1, c.operationalHealth(at).Publication)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE subscriptions SET state='published' WHERE user_id=?", legacy)
		d.Exec("UPDATE outbox SET state='done'")
	})
	h = c.operationalHealth(at)
	age("publication after completion", 1, 90, h.Publication)
	age("revoke after node receipt", 1, 55, h.Revoke)
	age("lifecycle after node receipt", 1, 85, h.Lifecycle)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM subscriptions WHERE user_id=?", pending)
		d.Exec("UPDATE subscriptions SET state='revoked' WHERE user_id=?", revoke)
		if n := integer(d.Value("SELECT count(*) FROM subscription_pending_since")); n != 0 {
			t.Fatal("completed/deleted subscriptions left pending timestamps")
		}
	})
}

func TestOperationalHealthSamplingAndUnavailableMetrics(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.BackupDir = filepath.Join(t.TempDir(), "backups")
	// Test databases and publication store exist only in disposable directories.
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	check(os.MkdirAll(c.Public.Root, 0700))
	h := c.operationalHealth(time.Now())
	if h.SubscriptionStore.State != "empty" || h.DiskAvailableBytes.Control == nil || h.DiskAvailableBytes.Traffic == nil || h.DiskAvailableBytes.Backup != nil || h.RestoreState != "unknown" {
		t.Fatalf("wrong empty-store/missing-mount semantics: %+v", h)
	}

	const publishedUser = "user_health_test"
	const content = "# fixture-only-subscription-content"
	tok := hash([]byte(publishedUser))
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO users VALUES(?,?,?,'active',1,?)", publishedUser, "fixture", "", now())
		d.Exec("INSERT INTO subscriptions VALUES(?,?,?,1,'published',2)", publishedUser, tok, "fixture")
	})
	if s := c.operationalHealth(time.Now()).SubscriptionStore; s.State != "unavailable" || s.Sampled {
		t.Error("missing publication should not look readable or empty")
	}
	c.Public.Publish(tok, 2, map[string]string{"mihomo.yaml": content, "surge.conf": "fixture-surge"})
	if s := c.operationalHealth(time.Now()).SubscriptionStore; s.State != "readable" || !s.Sampled {
		t.Fatalf("persisted local artifact was not read and verified: %+v", s)
	}
	check(os.WriteFile(filepath.Join(c.Public.Root, "data", tok, "2", "mihomo.yaml"), []byte("different fixture"), 0600))
	if s := c.operationalHealth(time.Now()).SubscriptionStore; s.State != "unavailable" || s.Sampled {
		t.Errorf("changed local artifact was described as verified: %+v", s)
	}
	index := filepath.Join(c.Public.Root, "index.json")
	before := string(read(index))
	pub := PublicAPIWithOptions(c.Public, nil)
	live := httpCall(pub, "GET", "/healthz", nil, "", "", "", "", "", nil)
	if live.Code != 200 || object(live.Body.Bytes())["status"] != "ok" || strings.Contains(live.Body.String(), "subscription_store") {
		t.Fatal("public liveness changed with data availability or exposed diagnostics")
	}
	if string(read(index)) != before || exists(c.Public.EffectiveAccessDir()) {
		t.Fatal("public liveness wrote to the index or audit path")
	}
	if metrics := renderPrometheus(c); strings.Contains(metrics, tok) || strings.Contains(metrics, content) || strings.Contains(metrics, c.Public.Root) || !strings.Contains(metrics, `sbctl_subscription_store_status{state="unavailable"} 1`) || !strings.Contains(metrics, `sbctl_queue_pending{queue="publication"} 0`) {
		t.Fatal("operational metrics leaked details or reported the wrong state")
	}

	c.Settings.ControlDB = filepath.Join(t.TempDir(), "absent", "control.db")
	h = c.operationalHealth(time.Now())
	if h.Publication != nil || h.Lifecycle != nil || h.Revoke != nil || h.SubscriptionStore.State != "unknown" || h.DiskAvailableBytes.Control != nil {
		t.Fatalf("failed database read synthesized a healthy result: %+v", h)
	}
	metrics := renderPrometheus(c)
	for _, want := range []string{`sbctl_control_db_metrics_up 0`, `sbctl_queue_metrics_up{queue="lifecycle"} 0`, `sbctl_subscription_store_status{state="unknown"} 1`} {
		if !strings.Contains(metrics, want) {
			t.Errorf("missing unknown signal %q", want)
		}
	}
	for _, unexpected := range []string{"\nsbctl_open_alerts ", "\nsbctl_outbox_pending ", "\nsbctl_agents_total{", "\nsbctl_queue_pending{", `sbctl_disk_available_bytes{scope="control"}`} {
		if strings.Contains(metrics, unexpected) {
			t.Errorf("unknown metric returned a sample: %q", unexpected)
		}
	}
}

func TestOperationalAlertCategoriesAndMetricRoutes(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		for _, key := range []string{"config-sync:reference", "tls-expiry:reference", "subscription:reference", "other:reference"} {
			alert(d, key, key[:strings.IndexByte(key, ':')], "test", "high", nil)
		}
	})
	v := Views{c.Settings}
	for _, alerts := range [][]M{v.Alerts(), v.Overview()["alerts"].([]M)} {
		if len(alerts) != 4 {
			t.Fatalf("missing alerts: %d", len(alerts))
		}
		want := map[string]string{"config-sync": "config_sync", "tls-expiry": "certificate", "subscription": "subscription"}
		for _, a := range alerts {
			expected := want[str(a["title"])]
			if got, ok := a["category"]; expected == "" && ok || expected != "" && got != expected {
				t.Errorf("incorrect alert category: %+v", a)
			}
			if _, exists := a["dedupe_key"]; exists {
				t.Fatal("exposed internal alert key")
			}
		}
	}
	admin, public := AdminOnlyAPI(c), PublicAPIWithOptions(c.Public, nil)
	if r := httpCall(admin, "GET", "/metrics", nil, "192.0.2.9:8000", "", "", "", "", nil); r.Code != http.StatusForbidden {
		t.Fatal("untrusted peer unexpectedly received metrics")
	}
	if r := httpCall(public, "GET", "/metrics", nil, "", "", "", "", "", nil); r.Code != http.StatusNotFound {
		t.Fatal("public listener unexpectedly exposed metrics")
	}
	_ = httpCall(admin, "GET", "/api/v1/users/private-metric-fixture", nil, "", "", "", "", "", nil)
	_ = httpCall(admin, "LOCALFIXTURE", "/api/v1/unmatched-private-fixture", nil, "", "", "", "", "", nil)
	metrics := httpCall(admin, "GET", "/metrics", nil, "", "", "", "", "", nil)
	if metrics.Code != 200 || !strings.Contains(metrics.Body.String(), `route="/api/v1/users/:id"`) {
		t.Fatal("template-based labels absent on authorized metrics")
	}
	for _, private := range []string{"private-metric-fixture", "unmatched-private-fixture", "LOCALFIXTURE"} {
		if strings.Contains(metrics.Body.String(), private) {
			t.Errorf("labels included a non-template value: %q", private)
		}
	}
}

func TestOperationalHealthReportsOnlyAvailableRestoreReceipt(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	parent := filepath.Join(t.TempDir(), "backups")
	c.Settings.BackupDir = parent
	src := controllerBackup(c.Settings, parent, 2)
	h := c.operationalHealth(time.Now())
	if h.RestoreState != "unverified" || h.LastRestoreVerifiedAt != nil || h.LastRestoreBackupAt != nil || h.DiskAvailableBytes.Backup == nil {
		t.Fatal("backup presence was confused with successful restore verification")
	}
	sealed := verifyControllerBackup(src, filepath.Join(t.TempDir(), "restore"), c.Settings.KeyFile)
	if !recordBackupVerification(parent, filepath.Base(src), sealed, 0, c.Vault) {
		t.Fatal("could not record verified test restore receipt")
	}
	h = c.operationalHealth(time.Now())
	if h.RestoreState != "verified" || h.LastRestoreVerifiedAt == nil || h.LastRestoreBackupAt == nil {
		t.Fatal("existing verified receipt not reported")
	}
	metrics := renderPrometheus(c)
	for _, want := range []string{"\nsbctl_restore_verified_timestamp_seconds ", "\nsbctl_restore_verified_backup_timestamp_seconds ", `sbctl_restore_verification_status{state="verified"} 1`} {
		if !strings.Contains(metrics, want) {
			t.Errorf("missing restore metric %q", want)
		}
	}
	check(os.WriteFile(filepath.Join(parent, backupVerificationFile), []byte("not a verified receipt"), 0600))
	h = c.operationalHealth(time.Now())
	if h.RestoreState != "unknown" || h.LastRestoreVerifiedAt != nil || h.LastRestoreBackupAt != nil {
		t.Fatal("damaged receipt was represented as verified or definitely missing")
	}
}
