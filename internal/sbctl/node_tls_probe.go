package sbctl

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"math"
	"net"
	"strconv"
	"sync"
	"time"
)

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
			sni = dialHost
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
			days := int(math.Floor(leaf.NotAfter.Sub(nowTime).Hours() / 24))
			_, verifyErr := leaf.Verify(x509.VerifyOptions{
				DNSName:       t.sni,
				Intermediates: intermediates,
				CurrentTime:   nowTime,
			})
			hostErr := leaf.VerifyHostname(t.sni)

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
	skipped := 0
	for _, r := range results {
		if r.entry["status"] == "udp_skipped" {
			skipped++
		}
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

	if skipped > 0 && skipped == len(entries) {
		overall = "udp_skipped"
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
		} else if overall != "udp_skipped" {
			d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", dedupeKey)
		}
	})
	return out
}
