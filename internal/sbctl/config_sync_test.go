package sbctl

import (
	"github.com/pelletier/go-toml/v2"

	"bytes"
	"path/filepath"
	"strings"
	"testing"
)

type configBridge struct {
	a            *Agent
	e            *fakeEngine
	settingsPath string
	lostReply    bool
	beforeAdopt  func()
	alterReceipt func(M)
	adopts       int
	lastError    string
}

func (b *configBridge) Call(_ NodeConnection, body M, _ bool) M {
	switch body["action"] {
	case "protocols":
		config, _ := currentConfig(b.a.Settings)
		if plan := mapping(body["discovery"]); len(plan) > 0 {
			if plan["semantic_hash"] != digest(config) || plan["template_hash"] != b.a.Settings.TemplateHash {
				fail("CONFIG_CHANGED", "stale inventory", 409)
			}
			var tags []string
			decode(canonical(plan["tags"]), &tags)
			for _, tag := range tags {
				in := findInbound(config, tag)
				if !isGrantableInbound(in) {
					continue
				}
				ep := Endpoint{Tag: tag, Server: str(plan["server"]), InboundID: inboundIdentity(b.a.Settings, protocolState(b.a.Settings), in)}
				populateEndpointFromInbound(&ep, in, false)
				if _, ok := credentialEndpoint(b.a.Settings.Endpoints, Credential{Protocol: ep.Protocol, InboundID: ep.InboundID}); !ok {
					b.a.Settings.Endpoints = append(b.a.Settings.Endpoints, ep)
				}
			}
			b.e.s = b.a.Settings
			data, err := toml.Marshal(b.a.Settings)
			check(err)
			atomicWrite(b.settingsPath, data, 0600)
		}
		return object(canonical(catalogFor(b.a.Settings, config, protocolState(b.a.Settings))))
	case "verify_inbounds":
		_, raw := currentConfig(b.a.Settings)
		if len(b.a.Settings.Endpoints) == 0 {
			rt := b.e.Runtime()
			return M{"node_id": b.a.Settings.NodeID, "template_hash": b.a.Settings.TemplateHash, "endpoints": b.a.Settings.Endpoints, "protocol_status": "not_applicable", "probe_verification": M{"status": "not_applicable", "template_hash": b.a.Settings.TemplateHash, "endpoints_hash": digest(normalizeEndpoints(b.a.Settings.Endpoints)), "runtime_epoch": rt.Epoch(), "config_hash": hash(raw), "checked_at": now()}}
		}
		return M{"node_id": b.a.Settings.NodeID, "template_hash": b.a.Settings.TemplateHash, "endpoints": b.a.Settings.Endpoints, "protocol_status": "passed", "probe_verification": verifyManagedEndpoints(b.a.Settings, b.e, hash(raw))}
	case "protocol_change":
		var change ProtocolChange
		decode(canonical(body["change"]), &change)
		maintenance := NodeMaintenance{b.a.Settings, b.settingsPath, func(s NodeSettings) Engine { b.e.s = s; return b.e }}
		result := maintenance.Apply(str(body["request_id"]), &change)
		b.a = NewAgent(updatedMaintenance(maintenance).Settings, b.e)
		return result
	case "submit":
		r := parseRequest(body["request"])
		b.a.Accept(r)
		b.a.ApplyOnce()
		return b.a.Status()
	case "config_snapshot":
		return object(canonical(snapshotConfig(b.a.Settings, b.e)))
	case "adopt_config":
		if b.beforeAdopt != nil {
			f := b.beforeAdopt
			b.beforeAdopt = nil
			f()
		}
		var adoption ConfigAdoption
		decode(canonical(body["adoption"]), &adoption)
		var result M
		if err := Attempt(func() { result = adoptConfig(b.a.Settings, b.settingsPath, b.e, adoption) }); err != nil {
			b.lastError = PublicFault(err).Code + ": " + err.Error()
			panic(err)
		}
		var next NodeSettings
		check(toml.Unmarshal(read(b.settingsPath), &next))
		b.a.Settings = next
		b.e.s = next
		b.adopts++
		if b.alterReceipt != nil {
			b.alterReceipt(result)
			b.alterReceipt = nil
		}
		if b.lostReply {
			b.lostReply = false
			fail("NODE_UNREACHABLE", "simulated lost reply", 503)
		}
		return result
	}
	fail("ACTION_REJECTED", "unknown fake action")
	return nil
}
func syncFixture(t *testing.T) (*Control, *Worker, *configBridge, string) {
	t.Helper()
	c := testControl(t)
	a, e := testAgent(t)
	template := object(read(a.Settings.TemplateFile))
	for _, raw := range array(template["inbounds"]) {
		in := mapping(raw)
		if in["type"] == "anytls" || in["type"] == "tuic" {
			in["listen_port"] = 443
			in["tls"] = M{"enabled": true, "server_name": "example.test", "alpn": []string{"h3"}}
		}
	}
	atomicWrite(a.Settings.TemplateFile, append(canonical(template), '\n'), 0600)
	a.Settings.TemplateHash = hash(read(a.Settings.TemplateFile))
	e.s = a.Settings
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET template_hash=?,image_digest=? WHERE id='node_hk'", a.Settings.TemplateHash, "sha256:"+a.Settings.EngineBuildID)
	})
	markTestEndpointsVerified(c)
	b := &configBridge{a: a, e: e, settingsPath: filepath.Join(t.TempDir(), "node.toml")}
	settings, err := toml.Marshal(a.Settings)
	check(err)
	atomicWrite(b.settingsPath, settings, 0600)
	w := NewWorker(c, b)
	c.CreateUser("admin", "config-sync-fixture-01", CreateUser{DisplayName: "同步用户", GroupIDs: []string{"grp_hk"}}, nil)
	w.Step()
	user := ""
	transaction(c.Settings.ControlDB, false, func(d *DB) { user = str(d.Value("SELECT id FROM users WHERE display_name='同步用户'")) })
	w.SyncConfigSnapshots()
	return c, w, b, user
}
func writeManual(b *configBridge, mutate func(M), restart bool) M {
	config, _ := currentConfig(b.a.Settings)
	mutate(config)
	raw := append(canonical(config), '\n')
	atomicWrite(filepath.Join(b.a.Settings.ConfigDir, "config.json"), raw, 0640)
	if restart {
		b.e.epoch++
		b.e.binding["config_hash"] = hash(raw)
	}
	return config
}
func syncState(c *Control) string {
	s := ""
	transaction(c.Settings.ControlDB, false, func(d *DB) { s = str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id='node_hk'")) })
	return s
}
func credentialRows(c *Control, user string) []M {
	rows := []M{}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rows = d.Rows("SELECT * FROM credentials WHERE user_id=? AND revoked=0 ORDER BY protocol", user)
	})
	return rows
}

