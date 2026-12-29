package sbctl

import (
	"os"
	"path/filepath"

	"github.com/pelletier/go-toml/v2"
)

func restoreController(src, dest, keyPath string) Settings {
	keyPath, err := filepath.Abs(keyPath)
	check(err)
	v := NewVault(keyPath)
	manifest, _ := readBackupManifest(src, v)
	return restoreControllerFromManifest(src, dest, keyPath, v, manifest)
}

func restoreControllerFromManifest(src, dest, keyPath string, v *Vault, manifest backupManifest) Settings {
	dest, err := filepath.Abs(dest)
	check(err)
	// Only restore into a new private directory. server.toml is the last file published.
	check(os.Mkdir(dest, 0700))
	complete := false
	defer func() {
		if !complete {
			_ = os.RemoveAll(dest)
		}
	}()
	for _, name := range []string{"control.db", "traffic.db"} {
		if !hashRE.MatchString(manifest.Files[name]) {
			fail("BACKUP_INVALID", "备份清单缺少数据库校验值")
		}
		func() {
			path := filepath.Join(dest, name)
			out, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			check(err)
			defer out.Close()
			actual := backupDigest(filepath.Join(src, name), out)
			if actual != manifest.Files[name] {
				fail("BACKUP_INVALID", "数据库校验值不匹配")
			}
			check(out.Sync())
			check(out.Close())
			validateBackupDB(path, name, v)
		}()
	}
	s := manifest.Settings
	s.ConnectionRetentionDays = s.connectionRetentionDays()
	s.KeyFile = keyPath
	s.ControlDB = filepath.Join(dest, "control.db")
	s.TrafficDB = filepath.Join(dest, "traffic.db")
	s.PublicDir = filepath.Join(dest, "publication", "subscriptions")
	s.PublicAccessDir = filepath.Join(dest, "subscription-access")
	s.BackupDir = filepath.Join(dest, "backups")
	s.TrafficSnapshot = filepath.Join(dest, "telemetry", "traffic.json")
	s.InventoryFile = filepath.Join(dest, "inventory", "nodes.json")
	s.DiscoveryFile = filepath.Join(dest, "discovery", "tailscale.json")
	s.LegacySSHDir = ""
	// An isolated drill must not notify the production incident endpoint.
	s.AlertWebhookURL = ""
	c := NewControl(s)
	defer invalidatePooledDB(s.ControlDB)
	defer invalidatePooledDB(s.TrafficDB)
	c.initialize(false)
	traffic := Traffic{s.TrafficDB, s.TrafficSnapshot}
	traffic.initialize(false)
	traffic.setConnectionRetention(s.ConnectionRetentionDays)
	transaction(s.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM sessions")
		d.Exec("DELETE FROM agent_registrations")
		batch := c.Public.NewIndexBatch()
		// Rebuild only subscriptions published at the recovery point, using currently verified grants.
		d.Exec("DELETE FROM meta WHERE key LIKE 'publication:%'")
		for _, u := range d.Rows("SELECT u.*,s.* FROM users u JOIN subscriptions s ON s.user_id=u.id WHERE u.status<>'disabled' AND s.state='published'") {
			if stage := c.publishUserWithBatch(d, u, batch); stage != nil {
				stage()
			}
		}
		batch.Commit()
		audit(d, "maintenance", "restore", "controller", "从隔离备份恢复，恢复点 "+manifest.CreatedAt)
	})
	invalidateSessionCache(s.ControlDB)
	transaction(s.TrafficDB, true, func(d *DB) {
		d.Exec("UPDATE history_days SET dirty=1")
		d.Exec("UPDATE history_hours SET dirty=1")
	})
	traffic.WriteExport()
	NewWorker(c, nil).ExportInventory()
	atomicWrite(filepath.Join(dest, "recovery.json"), canonical(M{"backup_time": manifest.CreatedAt, "source_version": manifest.Version, "audit_sequence": manifest.AuditSequence}), 0600)
	config, err := toml.Marshal(s)
	check(err)
	atomicWrite(filepath.Join(dest, "server.toml"), config, 0600)
	syncBackupDir(filepath.Dir(dest))
	complete = true
	return s
}
