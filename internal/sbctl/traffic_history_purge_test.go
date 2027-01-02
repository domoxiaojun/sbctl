package sbctl

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"sbctl/contracts"
)

func makeTestPurgeSnapshot(nodeID, ledgerID string, seq int64, startedAt, sampledAt string, upIn, downIn, retiredUp, userUp, userDown string) Snapshot {
	inbounds := []LedgerInbound{
		{Tag: "ss-in", InboundID: "inb_ss", Protocol: "shadowsocks", Port: 8388, Active: true, Upload: upIn, Download: downIn, StartedAt: startedAt},
		{Tag: "old-in", InboundID: "inb_old", Protocol: "vless", Port: 443, Active: false, Upload: retiredUp, Download: "0", StartedAt: startedAt},
	}
	outbounds := []LedgerOutbound{
		{Tag: "direct", Active: true, Upload: upIn, Download: downIn, StartedAt: startedAt},
	}
	localUsers := []LedgerLocalUser{
		{Name: "alice", Active: true, Upload: upIn, Download: downIn, StartedAt: startedAt},
	}
	managedUsers := []LedgerLocalUser{
		{Name: "usr_alice", Active: true, Upload: userUp, Download: userDown, StartedAt: startedAt},
	}
	s := Snapshot{
		SchemaVersion: 1,
		NodeID:        nodeID,
		LedgerID:      ledgerID,
		Seq:           seq,
		StartedAt:     startedAt,
		SampledAt:     &sampledAt,
		TotalInbounds: 1,
		Quality:       DataQuality{Integrity: "ok"},
		Inbounds:      inbounds,
		Outbounds:     outbounds,
		LocalUsers:    localUsers,
		ManagedUsers:  managedUsers,
	}
	s.Seal()
	return s
}

