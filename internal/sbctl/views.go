package sbctl

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Filters struct {
	Q, Status, Region, Sort, Archived     string
	GroupID, SubscriptionState, Attention string
	View                                  string
	Page, PageSize                        int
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
type fastByteSortKey struct {
	u64 uint64
	big *big.Int
}

func (a fastByteSortKey) greater(b fastByteSortKey) bool {
	if a.big == nil && b.big == nil {
		return a.u64 > b.u64
	}
	ab := a.big
	if ab == nil {
		ab = new(big.Int).SetUint64(a.u64)
	}
	bb := b.big
	if bb == nil {
		bb = new(big.Int).SetUint64(b.u64)
	}
	return ab.Cmp(bb) > 0
}

func parseFastByteKey(s string) fastByteSortKey {
	if s == "" {
		return fastByteSortKey{}
	}
	if u, err := strconv.ParseUint(s, 10, 64); err == nil {
		return fastByteSortKey{u64: u}
	}
	if v, ok := new(big.Int).SetString(s, 10); ok {
		return fastByteSortKey{big: v}
	}
	return fastByteSortKey{}
}

func addFastByteKeys(a, b fastByteSortKey) fastByteSortKey {
	if a.big == nil && b.big == nil && ^uint64(0)-a.u64 >= b.u64 {
		return fastByteSortKey{u64: a.u64 + b.u64}
	}
	ab := a.big
	if ab == nil {
		ab = new(big.Int).SetUint64(a.u64)
	} else {
		ab = new(big.Int).Set(ab)
	}
	bb := b.big
	if bb == nil {
		bb = new(big.Int).SetUint64(b.u64)
	}
	return fastByteSortKey{big: ab.Add(ab, bb)}
}

func totalKeyOf(r M) fastByteSortKey {
	if v := r["quota_used_bytes"]; v != nil {
		return parseFastByteKey(str(v))
	}
	if r["inbound_upload_bytes"] != nil || r["inbound_download_bytes"] != nil {
		return addFastByteKeys(parseFastByteKey(str(r["inbound_upload_bytes"])), parseFastByteKey(str(r["inbound_download_bytes"])))
	}
	return addFastByteKeys(parseFastByteKey(str(r["upload_bytes"])), parseFastByteKey(str(r["download_bytes"])))
}

func Paginate(rows []M, f Filters) M {
	qLower := ""
	if f.Q != "" {
		qLower = strings.ToLower(f.Q)
	}
	filtered := make([]M, 0, len(rows))
	for _, r := range rows {
		if _, isUser := r["archived"]; isUser {
			if f.Archived != "all" && boolean(r["archived"]) != (f.Archived == "true") {
				continue
			}
		}
		if qLower != "" {
			matched := false
			for _, k := range []string{"id", "name", "display_name", "subject", "title", "note"} {
				if v := str(r[k]); v != "" && strings.Contains(strings.ToLower(v), qLower) {
					matched = true
					break
				}
			}
			if !matched {
				// Preserve cross-field match when q spans spaces between adjacent fields.
				if strings.IndexByte(qLower, ' ') < 0 || !strings.Contains(strings.ToLower(strings.Join([]string{str(r["id"]), str(r["name"]), str(r["display_name"]), str(r["subject"]), str(r["title"]), str(r["note"])}, " ")), qLower) {
					continue
				}
			}
		}
		status := str(r["status"])
		if status == "" {
			status = str(r["state"])
		}
		if f.Status != "" {
			if f.Status == "paused" {
				if r["enabled"] == nil || boolean(r["enabled"]) {
					continue
				}
			} else {
				if r["enabled"] != nil && !boolean(r["enabled"]) && (f.Status == "online" || f.Status == "degraded" || f.Status == "offline") {
					continue
				}
				if status != f.Status {
					continue
				}
			}
		}
		if f.Region != "" && !strings.EqualFold(str(r["region"]), f.Region) {
			matchedRegion := false
			for _, reg := range stringsOf(r["_regions"]) {
				if strings.EqualFold(reg, f.Region) {
					matchedRegion = true
					break
				}
			}
			if !matchedRegion {
				continue
			}
		}
		filtered = append(filtered, r)
	}
	switch f.Sort {
	case "bytes":
		type keyed struct {
			row M
			val fastByteSortKey
		}
		ks := make([]keyed, len(filtered))
		for i, r := range filtered {
			ks[i] = keyed{row: r, val: totalKeyOf(r)}
		}
		sort.SliceStable(ks, func(i, j int) bool { return ks[i].val.greater(ks[j].val) })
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
	items := make([]M, 0, end-start)
	for _, r := range filtered[start:end] {
		items = append(items, clean(r))
	}
	return M{"items": items, "total": total, "page": f.Page, "page_size": f.PageSize}
}

func PaginateUsers(rows []M, f Filters) M {
	nowUTC := time.Now().UTC()
	soonCutoff := nowUTC.Add(7 * 24 * time.Hour)
	qLower := strings.ToLower(f.Q)
	var expiring7d, expired, quotaWarning, quotaExceeded, ipExceeded int
	scoped := make([]M, 0, len(rows))
	for _, r := range rows {
		if f.Archived != "all" && boolean(r["archived"]) != (f.Archived == "true") {
			continue
		}
		if f.GroupID != "" && !contains(stringsOf(r["group_ids"]), f.GroupID) {
			continue
		}
		if f.SubscriptionState != "" && str(r["subscription_state"]) != f.SubscriptionState {
			continue
		}
		if f.Status != "" && str(r["status"]) != f.Status {
			continue
		}
		if qLower != "" {
			matched := false
			for _, k := range []string{"id", "name", "display_name", "subject", "title", "note"} {
				if v := str(r[k]); v != "" && strings.Contains(strings.ToLower(v), qLower) {
					matched = true
					break
				}
			}
			if !matched {
				if strings.IndexByte(qLower, ' ') < 0 || !strings.Contains(strings.ToLower(strings.Join([]string{str(r["id"]), str(r["name"]), str(r["display_name"]), str(r["subject"]), str(r["title"]), str(r["note"])}, " ")), qLower) {
					continue
				}
			}
		}
		var isExpiring7d, isExpired bool
		if expStr := str(r["expires_at"]); expStr != "" {
			if parsed, err := time.Parse(time.RFC3339, expStr); err == nil {
				expTime := parsed.UTC()
				if !expTime.After(nowUTC) {
					isExpired = true
					expired++
				} else if !expTime.After(soonCutoff) {
					isExpiring7d = true
					expiring7d++
				}
			}
		}
		qState := str(r["quota_state"])
		if qState == "warning" {
			quotaWarning++
		} else if qState == "exceeded" {
			quotaExceeded++
		}
		maxIPs := integer(r["max_online_ips"])
		onlineIPs := integer(r["online_ip_count"])
		isIPExceeded := maxIPs > 0 && onlineIPs > maxIPs
		if isIPExceeded {
			ipExceeded++
		}
		if f.Attention != "" {
			var ok bool
			switch f.Attention {
			case "expiring_7d":
				ok = isExpiring7d
			case "expired":
				ok = isExpired
			case "quota_warning":
				ok = qState == "warning"
			case "quota_exceeded":
				ok = qState == "exceeded"
			case "ip_exceeded":
				ok = isIPExceeded
			case "unlimited":
				qLimit := str(r["quota_limit_bytes"])
				ok = qLimit == "" || qLimit == "0"
			case "limited":
				qLimit := str(r["quota_limit_bytes"])
				ok = qLimit != "" && qLimit != "0"
			default:
				ok = true
			}
			if !ok {
				continue
			}
		}
		scoped = append(scoped, r)
	}
	page := Paginate(scoped, f)
	page["attention_counts"] = M{
		"expiring_7d":    expiring7d,
		"expired":        expired,
		"quota_warning":  quotaWarning,
		"quota_exceeded": quotaExceeded,
		"ip_exceeded":    ipExceeded,
	}
	return page
}

type Views struct{ Settings Settings }

const maxTelemetrySnapshot = 64 * 1024 * 1024

var telemetryCache = struct {
	sync.Mutex
	loadMu  sync.Mutex
	path    string
	size    int64
	modNano int64
	ino     uint64
	nodes   M
}{}

func (v Views) Telemetry() M {
	path := v.Settings.TrafficSnapshot
	dbPath := v.Settings.TrafficDB
	if path == "" && dbPath == "" {
		return M{}
	}
	var info os.FileInfo
	var statErr error
	if path != "" {
		info, statErr = os.Stat(path)
		if statErr != nil && !os.IsNotExist(statErr) {
			fmt.Fprintln(os.Stderr, "telemetry_stat:", statErr)
		}
	}
	// Fast path: if this process ingested telemetry into TrafficDB and traffic.json
	// has not been externally overwritten since our last WriteExport, serve directly
	// from memory without waiting for the 30s coalesced disk export or re-parsing JSON.
	if dbPath != "" {
		var useMem bool
		var needBuild bool
		var memNodes M
		var targetVer uint64
		trafficTelemetryMem.Lock()
		if e := trafficTelemetryMem.entries[dbPath]; e != nil && e.version > 0 {
			externalFileWrite := false
			if info != nil && path != "" {
				if e.exportPath != path || e.exportSize != info.Size() || e.exportMod != info.ModTime().UnixNano() || e.exportIno != inode(info) {
					// If traffic.json was written by an external tool/test after our export, prefer the file.
					if e.exportPath == "" || info.ModTime().UnixNano() > e.exportMod {
						externalFileWrite = true
					}
				}
			}
			if !externalFileWrite {
				useMem = true
				targetVer = e.version
				if e.builtVersion == e.version && e.nodes != nil {
					memNodes = e.nodes
				} else {
					needBuild = true
				}
			}
		}
		trafficTelemetryMem.Unlock()
		if useMem {
			if !needBuild {
				return memNodes
			}
			var built M
			if err := Attempt(func() { built = decodeTelemetryNodesFromDB(dbPath) }); err == nil && built != nil {
				trafficTelemetryMem.Lock()
				if e := trafficTelemetryMem.entries[dbPath]; e != nil && e.version == targetVer {
					e.builtVersion = targetVer
					e.nodes = built
				}
				trafficTelemetryMem.Unlock()
				return built
			}
		}
	}
	if path == "" || statErr != nil || info == nil {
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
	// Singleflight reload under loadMu to prevent concurrent 64 MiB JSON parses on cache expiry.
	telemetryCache.loadMu.Lock()
	defer telemetryCache.loadMu.Unlock()
	telemetryCache.Lock()
	if telemetryCache.path == path && telemetryCache.size == size && telemetryCache.modNano == modNano && telemetryCache.ino == ino && telemetryCache.nodes != nil {
		cachedNodes = telemetryCache.nodes
		telemetryCache.Unlock()
		return cachedNodes
	}
	telemetryCache.Unlock()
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

func (v Views) Nodes() []M {
	return v.nodesFrom(v.Telemetry())
}

func (v Views) Node(id string) M {
	return one(v.nodesWhere(v.Telemetry(), id), id)
}

// The registered inventory is also the denominator when no node has sent a sample yet.
func (v Views) liveNodeIDs(filter string) []string {
	if filter == "" {
		return v.liveNodeIDsFor(nil)
	}
	return v.liveNodeIDsFor([]string{filter})
}

func (v Views) liveNodeIDsFor(filter []string) []string {
	ids := []string{}
	allowed := nodeIDSet(filter)
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		for _, row := range d.Rows("SELECT id FROM nodes WHERE enabled=1 ORDER BY id") {
			id := str(row["id"])
			if len(allowed) > 0 && !allowed[id] {
				continue
			}
			ids = append(ids, id)
		}
	})
	return ids
}

func (v Views) nodesFrom(t M) []M {
	return v.nodesWhere(t, "")
}

func (v Views) nodesWhere(t M, filterID string) []M {
	var rows []M
	var billingMap map[string]NodeBilling
	retiringMap := map[string]bool{}
	inboundUserCounts := map[string]int{}
	endpointProbes := map[string]M{}
	isolatedNodes := map[string]storedFailoverIsolation{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		nodeBaseSelect := "SELECT n.*,(SELECT count(DISTINCT user_id) FROM credentials WHERE node_id=n.id AND revoked=0) AS users_count,COALESCE(cs.event_seq,0) AS config_event_seq,COALESCE(cs.semantic_hash,'') AS config_semantic_hash,COALESCE(cs.state,'unknown') AS config_sync_state,cs.updated_at AS config_sync_at,NULLIF(cs.error_code,'') AS config_sync_error,COALESCE(a.state,'') AS agent_raw_state,COALESCE(a.version,'') AS agent_version,a.last_seen AS agent_last_seen FROM nodes n LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id LEFT JOIN agents a ON a.node_id=n.id"
		if filterID != "" {
			rows = d.Rows(nodeBaseSelect+" WHERE n.id=? LIMIT 1", filterID)
		} else {
			rows = d.Rows(nodeBaseSelect + " ORDER BY n.id LIMIT 1001")
		}
		billingMap = loadNodeBillingMap(d)
		if loadFailoverPolicyTx(d).Enabled {
			isolatedNodes = loadIsolatedNodesTx(d)
		}
		var retireRows []M
		if filterID != "" {
			retireRows = d.Rows("SELECT j.node_id,r.inbound_id FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id WHERE j.state<>'completed' AND j.node_id=?", filterID)
		} else {
			retireRows = d.Rows("SELECT j.node_id,r.inbound_id FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id WHERE j.state<>'completed'")
		}
		for _, rr := range retireRows {
			retiringMap[str(rr["node_id"])+"\x00"+str(rr["inbound_id"])] = true
		}
		var credRows []M
		if filterID != "" {
			credRows = d.Rows("SELECT node_id,inbound_id,count(DISTINCT user_id) AS total FROM credentials WHERE revoked=0 AND node_id=? GROUP BY node_id,inbound_id", filterID)
		} else {
			credRows = d.Rows("SELECT node_id,inbound_id,count(DISTINCT user_id) AS total FROM credentials WHERE revoked=0 GROUP BY node_id,inbound_id")
		}
		for _, cr := range credRows {
			inboundUserCounts[str(cr["node_id"])+"\x00"+str(cr["inbound_id"])] = int(integer(cr["total"]))
		}
		if filterID != "" {
			if rawProbe := str(d.Value("SELECT value FROM meta WHERE key=?", "endpoint-probe:"+filterID)); rawProbe != "" {
				_ = Attempt(func() {
					endpointProbes[filterID] = objectTrusted([]byte(rawProbe))
				})
			}
		} else {
			for _, pr := range d.Rows("SELECT key,value FROM meta WHERE key >= 'endpoint-probe:' AND key < 'endpoint-probe;'") {
				nid := strings.TrimPrefix(str(pr["key"]), "endpoint-probe:")
				_ = Attempt(func() {
					endpointProbes[nid] = objectTrusted([]byte(str(pr["value"])))
				})
			}
		}
	})
	hub := hubFor(v.Settings.ControlDB)
	liveByNode := map[string]M{}
	if hub != nil {
		liveByNode = hub.nodeRates(rows, time.Now().UTC())
	}
	nowTime := time.Now()
	ifaceBatch := prefetchHostInterfaceBilling(v.Settings.TrafficDB, rows, billingMap, nowTime)
	heartbeatCutoff := nowTime.Add(-agentHeartbeatTimeoutSecs * time.Second)
	result := []M{}
	for _, r := range rows {
		id := str(r["id"])
		q := v.Quality([]string{id}, str(r["created_at"]), t)
		agentState := "unregistered"
		if str(r["agent_raw_state"]) != "" {
			agentState = "offline"
			if str(r["agent_raw_state"]) == "online" {
				_ = Attempt(func() {
					if stamp(str(r["agent_last_seen"])).After(heartbeatCutoff) {
						agentState = "online"
					}
				})
			}
		}
		status := "offline"
		// During migration, legacy nodes without an Agent can still report statistics.
		statsCurrent := q["freshness"] == "current"
		if agentState == "online" || (agentState == "unregistered" && statsCurrent) {
			status = "online"
			configState := str(r["config_sync_state"])
			if !statsCurrent || q["integrity_state"] != "ok" || integer(r["revision"]) != integer(r["applied_revision"]) || str(r["config_sync_error"]) != "" || !contains([]string{"", "synced", "unknown"}, configState) {
				status = "degraded"
			}
		}
		protocols := []string{}
		managedEndpoints := []M{}
		for _, e := range decodeEndpoints(r["endpoints_json"]) {
			protocols = append(protocols, protocolDisplayName(e.Protocol))
			managedEndpoints = append(managedEndpoints, M{
				"inbound_id":  e.InboundID,
				"tag":         e.Tag,
				"protocol":    e.Protocol,
				"port":        e.Port,
				"server":      e.Server,
				"sni":         e.SNI,
				"retiring":    retiringMap[id+"\x00"+e.InboundID],
				"users_count": inboundUserCounts[id+"\x00"+e.InboundID],
			})
		}
		row := pick(r, "id", "name", "region", "location", "management_address", "public_host", "public_ipv4", "public_ipv6", "revision", "users_count", "config_event_seq", "config_semantic_hash", "config_sync_state", "config_sync_at", "config_sync_error")
		row["managed_endpoints"] = managedEndpoints
		if pr, ok := endpointProbes[id]; ok {
			row["endpoint_probe"] = pr
		} else {
			row["endpoint_probe"] = nil
		}
		subMode := str(r["subscription_address_mode"])
		if subMode == "" || subMode == "auto" {
			subMode = "dual_stack"
		}
		row["subscription_address_mode"] = subMode
		row["enabled"] = integer(r["enabled"]) != 0
		if iso, ok := isolatedNodes[id]; ok {
			row["failover_isolated"] = true
			row["failover_reason"] = iso.Reason
			row["failover_since"] = iso.IsolatedAt
		} else {
			row["failover_isolated"] = false
			row["failover_reason"] = nil
			row["failover_since"] = nil
		}
		row["config_external_drift"] = str(r["config_sync_state"]) != "unknown" && str(r["config_sync_state"]) != "synced"
		row["agent_state"] = agentState
		row["agent_version"] = str(r["agent_version"])
		row["agent_last_seen"] = r["agent_last_seen"]

		inbounds := []M{}
		inboundUpload, inboundDownload := new(big.Int), new(big.Int)
		nodeTelemetry := mapping(t[id])
		snapshot := nodeTelemetry["snapshot"]
		snapMap := mapping(snapshot)
		baseline := decodeLedgerBaseline(nodeTelemetry["ledger_baseline"])
		useBaseline := baseline != nil && baseline.LedgerID == str(snapMap["ledger_id"])
		for _, raw := range array(snapMap["inbounds"]) {
			m := mapping(raw)
			if useBaseline {
				key := (LedgerInbound{Tag: str(m["tag"]), Protocol: str(m["protocol"]), InboundID: str(m["inbound_id"])}).identity()
				adjusted, keep := applyLedgerBaselineRow(m, baseline.Inbounds[key])
				if !keep {
					continue
				}
				m = adjusted
			}
			inbounds = append(inbounds, m)
		}
		for _, in := range inbounds {
			if value, ok := new(big.Int).SetString(str(in["upload_bytes"]), 10); ok {
				inboundUpload.Add(inboundUpload, value)
			}
			if value, ok := new(big.Int).SetString(str(in["download_bytes"]), 10); ok {
				inboundDownload.Add(inboundDownload, value)
			}
		}
		outbounds := []M{}
		outboundUpload, outboundDownload := new(big.Int), new(big.Int)
		for _, raw := range array(snapMap["outbounds"]) {
			m := mapping(raw)
			if useBaseline {
				adjusted, keep := applyLedgerBaselineRow(m, baseline.Outbounds[str(m["tag"])])
				if !keep {
					continue
				}
				m = adjusted
			}
			outbounds = append(outbounds, m)
			if value, ok := new(big.Int).SetString(str(m["upload_bytes"]), 10); ok {
				outboundUpload.Add(outboundUpload, value)
			}
			if value, ok := new(big.Int).SetString(str(m["download_bytes"]), 10); ok {
				outboundDownload.Add(outboundDownload, value)
			}
		}
		localUsers := []M{}
		for _, raw := range array(snapMap["local_users"]) {
			m := mapping(raw)
			if useBaseline {
				adjusted, keep := applyLedgerBaselineRow(m, baseline.LocalUsers[str(m["name"])])
				if !keep {
					continue
				}
				m = adjusted
			}
			localUsers = append(localUsers, m)
		}
		live := liveByNode[id]
		ver := str(r["agent_version"])
		if ver == "" || ver == "unknown" {
			ver = str(objectTrusted([]byte(str(r["connection_json"])))["version"])
		}
		merge(row, M{
			"protocols":               protocols,
			"status":                  status,
			"version":                 ver,
			"quality":                 q,
			"inbounds":                inbounds,
			"outbounds":               outbounds,
			"local_users":             localUsers,
			"total_inbounds":          integer(mapping(snapshot)["total_inbounds"]),
			"inbound_upload_bytes":    inboundUpload.String(),
			"inbound_download_bytes":  inboundDownload.String(),
			"outbound_upload_bytes":   outboundUpload.String(),
			"outbound_download_bytes": outboundDownload.String(),
			"upload_bps":              integer(live["upload_bps"]),
			"download_bps":            integer(live["download_bps"]),
			"active_connections":      integer(live["active_connections"]),
			"live_fresh":              boolean(live["fresh"]),
			"live_rate_valid":         boolean(live["rate_valid"]),
			"live_sampled_at":         live["sampled_at"],
			"live_received_at":        live["received_at"],
			"billing":                 computeNodeBillingViewWithBatch(v.Settings, id, billingMap[id], nowTime, ifaceBatch),
		})
		result = append(result, row)
	}
	return result
}

// NodesSummary returns schema-compatible lightweight Node rows purely from control.db
// (plus in-memory live rates), skipping telemetry snapshots, billing history JSON files,
// traffic.db host interface queries, and GeoIP lookups. Ideal for grant pickers and selectors.
func (v Views) NodesSummary() []M {
	var rows []M
	retiringMap := map[string]bool{}
	inboundUserCounts := map[string]int{}
	isolatedNodes := map[string]storedFailoverIsolation{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		rows = d.Rows("SELECT n.*,(SELECT count(DISTINCT user_id) FROM credentials WHERE node_id=n.id AND revoked=0) AS users_count,COALESCE(cs.event_seq,0) AS config_event_seq,COALESCE(cs.semantic_hash,'') AS config_semantic_hash,COALESCE(cs.state,'unknown') AS config_sync_state,cs.updated_at AS config_sync_at,NULLIF(cs.error_code,'') AS config_sync_error,COALESCE(a.state,'') AS agent_raw_state,COALESCE(a.version,'') AS agent_version,a.last_seen AS agent_last_seen FROM nodes n LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id LEFT JOIN agents a ON a.node_id=n.id ORDER BY n.id LIMIT 1001")
		if loadFailoverPolicyTx(d).Enabled {
			isolatedNodes = loadIsolatedNodesTx(d)
		}
		for _, rr := range d.Rows("SELECT j.node_id,r.inbound_id FROM inbound_retirements r JOIN node_jobs j ON j.id=r.job_id WHERE j.state<>'completed'") {
			retiringMap[str(rr["node_id"])+"\x00"+str(rr["inbound_id"])] = true
		}
		for _, cr := range d.Rows("SELECT node_id,inbound_id,count(DISTINCT user_id) AS total FROM credentials WHERE revoked=0 GROUP BY node_id,inbound_id") {
			inboundUserCounts[str(cr["node_id"])+"\x00"+str(cr["inbound_id"])] = int(integer(cr["total"]))
		}
	})
	nowTime := time.Now()
	heartbeatCutoff := nowTime.Add(-agentHeartbeatTimeoutSecs * time.Second)
	hub := hubFor(v.Settings.ControlDB)
	liveByNode := map[string]M{}
	if hub != nil {
		liveByNode = hub.nodeRates(rows, nowTime.UTC())
	}
	today := nowTime.In(trafficZone).Format(time.DateOnly)
	fallbackNow := now()
	result := make([]M, 0, len(rows))
	for _, r := range rows {
		id := str(r["id"])
		agentState := "unregistered"
		if str(r["agent_raw_state"]) != "" {
			agentState = "offline"
			if str(r["agent_raw_state"]) == "online" {
				_ = Attempt(func() {
					if stamp(str(r["agent_last_seen"])).After(heartbeatCutoff) {
						agentState = "online"
					}
				})
			}
		}
		status := "offline"
		if agentState == "online" {
			status = "online"
			configState := str(r["config_sync_state"])
			if integer(r["revision"]) != integer(r["applied_revision"]) || str(r["config_sync_error"]) != "" || !contains([]string{"", "synced", "unknown"}, configState) {
				status = "degraded"
			}
		}
		protocols := []string{}
		managedEndpoints := []M{}
		for _, e := range decodeEndpoints(r["endpoints_json"]) {
			protocols = append(protocols, protocolDisplayName(e.Protocol))
			managedEndpoints = append(managedEndpoints, M{
				"inbound_id":  e.InboundID,
				"tag":         e.Tag,
				"protocol":    e.Protocol,
				"port":        e.Port,
				"server":      e.Server,
				"sni":         e.SNI,
				"retiring":    retiringMap[id+"\x00"+e.InboundID],
				"users_count": inboundUserCounts[id+"\x00"+e.InboundID],
			})
		}
		row := pick(r, "id", "name", "region", "location", "management_address", "public_host", "public_ipv4", "public_ipv6", "revision", "users_count", "config_event_seq", "config_semantic_hash", "config_sync_state", "config_sync_at", "config_sync_error")
		row["managed_endpoints"] = managedEndpoints
		row["endpoint_probe"] = nil
		subMode := str(r["subscription_address_mode"])
		if subMode == "" || subMode == "auto" {
			subMode = "dual_stack"
		}
		row["subscription_address_mode"] = subMode
		row["enabled"] = integer(r["enabled"]) != 0
		if iso, ok := isolatedNodes[id]; ok {
			row["failover_isolated"] = true
			row["failover_reason"] = iso.Reason
			row["failover_since"] = iso.IsolatedAt
		} else {
			row["failover_isolated"] = false
			row["failover_reason"] = nil
			row["failover_since"] = nil
		}
		row["config_external_drift"] = str(r["config_sync_state"]) != "unknown" && str(r["config_sync_state"]) != "synced"
		row["agent_state"] = agentState
		row["agent_version"] = str(r["agent_version"])
		row["agent_last_seen"] = r["agent_last_seen"]
		ver := str(r["agent_version"])
		if ver == "" || ver == "unknown" {
			ver = str(objectTrusted([]byte(str(r["connection_json"])))["version"])
		}
		startedAt := str(r["created_at"])
		if startedAt == "" {
			startedAt = fallbackNow
		}
		live := liveByNode[id]
		merge(row, M{
			"protocols":               protocols,
			"status":                  status,
			"version":                 ver,
			"quality":                 M{"freshness": "unknown", "integrity_state": "ok", "has_historical_gap": false, "gap_count": int64(0), "started_at": startedAt, "sampled_at": nil, "synced_at": nil},
			"inbounds":                []M{},
			"outbounds":               []M{},
			"local_users":             []M{},
			"total_inbounds":          int64(len(managedEndpoints)),
			"inbound_upload_bytes":    "0",
			"inbound_download_bytes":  "0",
			"outbound_upload_bytes":   "0",
			"outbound_download_bytes": "0",
			"upload_bps":              integer(live["upload_bps"]),
			"download_bps":            integer(live["download_bps"]),
			"active_connections":      integer(live["active_connections"]),
			"live_fresh":              boolean(live["fresh"]),
			"live_rate_valid":         boolean(live["rate_valid"]),
			"live_sampled_at":         live["sampled_at"],
			"live_received_at":        live["received_at"],
			"billing": M{
				"quota_bytes":          "0",
				"used_bytes":           "0",
				"upload_bytes":         "0",
				"download_bytes":       "0",
				"interface_used_bytes": "0",
				"used_percent":         0.0,
				"reset_day":            1,
				"accounting_mode":      "both",
				"warn_percent":         80,
				"source":               "inbounds",
				"cycle_timezone":       "Asia/Singapore",
				"auto_drain_percent":   0,
				"auto_drained":         false,
				"cycle_from":           today,
				"cycle_to":             today,
				"state":                "unconfigured",
				"completeness":         "unavailable",
			},
		})
		result = append(result, row)
	}
	return result
}

