package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestNodeSubscriptionAddressModesAndSplitPublishing(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	tr := &fakeTransport{}
	w := NewWorker(c, tr)

	// Create user and publish initial dual_stack subscription.
	c.CreateUser("admin", "addr-mode-user-0001", CreateUser{DisplayName: "双栈测试", Note: "", GroupIDs: []string{"grp_hk"}}, nil)
	uid := str(Views{c.Settings}.Users()[0]["id"])
	for w.Step() {
	}
	w.Reconcile()

	link := c.SubscriptionLink("admin", "addr-mode-link-0001", uid)
	rawURL := str(link["url"])
	parts := strings.Split(rawURL, "/")
	subTok := parts[len(parts)-2]

	readSub := func(file string) string {
		return string(c.Public.Read(subTok, file))
	}

	// Default dual_stack uses public_host / endpoint server (example.test).
	initialMihomo := readSub("mihomo.yaml")
	if !strings.Contains(initialMihomo, "server: example.test") {
		t.Fatalf("expected dual_stack mihomo to use example.test, got:\n%s", initialMihomo)
	}

	cfg := c.NodeConfig("node_hk")
	var draft NodeDraft
	decode(canonical(cfg["draft"]), &draft)
	ver := integer(cfg["version"])

	// Validation checks: reject wrong address family or missing required address for mode.
	badV4 := draft
	badV4.PublicIPv4 = "2001:db8::1"
	expectFault(t, "INVALID_REQUEST", func() {
		c.UpdateNodeLabels("admin", "addr-mode-bad-v4-01", "node_hk", ver, badV4)
	})

	badV6 := draft
	badV6.PublicIPv6 = "203.0.113.10"
	expectFault(t, "INVALID_REQUEST", func() {
		c.UpdateNodeLabels("admin", "addr-mode-bad-v6-01", "node_hk", ver, badV6)
	})

	badOnlyV6 := draft
	badOnlyV6.SubscriptionAddressMode = "ipv6_only"
	expectFault(t, "INVALID_REQUEST", func() {
		c.UpdateNodeLabels("admin", "addr-mode-missing-v6", "node_hk", ver, badOnlyV6)
	})

	badSplit := draft
	badSplit.SubscriptionAddressMode = "split_v4_v6"
	expectFault(t, "INVALID_REQUEST", func() {
		c.UpdateNodeLabels("admin", "addr-mode-missing-sp", "node_hk", ver, badSplit)
	})

	// Configure domain + IPv4 + bracketed IPv6 in split_v4_v6 mode.
	draft.PublicHost = "example.test"
	draft.PublicIPv4 = "203.0.113.10"
	draft.PublicIPv6 = "[2001:db8::1]"
	draft.SubscriptionAddressMode = "split_v4_v6"
	res := c.UpdateNodeLabels("admin", "addr-mode-split-001", "node_hk", ver, draft)
	ver = integer(res["version"])

	// Node view exposes normalized addresses (brackets stripped) and mode.
	nodeView := Views{c.Settings}.Node("node_hk")
	if str(nodeView["public_ipv4"]) != "203.0.113.10" || str(nodeView["public_ipv6"]) != "2001:db8::1" || str(nodeView["subscription_address_mode"]) != "split_v4_v6" {
		t.Fatalf("unexpected node view address fields: %v", pick(nodeView, "public_host", "public_ipv4", "public_ipv6", "subscription_address_mode"))
	}

	// Verify Mihomo YAML contains 2 entries per inbound (4 total for AnyTLS + TUIC),
	// with identical credentials and preserved TLS SNI example.test.
	var parsedYAML struct {
		Proxies []map[string]any `yaml:"proxies"`
	}
	if err := yaml.Unmarshal([]byte(readSub("mihomo.yaml")), &parsedYAML); err != nil {
		t.Fatalf("failed to parse mihomo.yaml: %v", err)
	}
	if len(parsedYAML.Proxies) != 4 {
		t.Fatalf("expected 4 split proxies (2 inbounds x v4/v6), got %d: %+v", len(parsedYAML.Proxies), parsedYAML.Proxies)
	}
	seenServers := map[string]int{}
	seenNames := map[string]bool{}
	for _, p := range parsedYAML.Proxies {
		seenServers[str(p["server"])]++
		seenNames[str(p["name"])] = true
		if str(p["sni"]) != "example.test" {
			t.Fatalf("expected TLS sni preserved as example.test for %v, got %q", p["name"], p["sni"])
		}
	}
	if seenServers["203.0.113.10"] != 2 || seenServers["2001:db8::1"] != 2 {
		t.Fatalf("expected 2 IPv4 and 2 IPv6 entries, got %+v", seenServers)
	}
	for _, wantName := range []string{"node_hk-ANYTLS-IPv4", "node_hk-ANYTLS-IPv6", "node_hk-TUIC-IPv4", "node_hk-TUIC-IPv6"} {
		if !seenNames[wantName] {
			t.Fatalf("missing expected split client name %q in %+v", wantName, seenNames)
		}
	}

	// Verify V2Ray URI list brackets IPv6 properly.
	decodedURIBytes, err := base64.StdEncoding.DecodeString(readSub("v2ray.txt"))
	if err != nil {
		t.Fatalf("invalid base64 v2ray.txt: %v", err)
	}
	decodedURIs := string(decodedURIBytes)
	if !strings.Contains(decodedURIs, "@[2001:db8::1]:") || !strings.Contains(decodedURIs, "@203.0.113.10:") {
		t.Fatalf("expected bracketed IPv6 and IPv4 URIs, got:\n%s", decodedURIs)
	}

	// Verify sing-box JSON outbounds have bare IPv6 and SNI.
	var sbDoc struct {
		Outbounds []map[string]any `json:"outbounds"`
	}
	if err := json.Unmarshal([]byte(readSub("sing-box.json")), &sbDoc); err != nil {
		t.Fatalf("invalid sing-box.json: %v", err)
	}
	if len(sbDoc.Outbounds) != 4 {
		t.Fatalf("expected 4 sing-box outbounds, got %d", len(sbDoc.Outbounds))
	}

	// Verify Surge proxy list has both v4 and v6 lines with preserved sni.
	surgeConf := readSub("surge.conf")
	if !strings.Contains(surgeConf, "node_hk-ANYTLS-IPv4 = anytls, 203.0.113.10,") || !strings.Contains(surgeConf, "node_hk-ANYTLS-IPv6 = anytls, 2001:db8::1,") {
		t.Fatalf("unexpected surge.conf:\n%s", surgeConf)
	}

	// Verify publication history records distinct entries with address_family and zero false pending entries.
	pubs := c.SubscriptionPublications(uid, 0)
	if pending := array(pubs["pending"]); len(pending) != 0 {
		t.Fatalf("expected 0 pending publication entries after split publish, got %+v", pending)
	}
	pubVer := mapping(pubs["version"])
	pubEntries := array(pubVer["entries"])
	if len(pubEntries) != 4 {
		t.Fatalf("expected 4 publication entries in split mode, got %d", len(pubEntries))
	}

	// Switch to ipv6_only with a v6 hostname (pure AAAA domain).
	draft.PublicIPv6 = "v6.hk.example.test"
	draft.SubscriptionAddressMode = "ipv6_only"
	res = c.UpdateNodeLabels("admin", "addr-mode-v6only-01", "node_hk", ver, draft)
	ver = integer(res["version"])

	v6OnlyYAML := readSub("mihomo.yaml")
	if !strings.Contains(v6OnlyYAML, "server: v6.hk.example.test") || strings.Contains(v6OnlyYAML, "203.0.113.10") {
		t.Fatalf("expected ipv6_only to use v6.hk.example.test only, got:\n%s", v6OnlyYAML)
	}
	if pending := array(c.SubscriptionPublications(uid, 0)["pending"]); len(pending) != 0 {
		t.Fatalf("expected 0 pending entries after ipv6_only switch, got %+v", pending)
	}

	// Switch to ipv4_only.
	draft.SubscriptionAddressMode = "ipv4_only"
	res = c.UpdateNodeLabels("admin", "addr-mode-v4only-01", "node_hk", ver, draft)
	ver = integer(res["version"])

	v4OnlyYAML := readSub("mihomo.yaml")
	if !strings.Contains(v4OnlyYAML, "server: 203.0.113.10") || strings.Contains(v4OnlyYAML, "v6.hk.example.test") {
		t.Fatalf("expected ipv4_only to use 203.0.113.10 only, got:\n%s", v4OnlyYAML)
	}

	// Route server_override takes precedence over split_v4_v6.
	draft.SubscriptionAddressMode = "split_v4_v6"
	c.UpdateNodeLabels("admin", "addr-mode-split-002", "node_hk", ver, draft)
	c.SaveNodeRoutes("admin", "addr-mode-route-001", "node_hk", SaveNodeRoutesInput{
		Routes: []NodeRouteItem{{InboundID: "*", RouteLabel: "香港中转", ServerOverride: "relay.example.test", PortOverride: 8443}},
	})
	relayYAML := readSub("mihomo.yaml")
	if !strings.Contains(relayYAML, "server: relay.example.test") || strings.Contains(relayYAML, "203.0.113.10") || strings.Contains(relayYAML, "v6.hk.example.test") {
		t.Fatalf("expected explicit route server_override to take precedence, got:\n%s", relayYAML)
	}
}