func TestTrafficHistorySummaryAndPurge(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(dir) })
	tr := Traffic{
		Path:   filepath.Join(dir, "traffic.db"),
		Export: filepath.Join(dir, "telemetry.json"),
	}
	tr.Initialize()

	nowT := time.Now().UTC().Truncate(time.Second)
	oldT := nowT.AddDate(0, 0, -10)
	recentT := nowT.Add(-2 * time.Hour)
	cutoffDay := nowT.In(trafficZone).AddDate(0, 0, -3).Format(time.DateOnly)
	oldDay := oldT.In(trafficZone).Format(time.DateOnly)
	recentDay := recentT.In(trafficZone).Format(time.DateOnly)
	oldHour := oldT.UTC().Format(hourKey)
	recentHour := recentT.UTC().Format(hourKey)

	transaction(tr.Path, true, func(d *DB) {
		storeTrafficConnections(d, "node_a", []TrafficConnection{
			{ID: "c_old", StartedAt: oldT.Format(time.RFC3339Nano), Domain: "old.example", Destination: "1.1.1.1:443", Inbound: "ss-in", InboundType: "shadowsocks", Outbound: "direct", OutboundType: "direct", Network: "tcp", Upload: "100", Download: "200"},
			{ID: "c_new", StartedAt: recentT.Format(time.RFC3339Nano), Domain: "new.example", Destination: "1.1.1.1:443", Inbound: "ss-in", InboundType: "shadowsocks", Outbound: "direct", OutboundType: "direct", Network: "tcp", Upload: "300", Download: "400"},
		})
		d.Exec("INSERT INTO connection_cursors(node_id,ledger_id,seq,history_gap) VALUES ('node_a','ledger_1',99,0)")
		d.Exec("INSERT INTO history_nodes VALUES ('node_a',?)", oldT.Format(time.RFC3339))
		d.Exec("INSERT INTO history_days(node_id,day,document,dirty) VALUES ('node_a',?,'{}',0)", oldDay)
		d.Exec("INSERT INTO history_days(node_id,day,document,dirty) VALUES ('node_a',?,'{}',0)", recentDay)
		d.Exec("INSERT INTO history_hours(node_id,hour,document,dirty) VALUES ('node_a',?,'{}',0)", oldHour)
		d.Exec("INSERT INTO history_hours(node_id,hour,document,dirty) VALUES ('node_a',?,'{}',0)", recentHour)
		d.Exec("INSERT INTO managed_usage_days VALUES (?,'node_a','usr_alice','10','20')", oldDay)
		d.Exec("INSERT INTO managed_usage_days VALUES (?,'node_a','usr_alice','30','40')", recentDay)
		d.Exec("INSERT INTO live_minutes VALUES ('node_a',?,?,1,0,10,20,1,10,20)", oldT.Truncate(time.Minute).Unix(), oldT.UnixNano())
		d.Exec("INSERT INTO live_minutes VALUES ('node_a',?,?,1,0,30,40,1,30,40)", recentT.Truncate(time.Minute).Unix(), recentT.UnixNano())
		d.Exec("INSERT INTO host_interface_days VALUES ('node_a','eth0',?,'100','200',1000,'0','0',1000,1,0)", oldDay)
	})
	atomicWrite(historyPath(tr.Export, "node_a", oldDay), []byte(`{"from":"2020-01-01T00:00:00Z"}`), 0644)
	atomicWrite(historyPath(tr.Export, "node_a", recentDay), []byte(`{"from":"2026-12-30T00:00:00Z"}`), 0644)

	summaryAll := tr.HistorySummary("node_a", "")
	if integer(summaryAll["connections_count"]) != 2 || integer(summaryAll["history_days_count"]) != 2 || integer(summaryAll["live_minutes_count"]) != 2 {
		t.Fatalf("unexpected summaryAll: %v", summaryAll)
	}
	summaryBefore := tr.HistorySummary("node_a", cutoffDay)
	if integer(summaryBefore["connections_count"]) != 1 || integer(summaryBefore["history_days_count"]) != 1 || integer(summaryBefore["live_minutes_count"]) != 1 {
		t.Fatalf("unexpected summaryBefore: %v", summaryBefore)
	}

	res := tr.PurgeHistory(TrafficHistoryPurgeInput{
		Scopes: []string{"connections", "trends", "live_minutes"},
		Before: cutoffDay,
		Node:   "node_a",
	})
	if integer(res["deleted_connections"]) != 1 || integer(res["deleted_history_days"]) != 1 || integer(res["deleted_history_hours"]) != 1 || integer(res["deleted_live_minutes"]) != 1 {
		t.Fatalf("unexpected purge result: %v", res)
	}

	// Verify cursor and host_interface_days are preserved, old export removed, recent kept.
	readTrafficDB(tr.Path, func(d *DB) {
		if integer(d.Value("SELECT seq FROM connection_cursors WHERE node_id='node_a'")) != 99 {
			t.Fatal("connection_cursors was unexpectedly modified")
		}
		if integer(d.Value("SELECT count(*) FROM connections")) != 1 {
			t.Fatal("recent connection should remain")
		}
		if integer(d.Value("SELECT count(*) FROM host_interface_days")) != 1 {
			t.Fatal("host_interface_days should not be deleted by trend purge")
		}
	})
	if _, err := os.Stat(historyPath(tr.Export, "node_a", oldDay)); !os.IsNotExist(err) {
		t.Fatalf("expected old history export file to be deleted, err=%v", err)
	}
	if _, err := os.Stat(historyPath(tr.Export, "node_a", recentDay)); err != nil {
		t.Fatalf("expected recent history export file to remain, err=%v", err)
	}
}

