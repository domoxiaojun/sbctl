package sbctl

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestBootstrapFilesProtectExistingState(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	project, cfg, state := filepath.Join(dir, "project"), filepath.Join(dir, "config"), filepath.Join(dir, "state")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	draft := NodeDraft{ID: "node_boot", ConfigDir: cfg, Connection: NodeConnection{Address: "100.70.0.99"}, PublicHost: "node.example.test"}
	tls := &BootstrapAnyTLS{Port: 8443, CertificatePath: "/etc/ssl/certificate $X.pem", KeyPath: "/etc/private/it's-a-key.pem"}
	// Exercise the rendered command's actual file-preparation phase in a temp
	// volume. Starting Compose and checking the host are separate Linux steps.
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skip("sh not available on host")
	}
	prepare := func(code string) error {
		source := nodeInstallCommand("https://controller.example.test", code, draft, NodeBootstrapOptions{AnyTLS: tls}, bootstrapImage)
		source = strings.Replace(source, "project_dir=/opt/sbctl/node-deployment\nstate_dir=/var/lib/sing-box/sbctl", "project_dir=$TEST_PROJECT\nstate_dir=$TEST_STATE", 1)
		source = strings.Replace(source, "\nrun_bootstrap\nSBCTL_NODE_INSTALL\n", "\nprepare_files\nSBCTL_NODE_INSTALL\n", 1)
		cmd := exec.Command("sh")
		cmd.Stdin = strings.NewReader(source)
		cmd.Env = append(os.Environ(), "TEST_PROJECT="+project, "TEST_STATE="+state)
		return cmd.Run()
	}
	mustWrite := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	mustRead := func(path string) string {
		t.Helper()
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	if err := os.Mkdir(cfg, 0700); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(cfg, "config.json")
	mustWrite(config, "existing")
	if prepare("one") == nil || mustRead(config) != "existing" {
		t.Fatal("unowned state was adopted")
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if err := prepare("one"); err != nil {
		t.Fatal(err)
	}
	rawBootCfg := mustRead(config)
	if !strings.Contains(rawBootCfg, "\n  \"inbounds\"") || !strings.Contains(rawBootCfg, `"users": []`) || !strings.Contains(rawBootCfg, `"certificate_path": "/run/sbctl-tls/cert.pem"`) {
		t.Fatal("bootstrap did not write an authenticated pretty-printed TLS template")
	}
	compose := mustRead(filepath.Join(project, "compose.yaml"))
	if strings.Count(compose, "read_only: true") != 2 || !strings.Contains(compose, "certificate $$X.pem") || !strings.Contains(compose, bootstrapImage) {
		t.Fatal("missing read-only bind or pinned image")
	}
	env := filepath.Join(project, ".env")
	if mustRead(env) != "SBCTL_REGISTRATION_CODE=one\n" {
		t.Fatal("initial code")
	}
	if err := prepare("two"); err != nil || mustRead(env) != "SBCTL_REGISTRATION_CODE=two\n" {
		t.Fatal("unregistered code renewal", err)
	}
	mustWrite(filepath.Join(state, "agent.json"), "registered")
	mustWrite(config, "operator edit")
	if err := prepare("three"); err != nil || mustRead(config) != "operator edit" || mustRead(env) != "SBCTL_REGISTRATION_CODE=two\n" {
		t.Fatal("registered retry changed configured identity", err)
	}
	if err := os.Remove(config); err != nil {
		t.Fatal(err)
	}
	if prepare("three") == nil {
		t.Fatal("missing config with previous state must stop")
	}
}

func TestBootstrapEnrollmentRenewalAndInspect(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	draft := draftFor(c)
	draft.ID = "node_boot"
	draft.Connection.Address = "100.70.0.99"
	draft.PublicHost = "node.example.test"
	tls := &BootstrapAnyTLS{Port: 443, CertificatePath: "/etc/tls/site.pem", KeyPath: "/etc/tls/site.key"}
	options := NodeBootstrapOptions{AnyTLS: tls, TrafficInterface: "ens3"}
	firstImage := "ghcr.io/domoxiaojun/sing-box@sha256:" + strings.Repeat("a", 64)
	c.Settings.AgentImage = firstImage
	enroll := c.EnrollNode("owner", "enroll-bootstrap-001", draft, nil, "https://admin.test", options)
	old := str(enroll["registration_code"])
	c.Settings.AgentImage = bootstrapImage
	if !strings.Contains(str(enroll["compose_yaml"]), `SBCTL_TRAFFIC_INTERFACE: "ens3"`) || !strings.Contains(str(enroll["compose_yaml"]), firstImage) || str(c.EnrollNode("owner", "enroll-bootstrap-001", draft, nil, "https://admin.test", options)["install_command"]) != str(enroll["install_command"]) {
		t.Fatal("controller image policy changed a saved enrollment")
	}
	if !strings.Contains(str(enroll["install_command"]), old) || !strings.Contains(str(enroll["install_command"]), "/run/sbctl-tls/key.pem") {
		t.Fatal("missing deployment recipe")
	}
	renewed := c.CreateAgentRegistration("owner", "renew-bootstrap-0001", draft.ID)
	code := str(renewed["registration_code"])
	if code == old || str(renewed["install_command"]) != strings.ReplaceAll(str(enroll["install_command"]), old, code) {
		t.Fatal("renewal changed deployment")
	}
	reg := M{"node_id": draft.ID, "registration_code": old, "public_key": strings.Repeat("a", 40)}
	expectFault(t, "AGENT_REGISTRATION_INVALID", func() { c.AgentRegister(reg, "100.70.0.99") })
	reg["registration_code"] = code
	c.AgentRegister(reg, "100.70.0.99")
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		b := bootstrapDeploymentFor(d, draft.ID)
		if b.InspectionID == "" || d.Value("SELECT state FROM node_jobs WHERE kind='inspect' AND id=? AND node_id=?", b.InspectionID, draft.ID) != "queued" {
			t.Fatal("auto inspection was not queued")
		}
	})
	expectFault(t, "COMPOSE_CHANGE_REQUIRED", func() {
		c.SubmitNodeJob("owner", "update-bootstrap-001", NodeJobInput{Kind: "configure", Draft: draft, DesiredImage: "registry.example/node:latest"})
	})
}

