package sbctl

import (
	"math/big"
	"strings"
	"time"
)

type localActivityStats struct {
	bytes24h   *big.Int
	bytes7d    *big.Int
	lastSeenAt string
}

func addLocalActivity(m map[string]*localActivityStats, key string, delta *big.Int, stampStr string, in24h bool) {
	if key == "" || delta.Sign() <= 0 {
		return
	}
	st := m[key]
	if st == nil {
		st = &localActivityStats{bytes24h: new(big.Int), bytes7d: new(big.Int)}
		m[key] = st
	}
	st.bytes7d.Add(st.bytes7d, delta)
	if in24h {
		st.bytes24h.Add(st.bytes24h, delta)
	}
	if stampStr > st.lastSeenAt {
		st.lastSeenAt = stampStr
	}
}

func deltaPairBytes(entry M) *big.Int {
	tot := new(big.Int)
	for _, k := range []string{"upload_bytes", "download_bytes"} {
		if v, ok := new(big.Int).SetString(str(entry[k]), 10); ok && v.Sign() > 0 {
			tot.Add(tot, v)
		}
	}
	return tot
}

// loadNodeLocalActivity summarizes 24h & 7d traffic and last-active time for
// local users and inbounds on nodeID using traffic.db history_hours / history_days.
func loadNodeLocalActivity(trafficDB, nodeID string, nowTime time.Time) (byUser map[string]*localActivityStats, byInbound map[string]*localActivityStats, hasHistory bool) {
	byUser = map[string]*localActivityStats{}
	byInbound = map[string]*localActivityStats{}
	if trafficDB == "" || !exists(trafficDB) {
		return byUser, byInbound, false
	}
	cutoff24h := nowTime.UTC().Add(-24 * time.Hour).Format("2006-01-02T15")
	cutoff7d := nowTime.UTC().Add(-7 * 24 * time.Hour).Format(time.DateOnly)

	_ = Attempt(func() {
		transaction(trafficDB, false, func(d *DB) {
			// 1. Scan last 24 hours from history_hours for accurate 24h bytes & hour-level last_seen_at.
			hours := d.Rows("SELECT hour,document FROM history_hours WHERE node_id=? AND hour>=? ORDER BY hour", nodeID, cutoff24h)
			if len(hours) > 0 {
				hasHistory = true
			}
			for _, h := range hours {
				hrStr := str(h["hour"])
				tsISO := hrStr + ":00:00Z"
				doc := objectTrusted([]byte(str(h["document"])))
				for name, raw := range mapping(doc["local_users"]) {
					addLocalActivity(byUser, name, deltaPairBytes(mapping(raw)), tsISO, true)
				}
				for key, raw := range mapping(doc["inbounds"]) {
					cleanKey := strings.TrimPrefix(key, "inbound>>>")
					addLocalActivity(byInbound, cleanKey, deltaPairBytes(mapping(raw)), tsISO, true)
				}
			}

			// 2. Scan last 7 days from history_days for 7d totals (subtracting already-counted 24h overlap gently via max).
			days := d.Rows("SELECT day,document FROM history_days WHERE node_id=? AND day>=? ORDER BY day", nodeID, cutoff7d)
			if len(days) > 0 {
				hasHistory = true
			}
			day7User := map[string]*big.Int{}
			day7Inbound := map[string]*big.Int{}
			dayLastUser := map[string]string{}
			dayLastInbound := map[string]string{}
			for _, row := range days {
				dayStr := str(row["day"])
				tsISO := dayStr + "T00:00:00Z"
				doc := objectTrusted([]byte(str(row["document"])))
				for name, raw := range mapping(doc["local_users"]) {
					delta := deltaPairBytes(mapping(raw))
					if delta.Sign() <= 0 {
						continue
					}
					if day7User[name] == nil {
						day7User[name] = new(big.Int)
					}
					day7User[name].Add(day7User[name], delta)
					if tsISO > dayLastUser[name] {
						dayLastUser[name] = tsISO
					}
				}
				for key, raw := range mapping(doc["inbounds"]) {
					cleanKey := strings.TrimPrefix(key, "inbound>>>")
					delta := deltaPairBytes(mapping(raw))
					if delta.Sign() <= 0 {
						continue
					}
					if day7Inbound[cleanKey] == nil {
						day7Inbound[cleanKey] = new(big.Int)
					}
					day7Inbound[cleanKey].Add(day7Inbound[cleanKey], delta)
					if tsISO > dayLastInbound[cleanKey] {
						dayLastInbound[cleanKey] = tsISO
					}
				}
			}
			mergeDay := func(target map[string]*localActivityStats, totals map[string]*big.Int, lastMap map[string]string) {
				for k, tot7 := range totals {
					st := target[k]
					if st == nil {
						st = &localActivityStats{bytes24h: new(big.Int), bytes7d: new(big.Int)}
						target[k] = st
					}
					if tot7.Cmp(st.bytes7d) > 0 {
						st.bytes7d.Set(tot7)
					}
					if lastMap[k] > st.lastSeenAt {
						st.lastSeenAt = lastMap[k]
					}
				}
			}
			mergeDay(byUser, day7User, dayLastUser)
			mergeDay(byInbound, day7Inbound, dayLastInbound)
		})
	})
	return byUser, byInbound, hasHistory
}

func annotateLocalEntryActivity(entry M, tag, inboundID string, byUser, byInbound map[string]*localActivityStats, hasHistory bool) {
	var st *localActivityStats
	kind := str(entry["kind"])
	if kind == "named" {
		st = byUser[str(entry["name"])]
	} else if kind == "single_password" {
		if inboundID != "" {
			st = byInbound[inboundID]
		}
		if st == nil && tag != "" {
			st = byInbound[tag]
		}
	}
	if st != nil && st.bytes7d.Sign() > 0 {
		entry["bytes_24h"] = st.bytes24h.String()
		entry["bytes_7d"] = st.bytes7d.String()
		if st.lastSeenAt != "" {
			entry["last_seen_at"] = st.lastSeenAt
		} else {
			entry["last_seen_at"] = nil
		}
		entry["activity_state"] = "active"
		return
	}
	entry["bytes_24h"] = "0"
	entry["bytes_7d"] = "0"
	entry["last_seen_at"] = nil
	if hasHistory && (kind == "named" || kind == "single_password") {
		entry["activity_state"] = "idle"
	} else {
		entry["activity_state"] = "unknown"
	}
}
