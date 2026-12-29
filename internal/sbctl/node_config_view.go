package sbctl

import (
	"fmt"
	"strings"
)

func (c *Control) NodeConfig(id string) M {
	var row M
	billingCfg := defaultNodeBilling()
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row = d.One("SELECT n.*,m.version AS config_version,m.binding_json,m.checked_at,m.check_json FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=?", id)
		if row == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		g := d.One("SELECT g.id,g.name FROM groups g JOIN group_nodes gn ON gn.group_id=g.id WHERE gn.node_id=? ORDER BY g.id LIMIT 1", id)
		if g != nil {
			row["group_id"] = g["id"]
			row["group_name"] = g["name"]
		}
		if bm, ok := loadNodeBillingMap(d)[id]; ok {
			billingCfg = bm
		}
	})
	binding := M{}
	if row["binding_json"] != nil {
		binding = object([]byte(str(row["binding_json"])))
		if rawPresets := binding["bootstrap_presets"]; rawPresets != nil {
			redacted := make([]any, 0)
			for _, item := range array(rawPresets) {
				m := mapping(item)
				delete(m, "private_key")
				delete(m, "server_password")
				redacted = append(redacted, m)
			}
			binding["bootstrap_presets"] = redacted
		}
	}
	connection := parseConnection(object([]byte(str(row["connection_json"]))))
	subMode := str(row["subscription_address_mode"])
	if subMode == "" {
		subMode = "dual_stack"
	}
	draft := NodeDraft{ID: str(row["id"]), Name: str(row["name"]), Region: str(row["region"]), Location: str(row["location"]), GroupID: str(row["group_id"]), GroupName: str(row["group_name"]), Connection: connection, Container: str(binding["container"]), ConfigDir: str(binding["config_dir"]), PublicHost: str(row["public_host"]), PublicIPv4: str(row["public_ipv4"]), PublicIPv6: str(row["public_ipv6"]), SubscriptionAddressMode: subMode}
	if draft.ConfigDir == "" {
		draft.ConfigDir = "/etc/sing-box"
	}
	var last any
	if row["check_json"] != nil {
		last = object([]byte(str(row["check_json"])))
	}
	var catalog any
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		raw := d.Value("SELECT catalog_json FROM node_catalog WHERE node_id=?", id)
		if raw != nil {
			localUsersByTag := map[string][]string{}
			if snapRaw := d.Value("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", id); snapRaw != nil {
				_ = Attempt(func() {
					cfg := mapping(c.Vault.Decrypt(str(snapRaw)))
					for _, rawIn := range array(cfg["inbounds"]) {
						in := mapping(rawIn)
						tag := str(in["tag"])
						if tag == "" {
							continue
						}
						var locals []string
						unnamed := 0
						for _, rawUser := range array(in["users"]) {
							u := mapping(rawUser)
							name := strings.TrimSpace(str(u["name"]))
							if strings.HasPrefix(name, "usr_") || name == "sys_probe" {
								continue
							}
							if name == "" {
								unnamed++
								name = fmt.Sprintf("未命名 #%d", unnamed)
							}
							locals = append(locals, name)
						}
						if len(locals) > 0 {
							localUsersByTag[tag] = locals
						}
					}
				})
			}
			managedByInbound := map[string][]M{}
			for _, u := range d.Rows("SELECT DISTINCT c.inbound_id,u.id,u.display_name,u.status FROM credentials c JOIN users u ON u.id=c.user_id WHERE c.node_id=? AND c.revoked=0 ORDER BY u.display_name,u.id", id) {
				inbID := str(u["inbound_id"])
				managedByInbound[inbID] = append(managedByInbound[inbID], M{
					"id":           str(u["id"]),
					"display_name": str(u["display_name"]),
					"status":       str(u["status"]),
				})
			}
			view := object([]byte(str(raw)))
			for _, value := range array(view["items"]) {
				item := mapping(value)
				tag := str(item["tag"])
				inbID := str(item["inbound_id"])
				locals := localUsersByTag[tag]
				if locals == nil {
					locals = []string{}
				}
				item["local_users"] = locals
				managed := managedByInbound[inbID]
				if managed == nil {
					managed = []M{}
				}
				item["managed_users"] = managed
				if boolean(item["managed"]) {
					item["probe_state"] = "not_run"
					if probeVerified(d, row) {
						item["probe_state"] = "passed"
					}
				}
				if retiring := d.One("SELECT j.created_at,t.state,t.message FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id JOIN operation_targets t ON t.operation_id=r.operation_id WHERE j.node_id=? AND r.inbound_id=? AND j.state<>'completed' ORDER BY j.created_at DESC LIMIT 1", id, item["inbound_id"]); retiring != nil {
					item["retirement"] = retiring
				}
			}
			catalog = view
		}
	})
	return M{"protocol_catalog": catalog, "draft": draft, "billing": billingCfg, "version": integer(row["config_version"]), "binding": binding, "checked_at": row["checked_at"], "last_check": last}
}
