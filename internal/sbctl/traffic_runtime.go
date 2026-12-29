package sbctl

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (t Traffic) Failed(node, code string) {
	t.failed(node, code, true)
}

func (t Traffic) failed(node, code string, exportNow bool) {
	transaction(t.Path, true, func(d *DB) {
		d.Exec("INSERT INTO observations VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET error_code=excluded.error_code,checked_at=excluded.checked_at", node, code, now())
	})
	if exportNow {
		t.WriteExport()
	}
}

func (t Traffic) WriteExport() {
	// Serialize the read and rename across concurrent telemetry and CLI writers.
	unlock := fileLock(t.Export+".lock", 5*time.Second)
	defer unlock()
	t.writeHistoryExport()
	nodes := M{}
	transaction(t.Path, false, func(d *DB) {
		for _, r := range d.Rows("SELECT * FROM snapshots") {
			nodes[str(r["node_id"])] = M{"snapshot": object([]byte(str(r["document"]))), "source_checksum": r["checksum"], "synced_at": r["synced_at"]}
		}
		for _, r := range d.Rows("SELECT * FROM observations") {
			id := str(r["node_id"])
			entry := mapping(nodes[id])
			entry["error_code"] = r["error_code"]
			entry["checked_at"] = r["checked_at"]
			nodes[id] = entry
		}
		for _, r := range d.Rows("SELECT * FROM history_nodes") {
			mapping(nodes[str(r["node_id"])])["history_started_at"] = r["started_at"]
		}
	})
	atomicWrite(t.Export, canonical(M{"schema_version": 1, "nodes": nodes}), 0644)
}

// PurgeNodeRuntime removes ephemeral runtime telemetry for a deleted node
// (observations, live minute buckets, active/closed connections, cursors, and
// current NIC snapshot) while preserving historical accounting tables
// (snapshots, ledger_replacements, history_*, host_interface_days) so managed
// user lifetime quotas and past cluster reports remain accurate.
func (t Traffic) PurgeNodeRuntime(nodeID string) {
	if strings.TrimSpace(t.Path) == "" || !exists(t.Path) {
		return
	}
	dropBufferedLiveMinutes(t.Path, nodeID)
	if err := Attempt(func() {
		transaction(t.Path, true, func(d *DB) {
			d.Exec("DELETE FROM observations WHERE node_id=?", nodeID)
			d.Exec("DELETE FROM live_minutes WHERE node_id=?", nodeID)
			d.Exec("DELETE FROM connections WHERE node_id=?", nodeID)
			d.Exec("DELETE FROM connection_cursors WHERE node_id=?", nodeID)
			d.Exec("DELETE FROM host_interfaces WHERE node_id=?", nodeID)
			d.Exec("DELETE FROM history_hours WHERE node_id=?", nodeID)
			d.Exec("DELETE FROM meta WHERE key=?", "pending-ledger:"+nodeID)
		})
		if strings.TrimSpace(t.Export) != "" {
			hoursDir := filepath.Dir(hoursPath(t.Export, nodeID, "2000-01-01"))
			if entries, err := os.ReadDir(hoursDir); err == nil {
				for _, entry := range entries {
					if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".hours.json") {
						_ = os.Remove(filepath.Join(hoursDir, entry.Name()))
					}
				}
			}
			t.WriteExport()
		}
	}); err != nil {
		logInternalError("purge_node_runtime", err, "node_id", nodeID)
	}
}
