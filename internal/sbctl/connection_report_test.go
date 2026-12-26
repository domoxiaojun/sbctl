package sbctl

import (
	"math"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestConnectionReportExactFiltersTrendAndLateReplay(t *testing.T) {
	t.Parallel()
	tr := Traffic{Path: filepath.Join(t.TempDir(), "traffic.db")}
	tr.Initialize()
	view := Views{Settings{TrafficDB: tr.Path}}
	now := time.Now().UTC()
	past := now.Truncate(24 * time.Hour).Add(-25 * time.Hour)
	add := func(node string, c TrafficConnection) {
		transaction(tr.Path, true, func(d *DB) { storeTrafficConnections(d, node, []TrafficConnection{c}) })
	}
	base := TrafficConnection{ID: "both_days", StartedAt: past.Format(time.RFC3339Nano), ClosedAt: past.Add(time.Minute).Format(time.RFC3339Nano), Destination: "[::ffff:192.0.2.8]:443", RequestedDestination: "test.example:443", DomainSource: "requested", Domain: "test.example", Source: "192.0.2.1:2414", Network: "tcp", InboundType: "anytls", Inbound: "primary", Outbound: "direct", OutboundType: "direct", Upload: "9", Download: "7"}
	add("one", base)
	hot := base
	hot.ID = "current"
	hot.StartedAt = now.Format(time.RFC3339Nano)
	hot.ClosedAt = ""
	hot.Upload = "10"
	add("one", hot)
	similar := base
	similar.ID = "extra"
	similar.Domain = "cdn.test.example"
	similar.Destination = "only-name.invalid:8443"
	similar.Download = "300"
	similar.Network = "udp"
	similar.DomainSource = ""
	similar.RequestedDestination = ""
	add("two", similar)
	query := url.Values{"from": {past.In(trafficZone).Format(time.DateOnly)}, "to": {now.In(trafficZone).Format(time.DateOnly)}, "sort": {"upload"}, "order": {"asc"}, "rank_by": {"upload"}, "summary_by": {"domains,destination_ips,destination_ports,inbounds,protocols,networks,nodes"}, "page_size": {"1"}, "page": {"2"}, "match": {"exact"}, "domain": {"test.example"}, "destination_ip": {"::ffff:c000:208"}, "destination_port": {"443"}, "inbound": {"primary"}, "protocol": {"anytls"}, "network": {"tcp"}, "outbound": {"direct"}, "outbound_type": {"direct"}, "source": {"192.0.2.1:2414"}, "trend_by": {"hour"}}
	out := view.TrafficConnections(query)
	first := mapping(array(out["items"])[0])
	if out["total"] != int64(2) || out["upload_bytes"] != "19" || out["download_bytes"] != "14" || first["connection_id"] != "current" || first["destination_ip"] != "192.0.2.8" || integer(first["destination_port"]) != 443 || first["requested_destination"] != "test.example:443" || first["domain_source"] != "requested" {
		t.Fatal(out)
	}
	trend := array(out["trend"])
	if len(trend) != 2 || mapping(trend[0])["timestamp"] != past.In(trafficZone).Truncate(time.Hour).Format(time.RFC3339) || mapping(trend[1])["upload_bytes"] != "10" {
		t.Fatal(trend)
	}
	for _, dim := range []string{"domains", "destination_ips", "destination_ports", "inbounds", "protocols", "networks", "nodes"} {
		items := array(mapping(out["summary"])[dim])
		if len(items) != 1 || mapping(items[0])["upload_bytes"] != "19" {
			t.Fatalf("%s: %v", dim, items)
		}
	}
	previous := base
	base.Upload = "29"
	add("one", base)
	add("one", previous)
	refreshed := view.TrafficConnections(query)
	if refreshed["upload_bytes"] != "39" || refreshed["total"] != int64(2) {
		t.Fatalf("late correction lost or replay doubled: %v", refreshed)
	}
	for _, field := range []string{"source", "destination_ip", "destination_port", "network", "match", "page"} {
		query.Del(field)
	}
	query.Set("page_size", "10")
	query.Set("trend_by", "day")
	out = view.TrafficConnections(query)
	if out["total"] != int64(3) || len(array(out["trend"])) != 2 {
		t.Fatal(out)
	}
	for _, item := range array(out["items"]) {
		r := mapping(item)
		if r["connection_id"] == "extra" && (r["destination_ip"] != nil || integer(r["destination_port"]) != 8443 || r["domain_source"] != nil) {
			t.Fatal("unknown IP/source inferred:", r)
		}
	}
}

func TestConnectionReportMigrationAndLargeCounterOrder(t *testing.T) {
	t.Parallel()
	tr := Traffic{Path: filepath.Join(t.TempDir(), "traffic.db")}
	tr.Initialize()
	now := time.Now().UTC()
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("DROP TRIGGER connection_revision_update")
		for _, index := range []string{"traffic_connections_ip_time", "traffic_connections_port_time"} {
			d.Exec("DROP INDEX " + index)
		}
		for _, col := range []string{"destination_ip", "destination_port", "requested_destination", "domain_source"} {
			d.Exec("ALTER TABLE connections DROP COLUMN " + col)
		}
		for id, dst := range []string{"[2001:db8::42]:8443", "name.example:443", "192.0.2.1"} {
			d.Exec("INSERT INTO connections(node_id,connection_id,destination,upload,download,started_at,observed_at) VALUES('node_hk',?,?,?,?,?,?)", strconv.Itoa(id), dst, int64(math.MaxInt64), int64(3-id), connectionTime(now), connectionTime(now))
		}
	})
	tr.Initialize()
	tr.Initialize()
	q := url.Values{"sort": {"bytes"}, "order": {"asc"}, "rank_by": {"download"}, "summary_by": {"destination_ips,destination_ports"}}
	out := (Views{Settings{TrafficDB: tr.Path}}).TrafficConnections(q)
	rows := array(out["items"])
	if out["upload_bytes"] != "27670116110564327421" || out["download_bytes"] != "6" || len(rows) != 3 || mapping(rows[0])["connection_id"] != "2" || mapping(rows[0])["destination_port"] != nil || mapping(rows[1])["destination_ip"] != nil || mapping(rows[2])["destination_ip"] != "2001:db8::42" {
		t.Fatal(out)
	}
	for _, bad := range []url.Values{{"sort": {"unknown"}}, {"rank_by": {"bogus"}}, {"destination_port": {"0"}}, {"destination_ip": {"www.example"}}, {"network": {"bad"}}, {"summary_by": {"inbounds,unknown"}}} {
		expectFault(t, "INVALID_REQUEST", func() { (Views{Settings{TrafficDB: tr.Path}}).TrafficConnections(bad) })
	}
}

