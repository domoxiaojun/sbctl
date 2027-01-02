package sbctl

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

func (s Settings) connectionRetentionDays() int {
	if s.ConnectionRetentionDays == 0 {
		return 14
	}
	return s.ConnectionRetentionDays
}
func connectionCutoff(days int, at time.Time) time.Time { return at.UTC().AddDate(0, 0, -days) }

func (t Traffic) pruneConnectionHistory(days int, at time.Time) {
	t.pruneConnectionHistoryWithCap(days, 0, at)
}

func (t Traffic) pruneConnectionHistoryWithCap(days, maxRows int, at time.Time) {
	_ = t.pruneConnectionHistoryWithCapCount(days, maxRows, at)
}

func (t Traffic) pruneConnectionHistoryWithCapCount(days, maxRows int, at time.Time) int64 {
	return t.pruneConnectionHistoryWithCapCountCtx(context.Background(), days, maxRows, at)
}

func (t Traffic) pruneConnectionHistoryWithCapCountCtx(ctx context.Context, days, maxRows int, at time.Time) int64 {
	cutoff := connectionTime(connectionCutoff(days, at))
	purgeCachedConnectionGroups(t.Path, connectionCutoff(days, at))
	var totalDeleted int64
	batches := 0
	// Release the SQLite writer between batches when an operator shortens a large retention window.
	for ctx.Err() == nil {
		var deleted int64
		transaction(t.Path, true, func(d *DB) {
			deleted = d.Exec("DELETE FROM connections WHERE rowid IN (SELECT rowid FROM connections WHERE started_at<? ORDER BY started_at ASC, connection_id ASC, node_id ASC LIMIT 2048)", cutoff)
		})
		totalDeleted += deleted
		batches++
		if batches%16 == 0 {
			_ = probeWALCheckpointPassive(t.Path)
		}
		if deleted < 2048 {
			break
		}
	}
	if maxRows > 0 && ctx.Err() == nil {
		trimmed := false
		maxTrimmedStarted := ""
		var remainingExcess int64
		transaction(t.Path, false, func(d *DB) {
			count := integer(d.Value("SELECT count(*) FROM connections"))
			if count > int64(maxRows) {
				remainingExcess = count - int64(maxRows)
			}
		})
		for remainingExcess > 0 && ctx.Err() == nil {
			batchSize := min(int64(2048), remainingExcess)
			var deleted int64
			var batchMax string
			transaction(t.Path, true, func(d *DB) {
				// Align ORDER BY with traffic_connections_started_order(started_at,connection_id,node_id) to avoid temp B-tree sort.
				rows := d.Rows("SELECT rowid,started_at FROM connections ORDER BY started_at ASC, connection_id ASC, node_id ASC LIMIT ?", batchSize)
				if len(rows) == 0 {
					return
				}
				batchMax = str(rows[len(rows)-1]["started_at"])
				deleted = d.Exec("DELETE FROM connections WHERE rowid IN (SELECT rowid FROM connections ORDER BY started_at ASC, connection_id ASC, node_id ASC LIMIT ?)", batchSize)
			})
			totalDeleted += deleted
			remainingExcess -= deleted
			batches++
			if batches%16 == 0 {
				_ = probeWALCheckpointPassive(t.Path)
			}
			if deleted > 0 {
				trimmed = true
				if batchMax > maxTrimmedStarted {
					maxTrimmedStarted = batchMax
				}
			}
			if deleted == 0 {
				break
			}
		}
		if trimmed {
			purgeCutoff := at.AddDate(100, 0, 0)
			if maxTrimmedStarted != "" {
				if parsed, err := time.Parse(time.RFC3339Nano, maxTrimmedStarted); err == nil {
					purgeCutoff = parsed.Add(time.Nanosecond)
				}
			}
			purgeCachedConnectionGroups(t.Path, purgeCutoff)
		}
	}
	hourCutoff := at.In(trafficZone).AddDate(0, 0, -hourlyRetentionDays).Format(hourKey)
	revCutoff := at.UTC().AddDate(0, 0, -days-1).Format(time.DateOnly)
	transaction(t.Path, true, func(d *DB) {
		d.Exec("DELETE FROM connection_gap_events WHERE occurred_at<?", cutoff)
		d.Exec(`UPDATE connection_cursors SET history_gap=0
			WHERE history_gap<>0 AND last_gap_at<>'' AND last_gap_at<?
			  AND NOT EXISTS (SELECT 1 FROM connection_gap_events e WHERE e.node_id=connection_cursors.node_id AND e.acknowledged=0)`, cutoff)
		d.Exec("DELETE FROM history_hours WHERE hour<?", hourCutoff)
		d.Exec("DELETE FROM connection_day_revisions WHERE day<?", revCutoff)
		managedCutoff := at.In(trafficZone).AddDate(0, 0, -managedUsageDays+1).Format(time.DateOnly)
		managedHourCutoff := at.In(trafficZone).AddDate(0, 0, -14).Format(hourKey)
		d.Exec("DELETE FROM managed_usage_days WHERE day<?", managedCutoff)
		d.Exec("DELETE FROM managed_usage_hours WHERE hour<?", managedHourCutoff)
		d.Exec("DELETE FROM managed_usage_spans WHERE day_from<?", managedCutoff)
		d.Exec("DELETE FROM managed_usage_coverage WHERE day<?", managedCutoff)
	})
	if t.Export != "" {
		historyRoot := filepath.Join(filepath.Dir(t.Export), "history")
		if dirs, err := os.ReadDir(historyRoot); err == nil {
			dayCutoff := at.In(trafficZone).AddDate(0, 0, -hourlyRetentionDays).Format(time.DateOnly)
			for _, dir := range dirs {
				if dir.IsDir() {
					_ = Attempt(func() { pruneHourlyExports(filepath.Join(historyRoot, dir.Name()), dayCutoff) })
				}
			}
		}
	}
	incrementalVacuum(t.Path, 2048)
	return totalDeleted
}
func (t Traffic) setConnectionRetention(days int) {
	transaction(t.Path, true, func(d *DB) { putMeta(d, "connection-retention-days", strconv.Itoa(days)) })
}
func (t Traffic) readConnectionRetentionDays(fallback int) int {
	out := fallback
	_ = Attempt(func() {
		if !exists(t.Path) {
			return
		}
		transaction(t.Path, false, func(d *DB) {
			if n, err := strconv.Atoi(str(d.Value("SELECT value FROM meta WHERE key='connection-retention-days'"))); err == nil && n >= 7 && n <= 365 {
				out = n
			}
		})
	})
	return out
}
func (t Traffic) maintainConnectionRetention(ctx context.Context, days int, maxRows ...int) {
	capRows := 0
	if len(maxRows) > 0 {
		capRows = maxRows[0]
	}
	for ctx.Err() == nil {
		effectiveDays := t.readConnectionRetentionDays(days)
		if err := Attempt(func() { _ = t.pruneConnectionHistoryWithCapCountCtx(ctx, effectiveDays, capRows, time.Now()) }); err != nil {
			logInternalError("connection_retention", err)
		}
		if stopped(ctx, 10*time.Minute) {
			return
		}
	}
}
