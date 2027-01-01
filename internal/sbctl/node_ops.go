package sbctl

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

var blockedPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),      // CGNAT & Alibaba Cloud metadata (100.100.100.200/32)
	netip.MustParsePrefix("192.0.0.0/24"),       // IETF protocol assignments
	netip.MustParsePrefix("192.0.2.0/24"),       // TEST-NET-1
	netip.MustParsePrefix("192.88.99.0/24"),     // 6to4 relay anycast
	netip.MustParsePrefix("198.18.0.0/15"),      // Benchmarking
	netip.MustParsePrefix("198.51.100.0/24"),    // TEST-NET-2
	netip.MustParsePrefix("203.0.113.0/24"),     // TEST-NET-3
	netip.MustParsePrefix("240.0.0.0/4"),        // Reserved for future use
	netip.MustParsePrefix("::/96"),              // IPv4-compatible IPv6
	netip.MustParsePrefix("::ffff:0:0:0/96"),    // IPv4-translated
	netip.MustParsePrefix("64:ff9b::/96"),       // NAT64 well-known
	netip.MustParsePrefix("64:ff9b:1::/48"),     // NAT64 local-use
	netip.MustParsePrefix("100::/64"),           // Discard-Only
	netip.MustParsePrefix("2001::/23"),          // IETF protocol assignments (incl. Teredo)
	netip.MustParsePrefix("2001:db8::/32"),      // Documentation
	netip.MustParsePrefix("2002::/16"),          // 6to4
	netip.MustParsePrefix("fec0::/10"),          // Deprecated site-local
	netip.MustParsePrefix("fd00:ec2::254/128"),  // AWS EC2 IPv6 IMDS
}

func newPublicOnlyDialer(timeout time.Duration, blockMsg string) *net.Dialer {
	dialer := &net.Dialer{Timeout: timeout}
	dialer.Control = func(network, address string, rawConn syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return errors.New("目标地址无效")
		}
		addr, err := netip.ParseAddr(host)
		if err != nil || isBlockedTLSProbeIP(addr) {
			return errors.New(blockMsg)
		}
		return nil
	}
	return dialer
}

type safeOutboundClientConfig struct {
	DialTimeout           time.Duration
	TLSHandshakeTimeout   time.Duration
	ResponseHeaderTimeout time.Duration
	Timeout               time.Duration
	BlockMessage          string
	CheckRedirect         func(*http.Request, []*http.Request) error
}

func newSafeOutboundHTTPClient(customTransport http.RoundTripper, cfg safeOutboundClientConfig) http.Client {
	transport := customTransport
	if transport == nil {
		dialer := newPublicOnlyDialer(cfg.DialTimeout, cfg.BlockMessage)
		transport = &http.Transport{
			DialContext:           dialer.DialContext,
			TLSHandshakeTimeout:   cfg.TLSHandshakeTimeout,
			ResponseHeaderTimeout: cfg.ResponseHeaderTimeout,
		}
	}
	checkRedirect := cfg.CheckRedirect
	if checkRedirect == nil {
		checkRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	}
	return http.Client{
		Timeout:       cfg.Timeout,
		Transport:     transport,
		CheckRedirect: checkRedirect,
	}
}

func isBlockedTLSProbeIP(addr netip.Addr) bool {
	addr = addr.Unmap()
	if !addr.IsValid() ||
		addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() {
		return true
	}
	for _, pfx := range blockedPublicPrefixes {
		if pfx.Contains(addr) {
			return true
		}
	}
	return false
}

// isAmbiguousNumericHost rejects octal/hex/single-integer IPv4 forms (e.g.
// 0177.0.0.1, 0x7f000001, 2130706433) that could bypass naive IP checks.
func isAmbiguousNumericHost(host string) bool {
	if host == "" {
		return false
	}
	if _, err := netip.ParseAddr(host); err == nil {
		return false
	}
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return false
	}
	allNumeric := true
	for _, p := range parts {
		if p == "" {
			return false
		}
		if strings.HasPrefix(p, "0x") || strings.HasPrefix(p, "0X") {
			if _, err := strconv.ParseUint(p[2:], 16, 64); err != nil {
				allNumeric = false
				break
			}
			continue
		}
		if _, err := strconv.ParseUint(p, 0, 64); err != nil {
			allNumeric = false
			break
		}
	}
	return allNumeric
}

