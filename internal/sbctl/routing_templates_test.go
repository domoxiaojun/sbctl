package sbctl

import (
	"testing"
)

func TestRoutingTemplatesCompileAndMerge(t *testing.T) {
	t.Parallel()
	templates := defaultRoutingTemplates()
	binding := NodeRoutingBinding{
		NodeID:          "jp-01",
		TemplateIDs:     []string{"tpl-standard", "tpl-ai-unlock"},
		OutboundMap:     map[string]string{"unlock": "warp-out"},
		DisabledRuleIDs: []string{"media-netflix"},
		CustomRules: []RoutingTemplateRule{
			{
				ID:        "custom-1",
				Name:      "内部直连",
				Enabled:   true,
				MatchType: "domain_suffix",
				Values:    []string{"corp.internal"},
				Action:    "route",
				Outbound:  "direct",
			},
		},
		FinalOutbound: "direct",
	}

	plan := compileNodeRoutingPlan(templates, binding)
	// custom-1 + std-private-direct + std-ads-reject + ai-openai-claude (media-netflix disabled)
	if len(plan.Rules) != 4 {
		t.Fatalf("expected 4 compiled rules, got %d: %#v", len(plan.Rules), plan.Rules)
	}
	if str(plan.Rules[3]["outbound"]) != "warp-out" {
		t.Fatalf("expected {{unlock}} slot mapped to warp-out, got %#v", plan.Rules[3]["outbound"])
	}
	if len(plan.RuleSets) != 5 {
		t.Fatalf("expected 5 merged rule_sets, got %d", len(plan.RuleSets))
	}

	// Merge into existing route that has leading sniff rule and a manual user rule.
	existingRoute := M{
		"rules": []any{
			M{"action": "sniff"},
			M{"domain_suffix": []string{"manual.example"}, "outbound": "manual-out"},
		},
	}
	merged, hashes, rsTags := mergeCompiledRoutingIntoRoute(existingRoute, nil, plan)
	rulesSlice, ok := merged["rules"].([]any)
	if !ok || len(rulesSlice) != 6 {
		t.Fatalf("expected 6 rules after merge (sniff + 4 managed + 1 manual), got %d", len(rulesSlice))
	}
	if str(mapping(rulesSlice[0])["action"]) != "sniff" {
		t.Fatalf("leading sniff rule must remain first, got %#v", rulesSlice[0])
	}
	if len(hashes) != 4 || len(rsTags) != 5 {
		t.Fatalf("unexpected hashes/rsTags counts: %d / %d", len(hashes), len(rsTags))
	}
}

func TestBootstrapFullSingBoxPresets(t *testing.T) {
	t.Parallel()
	draft := NodeDraft{
		ID:         "sg-full",
		Name:       "新加坡全协议",
		Region:     "sg",
		Location:   "Singapore",
		PublicHost: "sg.example.com",
		ConfigDir:  "/etc/sing-box",
	}
	opts := NodeBootstrapOptions{
		AnyTLS: &BootstrapAnyTLS{
			Port:            5443,
			CertificatePath: "/etc/letsencrypt/live/sg.example.com/fullchain.pem",
			KeyPath:         "/etc/letsencrypt/live/sg.example.com/privkey.pem",
		},
		Presets: []BootstrapInboundPreset{
			{Protocol: "vless_reality", Port: 443},
			{Protocol: "vless_tls", Port: 2053, TransportType: "ws", TransportPath: "/vless", Multiplex: true},
			{Protocol: "shadowsocks_2022", Port: 8388, Method: "2022-blake3-chacha20-poly1305"},
			{Protocol: "shadowsocks_legacy", Port: 8389, Method: "aes-256-gcm"},
			{Protocol: "hysteria2", Port: 8443, ObfsPassword: "secret", Masquerade: "https://example.com"},
			{Protocol: "naive", Port: 11443},
			{Protocol: "shadowtls", Port: 12443, HandshakeServer: "www.microsoft.com"},
			{Protocol: "socks", Port: 1080},
			{Protocol: "mixed", Port: 7890},
		},
	}
	resolved := prepareBootstrapOptions(draft, opts)
	cfg := initialNodeConfig(draft, resolved)
	inbounds, ok := cfg["inbounds"].([]M)
	if !ok {
		t.Fatalf("expected inbounds slice in initialNodeConfig")
	}
	// 1 anytls + 9 presets = 10 inbounds
	if len(inbounds) != 10 {
		t.Fatalf("expected 10 inbounds, got %d", len(inbounds))
	}

	// Verify ACME mode generates tls.acme without requiring host certificate files
	acmeOpts := NodeBootstrapOptions{
		AnyTLS: &BootstrapAnyTLS{
			Port:      443,
			TLSMode:   "acme",
			ACMEEmail: "ops@example.com",
		},
		Presets: []BootstrapInboundPreset{
			{Protocol: "naive", Port: 11443},
		},
	}
	resolvedAcme := prepareBootstrapOptions(draft, acmeOpts)
	if resolvedAcme.AnyTLS.mounts() != "" {
		t.Fatalf("ACME mode should not bind-mount host certificate files")
	}
	acmeCfg := initialNodeConfig(draft, resolvedAcme)
	acmeInbounds := acmeCfg["inbounds"].([]M)
	tlsObj := acmeInbounds[0]["tls"].(M)
	if tlsObj["acme"] == nil {
		t.Fatalf("expected tls.acme object in ACME bootstrap config, got %#v", tlsObj)
	}
}
