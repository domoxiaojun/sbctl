package sbctl

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotationJobAndCrashRecovery(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	raw := encodeNodeInput(c, NodeJobInput{Kind: "protocol_change", Draft: draftFor(c), Change: &ProtocolChange{Password: "fixture-password", UUID: "fixture-uuid"}})
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO node_jobs(id,kind,node_id,state,input_json,created_at,updated_at) VALUES ('review-job','protocol_change','node_hk','queued',?,?,?)", raw, now(), now())
	})
	key := c.Settings.KeyFile
	path := key + ".rotation"
	old := read(key)
	next := filepath.Join(t.TempDir(), "new-key")
	CreateKey(next)
	journal := keyRotationJournal{OldHash: c.Vault.Fingerprint(), NewKey: string(read(next)), Backup: key + ".bak"}
	atomicWrite(path, canonical(journal), 0600)
	expectFault(t, "KEY_ROTATION_PENDING", func() { RotateMasterKey(c.Settings, "", true) })
	if boolean(recoverMasterKey(c.Settings)["rotated"]) || string(read(key)) != string(old) {
		t.Fatal("interruption before commit changed the key")
	}
	res := RotateMasterKey(c.Settings, next, false)
	if integer(mapping(res["reencrypted"])["node_jobs"]) != 1 {
		t.Fatal("missing nested job credentials")
	}
	// Recreate the disk state immediately after the database commit.
	journal.Backup = str(res["backup_key"])
	atomicWrite(path, canonical(journal), 0600)
	atomicWrite(key, old, 0600)
	expectFault(t, "KEY_MISMATCH", func() { NewControl(c.Settings).Initialize() })
	if !boolean(recoverMasterKey(c.Settings)["rotated"]) || exists(path) {
		t.Fatal("failed to complete interrupted key switch")
	}
	// A second interruption after the switch only needs journal cleanup.
	atomicWrite(path, canonical(journal), 0600)
	recoverMasterKey(c.Settings)
	rotated := NewControl(c.Settings)
	rotated.Initialize()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		input := decodeNodeInput(rotated, str(d.Value("SELECT input_json FROM node_jobs WHERE id='review-job'")))
		if input.Change.Password != "fixture-password" || input.Change.UUID != "fixture-uuid" {
			t.Fatal("job credentials changed")
		}
	})
}

func TestRotationBackupFailureKeepsOriginalKey(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.CreateUser("admin", "review-create-001", CreateUser{DisplayName: "sample", GroupIDs: []string{"grp_hk"}}, nil)
	path := filepath.Join(filepath.Dir(c.Settings.KeyFile), strings.Repeat("a", 245))
	check(os.Rename(c.Settings.KeyFile, path))
	c.Settings.KeyFile = path
	if err := Attempt(func() { RotateMasterKey(c.Settings, "", true) }); err == nil {
		t.Fatal("expected backup filename to exceed filesystem limit")
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		NewVault(path).Decrypt(str(d.Value("SELECT token_ciphertext FROM subscriptions LIMIT 1")))
	})
}

func TestRotationReencryptsAlertWebhookMetaAndConfigHistory(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	enabled := true
	c.SaveNotificationSettings("admin", "rot-notify-00001", NotificationSettingsInput{
		Enabled: &enabled,
		Format:  "json",
		URL:     "https://alerts.example.test/hook",
		Secret:  "super-webhook-secret",
	})
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		recordNodeConfigHistory(d, c.Vault, "node_hk", 1, strings.Repeat("e", 64), "controller", "synced", "基线", M{"log": M{"level": "info"}})
	})
	res := RotateMasterKey(c.Settings, "", true)
	if integer(mapping(res["reencrypted"])["meta"]) < 1 {
		t.Fatalf("expected encrypted meta rows rotated, got %+v", res["reencrypted"])
	}
	if integer(mapping(res["reencrypted"])["node_config_history"]) != 1 {
		t.Fatalf("expected encrypted config history rotated, got %+v", res["reencrypted"])
	}
	rotated := NewControl(c.Settings)
	rotated.Initialize()
	settings := rotated.NotificationSettings()
	if !boolean(settings["enabled"]) || !boolean(settings["has_url"]) || !boolean(settings["has_secret"]) || str(settings["url_masked"]) != "https://alerts.example.test/••••••" {
		t.Fatalf("notification settings unreadable after key rotation: %+v", settings)
	}
	hist := rotated.NodeConfigHistory("node_hk")
	if len(hist["items"].([]M)) != 1 {
		t.Fatalf("config history unreadable after key rotation: %+v", hist)
	}
}

func TestRotationPreservesHistoricalBackupRestorability(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Settings.BackupDir = filepath.Join(t.TempDir(), "backups")
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.initialize(true)
	c.CreateUser("admin", "rot-backup-user-00001", CreateUser{DisplayName: "pre-rot", GroupIDs: []string{"grp_hk"}}, nil)
	snapDir := controllerBackup(c.Settings, c.Settings.BackupDir, 5)
	oldKeyPath := filepath.Join(t.TempDir(), "old-master.key")
	atomicWrite(oldKeyPath, read(c.Settings.KeyFile), 0600)

	// Rotate master key: must NOT corrupt pre-rotation backup manifest.enc.
	RotateMasterKey(c.Settings, "", true)
	restoreDest := filepath.Join(t.TempDir(), "restored")
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(restoreDest) })
	restoredSettings := restoreController(snapDir, restoreDest, oldKeyPath)
	restored := NewControl(restoredSettings)
	restored.Initialize()
	if len(Views{restoredSettings}.Users()) != 1 {
		t.Fatal("expected pre-rotation backup to restore cleanly with old master key")
	}
}
