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

func TestNewProtocolInheritsPublicAddressAndFollowsGroup(t *testing.T) {
	t.Parallel()
	c, w, _, user := syncFixture(t)
	w.SyncProtocolCatalogs()
	cfg := c.NodeConfig("node_hk")
	draft := draftFor(c)
	draft.PublicHost = "ignored.example.test"
	change := ProtocolChange{Action: "create", Tag: "new-tls", SourceTag: "anytls-in", BaseHash: str(mapping(cfg["protocol_catalog"])["hash"]), Listen: "::", Port: 19447, Username: "local_test", Password: token(24)}
	input := NodeJobInput{Kind: "protocol_change", Draft: draft, ExpectedVersion: integer(cfg["version"]), Change: &change}
	job := c.SubmitNodeJob("admin", "create-follow-inbound", input)
	if again := c.SubmitNodeJob("admin", "create-follow-inbound", input); again["job_id"] != job["job_id"] {
		t.Fatal("retry submitted another job")
	}
	w.NodeStep()
	if result := c.NodeJob(str(job["job_id"])); result["state"] != "completed" {
		t.Fatalf("create failed: %v %v", result["error_code"], result["message"])
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, ep := range decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'")) {
			if ep.Tag != "new-tls" {
				continue
			}
			if ep.Server != "example.test" || d.One("SELECT 1 FROM credentials WHERE user_id=? AND inbound_id=? AND revoked=0", user, ep.InboundID) == nil {
				t.Fatal("default address or group grant missing")
			}
			return
		}
		t.Fatal("created endpoint missing")
	})
}

func TestReenabledInboundFollowsExistingGrants(t *testing.T) {
	t.Parallel()
	c, w, bridge, user := syncFixture(t)
	// The shared fixture uses 443 for both protocols. Restored entries need
	// their own port, just like newly created entries.
	writeManual(bridge, func(cfg M) { findInbound(cfg, "anytls-in")["listen_port"] = 19446 }, true)
	w.SyncConfigSnapshots()
	w.SyncProtocolCatalogs()
	for _, action := range []string{"disable", "enable"} {
		cfg := c.NodeConfig("node_hk")
		draft := draftFor(c)
		draft.ConfigDir = "/etc/sing-box"
		job := c.SubmitNodeJob("admin", "reopen-inbound-"+action, NodeJobInput{Kind: "protocol_change", Draft: draft, ExpectedVersion: integer(cfg["version"]), Change: &ProtocolChange{Action: action, Tag: "anytls-in", BaseHash: str(mapping(cfg["protocol_catalog"])["hash"])}})
		if action == "disable" {
			w.Step()
		}
		w.NodeStep()
		if result := c.NodeJob(str(job["job_id"])); result["state"] != "completed" {
			t.Fatalf("%s failed: %v %v", action, result["error_code"], result["message"])
		}
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			granted := d.One("SELECT 1 FROM credentials WHERE user_id=? AND protocol='anytls' AND revoked=0", user) != nil
			if granted != (action == "enable") {
				t.Fatalf("unexpected credential state after %s", action)
			}
		})
	}
}

func TestDiscoveredProtocolPreservesExistingGrants(t *testing.T) {
	t.Parallel()
	c, w, b, userID := syncFixture(t)

	// An existing local listener must not expand an earlier group grant.
	newInbound := M{
		"type":        "vmess",
		"tag":         "vmess-join-in",
		"listen":      "::",
		"listen_port": 24443,
		"users":       []any{M{"name": "local_seed", "uuid": "22222222-3333-4444-5555-666666666666", "alterId": 0}},
	}
	writeManual(b, func(doc M) {
		doc["inbounds"] = append(array(doc["inbounds"]), newInbound, M{"type": "vmess", "tag": "A.本地-vmess", "listen": "::", "listen_port": 24444, "users": []any{}})
	}, true)
	w.SyncConfigSnapshots()
	w.SyncProtocolCatalogs()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if len(b.a.Settings.Endpoints) != 4 || digest(decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_hk'"))) != digest(normalizeEndpoints(b.a.Settings.Endpoints)) {
			t.Fatal("probe binding order differs from Agent")
		}
	})
	var iid string
	for _, ep := range b.a.Settings.Endpoints {
		if ep.Tag == "vmess-join-in" {
			iid = ep.InboundID
		}
	}
	if iid == "" {
		t.Fatal("not discovered")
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
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		_, wanted, _ := resolveUserSavedTargets(d, userID, false)
		if wanted["node_hk"][iid].Tag == "" {
			t.Fatal("explicit grant not retained")
		}
	})
	var credCount int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		credCount = integer(d.Value("SELECT count(*) FROM credentials WHERE user_id=? AND node_id='node_hk' AND protocol='vmess' AND revoked=0", userID))
	})
	if credCount != 1 {
		t.Fatalf("expected exactly one VMess credential after explicit grant, got %d", credCount)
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
	if len(array(vmessIn["users"])) != 2 || str(mapping(array(vmessIn["users"])[0])["name"]) != "local_seed" {
		t.Fatal("local account lost")
	}
	if !foundUser {
		t.Fatalf("expected user %s provisioned into vmess-join-in users: %#v", userID, vmessIn["users"])
	}
}