func isDisallowedPublicHost(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "%*/\\@# \t\r\n\x00") {
		return true
	}
	host := strings.TrimSuffix(strings.ToLower(strings.Trim(trimmed, "[]")), ".")
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	if isAmbiguousNumericHost(host) {
		return true
	}
	if addr, err := netip.ParseAddr(host); err == nil {
		return isBlockedTLSProbeIP(addr)
	}
	return false
}

const (
	quicProbeAttempts        = 3
	quicProbeSize            = 1200
	quicProbeVersion  uint32 = 0x1a2a3a4a
)

// buildQUICProbe constructs an RFC 9000 §14.1/§15 padded long-header packet
// with a reserved version so any compliant QUIC server responds with a Version
// Negotiation packet echoing our DCID/SCID without requiring credentials.
func buildQUICProbe() (packet, dcid, scid []byte, err error) {
	dcid = make([]byte, 8)
	scid = make([]byte, 8)
	if _, err = rand.Read(dcid); err != nil {
		return nil, nil, nil, err
	}
	if _, err = rand.Read(scid); err != nil {
		return nil, nil, nil, err
	}
	packet = make([]byte, quicProbeSize)
	packet[0] = 0xc0 // Long header, fixed bit set, Initial type
	binary.BigEndian.PutUint32(packet[1:5], quicProbeVersion)
	packet[5] = byte(len(dcid))
	copy(packet[6:6+len(dcid)], dcid)
	off := 6 + len(dcid)
	packet[off] = byte(len(scid))
	copy(packet[off+1:off+1+len(scid)], scid)
	return packet, dcid, scid, nil
}

func isValidQUICVersionNegotiation(pkt, expectedDCID, expectedSCID []byte) bool {
	if len(pkt) < 7 {
		return false
	}
	// Version Negotiation has Long Header bit (0x80) set and Version == 0.
	if pkt[0]&0x80 == 0 || binary.BigEndian.Uint32(pkt[1:5]) != 0 {
		return false
	}
	dcidLen := int(pkt[5])
	if len(pkt) < 6+dcidLen+1 {
		return false
	}
	replyDCID := pkt[6 : 6+dcidLen]
	scidLen := int(pkt[6+dcidLen])
	if len(pkt) < 6+dcidLen+1+scidLen {
		return false
	}
	replySCID := pkt[7+dcidLen : 7+dcidLen+scidLen]
	// Server echoes client's SCID as reply DCID and client's DCID as reply SCID.
	return bytes.Equal(replyDCID, expectedSCID) && bytes.Equal(replySCID, expectedDCID)
}

func probeQUICAddress(ctx context.Context, dialer *net.Dialer, addr string) (int64, error) {
	conn, err := dialer.DialContext(ctx, "udp", addr)
	if err != nil {
		return 0, err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()

	packet, dcid, scid, err := buildQUICProbe()
	if err != nil {
		return 0, err
	}
	deadline, ok := ctx.Deadline()
	if !ok {
		deadline = time.Now().Add(4 * time.Second)
	}
	slice := max(300*time.Millisecond, time.Until(deadline)/quicProbeAttempts)
	buf := make([]byte, 2048)
	var lastErr error
	for attempt := 0; attempt < quicProbeAttempts; attempt++ {
		if ctx.Err() != nil {
			return 0, ctx.Err()
		}
		sent := time.Now()
		if _, err := conn.Write(packet); err != nil {
			return 0, err
		}
		attemptEnd := sent.Add(slice)
		if attempt == quicProbeAttempts-1 || attemptEnd.After(deadline) {
			attemptEnd = deadline
		}
		_ = conn.SetReadDeadline(attemptEnd)
		for {
			n, err := conn.Read(buf)
			if err != nil {
				if errors.Is(err, syscall.ECONNREFUSED) {
					return 0, errors.New("UDP 端口不可达（connection refused）")
				}
				var ne net.Error
				if errors.As(err, &ne) && ne.Timeout() {
					lastErr = errors.New("QUIC 探测超时（未收到 Version Negotiation 响应）")
					break
				}
				return 0, err
			}
			if isValidQUICVersionNegotiation(buf[:n], dcid, scid) {
				return max(int64(1), time.Since(sent).Milliseconds()), nil
			}
		}
	}
	if lastErr == nil {
		lastErr = errors.New("QUIC 探测超时")
	}
	return 0, lastErr
}

func (c *Control) NodeLedger(id string) M {
	validIdentity(id)
	var tlsRaw string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=?", id) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		tlsRaw = str(d.Value("SELECT value FROM meta WHERE key=?", "tls-check:"+id))
	})
	out := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}.NodeLedgerStatus(id)
	if tlsRaw != "" {
		out["tls_check"] = object([]byte(tlsRaw))
	} else {
		out["tls_check"] = nil
	}
	return out
}