func TestBootstrapCertificatePreflight(t *testing.T) {
	t.Parallel()
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("OpenSSL unavailable")
	}
	dir := t.TempDir()
	tls := &BootstrapAnyTLS{Port: 443, CertificatePath: filepath.Join(dir, "cert.pem"), KeyPath: filepath.Join(dir, "key.pem")}
	// The certificate and key never leave this temporary VPS-side filesystem.
	cmd := exec.Command("openssl", "req", "-x509", "-newkey", "ec", "-pkeyopt", "ec_paramgen_curve:P-256", "-nodes", "-days", "1", "-subj", "/CN=node.example.test", "-addext", "subjectAltName=DNS:node.example.test", "-keyout", tls.KeyPath, "-out", tls.CertificatePath)
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
	validate := func(host string) error {
		draft := NodeDraft{ID: "node_tls", PublicHost: host, ConfigDir: "/etc/sing-box", Connection: NodeConnection{Address: "100.70.0.99"}}
		script := nodeInstallCommand("https://admin.test", "test-code", draft, NodeBootstrapOptions{AnyTLS: tls}, bootstrapImage)
		script = strings.Replace(script, "\nrun_bootstrap\nSBCTL_NODE_INSTALL\n", "\nvalidate_tls\nSBCTL_NODE_INSTALL\n", 1)
		cmd := exec.Command("sh")
		cmd.Stdin = strings.NewReader(script)
		return cmd.Run()
	}
	if err := validate("node.example.test"); err != nil {
		t.Fatalf("valid certificate rejected: %v", err)
	}
	if validate("other.example.test") == nil {
		t.Fatal("wrong domain accepted")
	}
	if err := exec.Command("openssl", "genpkey", "-algorithm", "EC", "-pkeyopt", "ec_paramgen_curve:P-256", "-out", tls.KeyPath).Run(); err != nil {
		t.Fatal(err)
	}
	if validate("node.example.test") == nil {
		t.Fatal("unrelated private key accepted")
	}
}

func TestBootstrapAcceptsOnlyPinnedNodeRepository(t *testing.T) {
	t.Parallel()
	if pinnedNodeImage("") != bootstrapImage {
		t.Fatal("missing default image")
	}
	for _, image := range []string{"ghcr.io/domoxiaojun/sing-box:latest", "ghcr.io/else/sing-box@sha256:" + strings.Repeat("b", 64), bootstrapImage + "\n"} {
		expectFault(t, "CONFIG_INVALID", func() { pinnedNodeImage(image) })
	}
}

func TestBootstrapTrafficInterfaceRequiresAnExplicitLinuxName(t *testing.T) {
	t.Parallel()
	c := testControl(t)
	draft := draftFor(c)
	if strings.Contains(renderSingleContainerCompose("https://admin.test", draft.ID, "test", draft, NodeBootstrapOptions{}, bootstrapImage), "SBCTL_TRAFFIC_INTERFACE") {
		t.Fatal("unconfigured interface was enabled")
	}
	for _, value := range []string{".", "..", "ens/3", "eth0\nother", "0123456789abcdef"} {
		expectFault(t, "INVALID_REQUEST", func() {
			c.EnrollNode("owner", "enroll-invalid-interface", draft, nil, "https://admin.test", NodeBootstrapOptions{TrafficInterface: value})
		})
	}
}