// UsersSummary returns schema-compatible lightweight User rows purely from control.db,
// skipping traffic.json telemetry, traffic.db quota aggregation, and active online IP scans.
func (v Views) UsersSummary() []M {
	var users []M
	grants, nodes, regions := map[string][]string{}, map[string][]string{}, map[string][]string{}
	directGrants := map[string][]EndpointGrant{}
	activeEndpoints := map[string][]M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		users = d.Rows("SELECT u.*,s.state AS subscription_state,s.generation AS subscription_generation,COALESCE(m.version,0) AS metadata_version,m.archived_at,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(m.quota_reset_day,0) AS quota_reset_day,COALESCE(m.max_online_ips,0) AS max_online_ips,COALESCE(NULLIF(m.ip_limit_action,''),'alert') AS ip_limit_action FROM users u JOIN subscriptions s ON s.user_id=u.id LEFT JOIN user_management m ON m.user_id=u.id ORDER BY u.created_at DESC LIMIT 10001")
		for _, r := range d.Rows("SELECT user_id,group_id FROM grants") {
			id := str(r["user_id"])
			grants[id] = append(grants[id], str(r["group_id"]))
		}
		for _, r := range d.Rows("SELECT user_id,node_id,inbound_id FROM user_inbound_grants ORDER BY node_id,inbound_id") {
			id := str(r["user_id"])
			directGrants[id] = append(directGrants[id], EndpointGrant{NodeID: str(r["node_id"]), InboundID: str(r["inbound_id"])})
		}
		nodeEndpointMap := map[string]map[string]Endpoint{}
		for _, r := range d.Rows("SELECT c.user_id,c.node_id,c.inbound_id,c.protocol,c.verified_revision,n.name AS node_name,n.region,n.endpoints_json FROM credentials c JOIN nodes n ON n.id=c.node_id WHERE c.revoked=0 ORDER BY c.node_id,c.inbound_id") {
			id := str(r["user_id"])
			nid := str(r["node_id"])
			iid := str(r["inbound_id"])
			nodes[id] = append(nodes[id], nid)
			regions[id] = append(regions[id], str(r["region"]))
			epMap, ok := nodeEndpointMap[nid]
			if !ok {
				epMap = map[string]Endpoint{}
				var eps []Endpoint
				decodeTrusted([]byte(str(r["endpoints_json"])), &eps)
				for _, ep := range normalizeEndpoints(eps) {
					epMap[ep.InboundID] = ep
				}
				nodeEndpointMap[nid] = epMap
			}
			ep := epMap[iid]
			tag := ep.Tag
			if tag == "" {
				tag = iid
			}
			activeEndpoints[id] = append(activeEndpoints[id], M{
				"node_id":    nid,
				"node_name":  str(r["node_name"]),
				"inbound_id": iid,
				"tag":        tag,
				"protocol":   str(r["protocol"]),
				"port":       ep.Port,
				"verified":   r["verified_revision"] != nil,
			})
		}
	})
	fallbackNow := now()
	for _, u := range users {
		id := str(u["id"])
		u["archived"] = u["archived_at"] != nil
		ns := unique(nodes[id])
		dg := directGrants[id]
		if dg == nil {
			dg = []EndpointGrant{}
		}
		ae := activeEndpoints[id]
		if ae == nil {
			ae = []M{}
		}
		qState := "unconfigured"
		if ql := strings.TrimSpace(str(u["quota_limit_bytes"])); ql != "" && ql != "0" {
			qState = "unknown"
		}
		startedAt := str(u["created_at"])
		if startedAt == "" {
			startedAt = fallbackNow
		}
		merge(u, M{
			"group_ids":            unique(grants[id]),
			"direct_grants":        dg,
			"active_endpoints":     ae,
			"node_count":           len(ns),
			"quality":              M{"freshness": "unknown", "integrity_state": "ok", "has_historical_gap": false, "gap_count": int64(0), "started_at": startedAt, "sampled_at": nil, "synced_at": nil},
			"_regions":             unique(regions[id]),
			"quota_upload_bytes":   "0",
			"quota_download_bytes": "0",
			"quota_used_bytes":     "0",
			"quota_used_percent":   0.0,
			"quota_state":          qState,
			"online_ip_count":      0,
			"online_ips":           []string{},
		})
	}
	return users
}

