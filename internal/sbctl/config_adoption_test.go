package sbctl

import (
	"bytes"
	"testing"
)

func TestConfigSyncRecoversLostAdoptionReply(t *testing.T) {
	t.Parallel()
	c, w, b, user := syncFixture(t)
	writeManual(b, func(config M) {
		for _, raw := range array(findInbound(config, "anytls-in")["users"]) {
			if mapping(raw)["name"] == user {
				mapping(raw)["password"] = "new-secret-for-reply-loss"
			}
		}
	}, true)
	b.lostReply = true
	w.SyncConfigSnapshots()
	if syncState(c) != "pending_sync" {
		t.Fatal("lost reply was reported as synchronized")
	}
	w.SyncConfigSnapshots()
	if syncState(c) != "synced" {
		t.Fatal("lost adoption reply was not recovered")
	}
	rows := credentialRows(c, user)
	if integer(rows[0]["generation"]) != 2 {
		t.Fatal("recovery created extra generations")
	}
}
func TestConfigSyncRecoversLostAdoptionAcrossRestart(t *testing.T) {
	t.Parallel()
	for _, interrupted := range []bool{false, true} {
		name := "restarted"
		if interrupted {
			name = "restarting"
		}
		t.Run(name, func(t *testing.T) {
			c, w, b, user := syncFixture(t)
			writeManual(b, func(config M) {
				in := findInbound(config, "anytls-in")
				in["listen_port"] = 5443
				for _, raw := range array(in["users"]) {
					if mapping(raw)["name"] == user {
						mapping(raw)["password"] = "changed-before-restart"
					}
				}
			}, true)
			b.lostReply = true
			w.SyncConfigSnapshots()
			if syncState(c) != "pending_sync" || b.adopts != 1 {
				t.Fatal("expected a lost adoption receipt")
			}
			requestID := mapping(b.a.Status()["latest"])["id"]
			if interrupted {
				b.e.stopped = true
				w.SyncConfigSnapshots()
				b.e.stopped = false
			}
			b.e.Restart()
			w.SyncConfigSnapshots()
			rows := credentialRows(c, user)
			if syncState(c) != "synced" || b.adopts != 2 || mapping(b.a.Status()["latest"])["id"] != requestID {
				t.Errorf("expected the original request to be confirmed after restart, got state=%s, adopts=%d", syncState(c), b.adopts)
			}
			if len(rows) != 2 || integer(rows[0]["generation"]) != 2 || mapping(c.Vault.Decrypt(str(rows[0]["secret_ciphertext"])))["password"] != "changed-before-restart" {
				t.Fatal("controller did not recover the node's credentials exactly once")
			}
			transaction(c.Settings.ControlDB, false, func(d *DB) {
				if decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))[0].Port != 5443 {
					t.Fatal("controller lost the new inbound port")
				}
			})
			w.SyncConfigSnapshots()
			if b.adopts != 2 {
				t.Fatal("repeated adoption after a confirmed recovery")
			}
		})
	}
}

func TestConfigSyncRejectsMismatchedRuntimeReceipt(t *testing.T) {
	t.Parallel()
	c, w, b, user := syncFixture(t)
	before := digest(credentialRows(c, user))
	writeManual(b, func(config M) {
		findInbound(config, "anytls-in")["listen_port"] = 5443
	}, true)
	b.alterReceipt = func(result M) { mapping(result["probe_verification"])["runtime_epoch"] = "different" }
	w.SyncConfigSnapshots()
	if syncState(c) != "pending_sync" || digest(credentialRows(c, user)) != before {
		t.Fatal("unverified runtime receipt changed the controller")
	}
	w.SyncConfigSnapshots()
	if syncState(c) != "synced" || b.adopts != 2 {
		t.Fatal("valid receipt did not recover adoption")
	}
}

func TestConfigSyncUnknownIdentityIsAtomic(t *testing.T) {
	t.Parallel()
	c, w, b, user := syncFixture(t)
	before := digest(credentialRows(c, user))
	writeManual(b, func(config M) {
		in := findInbound(config, "anytls-in")
		in["listen_port"] = 5443
		in["users"] = append(array(in["users"]), M{"name": "usr_unknown", "password": "unknown-user-password"})
	}, true)
	w.SyncConfigSnapshots()
	if syncState(c) != "conflict" || digest(credentialRows(c, user)) != before || b.adopts != 0 {
		t.Fatal("unknown identity partially changed center state")
	}
	if !bytes.Contains(readDBWithWAL(c.Settings.ControlDB), []byte("v2:")) {
		t.Fatal("conflicting snapshot was not saved")
	}
}
func TestConfigSyncDeletionAndReappearancePreserveRevocations(t *testing.T) {
	t.Parallel()
	c, w, b, user := syncFixture(t)
	config, _ := currentConfig(b.a.Settings)
	saved := object(canonical(config))
	original := credentialRows(c, user)
	writeManual(b, func(config M) {
		for _, tag := range []string{"anytls-in", "tuic-in"} {
			in := findInbound(config, tag)
			kept := []any{}
			for _, raw := range array(in["users"]) {
				if mapping(raw)["name"] != user {
					kept = append(kept, raw)
				}
			}
			in["users"] = kept
		}
	}, true)
	w.SyncConfigSnapshots()
	if len(credentialRows(c, user)) != 0 {
		t.Fatal("deleted user was restored")
	}
	writeManual(b, func(config M) {
		for _, tag := range []string{"anytls-in", "tuic-in"} {
			findInbound(config, tag)["users"] = findInbound(saved, tag)["users"]
		}
	}, true)
	w.SyncConfigSnapshots()
	if syncState(c) != "synced" || len(credentialRows(c, user)) != 2 {
		t.Fatal("reintroduced user did not acquire a new generation")
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, row := range original {
			if d.One("SELECT 1 FROM revocations WHERE fingerprint=?", row["fingerprint"]) == nil {
				t.Fatal("historical revocation was deleted")
			}
		}
	})
	c.CreateUser("admin", "config-sync-after-reintro", CreateUser{DisplayName: "恢复后", GroupIDs: []string{"grp_hk"}}, nil)
	w.Step()
	if mapping(b.a.Status()["latest"])["state"] != "verified" {
		t.Fatal("node rejected retained revocations and external generation")
	}
}
func TestConfigSyncMissingEntranceStopsAllocation(t *testing.T) {
	t.Parallel()
	c, w, b, user := syncFixture(t)
	writeManual(b, func(config M) { removeInbound(config, "anytls-in") }, true)
	w.SyncConfigSnapshots()
	w.Reconcile()
	if syncState(c) != "conflict" || len(credentialRows(c, user)) != 0 {
		t.Fatal("missing entrance did not revoke node access")
	}
	expectFault(t, "GRANT_EMPTY", func() {
		c.CreateUser("admin", "config-sync-missing-entrance", CreateUser{DisplayName: "不能分配", GroupIDs: []string{"grp_hk"}}, nil)
	})
}
