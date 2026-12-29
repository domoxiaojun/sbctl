package sbctl

import (
	"path/filepath"
	"strings"
	"testing"
)

func TestConfigSyncKeepsNewCenterIntentDuringRPC(t *testing.T) {
	t.Parallel()
	c, w, b, user := syncFixture(t)
	writeManual(b, func(config M) { config["log"] = M{"level": "error"} }, true)
	b.beforeAdopt = func() {
		var rev int64
		transaction(c.Settings.ControlDB, false, func(d *DB) { rev = integer(d.Value("SELECT revision FROM users WHERE id=?", user)) })
		c.DisableUser("admin", "config-sync-concurrent-disable", user, DisableUser{&rev, "并发禁用"})
	}
	w.SyncConfigSnapshots()
	if len(credentialRows(c, user)) != 0 {
		t.Fatal("external snapshot overrode a newer center disable")
	}
	w.Step()
	if mapping(b.a.Status()["latest"])["state"] != "verified" {
		t.Fatal("new center intent did not recover")
	}
}
func TestConfigSyncSerializesPublishAndAdoption(t *testing.T) {
	t.Parallel()
	c, w, b, _ := syncFixture(t)
	unlock := w.nodeLock("node_hk")
	before := b.adopts
	w.SyncConfigSnapshots()
	if b.adopts != before {
		t.Fatal("snapshot ran through held node lease")
	}
	unlock()
	if !strings.Contains(str(c.Settings.ControlDB), "control.db") {
		t.Fatal("invalid fixture")
	}
}

func TestConfigSyncRejectsSequenceRollbackAndIdentityConflicts(t *testing.T) {
	t.Parallel()
	c, w, b, _ := syncFixture(t)
	snap := object(canonical(snapshotConfig(b.a.Settings, b.e)))
	snap["semantic_hash"] = strings.Repeat("a", 64)
	expectFault(t, "NODE_RESPONSE", func() { parseNodeSnapshot(snap) })
	// The center keeps its own high-water mark, including across a restart of
	// the node helper. A rolled-back node cannot silently replace that snapshot.
	transaction(c.Settings.ControlDB, true, func(d *DB) { d.Exec("UPDATE node_config_snapshots SET event_seq=100 WHERE node_id='node_hk'") })
	expectFault(t, "CONFIG_SEQUENCE_OLD", func() { w.syncNodeConfig("node_hk", parseConnection(M{"address": "100.70.0.10"})) })
}
func TestConfigAdoptionChecksObservedVersionBeforeWriting(t *testing.T) {
	t.Parallel()
	c, _, b, _ := syncFixture(t)
	writeManual(b, func(config M) { config["route"] = M{"final": "direct"} }, true)
	snap := snapshotConfig(b.a.Settings, b.e)
	var plan configSyncPlan
	transaction(c.Settings.ControlDB, false, func(d *DB) { plan = prepareConfigSync(d, c, snap, syncContext(d, "node_hk")) })
	templateBefore := string(read(b.a.Settings.TemplateFile))
	writeManual(b, func(config M) { config["route"] = M{"final": "changed-again"} }, true)
	expectFault(t, "CONFIG_CHANGED", func() { adoptConfig(b.a.Settings, b.settingsPath, b.e, plan.Adoption) })
	if string(read(b.a.Settings.TemplateFile)) != templateBefore {
		t.Fatal("stale adoption overwrote the template")
	}
}
func TestAuthorizationStopsBeforeOverwritingAnExternalEdit(t *testing.T) {
	t.Parallel()
	_, _, b, _ := syncFixture(t)
	next := agentRequest(b.a, 2, nil, nil)
	b.a.Accept(next)
	writeManual(b, func(config M) { config["route"] = M{"final": "keep-local"} }, false)
	if b.a.ApplyOnce() {
		t.Fatal("accepted authorization applied over a local edit")
	}
	config, _ := currentConfig(b.a.Settings)
	if mapping(config["route"])["final"] != "keep-local" {
		t.Fatal("manual edit was overwritten")
	}
	expectFault(t, "CONFIG_SYNC_PENDING", func() { b.a.Accept(agentRequest(b.a, 3, nil, nil)) })
}

func TestConfigAdoptionResumesAfterPartialFileWrite(t *testing.T) {
	t.Parallel()
	c, _, b, _ := syncFixture(t)
	writeManual(b, func(config M) { config["route"] = M{"final": "kept-after-interruption"} }, true)
	snap := snapshotConfig(b.a.Settings, b.e)
	var plan configSyncPlan
	transaction(c.Settings.ControlDB, false, func(d *DB) { plan = prepareConfigSync(d, c, snap, syncContext(d, "node_hk")) })
	restarts := b.e.restarts
	// Renaming a settings file onto an existing directory fails after the
	// template/probe files have been installed, leaving the durable journal.
	badDestination := t.TempDir()
	if err := Attempt(func() { adoptConfig(b.a.Settings, badDestination, b.e, plan.Adoption) }); err == nil {
		t.Fatal("expected interrupted settings write")
	}
	if !exists(filepath.Join(b.a.Settings.StateDir, "config-adoption.json")) {
		t.Fatal("interrupted adoption lost its recovery journal")
	}
	result := adoptConfig(b.a.Settings, b.settingsPath, b.e, plan.Adoption)
	if result["request_id"] != plan.Adoption.Request.RequestID || exists(filepath.Join(b.a.Settings.StateDir, "config-adoption.json")) || b.e.restarts != restarts {
		t.Fatal("adoption did not recover without another restart")
	}
}