func (c *Control) ReplaceNodeLedger(actor, key, id, previousID, newID string) M {
	validIdentity(id)
	validIdentity(previousID)
	validIdentity(newID)
	path := "/nodes/" + id + "/ledger/replace"
	reqBody := M{"previous_ledger_id": previousID, "ledger_id": newID}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		var conn NodeConnection
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			if out = c.replay(d, actor, key, path, reqBody); out != nil {
				return
			}
			node := d.One("SELECT connection_json FROM nodes WHERE id=?", id)
			if node == nil {
				fail("NOT_FOUND", "节点不存在", 404)
			}
			conn = parseConnection(object([]byte(str(node["connection_json"]))))
		})
		if out != nil {
			return
		}

		t := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
		if !exists(t.Path) {
			fail("LEDGER_REPLACEMENT_INVALID", "主控尚未初始化流量库", 409)
		}
		var fallback *Snapshot
		status := t.NodeLedgerStatus(id)
		pending := mapping(status["pending_replacement"])
		if str(pending["previous_ledger_id"]) != previousID || str(pending["new_ledger_id"]) != newID {
			var snap Snapshot
			decode(canonical((AgentTransport{Control: c}).Call(conn, nil, true)), &snap)
			fallback = &snap
		}
		out = t.AcceptPendingReplacement(id, previousID, newID, fallback)
		c.hub().publishTelemetry(t)
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "telemetry:"+id)
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "replace_node_ledger", id, fmt.Sprintf("确认节点账本换代 %s -> %s", previousID, newID))
		})
	})
	return out
}

func (c *Control) CheckNodeTLS(actor, key, id string) M {
	validIdentity(id)
	path := "/nodes/" + id + "/tls-check"
	reqBody := M{"node_id": id}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
		})
		if out != nil {
			return
		}
		out = c.probeNodeTLS(id)
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "check_node_tls", id, fmt.Sprintf("检测节点 TLS 证书状态: %s", out["status"]))
		})
	})
	return out
}

func nodeFallbackHost(row M) string {
	mode := normalizeSubscriptionAddressMode(str(row["subscription_address_mode"]))
	var order []string
	switch mode {
	case "ipv4_only":
		order = []string{"public_ipv4", "public_host", "public_ipv6", "management_address"}
	case "ipv6_only":
		order = []string{"public_ipv6", "public_host", "public_ipv4", "management_address"}
	default:
		order = []string{"public_host", "public_ipv4", "public_ipv6", "management_address"}
	}
	for _, key := range order {
		if v := str(row[key]); v != "" {
			return v
		}
	}
	return ""
}

func applyNodeProbeAddressMode(endpoints []Endpoint, row M, fallbackHost string) []Endpoint {
	publicHost := str(row["public_host"])
	publicIPv4 := str(row["public_ipv4"])
	publicIPv6 := str(row["public_ipv6"])
	mode := normalizeSubscriptionAddressMode(str(row["subscription_address_mode"]))
	out := make([]Endpoint, len(endpoints))
	for i, ep := range endpoints {
		if ep.Server == "" {
			ep.Server = fallbackHost
		}
		if ep.SNI == "" {
			if ep.Server != "" && !isIPLiteral(ep.Server) {
				ep.SNI = ep.Server
			} else if publicHost != "" && !isIPLiteral(publicHost) {
				ep.SNI = publicHost
			}
		}
		switch mode {
		case "ipv4_only":
			if publicIPv4 != "" {
				ep.Server = publicIPv4
			}
		case "ipv6_only":
			if publicIPv6 != "" {
				ep.Server = publicIPv6
			}
		}
		out[i] = ep
	}
	return out
}