func (v Views) Users() []M {
	return v.usersWhere("")
}

func (v Views) User(id string) M {
	return one(v.usersWhere(id), id)
}

func (v Views) usersWhere(filterID string) []M {
	t := v.Telemetry()
	rawTotals, totalsErr := loadManagedUserTotals(v.Settings.TrafficDB)
	var users []M
	var baselines map[string]userQuotaBaseline
	grants, nodes, regions := map[string][]string{}, map[string][]string{}, map[string][]string{}
	directGrants := map[string][]EndpointGrant{}
	activeEndpoints := map[string][]M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		userBaseSelect := "SELECT u.*,s.state AS subscription_state,s.generation AS subscription_generation,COALESCE(m.version,0) AS metadata_version,m.archived_at,m.expires_at,COALESCE(m.quota_limit_bytes,'0') AS quota_limit_bytes,COALESCE(m.quota_reset_day,0) AS quota_reset_day,COALESCE(m.max_online_ips,0) AS max_online_ips,COALESCE(NULLIF(m.ip_limit_action,''),'alert') AS ip_limit_action FROM users u JOIN subscriptions s ON s.user_id=u.id LEFT JOIN user_management m ON m.user_id=u.id"
		if filterID != "" {
			users = d.Rows(userBaseSelect+" WHERE u.id=? LIMIT 1", filterID)
		} else {
			users = d.Rows(userBaseSelect + " ORDER BY u.created_at DESC LIMIT 10001")
		}
		baselines = loadUserQuotaBaselines(d, filterID)
		var grantRows []M
		if filterID != "" {
			grantRows = d.Rows("SELECT user_id,group_id FROM grants WHERE user_id=?", filterID)
		} else {
			grantRows = d.Rows("SELECT user_id,group_id FROM grants")
		}
		for _, r := range grantRows {
			id := str(r["user_id"])
			grants[id] = append(grants[id], str(r["group_id"]))
		}
		var directRows []M
		if filterID != "" {
			directRows = d.Rows("SELECT user_id,node_id,inbound_id FROM user_inbound_grants WHERE user_id=? ORDER BY node_id,inbound_id", filterID)
		} else {
			directRows = d.Rows("SELECT user_id,node_id,inbound_id FROM user_inbound_grants ORDER BY node_id,inbound_id")
		}
		for _, r := range directRows {
			id := str(r["user_id"])
			directGrants[id] = append(directGrants[id], EndpointGrant{NodeID: str(r["node_id"]), InboundID: str(r["inbound_id"])})
		}
		nodeEndpointMap := map[string]map[string]Endpoint{}
		var credRows []M
		if filterID != "" {
			credRows = d.Rows("SELECT c.user_id,c.node_id,c.inbound_id,c.protocol,c.verified_revision,n.name AS node_name,n.region,n.endpoints_json FROM credentials c JOIN nodes n ON n.id=c.node_id WHERE c.revoked=0 AND c.user_id=? ORDER BY c.node_id,c.inbound_id", filterID)
		} else {
			credRows = d.Rows("SELECT c.user_id,c.node_id,c.inbound_id,c.protocol,c.verified_revision,n.name AS node_name,n.region,n.endpoints_json FROM credentials c JOIN nodes n ON n.id=c.node_id WHERE c.revoked=0 ORDER BY c.node_id,c.inbound_id")
		}
		for _, r := range credRows {
			id := str(r["user_id"])
			nid := str(r["node_id"])
			iid := str(r["inbound_id"])
			nodes[id] = append(nodes[id], nid)
			regions[id] = append(regions[id], str(r["region"]))
			epMap, ok := nodeEndpointMap[nid]
			if !ok {
				epMap = map[string]Endpoint{}
				var eps []Endpoint
				decodeTrusted([]byte(str(r["endpoints_json"])), &eps)
				for _, ep := range normalizeEndpoints(eps) {
					epMap[ep.InboundID] = ep
				}
				nodeEndpointMap[nid] = epMap
			}
			ep := epMap[iid]
			tag := ep.Tag
			if tag == "" {
				tag = iid
			}
			activeEndpoints[id] = append(activeEndpoints[id], M{
				"node_id":    nid,
				"node_name":  str(r["node_name"]),
				"inbound_id": iid,
				"tag":        tag,
				"protocol":   str(r["protocol"]),
				"port":       ep.Port,
				"verified":   r["verified_revision"] != nil,
			})
		}
	})
	onlineIPsByUser := ActiveUserOnlineIPsFor(v.Settings, filterID)
	for _, u := range users {
		id := str(u["id"])
		u["archived"] = u["archived_at"] != nil
		ns := unique(nodes[id])
		q := computeUserQuotaView(rawTotals[id], baselines[id], str(u["quota_limit_bytes"]))
		if totalsErr != nil {
			// Keep the wire shape stable, but do not present missing counters as measured zero.
			q.State = "unknown"
		}
		dg := directGrants[id]
		if dg == nil {
			dg = []EndpointGrant{}
		}
		ae := activeEndpoints[id]
		if ae == nil {
			ae = []M{}
		}
		ips := onlineIPsByUser[id]
		if ips == nil {
			ips = []string{}
		}
		merge(u, M{
			"group_ids":            unique(grants[id]),
			"direct_grants":        dg,
			"active_endpoints":     ae,
			"node_count":           len(ns),
			"quality":              v.Quality(ns, str(u["created_at"]), t),
			"_regions":             unique(regions[id]),
			"quota_upload_bytes":   q.Upload.String(),
			"quota_download_bytes": q.Download.String(),
			"quota_used_bytes":     q.Used.String(),
			"quota_used_percent":   q.UsedPercent,
			"quota_state":          q.State,
			"online_ip_count":      len(ips),
			"online_ips":           ips,
		})
	}
	return users
}

