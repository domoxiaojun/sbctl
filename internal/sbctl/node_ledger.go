package sbctl

import (
	"fmt"
)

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
