package sbctl

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.yaml.in/yaml/v3"
)

func boolPtr(v bool) *bool { return &v }

func TestProtocolMatrixSevenProtocolsAndPureNodelist(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	ssServerKey := base64.StdEncoding.EncodeToString([]byte("0123456789abcdef"))
	endpoints := []Endpoint{
		{Protocol: "anytls", Tag: "anytls-in", Server: "mx.test", Port: 443, SNI: "mx.test", ALPN: []string{"h3"}},
		{Protocol: "tuic", Tag: "tuic-in", Server: "mx.test", Port: 8443, SNI: "mx.test", ALPN: []string{"h3"}},
		{Protocol: "vless", Tag: "vless-in", Server: "mx.test", Port: 2053, SNI: "learn.microsoft.com", TLS: boolPtr(true), Flow: "xtls-rprx-vision", RealityPublicKey: "realPubKeyAbcdef1234567890", RealityShortID: "abcd1234"},
		{Protocol: "vmess", Tag: "vmess-in", Server: "mx.test", Port: 2083, SNI: "ws.mx.test", TLS: boolPtr(true), TransportType: "ws", TransportPath: "/ws-v2", TransportHost: "cdn.mx.test"},
		{Protocol: "trojan", Tag: "trojan-in", Server: "mx.test", Port: 2096, SNI: "mx.test", TLS: boolPtr(true)},
		{Protocol: "hysteria2", Tag: "hy2-in", Server: "mx.test", Port: 4433, SNI: "mx.test", TLS: boolPtr(true), ALPN: []string{"h3"}, ObfsType: "salamander", ObfsPassword: "hy2-obfs-secret-12345", UpMbps: 100, DownMbps: 200},
		{Protocol: "shadowsocks", Tag: "ss-in", Server: "mx.test", Port: 8388, Method: "2022-blake3-aes-128-gcm", ServerPassword: ssServerKey},
	}
	c.Register(M{
		"id":            "node_matrix",
		"name":          "七协议全栈节点",
		"region":        "jp",
		"location":      "东京",
		"connection":    M{"address": "100.70.0.40"},
		"endpoints":     endpoints,
		"template_hash": strings.Repeat("a", 64),
		"image_digest":  "sha256:" + strings.Repeat("b", 64),
		"group_id":      "grp_matrix",
		"group_name":    "全协议矩阵组",
	})
	c.Register(M{
		"id":            "node_vless_only",
		"name":          "纯VLESS节点",
		"region":        "us",
		"location":      "美西",
		"connection":    M{"address": "100.70.0.41"},
		"endpoints":     []Endpoint{{Protocol: "vless", Tag: "vless-only-in", Server: "vless.test", Port: 443, SNI: "learn.microsoft.com", TLS: boolPtr(true), Flow: "xtls-rprx-vision", RealityPublicKey: "vlessOnlyPubKey123456", RealityShortID: "0011"}},
		"template_hash": strings.Repeat("a", 64),
		"image_digest":  "sha256:" + strings.Repeat("b", 64),
		"group_id":      "grp_vless",
		"group_name":    "VLESS专项组",
	})
	markTestEndpointsVerified(c)

	w := NewWorker(c, &fakeTransport{})
	c.CreateUser("admin", "matrix-user-create-01", CreateUser{DisplayName: "全协议测试用户", GroupIDs: []string{"grp_matrix"}}, nil)
	w.Step()
	uid := str(Views{c.Settings}.Users()[0]["id"])
	if got := integer(Views{c.Settings}.User(uid)["node_count"]); got != 1 {
		t.Fatalf("expected 1 authorized node, got %d", got)
	}

	// Verify Agent.Render + verifyConfigCredentials handles all 7 protocols.
	dir := t.TempDir()
	template := filepath.Join(dir, "template.json")
	inbounds := make([]M, 0, len(endpoints))
	for _, ep := range endpoints {
		item := M{"type": ep.Protocol, "tag": ep.Tag, "listen_port": ep.Port, "users": []M{}}
		if ep.Method != "" {
			item["method"] = ep.Method
		}
		if ep.ServerPassword != "" {
			item["password"] = ep.ServerPassword
		}
		if ep.TLS != nil && *ep.TLS || ep.Protocol == "anytls" || ep.Protocol == "tuic" {
			item["tls"] = M{"enabled": true, "server_name": ep.SNI}
		}
		inbounds = append(inbounds, item)
	}
	atomicWrite(template, canonical(M{"inbounds": inbounds}), 0600)
	var registeredEps []Endpoint
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		registeredEps = decodeEndpoints(d.Value("SELECT endpoints_json FROM nodes WHERE id='node_matrix'"))
	})
	ns := NodeSettings{
		NodeID: "node_matrix", StateDir: filepath.Join(dir, "state"), SafetyDir: filepath.Join(dir, "safety"),
		ConfigDir: filepath.Join(dir, "config"), TemplateFile: template, ProbeFile: filepath.Join(dir, "missing-probes.json"),
		TemplateHash: hash(read(template)), Image: "ghcr.io/owner/image@sha256:" + strings.Repeat("a", 64),
		EngineBuildID: strings.Repeat("a", 64), Container: "sbctl-test", UID: os.Getuid(), GID: os.Getgid(),
		RevokeFailure: "stop", Endpoints: registeredEps, ProbePort: 31840, ProbeUDPPort: 53190,
	}
	agent := NewAgent(ns, &fakeEngine{s: ns, binding: M{"config_hash": "old", "node_revision": 0, "users": []string{}}})
	agent.Initialize()
	creds := make([]Credential, 0, 7)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		rows := d.Rows("SELECT * FROM credentials WHERE user_id=? AND node_id='node_matrix' AND revoked=0 ORDER BY inbound_id", uid)
		for _, r := range rows {
			secret := mapping(c.Vault.Decrypt(str(r["secret_ciphertext"])))
			creds = append(creds, Credential{
				UserID: uid, Protocol: str(r["protocol"]), CredentialID: str(r["id"]),
				Generation: integer(r["generation"]), Password: str(secret["password"]),
				UUID: nullable(str(secret["uuid"])), InboundID: str(r["inbound_id"]),
			})
		}
	})
	if len(creds) != 7 {
		t.Fatalf("expected 7 credentials across all protocols, got %d", len(creds))
	}
	req := agentRequest(agent, 1, creds, nil)
	agent.Accept(req)
	agent.ApplyOnce()
	renderedCfg := object(read(filepath.Join(ns.ConfigDir, "config.json")))
	for _, raw := range array(renderedCfg["inbounds"]) {
		ib := mapping(raw)
		if len(array(ib["users"])) == 0 {
			t.Fatalf("expected user injected into inbound %v", ib["tag"])
		}
		if str(ib["type"]) == "vless" {
			u0 := mapping(array(ib["users"])[0])
			if str(u0["flow"]) != "xtls-rprx-vision" {
				t.Fatalf("expected vless flow propagated in Agent render: %v", u0)
			}
		}
	}

	// Verify pure Nodelist outputs across all 5 files.
	tok := strings.Split(str(c.SubscriptionLink("admin", "matrix-sub-link-01", uid)["url"]), "/")[4]
	surge := string(c.Public.Read(tok, "surge.conf"))
	for _, banned := range []string{"[General]", "[Proxy]", "[Proxy Group]", "[Rule]", "DIRECT", " = vless,"} {
		if strings.Contains(surge, banned) {
			t.Fatalf("unexpected non-nodelist or vless token %q in surge.conf:\n%s", banned, surge)
		}
	}
	for _, required := range []string{"= anytls,", "= tuic-v5,", "= vmess,", "= trojan,", "= hysteria2,", "= ss, mx.test, 8388, encrypt-method=2022-blake3-aes-128-gcm, password=" + ssServerKey + ":"} {
		if !strings.Contains(surge, required) {
			t.Fatalf("missing surge nodelist entry %q in:\n%s", required, surge)
		}
	}

	for _, fileName := range []string{"mihomo.yaml", "proxies.yaml"} {
		var doc M
		check(yaml.Unmarshal(c.Public.Read(tok, fileName), &doc))
		if len(doc) != 1 || doc["proxy-groups"] != nil || doc["rules"] != nil {
			t.Fatalf("%s must contain only proxies: %v", fileName, doc)
		}
		plist := array(doc["proxies"])
		if len(plist) != 7 {
			t.Fatalf("%s expected 7 proxies, got %d", fileName, len(plist))
		}
		foundVLESS := false
		for _, item := range plist {
			p := mapping(item)
			if p["type"] == "vless" {
				foundVLESS = true
				ro := mapping(p["reality-opts"])
				if str(ro["public-key"]) != "realPubKeyAbcdef1234567890" || str(ro["short-id"]) != "abcd1234" || str(p["flow"]) != "xtls-rprx-vision" {
					t.Fatalf("unexpected vless reality fields in %s: %v", fileName, p)
				}
			}
		}
		if !foundVLESS {
			t.Fatalf("missing vless in %s", fileName)
		}
	}

	var sbDoc M
	check(json.Unmarshal(c.Public.Read(tok, "sing-box.json"), &sbDoc))
	if len(sbDoc) != 1 || sbDoc["route"] != nil || sbDoc["inbounds"] != nil || sbDoc["log"] != nil {
		t.Fatalf("sing-box.json must contain only outbounds: %v", sbDoc)
	}
	if len(array(sbDoc["outbounds"])) != 7 {
		t.Fatalf("expected 7 sing-box outbounds, got %d", len(array(sbDoc["outbounds"])))
	}

	rawV2, err := base64.StdEncoding.DecodeString(string(c.Public.Read(tok, "v2ray.txt")))
	check(err)
	lines := strings.Split(strings.TrimSpace(string(rawV2)), "\n")
	if len(lines) != 7 {
		t.Fatalf("expected 7 URIs in v2ray.txt, got %d: %s", len(lines), string(rawV2))
	}
	for _, scheme := range []string{"anytls://", "tuic://", "vless://", "vmess://", "trojan://", "hysteria2://", "ss://"} {
		if !strings.Contains(string(rawV2), scheme) {
			t.Fatalf("missing scheme %s in decoded v2ray.txt: %s", scheme, string(rawV2))
		}
	}
	if !strings.Contains(string(rawV2), "pbk=realPubKeyAbcdef1234567890") || !strings.Contains(string(rawV2), "sid=abcd1234") {
		t.Fatalf("missing vless reality params in v2ray.txt: %s", string(rawV2))
	}

	// Verify VLESS-only user emits explicit Surge comment instead of failing or adding rules.
	c.CreateUser("admin", "vless-only-user-01", CreateUser{DisplayName: "纯VLESS用户", GroupIDs: []string{"grp_vless"}}, nil)
	w.Step()
	var vlessUID string
	for _, u := range (Views{c.Settings}).Users() {
		if str(u["display_name"]) == "纯VLESS用户" {
			vlessUID = str(u["id"])
		}
	}
	vlessTok := strings.Split(str(c.SubscriptionLink("admin", "vless-only-link-01", vlessUID)["url"]), "/")[4]
	vlessSurge := string(c.Public.Read(vlessTok, "surge.conf"))
	if strings.TrimSpace(vlessSurge) != "# No Surge-compatible nodes available" {
		t.Fatalf("expected surge comment fallback for VLESS-only user, got %q", vlessSurge)
	}
}
