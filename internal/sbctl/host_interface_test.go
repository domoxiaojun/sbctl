package sbctl

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

const ifaceTestBoot = "2101175f-7a05-4a53-8f59-d832389b81bb"

func TestHostInterfaceAccountContinuityAndCycle(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	traffic := Traffic{Path: c.Settings.TrafficDB}
	traffic.Initialize()
	view := Views{c.Settings}
	q := url.Values{"node": {"node_hk"}}
	transaction(c.Settings.ControlDB, true, func(d *DB) { b := defaultNodeBilling(); b.ResetDay = 15; saveNodeBilling(d, "node_hk", &b) })
	midnight := time.Date(2025, 3, 15, 0, 0, 0, 0, trafficZone)
	start := midnight.Add(-2 * time.Second)
	raw := func(name, boot string, idx int, at time.Time, rx, tx string) M {
		return M{"name": name, "boot_id": boot, "ifindex": idx, "sampled_at": at, "rx_bytes": rx, "tx_bytes": tx}
	}
	send := func(name, boot string, idx int, at time.Time, rx, tx string) {
		t.Helper()
		if status := traffic.receiveHostInterface("node_hk", raw(name, boot, idx, at, rx, tx), at); status != "recorded" {
			t.Fatal(status)
		}
	}
	if initial := view.hostInterface(q, start); initial["state"] != "unavailable" || initial["observed_rx_bytes"] != nil {
		t.Fatal(initial)
	}
	send("eth0", ifaceTestBoot, 3, start, "1000000", "100")
	if b := view.hostInterface(q, start); b["state"] != "baseline" || b["cycle_rx_bytes"] != nil || b["rx_bps"] != nil {
		t.Fatal(b)
	}
	after := midnight.Add(2 * time.Second)
	send("eth0", ifaceTestBoot, 3, after, "1000004", "108")
	b := view.hostInterface(q, after)
	if b["observed_rx_bytes"] != "4" || b["observed_tx_bytes"] != "8" || b["rx_bps"] != float64(1) || b["cycle_rx_bytes"] != nil || b["cycle_coverage"] != "unavailable" || b["cycle_from"] != "2025-03-15" {
		t.Fatal(b)
	}
	day := mapping(array(b["days"])[0])
	if day["rx_bytes"] != nil || day["boundary_rx_bytes"] != "4" {
		t.Fatal(day)
	}
	after = after.Add(4 * time.Second)
	send("eth0", ifaceTestBoot, 3, after, "1000004", "108")
	b = view.hostInterface(q, after)
	if b["state"] != "fresh" || b["rx_bps"] != float64(0) || b["cycle_rx_bytes"] != "0" || b["cycle_covered_seconds"] != float64(4) || b["cycle_coverage"] != "partial" {
		t.Fatal(b)
	}
	for _, ts := range []time.Time{after, after.Add(-time.Second)} {
		if got := traffic.receiveHostInterface("node_hk", raw("eth1", ifaceTestBoot, 7, ts, "50", "51"), after); got != "ignored" {
			t.Fatal(got)
		}
	}
	if v := view.hostInterface(q, after.Add(time.Minute)); v["state"] != "stale" || v["rx_bps"] != nil || v["active_interface"] != "eth0" {
		t.Fatal(v)
	}
	after = after.Add(4 * time.Minute)
	send("eth0", ifaceTestBoot, 3, after, "1500000", "500")
	b = view.hostInterface(q, after)
	if b["state"] != "gap" || b["last_gap_reason"] != "sample_gap" || b["observed_rx_bytes"] != "4" || b["rx_bps"] != nil {
		t.Fatal(b)
	}
	after = after.Add(time.Second)
	send("eth1", ifaceTestBoot, 7, after, "31", "51")
	b = view.hostInterface(q, after)
	if b["observed_rx_bytes"] != nil || b["last_gap_reason"] != "interface_changed" || len(stringsOf(b["interfaces"])) != 2 {
		t.Fatal(b)
	}
	q.Set("interface", "eth0")
	b = view.hostInterface(q, after)
	if b["state"] != "inactive" || b["observed_rx_bytes"] != "4" {
		t.Fatal(b)
	}
	after = after.Add(time.Second)
	send("eth0", ifaceTestBoot, 3, after, "1600000", "520")
	b = view.hostInterface(q, after)
	if b["observed_rx_bytes"] != "4" || b["state"] != "gap" {
		t.Fatal(b)
	}
	epoch := "f1349e20-4fb3-4670-b2df-34f63f3b9481"
	after = after.Add(time.Second)
	send("eth0", epoch, 3, after, "1", "2")
	if b := view.hostInterface(q, after); b["last_gap_reason"] != "boot_changed" || b["observed_rx_bytes"] != "4" {
		t.Fatal(b)
	}
	after = after.Add(time.Second)
	send("eth0", epoch, 4, after, "0", "0")
	if b := view.hostInterface(q, after); b["last_gap_reason"] != "interface_replaced" {
		t.Fatal(b)
	}
	after = after.Add(time.Second)
	send("eth0", epoch, 4, after, "18446744073709551615", "3")
	b = view.hostInterface(q, after)
	if b["observed_rx_bytes"] != "18446744073709551619" || b["cycle_tx_bytes"] != "3" {
		t.Fatal(b)
	}
	after = after.Add(time.Second)
	send("eth0", epoch, 4, after, "2", "4")
	if b := view.hostInterface(q, after); b["last_gap_reason"] != "counter_reset" || b["observed_rx_bytes"] != "18446744073709551619" {
		t.Fatal(b)
	}
	q.Set("from", "2025-03-14")
	q.Set("to", "2025-03-14")
	b = view.hostInterface(q, after)
	if len(array(b["days"])) != 1 || mapping(array(b["days"])[0])["day"] != "2025-03-14" || b["cycle_from"] != "2025-03-15" {
		t.Fatal(b)
	}
}

