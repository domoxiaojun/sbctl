package sbctl

import (
	"context"
	"log"
	"strconv"
	"time"
)

func (s Settings) connectionRetentionDays() int {
	if s.ConnectionRetentionDays == 0 {
		return 90
	}
	return s.ConnectionRetentionDays
}
func connectionCutoff(days int, at time.Time) time.Time { return at.UTC().AddDate(0, 0, -days) }

func (t Traffic) pruneConnectionHistory(days int, at time.Time) {
	cutoff := connectionTime(connectionCutoff(days, at))
	purgeCachedConnectionGroups(t.Path, connectionCutoff(days, at))
	// Release the SQLite writer between batches when an operator shortens a large retention window.
	for {
		var deleted int64
		transaction(t.Path, true, func(d *DB) {
			deleted = d.Exec("DELETE FROM connections WHERE rowid IN (SELECT rowid FROM connections WHERE started_at<? ORDER BY started_at LIMIT 2048)", cutoff)
		})
		if deleted < 2048 {
			return
		}
	}
}
func (t Traffic) setConnectionRetention(days int) {
	transaction(t.Path, true, func(d *DB) { putMeta(d, "connection-retention-days", strconv.Itoa(days)) })
}
func (t Traffic) maintainConnectionRetention(ctx context.Context, days int) {
	for ctx.Err() == nil {
		if err := Attempt(func() { t.pruneConnectionHistory(days, time.Now()) }); err != nil {
			log.Printf("connection retention: %s", PublicFault(err).Code)
		}
		if stopped(ctx, time.Minute) {
			return
		}
	}
}
