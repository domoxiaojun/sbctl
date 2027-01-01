package sbctl

import (
	"bytes"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
)

func TestRegisterAllowsZeroAndMultipleSameProtocolEntrances(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Register(M{
		"id": "node_zero", "name": "零入口", "region": "test", "location": "测试",
		"connection": M{"address": "100.70.0.20"}, "endpoints": []Endpoint{},
		"template_hash": strings.Repeat("a", 64), "image_digest": "sha256:" + strings.Repeat("b", 64),
		"group_id": "grp_zero", "group_name": "零入口",
	})
	c.Register(M{
		"id": "node_multi", "name": "多入口", "region": "test", "location": "测试",
		"connection": M{"address": "100.70.0.21"}, "endpoints": []Endpoint{
			{Protocol: "anytls", Tag: "any-a", Server: "a.test", Port: 443, SNI: "a.test"},
			{Protocol: "anytls", Tag: "any-b", Server: "b.test", Port: 8443, SNI: "b.test"},
		},
		"template_hash": strings.Repeat("a", 64), "image_digest": "sha256:" + strings.Repeat("b", 64),
		"group_id": "grp_multi", "group_name": "多入口",
	})
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT endpoints_json FROM nodes WHERE id='node_multi'")
		eps := decodeEndpoints(row["endpoints_json"])
		if len(eps) != 2 || eps[0].InboundID == eps[1].InboundID {
			t.Fatalf("same-protocol entrances must have distinct IDs: %#v", eps)
		}
	})
}

func TestRetireManagedInboundThroughController(t *testing.T) {
	t.Parallel()
	c, w, bridge, user := syncFixture(t)
	var subscription string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		subscription = str(c.Vault.Decrypt(str(d.Value("SELECT token_ciphertext FROM subscriptions WHERE user_id=?", user))))
	})
	original := agentRequest(bridge.a, 1, nil, nil)
	transaction(bridge.a.DBPath, false, func(d *DB) {
		original = parseRequest(object([]byte(str(d.Value("SELECT document FROM requests WHERE revision=1")))))
	})
	for i, tag := range []string{"anytls-in", "tuic-in"} {
		draft := draftFor(c)
		draft.ConfigDir = "/etc/sing-box"
		c.SubmitNodeJob("admin", fmt.Sprintf("read-protocol-catalog-%d", i), NodeJobInput{Kind: "protocols", Draft: draft})
		w.NodeStep()
		base := str(mapping(c.NodeConfig(draft.ID)["protocol_catalog"])["hash"])
		job := c.SubmitNodeJob("admin", fmt.Sprintf("retire-managed-inbound-%d", i), NodeJobInput{Kind: "protocol_change", Draft: draft,
			ExpectedVersion: int64(i), Change: &ProtocolChange{Action: "delete", Tag: tag, BaseHash: base}})
		if i == 0 {
			body := string(c.Public.Read(subscription, "surge.conf"))
			if strings.Contains(body, " = anytls,") || !strings.Contains(body, " = tuic-v5,") {
				t.Fatal("subscription must remove only the retiring entrance")
			}
		} else {
			expectFault(t, "NOT_FOUND", func() { c.Public.Read(subscription, "surge.conf") })
		}
		config, _ := currentConfig(bridge.a.Settings)
		if findInbound(config, tag) == nil {
			t.Fatal("subscription withdrawal must precede node mutation")
		}
		w.Step()
		w.NodeStep()
		status := c.NodeJob(str(job["job_id"]))
		evidence := mapping(mapping(status["result"])["retirement"])
		cfg, _ := currentConfig(bridge.a.Settings)
		if status["state"] != "completed" || evidence["tag"] != tag || evidence["request_id"] != job["job_id"] ||
			len(bridge.a.Settings.Endpoints) != 1-i || bytes.Contains(canonical(cfg), []byte("sys_probe")) {
			t.Fatalf("target must be retired with a versioned receipt: %v", status)
		}
	}
	config, _ := currentConfig(bridge.a.Settings)
	if findInbound(config, "anytls-in") != nil || findInbound(config, "tuic-in") != nil || findInbound(config, "legacy") == nil {
		t.Fatal("retirement removed the wrong live config")
	}
	original.TemplateHash = bridge.a.Settings.TemplateHash
	original.RequestID = "old_request_replayed"
	original.Seal()
	expectFault(t, "REQUEST_CONFLICT", func() { bridge.a.Accept(original) })
}

func TestCredentialsAreIsolatedByInboundID(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	c.Register(M{
		"id": "node_same", "name": "同协议", "region": "test", "location": "测试",
		"connection": M{"address": "100.70.0.22"}, "endpoints": []Endpoint{
			{Protocol: "anytls", Tag: "any-a", Server: "a.test", Port: 443, SNI: "a.test"},
			{Protocol: "anytls", Tag: "any-b", Server: "b.test", Port: 8443, SNI: "b.test"},
		},
		"template_hash": strings.Repeat("a", 64), "image_digest": "sha256:" + strings.Repeat("b", 64),
		"group_id": "grp_same", "group_name": "同协议",
	})
	request := CreateUser{DisplayName: "同协议用户", GroupIDs: []string{"grp_same"}}
	c.CreateUser("admin", "same-inbound-user-01", request, nil)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rows := d.Rows("SELECT inbound_id,protocol,generation FROM credentials WHERE node_id='node_same'")
		if len(rows) != 2 || str(rows[0]["inbound_id"]) == str(rows[1]["inbound_id"]) {
			t.Fatalf("credentials must remain isolated by inbound ID: %#v", rows)
		}
	})
}

