package sbctl

import (
	"context"
	"sync"
	"time"
)

func (w *Worker) runAutoTLSCheck(ctx context.Context) {
	defer w.tlsCheckRunning.Store(false)
	defer recoverRuntimePanic("worker_tls_check")
	var candidateIDs []string
	cutoff := time.Now().Add(-5 * time.Minute)
	if err := Attempt(func() {
		transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
			rows := d.Rows(`SELECT n.id,n.endpoints_json,n.public_host,n.public_ipv4,n.public_ipv6,n.management_address,a.last_seen,COALESCE(nc.catalog_json,'') AS catalog_json FROM nodes n JOIN agents a ON a.node_id=n.id LEFT JOIN node_catalog nc ON nc.node_id=n.id WHERE n.enabled=1`)
			for _, row := range rows {
				seenRaw := str(row["last_seen"])
				if seenRaw == "" {
					continue
				}
				var seenAt time.Time
				if err := Attempt(func() { seenAt = stamp(seenRaw) }); err != nil || seenAt.Before(cutoff) {
					continue
				}
				fallbackHost := nodeFallbackHost(row)
				targets := mergeCatalogProbeTargets(decodeEndpoints(row["endpoints_json"]), str(row["catalog_json"]), fallbackHost)
				hasTLS := false
				for _, ep := range targets {
					tlsActive := ep.Protocol == "anytls" || ep.Protocol == "tuic" || ep.Protocol == "hysteria2" || (ep.TLS != nil && *ep.TLS)
					dialHost := ep.Server
					if dialHost == "" {
						dialHost = fallbackHost
					}
					if tlsActive && ep.RealityPublicKey == "" && dialHost != "" && ep.Port >= 1 && ep.Port <= 65535 {
						hasTLS = true
						break
					}
				}
				if hasTLS {
					candidateIDs = append(candidateIDs, str(row["id"]))
				}
			}
		})
	}); err != nil {
		logInternalError("auto_tls_check_query", err)
		return
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, id := range candidateIDs {
		if ctx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break
		}
		wg.Add(1)
		go func(nodeID string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("auto_tls_check")
			if err := Attempt(func() { _ = w.Control.probeNodeTLS(nodeID) }); err != nil {
				logInternalError("auto_tls_check", err, "node_id", nodeID)
			}
		}(id)
	}
	wg.Wait()
}

func (w *Worker) runAutoEndpointProbe(ctx context.Context) {
	defer w.probeRunning.Store(false)
	defer recoverRuntimePanic("worker_endpoint_probe")
	var candidateIDs []string
	cutoff := time.Now().Add(-5 * time.Minute)
	if err := Attempt(func() {
		transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
			rows := d.Rows(`SELECT n.id,n.endpoints_json,n.public_host,n.public_ipv4,n.public_ipv6,n.management_address,a.last_seen,COALESCE(nc.catalog_json,'') AS catalog_json FROM nodes n JOIN agents a ON a.node_id=n.id LEFT JOIN node_catalog nc ON nc.node_id=n.id WHERE n.enabled=1 AND a.state='online'`)
			for _, row := range rows {
				seenRaw := str(row["last_seen"])
				if seenRaw == "" {
					continue
				}
				var seenAt time.Time
				if err := Attempt(func() { seenAt = stamp(seenRaw) }); err != nil || seenAt.Before(cutoff) {
					continue
				}
				targets := mergeCatalogProbeTargets(decodeEndpoints(row["endpoints_json"]), str(row["catalog_json"]), nodeFallbackHost(row))
				if len(targets) > 0 {
					candidateIDs = append(candidateIDs, str(row["id"]))
				}
			}
		})
	}); err != nil {
		logInternalError("auto_endpoint_probe_query", err)
		return
	}
	var wg sync.WaitGroup
	sem := make(chan struct{}, 4)
	for _, id := range candidateIDs {
		if ctx.Err() != nil {
			break
		}
		select {
		case sem <- struct{}{}:
		case <-ctx.Done():
			break
		}
		wg.Add(1)
		go func(nodeID string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("auto_endpoint_probe")
			if err := Attempt(func() { _ = w.Control.autoProbeNodeEndpoints(nodeID) }); err != nil {
				logInternalError("auto_endpoint_probe", err, "node_id", nodeID)
			}
		}(id)
	}
	wg.Wait()
}
