package sbctl

import (
	"time"
)

const connectionPageSize = 128

type connectionPage struct {
	NodeID   string              `json:"node_id"`
	LedgerID string              `json:"ledger_id"`
	Next     int64               `json:"next"`
	Gap      bool                `json:"gap"`
	More     bool                `json:"more"`
	Items    []TrafficConnection `json:"items"`
}

// IngestConnectionBatch commits a pushed connection lifecycle page from an
// embedded sing-box Agent in a single write transaction.
func (t Traffic) IngestConnectionBatch(node, ledgerID string, after, next int64, pageGap bool, items []TrafficConnection) (acked int64) {
	if after < 0 || next < after || next-after < int64(len(items)) {
		fail("STATS_PROTOCOL", "连接明细游标范围无效", 422)
	}
	transaction(t.Path, true, func(d *DB) {
		acked = ingestConnectionBatchTx(d, node, ledgerID, after, next, pageGap, items)
	})
	return acked
}

func ingestConnectionBatchTx(d *DB, node, ledgerID string, after, next int64, pageGap bool, items []TrafficConnection) (acked int64) {
	if after < 0 || next < after || next-after < int64(len(items)) {
		fail("STATS_PROTOCOL", "连接明细游标范围无效", 422)
	}
	row := d.One("SELECT ledger_id FROM snapshots WHERE node_id=?", node)
	if row == nil || row["ledger_id"] != ledgerID {
		fail("LEDGER_CHANGED", "连接明细对应账本已更换", 409)
	}
	existing := d.One("SELECT * FROM connection_cursors WHERE node_id=?", node)
	if existing != nil && existing["ledger_id"] == ledgerID && next <= integer(existing["seq"]) {
		acked = integer(existing["seq"])
		// Older Agents can restart from zero after a committed acknowledgement.
		// An empty page strictly behind our cursor describes already covered history.
		if pageGap && !(len(items) == 0 && next == after && next < acked) {
			d.Exec("UPDATE connection_cursors SET history_gap=1 WHERE node_id=?", node)
		}
		return acked
	}
	if len(items) > 0 {
		storeTrafficConnections(d, node, items)
	}
	gap := pageGap || next-after > int64(len(items)) || (existing == nil && after > 0) || (existing != nil && (existing["ledger_id"] != ledgerID || integer(existing["history_gap"]) != 0))
	if existing != nil && existing["ledger_id"] == ledgerID && after > integer(existing["seq"]) {
		gap = true
	}
	d.Exec("INSERT INTO connection_cursors VALUES (?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET ledger_id=excluded.ledger_id,seq=excluded.seq,history_gap=excluded.history_gap", node, ledgerID, next, gap)
	return next
}

func (t Traffic) syncConnectionPages(transport Transport, link NodeConnection, node string, s Snapshot) {
	var after int64
	transaction(t.Path, false, func(d *DB) {
		after = integer(d.Value("SELECT seq FROM connection_cursors WHERE node_id=? AND ledger_id=?", node, s.LedgerID))
	})
	for range 16 {
		var p connectionPage
		decode(canonical(transport.Call(link, M{"action": "connections", "node_id": node, "after": after}, true)), &p)
		if p.NodeID != node || p.LedgerID != s.LedgerID || p.Next < after || len(p.Items) > 256 ||
			(len(p.Items) > 0 && p.Next-after < int64(len(p.Items))) || (p.More && p.Next <= after) {
			fail("STATS_PROTOCOL", "连接明细回执无效", 503)
		}
		transaction(t.Path, true, func(d *DB) {
			row := d.One("SELECT ledger_id FROM snapshots WHERE node_id=?", node)
			if row == nil || row["ledger_id"] != p.LedgerID {
				fail("LEDGER_CHANGED", "连接明细对应账本已更换")
			}
			existing := d.One("SELECT * FROM connection_cursors WHERE node_id=?", node)
			if existing != nil && existing["ledger_id"] == p.LedgerID && integer(existing["seq"]) != after {
				fail("STATS_CURSOR_CHANGED", "连接明细游标已变化，请重试")
			}
			storeTrafficConnections(d, node, p.Items)
			gap := p.Gap || (existing != nil && (existing["ledger_id"] != p.LedgerID || integer(existing["history_gap"]) != 0))
			d.Exec("INSERT INTO connection_cursors VALUES (?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET ledger_id=excluded.ledger_id,seq=excluded.seq,history_gap=excluded.history_gap", node, p.LedgerID, p.Next, gap)
		})
		if !p.More {
			return
		}
		after = p.Next
	}
}

func connectionTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func readTrafficDB(path string, fn func(*DB)) {
	transaction(path, false, fn)
}