func formatOperationRow(r M, ts []M) M {
	m := pick(r, "id", "kind", "user_id", "subject", "state", "created_at", "subscription_state")
	if r["state"] == "completed" {
		m["subscription_state"] = "published"
		if r["kind"] == "disable_user" {
			m["subscription_state"] = "revoked"
		}
	}
	if ts == nil {
		ts = []M{}
	}
	m["targets"] = ts
	return m
}

func (v Views) Operation(id string) M {
	var out M
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		r := d.One("SELECT o.*,COALESCE(s.state,'pending') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.id=? AND o.kind NOT IN ('retire_inbound','retire_node','reconcile_config')", id)
		if r == nil {
			fail("NOT_FOUND", "对象不存在", 404)
		}
		rows := d.Rows("SELECT t.node_id,n.name,t.state,t.message FROM operation_targets t JOIN nodes n ON n.id=t.node_id WHERE t.operation_id=?", id)
		ts := make([]M, 0, len(rows))
		for _, tr := range rows {
			ts = append(ts, pick(tr, "node_id", "name", "state", "message"))
		}
		out = formatOperationRow(r, ts)
	})
	return out
}

func (v Views) Operations() []M {
	return v.operationsLimit(10000)
}

func (v Views) operationsLimit(limit int) []M {
	out := []M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		rows := d.Rows("SELECT o.*,COALESCE(s.state,'pending') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.kind NOT IN ('retire_inbound','retire_node','reconcile_config') ORDER BY created_at DESC LIMIT ?", limit)
		if len(rows) == 0 {
			return
		}
		targets := map[string][]M{}
		for _, r := range d.Rows("SELECT t.operation_id,t.node_id,n.name,t.state,t.message FROM operation_targets t JOIN nodes n ON n.id=t.node_id WHERE t.operation_id IN (SELECT id FROM operations WHERE kind NOT IN ('retire_inbound','retire_node','reconcile_config') ORDER BY created_at DESC LIMIT ?)", limit) {
			id := str(r["operation_id"])
			targets[id] = append(targets[id], pick(r, "node_id", "name", "state", "message"))
		}
		for _, r := range rows {
			out = append(out, formatOperationRow(r, targets[str(r["id"])]))
		}
	})
	return out
}