func TestTrafficHistoryPurgeCumulativeResetPreservesSyncAndQuotas(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(dir) })
	settings := Settings{
		ControlDB:       filepath.Join(dir, "control.db"),
		TrafficDB:       filepath.Join(dir, "traffic.db"),
		TrafficSnapshot: filepath.Join(dir, "telemetry.json"),
		StaleSeconds:    120,
	}
	ctrl := &Control{Settings: settings}
	initializeDB(settings.ControlDB, "control", true, nil)
	tr := Traffic{Path: settings.TrafficDB, Export: settings.TrafficSnapshot}
	tr.Initialize()

	nowT := time.Now().UTC().Truncate(time.Second)
	started := nowT.Add(-2 * time.Hour).Format(time.RFC3339)
	t1 := nowT.Add(-10 * time.Minute).Format(time.RFC3339)
	t2 := nowT.Add(-1 * time.Minute).Format(time.RFC3339)

	transaction(settings.ControlDB, true, func(d *DB) {
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled) VALUES ('node_hk','HK-1','hk','Hong Kong','127.0.0.1','hk.example','{}','[]','th','img',1,1,?,1)", started)
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES ('usr_alice','Alice','','active',1,?)", started)
		d.Exec("INSERT INTO subscriptions(user_id,token_hash,token_ciphertext,generation,state,publish_revision) VALUES ('usr_alice','h','c',1,'active',1)")
	})

	snap1 := makeTestPurgeSnapshot("node_hk", "ledger_hk_1", 1, started, t1, "1000", "2000", "500", "1000", "2000")
	tr.Ingest("node_hk", snap1)

	views := Views{Settings: settings}
	beforeReport := views.TrafficReport(url.Values{})
	beforeNodes := array(beforeReport["nodes"])
	if len(beforeNodes) != 1 || str(mapping(beforeNodes[0])["inbound_upload_bytes"]) != "1500" || str(mapping(beforeNodes[0])["inbound_download_bytes"]) != "2000" {
		t.Fatalf("unexpected before report: %v", beforeNodes)
	}

	// Execute cumulative reset via Control with idempotency.
	purgeRes := ctrl.PurgeTrafficHistory("admin_1", "idem-purge-history-0001", TrafficHistoryPurgeInput{
		Scopes: []string{"cumulative"},
		Node:   "node_hk",
	})
	if integer(purgeRes["reset_ledger_nodes"]) != 1 {
		t.Fatalf("expected 1 reset ledger node, got %v", purgeRes)
	}
	// Idempotent replay should return identical result.
	replayed := ctrl.PurgeTrafficHistory("admin_1", "idem-purge-history-0001", TrafficHistoryPurgeInput{
		Scopes: []string{"cumulative"},
		Node:   "node_hk",
	})
	if str(replayed["purged_at"]) != str(purgeRes["purged_at"]) {
		t.Fatalf("expected idempotent replay, got %v vs %v", replayed, purgeRes)
	}

	// Cumulative TrafficReport should now show 0 and hide retired zeroed inbound.
	zeroReport := views.TrafficReport(url.Values{})
	zeroNode := mapping(array(zeroReport["nodes"])[0])
	if str(zeroNode["inbound_upload_bytes"]) != "0" || str(zeroNode["inbound_download_bytes"]) != "0" {
		t.Fatalf("expected zeroed inbound totals after reset, got %v", zeroNode)
	}
	if len(array(zeroNode["inbounds"])) != 1 {
		t.Fatalf("expected retired zeroed inbound to be hidden, got %v", zeroNode["inbounds"])
	}
	zeroManaged := views.ManagedUserTraffic(url.Values{})
	if len(array(zeroManaged["rows"])) != 0 {
		t.Fatalf("expected managed user cumulative rows to be 0 after reset, got %v", zeroManaged["rows"])
	}

	// Quota raw totals must remain intact!
	rawQuotas, err := loadManagedUserTotals(settings.TrafficDB)
	if err != nil {
		t.Fatal(err)
	}
	if rawQuotas["usr_alice"].Upload.String() != "1000" || rawQuotas["usr_alice"].Download.String() != "2000" {
		t.Fatalf("quota totals should not be affected by cumulative reset: %v", rawQuotas["usr_alice"])
	}

	// Next Agent snapshot should ingest cleanly without regression error and report delta from reset baseline.
	snap2 := makeTestPurgeSnapshot("node_hk", "ledger_hk_1", 2, started, t2, "1250", "2600", "500", "1250", "2600")
	tr.Ingest("node_hk", snap2)

	afterReport := views.TrafficReport(url.Values{})
	afterNode := mapping(array(afterReport["nodes"])[0])
	if str(afterNode["inbound_upload_bytes"]) != "250" || str(afterNode["inbound_download_bytes"]) != "600" {
		t.Fatalf("expected delta totals (250/600) after next snapshot, got %v/%v", afterNode["inbound_upload_bytes"], afterNode["inbound_download_bytes"])
	}
	afterManaged := views.ManagedUserTraffic(url.Values{})
	mRows := array(afterManaged["rows"])
	if len(mRows) != 1 || str(mapping(mRows[0])["upload_bytes"]) != "250" || str(mapping(mRows[0])["download_bytes"]) != "600" {
		t.Fatalf("expected managed user delta (250/600), got %v", mRows)
	}

	// Validate summary and purge payloads against OpenAPI contract schemas.
	compiler := jsonschema.NewCompiler()
	check(compiler.AddResource("https://schema.sbctl.test/openapi.json", object(contracts.OpenAPI)))
	validate := func(openapiPath, method string, payload M) {
		t.Helper()
		ptr := "https://schema.sbctl.test/openapi.json#/paths/" + strings.ReplaceAll(openapiPath, "/", "~1") + "/" + method + "/responses/200/content/application~1json/schema"
		sch, err := compiler.Compile(ptr)
		if err != nil {
			t.Fatalf("compile %s: %v", ptr, err)
		}
		var doc any
		if err := json.Unmarshal(canonical(payload), &doc); err != nil {
			t.Fatalf("unmarshal payload: %v", err)
		}
		if err := sch.Validate(doc); err != nil {
			t.Fatalf("schema mismatch for %s %s: %v", method, openapiPath, err)
		}
	}
	validate("/api/v1/traffic/history/summary", "get", ctrl.TrafficHistorySummary(url.Values{}))
	validate("/api/v1/traffic/history/purge", "post", purgeRes)
}

