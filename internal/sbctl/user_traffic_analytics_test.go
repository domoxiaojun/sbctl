package sbctl

import (
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestUserTrafficDetailHourlyDailyAndProtocolDomainBreakdown(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(dir) })
	settings := Settings{
		ControlDB: filepath.Join(dir, "control.db"),
		TrafficDB: filepath.Join(dir, "traffic.db"),
	}
	initializeDB(settings.ControlDB, "control", true, nil)
	initializeDB(settings.TrafficDB, "traffic", true, nil)

	nowLocal := time.Now().In(trafficZone)
	today := nowLocal.Format(time.DateOnly)
	thisHour := nowLocal.Format("2006-01-02T15")
	connTime := nowLocal.Add(-5 * time.Minute).UTC().Format(time.RFC3339)

	transaction(settings.ControlDB, true, func(d *DB) {
		zeros := "0000000000000000000000000000000000000000000000000000000000000000"
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES ('usr_alice','Alice','','active',1,?)", now())
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES ('sg-01','新加坡 01','sg','Singapore','198.51.100.1','sg.example.com','{}','[]',?,'sha256:"+zeros+"',?)", zeros, now())
	})

	transaction(settings.TrafficDB, true, func(d *DB) {
		d.Exec("INSERT INTO managed_usage_days(day,node_id,user_id,upload,download) VALUES (?,?,?,?,?)", today, "sg-01", "usr_alice", "1000", "4000")
		d.Exec("INSERT INTO managed_usage_hours(hour,node_id,user_id,upload,download) VALUES (?,?,?,?,?)", thisHour, "sg-01", "usr_alice", "600", "2400")
		d.Exec(`INSERT INTO connections(node_id,connection_id,user_id,inbound_tag,inbound_type,network,domain,destination,outbound,rule,upload,download,started_at,observed_at)
			VALUES ('sg-01','c1','usr_alice','anytls-in','anytls','tcp','chatgpt.com','chatgpt.com:443','warp-out','rule_set=geosite-openai',400,2000,?,?)`, connTime, now())
		d.Exec(`INSERT INTO connections(node_id,connection_id,user_id,inbound_tag,inbound_type,network,domain,destination,outbound,rule,upload,download,started_at,observed_at)
			VALUES ('sg-01','c2','usr_alice','tuic-in','tuic','udp','googlevideo.com','googlevideo.com:443','direct','final',600,2000,?,?)`, connTime, now())
	})

	views := Views{Settings: settings}

	// 1. Daily view
	dayRes := views.UserTrafficDetail("usr_alice", url.Values{"granularity": {"day"}, "days": {"7"}})
	summary := dayRes["summary"].(M)
	if str(summary["total_bytes"]) != "5000" || summary["attribution_available"] != true {
		t.Fatalf("unexpected daily summary: %#v", summary)
	}
	series := dayRes["series"].([]M)
	if len(series) != 7 {
		t.Fatalf("expected 7 daily buckets, got %d", len(series))
	}
	protos := dayRes["protocols"].([]M)
	if len(protos) != 2 {
		t.Fatalf("expected 2 protocols, got %d: %#v", len(protos), protos)
	}
	domains := dayRes["domains"].([]M)
	if len(domains) != 2 || str(domains[0]["key"]) != "googlevideo.com" {
		t.Fatalf("expected googlevideo.com first, got %#v", domains)
	}

	// 2. Hourly view
	hourRes := views.UserTrafficDetail("usr_alice", url.Values{"granularity": {"hour"}, "days": {"1"}})
	hourSeries := hourRes["series"].([]M)
	if len(hourSeries) != 24 {
		t.Fatalf("expected 24 hourly buckets, got %d", len(hourSeries))
	}
	hourSummary := hourRes["summary"].(M)
	if str(hourSummary["total_bytes"]) != "3000" {
		t.Fatalf("expected 3000 hourly bytes, got %#v", hourSummary)
	}

	// 3. Full connection audit query (pagination, filtering, blocked-only) & CSV export
	transaction(settings.TrafficDB, true, func(d *DB) {
		d.Exec(`INSERT INTO connections(node_id,connection_id,user_id,inbound_tag,inbound_type,network,source_ip,domain,destination,destination_ip,destination_port,outbound,outbound_type,rule,upload,download,started_at,observed_at)
			VALUES ('sg-01','c3','usr_alice','anytls-in','anytls','tcp','116.231.42.18','tracker.example','tracker.example:6881','198.51.100.9',6881,'block','block','protocol=bittorrent (action=reject)',512,0,?,?)`, connTime, now())
	})

	auditAll := views.UserConnectionsAudit("usr_alice", url.Values{"days": {"7"}, "page": {"1"}, "page_size": {"2"}}, nil)
	if auditAll["total"].(int64) != 3 {
		t.Fatalf("expected 3 total audit rows, got %#v", auditAll["total"])
	}
	if len(auditAll["items"].([]M)) != 2 {
		t.Fatalf("expected 2 items on page 1, got %d", len(auditAll["items"].([]M)))
	}

	auditBlocked := views.UserConnectionsAudit("usr_alice", url.Values{"days": {"7"}, "blocked": {"true"}}, nil)
	if auditBlocked["total"].(int64) != 1 {
		t.Fatalf("expected 1 blocked audit row, got %#v", auditBlocked["total"])
	}

	rec := httptest.NewRecorder()
	views.ExportUserConnectionsCSV(rec, "usr_alice", url.Values{"days": {"7"}}, nil)
	if rec.Code != 200 || !strings.Contains(rec.Body.String(), "tracker.example") || !strings.Contains(rec.Body.String(), "拦截") {
		t.Fatalf("unexpected CSV export: code=%d body=%s", rec.Code, rec.Body.String())
	}
}

