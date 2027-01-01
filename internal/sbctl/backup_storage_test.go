package sbctl

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/pelletier/go-toml/v2"
)

func useStorageConfig(t *testing.T, s Settings) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "server.toml")
	data, err := toml.Marshal(s)
	check(err)
	atomicWrite(path, data, 0600)
	t.Setenv("SBCTL_CONFIG", path)
}

func TestMissingTrafficDBStopsReceiptsAndBackup(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.BackupDir = t.TempDir()
	s := c.Settings
	tr := Traffic{s.TrafficDB, s.TrafficSnapshot}
	tr.Initialize()
	tr.Ingest("node_hk", historySnapshot(1, "2026-01-01T00:00:00Z", "100", "100"))
	tok := registerFleetAgent(c, "node_hk", "100.70.0.10", "storage-enroll-agent-01")
	invalidatePooledDB(s.TrafficDB)
	check(os.Rename(s.TrafficDB, s.TrafficDB+".saved"))
	if got := httpCall(API(c), "GET", "/readyz", nil, "", "", "", "", "", nil); got.Code != 503 {
		t.Errorf("missing ledger reported ready: %d", got.Code)
	}
	if Attempt(func() { c.TriggerBackup("admin", "missing-traffic-backup-01") }) == nil || exists(s.TrafficDB) {
		t.Fatal("backup created an empty ledger instead of refusing to run")
	}
	snap := historySnapshot(2, "2026-01-01T00:01:00Z", "120", "200")
	if Attempt(func() { c.AgentTelemetry(tok, M{"snapshot": snap}) }) == nil || exists(s.TrafficDB) {
		t.Fatal("telemetry acknowledged against a replacement ledger")
	}
	check(os.Rename(s.TrafficDB+".saved", s.TrafficDB))
	if ok, _ := c.Readiness(); !ok || c.AgentTelemetry(tok, M{"snapshot": snap})["accepted"] != true {
		t.Fatal("receipt retry failed after the original ledger returned")
	}
}

func TestMaintenanceRefusesMissingOrSwappedDatabases(t *testing.T) {
	c := testControl(t)
	s := c.Settings
	useStorageConfig(t, s)
	if ControllerMain([]string{"doctor"}) != 0 {
		t.Fatal("offline control-only doctor requires no traffic mount")
	}
	if ControllerMain([]string{"ledger-history", "node_hk"}) == 0 || exists(s.TrafficDB) {
		t.Error("ledger-history created a replacement database")
	}
	s.TrafficDB = s.ControlDB
	useStorageConfig(t, s)
	if ControllerMain([]string{"ledger-history", "node_hk"}) == 0 {
		t.Error("ledger-history accepted a control database")
	}
	transaction(s.ControlDB, false, func(d *DB) {
		if d.Value("SELECT 1 FROM sqlite_master WHERE name='snapshots'") != nil {
			t.Error("traffic migration modified the control database")
		}
	})
	s.ControlDB = filepath.Join(t.TempDir(), "missing.db")
	useStorageConfig(t, s)
	if ControllerMain([]string{"doctor"}) == 0 || exists(s.ControlDB) {
		t.Error("doctor silently created an empty control database")
	}
}

func TestFreshControllerBindsKeyAndRejectsPartialReinitialization(t *testing.T) {
	dir := t.TempDir()
	s := DefaultSettings()
	s.ControlDB, s.TrafficDB = filepath.Join(dir, "control.db"), filepath.Join(dir, "traffic.db")
	s.KeyFile = filepath.Join(dir, "master.key")
	t.Cleanup(func() {
		invalidatePooledDB(s.ControlDB)
		invalidatePooledDB(s.TrafficDB)
	})
	s.PublicBaseURL, s.AllowedOrigins = "https://sub.test", []string{"https://admin.test"}
	useStorageConfig(t, s)
	if ControllerMain([]string{"initialize", "--password-file", filepath.Join(dir, "initial")}) != 0 {
		t.Fatal("fresh setup failed")
	}
	if ok, _ := NewControl(s).Readiness(); !ok {
		t.Fatal("fresh controller not ready")
	}
	check(os.Rename(s.KeyFile, s.KeyFile+".saved"))
	initAgain := []string{"initialize", "--password-file", filepath.Join(dir, "second")}
	if ControllerMain(initAgain) == 0 || exists(s.KeyFile) {
		t.Fatal("initialize regenerated a lost master key for an existing deployment")
	}
	CreateKey(s.KeyFile)
	if ControllerMain([]string{"doctor"}) == 0 {
		t.Error("unrelated valid key accepted before first key rotation")
	}
	expectFault(t, "KEY_MISMATCH", func() { controllerBackup(s, t.TempDir(), 1) })
	check(os.Rename(s.KeyFile+".saved", s.KeyFile))
	if ControllerMain([]string{"doctor"}) != 0 {
		t.Fatal("original key rejected")
	}
	invalidatePooledDB(s.TrafficDB)
	check(os.Rename(s.TrafficDB, s.TrafficDB+".saved"))
	if ControllerMain(initAgain) == 0 || exists(s.TrafficDB) {
		t.Fatal("initialize synthesized a missing half of a database pair")
	}
}

func TestStartupChecksBothMountsBeforeMigration(t *testing.T) {
	c := testControl(t)
	s := c.Settings
	useStorageConfig(t, s)
	const marker = "migration:admin-totp"
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM meta WHERE key IN (?,?)", marker, masterKeyFingerprint)
	})
	check(os.WriteFile(s.TrafficDB, nil, 0600))
	for _, cmd := range []string{"serve", "worker", "sync"} {
		// Invalid parallelism guarantees this regression test cannot bind or
		// start a worker even if the startup storage guard is removed.
		if ControllerMain([]string{cmd, "--parallel", "0"}) == 0 {
			t.Fatalf("%s accepted an empty traffic mount", cmd)
		}
		transaction(s.ControlDB, false, func(d *DB) {
			if d.Value("SELECT value FROM meta WHERE key=?", marker) != nil {
				t.Fatalf("%s migrated the control database despite a missing ledger", cmd)
			}
		})
	}
	if len(read(s.TrafficDB)) != 0 {
		t.Fatal("startup modified an empty mount")
	}
	Traffic{s.TrafficDB, s.TrafficSnapshot}.Initialize()
	if ControllerMain([]string{"doctor"}) != 0 {
		t.Fatal("existing control database failed to migrate")
	}
	transaction(s.ControlDB, false, func(d *DB) {
		if d.Value("SELECT value FROM meta WHERE key=?", marker) != "1" {
			t.Fatal("migration did not resume on a valid database")
		}
		if d.Value("SELECT value FROM meta WHERE key=?", masterKeyFingerprint) != nil {
			t.Fatal("legacy database was rebound to an unverified key")
		}
	})
}