func (v Views) Groups() []M {
	out := []M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		nodesByGroup := map[string][]string{}
		for _, n := range d.Rows("SELECT group_id,node_id FROM group_nodes ORDER BY group_id,node_id") {
			gid := str(n["group_id"])
			nodesByGroup[gid] = append(nodesByGroup[gid], str(n["node_id"]))
		}
		for _, r := range d.Rows("SELECT * FROM groups ORDER BY name LIMIT 1000") {
			ids := nodesByGroup[str(r["id"])]
			if ids == nil {
				ids = []string{}
			}
			out = append(out, M{"id": r["id"], "name": r["name"], "node_ids": ids})
		}
	})
	return out
}

// Project fixed categories and safe user references instead of exposing
// internal alert keys.
const alertViewColumns = `id,title,description,severity,state,node_id,created_at,
 CASE WHEN dedupe_key LIKE 'config-sync:%' THEN 'config_sync'
      WHEN dedupe_key LIKE 'tls-expiry:%' THEN 'certificate'
      WHEN dedupe_key LIKE 'subscription:%' THEN 'subscription'
      WHEN dedupe_key LIKE 'user-quota:%' THEN 'user_quota'
      WHEN dedupe_key LIKE 'user-expiry:%' THEN 'user_expiry'
      WHEN dedupe_key LIKE 'user-ip-limit:%' THEN 'user_ip_limit'
      WHEN dedupe_key LIKE 'subscription-leak:%' THEN 'subscription_leak'
      WHEN dedupe_key LIKE 'endpoint-probe:%' THEN 'endpoint_probe'
      WHEN dedupe_key LIKE 'billing:%' OR dedupe_key LIKE 'auto-drain:%' THEN 'billing'
      WHEN dedupe_key LIKE 'telemetry:%' THEN 'telemetry'
      WHEN dedupe_key LIKE 'node-resource:%' THEN 'node_resource'
      WHEN dedupe_key LIKE 'node-renewal:%' THEN 'node_renewal'
      WHEN dedupe_key LIKE 'node-operation:%' THEN 'node_operation' END AS category,
 CASE WHEN dedupe_key LIKE 'user-quota:usr_%' THEN substr(dedupe_key, 12)
      WHEN dedupe_key LIKE 'user-expiry:usr_%' THEN substr(dedupe_key, 13)
      WHEN dedupe_key LIKE 'user-ip-limit:usr_%' THEN substr(dedupe_key, 15)
      WHEN dedupe_key LIKE 'subscription-leak:usr_%' THEN substr(dedupe_key, 19)
      WHEN dedupe_key LIKE 'subscription:usr_%' THEN substr(dedupe_key, 14) END AS user_id`

