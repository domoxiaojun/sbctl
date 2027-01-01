package sbctl

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	connectionPageSize       = 128
	maxConnectionBatchItems  = 1024
	connectionGapMergeWindow = 60 * time.Second
)

const (
	gapReasonSequenceSkip  = "sequence_skip"
	gapReasonCursorJump    = "cursor_jump"
	gapReasonInitialOffset = "initial_offset"
	gapReasonAgentReported = "agent_reported"
	gapReasonLegacyUnknown = "legacy_unknown"
)

type connectionPage struct {
	NodeID   string              `json:"node_id"`
	LedgerID string              `json:"ledger_id"`
	Next     int64               `json:"next"`
	Gap      bool                `json:"gap"`
	More     bool                `json:"more"`
	Items    []TrafficConnection `json:"items"`
}

type TrafficConnectionGapAckInput struct {
	Nodes  []string `json:"nodes,omitempty"`
	Before string   `json:"before,omitempty"`
}

func (in *TrafficConnectionGapAckInput) Validate() time.Time {
	if len(in.Nodes) > 500 {
		fail("INVALID_REQUEST", "单次最多忽略 500 台节点的缺口提示", 422)
	}
	seen := map[string]bool{}
	cleanNodes := make([]string, 0, len(in.Nodes))
	for _, raw := range in.Nodes {
		id := strings.TrimSpace(raw)
		if id == "" {
			continue
		}
		validIdentity(id)
		if !seen[id] {
			seen[id] = true
			cleanNodes = append(cleanNodes, id)
		}
	}
	slices.Sort(cleanNodes)
	in.Nodes = cleanNodes
	in.Before = strings.TrimSpace(in.Before)
	if in.Before == "" {
		return time.Now().UTC()
	}
	parsed, err := time.Parse(time.RFC3339Nano, in.Before)
	if err != nil {
		fail("INVALID_REQUEST", "截止时间格式无效，须为 RFC3339 时间戳", 422)
	}
	return parsed.UTC()
}

func recordConnectionGapEventTx(d *DB, node, ledgerID, reason string, missing int64, at time.Time) string {
	atStr := connectionTime(at)
	if missing < 0 {
		missing = 0
	}
	mergeCutoff := connectionTime(at.Add(-connectionGapMergeWindow))
	if recent := d.One(
		"SELECT id FROM connection_gap_events WHERE node_id=? AND ledger_id=? AND reason=? AND acknowledged=0 AND occurred_at>=? ORDER BY id DESC LIMIT 1",
		node, ledgerID, reason, mergeCutoff,
	); recent != nil {
		d.Exec(
			"UPDATE connection_gap_events SET occurred_at=?, missing_estimate=missing_estimate+? WHERE id=?",
			atStr, missing, integer(recent["id"]),
		)
		return atStr
	}
	d.Exec(
		"INSERT INTO connection_gap_events(node_id,ledger_id,occurred_at,reason,missing_estimate,acknowledged) VALUES (?,?,?,?,?,0)",
		node, ledgerID, atStr, reason, missing,
	)
	return atStr
}

func detectBatchGap(existing M, ledgerID string, after, next int64, itemCount int, pageGap bool) (reason string, missing int64) {
	sameLedger := existing != nil && str(existing["ledger_id"]) == ledgerID
	prevPageGap := sameLedger && integer(existing["last_page_gap"]) != 0
	batchSkip := (next - after) - int64(itemCount)
	if batchSkip < 0 {
		batchSkip = 0
	}
	var cursorJump int64
	if sameLedger && after > integer(existing["seq"]) {
		cursorJump = after - integer(existing["seq"])
	}
	var initOffset int64
	if !sameLedger && after > 0 {
		initOffset = after
	}
	switch {
	case cursorJump > 0:
		return gapReasonCursorJump, cursorJump + batchSkip
	case batchSkip > 0:
		return gapReasonSequenceSkip, batchSkip
	case initOffset > 0:
		return gapReasonInitialOffset, initOffset
	case pageGap && !prevPageGap:
		return gapReasonAgentReported, 0
	default:
		return "", 0
	}
}

