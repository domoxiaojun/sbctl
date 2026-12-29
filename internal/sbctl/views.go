package sbctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

type Filters struct {
	Q, Status, Region, Sort, Archived string
	Page, PageSize                    int
}

func defaultsFilters() Filters { return Filters{Sort: "created", Page: 1, PageSize: 8} }
func clean(m M) M {
	r := M{}
	for k, v := range m {
		if !strings.HasPrefix(k, "_") {
			r[k] = v
		}
	}
	return r
}
func totalOf(r M) *big.Int {
	if r["quota_used_bytes"] != nil {
		if v, ok := new(big.Int).SetString(str(r["quota_used_bytes"]), 10); ok {
			return v
		}
		return new(big.Int)
	}
	if r["inbound_upload_bytes"] != nil || r["inbound_download_bytes"] != nil {
		n := new(big.Int)
		for _, k := range []string{"inbound_upload_bytes", "inbound_download_bytes"} {
			if v, ok := new(big.Int).SetString(str(r[k]), 10); ok {
				n.Add(n, v)
			}
		}
		return n
	}
	n := new(big.Int)
	for _, k := range []string{"upload_bytes", "download_bytes"} {
		v, ok := new(big.Int).SetString(str(r[k]), 10)
		if ok {
			n.Add(n, v)
		}
	}
	return n
}
func Paginate(rows []M, f Filters) M {
	filtered := []M{}
	for _, r := range rows {
		if _, isUser := r["archived"]; isUser {
			if f.Archived != "all" && boolean(r["archived"]) != (f.Archived == "true") {
				continue
			}
		}
		if f.Q != "" {
			texts := []string{}
			for _, k := range []string{"id", "name", "display_name", "subject", "title", "note"} {
				texts = append(texts, str(r[k]))
			}
			if !strings.Contains(strings.ToLower(strings.Join(texts, " ")), strings.ToLower(f.Q)) {
				continue
			}
		}
		status := str(r["status"])
		if status == "" {
			status = str(r["state"])
		}
		if f.Status != "" && status != f.Status {
			continue
		}
		if f.Region != "" && str(r["region"]) != f.Region && !contains(stringsOf(r["_regions"]), f.Region) {
			continue
		}
		filtered = append(filtered, r)
	}
	switch f.Sort {
	case "bytes":
		type keyed struct {
			row M
			val *big.Int
		}
		ks := make([]keyed, len(filtered))
		for i, r := range filtered {
			ks[i] = keyed{row: r, val: totalOf(r)}
		}
		sort.SliceStable(ks, func(i, j int) bool { return ks[i].val.Cmp(ks[j].val) > 0 })
		for i, k := range ks {
			filtered[i] = k.row
		}
	case "name":
		type keyed struct {
			row  M
			name string
		}
		ks := make([]keyed, len(filtered))
		for i, r := range filtered {
			nm := ""
			for _, k := range []string{"display_name", "name", "subject", "title"} {
				if r[k] != nil {
					nm = strings.ToLower(str(r[k]))
					break
				}
			}
			ks[i] = keyed{row: r, name: nm}
		}
		sort.SliceStable(ks, func(i, j int) bool { return ks[i].name < ks[j].name })
		for i, k := range ks {
			filtered[i] = k.row
		}
	default:
		sort.SliceStable(filtered, func(i, j int) bool {
			return str(filtered[i]["created_at"]) > str(filtered[j]["created_at"])
		})
	}
	total := len(filtered)
	start := min((f.Page-1)*f.PageSize, total)
	end := min(start+f.PageSize, total)
	items := []M{}
	for _, r := range filtered[start:end] {
		items = append(items, clean(r))
	}
	return M{"items": items, "total": total, "page": f.Page, "page_size": f.PageSize}
}

type Views struct{ Settings Settings }

const maxTelemetrySnapshot = 64 * 1024 * 1024

var telemetryCache = struct {
	sync.Mutex
	path    string
	size    int64
	modNano int64
	ino     uint64
	nodes   M
}{}

