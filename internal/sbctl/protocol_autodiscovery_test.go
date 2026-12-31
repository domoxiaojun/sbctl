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
			if str(item["protocol"]) != "vmess" || integer(item["port"]) != 19443 || !boolean(item["managed"]) {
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

func TestDiscoveredProtocolPreservesExistingGrants(t *testing.T) {
	t.Parallel()
	c, w, b, userID := syncFixture(t)

	// An existing local listener must be auto-discovered into managed endpoints
	// without expanding an earlier group grant.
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
	w.SyncConfigSnapshots()
	w.SyncProtocolCatalogs()

	var iid string
	for _, ep := range b.a.Settings.Endpoints {
		if ep.Tag == "vmess-join-in" {
			iid = ep.InboundID
		}
	}
	if iid == "" {
		t.Fatal("expected vmess-join-in to be auto-discovered")
	}

	c.ReconcileNodeGrants("admin", "reconcile-after-discovery", "node_hk", NodeReconcileInput{})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		_, wanted, _ := resolveUserSavedTargets(d, userID, false)
		if wanted["node_hk"][iid].Tag != "" || d.One("SELECT 1 FROM credentials WHERE user_id=? AND inbound_id=?", userID, iid) != nil {
			t.Fatal("discovery changed prior permissions")
		}
	})

	c.UpdateInboundUsers("admin", "direct-discovery-grant", "node_hk", iid, UpdateInboundUsersInput{AddUserIDs: []string{userID}})
	for w.Step() {
	}

	var credCount int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		credCount = integer(d.Value("SELECT count(*) FROM credentials WHERE user_id=? AND node_id='node_hk' AND protocol='vmess' AND revoked=0", userID))
	})
	if credCount != 1 {
		t.Fatalf("expected active user to receive vmess credential after explicit grant, got %d", credCount)
	}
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

func TestEmptyUsersInboundAutoDiscoveredAndGrantable(t *testing.T) {
	t.Parallel()
	c, w, b, userID := syncFixture(t)

	// Hand-written inbounds with zero users (empty users[]) must be auto-discovered
	// into the node's subscription protocol list and support adding users directly.
	writeManual(b, func(doc M) {
		doc["inbounds"] = append(array(doc["inbounds"]),
			M{
				"type":        "vmess",
				"tag":         "empty-vmess-in",
				"listen":      "::",
				"listen_port": 25443,
				"users":       []any{},
			},
			M{
				"type":        "shadowsocks",
				"tag":         "empty-ss-in",
				"listen":      "::",
				"listen_port": 25444,
				"method":      "aes-256-gcm",
				"users":       []any{},
			},
		)
	}, true)
	w.SyncConfigSnapshots()
	w.SyncProtocolCatalogs()

	discovered := map[string]string{}
	for _, ep := range b.a.Settings.Endpoints {
		discovered[ep.Tag] = ep.InboundID
	}
	if discovered["empty-vmess-in"] == "" || discovered["empty-ss-in"] == "" {
		t.Fatalf("expected zero-user hand-written inbounds auto-discovered, got %#v", discovered)
	}

	c.UpdateInboundUsers("admin", "grant-empty-vmess-001", "node_hk", discovered["empty-vmess-in"], UpdateInboundUsersInput{AddUserIDs: []string{userID}})
	for w.Step() {
	}

	liveCfg := object(read(filepath.Join(b.a.Settings.ConfigDir, "config.json")))
	vmessIn := findInbound(liveCfg, "empty-vmess-in")
	if vmessIn == nil {
		t.Fatal("expected empty-vmess-in in live config")
	}
	found := false
	for _, ru := range array(vmessIn["users"]) {
		if str(mapping(ru)["name"]) == userID {
			found = true
		}
	}
	if !found {
		t.Fatalf("expected panel user %s added to zero-user inbound, got %#v", userID, vmessIn["users"])
	}
}