func mergeCatalogProbeTargets(endpoints []Endpoint, catalogRaw, fallbackHost string) []Endpoint {
	if catalogRaw == "" {
		return endpoints
	}
	var cat ProtocolCatalog
	if Attempt(func() { decode([]byte(catalogRaw), &cat) }) != nil {
		return endpoints
	}
	seenTag := map[string]bool{}
	seenID := map[string]bool{}
	for _, ep := range endpoints {
		if ep.Tag != "" {
			seenTag[ep.Tag] = true
		}
		if ep.InboundID != "" {
			seenID[ep.InboundID] = true
		}
	}
	for _, item := range cat.Items {
		if !item.Enabled || item.Port < 1 || item.Port > 65535 {
			continue
		}
		if !contains([]string{"anytls", "tuic", "vless", "vmess", "trojan", "hysteria2", "shadowsocks"}, item.Protocol) {
			continue
		}
		if (item.InboundID != "" && seenID[item.InboundID]) || (item.Tag != "" && seenTag[item.Tag]) {
			continue
		}
		// Avoid false TLS SNI failures on unmanaged VLESS Reality inbounds whose
		// handshake server_name is not stored in ProtocolCatalog; plain TCP dial
		// accurately verifies port reachability and RTT.
		tlsCopy := item.TLS && item.Protocol != "vless"
		ep := Endpoint{
			InboundID: item.InboundID,
			Tag:       item.Tag,
			Protocol:  item.Protocol,
			Server:    fallbackHost,
			Port:      item.Port,
			SNI:       fallbackHost,
			TLS:       &tlsCopy,
		}
		endpoints = append(endpoints, ep)
		if item.Tag != "" {
			seenTag[item.Tag] = true
		}
		if item.InboundID != "" {
			seenID[item.InboundID] = true
		}
	}
	return endpoints
}

func resolveNodeProbeTargets(d *DB, id string) ([]Endpoint, string) {
	row := d.One("SELECT endpoints_json,public_host,public_ipv4,public_ipv6,subscription_address_mode,management_address FROM nodes WHERE id=?", id)
	if row == nil {
		fail("NOT_FOUND", "节点不存在", 404)
	}
	fallbackHost := nodeFallbackHost(row)
	catalogRaw := str(d.Value("SELECT catalog_json FROM node_catalog WHERE node_id=?", id))
	targets := mergeCatalogProbeTargets(decodeEndpoints(row["endpoints_json"]), catalogRaw, fallbackHost)
	return applyNodeProbeAddressMode(targets, row, fallbackHost), fallbackHost
}

