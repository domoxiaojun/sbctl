package sbctl

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestV29RoutingHistoryRollbackPreviewAndRuleSetSim(t *testing.T) {
	t.Parallel()
	c := testControl(t)

	// Save custom template v1 and v2
	c.SaveRoutingTemplate(RoutingTemplate{
		ID:          "tpl-custom-v29",
		Name:        "自定义分流 V1",
		Description: "v1",
		Rules: []RoutingTemplateRule{
			{ID: "r1", Name: "OpenAI", Enabled: true, MatchType: "rule_set", Values: []string{"geosite-openai"}, Action: "route", Outbound: "warp-out"},
		},
	}, "adm_test")
	c.SaveRoutingTemplate(RoutingTemplate{
		ID:          "tpl-custom-v29",
		Name:        "自定义分流 V2",
		Description: "v2",
		Rules: []RoutingTemplateRule{
			{ID: "r1", Name: "OpenAI", Enabled: true, MatchType: "rule_set", Values: []string{"geosite-openai"}, Action: "route", Outbound: "warp-out"},
			{ID: "r2", Name: "Block Ads", Enabled: true, MatchType: "rule_set", Values: []string{"geosite-category-ads-all"}, Action: "reject"},
		},
	}, "adm_test")

	hist := c.RoutingTemplateHistory("tpl-custom-v29")
	revs, ok := hist["revisions"].([]RoutingTemplateRevision)
	if !ok || len(revs) < 2 {
		t.Fatalf("expected at least 2 revisions, got %#v", hist)
	}
	v1RevID := revs[len(revs)-1].RevisionID
	rolled := c.RollbackRoutingTemplate("tpl-custom-v29", v1RevID, "adm_test")
	restored, ok := rolled["restored_template"].(RoutingTemplate)
	if !ok || restored.Name != "自定义分流 V1" || len(restored.Rules) != 1 {
		t.Fatalf("unexpected rollback result: %#v", rolled["restored_template"])
	}

	// Bind node & test PreviewRoutingSync
	nid := "node_v29_sim"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)",
			nid, "日本 01", "jp", "Tokyo", "10.0.0.10", "jp.example.com", `{"mode":"agent","host":"10.0.0.10","port":9090}`, `[]`, "h1", "img", now())
		snapCfg := M{
			"outbounds": []any{M{"tag": "direct", "type": "direct"}, M{"tag": "warp-out", "type": "socks"}},
			"route": M{
				"final": "direct",
				"rules": []any{
					M{"rule_set": []string{"geosite-openai"}, "outbound": "warp-out"},
					M{"rule_set": []string{"geoip-private"}, "outbound": "direct"},
				},
			},
		}
		d.Exec("INSERT INTO node_config_snapshots(node_id,event_seq,semantic_hash,runtime_epoch,config_ciphertext,projection_ciphertext,state,checked_at,updated_at) VALUES (?,?,?,?,?,?,?,?,?)",
			nid, 1, "hash_1", "ep1", c.Vault.Encrypt(snapCfg), c.Vault.Encrypt(M{}), "ok", now(), now())
	})

	c.UpdateNodeRoutingBinding(nid, NodeRoutingBindingInput{
		TemplateIDs: []string{"tpl-custom-v29"},
	}, "adm_test")
	preview := c.PreviewRoutingSync(RoutingSyncInput{NodeIDs: []string{nid}})
	plist := preview["previews"].([]M)
	if len(plist) != 1 || str(plist[0]["node_id"]) != nid {
		t.Fatalf("unexpected routing preview: %#v", preview)
	}

	// Offline built-in rule_set simulation
	simAI := c.SimulateNodeRoute(nid, RouteSimulateInput{Domain: "chatgpt.com", Port: 443, Network: "tcp"})
	if !boolean(simAI["matched"]) || str(simAI["outbound"]) != "warp-out" {
		t.Fatalf("expected chatgpt.com to match geosite-openai -> warp-out, got %#v", simAI)
	}
	simPriv := c.SimulateNodeRoute(nid, RouteSimulateInput{IP: "192.168.1.50", Port: 80, Network: "tcp"})
	if !boolean(simPriv["matched"]) || str(simPriv["outbound"]) != "direct" {
		t.Fatalf("expected 192.168.1.50 to match geoip-private -> direct, got %#v", simPriv)
	}
}

