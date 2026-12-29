package sbctl

import (
	"net/netip"
	"strings"
)

func (c *Control) UpdateNodeLabels(actor, key, id string, version int64, draft NodeDraft, billing ...*NodeBilling) M {
	draft.ID = id
	validateNodeLabels(draft)
	normalizeAndValidateNodeAddresses(&draft)
	var updatedConn *NodeConnection
	if strings.TrimSpace(draft.Connection.Address) != "" {
		parsed := parseConnection(draft.Connection)
		updatedConn = &parsed
		draft.Connection = parsed
	}
	var bill *NodeBilling
	if len(billing) > 0 && billing[0] != nil {
		bCopy := *billing[0]
		bCopy.NormalizeAndValidate()
		bill = &bCopy
	}
	path := "/nodes/" + id + "/metadata"
	body := M{"draft": draft, "version": version}
	if bill != nil {
		body["billing"] = bill
	}
	var out M
	addressChanged := false
	subAddressChanged := false
	var affected []string
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if out = c.replay(d, actor, key, path, body); out != nil {
			return
		}
		n := d.One("SELECT n.id,n.management_address,n.public_host,n.public_ipv4,n.public_ipv6,n.subscription_address_mode,n.endpoints_json,n.connection_json,COALESCE(m.version,0) AS version FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", id)
		if n == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		if integer(n["version"]) != version {
			fail("STALE_REVISION", "节点信息已变化，请重新打开编辑", 409)
		}
		if integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind IN ('configure','protocol_change','config_change','restart') AND state IN ('queued','running')", id)) > 0 {
			fail("NODE_BUSY", "节点接管任务进行中，请稍后编辑", 409)
		}
		preserveGroups := checkGroupChange(d, id, draft.GroupID)
		oldPublicHost := str(n["public_host"])
		oldIPv4 := str(n["public_ipv4"])
		oldIPv6 := str(n["public_ipv6"])
		oldMode := str(n["subscription_address_mode"])
		if oldMode == "" {
			oldMode = "dual_stack"
		}
		endpointsJSON := str(n["endpoints_json"])
		if draft.PublicHost != oldPublicHost && draft.PublicHost != "" {
			eps := decodeEndpoints(endpointsJSON)
			epChanged := false
			for i := range eps {
				if eps[i].Server == "" || eps[i].Server == oldPublicHost {
					if eps[i].SNI == "" && oldPublicHost != "" {
						if _, err := netip.ParseAddr(oldPublicHost); err != nil {
							eps[i].SNI = oldPublicHost
						}
					}
					eps[i].Server = draft.PublicHost
					epChanged = true
				}
			}
			if epChanged {
				endpointsJSON = string(canonical(eps))
			}
		}
		if draft.PublicHost != oldPublicHost || draft.PublicIPv4 != oldIPv4 || draft.PublicIPv6 != oldIPv6 || draft.SubscriptionAddressMode != oldMode {
			subAddressChanged = true
			d.Exec("UPDATE node_catalog SET checked_at='' WHERE node_id=?", id)
		}
		if updatedConn != nil && updatedConn.Address != str(n["management_address"]) {
			if other := d.One("SELECT id FROM nodes WHERE management_address=? AND id<>?", updatedConn.Address, id); other != nil {
				fail("NODE_EXISTS", "该管理地址已绑定其他节点", 409)
			}
			var existingConn NodeConnection
			_ = Attempt(func() { decode([]byte(str(n["connection_json"])), &existingConn) })
			if existingConn.Version != "" && updatedConn.Version == "1.14.4-sbctl.6" {
				updatedConn.Version = existingConn.Version
			}
			d.Exec("UPDATE nodes SET name=?,region=?,location=?,management_address=?,public_host=?,public_ipv4=?,public_ipv6=?,subscription_address_mode=?,endpoints_json=?,connection_json=? WHERE id=?",
				draft.Name, draft.Region, draft.Location, updatedConn.Address, draft.PublicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, endpointsJSON, string(canonical(updatedConn)), id)
			addressChanged = true
		} else {
			d.Exec("UPDATE nodes SET name=?,region=?,location=?,public_host=?,public_ipv4=?,public_ipv6=?,subscription_address_mode=?,endpoints_json=? WHERE id=?",
				draft.Name, draft.Region, draft.Location, draft.PublicHost, draft.PublicIPv4, draft.PublicIPv6, draft.SubscriptionAddressMode, endpointsJSON, id)
		}
		if subAddressChanged {
			for _, row := range d.Rows("SELECT DISTINCT c.user_id FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 AND u.status<>'disabled' ORDER BY c.user_id", id) {
				affected = append(affected, str(row["user_id"]))
			}
		}
		if !preserveGroups {
			d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", draft.GroupID, draft.GroupName)
			d.Exec("DELETE FROM group_nodes WHERE node_id=?", id)
			d.Exec("INSERT INTO group_nodes VALUES (?,?)", draft.GroupID, id)
		}
		if bill != nil {
			saveNodeBilling(d, id, bill)
		}
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,?, '{}') ON CONFLICT(node_id) DO UPDATE SET version=excluded.version", id, version+1)
		out = M{"saved": true, "version": version + 1}
		c.remember(d, actor, key, path, body, out, 200, false)
		summary := "修改节点资料与计费规则"
		if addressChanged {
			summary = "修改节点资料、管理 IP 与计费规则"
		} else if subAddressChanged {
			summary = "修改节点资料、连接地址与订阅模式"
		}
		audit(d, actor, "edit_node", id, summary)
	})
	c.hub().invalidateAgentAuth(id)
	if addressChanged {
		NewWorker(c, nil).ExportInventory()
	}
	if subAddressChanged {
		c.refreshAffectedUsers(affected)
	}
	return out
}