func (v Views) Telemetry() M {
	path := v.Settings.TrafficSnapshot
	if path == "" {
		return M{}
	}
	info, err := os.Stat(path)
	if err != nil {
		if !os.IsNotExist(err) {
			fmt.Fprintln(os.Stderr, "telemetry_stat:", err)
		}
		return M{}
	}
	size, modNano, ino := info.Size(), info.ModTime().UnixNano(), inode(info)
	telemetryCache.Lock()
	cached := telemetryCache.path == path && telemetryCache.size == size && telemetryCache.modNano == modNano && telemetryCache.ino == ino
	cachedNodes := telemetryCache.nodes
	telemetryCache.Unlock()
	if cached && cachedNodes != nil {
		return cachedNodes
	}
	var nodes M
	readErr := Attempt(func() {
		f, e := os.Open(path)
		check(e)
		defer f.Close()
		b, e := io.ReadAll(io.LimitReader(f, maxTelemetrySnapshot+1))
		check(e)
		if len(b) > maxTelemetrySnapshot {
			fail("INPUT_TOO_LARGE", "遥测快照超过 64 MiB 上限", 413)
		}
		var doc M
		dec := json.NewDecoder(bytes.NewReader(b))
		dec.UseNumber()
		check(dec.Decode(&doc))
		nodes = mapping(doc["nodes"])
	})
	if readErr != nil {
		fmt.Fprintln(os.Stderr, "telemetry_read:", PublicFault(readErr).Code)
		return M{}
	}
	telemetryCache.Lock()
	telemetryCache.path, telemetryCache.size, telemetryCache.modNano, telemetryCache.ino, telemetryCache.nodes = path, size, modNano, ino, nodes
	telemetryCache.Unlock()
	return nodes
}
func (v Views) Quality(nodes []string, started string, t M) M {
	q := M{"freshness": "current", "integrity_state": "ok", "has_historical_gap": false, "gap_count": int64(0), "started_at": started, "sampled_at": nil, "synced_at": nil}
	allSample, allSync := true, true
	sample, syncTime := "", ""
	if len(nodes) == 0 {
		q["freshness"] = "unknown"
	}
	rank := func(s string) int {
		switch s {
		case "unknown", "state_lost":
			return 2
		case "stale", "counter_error":
			return 1
		}
		return 0
	}
	for _, node := range nodes {
		entry := mapping(t[node])
		snap := mapping(entry["snapshot"])
		quality := mapping(snap["data_quality"])
		sampled, synced := str(snap["sampled_at"]), str(entry["synced_at"])
		fresh := "unknown"
		if sampled != "" && synced != "" {
			fresh = "stale"
			err := Attempt(func() {
				if time.Since(stamp(sampled)).Seconds() <= float64(v.Settings.StaleSeconds) && time.Since(stamp(synced)).Seconds() <= float64(v.Settings.StaleSeconds) && str(entry["error_code"]) == "" {
					fresh = "current"
				}
			})
			if err != nil {
				fresh = "unknown"
			}
		}
		integrity := str(quality["integrity_state"])
		if integrity == "" {
			integrity = "ok"
		}
		if contains([]string{"LEDGER_CHANGED", "SNAPSHOT_OLD", "TOTAL_REGRESSION", "HISTORY_REGRESSION"}, str(entry["error_code"])) {
			integrity = "state_lost"
		}
		if rank(fresh) > rank(str(q["freshness"])) {
			q["freshness"] = fresh
		}
		if rank(integrity) > rank(str(q["integrity_state"])) {
			q["integrity_state"] = integrity
		}
		q["has_historical_gap"] = boolean(q["has_historical_gap"]) || boolean(quality["has_historical_gap"])
		q["gap_count"] = integer(q["gap_count"]) + integer(quality["gap_count"])
		if s := str(snap["started_at"]); s != "" && s < str(q["started_at"]) {
			q["started_at"] = s
		}
		if sampled == "" {
			allSample = false
		} else if sample == "" || sampled < sample {
			sample = sampled
		}
		if synced == "" {
			allSync = false
		} else if syncTime == "" || synced < syncTime {
			syncTime = synced
		}
	}
	if allSample && sample != "" {
		q["sampled_at"] = sample
	}
	if allSync && syncTime != "" {
		q["synced_at"] = syncTime
	}
	return q
}