func TestV29UserOnlineIPLimitAndDisable(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	uid := "usr_iplimit_01"
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES (?,?,?,?,?,?)",
			uid, "并发测试用户", "", "active", 1, now())
		d.Exec("INSERT INTO user_management(user_id,version,max_online_ips,ip_limit_action) VALUES (?,1,2,'disable')", uid)
		d.Exec("INSERT INTO subscriptions VALUES (?,?,?,?,?,0)",
			uid, hash([]byte("tok_ip_limit")), c.Vault.Encrypt("tok_ip_limit"), 1, "active")
	})

	// Seed fresh active connections from 3 distinct IPs across 2 nodes in traffic.db
	Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.Initialize()
	tsNow := now()
	transaction(c.Settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT OR REPLACE INTO connections(node_id,connection_id,user_id,source,source_ip,destination,started_at,closed_at,observed_at) VALUES (?,?,?,?,?,?,?,?,?)",
			"node_a", "c1", uid, "203.0.113.10:51234", "203.0.113.10", "example.com:443", tsNow, "", tsNow)
		d.Exec("INSERT OR REPLACE INTO connections(node_id,connection_id,user_id,source,source_ip,destination,started_at,closed_at,observed_at) VALUES (?,?,?,?,?,?,?,?,?)",
			"node_a", "c2", uid, "203.0.113.11:51235", "203.0.113.11", "example.com:443", tsNow, "", tsNow)
		d.Exec("INSERT OR REPLACE INTO connections(node_id,connection_id,user_id,source,source_ip,destination,started_at,closed_at,observed_at) VALUES (?,?,?,?,?,?,?,?,?)",
			"node_b", "c3", uid, "203.0.113.12:51236", "203.0.113.12", "example.com:443", tsNow, "", tsNow)
	})

	online := ActiveUserOnlineIPs(c.Settings)
	if len(online[uid]) != 3 {
		t.Fatalf("expected 3 unique online IPs, got %#v", online[uid])
	}

	reconcileUserOnlineIPLimits(c)

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		status := str(d.Value("SELECT status FROM users WHERE id=?", uid))
		if status != "disabled" {
			t.Fatalf("expected user auto-disabled on IP breach, got status=%s", status)
		}
		al := d.One("SELECT state,title FROM alerts WHERE dedupe_key=?", "user-ip-limit:"+uid)
		if al == nil || str(al["state"]) != "open" {
			t.Fatalf("expected open ip-limit alert, got %#v", al)
		}
	})
}

func TestV29RemoteBackupWebDAVListAndPull(t *testing.T) {
	t.Parallel()
	c := testControl(t)

	// Build a valid tar.gz snapshot archive in memory
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	manifest := []byte(`{"snapshot":"sbctl-20261230T000000Z","created_at":"2026-12-30T00:00:00Z"}`)
	_ = tw.WriteHeader(&tar.Header{Name: "sbctl-20261230T000000Z/manifest.json", Mode: 0600, Size: int64(len(manifest))})
	_, _ = tw.Write(manifest)
	_ = tw.Close()
	_ = gz.Close()
	archiveBytes := buf.Bytes()

	davSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "PROPFIND":
			w.Header().Set("Content-Type", "application/xml")
			w.WriteHeader(207)
			_, _ = w.Write([]byte(`<?xml version="1.0" encoding="utf-8"?>
<D:multistatus xmlns:D="DAV:">
  <D:response>
    <D:href>/backups/sbctl-20261230T000000Z.tar.gz</D:href>
    <D:propstat><D:prop>
      <D:getcontentlength>1234</D:getcontentlength>
      <D:getlastmodified>Tue, 30 Dec 2026 00:00:00 GMT</D:getlastmodified>
    </D:prop></D:propstat>
  </D:response>
</D:multistatus>`))
		case http.MethodGet:
			if strings.HasSuffix(r.URL.Path, "sbctl-20261230T000000Z.tar.gz") {
				w.WriteHeader(200)
				_, _ = w.Write(archiveBytes)
				return
			}
			w.WriteHeader(404)
		default:
			w.WriteHeader(405)
		}
	}))
	defer davSrv.Close()
	c.alertWebhookTransport = davSrv.Client().Transport
	c.Settings.BackupDir = filepath.Join(t.TempDir(), "backups")

	// Configure WebDAV remote backup pointing to httptest server
	cfg := storedRemoteBackupConfig{
		Enabled:        true,
		Provider:       "webdav",
		WebDAVURL:      davSrv.URL + "/backups/",
		WebDAVUsername: "u",
		WebDAVPassword: "p",
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		putMeta(d, remoteBackupConfigMetaKey, "enc:"+c.Vault.Encrypt(cfg))
	})

	list := c.ListRemoteBackupSnapshots()
	items, ok := list["items"].([]RemoteBackupSnapshotItem)
	if !ok || len(items) != 1 || items[0].FileName != "sbctl-20261230T000000Z.tar.gz" {
		t.Fatalf("unexpected WebDAV snapshot list: %#v", list)
	}

	pulled := c.PullRemoteBackupSnapshot("adm_test", "pull-k1", RemoteBackupPullInput{
		FileName: "sbctl-20261230T000000Z.tar.gz",
		Verify:   false,
	})
	if !boolean(pulled["pulled"]) || str(pulled["snapshot"]) != "sbctl-20261230T000000Z" {
		t.Fatalf("unexpected pull result: %#v", pulled)
	}
	if _, err := os.Stat(filepath.Join(c.Settings.BackupDir, "sbctl-20261230T000000Z", "manifest.json")); err != nil {
		t.Fatalf("expected pulled manifest.json on disk: %v", err)
	}
}

func TestV29DiscoveryExportRetiredWithoutTailscale(t *testing.T) {
	t.Parallel()
	out := filepath.Join(t.TempDir(), "discovery.json")
	DiscoveryExport(out)
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatalf("DiscoveryExport failed: %v", err)
	}
	obj := object(raw)
	if str(obj["state"]) != "retired" {
		t.Fatalf("expected state=retired, got %#v", obj)
	}
}