func TestExcludeDirectL4ForwardConnections(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t.Cleanup(func() { defaultDBPool.InvalidatePrefix(dir) })
	settings := Settings{
		ControlDB: filepath.Join(dir, "control.db"),
		TrafficDB: filepath.Join(dir, "traffic.db"),
	}
	initializeDB(settings.ControlDB, "control", true, nil)
	initializeDB(settings.TrafficDB, "traffic", true, nil)

	connTime := time.Now().UTC().Add(-10 * time.Minute).Format(time.RFC3339)
	transaction(settings.ControlDB, true, func(d *DB) {
		zeros := "0000000000000000000000000000000000000000000000000000000000000000"
		d.Exec("INSERT INTO users(id,display_name,note,status,revision,created_at) VALUES ('usr_bob','Bob','','active',1,?)", now())
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES ('hk-01','香港 01','hk','Hong Kong','198.51.100.2','hk.example.com','{}','[]',?,'sha256:"+zeros+"',?)", zeros, now())
	})
	transaction(settings.TrafficDB, true, func(d *DB) {
		// L7 proxy connection (sees real target domain)
		d.Exec(`INSERT INTO connections(node_id,connection_id,user_id,inbound_tag,inbound_type,network,domain,destination,destination_ip,destination_port,outbound,outbound_type,rule,upload,download,started_at,observed_at)
			VALUES ('hk-01','c-l7','usr_bob','anytls-in','anytls','tcp','chatgpt.com','chatgpt.com:443','104.18.32.47',443,'direct','direct','final',100,2000,?,?)`, connTime, now())
		// L4 direct port-forward connection (only sees landing server domain)
		d.Exec(`INSERT INTO connections(node_id,connection_id,user_id,inbound_tag,inbound_type,network,domain,destination,destination_ip,destination_port,outbound,outbound_type,rule,upload,download,started_at,observed_at)
			VALUES ('hk-01','c-l4','usr_bob','any-sg','direct','tcp','sg-landing.example.net','sg-landing.example.net:443','203.0.113.5',443,'direct','direct','final',5000,50000,?,?)`, connTime, now())
	})

	views := Views{Settings: settings}

	// 1. Default connection report includes both rows and reports direct_connections=1
	allReport := views.TrafficConnections(url.Values{"summary_by": {"domains"}})
	if allReport["total"].(int64) != 2 {
		t.Fatalf("expected 2 total connections, got %#v", allReport["total"])
	}
	insights := allReport["audit_insights"].(M)
	if insights["direct_connections"].(int64) != 1 {
		t.Fatalf("expected direct_connections=1, got %#v", insights["direct_connections"])
	}

	// 2. exclude_direct=1 removes L4 forward from items, total, domains ranking, and insights
	filteredReport := views.TrafficConnections(url.Values{"summary_by": {"domains"}, "exclude_direct": {"1"}})
	if filteredReport["total"].(int64) != 1 {
		t.Fatalf("expected 1 filtered connection, got %#v", filteredReport["total"])
	}
	domains := filteredReport["summary"].(M)["domains"].([]M)
	if len(domains) != 1 || str(domains[0]["name"]) != "chatgpt.com" {
		t.Fatalf("expected only chatgpt.com in domain ranking, got %#v", domains)
	}
	if filteredReport["audit_insights"].(M)["direct_connections"].(int64) != 0 {
		t.Fatalf("expected direct_connections=0 when excluded, got %#v", filteredReport["audit_insights"])
	}

	// 3. Invalid exclude_direct fails with 422
	if err := Attempt(func() { _ = views.TrafficConnections(url.Values{"exclude_direct": {"invalid"}}) }); err == nil {
		t.Fatalf("expected error for invalid exclude_direct")
	}

	// 4. User traffic detail & audit respect exclude_direct=true
	userDetail := views.UserTrafficDetail("usr_bob", url.Values{"days": {"7"}, "exclude_direct": {"true"}})
	userDomains := userDetail["domains"].([]M)
	if len(userDomains) != 1 || str(userDomains[0]["key"]) != "chatgpt.com" {
		t.Fatalf("expected only chatgpt.com in user domains, got %#v", userDomains)
	}
	userAudit := views.UserConnectionsAudit("usr_bob", url.Values{"days": {"7"}, "exclude_direct": {"true"}}, nil)
	if userAudit["total"].(int64) != 1 {
		t.Fatalf("expected 1 user audit row when excluding direct, got %#v", userAudit["total"])
	}
}
