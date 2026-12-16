package sbctl

import (
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"golang.org/x/sys/unix"
)

type queueHealth struct {
	Pending       int64  `json:"pending"`
	OldestSeconds *int64 `json:"oldest_seconds"`
}

// Report an age only if all pending items have a timestamp. In particular,
// upgrading a running controller doesn't invent an age for older publications.
func summarizeQueue(row M, at time.Time) *queueHealth {
	out := &queueHealth{Pending: integer(row["pending"])}
	if out.Pending > 0 && integer(row["observed"]) == out.Pending {
		oldest, err := time.Parse(time.RFC3339Nano, str(row["oldest"]))
		if err == nil && !oldest.After(at) {
			secs := int64(at.Sub(oldest) / time.Second)
			out.OldestSeconds = &secs
		}
	}
	return out
}

type subscriptionStoreHealth struct {
	State   string `json:"state"`
	Sampled bool   `json:"sampled"`
}

type diskHealth struct {
	Control *uint64 `json:"control"`
	Traffic *uint64 `json:"traffic"`
	Backup  *uint64 `json:"backup"`
}

type operationalHealth struct {
	Lifecycle             *queueHealth            `json:"lifecycle"`
	Revoke                *queueHealth            `json:"revoke"`
	Publication           *queueHealth            `json:"publication"`
	DiskAvailableBytes    diskHealth              `json:"disk_available_bytes"`
	SubscriptionStore     subscriptionStoreHealth `json:"subscription_store"`
	RestoreState          string                  `json:"restore_state"`
	LastRestoreVerifiedAt *string                 `json:"last_restore_verified_at"`
	LastRestoreBackupAt   *string                 `json:"last_restore_backup_at"`
}

// Use the actual configured file or directory so separately mounted databases
// and backup volumes don't accidentally report the root partition's capacity.
func availableDiskBytes(path string, directory bool) *uint64 {
	info, err := os.Stat(path)
	if err != nil || (directory && !info.IsDir()) || (!directory && !info.Mode().IsRegular()) {
		return nil
	}
	var stat unix.Statfs_t
	if err := unix.Statfs(path, &stat); err != nil || stat.Bsize <= 0 {
		return nil
	}
	blockSize, freeBlocks := uint64(stat.Bsize), uint64(stat.Bavail)
	if freeBlocks > math.MaxUint64/blockSize {
		return nil
	}
	free := freeBlocks * blockSize
	return &free
}

func (c *Control) publicationStoreHealth(published M) subscriptionStoreHealth {
	out := subscriptionStoreHealth{State: "unavailable", Sampled: false}
	if c.Public.Root == "" {
		return out
	}
	if st, err := os.Stat(c.Public.Root); err != nil || !st.IsDir() {
		return out
	}
	info, err := os.Lstat(filepath.Join(c.Public.Root, "index.json"))
	if os.IsNotExist(err) && published == nil {
		out.State = "empty"
		return out
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxPublicIndexBytes {
		return out
	}
	if err := Attempt(func() {
		idx := c.Public.cachedCurrent()
		if published == nil && len(idx) == 0 {
			out.State = "empty"
			return
		}
		name := "mihomo.yaml"
		key, rev := str(published["token_hash"]), integer(published["publish_revision"])
		if !hashRE.MatchString(key) || rev < 1 {
			return
		}
		entry := mapping(idx[key])
		expected := str(mapping(entry["files"])[name])
		if integer(entry["revision"]) != rev || !hashRE.MatchString(expected) {
			return
		}
		path := filepath.Join(c.Public.Root, "data", key, strconv.FormatInt(rev, 10), name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			return
		}
		if body := readLimited(path, 1<<20); hash(body) == expected {
			out.State, out.Sampled = "readable", true
		}
	}); err != nil {
		return subscriptionStoreHealth{State: "unavailable"}
	}
	return out
}

func (c *Control) operationalHealth(at time.Time) operationalHealth {
	parent := c.Settings.backupDir()
	out := operationalHealth{
		DiskAvailableBytes: diskHealth{
			Control: availableDiskBytes(c.Settings.ControlDB, false),
			Traffic: availableDiskBytes(c.Settings.TrafficDB, false),
			Backup:  availableDiskBytes(parent, true),
		},
		SubscriptionStore: subscriptionStoreHealth{State: "unknown"},
		RestoreState:      "unknown",
	}
	var published M
	var lifecycle, revoke, publication *queueHealth
	if err := Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			for _, row := range d.Rows(`
WITH pending(kind, since_at) AS (
 SELECT CASE WHEN o.kind IN ('disable_user','rotate_credentials','retire_inbound','retire_node') OR ot.state='revoke_blocked'
             THEN 'revoke' ELSE 'lifecycle' END, o.created_at
 FROM outbox x JOIN operations o ON o.id=x.operation_id
 LEFT JOIN operation_targets ot ON ot.operation_id=x.operation_id AND ot.node_id=x.node_id
 WHERE x.state<>'done'
 UNION ALL
 SELECT 'lifecycle', created_at FROM node_jobs WHERE state IN ('queued','running')
 UNION ALL
 SELECT CASE s.state WHEN 'revoke_pending' THEN 'revoke' ELSE 'publication' END, p.since_at
 FROM subscriptions s LEFT JOIN subscription_pending_since p ON p.user_id=s.user_id
 WHERE s.state IN ('pending','revoke_pending')
)
SELECT k.kind, COUNT(p.kind) AS pending, COUNT(p.since_at) AS observed, MIN(p.since_at) AS oldest
FROM (SELECT 'lifecycle' AS kind UNION ALL SELECT 'revoke' UNION ALL SELECT 'publication') k
LEFT JOIN pending p ON p.kind=k.kind GROUP BY k.kind`) {
				q := summarizeQueue(row, at)
				switch row["kind"] {
				case "lifecycle":
					lifecycle = q
				case "revoke":
					revoke = q
				case "publication":
					publication = q
				}
			}
			published = d.One("SELECT token_hash,publish_revision FROM subscriptions WHERE state='published' ORDER BY user_id LIMIT 1")
		})
	}); err == nil {
		out.Lifecycle, out.Revoke, out.Publication = lifecycle, revoke, publication
		out.SubscriptionStore = c.publicationStoreHealth(published)
	}
	// A missing backup mount is unknown, not proof that a verification has
	// never happened. Don't look at a parent directory or manufacture a receipt.
	if st, err := os.Stat(parent); err == nil && st.IsDir() {
		if receipt, err := lastVerifiedRecoveryPoint(parent, c.Vault); err == nil {
			out.RestoreState = "unverified"
			if receipt.VerifiedAt != "" && receipt.BackupAt != "" {
				out.RestoreState = "verified"
				out.LastRestoreVerifiedAt = &receipt.VerifiedAt
				out.LastRestoreBackupAt = &receipt.BackupAt
			}
		}
	}
	return out
}
