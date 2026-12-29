package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestFullProfilesAllProtocolsAndSubSubscriptionFiltering(t *testing.T) {
	t.Parallel()
	endpoints := []M{
		{
			"node_id": "node_hk", "node_name": "香港 01", "region": "hk", "inbound_id": "inb_anytls",
			"tag": "anytls-in", "protocol": "anytls", "server": "hk.example.invalid", "port": 5443,
			"sni": "hk.example.invalid", "password": "secret-anytls-password-1234", "alpn": []string{"h2"},
			"address_family": "ipv4", "naming_mode": "node_name",
		},
		{
			"node_id": "node_hk", "node_name": "香港 01", "region": "hk", "inbound_id": "inb_tuic",
			"tag": "tuic-in", "protocol": "tuic", "server": "2001:db8::1", "port": 4443,
			"sni": "hk.example.invalid", "uuid": "11111111-2222-3333-4444-555555555555", "password": "secret-tuic-password-1234",
			"alpn": []string{"h3"}, "address_family": "ipv6", "naming_mode": "node_name",
		},
		{
			"node_id": "node_sg", "node_name": "新加坡 01", "region": "sg", "inbound_id": "inb_vless",
			"tag": "vless-in", "protocol": "vless", "server": "sg.example.invalid", "port": 443,
			"sni": "www.microsoft.com", "uuid": "22222222-3333-4444-5555-666666666666", "flow": "xtls-rprx-vision",
			"reality_public_key": "reality-pub-key-demo", "reality_short_id": "a1b2c3d4",
			"address_family": "", "naming_mode": "node_name",
		},
		{
			"node_id": "node_sg", "node_name": "新加坡 01", "region": "sg", "inbound_id": "inb_vmess",
			"tag": "vmess-in", "protocol": "vmess", "server": "sg.example.invalid", "port": 10443,
			"sni": "sg.example.invalid", "uuid": "33333333-4444-5555-6666-777777777777",
			"transport_type": "ws", "transport_path": "/ws", "transport_host": "sg.example.invalid",
			"naming_mode": "node_name",
		},
		{
			"node_id": "node_jp", "node_name": "日本 01", "region": "jp", "inbound_id": "inb_trojan",
			"tag": "trojan-in", "protocol": "trojan", "server": "jp.example.invalid", "port": 9443,
			"sni": "jp.example.invalid", "password": "secret-trojan-password-1234", "naming_mode": "node_name",
		},
		{
			"node_id": "node_jp", "node_name": "日本 01", "region": "jp", "inbound_id": "inb_hy2",
			"tag": "hy2-in", "protocol": "hysteria2", "server": "jp.example.invalid", "port": 8443,
			"sni": "jp.example.invalid", "password": "secret-hy2-password-1234", "up_mbps": 100, "down_mbps": 200,
			"obfs_type": "salamander", "obfs_password": "obfs-secret-1234", "naming_mode": "node_name",
		},
		{
			"node_id": "node_us", "node_name": "美国 01", "region": "us", "inbound_id": "inb_ss",
			"tag": "ss-in", "protocol": "shadowsocks", "server": "us.example.invalid", "port": 8388,
			"method": "2022-blake3-aes-128-gcm", "server_password": "c2VydmVyS2V5MTIzNDU2Nzg=", "password": "dXNlcktleTEyMzQ1Njc4OTA=",
			"naming_mode": "node_name",
		},
	}

	for _, preset := range []string{"balanced", "global", "minimal"} {
		files, entries := renderSubscriptions(endpoints, preset)
		if len(entries) != 7 {
			t.Fatalf("preset=%s: expected 7 entries, got %d", preset, len(entries))
		}
		for _, fname := range subscriptionFiles {
			if files[fname] == "" {
				t.Fatalf("preset=%s: missing file %s", preset, fname)
			}
			if !validateSubscriptionSyntax(fname, []byte(files[fname])) {
				t.Fatalf("preset=%s: invalid syntax in %s", preset, fname)
			}
		}
		if files[internalSubscriptionMetaFile] == "" {
			t.Fatalf("preset=%s: missing internal meta index", preset)
		}

		// Verify clash.yaml structure and every proxy-group reference resolves cleanly.
		var clashDoc M
		if err := yaml.Unmarshal([]byte(files["clash.yaml"]), &clashDoc); err != nil {
			t.Fatalf("clash.yaml unmarshal failed: %v", err)
		}
		proxyNames := map[string]bool{}
		for _, item := range array(clashDoc["proxies"]) {
			proxyNames[str(mapping(item)["name"])] = true
		}
		if len(proxyNames) != 7 {
			t.Fatalf("expected 7 proxies in clash.yaml, got %d", len(proxyNames))
		}
		groupNames := map[string]bool{"DIRECT": true, "REJECT": true}
		for _, item := range array(clashDoc["proxy-groups"]) {
			groupNames[str(mapping(item)["name"])] = true
		}
		for _, item := range array(clashDoc["proxy-groups"]) {
			grp := mapping(item)
			for _, ref := range stringsOf(grp["proxies"]) {
				if !proxyNames[ref] && !groupNames[ref] {
					t.Fatalf("preset=%s: clash.yaml group %s references unknown proxy %q", preset, grp["name"], ref)
				}
			}
		}

		// Verify sing-box-profile.json structure and tag resolution.
		var sbDoc M
		if err := json.Unmarshal([]byte(files["sing-box-profile.json"]), &sbDoc); err != nil {
			t.Fatalf("sing-box-profile.json unmarshal failed: %v", err)
		}
		obTags := map[string]bool{}
		for _, item := range array(sbDoc["outbounds"]) {
			obTags[str(mapping(item)["tag"])] = true
		}
		for _, item := range array(sbDoc["outbounds"]) {
			ob := mapping(item)
			if ob["type"] == "selector" || ob["type"] == "urltest" {
				for _, ref := range stringsOf(ob["outbounds"]) {
					if !obTags[ref] {
						t.Fatalf("preset=%s: sing-box-profile group %s references unknown tag %q", preset, ob["tag"], ref)
					}
				}
			}
		}

		// Verify v2ray.txt decodes to 7 parseable URIs.
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(files["v2ray.txt"]))
		if err != nil {
			t.Fatalf("v2ray.txt base64 decode failed: %v", err)
		}
		lines := strings.Split(strings.TrimSpace(string(decoded)), "\n")
		if len(lines) != 7 {
			t.Fatalf("expected 7 URIs in v2ray.txt, got %d", len(lines))
		}
		for _, line := range lines {
			if _, err := url.Parse(line); err != nil {
				t.Fatalf("invalid URI in v2ray.txt: %q (%v)", line, err)
			}
		}
	}

	// Test public store stateless query filtering + _meta.json isolation.
	pubDir := t.TempDir()
	store := PublicStore{Root: pubDir}
	tok := strings.Repeat("a", 48)
	files, _ := renderSubscriptions(endpoints, "balanced")
	store.Publish(hash([]byte(tok)), 1, files)

	pubHandler := PublicAPIWithOptions(store, nil)

	// _meta.json must NEVER be downloadable externally.
	metaReq := httptest.NewRequest("GET", "/s/"+tok+"/_meta.json", nil)
	metaRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(metaRec, metaReq)
	if metaRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for internal _meta.json, got %d", metaRec.Code)
	}

	// Filter clash.yaml to region=hk&protocol=anytls -> exactly 1 proxy and valid YAML.
	filtReq := httptest.NewRequest("GET", "/s/"+tok+"/clash.yaml?region=hk&protocol=anytls", nil)
	filtRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(filtRec, filtReq)
	if filtRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for filtered clash.yaml, got %d (%s)", filtRec.Code, filtRec.Body.String())
	}
	var filteredClash M
	if err := yaml.Unmarshal(filtRec.Body.Bytes(), &filteredClash); err != nil {
		t.Fatalf("filtered clash.yaml invalid yaml: %v", err)
	}
	if len(array(filteredClash["proxies"])) != 1 {
		t.Fatalf("expected 1 filtered proxy in clash.yaml, got %d", len(array(filteredClash["proxies"])))
	}

	// Filter sing-box-profile.json to region=sg -> 2 proxies (vless + vmess).
	sbReq := httptest.NewRequest("GET", "/s/"+tok+"/sing-box-profile.json?region=sg", nil)
	sbRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(sbRec, sbReq)
	if sbRec.Code != http.StatusOK {
		t.Fatalf("expected 200 for filtered sing-box-profile.json, got %d", sbRec.Code)
	}
	if !validateSubscriptionSyntax("sing-box-profile.json", sbRec.Body.Bytes()) {
		t.Fatal("filtered sing-box-profile.json failed syntax validation")
	}

	// Unmatched filter returns 404.
	missReq := httptest.NewRequest("GET", "/s/"+tok+"/clash.yaml?region=antarctica", nil)
	missRec := httptest.NewRecorder()
	pubHandler.ServeHTTP(missRec, missReq)
	if missRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unmatched region filter, got %d", missRec.Code)
	}
}
