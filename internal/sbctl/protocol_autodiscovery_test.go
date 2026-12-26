package sbctl

import (
	"path/filepath"
	"testing"
)

func TestConfigSyncAutoPopulatesAndRefreshesProtocolCatalog(t *testing.T) {
	t.Parallel()
	c, w, b, _ := syncFixture(t)
	w.SyncProtocolCatalogs()

	// SyncProtocolCatalogs must populate node_catalog without any manual "protocols" node_job.
	cfg := c.NodeConfig("node_hk")
	cat := mapping(cfg["protocol_catalog"])
	if cat == nil || len(array(cat["items"])) == 0 {
		t.Fatalf("expected protocol_catalog auto-populated after SyncConfigSnapshots, got %#v", cfg["protocol_catalog"])
	}
	foundInitial := map[string]bool{}
	for _, raw := range array(cat["items"]) {
		foundInitial[str(mapping(raw)["tag"])] = true
	}
	if !foundInitial["anytls-in"] || !foundInitial["tuic-in"] {
		t.Fatalf("expected initial inbounds in auto-discovered catalog, got %#v", foundInitial)
	}

	// Manually add a new local protocol on the node and restart runtime:
	// SyncConfigSnapshots must auto-discover it into node_catalog.
	writeManual(b, func(doc M) {
		inbounds := array(doc["inbounds"])
		inbounds = append(inbounds, M{
			"type":        "vmess",
			"tag":         "discovered-vmess",
			"listen":      "::",
			"listen_port": 19443,
			"users":       []any{M{"name": "local_bob", "uuid": "11111111-2222-3333-4444-555555555555", "alterId": 0}},
		})
		doc["inbounds"] = inbounds
	}, true)

	w.SyncConfigSnapshots()
	w.SyncProtocolCatalogs()
	updatedCfg := c.NodeConfig("node_hk")
	updatedCat := mapping(updatedCfg["protocol_catalog"])
	foundUpdated := false
	for _, raw := range array(updatedCat["items"]) {
		item := mapping(raw)
		if str(item["tag"]) == "discovered-vmess" {
			foundUpdated = true
			if str(item["protocol"]) != "vmess" || integer(item["port"]) != 19443 || boolean(item["managed"]) {
				t.Fatalf("unexpected discovered item metadata: %#v", item)
			}
		}
	}
	if !foundUpdated {
		t.Fatalf("expected manually added protocol to be auto-discovered in node_catalog: %#v", updatedCat["items"])
	}

	// If catalog row is missing on a synced node, SyncConfigSnapshots backfills catalog only.
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM node_catalog WHERE node_id='node_hk'")
	})
	snap := snapshotConfig(b.a.Settings, b.e)
	c.hub().applyLive("node_hk", liveSample{}, false, stamp(now()), snap.EventSeq, snap.SemanticHash, snap.RuntimeEpoch, false)
	w.SyncConfigSnapshots()
	w.SyncProtocolCatalogs()
	backfilled := mapping(c.NodeConfig("node_hk")["protocol_catalog"])
	if backfilled == nil || len(array(backfilled["items"])) == 0 {
		t.Fatalf("expected missing node_catalog to be backfilled for synced node")
	}
}

func TestProtocolJoinSubscriptionAutoReconcilesGroupUsers(t *testing.T) {
	t.Parallel()
	c, w, b, userID := syncFixture(t)

	// Add an unmanaged VMess inbound directly to node config + template, then sync catalog.
	newInbound := M{
		"type":        "vmess",
		"tag":         "vmess-join-in",
		"listen":      "::",
		"listen_port": 24443,
		"users":       []any{M{"name": "local_seed", "uuid": "22222222-3333-4444-5555-666666666666", "alterId": 0}},
	}
	writeManual(b, func(doc M) {
		doc["inbounds"] = append(array(doc["inbounds"]), newInbound)
	}, true)
	tpl := object(read(b.a.Settings.TemplateFile))
	tpl["inbounds"] = append(array(tpl["inbounds"]), newInbound)
	rawTpl := append(canonical(tpl), '\n')
	atomicWrite(b.a.Settings.TemplateFile, rawTpl, 0600)
	b.a.Settings.TemplateHash = hash(rawTpl)
	w.SyncConfigSnapshots()
	w.SyncProtocolCatalogs()

	cfg := c.NodeConfig("node_hk")
	baseHash := str(mapping(cfg["protocol_catalog"])["hash"])
	version := integer(cfg["version"])
	var draft NodeDraft
	decode(canonical(cfg["draft"]), &draft)

	// Join the discovered inbound to user subscriptions via protocol_change (edit with subscription_host).
	change := ProtocolChange{
		Action:     "edit",
		BaseHash:   baseHash,
		Tag:        "vmess-join-in",
		Listen:     "::",
		Port:       24443,
		PublicHost: "hk.example.test",
	}
	c.SubmitNodeJob("admin", "join-sub-auto-reconcile", NodeJobInput{
		Kind:            "protocol_change",
		Draft:           draft,
		ExpectedVersion: version,
		Change:          &change,
	})
	for w.NodeStep() || w.Step() {
	}

	// Verify active group user automatically received a credential for the new inbound without manual reconcile.
	var credCount int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		credCount = integer(d.Value("SELECT count(*) FROM credentials WHERE user_id=? AND node_id='node_hk' AND protocol='vmess' AND revoked=0", userID))
	})
	if credCount != 1 {
		t.Fatalf("expected active group user to automatically receive vmess credential after join-subscription, got %d", credCount)
	}
	// Verify the generated node config on disk includes the managed user credential.
	liveCfg := object(read(filepath.Join(b.a.Settings.ConfigDir, "config.json")))
	vmessIn := findInbound(liveCfg, "vmess-join-in")
	if vmessIn == nil {
		t.Fatal("expected vmess-join-in in live config")
	}
	foundUser := false
	for _, rawUser := range array(vmessIn["users"]) {
		if str(mapping(rawUser)["name"]) == userID {
			foundUser = true
		}
	}
	if !foundUser {
		t.Fatalf("expected user %s provisioned into vmess-join-in users: %#v", userID, vmessIn["users"])
	}
}