func (c *Control) probeNodeTLS(id string) M {
	validIdentity(id)
	var endpoints []Endpoint
	var fallbackHost string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		endpoints, fallbackHost = resolveNodeProbeTargets(d, id)
	})

	nowTime := time.Now().UTC()
	nowISO := nowTime.Format(time.RFC3339)

	type probeTask struct {
		ep       Endpoint
		dialHost string
		sni      string
		udp      bool
	}
	tasks := make([]probeTask, 0, len(endpoints))
	for _, ep := range endpoints {
		tlsActive := ep.Protocol == "anytls" || ep.Protocol == "tuic" || ep.Protocol == "hysteria2" || (ep.TLS != nil && *ep.TLS)
		if !tlsActive || ep.RealityPublicKey != "" {
			continue
		}
		dialHost := ep.Server
		if dialHost == "" {
			dialHost = fallbackHost
		}
		if dialHost == "" || ep.Port < 1 || ep.Port > 65535 {
			continue
		}
		sni := ep.SNI
		if sni == "" {
			if _, err := netip.ParseAddr(dialHost); err != nil {
				sni = dialHost
			}
		}
		tasks = append(tasks, probeTask{
			ep:       ep,
			dialHost: dialHost,
			sni:      sni,
			udp:      ep.Protocol == "tuic" || ep.Protocol == "hysteria2",
		})
	}

	type probeOutcome struct {
		entry       M
		status      string
		alertReason string
	}
	results := make([]probeOutcome, len(tasks))
	probeCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for idx, task := range tasks {
		if task.udp {
			results[idx] = probeOutcome{
				entry: M{
					"inbound_id": task.ep.InboundID,
					"tag":        task.ep.Tag,
					"protocol":   task.ep.Protocol,
					"server":     task.dialHost,
					"port":       task.ep.Port,
					"sni":        task.sni,
					"status":     "udp_skipped",
					"error":      "QUIC/UDP 入口跳过 TCP TLS 握手探测",
				},
				status: "ok",
			}
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(i int, t probeTask) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("tls_probe")
			entry := M{
				"inbound_id": t.ep.InboundID,
				"tag":        t.ep.Tag,
				"protocol":   t.ep.Protocol,
				"server":     t.dialHost,
				"port":       t.ep.Port,
				"sni":        t.sni,
			}
			epCtx, epCancel := context.WithTimeout(probeCtx, 5*time.Second)
			defer epCancel()
			dialer := &net.Dialer{Timeout: 5 * time.Second}
			if !c.allowPrivateTLSDial {
				dialer = newPublicOnlyDialer(5*time.Second, "禁止对本机或内网保留地址发起 TLS 证书探测")
			}
			tlsDialer := &tls.Dialer{
				NetDialer: dialer,
				Config: &tls.Config{
					ServerName:         t.sni,
					InsecureSkipVerify: true,
				},
			}
			rawConn, err := tlsDialer.DialContext(epCtx, "tcp", net.JoinHostPort(t.dialHost, strconv.Itoa(t.ep.Port)))
			if err != nil {
				entry["status"] = "error"
				entry["error"] = err.Error()
				entry["trusted"] = false
				results[i] = probeOutcome{
					entry:       entry,
					status:      "error",
					alertReason: fmt.Sprintf("入口 %s (%s:%d) TLS 握手失败: %v", t.ep.Tag, t.dialHost, t.ep.Port, err),
				}
				return
			}
			tlsConn := rawConn.(*tls.Conn)
			certs := tlsConn.ConnectionState().PeerCertificates
			_ = tlsConn.Close()
			if len(certs) == 0 {
				entry["status"] = "error"
				entry["error"] = "对端未返回任何 TLS 证书"
				entry["trusted"] = false
				results[i] = probeOutcome{entry: entry, status: "error"}
				return
			}
			leaf := certs[0]
			intermediates := x509.NewCertPool()
			for _, ic := range certs[1:] {
				intermediates.AddCert(ic)
			}
			verifyHost := t.sni
			if verifyHost == "" {
				verifyHost = t.dialHost
			}
			days := int(math.Floor(leaf.NotAfter.Sub(nowTime).Hours() / 24))
			_, verifyErr := leaf.Verify(x509.VerifyOptions{
				DNSName:       verifyHost,
				Intermediates: intermediates,
				CurrentTime:   nowTime,
			})
			var hostErr error
			if verifyHost != "" {
				hostErr = leaf.VerifyHostname(verifyHost)
			}

			entry["not_after"] = leaf.NotAfter.UTC().Format(time.RFC3339)
			entry["days_remaining"] = days
			entry["issuer"] = leaf.Issuer.CommonName
			if entry["issuer"] == "" && len(leaf.Issuer.Organization) > 0 {
				entry["issuer"] = leaf.Issuer.Organization[0]
			}
			entry["trusted"] = verifyErr == nil

			var st, reason string
			switch {
			case nowTime.After(leaf.NotAfter):
				entry["status"] = "expired"
				entry["error"] = "证书已过期"
				st = "expired"
				reason = fmt.Sprintf("入口 %s (%s) TLS 证书已于 %s 过期", t.ep.Tag, t.sni, entry["not_after"])
			case nowTime.Before(leaf.NotBefore):
				entry["status"] = "error"
				entry["error"] = "证书尚未生效"
				st = "error"
				reason = fmt.Sprintf("入口 %s (%s) TLS 证书尚未生效", t.ep.Tag, t.sni)
			case hostErr != nil:
				entry["status"] = "error"
				entry["error"] = "证书域名不匹配: " + hostErr.Error()
				st = "error"
				reason = fmt.Sprintf("入口 %s (%s) 证书域名不匹配", t.ep.Tag, t.sni)
			case verifyErr != nil && !c.allowPrivateTLSDial:
				entry["status"] = "error"
				entry["error"] = "证书链不受信任: " + verifyErr.Error()
				st = "error"
				reason = fmt.Sprintf("入口 %s (%s) TLS 证书链不受信任", t.ep.Tag, t.sni)
			case days < 14:
				entry["status"] = "expiring"
				st = "expiring"
				reason = fmt.Sprintf("入口 %s (%s) TLS 证书将在 %d 天后到期", t.ep.Tag, t.sni, days)
			default:
				entry["status"] = "ok"
				st = "ok"
			}
			results[i] = probeOutcome{entry: entry, status: st, alertReason: reason}
		}(idx, task)
	}
	wg.Wait()

	entries := make([]M, 0, len(results))
	overall := "ok"
	var alertReason string
	for _, r := range results {
		entries = append(entries, r.entry)
		switch r.status {
		case "expired":
			overall = "expired"
			if r.alertReason != "" {
				alertReason = r.alertReason
			}
		case "error":
			if overall != "expired" {
				overall = "error"
			}
			if alertReason == "" && r.alertReason != "" {
				alertReason = r.alertReason
			}
		case "expiring":
			if overall == "ok" {
				overall = "expiring"
			}
			if alertReason == "" && r.alertReason != "" {
				alertReason = r.alertReason
			}
		}
	}

	out := M{
		"node_id":    id,
		"checked_at": nowISO,
		"status":     overall,
		"entries":    entries,
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		putMeta(d, "tls-check:"+id, string(canonical(out)))
		dedupeKey := "tls-expiry:" + id
		if overall == "expired" || overall == "expiring" || overall == "error" {
			if alertReason == "" {
				alertReason = "检测到节点 TLS 证书异常或握手失败"
			}
			severity := "medium"
			if overall == "expired" {
				severity = "high"
			}
			alert(d, dedupeKey, "节点 TLS 证书需要关注", alertReason, severity, id)
		} else {
			d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", dedupeKey)
		}
	})
	return out
}

