package sbctl

import (
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBackupRestoresSubscriptionsRevocationsAndTrafficInIsolation(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.AlertWebhookURL = "https://example.invalid/notify"
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	tr.Ingest("node_hk", historySnapshot(1, "2026-01-01T00:00:00Z", "100", "100"))
	tr.Ingest("node_hk", historySnapshot(2, "2026-01-01T02:00:00Z", "1000", "2000"))
	tr.Ingest("node_hk", historySnapshot(3, "2026-01-01T02:00:15Z", "1050", "2100"))
	w := NewWorker(c, &fakeTransport{})
	tokens := map[string]string{}
	disabled := ""
	for _, name := range []string{"keep", "stop"} {
		result := c.CreateUser("admin", "backup-create-user-"+name, CreateUser{DisplayName: name, GroupIDs: []string{"grp_hk"}}, nil)
		var uid string
		transaction(c.Settings.ControlDB, false, func(d *DB) { uid = str(d.Value("SELECT user_id FROM operations WHERE id=?", result["operation_id"])) })
		if !w.Step() {
			t.Fatal("user was not provisioned")
		}
		link := c.SubscriptionLink("admin", "backup-user-link-"+name, uid)
		tokens[name] = strings.Split(str(link["url"]), "/")[4]
		if name == "stop" {
			disabled = uid
		}
	}
	rev := int64(1)
	c.DisableUser("admin", "backup-disable-user-stop", disabled, DisableUser{&rev, "exercise"})
	q := url.Values{"from": {"2026-01-01"}, "to": {"2026-01-01"}}
	before := Views{c.Settings}.TrafficReport(q)
	beforeNode := mapping(array(before["nodes"])[0])
	// Both monotonic deltas are confined to one day, including the two-hour reporting gap.
	if beforeNode["inbound_upload_bytes"] != "950" || beforeNode["inbound_download_bytes"] != "2000" || mapping(array(before["periods"])[0])["status"] != "partial" {
		t.Fatal("source history must retain the measured bytes and partial day coverage")
	}
	parent := t.TempDir()
	old := controllerBackup(c.Settings, parent, 0)
	keepOther := filepath.Join(parent, "unrelated")
	check(os.Mkdir(keepOther, 0700))
	dir := controllerBackup(c.Settings, parent, 1)
	if exists(old) || !exists(keepOther) {
		t.Fatal("retention did not preserve the requested backup set")
	}
	dest := filepath.Join(t.TempDir(), "isolated")
	restored := restoreController(dir, dest, c.Settings.KeyFile)
	t.Cleanup(func() {
		invalidatePooledDB(restored.ControlDB)
		invalidatePooledDB(restored.TrafficDB)
	})
	if restored.AlertWebhookURL != "" || integer(object(read(filepath.Join(dest, "recovery.json")))["audit_sequence"]) < 1 {
		t.Fatal("recovery point or webhook isolation failed")
	}
	public := PublicStore{Root: restored.PublicDir}
	if string(public.Read(tokens["keep"], "mihomo.yaml")) != string(c.Public.Read(tokens["keep"], "mihomo.yaml")) {
		t.Fatal("verified subscription changed")
	}
	expectFault(t, "NOT_FOUND", func() { public.Read(tokens["stop"], "mihomo.yaml") })
	transaction(restored.ControlDB, false, func(d *DB) {
		if integer(d.Value("SELECT COUNT(*) FROM revocations")) == 0 || integer(d.Value("SELECT COUNT(*) FROM outbox WHERE state<>'done'")) == 0 {
			t.Fatal("lost pending revocation")
		}
	})
	report := Views{restored}.TrafficReport(q)
	afterNode := mapping(array(report["nodes"])[0])
	if digest(report["periods"]) != digest(before["periods"]) || afterNode["inbound_upload_bytes"] != beforeNode["inbound_upload_bytes"] || afterNode["inbound_download_bytes"] != beforeNode["inbound_download_bytes"] {
		t.Fatal("restored incomplete history lost its known totals or coverage")
	}
	if Attempt(func() { restoreController(dir, dest, c.Settings.KeyFile) }) == nil {
		t.Fatal("restored over existing directory")
	}
	wrong := filepath.Join(t.TempDir(), "wrong")
	CreateKey(wrong)
	expectFault(t, "KEY_MISMATCH", func() { restoreController(dir, filepath.Join(t.TempDir(), "destination"), wrong) })
	f, err := os.OpenFile(filepath.Join(dir, "traffic.db"), os.O_APPEND|os.O_WRONLY, 0)
	check(err)
	_, err = f.WriteString("corrupt")
	check(err)
	check(f.Close())
	bad := filepath.Join(t.TempDir(), "incomplete")
	expectFault(t, "BACKUP_INVALID", func() { restoreController(dir, bad, c.Settings.KeyFile) })
	if exists(bad) {
		t.Fatal("partial restoration remained visible")
	}
}

func TestBackupListingAndRetentionRejectIncompleteSnapshots(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	parent := t.TempDir()
	good := controllerBackup(c.Settings, parent, 0)
	bad := controllerBackup(c.Settings, parent, 0)
	assertListing := func(incomplete bool) {
		t.Helper()
		list := listControllerBackups(parent, c.Vault)
		if len(list) != 2 || list[0]["path"] != bad || list[0]["incomplete"] != incomplete || list[1]["incomplete"] != false {
			t.Fatalf("unexpected backup listing: %v", list)
		}
	}
	assertListing(false)
	path := filepath.Join(bad, "traffic.db")
	data := read(path)
	// Losing a whole page must not pass a simple file alignment check.
	check(os.Truncate(path, int64(len(data)-4096)))
	assertListing(true)
	expectFault(t, "BACKUP_INVALID", func() { restoreController(bad, filepath.Join(parent, "restore"), c.Settings.KeyFile) })
	controllerBackup(c.Settings, parent, 2)
	if !exists(filepath.Join(good, "control.db")) {
		t.Fatal("truncated backup displaced the last good recovery point")
	}
	check(os.Remove(path))
	list := listControllerBackups(parent, c.Vault)
	if len(list) != 3 || list[1]["path"] != bad || list[1]["incomplete"] != true {
		t.Fatalf("missing traffic.db not marked incomplete: %v", list)
	}
	// A same-size change is deliberately checked during restore, not during polling.
	data[len(data)-1] ^= 1
	check(os.WriteFile(path, data, 0600))
	expectFault(t, "BACKUP_INVALID", func() { restoreController(bad, filepath.Join(parent, "restore"), c.Settings.KeyFile) })
}

func TestRetentionCountsOnlyMatchingBackupDigests(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	parent := t.TempDir()
	good := controllerBackup(c.Settings, parent, 0)
	bad := controllerBackup(c.Settings, parent, 0)
	path := filepath.Join(bad, "traffic.db")
	data := read(path)
	data[len(data)-1] ^= 1 // same header and size, different content
	check(os.WriteFile(path, data, 0600))
	next := controllerBackup(c.Settings, parent, 2)
	if !exists(good) || !exists(bad) {
		t.Fatal("same-size corruption displaced a recovery point or was silently removed")
	}
	restoreController(good, filepath.Join(parent, "restore"), c.Settings.KeyFile)
	controllerBackup(c.Settings, parent, 2)
	if exists(good) || !exists(next) || !exists(bad) {
		t.Fatal("retention must resume once two intact backups exist")
	}
}

func TestUnrestorableSourceCannotReplaceLastBackup(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	parent := t.TempDir()
	good := controllerBackup(c.Settings, parent, 0)
	// Simulate an inconsistent offline import. A byte-for-byte copy can
	// match its own digest and still fail the restore foreign-key check.
	db, conn := connectMode(c.Settings.ControlDB, "rw")
	d := newConnDB(conn)
	d.Exec("PRAGMA foreign_keys=OFF")
	d.Exec("INSERT INTO group_nodes VALUES ('grp_hk','missing_node')")
	check(conn.Close())
	check(db.Close())
	expectFault(t, "BACKUP_INVALID", func() { controllerBackup(c.Settings, parent, 1) })
	if list := listControllerBackups(parent, c.Vault); len(list) != 1 || list[0]["path"] != good {
		t.Fatalf("failed snapshot should not be published or pruned: %v", list)
	}
	restoreController(good, filepath.Join(parent, "restore"), c.Settings.KeyFile)
}
