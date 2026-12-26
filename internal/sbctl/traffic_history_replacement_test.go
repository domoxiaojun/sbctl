package sbctl

import (
	"net/url"
	"strconv"
	"testing"
	"time"
)

func TestTrafficReportAfterLedgerReplacements(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	traffic := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	traffic.Initialize()
	view := Views{c.Settings}
	first := time.Now().In(trafficZone).Truncate(24 * time.Hour).Add(-48 * time.Hour)
	firstDay := first.Format(time.DateOnly)
	makeSample := func(ledger, inbound, protocol, outbound, user string, seq, delta int, at time.Time) Snapshot {
		// Deliberately reuse the "relay" display tag for different stable IDs.
		ts := at.UTC().Format(time.RFC3339Nano)
		s := historySnapshot(int64(seq), ts, strconv.Itoa(delta), "0")
		s.LedgerID = ledger
		s.Inbounds[0].Tag, s.Inbounds[0].Protocol, s.Inbounds[0].InboundID = "relay", protocol, inbound
		s.Outbounds = []LedgerOutbound{{Tag: outbound, StartedAt: s.StartedAt, Active: true, Upload: strconv.Itoa(delta), Download: "0"}}
		s.LocalUsers[0].Name = user
		s.Seal()
		return s
	}
	type series struct {
		ledger, id, protocol, outbound, user string
		delta                                int
	}
	seriesList := []series{{"ledger_old", "", "vmess", "old-direct", "old-local", 100}, {"ledger_mid", "inb_mid", "tuic", "mid-direct", "mid-local", 25}, {"ledger_live", "inb_new", "anytls", "new-direct", "new-local", 10}}
	for i, s := range seriesList {
		at := first.Add(time.Duration(i) * 24 * time.Hour)
		sample := makeSample(s.ledger, s.id, s.protocol, s.outbound, s.user, 1, 0, at)
		if i == 0 {
			traffic.Ingest("node_hk", sample)
		} else {
			traffic.RegisterReplacement("node_hk", seriesList[i-1].ledger, sample)
		}
		traffic.Ingest("node_hk", makeSample(s.ledger, s.id, s.protocol, s.outbound, s.user, 2, s.delta, at.Add(time.Minute)))
	}
	for _, scope := range []string{"inbounds", "outbounds", "local"} {
		for _, granularity := range []string{"day", "hour", "month"} {
			q := url.Values{"from": {firstDay}, "to": {firstDay}, "scope": {scope}, "granularity": {granularity}, "activity": {"removed"}}
			switch scope {
			case "inbounds":
				q.Set("protocol", "vmess")
				q.Set("q", "relay")
			case "outbounds":
				q.Set("outbound", "old-direct")
			case "local":
				q.Set("local_user", "old-local")
			}
			rep := view.TrafficReport(q)
			node := mapping(array(rep["nodes"])[0])
			group := scope
			if scope == "local" {
				group = "local_users"
			}
			rows := array(node[group])
			if len(rows) != 1 || mapping(rows[0])["upload_bytes"] != "100" || boolean(mapping(rows[0])["active"]) {
				t.Fatalf("%s/%s old rows %v", scope, granularity, rows)
			}
			var n int64
			for _, raw := range array(rep["trend"]) {
				n += integer(mapping(raw)["upload_bytes"])
			}
			if n != 100 {
				t.Fatalf("%s/%s trend %d", scope, granularity, n)
			}
		}
	}
	report := view.TrafficReport(url.Values{"from": {firstDay}, "to": {first.Add(48 * time.Hour).Format(time.DateOnly)}})
	node := mapping(array(report["nodes"])[0])
	if len(array(node["inbounds"])) != 3 || node["inbound_upload_bytes"] != "135" {
		t.Fatalf("combined ledger range: %v", node["inbounds"])
	}
	report = view.TrafficReport(url.Values{})
	node = mapping(array(report["nodes"])[0])
	if len(array(node["inbounds"])) != 1 || node["inbound_upload_bytes"] != "10" || trendPoint(report, firstDay)["upload_bytes"] != "100" {
		t.Fatal("current cumulative and historical trend have different scopes")
	}
	missing := first.AddDate(0, 0, -5).Format(time.DateOnly)
	report = view.TrafficReport(url.Values{"from": {missing}, "to": {missing}})
	if trendPoint(report, missing)["upload_bytes"] != nil {
		t.Fatal("invented a historical measurement")
	}
}