const maxNodeProbeHistory = 200

func recordEndpointProbeResult(d *DB, id string, out M) {
	putMeta(d, "endpoint-probe:"+id, string(canonical(out)))
	entries, _ := out["entries"].([]M)
	var minLatency *int64
	reachableCount := 0
	totalTCPCount := 0
	for _, entry := range entries {
		if str(entry["transport"]) != "tcp" {
			continue
		}
		totalTCPCount++
		if boolean(entry["reachable"]) {
			reachableCount++
			if entry["latency_ms"] != nil {
				ms := integer(entry["latency_ms"])
				if minLatency == nil || ms < *minLatency {
					v := ms
					minLatency = &v
				}
			}
		}
	}
	var minLatencyArg any
	if minLatency != nil {
		minLatencyArg = *minLatency
	}
	checkedAt := str(out["checked_at"])
	if checkedAt == "" {
		checkedAt = now()
	}
	d.Exec(
		"INSERT INTO node_probe_history(node_id,status,min_latency_ms,reachable_count,total_tcp_count,checked_at) VALUES (?,?,?,?,?,?)",
		id, str(out["status"]), minLatencyArg, reachableCount, totalTCPCount, checkedAt,
	)
	d.Exec(
		`DELETE FROM node_probe_history WHERE node_id=? AND (checked_at<? OR id NOT IN (
			SELECT id FROM node_probe_history WHERE node_id=? ORDER BY id DESC LIMIT ?
		))`,
		id, nowMinus(48*3600), id, maxNodeProbeHistory,
	)

	dedupeKey := "endpoint-probe:" + id
	streakKey := "endpoint-probe-fail-streak:" + id
	enabled := integer(d.Value("SELECT enabled FROM nodes WHERE id=?", id)) == 1
	if !enabled || totalTCPCount == 0 || reachableCount > 0 {
		putMeta(d, streakKey, "0")
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=? AND state<>'resolved'", dedupeKey)
		return
	}
	streak := integer(d.Value("SELECT value FROM meta WHERE key=?", streakKey)) + 1
	putMeta(d, streakKey, strconv.FormatInt(streak, 10))
	if streak >= 2 {
		alert(d, dedupeKey, "节点代理入口不可达", fmt.Sprintf("连续 %d 次巡检均未连上该节点的 %d 个 TCP/TLS 代理入口，请检查端口放行或 sing-box 运行状态", streak, totalTCPCount), "high", id)
	}
}