func (v Views) Alerts() []M {
	var rows []M
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		rows = d.Rows("SELECT " + alertViewColumns + " FROM alerts ORDER BY created_at DESC LIMIT 10000")
	})
	for _, row := range rows {
		if row["category"] == nil {
			delete(row, "category")
		}
		if row["user_id"] == nil || str(row["user_id"]) == "" {
			delete(row, "user_id")
		}
	}
	return rows
}

func one(rows []M, id string) M {
	for _, r := range rows {
		if str(r["id"]) == id {
			return clean(r)
		}
	}
	fail("NOT_FOUND", "对象不存在", 404)
	return nil
}

func (v Views) Subscription(id string) M {
	var out M
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		r := d.One("SELECT state,token_hash,generation FROM subscriptions WHERE user_id=?", id)
		if r == nil {
			fail("NOT_FOUND", "用户不存在", 404)
		}
		total := integer(d.Value("SELECT count(DISTINCT node_id) FROM credentials WHERE user_id=? AND (revoked=0 OR EXISTS(SELECT 1 FROM users WHERE id=? AND status='disabled'))", id, id))
		var ready int64
		rev, known := v.Settings.publicStore().livePublication(str(r["token_hash"]))
		if rev != nil {
			count := d.Value(`SELECT (SELECT count(DISTINCT json_extract(value,'$.node_id')) FROM json_each(entries_json))
			 FROM subscription_publications WHERE user_id=? AND generation=? AND revision=? AND kind='published'`, id, r["generation"], rev)
			known = count != nil
			ready = integer(count)
		}
		out = M{"state": r["state"], "published_nodes": ready, "published_nodes_known": known, "total_nodes": total}
	})
	return out
}