func TestConnectionRetentionCoversInactiveNodesCachedResultsAndReplay(t *testing.T) {
	t.Parallel()
	tr := Traffic{Path: filepath.Join(t.TempDir(), "traffic.db")}
	tr.Initialize()
	now := time.Now().UTC()
	settings := DefaultSettings()
	settings.TrafficDB = tr.Path
	v := Views{settings}
	old := now.AddDate(0, 0, -5)
	fresh := now.Add(-10 * time.Minute)
	expired := TrafficConnection{ID: "expired", Destination: "old.example:443", Domain: "old.example", Upload: "20", Download: "30", StartedAt: connectionTime(old)}
	keep := TrafficConnection{ID: "keep", Domain: "keep.example", Upload: "10", Download: "20", StartedAt: connectionTime(fresh)}
	transaction(tr.Path, true, func(d *DB) {
		storeTrafficConnections(d, "quiet_node", []TrafficConnection{expired, keep})
		d.Exec("INSERT INTO history_days VALUES('quiet_node',?,'{}',0)", old.Format(time.DateOnly))
		recordLiveMinute(d, "quiet_node", &liveSample{SampledAt: fresh, RateValid: true, UploadBps: 17}, now)
	})
	query := url.Values{"from": {old.In(trafficZone).Format(time.DateOnly)}, "to": {now.In(trafficZone).Format(time.DateOnly)}, "trend_by": {"day"}}
	if out := v.TrafficConnections(query); out["total"] != int64(2) || out["retention_days"] != 90 {
		t.Fatal(out)
	}
	tr.setConnectionRetention(2)
	v.Settings.ConnectionRetentionDays = 2
	if out := v.TrafficConnections(query); out["total"] != int64(1) || out["retention_days"] != 2 || out["upload_bytes"] != "10" || len(array(mapping(out["summary"])["domains"])) != 1 {
		t.Fatal("expired rows surfaced before pruning", out)
	}
	tr.pruneConnectionHistory(2, now)
	transaction(tr.Path, true, func(d *DB) {
		storeTrafficConnections(d, "quiet_node", []TrafficConnection{expired})
		if d.Value("SELECT count(*) FROM connections") != int64(1) || d.Value("SELECT count(*) FROM connections WHERE connection_id='expired'") != int64(0) {
			t.Fatal("expired detail survived maintenance or replay")
		}
		if d.Value("SELECT count(*) FROM history_days") != int64(1) || d.Value("SELECT upload_peak FROM live_minutes") != int64(17) {
			t.Fatal("connection retention touched independent traffic history")
		}
	})
	query.Set("to", old.In(trafficZone).Format(time.DateOnly))
	out := v.TrafficConnections(query)
	if out["total"] != int64(0) || len(array(out["items"])) != 0 || len(array(out["trend"])) != 0 {
		t.Fatalf("fully expired range: %v", out)
	}
}