func TestOnDemandVerifyInboundsUpdatesProbeState(t *testing.T) {
	t.Parallel()
	c, w, b, _ := syncFixture(t)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM meta WHERE key=?", "inbound-probe:node_hk")
	})
	draft := draftFor(c)
	draft.ConfigDir = "/etc/sing-box"
	c.SubmitNodeJob("admin", "read-catalog-before-verify", NodeJobInput{Kind: "protocols", Draft: draft})
	w.NodeStep()
	items := array(mapping(c.NodeConfig(draft.ID)["protocol_catalog"])["items"])
	if len(items) == 0 || mapping(items[0])["probe_state"] != "not_run" {
		t.Fatalf("expected not_run before on-demand verify: %#v", items)
	}
	b.e.binding["config_hash"] = hash(read(filepath.Join(b.a.Settings.ConfigDir, "config.json")))
	verifyJob := c.SubmitNodeJob("admin", "verify-inbounds-on-demand", NodeJobInput{Kind: "verify_inbounds", Draft: draft})
	w.NodeStep()
	if status := c.NodeJob(str(verifyJob["job_id"])); status["state"] != "completed" {
		t.Fatalf("on-demand verify failed: %+v", status)
	}
	items = array(mapping(c.NodeConfig(draft.ID)["protocol_catalog"])["items"])
	for _, raw := range items {
		item := mapping(raw)
		if boolean(item["managed"]) && item["probe_state"] != "passed" {
			t.Fatalf("managed inbound probe_state not updated: %#v", item)
		}
	}
}

func TestVerifyInboundsAndConfigEditsSurviveMetadataAndHashDrift(t *testing.T) {
	t.Parallel()
	c, w, b, _ := syncFixture(t)
	staleDraft := draftFor(c)
	staleDraft.ConfigDir = "/etc/sing-box"
	staleDraft.Connection.Version = "1.14.4-sbctl.old"

	// 1. Editing node public_host mutates controller endpoints_json & increments version,
	// while the node's local endpoints still hold the old host.
	updated := draftFor(c)
	updated.PublicHost = "new-domain.example.test"
	cfgBefore := c.NodeConfig(updated.ID)
	c.UpdateNodeLabels("admin", "meta-edit-before-verify01", updated.ID, integer(cfgBefore["version"]), updated)

	// 2. Running verify_inbounds with the stale draft & mismatched controller endpoints_json
	// must succeed cleanly without STALE_REVISION.
	b.e.binding["config_hash"] = hash(read(filepath.Join(b.a.Settings.ConfigDir, "config.json")))
	verifyJob := c.SubmitNodeJob("admin", "verify-after-meta-edit01", NodeJobInput{Kind: "verify_inbounds", Draft: staleDraft})
	w.NodeStep()
	if status := c.NodeJob(str(verifyJob["job_id"])); status["state"] != "completed" {
		t.Fatalf("verify_inbounds failed after metadata/endpoints drift: %+v", status)
	}

	// 3. Submitting protocol_change with stale base_hash, stale version, and stale connection
	// must auto-rebase against the live node under nodeLock and succeed in one shot.
	editChange := &ProtocolChange{
		Action:   "edit",
		BaseHash: strings.Repeat("0", 64),
		Tag:      "anytls-in",
		Listen:   "::",
		Port:     9443,
	}
	editJob := c.SubmitNodeJob("admin", "proto-edit-auto-rebase01", NodeJobInput{
		Kind:            "protocol_change",
		Draft:           staleDraft,
		ExpectedVersion: 0,
		Change:          editChange,
	})
	w.NodeStep()
	if status := c.NodeJob(str(editJob["job_id"])); status["state"] != "completed" {
		t.Fatalf("protocol_change failed to auto-rebase stale base_hash: %+v", status)
	}

	// 4. Submitting config_change with stale base_hash must also auto-rebase and succeed.
	cfgChange := &ConfigChange{
		BaseHash: strings.Repeat("f", 64),
		Section:  "log",
		Content:  M{"level": "info"},
	}
	cfgJob := c.SubmitNodeJob("admin", "cfg-edit-auto-rebase-001", NodeJobInput{
		Kind:            "config_change",
		Draft:           staleDraft,
		ExpectedVersion: 0,
		ConfigChange:    cfgChange,
	})
	w.NodeStep()
	if status := c.NodeJob(str(cfgJob["job_id"])); status["state"] != "completed" {
		t.Fatalf("config_change failed to auto-rebase stale base_hash: %+v", status)
	}
}