type overviewCounters struct {
	nodeCount, online, degraded, offline           int64
	fresh, measured, upload, download, connections int64
}

// A node can have a fresh connection count before it has a valid rate window.
func (s *overviewCounters) add(node M) {
	s.nodeCount++
	switch str(node["status"]) {
	case "online":
		s.online++
	case "degraded":
		s.degraded++
	case "offline":
		s.offline++
	}
	if !boolean(node["live_fresh"]) {
		return
	}
	s.fresh++
	s.connections += integer(node["active_connections"])
	if boolean(node["live_rate_valid"]) {
		s.measured++
		s.upload += integer(node["upload_bps"])
		s.download += integer(node["download_bps"])
	}
}

func (s overviewCounters) snapshot() M {
	return M{
		"degraded_count": s.degraded, "offline_count": s.offline,
		"fresh_node_count": s.fresh, "rate_node_count": s.measured,
		"upload_bps": s.upload, "download_bps": s.download, "active_connections": s.connections,
	}
}

func summarizeOverviewNodes(nodes []M) (overviewCounters, []M) {
	type group struct {
		name     string
		counters overviewCounters
	}
	var fleet overviewCounters
	groups := make(map[string]*group)
	for _, node := range nodes {
		fleet.add(node)
		id := strings.ToLower(strings.TrimSpace(str(node["region"])))
		if id == "" {
			id = "zz"
		}
		entry := groups[id]
		if entry == nil {
			name := ""
			if !isUnknownRegion(id) {
				if def := regionDefaultLocation(id); !isGenericLocation(def) {
					name = def
				}
			}
			if name == "" {
				name = str(node["location"])
			}
			if name == "" {
				name = id
			}
			entry = &group{name: name}
			groups[id] = entry
		}
		entry.counters.add(node)
	}
	regions := make([]M, 0, len(groups))
	for id, entry := range groups {
		stats := entry.counters
		regions = append(regions, M{
			"id": id, "name": entry.name, "node_count": stats.nodeCount, "online_count": stats.online,
			"snapshot": stats.snapshot(),
		})
	}
	sort.Slice(regions, func(i, j int) bool { return str(regions[i]["id"]) < str(regions[j]["id"]) })
	return fleet, regions
}

