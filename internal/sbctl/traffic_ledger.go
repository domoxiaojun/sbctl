package sbctl

import (
	"strings"
)

func (t Traffic) LedgerHistory(node string) []M {
	validIdentity(node)
	var rows []M
	transaction(t.Path, false, func(d *DB) {
		rows = d.Rows("SELECT ledger_id,replaced_by,registered_at,source_checksum,document FROM ledger_replacements WHERE node_id=? ORDER BY registered_at,ledger_id", node)
	})
	for _, row := range rows {
		row["last_snapshot"] = object([]byte(str(row["document"])))
		delete(row, "document")
	}
	return rows
}

func (t Traffic) RecordPendingLedger(node, previousLedger string, s Snapshot) {
	validIdentity(node)
	validIdentity(previousLedger)
	s.Verify()
	transaction(t.Path, true, func(d *DB) {
		putMeta(d, "pending-ledger:"+node, string(canonical(M{
			"previous_ledger_id": previousLedger,
			"new_ledger_id":      s.LedgerID,
			"detected_at":        now(),
			"snapshot":           connectionFreeSnapshot(s),
		})))
	})
}

func (t Traffic) NodeLedgerStatus(node string) M {
	validIdentity(node)
	out := M{
		"node_id":             node,
		"current_ledger_id":   "",
		"observation_error":   nil,
		"pending_replacement": nil,
		"history":             []M{},
	}
	if strings.TrimSpace(t.Path) == "" || !exists(t.Path) {
		return out
	}
	var currentLedger string
	var obsErr any
	var pendingRaw string
	var history []M
	transaction(t.Path, false, func(d *DB) {
		if row := d.One("SELECT ledger_id FROM snapshots WHERE node_id=?", node); row != nil {
			currentLedger = str(row["ledger_id"])
		}
		if obs := d.One("SELECT error_code FROM observations WHERE node_id=?", node); obs != nil && obs["error_code"] != nil {
			obsErr = obs["error_code"]
		}
		pendingRaw = str(d.Value("SELECT value FROM meta WHERE key=?", "pending-ledger:"+node))
		history = d.Rows("SELECT ledger_id,replaced_by,registered_at,source_checksum FROM ledger_replacements WHERE node_id=? ORDER BY registered_at DESC,ledger_id DESC LIMIT 20", node)
	})
	if history == nil {
		history = []M{}
	}
	out["current_ledger_id"] = currentLedger
	out["observation_error"] = obsErr
	out["history"] = history
	if pendingRaw != "" {
		pending := object([]byte(pendingRaw))
		newID := str(pending["new_ledger_id"])
		prevID := str(pending["previous_ledger_id"])
		if newID != "" && newID != currentLedger && (currentLedger == "" || prevID == currentLedger) {
			snap := mapping(pending["snapshot"])
			out["pending_replacement"] = M{
				"previous_ledger_id": prevID,
				"new_ledger_id":      newID,
				"detected_at":        str(pending["detected_at"]),
				"sampled_at":         snap["sampled_at"],
			}
		}
	}
	return out
}

func (t Traffic) AcceptPendingReplacement(node, previousID, newID string, fallback *Snapshot) M {
	validIdentity(node)
	validIdentity(previousID)
	validIdentity(newID)
	if previousID == newID {
		fail("LEDGER_REPLACEMENT_INVALID", "新旧账本身份不能相同", 422)
	}
	var snap *Snapshot
	transaction(t.Path, false, func(d *DB) {
		pendingRaw := str(d.Value("SELECT value FROM meta WHERE key=?", "pending-ledger:"+node))
		if pendingRaw == "" {
			return
		}
		pending := object([]byte(pendingRaw))
		if str(pending["previous_ledger_id"]) == previousID && str(pending["new_ledger_id"]) == newID && pending["snapshot"] != nil {
			var decoded Snapshot
			decode(canonical(pending["snapshot"]), &decoded)
			snap = &decoded
		}
	})
	if snap == nil {
		snap = fallback
	}
	if snap == nil {
		fail("LEDGER_REPLACEMENT_INVALID", "缺少新账本采样快照，请等待节点上报后重试", 409)
	}
	if snap.LedgerID != newID {
		fail("LEDGER_CHANGED", "节点返回的新账本身份与请求不一致", 409)
	}
	t.RegisterReplacement(node, previousID, *snap)
	transaction(t.Path, true, func(d *DB) {
		d.Exec("DELETE FROM meta WHERE key=?", "pending-ledger:"+node)
	})
	return M{
		"node_id":            node,
		"previous_ledger_id": previousID,
		"ledger_id":          newID,
		"replaced":           true,
	}
}