func upsertConnectionCursorTx(d *DB, node, ledgerID string, next int64, pageGap bool, existing M, newReason string, missing int64, at time.Time) {
	sameLedger := existing != nil && str(existing["ledger_id"]) == ledgerID
	var historyGap, gapCount int64
	var lastGapAt, lastGapReason string
	if sameLedger {
		historyGap = integer(existing["history_gap"])
		lastGapAt = str(existing["last_gap_at"])
		lastGapReason = str(existing["last_gap_reason"])
		gapCount = integer(existing["gap_count"])
	}
	if newReason != "" {
		lastGapAt = recordConnectionGapEventTx(d, node, ledgerID, newReason, missing, at)
		historyGap = 1
		lastGapReason = newReason
		gapCount++
	}
	pageGapInt := int64(0)
	if pageGap {
		pageGapInt = 1
	}
	d.Exec(
		`INSERT INTO connection_cursors(node_id,ledger_id,seq,history_gap,last_page_gap,last_gap_at,last_gap_reason,gap_count)
		 VALUES (?,?,?,?,?,?,?,?)
		 ON CONFLICT(node_id) DO UPDATE SET
		   ledger_id=excluded.ledger_id,
		   seq=excluded.seq,
		   history_gap=excluded.history_gap,
		   last_page_gap=excluded.last_page_gap,
		   last_gap_at=excluded.last_gap_at,
		   last_gap_reason=excluded.last_gap_reason,
		   gap_count=excluded.gap_count`,
		node, ledgerID, next, historyGap, pageGapInt, lastGapAt, lastGapReason, gapCount,
	)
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
	nowUTC := time.Now().UTC()
	if existing != nil && existing["ledger_id"] == ledgerID && next <= integer(existing["seq"]) {
		acked = integer(existing["seq"])
		// Older Agents can restart from zero after a committed acknowledgement.
		// An empty page strictly behind our cursor describes already covered history.
		if len(items) == 0 && next == after && next < acked {
			return acked
		}
		prevPageGap := integer(existing["last_page_gap"]) != 0
		if pageGap && !prevPageGap {
			atStr := recordConnectionGapEventTx(d, node, ledgerID, gapReasonAgentReported, 0, nowUTC)
			d.Exec(
				"UPDATE connection_cursors SET history_gap=1, last_page_gap=1, last_gap_at=?, last_gap_reason=?, gap_count=gap_count+1 WHERE node_id=?",
				atStr, gapReasonAgentReported, node,
			)
		} else if !pageGap && prevPageGap {
			d.Exec("UPDATE connection_cursors SET last_page_gap=0 WHERE node_id=?", node)
		}
		return acked
	}
	if len(items) > 0 {
		storeTrafficConnections(d, node, items)
	}
	newReason, missing := detectBatchGap(existing, ledgerID, after, next, len(items), pageGap)
	upsertConnectionCursorTx(d, node, ledgerID, next, pageGap, existing, newReason, missing, nowUTC)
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
		if p.NodeID != node || p.LedgerID != s.LedgerID || p.Next < after || len(p.Items) > maxConnectionBatchItems ||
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
			newReason, missing := detectBatchGap(existing, p.LedgerID, after, p.Next, len(p.Items), p.Gap)
			upsertConnectionCursorTx(d, node, p.LedgerID, p.Next, p.Gap, existing, newReason, missing, time.Now().UTC())
		})
		if !p.More {
			return
		}
		after = p.Next
	}
}

func (t Traffic) AckConnectionGaps(nodes []string, before time.Time) M {
	beforeStr := connectionTime(before)
	clearedSet := map[string]bool{}
	var ackedEvents int64
	if strings.TrimSpace(t.Path) != "" && exists(t.Path) {
		transaction(t.Path, true, func(d *DB) {
			eventWhere := "acknowledged=0 AND occurred_at<=?"
			eventArgs := []any{beforeStr}
			cursorWhere := "history_gap<>0 AND (last_gap_at='' OR last_gap_at<=?)"
			cursorArgs := []any{beforeStr}
			if len(nodes) > 0 {
				clause, nArgs := nodeSQLIn("node_id", nodes)
				eventWhere += " AND " + clause
				eventArgs = append(eventArgs, nArgs...)
				cursorWhere += " AND " + clause
				cursorArgs = append(cursorArgs, nArgs...)
			}
			for _, r := range d.Rows("SELECT DISTINCT node_id FROM connection_gap_events WHERE "+eventWhere, eventArgs...) {
				if id := str(r["node_id"]); id != "" {
					clearedSet[id] = true
				}
			}
			for _, r := range d.Rows("SELECT node_id FROM connection_cursors WHERE "+cursorWhere, cursorArgs...) {
				if id := str(r["node_id"]); id != "" {
					clearedSet[id] = true
				}
			}
			ackedEvents = d.Exec("UPDATE connection_gap_events SET acknowledged=1 WHERE "+eventWhere, eventArgs...)
			// Clear history_gap only for nodes without newer unacknowledged gap events;
			// preserve seq, ledger_id, and last_page_gap to prevent sticky-agent re-triggers.
			d.Exec(
				"UPDATE connection_cursors SET history_gap=0 WHERE "+cursorWhere+
					" AND NOT EXISTS (SELECT 1 FROM connection_gap_events e WHERE e.node_id=connection_cursors.node_id AND e.acknowledged=0)",
				cursorArgs...,
			)
		})
	}
	clearedNodes := make([]string, 0, len(clearedSet))
	for id := range clearedSet {
		clearedNodes = append(clearedNodes, id)
	}
	slices.Sort(clearedNodes)
	return M{
		"acknowledged_events": ackedEvents,
		"cleared_nodes":       clearedNodes,
		"acknowledged_at":     now(),
	}
}

func (c *Control) AckTrafficConnectionGaps(actor, key string, input TrafficConnectionGapAckInput) M {
	before := input.Validate()
	path := "/traffic/connections/gaps/ack"
	reqBody := M{
		"nodes":  input.Nodes,
		"before": input.Before,
	}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
		})
		if out != nil {
			return
		}
		t := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
		out = t.AckConnectionGaps(input.Nodes, before)
		target := "全部节点"
		if len(input.Nodes) > 0 {
			target = "节点 " + strings.Join(input.Nodes, "、")
		}
		detail := fmt.Sprintf("忽略连接采集缺口提示（对象：%s；确认事件 %d 条，清理节点 %d 台）",
			target, integer(out["acknowledged_events"]), len(stringsOf(out["cleared_nodes"])),
		)
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "ack_connection_gaps", "controller", detail)
		})
	})
	return out
}

func connectionTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000000000Z")
}

func readTrafficDB(path string, fn func(*DB)) {
	transaction(path, false, fn)
}