func TestHostInterfaceTelemetryFailureDoesNotDiscardProxyReceipt(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	tr.Initialize()
	at := time.Now().UTC()
	reg := c.CreateAgentRegistration("admin", "iface-test-enroll-key", "node_hk")
	tok := str(c.AgentRegister(M{"node_id": "node_hk", "registration_code": reg["registration_code"], "public_key": strings.Repeat("k", 40)}, "100.70.0.10")["agent_token"])
	payload := M{"node_id": "node_hk", "snapshot": historySnapshot(1, at.Format(time.RFC3339Nano), "8", "9"), "connection_after": 0, "connection_next": 1, "connections": []TrafficConnection{{ID: "example", StartedAt: at.Format(time.RFC3339Nano), Upload: "2", Download: "3"}}, "host_interface": M{"name": "bad/iface"}}
	reply := c.AgentTelemetry(tok, payload)
	if reply["accepted"] != true || reply["host_interface_status"] != "invalid" || integer(reply["acked_connection_seq"]) != 1 {
		t.Fatal(reply)
	}
	sample := M{"name": "eth0", "ifindex": 1, "boot_id": ifaceTestBoot, "sampled_at": at, "rx_bytes": "0", "tx_bytes": "1"}
	payload["host_interface"] = sample
	transaction(tr.Path, true, func(d *DB) { d.Exec("DROP TABLE host_interface_days") })
	reply = c.AgentTelemetry(tok, payload)
	if reply["accepted"] != true || reply["host_interface_status"] != "storage_error" || integer(reply["acked_connection_seq"]) != 1 {
		t.Fatal(reply)
	}
	readTrafficDB(tr.Path, func(d *DB) {
		if integer(d.Value("SELECT count(*) FROM host_interfaces")) != 0 || integer(d.Value("SELECT count(*) FROM connections")) != 1 {
			t.Fatal("optional storage failure leaked a partial interface row or lost proxy data")
		}
	})
	tr.Initialize()
	payload["host_interface"] = sample
	if r := c.AgentTelemetry(tok, payload); r["host_interface_status"] != "recorded" {
		t.Fatal(r)
	}
	for _, bad := range []M{{"rx_bytes": "18446744073709551616"}, {"tx_bytes": "-1"}, {"ifindex": 0}, {"sampled_at": at.Add(time.Hour)}, {"name": "../bad"}} {
		copy := M{}
		merge(copy, sample)
		merge(copy, bad)
		if tr.receiveHostInterface("node_hk", copy, at) != "invalid" {
			t.Fatalf("invalid sample accepted: %v", bad)
		}
	}
}

func TestHostInterfaceDayBoundaryInsideCycleAndPersistedBaseline(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := Traffic{Path: c.Settings.TrafficDB}
	tr.Initialize()
	view := Views{c.Settings}
	q := url.Values{"node": {"node_hk"}}
	start := time.Date(2025, 3, 1, 0, 0, 0, 0, trafficZone)
	report := func(at time.Time, rx string) M {
		value := M{"name": "ens3", "ifindex": 3, "boot_id": ifaceTestBoot, "sampled_at": at, "rx_bytes": rx, "tx_bytes": "1"}
		if got := tr.receiveHostInterface("node_hk", value, at); got != "recorded" {
			t.Fatal(got)
		}
		return view.hostInterface(q, at)
	}
	report(start, "100")
	tr.Initialize()
	measured := report(start.Add(time.Second), "101")
	if measured["cycle_coverage"] != "complete" || measured["cycle_rx_bytes"] != "1" {
		t.Fatal(measured)
	}
	next := start.AddDate(0, 0, 1)
	report(next.Add(-time.Second), "200")
	measured = report(next.Add(time.Second), "212")
	if measured["cycle_coverage"] != "partial" || measured["cycle_rx_bytes"] != "13" || measured["cycle_tx_bytes"] != "0" {
		t.Fatal(measured)
	}
	days := array(measured["days"])
	if len(days) != 2 || mapping(days[1])["rx_bytes"] != nil || mapping(days[1])["boundary_rx_bytes"] != "12" {
		t.Fatal(days)
	}
}
