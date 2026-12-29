package sbctl

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"strings"
	"testing"
	"time"
)

func verifyCatalogOnlyProbes(t *testing.T, c *Control, w *Worker) {
	t.Helper()
	// 6. Unmanaged node_catalog fallback: node with empty endpoints_json still probes active proxy inbounds and skips direct.
	ln2, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen tcp 2: %v", err)
	}
	defer ln2.Close()
	go func() {
		for {
			conn, err := ln2.Accept()
			if err != nil {
				return
			}
			_ = conn.Close()
		}
	}()
	tcpPort2 := ln2.Addr().(*net.TCPAddr).Port
	cat := ProtocolCatalog{
		NodeID:    "node_hk",
		Hash:      strings.Repeat("d", 64),
		CheckedAt: now(),
		Items: []ProtocolItem{
			{InboundID: "inb_direct", Tag: "fwd-direct", Protocol: "direct", Port: tcpPort2, Enabled: true},
			{InboundID: "inb_unmanaged_ss", Tag: "ss2022", Protocol: "shadowsocks", Port: tcpPort2, Enabled: true},
			{InboundID: "inb_unmanaged_vless", Tag: "vless-reality", Protocol: "vless", Port: tcpPort2, Enabled: true, TLS: true},
		},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("UPDATE nodes SET endpoints_json='[]',public_host='127.0.0.1' WHERE id='node_hk'")
		d.Exec("INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at", "node_hk", string(canonical(cat)), now())
	})
	unmanagedProbe := c.ProbeNodeEndpoints("admin", "v19-probe-unmanaged-0001", "node_hk")
	if str(unmanagedProbe["status"]) != "ok" {
		t.Fatalf("expected ok status probing unmanaged catalog endpoints, got %#v", unmanagedProbe)
	}
	unmanagedEntries := unmanagedProbe["entries"].([]M)
	if len(unmanagedEntries) != 2 {
		t.Fatalf("expected 2 proxy entries (skipping direct), got %d: %#v", len(unmanagedEntries), unmanagedEntries)
	}

	// 7. Worker background auto-probe and auto-TLS check must include nodes whose
	// active proxy inbounds come solely from node_catalog (empty endpoints_json).
	privKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("generate key: %v", err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(60 * 24 * time.Hour),
		KeyUsage:     x509.KeyUsageKeyEncipherment | x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	derBytes, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &privKey.PublicKey, privKey)
	if err != nil {
		t.Fatalf("create cert: %v", err)
	}
	tlsLn, err := tls.Listen("tcp", "127.0.0.1:0", &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{derBytes}, PrivateKey: privKey}},
	})
	if err != nil {
		t.Fatalf("tls listen: %v", err)
	}
	defer tlsLn.Close()
	go func() {
		for {
			conn, err := tlsLn.Accept()
			if err != nil {
				return
			}
			_ = conn.(*tls.Conn).Handshake()
			_ = conn.Close()
		}
	}()
	tlsPort := tlsLn.Addr().(*net.TCPAddr).Port
	catWithTLS := ProtocolCatalog{
		NodeID:    "node_hk",
		Hash:      strings.Repeat("e", 64),
		CheckedAt: now(),
		Items: []ProtocolItem{
			{InboundID: "inb_unmanaged_ss", Tag: "ss2022", Protocol: "shadowsocks", Port: tcpPort2, Enabled: true},
			{InboundID: "inb_unmanaged_anytls", Tag: "anytls-in", Protocol: "anytls", Port: tlsPort, Enabled: true, TLS: true},
		},
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		d.Exec("DELETE FROM meta WHERE key IN ('endpoint-probe:node_hk','tls-check:node_hk')")
		d.Exec("DELETE FROM node_probe_history WHERE node_id='node_hk'")
		d.Exec("INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at", "node_hk", string(canonical(catWithTLS)), now())
		d.Exec("INSERT INTO agents(node_id,token_hash,public_key,version,capabilities_json,last_seen,state) VALUES ('node_hk','tok-hash','pub','0.19.2','{}',?,'online') ON CONFLICT(node_id) DO UPDATE SET state='online',last_seen=excluded.last_seen", now())
	})
	w.probeRunning.Store(true)
	w.runAutoEndpointProbe(context.Background())
	w.tlsCheckRunning.Store(true)
	w.runAutoTLSCheck(context.Background())

	var autoProbeRaw, autoTLSRaw string
	var histCount int64
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		autoProbeRaw = str(d.Value("SELECT value FROM meta WHERE key='endpoint-probe:node_hk'"))
		autoTLSRaw = str(d.Value("SELECT value FROM meta WHERE key='tls-check:node_hk'"))
		histCount = integer(d.Value("SELECT COUNT(*) FROM node_probe_history WHERE node_id='node_hk'"))
	})
	if autoProbeRaw == "" || histCount != 1 {
		t.Fatalf("expected runAutoEndpointProbe to probe catalog-only node, meta=%q histCount=%d", autoProbeRaw, histCount)
	}
	if str(object([]byte(autoProbeRaw))["status"]) != "ok" {
		t.Fatalf("expected ok auto probe status, got %s", autoProbeRaw)
	}
	if autoTLSRaw == "" {
		t.Fatalf("expected runAutoTLSCheck to probe catalog-only TLS node, got empty meta")
	}
	tlsEntries := array(object([]byte(autoTLSRaw))["entries"])
	if len(tlsEntries) != 1 || str(mapping(tlsEntries[0])["tag"]) != "anytls-in" || str(mapping(tlsEntries[0])["status"]) != "ok" {
		t.Fatalf("expected 1 ok TLS entry for anytls-in, got %s", autoTLSRaw)
	}
}