func (v Views) Overview() M {
	t := v.Telemetry()
	var nodeRows []M
	var userCount, pendingCount int64
	var openAlerts []M
	recentOps := []M{}
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		nodeRows = d.Rows("SELECT n.id,n.region,n.location,n.revision,n.applied_revision,n.created_at,COALESCE(cs.state,'unknown') AS config_sync_state,NULLIF(cs.error_code,'') AS config_sync_error,COALESCE(a.state,'') AS agent_raw_state,a.last_seen AS agent_last_seen FROM nodes n LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id LEFT JOIN agents a ON a.node_id=n.id WHERE n.enabled=1 ORDER BY n.id LIMIT 1001")
		userCount = integer(d.Value("SELECT count(*) FROM users WHERE status='active'"))
		pendingCount = integer(d.Value("SELECT count(*) FROM operations WHERE kind NOT IN ('retire_inbound','retire_node','reconcile_config') AND state NOT IN ('completed','failed','superseded')"))
		openAlerts = d.Rows("SELECT " + alertViewColumns + " FROM alerts WHERE state='open' ORDER BY created_at DESC LIMIT 20")
		opRows := d.Rows("SELECT o.*,COALESCE(s.state,'pending') AS subscription_state FROM operations o LEFT JOIN subscriptions s ON s.user_id=o.user_id WHERE o.kind NOT IN ('retire_inbound','retire_node','reconcile_config') ORDER BY created_at DESC LIMIT 5")
		if len(opRows) > 0 {
			targets := map[string][]M{}
			for _, r := range d.Rows("SELECT t.operation_id,t.node_id,n.name,t.state,t.message FROM operation_targets t JOIN nodes n ON n.id=t.node_id WHERE t.operation_id IN (SELECT id FROM operations WHERE kind NOT IN ('retire_inbound','retire_node','reconcile_config') ORDER BY created_at DESC LIMIT 5)") {
				id := str(r["operation_id"])
				targets[id] = append(targets[id], pick(r, "node_id", "name", "state", "message"))
			}
			recentOps = make([]M, 0, len(opRows))
			for _, r := range opRows {
				recentOps = append(recentOps, formatOperationRow(r, targets[str(r["id"])]))
			}
		}
	})

	nowTime := time.Now()
	heartbeatCutoff := nowTime.Add(-agentHeartbeatTimeoutSecs * time.Second)
	hub := hubFor(v.Settings.ControlDB)
	liveByNode := map[string]M{}
	if hub != nil {
		liveByNode = hub.nodeRates(nodeRows, nowTime.UTC())
	}

	summaryNodes := make([]M, 0, len(nodeRows))
	staleSec := float64(v.Settings.StaleSeconds)
	for _, r := range nodeRows {
		id := str(r["id"])
		entry := mapping(t[id])
		snap := mapping(entry["snapshot"])
		quality := mapping(snap["data_quality"])
		sampled, synced := str(snap["sampled_at"]), str(entry["synced_at"])
		errCode := str(entry["error_code"])
		statsCurrent := false
		if sampled != "" && synced != "" && errCode == "" {
			if st, err := time.Parse(time.RFC3339Nano, sampled); err == nil && nowTime.Sub(st).Seconds() <= staleSec {
				if sy, err := time.Parse(time.RFC3339Nano, synced); err == nil && nowTime.Sub(sy).Seconds() <= staleSec {
					statsCurrent = true
				}
			}
		}
		integrity := str(quality["integrity_state"])
		if integrity == "" {
			integrity = "ok"
		}
		if errCode == "LEDGER_CHANGED" || errCode == "SNAPSHOT_OLD" || errCode == "TOTAL_REGRESSION" || errCode == "HISTORY_REGRESSION" {
			integrity = "state_lost"
		}
		agentState := "unregistered"
		if rawState := str(r["agent_raw_state"]); rawState != "" {
			agentState = "offline"
			if rawState == "online" {
				if ls, err := time.Parse(time.RFC3339Nano, str(r["agent_last_seen"])); err == nil && ls.After(heartbeatCutoff) {
					agentState = "online"
				}
			}
		}
		status := "offline"
		if agentState == "online" || (agentState == "unregistered" && statsCurrent) {
			status = "online"
			configState := str(r["config_sync_state"])
			if !statsCurrent || integrity != "ok" || integer(r["revision"]) != integer(r["applied_revision"]) || str(r["config_sync_error"]) != "" || (configState != "" && configState != "synced" && configState != "unknown") {
				status = "degraded"
			}
		}
		live := liveByNode[id]
		summaryNodes = append(summaryNodes, M{
			"region":             r["region"],
			"location":           r["location"],
			"status":             status,
			"live_fresh":         boolean(live["fresh"]),
			"live_rate_valid":    boolean(live["rate_valid"]),
			"upload_bps":         integer(live["upload_bps"]),
			"download_bps":       integer(live["download_bps"]),
			"active_connections": integer(live["active_connections"]),
		})
	}

	fleet, regions := summarizeOverviewNodes(summaryNodes)
	r := merge(fleet.snapshot(), M{
		"node_count": fleet.nodeCount, "online_count": fleet.online,
		"user_count": userCount, "pending_count": pendingCount, "as_of": now(),
	})
	if openAlerts == nil {
		openAlerts = []M{}
	}
	r["regions"] = regions
	r["operations"] = recentOps
	for _, row := range openAlerts {
		if row["category"] == nil {
			delete(row, "category")
		}
		if row["user_id"] == nil || str(row["user_id"]) == "" {
			delete(row, "user_id")
		}
	}
	r["alerts"] = openAlerts
	return r
}

func (v Views) AuditPage(q url.Values) M {
	query := strings.TrimSpace(q.Get("q"))
	action := strings.TrimSpace(q.Get("action"))
	actor := strings.TrimSpace(q.Get("actor"))
	page := 1
	pageSize := 20
	if raw := strings.TrimSpace(q.Get("page")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100000 {
			fail("INVALID_REQUEST", "页码参数无效", 422)
		}
		page = n
	}
	if raw := strings.TrimSpace(q.Get("page_size")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 || n > 100 {
			fail("INVALID_REQUEST", "每页条数须在 1 至 100 之间", 422)
		}
		pageSize = n
	}
	if len(query) > 120 || len(action) > 80 || len(actor) > 80 {
		fail("INVALID_REQUEST", "筛选参数过长", 422)
	}
	clauses := []string{"1=1"}
	args := []any{}
	if action != "" {
		clauses = append(clauses, "action=?")
		args = append(args, action)
	}
	if actor != "" {
		clauses = append(clauses, "actor=?")
		args = append(args, actor)
	}
	if query != "" {
		like := "%" + strings.ToLower(query) + "%"
		clauses = append(clauses, "(lower(action) LIKE ? OR lower(target_id) LIKE ? OR lower(summary) LIKE ? OR lower(actor) LIKE ?)")
		args = append(args, like, like, like, like)
	}
	where := strings.Join(clauses, " AND ")
	var total int64
	var rows []M
	transaction(v.Settings.ControlDB, false, func(d *DB) {
		total = integer(d.Value("SELECT count(*) FROM audit WHERE "+where, args...))
		pageArgs := append(append([]any{}, args...), pageSize, (page-1)*pageSize)
		rows = d.Rows("SELECT id,actor,action,target_id,summary,created_at FROM audit WHERE "+where+" ORDER BY id DESC LIMIT ? OFFSET ?", pageArgs...)
	})
	items := make([]M, 0, len(rows))
	for _, r := range rows {
		items = append(items, M{
			"id":         integer(r["id"]),
			"actor":      str(r["actor"]),
			"action":     str(r["action"]),
			"target_id":  str(r["target_id"]),
			"summary":    str(r["summary"]),
			"created_at": str(r["created_at"]),
		})
	}
	return M{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
	}
}
