package sbctl

import (
	"fmt"
)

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
	for _, key := range []string{"public_host", "public_ipv4", "public_ipv6", "management_address"} {
		if v := str(row[key]); v != "" {
			return v
		}
	}
	return ""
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
	row := d.One("SELECT endpoints_json,public_host,public_ipv4,public_ipv6,management_address FROM nodes WHERE id=?", id)
	if row == nil {
		fail("NOT_FOUND", "节点不存在", 404)
	}
	fallbackHost := nodeFallbackHost(row)
	catalogRaw := str(d.Value("SELECT catalog_json FROM node_catalog WHERE node_id=?", id))
	return mergeCatalogProbeTargets(decodeEndpoints(row["endpoints_json"]), catalogRaw, fallbackHost), fallbackHost
}