func (c *Control) ProbeNodeEndpoints(actor, key, id string) M {
	validIdentity(id)
	path := "/nodes/" + id + "/probe"
	reqBody := M{"node_id": id}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
		})
		if out != nil {
			return
		}
		out = c.probeEndpoints(id)
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			recordEndpointProbeResult(d, id, out)
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "probe_node_endpoints", id, fmt.Sprintf("巡检节点协议入口连通性：%s", out["status"]))
		})
		c.reconcileNodeFailover()
	})
	return out
}

func (c *Control) autoProbeNodeEndpoints(id string) M {
	out := c.probeEndpoints(id)
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=? AND enabled=1", id) == nil {
			return
		}
		recordEndpointProbeResult(d, id, out)
	})
	c.reconcileNodeFailover()
	return out
}

func (c *Control) NodeProbeHistory(id string) M {
	validIdentity(id)
	items := []M{}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=?", id) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		rows := d.Rows(
			`SELECT id,status,min_latency_ms,reachable_count,total_tcp_count,checked_at FROM (
				SELECT id,status,min_latency_ms,reachable_count,total_tcp_count,checked_at
				FROM node_probe_history
				WHERE node_id=? AND checked_at>=?
				ORDER BY id DESC LIMIT 96
			) ORDER BY id ASC`,
			id, nowMinus(24*3600),
		)
		for _, r := range rows {
			var minMs any
			if r["min_latency_ms"] != nil {
				minMs = integer(r["min_latency_ms"])
			}
			items = append(items, M{
				"id":              integer(r["id"]),
				"status":          str(r["status"]),
				"min_latency_ms":  minMs,
				"reachable_count": integer(r["reachable_count"]),
				"total_tcp_count": integer(r["total_tcp_count"]),
				"checked_at":      str(r["checked_at"]),
			})
		}
	})
	return M{"node_id": id, "items": items}
}

