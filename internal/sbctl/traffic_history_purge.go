package sbctl

import (
	"fmt"
	"maps"
	"math/big"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

const ledgerBaselinePrefix = "ledger-baseline:"

type ledgerCounterBaseline struct {
	Upload   string `json:"upload_bytes"`
	Download string `json:"download_bytes"`
}

type ledgerBaseline struct {
	LedgerID     string                           `json:"ledger_id"`
	ResetAt      string                           `json:"reset_at"`
	Inbounds     map[string]ledgerCounterBaseline `json:"inbounds,omitempty"`
	Outbounds    map[string]ledgerCounterBaseline `json:"outbounds,omitempty"`
	LocalUsers   map[string]ledgerCounterBaseline `json:"local_users,omitempty"`
	ManagedUsers map[string]ledgerCounterBaseline `json:"managed_users,omitempty"`
}

type TrafficHistoryPurgeInput struct {
	Scopes []string `json:"scopes"`
	Before string   `json:"before,omitempty"`
	Node   string   `json:"node,omitempty"`
}

func (in *TrafficHistoryPurgeInput) Validate() {
	in.Before = strings.TrimSpace(in.Before)
	in.Node = strings.TrimSpace(in.Node)
	if in.Node != "" {
		validIdentity(in.Node)
	}
	if in.Before != "" {
		parsePurgeBefore(in.Before)
	}
	if len(in.Scopes) == 0 {
		fail("INVALID_REQUEST", "请至少选择一项要清理的历史记录类型", 422)
	}
	allowed := map[string]bool{
		"connections":  true,
		"trends":       true,
		"live_minutes": true,
		"cumulative":   true,
	}
	seen := map[string]bool{}
	normalized := make([]string, 0, len(in.Scopes))
	for _, raw := range in.Scopes {
		s := strings.TrimSpace(raw)
		if !allowed[s] {
			fail("INVALID_REQUEST", "不支持的清理类型："+s, 422)
		}
		if !seen[s] {
			seen[s] = true
			normalized = append(normalized, s)
		}
	}
	in.Scopes = normalized
}

func parsePurgeBefore(raw string) time.Time {
	day, err := time.ParseInLocation(time.DateOnly, raw, trafficZone)
	if err != nil || day.Format(time.DateOnly) != raw {
		fail("INVALID_REQUEST", "截止日期格式无效，须为 YYYY-MM-DD", 422)
	}
	tomorrow := time.Now().In(trafficZone).AddDate(0, 0, 1)
	maxDay := time.Date(tomorrow.Year(), tomorrow.Month(), tomorrow.Day(), 0, 0, 0, 0, trafficZone)
	if day.After(maxDay) {
		fail("INVALID_REQUEST", "截止日期不能晚于明天", 422)
	}
	return day
}

func subtractCounterStr(raw, base string) string {
	r := bytesInt(raw)
	if base == "" || base == "0" {
		return r.String()
	}
	b := bytesInt(base)
	if r.Cmp(b) <= 0 {
		return "0"
	}
	return new(big.Int).Sub(r, b).String()
}

func applyLedgerBaselineRow(row M, base ledgerCounterBaseline) (M, bool) {
	up := subtractCounterStr(str(row["upload_bytes"]), base.Upload)
	down := subtractCounterStr(str(row["download_bytes"]), base.Download)
	if !boolean(row["active"]) && up == "0" && down == "0" {
		return nil, false
	}
	cloned := maps.Clone(row)
	cloned["upload_bytes"] = up
	cloned["download_bytes"] = down
	return cloned, true
}

func decodeLedgerBaseline(raw any) *ledgerBaseline {
	if raw == nil {
		return nil
	}
	var out ledgerBaseline
	err := Attempt(func() {
		switch v := raw.(type) {
		case string:
			if strings.TrimSpace(v) == "" {
				return
			}
			decodeTrusted([]byte(v), &out)
		default:
			decodeTrusted(canonical(v), &out)
		}
	})
	if err != nil || out.LedgerID == "" {
		return nil
	}
	return &out
}

func invalidateHistoryCache(root string) {
	bumpHistoryGen()
	historyCache.Lock()
	defer historyCache.Unlock()
	if root == "" {
		historyCache.entries = map[string]historyEntry{}
		historyCache.bytes = 0
		return
	}
	prefix := filepath.Clean(root) + string(os.PathSeparator)
	for key, entry := range historyCache.entries {
		if strings.HasPrefix(key, prefix) || key == root {
			historyCache.bytes -= entry.size
			delete(historyCache.entries, key)
		}
	}
}

func pruneHistoryExportFiles(exportPath, nodeFilter, beforeDay string) {
	if strings.TrimSpace(exportPath) == "" {
		return
	}
	historyRoot := filepath.Join(filepath.Dir(exportPath), "history")
	dirs, err := os.ReadDir(historyRoot)
	if err != nil {
		return
	}
	for _, dir := range dirs {
		if !dir.IsDir() {
			continue
		}
		if nodeFilter != "" && dir.Name() != nodeFilter {
			continue
		}
		nodeDir := filepath.Join(historyRoot, dir.Name())
		entries, err := os.ReadDir(nodeDir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			name := entry.Name()
			var day string
			switch {
			case strings.HasSuffix(name, ".hours.json"):
				day = strings.TrimSuffix(name, ".hours.json")
			case strings.HasSuffix(name, ".json"):
				day = strings.TrimSuffix(name, ".json")
			default:
				continue
			}
			if beforeDay == "" || day < beforeDay {
				_ = os.Remove(filepath.Join(nodeDir, name))
			}
		}
		invalidateHistoryCache(nodeDir)
	}
}

func (t Traffic) HistorySummary(node, before string) M {
	node = strings.TrimSpace(node)
	before = strings.TrimSpace(before)
	if node != "" {
		validIdentity(node)
	}
	var cutoffTime time.Time
	hasBefore := before != ""
	if hasBefore {
		cutoffTime = parsePurgeBefore(before)
	}
	out := M{
		"traffic_db_bytes":         fileSizeBytes(t.Path),
		"connections_count":        int64(0),
		"history_days_count":       int64(0),
		"history_hours_count":      int64(0),
		"managed_usage_days_count": int64(0),
		"live_minutes_count":       int64(0),
		"snapshots_count":          int64(0),
		"before":                   before,
		"node":                     node,
	}
	if strings.TrimSpace(t.Path) == "" || !exists(t.Path) {
		return out
	}
	readTrafficDB(t.Path, func(d *DB) {
		if hasBefore {
			connCutoff := connectionTime(cutoffTime)
			hourCutoff := cutoffTime.In(trafficZone).Format(hourKey)
			minCutoff := cutoffTime.UTC().Unix()
			out["connections_count"] = integer(d.Value("SELECT count(*) FROM connections WHERE (?='' OR node_id=?) AND started_at<?", node, node, connCutoff))
			out["history_days_count"] = integer(d.Value("SELECT count(*) FROM history_days WHERE (?='' OR node_id=?) AND day<?", node, node, before))
			out["history_hours_count"] = integer(d.Value("SELECT count(*) FROM history_hours WHERE (?='' OR node_id=?) AND hour<?", node, node, hourCutoff))
			out["managed_usage_days_count"] = integer(d.Value("SELECT count(*) FROM managed_usage_days WHERE (?='' OR node_id=?) AND day<?", node, node, before)) +
				integer(d.Value("SELECT count(*) FROM managed_usage_hours WHERE (?='' OR node_id=?) AND hour<?", node, node, before+"T00")) +
				integer(d.Value("SELECT count(*) FROM managed_usage_spans WHERE (?='' OR node_id=?) AND day_to<?", node, node, before))
			out["live_minutes_count"] = integer(d.Value("SELECT count(*) FROM live_minutes WHERE (?='' OR node_id=?) AND minute<?", node, node, minCutoff))
		} else {
			out["connections_count"] = integer(d.Value("SELECT count(*) FROM connections WHERE (?='' OR node_id=?)", node, node))
			out["history_days_count"] = integer(d.Value("SELECT count(*) FROM history_days WHERE (?='' OR node_id=?)", node, node))
			out["history_hours_count"] = integer(d.Value("SELECT count(*) FROM history_hours WHERE (?='' OR node_id=?)", node, node))
			out["managed_usage_days_count"] = integer(d.Value("SELECT count(*) FROM managed_usage_days WHERE (?='' OR node_id=?)", node, node)) +
				integer(d.Value("SELECT count(*) FROM managed_usage_hours WHERE (?='' OR node_id=?)", node, node)) +
				integer(d.Value("SELECT count(*) FROM managed_usage_spans WHERE (?='' OR node_id=?)", node, node))
			out["live_minutes_count"] = integer(d.Value("SELECT count(*) FROM live_minutes WHERE (?='' OR node_id=?)", node, node))
		}
		out["snapshots_count"] = integer(d.Value("SELECT count(*) FROM snapshots WHERE (?='' OR node_id=?)", node, node))
	})
	return out
}

func (t Traffic) PurgeHistory(input TrafficHistoryPurgeInput) M {
	input.Validate()
	hasBefore := input.Before != ""
	var cutoffTime time.Time
	if hasBefore {
		cutoffTime = parsePurgeBefore(input.Before)
	}
	scopeSet := map[string]bool{}
	for _, s := range input.Scopes {
		scopeSet[s] = true
	}

	beforeBytes := fileSizeBytes(t.Path)
	var deletedConnections, deletedHistoryDays, deletedHistoryHours, deletedManagedRows, deletedLiveMinutes, resetLedgerNodes int64

	if strings.TrimSpace(t.Path) != "" && exists(t.Path) {
		if scopeSet["connections"] {
			if hasBefore {
				purgeCachedConnectionGroups(t.Path, cutoffTime)
				connCutoff := connectionTime(cutoffTime)
				for {
					var deleted int64
					transaction(t.Path, true, func(d *DB) {
						deleted = d.Exec("DELETE FROM connections WHERE rowid IN (SELECT rowid FROM connections WHERE (?='' OR node_id=?) AND started_at<? ORDER BY started_at LIMIT 2048)", input.Node, input.Node, connCutoff)
					})
					deletedConnections += deleted
					if deleted < 2048 {
						break
					}
				}
				transaction(t.Path, true, func(d *DB) {
					d.Exec("DELETE FROM connection_gap_events WHERE (?='' OR node_id=?) AND occurred_at<?", input.Node, input.Node, connCutoff)
					d.Exec(`UPDATE connection_cursors SET history_gap=0
						WHERE (?='' OR node_id=?) AND history_gap<>0 AND last_gap_at<>'' AND last_gap_at<?
						  AND NOT EXISTS (SELECT 1 FROM connection_gap_events e WHERE e.node_id=connection_cursors.node_id AND e.acknowledged=0)`, input.Node, input.Node, connCutoff)
				})
			} else {
				purgeCachedConnectionGroups(t.Path, time.Now().AddDate(100, 0, 0))
				for {
					var deleted int64
					transaction(t.Path, true, func(d *DB) {
						deleted = d.Exec("DELETE FROM connections WHERE rowid IN (SELECT rowid FROM connections WHERE (?='' OR node_id=?) LIMIT 2048)", input.Node, input.Node)
					})
					deletedConnections += deleted
					if deleted < 2048 {
						break
					}
				}
				transaction(t.Path, true, func(d *DB) {
					d.Exec("DELETE FROM connection_gap_events WHERE (?='' OR node_id=?)", input.Node, input.Node)
					// Preserve seq, ledger_id, and last_page_gap so Agents do not replay
					// purged connections or immediately re-fire a sticky pageGap flag.
					d.Exec("UPDATE connection_cursors SET history_gap=0, last_gap_at='', last_gap_reason='', gap_count=0 WHERE (?='' OR node_id=?)", input.Node, input.Node)
				})
			}
		}

		if scopeSet["trends"] {
			func() {
				if strings.TrimSpace(t.Export) != "" {
					unlock := fileLock(t.Export+".lock", 10*time.Second)
					defer unlock()
				}
				transaction(t.Path, true, func(d *DB) {
					if hasBefore {
						hourCutoff := cutoffTime.In(trafficZone).Format(hourKey)
						deletedHistoryDays = d.Exec("DELETE FROM history_days WHERE (?='' OR node_id=?) AND day<?", input.Node, input.Node, input.Before)
						deletedHistoryHours = d.Exec("DELETE FROM history_hours WHERE (?='' OR node_id=?) AND hour<?", input.Node, input.Node, hourCutoff)
						deletedManagedRows += d.Exec("DELETE FROM managed_usage_days WHERE (?='' OR node_id=?) AND day<?", input.Node, input.Node, input.Before)
						deletedManagedRows += d.Exec("DELETE FROM managed_usage_hours WHERE (?='' OR node_id=?) AND hour<?", input.Node, input.Node, input.Before+"T00")
						deletedManagedRows += d.Exec("DELETE FROM managed_usage_spans WHERE (?='' OR node_id=?) AND day_to<?", input.Node, input.Node, input.Before)
						d.Exec("DELETE FROM managed_usage_coverage WHERE (?='' OR node_id=?) AND day<?", input.Node, input.Node, input.Before)
						cutoffStamp := cutoffTime.UTC().Format(time.RFC3339)
						d.Exec("UPDATE history_nodes SET started_at=? WHERE (?='' OR node_id=?) AND started_at<?", cutoffStamp, input.Node, input.Node, cutoffStamp)
					} else {
						deletedHistoryDays = d.Exec("DELETE FROM history_days WHERE (?='' OR node_id=?)", input.Node, input.Node)
						deletedHistoryHours = d.Exec("DELETE FROM history_hours WHERE (?='' OR node_id=?)", input.Node, input.Node)
						deletedManagedRows += d.Exec("DELETE FROM managed_usage_days WHERE (?='' OR node_id=?)", input.Node, input.Node)
						deletedManagedRows += d.Exec("DELETE FROM managed_usage_hours WHERE (?='' OR node_id=?)", input.Node, input.Node)
						deletedManagedRows += d.Exec("DELETE FROM managed_usage_spans WHERE (?='' OR node_id=?)", input.Node, input.Node)
						d.Exec("DELETE FROM managed_usage_coverage WHERE (?='' OR node_id=?)", input.Node, input.Node)
						d.Exec("UPDATE history_nodes SET started_at=? WHERE (?='' OR node_id=?)", now(), input.Node, input.Node)
					}
				})
				pruneHistoryExportFiles(t.Export, input.Node, input.Before)
			}()
		}

		if scopeSet["live_minutes"] {
			if !hasBefore {
				dropBufferedLiveMinutes(t.Path, input.Node)
			} else {
				flushPendingLiveMinutes(t.Path)
			}
			transaction(t.Path, true, func(d *DB) {
				if hasBefore {
					deletedLiveMinutes = d.Exec("DELETE FROM live_minutes WHERE (?='' OR node_id=?) AND minute<?", input.Node, input.Node, cutoffTime.UTC().Unix())
				} else {
					deletedLiveMinutes = d.Exec("DELETE FROM live_minutes WHERE (?='' OR node_id=?)", input.Node, input.Node)
				}
			})
		}

		if scopeSet["cumulative"] {
			resetAt := now()
			transaction(t.Path, true, func(d *DB) {
				snaps := d.Rows("SELECT node_id,ledger_id,document FROM snapshots WHERE (?='' OR node_id=?)", input.Node, input.Node)
				replByNode := map[string][]string{}
				for _, rr := range d.Rows("SELECT node_id,document FROM ledger_replacements WHERE (?='' OR node_id=?)", input.Node, input.Node) {
					nid := str(rr["node_id"])
					replByNode[nid] = append(replByNode[nid], str(rr["document"]))
				}
				for _, row := range snaps {
					nid := str(row["node_id"])
					var s Snapshot
					decodeTrusted([]byte(str(row["document"])), &s)
					base := ledgerBaseline{
						LedgerID:     str(row["ledger_id"]),
						ResetAt:      resetAt,
						Inbounds:     map[string]ledgerCounterBaseline{},
						Outbounds:    map[string]ledgerCounterBaseline{},
						LocalUsers:   map[string]ledgerCounterBaseline{},
						ManagedUsers: map[string]ledgerCounterBaseline{},
					}
					for _, in := range s.Inbounds {
						base.Inbounds[in.identity()] = ledgerCounterBaseline{Upload: in.Upload, Download: in.Download}
					}
					for _, out := range s.Outbounds {
						base.Outbounds[out.Tag] = ledgerCounterBaseline{Upload: out.Upload, Download: out.Download}
					}
					for _, lu := range s.LocalUsers {
						base.LocalUsers[lu.Name] = ledgerCounterBaseline{Upload: lu.Upload, Download: lu.Download}
					}
					managedTotals := parseManagedUsersDoc(str(row["document"]))
					for _, rdoc := range replByNode[nid] {
						mergeManagedUserTotals(managedTotals, parseManagedUsersDoc(rdoc))
					}
					for uid, amt := range managedTotals {
						base.ManagedUsers[uid] = ledgerCounterBaseline{
							Upload:   nonNegativeBigInt(amt.Upload).String(),
							Download: nonNegativeBigInt(amt.Download).String(),
						}
					}
					putMeta(d, ledgerBaselinePrefix+nid, string(canonical(base)))
					resetLedgerNodes++
				}
			})
		}

		if scopeSet["trends"] || scopeSet["cumulative"] {
			if err := Attempt(t.WriteExport); err != nil {
				bumpTrafficTelemetryMem(t.Path)
			}
		}
		incrementalVacuum(t.Path, 4096)
	}

	return M{
		"scopes":                     input.Scopes,
		"node":                       input.Node,
		"before":                     input.Before,
		"deleted_connections":        deletedConnections,
		"deleted_history_days":       deletedHistoryDays,
		"deleted_history_hours":      deletedHistoryHours,
		"deleted_managed_usage_rows": deletedManagedRows,
		"deleted_live_minutes":       deletedLiveMinutes,
		"reset_ledger_nodes":         resetLedgerNodes,
		"traffic_db_bytes_before":    beforeBytes,
		"traffic_db_bytes_after":     fileSizeBytes(t.Path),
		"purged_at":                  now(),
	}
}

func (c *Control) TrafficHistorySummary(q url.Values) M {
	t := Traffic{c.Settings.TrafficDB, c.Settings.TrafficSnapshot}
	return t.HistorySummary(q.Get("node"), q.Get("before"))
}

func (c *Control) PurgeTrafficHistory(actor, key string, input TrafficHistoryPurgeInput) M {
	input.Validate()
	path := "/traffic/history/purge"
	reqBody := M{
		"scopes": input.Scopes,
		"before": input.Before,
		"node":   input.Node,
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
		out = t.PurgeHistory(input)
		scopeNames := slices.Clone(input.Scopes)
		scopeDesc := strings.Join(scopeNames, ",")
		target := "全部节点"
		if input.Node != "" {
			target = "节点 " + input.Node
		}
		rangeDesc := "全部历史"
		if input.Before != "" {
			rangeDesc = input.Before + " 之前"
		}
		detail := fmt.Sprintf("手动清理流量历史（范围：%s；对象：%s；时间：%s；连接 %d 条，日趋势 %d 条，时趋势 %d 条，分钟 %d 条，账本归零 %d 节点）",
			scopeDesc, target, rangeDesc,
			integer(out["deleted_connections"]),
			integer(out["deleted_history_days"]),
			integer(out["deleted_history_hours"]),
			integer(out["deleted_live_minutes"]),
			integer(out["reset_ledger_nodes"]),
		)
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, reqBody, out, 200, false)
			audit(d, actor, "purge_traffic_history", "controller", detail)
		})
	})
	return out
}