func TestMultiNodeAndSingleUserTrafficFiltering(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(dir) })
	settings := Settings{
		ControlDB:       filepath.Join(dir, "control.db"),
		TrafficDB:       filepath.Join(dir, "traffic.db"),
		TrafficSnapshot: filepath.Join(dir, "telemetry.json"),
		StaleSeconds:    120,
	}
	initializeDB(settings.ControlDB, "control", true, nil)
	tr := Traffic{Path: settings.TrafficDB, Export: settings.TrafficSnapshot}
	tr.Initialize()

	nowT := time.Now().UTC().Truncate(time.Second)
	started := nowT.Add(-2 * time.Hour).Format(time.RFC3339)
	t1 := nowT.Add(-5 * time.Minute).Format(time.RFC3339)
	today := nowT.In(trafficZone).Format(time.DateOnly)

	transaction(settings.ControlDB, true, func(d *DB) {
		for _, n := range []string{"node_a", "node_b", "node_c"} {
			d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,revision,applied_revision,created_at,enabled) VALUES (?,?, 'hk','HK','127.0.0.1','hk.example','{}','[]','th','img',1,1,?,1)", n, n, started)
		}
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES ('usr_alice','Alice','','active',1,?)", started)
		d.Exec("INSERT INTO subscriptions(user_id,token_hash,token_ciphertext,generation,state,publish_revision) VALUES ('usr_alice','ha','ca',1,'active',1)")
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES ('usr_bob','Bob','','active',1,?)", started)
		d.Exec("INSERT INTO subscriptions(user_id,token_hash,token_ciphertext,generation,state,publish_revision) VALUES ('usr_bob','hb','cb',1,'active',1)")
	})

	tr.Ingest("node_a", makeTestPurgeSnapshot("node_a", "led_a", 1, started, t1, "100", "200", "0", "100", "200"))
	tr.Ingest("node_b", makeTestPurgeSnapshot("node_b", "led_b", 1, started, t1, "300", "400", "0", "300", "400"))
	tr.Ingest("node_c", makeTestPurgeSnapshot("node_c", "led_c", 1, started, t1, "500", "600", "0", "500", "600"))

	transaction(settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT INTO managed_usage_days VALUES (?,'node_a','usr_alice','100','200')", today)
		d.Exec("INSERT INTO managed_usage_days VALUES (?,'node_b','usr_alice','300','400')", today)
		d.Exec("INSERT INTO managed_usage_days VALUES (?,'node_c','usr_alice','500','600')", today)
		storeTrafficConnections(d, "node_a", []TrafficConnection{
			{ID: "ca1", User: "usr_alice", StartedAt: t1, Domain: "a.example", Destination: "1.1.1.1:443", Inbound: "ss-in", InboundType: "shadowsocks", Outbound: "direct", OutboundType: "direct", Network: "tcp", Upload: "10", Download: "20"},
			{ID: "ca2", User: "usr_bob", StartedAt: t1, Domain: "bob.example", Destination: "1.1.1.1:443", Inbound: "ss-in", InboundType: "shadowsocks", Outbound: "direct", OutboundType: "direct", Network: "tcp", Upload: "99", Download: "99"},
		})
		storeTrafficConnections(d, "node_b", []TrafficConnection{
			{ID: "cb1", User: "usr_alice", StartedAt: t1, Domain: "b.example", Destination: "1.1.1.1:443", Inbound: "ss-in", InboundType: "shadowsocks", Outbound: "direct", OutboundType: "direct", Network: "tcp", Upload: "30", Download: "40"},
		})
		storeTrafficConnections(d, "node_c", []TrafficConnection{
			{ID: "cc1", User: "usr_alice", StartedAt: t1, Domain: "c.example", Destination: "1.1.1.1:443", Inbound: "ss-in", InboundType: "shadowsocks", Outbound: "direct", OutboundType: "direct", Network: "tcp", Upload: "50", Download: "60"},
		})
	})

	views := Views{Settings: settings}

	// 1. TrafficReport multi-node filter (node_a + node_b)
	rep := views.TrafficReport(url.Values{"node": {"node_a,node_b"}})
	if len(array(rep["nodes"])) != 2 {
		t.Fatalf("expected 2 nodes in multi-node TrafficReport, got %d", len(array(rep["nodes"])))
	}

	// 2. ManagedUserTraffic multi-node filter
	mRep := views.ManagedUserTraffic(url.Values{"nodes": {"node_a,node_c"}})
	mRows := array(mRep["rows"])
	if len(mRows) != 1 || str(mapping(mRows[0])["upload_bytes"]) != "600" || str(mapping(mRows[0])["download_bytes"]) != "800" {
		t.Fatalf("unexpected ManagedUserTraffic multi-node result: %v", mRows)
	}

	// 3. UserTrafficDetail full subscription vs multi-node with from/to
	uAll := views.UserTrafficDetail("usr_alice", url.Values{"from": {today}, "to": {today}})
	if str(mapping(uAll["summary"])["upload_bytes"]) != "900" || str(mapping(uAll["summary"])["download_bytes"]) != "1200" || integer(mapping(uAll["summary"])["connection_count"]) != 3 {
		t.Fatalf("unexpected full-subscription UserTrafficDetail: %v", uAll["summary"])
	}
	uSubset := views.UserTrafficDetail("usr_alice", url.Values{"nodes": {"node_a,node_b"}, "from": {today}, "to": {today}})
	if str(mapping(uSubset["summary"])["upload_bytes"]) != "400" || str(mapping(uSubset["summary"])["download_bytes"]) != "600" || integer(mapping(uSubset["summary"])["connection_count"]) != 2 {
		t.Fatalf("unexpected multi-node UserTrafficDetail: %v", uSubset["summary"])
	}

	// 4. TrafficConnections multi-node + user_id filter
	connRep := views.TrafficConnections(url.Values{"node": {"node_a,node_b"}, "user_id": {"usr_alice"}})
	if integer(connRep["total"]) != 2 || str(connRep["upload_bytes"]) != "40" || str(connRep["download_bytes"]) != "60" {
		t.Fatalf("unexpected multi-node + user_id TrafficConnections: total=%v up=%v down=%v", connRep["total"], connRep["upload_bytes"], connRep["download_bytes"])
	}
}