func TestLegacyHistoryReusedTagAndStableRename(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	traffic := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	traffic.Initialize()
	view := Views{c.Settings}
	base := time.Date(2026, 1, 1, 12, 0, 0, 0, trafficZone)
	// The old storage format keyed both vmess and tuic under "relay".
	makeSample := func(ledger, protocol string, seq int64, at time.Time, up string) Snapshot {
		s := historySnapshot(seq, at.Format(time.RFC3339Nano), up, "0")
		s.LedgerID, s.Inbounds[0].Tag, s.Inbounds[0].Protocol = ledger, "relay", protocol
		s.Seal()
		return s
	}
	traffic.Ingest("node_hk", makeSample("ledger_old", "vmess", 1, base, "0"))
	traffic.Ingest("node_hk", makeSample("ledger_old", "vmess", 2, base.Add(time.Minute), "15"))
	trAt := base.AddDate(0, 0, 1)
	traffic.RegisterReplacement("node_hk", "ledger_old", makeSample("ledger_new", "tuic", 1, trAt, "0"))
	renamed := makeSample("ledger_new", "tuic", 2, trAt.Add(time.Minute), "25")
	renamed.Inbounds[0].InboundID = renamed.Inbounds[0].identity()
	renamed.Inbounds[0].Tag = "renamed"
	renamed.Inbounds[0].HistoryTag = "relay"
	renamed.Seal()
	traffic.Ingest("node_hk", renamed)
	writeDay := func(day time.Time, from, to time.Time, rows M) {
		doc := M{"from": from.Format(time.RFC3339Nano), "to": to.Format(time.RFC3339Nano), "inbounds": rows, "incomplete": false}
		atomicWrite(historyPath(traffic.Export, "node_hk", day.Format(time.DateOnly)), canonical(doc), 0644)
	}
	bytes := func(amount string) M { return M{"upload_bytes": amount, "download_bytes": "0"} }
	writeDay(base, base, base.Add(time.Minute), M{"relay": bytes("15")})
	// Upgrade mid-day: join old-format and stable-key data for the renamed entry exactly once.
	writeDay(trAt, trAt, trAt.Add(time.Minute), M{"relay": bytes("20"), "inbound>>>" + renamed.Inbounds[0].identity(): bytes("5")})
	report := func(filter string) M {
		return view.TrafficReport(url.Values{"from": {base.Format(time.DateOnly)}, "to": {trAt.Format(time.DateOnly)}, "protocol": {filter}})
	}
	for protocol, want := range map[string]string{"vmess": "15", "tuic": "25", "": "40"} {
		n := mapping(array(report(protocol)["nodes"])[0])
		if n["inbound_upload_bytes"] != want {
			t.Fatalf("%q %v", protocol, n["inbounds"])
		}
	}
	// An already-written bare-key bucket spanning both source ledgers cannot be
	// split by protocol. Preserve its bytes once, without assigning them to TUIC.
	writeDay(trAt, base, trAt.Add(time.Minute), M{"relay": bytes("25")})
	// Mark it as a mixed-identity bucket, independent of cross-date attribution.
	all := report("")
	current := report("tuic")
	if mapping(array(all["nodes"])[0])["inbound_upload_bytes"] != "40" || mapping(array(current["nodes"])[0])["inbound_upload_bytes"] != "0" || mapping(array(current["periods"])[0])["status"] != "partial" {
		t.Fatalf("mixed legacy range: all=%v tuic=%v", array(all["nodes"])[0], array(current["nodes"])[0])
	}
}