func TestConfigSyncWaitsForRestartAndIgnoresFormatting(t *testing.T) {
	t.Parallel()
	c, w, b, _ := syncFixture(t)
	first := snapshotConfig(b.a.Settings, b.e)
	raw := read(filepath.Join(b.a.Settings.ConfigDir, "config.json"))
	atomicWrite(filepath.Join(b.a.Settings.ConfigDir, "config.json"), append([]byte(" \n"), raw...), 0640)
	formatted := snapshotConfig(b.a.Settings, b.e)
	if first.EventSeq != formatted.EventSeq || formatted.External {
		t.Fatal("formatting produced a semantic event")
	}
	changed := writeManual(b, func(config M) { config["log"] = M{"level": "warn"} }, false)
	w.SyncConfigSnapshots()
	if syncState(c) != "pending_restart" || b.adopts != 0 {
		t.Fatal("a live edit was adopted before restart")
	}
	b.e.epoch++
	b.e.binding["config_hash"] = hash(read(filepath.Join(b.a.Settings.ConfigDir, "config.json")))
	w.SyncConfigSnapshots()
	if syncState(c) != "synced" || b.adopts != 1 || digest(object(read(b.a.Settings.TemplateFile))["log"]) != digest(changed["log"]) {
		t.Fatalf("restarted edit was not adopted: %s (%s)", syncState(c), b.lastError)
	}
	w.SyncConfigSnapshots()
	if b.adopts != 1 {
		t.Fatal("duplicate event repeated adoption")
	}
}
func TestConfigSyncUpdatesCredentialsEndpointsSubscriptionsAndTemplate(t *testing.T) {
	t.Parallel()
	c, w, b, user := syncFixture(t)
	old := credentialRows(c, user)
	writeManual(b, func(config M) {
		config["route"] = M{"final": "direct"}
		config["outbounds"] = []M{{"type": "direct", "tag": "direct"}, {"type": "socks", "tag": "secret-out", "server": "example.test", "password": "private-outbound-value"}}
		config["future_option"] = M{"enabled": true}
		any := findInbound(config, "anytls-in")
		any["listen_port"] = 5443
		any["tag"] = "new-any"
		mapping(any["tls"])["server_name"] = "new.example.test"
		for _, raw := range array(any["users"]) {
			if mapping(raw)["name"] == user {
				mapping(raw)["password"] = "manual-any-secret"
			}
		}
		tuic := findInbound(config, "tuic-in")
		for _, raw := range array(tuic["users"]) {
			if mapping(raw)["name"] == user {
				mapping(raw)["password"] = "manual-tuic-secret"
				mapping(raw)["uuid"] = "5fd05b3a-99b6-4ee1-b026-b499dd577d07"
			}
		}
	}, true)
	w.SyncConfigSnapshots()
	if syncState(c) != "synced" {
		t.Fatalf("external config did not synchronize: %s (%s)", syncState(c), b.lastError)
	}
	rows := credentialRows(c, user)
	if len(rows) != 2 {
		t.Fatal("lost active credentials")
	}
	for _, row := range rows {
		secret := mapping(c.Vault.Decrypt(str(row["secret_ciphertext"])))
		if integer(secret["external_sync_seq"]) < 1 || !strings.HasPrefix(str(secret["password"]), "manual-") {
			t.Fatal("external generation missing")
		}
	}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, r := range old {
			if d.One("SELECT 1 FROM revocations WHERE fingerprint=?", r["fingerprint"]) == nil {
				t.Fatal("revocation history lost")
			}
		}
	})
	pub := c.Public.Current()
	if len(pub) != 1 || !bytes.Contains(readDBWithWAL(c.Settings.ControlDB), []byte("v2:")) {
		t.Fatal("subscription or encryption missing")
	}
	for key, rawEntry := range pub {
		body := read(filepath.Join(c.Public.Root, "data", key, str(mapping(rawEntry)["revision"]), "surge.conf"))
		for _, value := range []string{"manual-any-secret", "manual-tuic-secret", "5443", "new.example.test"} {
			if !bytes.Contains(body, []byte(value)) {
				t.Fatal("subscription did not publish the adopted endpoint and secrets")
			}
		}
	}
	for _, value := range []string{"manual-any-secret", "manual-tuic-secret", "private-outbound-value"} {
		if bytes.Contains(readDBWithWAL(c.Settings.ControlDB), []byte(value)) || bytes.Contains(canonical((Views{c.Settings}).Nodes()), []byte(value)) {
			t.Fatal("snapshot secret leaked")
		}
	}
	c.CreateUser("admin", "config-sync-next-user-01", CreateUser{DisplayName: "同步之后", GroupIDs: []string{"grp_hk"}}, nil)
	w.Step()
	active, _ := currentConfig(b.a.Settings)
	if active["future_option"] == nil || findInbound(active, "new-any") == nil || str(mapping(active["route"])["final"]) != "direct" {
		t.Fatal("later authorization overwrote local changes")
	}
}
