package sbctl

import (
	"sort"
	"strings"
)

type GrantSelection struct {
	Revision  *int64          `json:"revision"`
	GroupIDs  []string        `json:"group_ids,omitempty"`
	Endpoints []EndpointGrant `json:"endpoints,omitempty"`
}

func normalizeEndpointGrants(in []EndpointGrant) []EndpointGrant {
	if len(in) == 0 {
		return []EndpointGrant{}
	}
	wildcards := map[string]bool{}
	cleaned := make([]EndpointGrant, 0, len(in))
	for _, item := range in {
		nid := strings.TrimSpace(item.NodeID)
		iid := strings.TrimSpace(item.InboundID)
		if iid == "" {
			iid = "*"
		}
		validIdentity(nid)
		if iid != "*" {
			validIdentity(iid)
		} else {
			wildcards[nid] = true
		}
		cleaned = append(cleaned, EndpointGrant{NodeID: nid, InboundID: iid})
	}
	seen := map[string]bool{}
	out := make([]EndpointGrant, 0, len(cleaned))
	for _, item := range cleaned {
		if wildcards[item.NodeID] && item.InboundID != "*" {
			continue
		}
		k := item.NodeID + "\x00" + item.InboundID
		if seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].NodeID != out[j].NodeID {
			return out[i].NodeID < out[j].NodeID
		}
		return out[i].InboundID < out[j].InboundID
	})
	return out
}

func (g *GrantSelection) Validate() {
	if g.Revision == nil || *g.Revision < 0 || len(g.GroupIDs)+len(g.Endpoints) < 1 || len(g.GroupIDs) > 100 || len(g.Endpoints) > 2000 {
		fail("INVALID_REQUEST", "请选择节点组或节点协议并提供当前用户版本；停止全部访问请使用禁用用户", 422)
	}
	for _, id := range g.GroupIDs {
		validIdentity(id)
	}
	g.GroupIDs = unique(g.GroupIDs)
	g.Endpoints = normalizeEndpointGrants(g.Endpoints)
}

type UpdateGrants struct {
	GrantSelection
	Reason      string `json:"reason"`
	PreviewHash string `json:"preview_hash"`
}

func loadUserDirectGrants(d *DB, user string) []EndpointGrant {
	rows := d.Rows("SELECT node_id,inbound_id FROM user_inbound_grants WHERE user_id=? ORDER BY node_id,inbound_id", user)
	out := make([]EndpointGrant, 0, len(rows))
	for _, r := range rows {
		out = append(out, EndpointGrant{NodeID: str(r["node_id"]), InboundID: str(r["inbound_id"])})
	}
	return out
}

func resolveSelectionTargets(d *DB, groupIDs []string, direct []EndpointGrant, strict bool) (map[string]M, map[string]map[string]Endpoint, []string) {
	nodeRows := map[string]M{}
	wantedByNode := map[string]map[string]Endpoint{}
	if len(groupIDs) > 0 {
		for _, n := range groupNodes(d, groupIDs) {
			id := str(n["id"])
			nodeRows[id] = n
			if wantedByNode[id] == nil {
				wantedByNode[id] = map[string]Endpoint{}
			}
			for _, ep := range grantableEndpoints(d, n) {
				wantedByNode[id][ep.InboundID] = ep
			}
		}
	}
	for _, g := range direct {
		n := nodeRows[g.NodeID]
		if n == nil {
			n = d.One("SELECT * FROM nodes WHERE id=?", g.NodeID)
			if n == nil {
				if strict {
					fail("NODE_UNKNOWN", "所选节点不存在: "+g.NodeID, 404)
				}
				continue
			}
			if integer(n["enabled"]) == 0 {
				if strict {
					fail("NODE_DISABLED", "所选节点已暂停，无法授权: "+str(n["name"]), 409)
				}
				continue
			}
			nodeRows[g.NodeID] = n
		}
		if wantedByNode[g.NodeID] == nil {
			wantedByNode[g.NodeID] = map[string]Endpoint{}
		}
		eligible := grantableEndpoints(d, n)
		if g.InboundID == "*" {
			if strict && len(eligible) == 0 {
				fail("GRANT_EMPTY", "所选节点暂无可授权协议入口: "+str(n["name"]), 409)
			}
			for _, ep := range eligible {
				wantedByNode[g.NodeID][ep.InboundID] = ep
			}
			continue
		}
		found := false
		for _, ep := range eligible {
			if ep.InboundID == g.InboundID {
				wantedByNode[g.NodeID][ep.InboundID] = ep
				found = true
				break
			}
		}
		if !found && strict {
			fail("INBOUND_UNKNOWN", "所选协议入口不存在、配置未就绪或正在退役: "+g.InboundID, 409)
		}
	}
	ordered := make([]string, 0, len(nodeRows))
	for id := range nodeRows {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)
	return nodeRows, wantedByNode, ordered
}

func resolveUserSavedTargets(d *DB, user string, strict bool) (map[string]M, map[string]map[string]Endpoint, []string) {
	groups := []string{}
	for _, g := range d.Rows("SELECT group_id FROM grants WHERE user_id=? ORDER BY group_id", user) {
		groups = append(groups, str(g["group_id"]))
	}
	direct := loadUserDirectGrants(d, user)
	if len(groups) == 0 && len(direct) == 0 {
		fail("GRANT_EMPTY", "用户暂无可用节点组或直授节点")
	}
	nodeRows, wantedByNode, ordered := resolveSelectionTargets(d, groups, direct, strict)
	omitDiscoveredGrants(d, user, wantedByNode)
	filtered := make([]string, 0, len(ordered))
	for _, id := range ordered {
		if len(wantedByNode[id]) > 0 {
			filtered = append(filtered, id)
		} else {
			delete(nodeRows, id)
			delete(wantedByNode, id)
		}
	}
	if len(filtered) == 0 {
		fail("GRANT_EMPTY", "所选节点或分组没有通过当前配置验证的授权入口")
	}
	return nodeRows, wantedByNode, filtered
}

func parseGrantGroups(value string) []string { return strings.Split(value, ",") }
