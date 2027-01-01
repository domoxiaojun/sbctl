package sbctl

import (
	"sort"
	"strings"
)

// The management connection can be a private overlay. Never publish it as a
// proxy address just because a node has no public address configured.
func protocolHost(node M) string {
	for _, key := range []string{"public_host", "public_ipv4", "public_ipv6"} {
		if host := str(node[key]); host != "" {
			return host
		}
	}
	return ""
}

// Only send tags and public metadata. Secrets needed to render a subscription
// stay in the existing encrypted snapshot and never enter the catalog RPC.
type protocolDiscovery struct {
	host, semantic, template string
	candidates               map[string]Endpoint
}

func (c *Control) protocolRequest(id string) (M, protocolDiscovery) {
	body := M{"action": "protocols"}
	var plan protocolDiscovery
	var row M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row = d.One(`SELECT n.public_host,n.public_ipv4,n.public_ipv6,n.template_hash,n.endpoints_json,s.semantic_hash,s.config_ciphertext
			FROM nodes n JOIN node_config_snapshots s ON s.node_id=n.id WHERE n.id=? AND s.state='synced'`, id)
	})
	if row == nil || protocolHost(row) == "" {
		return body, plan
	}
	known := map[string]bool{}
	for _, ep := range decodeEndpoints(row["endpoints_json"]) {
		known[ep.Tag] = true
	}
	plan = protocolDiscovery{protocolHost(row), str(row["semantic_hash"]), str(row["template_hash"]), map[string]Endpoint{}}
	cfg := mapping(c.Vault.Decrypt(str(row["config_ciphertext"])))
	var tags []string
	for _, raw := range array(cfg["inbounds"]) {
		in := mapping(raw)
		tag := str(in["tag"])
		if known[tag] || !isGrantableInbound(in) {
			continue
		}
		reserved := false
		for _, u := range array(in["users"]) {
			name := str(mapping(u)["name"])
			if strings.HasPrefix(name, "usr_") || name == "sys_probe" {
				reserved = true
				break
			}
		}
		if reserved {
			continue
		}
		ep := Endpoint{Tag: tag, Server: plan.host}
		populateEndpointFromInbound(&ep, in, false)
		if Attempt(ep.Validate) != nil {
			continue
		}
		known[tag] = true
		plan.candidates[tag] = ep
		tags = append(tags, tag)
	}
	if len(tags) > 0 {
		// Agent appends in request order. Its catalog returns tags in sorted
		// order, and both sides hash the resulting endpoint slice for probes.
		sort.Strings(tags)
		body["discovery"] = M{"tags": tags, "server": plan.host, "semantic_hash": plan.semantic, "template_hash": plan.template}
	}
	return body, plan
}

// A dropped reply is safe to replay. Only Agent-confirmed bindings from the
// same snapshot can be added. Existing addresses and IDs remain authoritative.
func (p protocolDiscovery) commit(d *DB, catalog *ProtocolCatalog) {
	if len(p.candidates) == 0 {
		return
	}
	id := catalog.NodeID
	row := d.One(`SELECT n.public_host,n.public_ipv4,n.public_ipv6,n.template_hash,n.endpoints_json,s.semantic_hash FROM nodes n JOIN node_config_snapshots s ON s.node_id=n.id WHERE n.id=? AND s.state='synced'`, id)
	if row == nil || protocolHost(row) != p.host {
		return
	}
	eps := decodeEndpoints(row["endpoints_json"])
	existingTags := map[string]bool{}
	existingIDs := map[string]bool{}
	for _, existing := range eps {
		existingTags[existing.Tag] = true
		existingIDs[existing.InboundID] = true
	}
	before := len(eps)
	for _, item := range catalog.Items {
		ep, ok := p.candidates[item.Tag]
		if !ok || !item.Managed || !item.Enabled || item.InboundID == "" || item.Protocol != ep.Protocol || item.Port != ep.Port || existingTags[item.Tag] || existingIDs[item.InboundID] {
			continue
		}
		ep.InboundID = item.InboundID
		eps = append(eps, ep)
		existingTags[item.Tag] = true
		existingIDs[item.InboundID] = true
		preserveGrantScope(d, id, item.InboundID)
	}
	if len(eps) == before {
		return
	}
	d.Exec("UPDATE nodes SET endpoints_json=? WHERE id=?", string(canonical(normalizeEndpoints(eps))), id)
	audit(d, "worker", "discover_inbounds", id, "自动识别可授权入口，保留已有用户的访问范围")
}

// Existing group/whole-node grants predate these local listeners. Keep their
// future-follow semantics for new creations without exposing local listeners on
// a later credential rotation, quota reset, resume or node reconciliation.
func preserveGrantScope(d *DB, nodeID, inboundID string) {
	d.Exec(`INSERT OR IGNORE INTO inbound_grant_exclusions(node_id,user_id,inbound_id)
		SELECT ?,user_id,? FROM (
		 SELECT g.user_id FROM grants g JOIN group_nodes gn ON gn.group_id=g.group_id WHERE gn.node_id=?
		 UNION SELECT user_id FROM user_inbound_grants WHERE node_id=? AND inbound_id='*'
		) AS covered WHERE NOT EXISTS (SELECT 1 FROM user_inbound_grants u WHERE u.user_id=covered.user_id AND u.node_id=? AND u.inbound_id=?)`, nodeID, inboundID, nodeID, nodeID, nodeID, inboundID)
}

func omitDiscoveredGrants(d *DB, userID string, wanted map[string]map[string]Endpoint) {
	for _, r := range d.Rows("SELECT node_id,inbound_id FROM inbound_grant_exclusions WHERE user_id=?", userID) {
		delete(wanted[str(r["node_id"])], str(r["inbound_id"]))
	}
}
