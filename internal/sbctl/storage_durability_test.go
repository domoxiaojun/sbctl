package sbctl

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestPasswordFileFailureLeavesAdministratorUnchanged(t *testing.T) {
	c := testControl(t)
	s := c.Settings
	Traffic{s.TrafficDB, s.TrafficSnapshot}.Initialize()
	useStorageConfig(t, s)
	dir := t.TempDir()
	occupied := filepath.Join(dir, "occupied")
	check(os.Symlink("missing", occupied))
	// A dangling symlink must count as occupied even though Stat returns ENOENT.
	if ControllerMain([]string{"initialize", "--password-file", occupied}) == 0 {
		t.Fatal("initialize replaced an existing symlink")
	}
	transaction(s.ControlDB, false, func(d *DB) {
		if d.Value("SELECT 1 FROM admins LIMIT 1") != nil {
			t.Fatal("failed password output still created the administrator")
		}
	})
	old := "original-test-password"
	CreateAdmin(s, "admin", "管理员", old)
	session, _ := Login(s, "admin", old, "test")
	if ControllerMain([]string{"reset-password", "--password-file", occupied}) == 0 {
		t.Fatal("reset-password replaced an existing symlink")
	}
	if target, err := os.Readlink(occupied); err != nil || target != "missing" {
		t.Fatal("existing output changed")
	}
	Authenticate(s, session)
	Login(s, "admin", old, "test")
	out := filepath.Join(dir, "private", "new")
	if ControllerMain([]string{"reset-password", "--login-name", "missing", "--password-file", out}) == 0 || exists(out) {
		t.Fatal("failed admin update left a misleading password file")
	}
	if ControllerMain([]string{"reset-password", "--password-file", out}) != 0 {
		t.Fatal("could not retry with a new file")
	}
	if st, err := os.Stat(out); err != nil || (runtime.GOOS != "windows" && st.Mode().Perm() != 0600) {
		t.Fatal("generated password must be private")
	}
	expectFault(t, "UNAUTHENTICATED", func() { Authenticate(s, session) })
	Login(s, "admin", strings.TrimSpace(string(read(out))), "test")
}

func TestPasswordOutputPrecedesCommitAndCleansOnlyOwnedFile(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	out := filepath.Join(dir, "password")
	replacement := filepath.Join(dir, "replacement")
	check(os.WriteFile(replacement, []byte("unrelated"), 0600))
	expectFault(t, "ADMIN_EXISTS", func() {
		applyAdminPassword(out, func(password string) {
			if string(read(out)) != password+"\n" {
				t.Fatal("password was not saved before account update")
			}
			check(os.Rename(replacement, out))
			fail("ADMIN_EXISTS", "simulated admin update failure")
		})
	})
	if string(read(out)) != "unrelated" {
		t.Fatal("failure cleanup removed a replacement file")
	}
}

func TestControllerWritersSyncBeforeAcknowledgement(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"control", "traffic"} {
		t.Run(kind, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), kind+".db")
			initialize(path, kind)
			defer invalidatePooledDB(path)
			checkWriter := func(d *DB) {
				if d.Value("PRAGMA journal_mode") != "wal" || integer(d.Value("PRAGMA synchronous")) != 2 {
					t.Error("controller receipts require WAL with synchronous=FULL")
				}
			}
			db, conn := connectMode(path, "rw")
			checkWriter(newConnDB(conn))
			check(conn.Close())
			check(db.Close())
			for range 2 {
				invalidatePooledDB(path)
				transaction(path, true, checkWriter)
			}
		})
	}
}

func TestLegacySubscriptionRouteMigration(t *testing.T) {
	t.Parallel()
	for _, marker := range []string{"migration:phase3-phase4-schema", "migration:phase3-phase4-routes-v2"} {
		t.Run(marker, func(t *testing.T) {
			c := testControl(t)
			transaction(c.Settings.ControlDB, true, func(d *DB) {
				d.Exec("ALTER TABLE node_subscription_routes DROP COLUMN route_label")
				d.Exec("INSERT INTO node_subscription_routes VALUES ('node_hk','*','hk.example.test',5443,'2026-01-01')")
				d.Exec("DELETE FROM meta WHERE key=?", marker)
			})
			c.initialize(false)
			c.initialize(false)
			routes := c.NodeRoutes("node_hk")["routes"].([]M)
			if len(routes) != 1 || routes[0]["route_label"] != "" || routes[0]["server_override"] != "hk.example.test" || integer(routes[0]["port_override"]) != 5443 {
				t.Fatalf("lost route on upgrade: %v", routes)
			}
		})
	}
}

func TestUnknownPopulatedRouteLayoutRollsBackMigration(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	const marker = "migration:phase3-phase4-routes-v2"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DROP TABLE node_subscription_routes")
		d.Exec("CREATE TABLE node_subscription_routes (node_id TEXT, endpoint TEXT)")
		d.Exec("INSERT INTO node_subscription_routes VALUES ('node_hk','old.example.test:5443')")
		d.Exec("DELETE FROM meta WHERE key=?", marker)
	})
	expectFault(t, "SCHEMA_MISMATCH", func() { c.initialize(false) })
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.Value("SELECT endpoint FROM node_subscription_routes") != "old.example.test:5443" ||
			d.Value("SELECT value FROM meta WHERE key=?", marker) != nil {
			t.Fatal("failed migration changed original routes or migration marker")
		}
	})
}

func TestBackupKeepsLastRecoveryPointWhenAccessDataIsUnreadable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, damage string
	}{
		{"credential", "UPDATE credentials SET secret_ciphertext='broken' WHERE rowid=(SELECT max(rowid) FROM credentials WHERE revoked=0 AND verified_revision IS NOT NULL)"},
		{"token", "UPDATE subscriptions SET token_ciphertext='broken' WHERE rowid=(SELECT max(rowid) FROM subscriptions)"},
		{"wrong-token", "UPDATE subscriptions SET token_ciphertext=(SELECT token_ciphertext FROM subscriptions ORDER BY rowid LIMIT 1) WHERE rowid=(SELECT max(rowid) FROM subscriptions)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := testControl(t)
			s := c.Settings
			Traffic{s.TrafficDB, s.TrafficSnapshot}.Initialize()
			w := NewWorker(c, &fakeTransport{})
			for _, name := range []string{"first", "second"} {
				c.CreateUser("admin", "backup-test-access-"+name, CreateUser{DisplayName: name, GroupIDs: []string{"grp_hk"}}, nil)
				if !w.Step() {
					t.Fatal("test subscription did not publish")
				}
			}
			parent := t.TempDir()
			good := controllerBackup(s, parent, 1)
			transaction(s.ControlDB, true, func(d *DB) {
				if d.Exec(tc.damage) != 1 {
					t.Fatal("fixture did not modify one encrypted field")
				}
			})
			if Attempt(func() { controllerBackup(s, parent, 1) }) == nil || !exists(good) {
				t.Fatalf("invalid access data was accepted; previous backup retained: %t", exists(good))
			}
			if list := listControllerBackups(parent, c.Vault); len(list) != 1 || list[0]["path"] != good {
				t.Fatal("inconsistent backup was published")
			}
			restored := restoreController(good, filepath.Join(t.TempDir(), "restored"), s.KeyFile)
			if len(restored.publicStore().Current()) != 2 {
				t.Fatal("did not restore both subscriptions")
			}
		})
	}
}