func TestConnectionProjectionKeepsReplayDigestWithoutArchivedDetail(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	tr := Traffic{Path: filepath.Join(dir, "traffic.db"), Export: filepath.Join(dir, "traffic.json")}
	tr.Initialize()
	s := historySnapshot(1, now(), "123", "456")
	s.Connections = []TrafficConnection{{ID: "test_conn", Domain: "legacy-private.example", StartedAt: now(), Upload: "1", Download: "2"}}
	s.Seal()
	tr.Ingest(s.NodeID, s)
	if tr.Ingest(s.NodeID, s) {
		t.Fatal("same raw snapshot was treated as new")
	}
	transaction(tr.Path, true, func(d *DB) {
		r := d.One("SELECT checksum,document FROM snapshots WHERE node_id=?", s.NodeID)
		var projected Snapshot
		decode([]byte(str(r["document"])), &projected)
		projected.Verify()
		if projected.Connections != nil || r["checksum"] != s.Checksum || projected.Inbounds[0].Upload != "123" {
			t.Fatal("missing source integrity or retained detail")
		}
		d.Exec("UPDATE snapshots SET document=? WHERE node_id=?", string(canonical(s)), s.NodeID)
		d.Exec("INSERT INTO ledger_replacements(node_id,ledger_id,replaced_by,document,registered_at) VALUES(?,?,?,?,?)", s.NodeID, "ledger_old", s.LedgerID, string(canonical(s)), now())
		d.Exec("DELETE FROM meta WHERE key='connection-detail-projection'")
	})
	tr.Initialize()
	tr.WriteExport()
	if strings.Contains(string(read(tr.Export)), "legacy-private.example") {
		t.Fatal("legacy connection persisted in a telemetry export")
	}
	history := tr.LedgerHistory(s.NodeID)
	if len(history) != 1 || history[0]["source_checksum"] != s.Checksum || mapping(history[0]["last_snapshot"])["connections"] != nil {
		t.Fatal("retired snapshot still contains connection details")
	}
	s.Connections[0].Domain = "changed.example"
	s.Seal()
	expectFault(t, "SNAPSHOT_CONFLICT", func() { tr.Ingest(s.NodeID, s) })
}

func TestConnectionReportHistoryGapNodes(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	transaction(tr.Path, true, func(d *DB) {
		d.Exec("INSERT INTO connection_cursors(node_id,ledger_id,seq,history_gap) VALUES ('node_b','led_b',10,1),('node_a','led_a',20,0),('node_c','led_c',30,1)")
	})
	all := Views{c.Settings}.TrafficConnections(url.Values{})
	if !boolean(all["history_gap"]) {
		t.Fatal("expected history_gap=true")
	}
	got := stringsOf(all["history_gap_nodes"])
	if len(got) != 2 || got[0] != "node_b" || got[1] != "node_c" {
		t.Fatalf("expected [node_b node_c], got %v", got)
	}
	clean := Views{c.Settings}.TrafficConnections(url.Values{"node": {"node_a"}})
	if boolean(clean["history_gap"]) || len(stringsOf(clean["history_gap_nodes"])) != 0 {
		t.Fatalf("expected clean node_a without gap, got %v %v", clean["history_gap"], clean["history_gap_nodes"])
	}
	single := Views{c.Settings}.TrafficConnections(url.Values{"node": {"node_b"}})
	if !boolean(single["history_gap"]) || len(stringsOf(single["history_gap_nodes"])) != 1 || stringsOf(single["history_gap_nodes"])[0] != "node_b" {
		t.Fatalf("expected [node_b], got %v", single["history_gap_nodes"])
	}
}