func (c *Control) probeEndpoints(id string) M {
	var endpoints []Endpoint
	var fallbackHost string
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		endpoints, fallbackHost = resolveNodeProbeTargets(d, id)
	})

	nowTime := time.Now().UTC()
	nowISO := nowTime.Format(time.RFC3339)

	results := make([]M, len(endpoints))
	probeCtx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for idx, ep := range endpoints {
		dialHost := ep.Server
		if dialHost == "" {
			dialHost = fallbackHost
		}
		sni := ep.SNI
		if sni == "" {
			if _, err := netip.ParseAddr(dialHost); err != nil {
				sni = dialHost
			}
		}
		isUDP := ep.Protocol == "tuic" || ep.Protocol == "hysteria2" || ep.Protocol == "hysteria"
		if dialHost == "" || ep.Port < 1 || ep.Port > 65535 {
			tr := "tcp"
			if isUDP {
				tr = "udp"
			}
			results[idx] = M{
				"inbound_id": ep.InboundID,
				"tag":        ep.Tag,
				"protocol":   ep.Protocol,
				"server":     dialHost,
				"port":       ep.Port,
				"transport":  tr,
				"status":     "error",
				"reachable":  false,
				"latency_ms": nil,
				"error":      "缺少有效公网连接地址或端口",
			}
			continue
		}
		if isUDP && ep.ObfsType != "" {
			results[idx] = M{
				"inbound_id": ep.InboundID,
				"tag":        ep.Tag,
				"protocol":   ep.Protocol,
				"server":     dialHost,
				"port":       ep.Port,
				"transport":  "udp",
				"status":     "udp_skipped",
				"reachable":  false,
				"latency_ms": nil,
				"error":      "已启用混淆的 QUIC 入口不响应无握手探测包，已跳过测速",
			}
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(i int, target Endpoint, host, serverName string, udp bool) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("endpoint_probe")
			tr := "tcp"
			if udp {
				tr = "udp"
			}
			entry := M{
				"inbound_id": target.InboundID,
				"tag":        target.Tag,
				"protocol":   target.Protocol,
				"server":     host,
				"port":       target.Port,
				"transport":  tr,
			}
			epCtx, epCancel := context.WithTimeout(probeCtx, 4*time.Second)
			defer epCancel()
			dialer := &net.Dialer{Timeout: 4 * time.Second}
			if !c.allowPrivateTLSDial {
				if isDisallowedPublicHost(host) {
					entry["status"] = "error"
					entry["reachable"] = false
					entry["latency_ms"] = nil
					entry["error"] = "禁止对本机或内网保留地址发起连通性探测"
					results[i] = entry
					return
				}
				dialer = newPublicOnlyDialer(4*time.Second, "禁止对本机或内网保留地址发起连通性探测")
			}
			if udp {
				elapsedMs, err := probeQUICAddress(epCtx, dialer, net.JoinHostPort(host, strconv.Itoa(target.Port)))
				if err != nil {
					entry["status"] = "error"
					entry["reachable"] = false
					entry["latency_ms"] = nil
					entry["error"] = err.Error()
					results[i] = entry
					return
				}
				entry["status"] = "ok"
				entry["reachable"] = true
				entry["latency_ms"] = elapsedMs
				results[i] = entry
				return
			}
			useTLS := (target.Protocol == "anytls" || (target.Protocol == "trojan" && (target.TLS == nil || *target.TLS)) || (target.TLS != nil && *target.TLS)) && target.RealityPublicKey == ""
			start := time.Now()
			var conn net.Conn
			var err error
			if useTLS {
				tlsDialer := &tls.Dialer{
					NetDialer: dialer,
					Config:    &tls.Config{ServerName: serverName, InsecureSkipVerify: true},
				}
				conn, err = tlsDialer.DialContext(epCtx, "tcp", net.JoinHostPort(host, strconv.Itoa(target.Port)))
			} else {
				conn, err = dialer.DialContext(epCtx, "tcp", net.JoinHostPort(host, strconv.Itoa(target.Port)))
			}
			elapsedMs := max(int64(1), time.Since(start).Milliseconds())
			if err != nil {
				entry["status"] = "error"
				entry["reachable"] = false
				entry["latency_ms"] = nil
				entry["error"] = err.Error()
				results[i] = entry
				return
			}
			if useTLS {
				if tc, ok := conn.(*tls.Conn); ok {
					if certs := tc.ConnectionState().PeerCertificates; len(certs) > 0 {
						days := int(math.Floor(certs[0].NotAfter.Sub(nowTime).Hours() / 24))
						entry["tls_days_remaining"] = days
					}
				}
			}
			_ = conn.Close()
			entry["status"] = "ok"
			entry["reachable"] = true
			entry["latency_ms"] = elapsedMs
			results[i] = entry
		}(idx, ep, dialHost, sni, isUDP)
	}
	wg.Wait()

	probedTotal, probedOK := 0, 0
	for _, r := range results {
		st := str(r["status"])
		if st == "udp_skipped" {
			continue
		}
		probedTotal++
		if boolean(r["reachable"]) {
			probedOK++
		}
	}
	overall := "ok"
	switch {
	case len(results) == 0:
		overall = "empty"
	case probedTotal > 0 && probedOK == 0:
		overall = "error"
	case probedTotal > 0 && probedOK < probedTotal:
		overall = "degraded"
	}
	return M{
		"node_id":    id,
		"checked_at": nowISO,
		"status":     overall,
		"entries":    results,
	}
}
