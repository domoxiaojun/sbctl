package sbctl

import (
	"github.com/pelletier/go-toml/v2"

	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func httpCall(handler http.Handler, method, path string, body any, peer, bearerTok, origin, csrf, key string, cookie *http.Cookie) *httptest.ResponseRecorder {
	var r *http.Request
	if body != nil {
		r = httptest.NewRequest(method, path, bytes.NewReader(canonical(body)))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	if peer != "" {
		r.RemoteAddr = peer
	} else {
		r.RemoteAddr = "127.0.0.1:41000"
	}
	if bearerTok != "" {
		r.Header.Set("Authorization", "Bearer "+bearerTok)
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	if csrf != "" {
		r.Header.Set("X-CSRF-Token", csrf)
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if cookie != nil {
		r.AddCookie(cookie)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, r)
	return w
}

func loginSessionHTTP(t *testing.T, handler http.Handler, loginName, password, totpCode string) (*http.Cookie, string, *httptest.ResponseRecorder) {
	t.Helper()
	payload := M{"login_name": loginName, "password": password}
	if totpCode != "" {
		payload["totp_code"] = totpCode
	}
	rec := httpCall(handler, "POST", "/api/v1/session", payload, "", "", "https://admin.test", "", "", nil)
	var ck *http.Cookie
	for _, c := range rec.Result().Cookies() {
		if c.Name == CookieName {
			ck = c
		}
	}
	var csrf string
	if rec.Code == 200 {
		csrf = str(object(rec.Body.Bytes())["csrf_token"])
	}
	return ck, csrf, rec
}

func makeSelfSignedTLSCert(t *testing.T, notBefore, notAfter time.Time) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	check(err)
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 62))
	check(err)
	tmpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: "localhost"},
		NotBefore:    notBefore,
		NotAfter:     notAfter,
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		DNSNames:     []string{"localhost"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	check(err)
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}
}

func TestProductionMultiProtocolBootstrapAndMountDir(t *testing.T) {
	c := testControl(t)
	dir := t.TempDir()
	project, cfg, state := filepath.Join(dir, "project"), filepath.Join(dir, "config"), filepath.Join(dir, "state")
	check(os.Mkdir(project, 0700))

	draft := draftFor(c)
	draft.ID = "node_multi"
	draft.ConfigDir = "/etc/sing-box"
	draft.Connection.Address = "100.70.0.123"
	draft.PublicHost = "multi.example.test"

	// 端口冲突应直接返回 422 INVALID_REQUEST
	expectFault(t, "INVALID_REQUEST", func() {
		c.EnrollNode("owner", "enroll-conflict-0001", draft, nil, "https://admin.test", NodeBootstrapOptions{
			Presets: []BootstrapInboundPreset{
				{Protocol: "vless_reality", Port: 443},
				{Protocol: "shadowsocks_2022", Port: 443},
			},
		})
	})

	opts := NodeBootstrapOptions{
		AnyTLS: &BootstrapAnyTLS{
			Port:            0,
			CertificatePath: "/etc/letsencrypt/live/multi.example.test/fullchain.pem",
			KeyPath:         "/etc/letsencrypt/live/multi.example.test/privkey.pem",
			MountDir:        true,
		},
		Presets: []BootstrapInboundPreset{
			{Protocol: "vless_reality", Port: 443, HandshakeServer: "www.microsoft.com"},
			{Protocol: "shadowsocks_2022", Port: 8388, Method: "2022-blake3-aes-128-gcm"},
			{Protocol: "tuic", Port: 8443},
		},
	}
	enrolled := c.EnrollNode("owner", "enroll-multi-000001", draft, nil, "https://admin.test", opts)

	// 验证 render 出的 compose_yaml 挂载 /etc/letsencrypt 目录
	composeStr := str(enrolled["compose_yaml"])
	if !strings.Contains(composeStr, "/etc/letsencrypt") {
		t.Fatalf("expected /etc/letsencrypt directory mount in compose_yaml:\n%s", composeStr)
	}

	// 运行 install_command 的 prepare_files 阶段检查实际落盘的 compose.yaml 与 config.json
	source := str(enrolled["install_command"])
	source = strings.Replace(source, "project_dir=/opt/sbctl/node-deployment\nstate_dir=/var/lib/sing-box/sbctl", "project_dir=$TEST_PROJECT\nstate_dir=$TEST_STATE", 1)
	source = strings.ReplaceAll(source, "/etc/sing-box", cfg)
	source = strings.Replace(source, "\nrun_bootstrap\nSBCTL_NODE_INSTALL\n", "\nprepare_files\nSBCTL_NODE_INSTALL\n", 1)
	cmd := exec.Command("sh")
	cmd.Stdin = strings.NewReader(source)
	cmd.Env = append(os.Environ(), "TEST_PROJECT="+project, "TEST_STATE="+state)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("prepare_files failed: %v\n%s", err, string(out))
	}

	rawCfg, err := os.ReadFile(filepath.Join(cfg, "config.json"))
	check(err)
	parsedCfg := object(rawCfg)
	inbounds := array(parsedCfg["inbounds"])
	if len(inbounds) != 3 {
		t.Fatalf("expected 3 preset inbounds (Port=0 AnyTLS omitted), got %d: %s", len(inbounds), string(rawCfg))
	}
	if !strings.Contains(string(rawCfg), `"type":"vless"`) || !strings.Contains(string(rawCfg), `"type":"shadowsocks"`) || !strings.Contains(string(rawCfg), `"type":"tuic"`) {
		t.Fatalf("missing expected preset inbound types in config.json: %s", string(rawCfg))
	}
	if !strings.Contains(string(rawCfg), `/etc/letsencrypt/live/multi.example.test/fullchain.pem`) {
		t.Fatalf("expected letsencrypt symlink target preserved in TUIC TLS config: %s", string(rawCfg))
	}

	// NodeConfig 对敏感预设密钥脱敏，且续期注册码保持预设一致
	nodeCfg := c.NodeConfig("node_multi")
	nodeCfgJSON := string(canonical(nodeCfg))
	if strings.Contains(nodeCfgJSON, "server_password") || strings.Contains(nodeCfgJSON, "private_key") {
		t.Fatalf("expected NodeConfig to redact preset secrets: %s", nodeCfgJSON)
	}
	renewed := c.CreateAgentRegistration("owner", "renew-multi-0000001", "node_multi")
	if !strings.Contains(str(renewed["install_command"]), `"type":"vless"`) {
		t.Fatal("renewed registration did not preserve multi-protocol presets")
	}

	// 测试 AllowedAgentImagePrefixes 自定义前缀镜像策略
	cfgPath := filepath.Join(t.TempDir(), "server.toml")
	customSettings := c.Settings
	customSettings.AgentImage = "registry.internal.test/team/sing-box@sha256:" + strings.Repeat("c", 64)
	customSettings.AllowedAgentImagePrefixes = []string{"registry.internal.test/team/sing-box"}
	cfgBytes, err := toml.Marshal(customSettings)
	check(err)
	atomicWrite(cfgPath, cfgBytes, 0600)
	t.Setenv("SBCTL_CONFIG", cfgPath)
	loaded := LoadSettings()
	if pinnedNodeImageWithPrefixes(loaded.AgentImage, loaded.AllowedAgentImagePrefixes) != loaded.AgentImage {
		t.Fatal("expected custom allowed agent image prefix to validate")
	}
	expectFault(t, "CONFIG_INVALID", func() {
		pinnedNodeImageWithPrefixes("evil.registry.test/sing-box@sha256:"+strings.Repeat("d", 64), loaded.AllowedAgentImagePrefixes)
	})
}
