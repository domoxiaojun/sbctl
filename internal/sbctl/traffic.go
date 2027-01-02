package sbctl

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type Traffic struct{ Path, Export string }

// SyncNodes pulls every node's ledger export once in parallel, then writes the
// combined telemetry export once at the end to eliminate N-fold write amplification.
func SyncNodes(ctx context.Context, t Traffic, transport Transport, nodes []any, parallel int) {
	if parallel < 1 {
		parallel = 1
	}
	var ingest sync.Mutex
	var wg sync.WaitGroup
	var anyRecorded bool
	slots := make(chan struct{}, parallel)
	for _, raw := range nodes {
		if ctx.Err() != nil {
			break
		}
		n := mapping(raw)
		slots <- struct{}{}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			id := str(n["id"])
			err := Attempt(func() {
				link := parseConnection(n["connection"])
				v := transport.Call(link, nil, true)
				var snap Snapshot
				decode(canonical(v), &snap)
				func() {
					ingest.Lock()
					defer ingest.Unlock()
					t.ingest(id, snap, "", false)
					anyRecorded = true
				}()
				if snap.ConnectionFeed {
					t.syncConnectionPages(transport, link, id, snap)
				}
			})
			if err != nil {
				ingest.Lock()
				defer ingest.Unlock()
				_ = Attempt(func() {
					t.failed(id, PublicFault(err).Code, false)
					anyRecorded = true
				})
			}
		}()
	}
	wg.Wait()
	if anyRecorded {
		_ = Attempt(t.WriteExport)
	}
}

func (t Traffic) Initialize() { t.initialize(true) }
func (t Traffic) initialize(create bool) {
	initializeDB(t.Path, "traffic", create, nil)
}
func (t Traffic) Ingest(node string, s Snapshot) bool {
	return t.ingest(node, s, "", true)
}

func (t Traffic) RegisterReplacement(node, previousLedger string, s Snapshot) bool {
	validIdentity(previousLedger)
	if previousLedger == s.LedgerID || s.SampledAt == nil || s.Quality.Integrity != "ok" {
		fail("LEDGER_REPLACEMENT_INVALID", "新账本须使用新身份并提供有效采样")
	}
	return t.ingest(node, s, previousLedger, true)
}

func validateSnapshotForNode(node string, s Snapshot) {
	s.Verify()
	if s.NodeID != node {
		fail("NODE_IDENTITY", "统计快照与节点身份不匹配")
	}
	times := []string{s.StartedAt}
	if s.SampledAt != nil {
		times = append(times, *s.SampledAt)
	}
	for _, in := range s.Inbounds {
		times = append(times, in.StartedAt)
	}
	for _, out := range s.Outbounds {
		times = append(times, out.StartedAt)
	}
	for _, u := range s.LocalUsers {
		times = append(times, u.StartedAt)
	}
	for _, u := range s.ManagedUsers {
		times = append(times, u.StartedAt)
	}
	for _, v := range times {
		if stamp(v).After(time.Now().Add(2 * time.Minute)) {
			fail("SNAPSHOT_TIME", "统计快照时间无效")
		}
	}
}

func (t Traffic) ingest(node string, s Snapshot, previousLedger string, exportNow bool) bool {
	return t.ingestSample(node, s, previousLedger, exportNow, nil, time.Time{})
}
func (t Traffic) ingestSample(node string, s Snapshot, previousLedger string, exportNow bool, sample *liveSample, received time.Time) bool {
	validateSnapshotForNode(node, s)
	changed := false
	transaction(t.Path, true, func(d *DB) {
		changed = t.ingestSampleTx(d, node, s, previousLedger, sample, received)
	})
	if exportNow {
		t.WriteExport()
	} else {
		bumpTrafficTelemetryMem(t.Path)
	}
	return changed
}

func (t Traffic) ingestSampleTx(d *DB, node string, s Snapshot, previousLedger string, sample *liveSample, received time.Time) bool {
	changed := false
	prev := d.One("SELECT * FROM snapshots WHERE node_id=?", node)
	replaced := false
	if previousLedger != "" {
		if prev == nil {
			fail("LEDGER_REPLACEMENT_INVALID", "主控没有待替换的旧账本")
		}
		old := str(prev["ledger_id"])
		if old == s.LedgerID && d.One("SELECT 1 FROM ledger_replacements WHERE node_id=? AND ledger_id=? AND replaced_by=?", node, previousLedger, s.LedgerID) != nil {
			return false
		}
		if old != previousLedger || d.One("SELECT 1 FROM ledger_replacements WHERE node_id=? AND ledger_id=?", node, s.LedgerID) != nil {
			fail("LEDGER_CHANGED", "旧账本身份已变化或新身份已退役")
		}
		var oldSnapshot Snapshot
		decode([]byte(str(prev["document"])), &oldSnapshot)
		if oldSnapshot.SampledAt != nil && stamp(*s.SampledAt).Before(stamp(*oldSnapshot.SampledAt)) {
			fail("SNAPSHOT_OLD", "新账本采样时间早于旧账本最后采样")
		}
		d.Exec("INSERT INTO ledger_replacements(node_id,ledger_id,replaced_by,document,registered_at,source_checksum) VALUES (?,?,?,?,?,?)", node, old, s.LedgerID, prev["document"], now(), prev["checksum"])
		replaced = true
	}
	var prevSnap *Snapshot
	if prev != nil && !replaced {
		if s.LedgerID != str(prev["ledger_id"]) {
			fail("LEDGER_CHANGED", "节点账本身份发生变化，保留历史并等待维护确认")
		}
		if s.Seq < integer(prev["seq"]) {
			fail("SNAPSHOT_OLD", "节点快照序号退回，保留历史累计")
		}
		if s.Seq == integer(prev["seq"]) && s.Checksum != str(prev["checksum"]) {
			fail("SNAPSHOT_CONFLICT", "同一快照序号的内容发生变化")
		}
		var old Snapshot
		decodeTrusted([]byte(str(prev["document"])), &old)
		prevSnap = &old
		if s.SourceEpoch != nil && old.SourceEpoch != nil && *s.SourceEpoch == *old.SourceEpoch && s.ConnectionSeq < old.ConnectionSeq {
			fail("CONNECTION_SEQUENCE_OLD", "连接生命周期序号回退")
		}
		oldInbounds := map[string]LedgerInbound{}
		for _, in := range old.Inbounds {
			oldInbounds[in.identity()] = in
		}
		currentInbounds := map[string]LedgerInbound{}
		for _, in := range s.Inbounds {
			currentInbounds[in.identity()] = in
		}
		for tag, in := range oldInbounds {
			cur, ok := currentInbounds[tag]
			if !ok || counter(cur.Upload) < counter(in.Upload) || counter(cur.Download) < counter(in.Download) {
				fail("TOTAL_REGRESSION", "入口累计下降或历史入口缺失，保留历史累计")
			}
			if cur.Protocol != in.Protocol || cur.StartedAt != in.StartedAt || cur.historyKey() != in.historyKey() {
				fail("HISTORY_REGRESSION", "入口统计身份或起点变化")
			}
		}
		currentOutbounds := map[string]LedgerOutbound{}
		for _, out := range s.Outbounds {
			currentOutbounds[out.Tag] = out
		}
		for _, out := range old.Outbounds {
			cur, ok := currentOutbounds[out.Tag]
			if !ok || counter(cur.Upload) < counter(out.Upload) || counter(cur.Download) < counter(out.Download) || cur.StartedAt != out.StartedAt {
				fail("TOTAL_REGRESSION", "出站累计回退或历史缺失")
			}
		}
		currentLocal := map[string]LedgerLocalUser{}
		for _, u := range s.LocalUsers {
			currentLocal[u.Name] = u
		}
		for _, u := range old.LocalUsers {
			cur, ok := currentLocal[u.Name]
			if !ok || counter(cur.Upload) < counter(u.Upload) || counter(cur.Download) < counter(u.Download) || cur.StartedAt != u.StartedAt {
				fail("TOTAL_REGRESSION", "本地用户累计回退或历史缺失")
			}
		}
		currentManaged := map[string]LedgerLocalUser{}
		for _, u := range s.ManagedUsers {
			currentManaged[u.Name] = u
		}
		for _, u := range old.ManagedUsers {
			cur, ok := currentManaged[u.Name]
			if !ok || counter(cur.Upload) < counter(u.Upload) || counter(cur.Download) < counter(u.Download) || cur.StartedAt != u.StartedAt {
				fail("TOTAL_REGRESSION", "受管用户累计回退或历史缺失")
			}
		}
		if !stamp(s.StartedAt).Equal(stamp(old.StartedAt)) || s.Quality.Gaps < old.Quality.Gaps {
			fail("HISTORY_REGRESSION", "节点统计历史退回")
		}
		if old.SampledAt != nil && (s.SampledAt == nil || stamp(*s.SampledAt).Before(stamp(*old.SampledAt))) {
			fail("SNAPSHOT_OLD", "节点采样时间退回")
		}
	}
	if prev != nil && prevSnap == nil {
		var old Snapshot
		decodeTrusted([]byte(str(prev["document"])), &old)
		prevSnap = &old
	}
	recordLiveMinute(d, node, sample, received)
	recordTrafficDay(d, node, prev, prevSnap, s)
	recordManagedTraffic(d, node, prev, prevSnap, s)
	if len(s.Connections) > 0 {
		storeTrafficConnections(d, node, s.Connections)
	}
	if prev == nil || replaced || s.Seq > integer(prev["seq"]) {
		d.Exec("INSERT INTO snapshots VALUES (?,?,?,?,?,?) ON CONFLICT(node_id) DO UPDATE SET ledger_id=excluded.ledger_id,seq=excluded.seq,checksum=excluded.checksum,document=excluded.document,synced_at=excluded.synced_at", node, s.LedgerID, s.Seq, s.Checksum, string(canonical(connectionFreeSnapshot(s))), now())
		changed = true
	}
	d.Exec("INSERT INTO observations VALUES (?,NULL,?) ON CONFLICT(node_id) DO UPDATE SET error_code=NULL,checked_at=excluded.checked_at", node, now())
	return changed
}

func encodeStringSliceJSON(items []string) string {
	if len(items) == 0 {
		return "[]"
	}
	return string(canonical(items))
}

func storeTrafficConnections(d *DB, node string, connections []TrafficConnection) {
	if len(connections) == 0 {
		return
	}
	days := int(integer(d.Value("SELECT coalesce((SELECT value FROM meta WHERE key='connection-retention-days'),90)")))
	nowRef := time.Now().UTC()
	observedAt := nowRef.Format("2006-01-02T15:04:05.000000Z")
	cutoff := connectionCutoff(days, nowRef)
	futureLimit := nowRef.Add(5 * time.Minute)
	seen := make(map[string]struct{}, len(connections))
	stmt, err := d.Conn().PrepareContext(context.Background(), `INSERT INTO connections(node_id,connection_id,user_id,inbound_id,inbound_tag,inbound_type,network,domain,destination,destination_ip,destination_port,requested_destination,domain_source,source,source_ip,outbound,outbound_type,chain_json,rule,upload,download,started_at,closed_at,observed_at)
VALUES (?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(node_id,connection_id) DO UPDATE SET user_id=coalesce(nullif(excluded.user_id,''),connections.user_id),inbound_id=excluded.inbound_id,inbound_tag=excluded.inbound_tag,inbound_type=excluded.inbound_type,network=excluded.network,domain=excluded.domain,destination=excluded.destination,destination_ip=excluded.destination_ip,destination_port=excluded.destination_port,requested_destination=coalesce(nullif(excluded.requested_destination,''),connections.requested_destination),domain_source=coalesce(nullif(excluded.domain_source,''),connections.domain_source),source=coalesce(nullif(excluded.source,''),connections.source),source_ip=CASE WHEN excluded.source='' THEN connections.source_ip ELSE excluded.source_ip END,outbound=excluded.outbound,outbound_type=excluded.outbound_type,chain_json=excluded.chain_json,rule=excluded.rule,upload=max(connections.upload,excluded.upload),download=max(connections.download,excluded.download),started_at=excluded.started_at,closed_at=coalesce(nullif(excluded.closed_at,''),connections.closed_at),observed_at=excluded.observed_at`)
	check(err)
	defer stmt.Close()
	for _, c := range connections {
		if c.ID == "" || len(c.ID) > 128 || strings.ContainsAny(c.ID, "\x00\r\n") {
			fail("CONNECTION_INVALID", "统计快照包含无效或重复连接")
		}
		if _, dup := seen[c.ID]; dup {
			fail("CONNECTION_INVALID", "统计快照包含无效或重复连接")
		}
		seen[c.ID] = struct{}{}
		up, down := counter(c.Upload), counter(c.Download)
		c.normalizeDestination()
		started := stamp(c.StartedAt)
		if started.Before(cutoff) {
			continue
		}
		if started.After(futureLimit) {
			started = nowRef
		}
		c.StartedAt = connectionTime(started)
		if c.ClosedAt != "" && stamp(c.ClosedAt).Before(started) {
			fail("CONNECTION_INVALID", "连接关闭时间早于创建时间")
		}
		_, execErr := stmt.ExecContext(context.Background(), node, c.ID, strings.TrimSpace(c.User), c.InboundID, c.Inbound, c.InboundType, c.Network, c.Domain, c.Destination, c.DestinationIP, c.DestinationPort, c.RequestedDestination, c.DomainSource, c.Source, observedSourceIP(c.Source), c.Outbound, c.OutboundType, encodeStringSliceJSON(c.Chain), c.Rule, up, down, c.StartedAt, c.ClosedAt, observedAt)
		check(execErr)
	}
}

func (t Traffic) LedgerHistory(node string) []M {
	validIdentity(node)
	var rows []M
	transaction(t.Path, false, func(d *DB) {
		rows = d.Rows("SELECT ledger_id,replaced_by,registered_at,source_checksum,document FROM ledger_replacements WHERE node_id=? ORDER BY registered_at,ledger_id", node)
	})
	for _, row := range rows {
		row["last_snapshot"] = object([]byte(str(row["document"])))
		delete(row, "document")
	}
	return rows
}

func (t Traffic) RecordPendingLedger(node, previousLedger string, s Snapshot) {
	validIdentity(node)
	validIdentity(previousLedger)
	s.Verify()
	transaction(t.Path, true, func(d *DB) {
		putMeta(d, "pending-ledger:"+node, string(canonical(M{
			"previous_ledger_id": previousLedger,
			"new_ledger_id":      s.LedgerID,
			"detected_at":        now(),
			"snapshot":           connectionFreeSnapshot(s),
		})))
	})
}

func (t Traffic) NodeLedgerStatus(node string) M {
	validIdentity(node)
	out := M{
		"node_id":             node,
		"current_ledger_id":   "",
		"observation_error":   nil,
		"pending_replacement": nil,
		"history":             []M{},
	}
	if strings.TrimSpace(t.Path) == "" || !exists(t.Path) {
		return out
	}
	var currentLedger string
	var obsErr any
	var pendingRaw string
	var history []M
	transaction(t.Path, false, func(d *DB) {
		if row := d.One("SELECT ledger_id FROM snapshots WHERE node_id=?", node); row != nil {
			currentLedger = str(row["ledger_id"])
		}
		if obs := d.One("SELECT error_code FROM observations WHERE node_id=?", node); obs != nil && obs["error_code"] != nil {
			obsErr = obs["error_code"]
		}
		pendingRaw = str(d.Value("SELECT value FROM meta WHERE key=?", "pending-ledger:"+node))
		history = d.Rows("SELECT ledger_id,replaced_by,registered_at,source_checksum FROM ledger_replacements WHERE node_id=? ORDER BY registered_at DESC,ledger_id DESC LIMIT 20", node)
	})
	if history == nil {
		history = []M{}
	}
	out["current_ledger_id"] = currentLedger
	out["observation_error"] = obsErr
	out["history"] = history
	if pendingRaw != "" {
		pending := object([]byte(pendingRaw))
		newID := str(pending["new_ledger_id"])
		prevID := str(pending["previous_ledger_id"])
		if newID != "" && newID != currentLedger && (currentLedger == "" || prevID == currentLedger) {
			snap := mapping(pending["snapshot"])
			out["pending_replacement"] = M{
				"previous_ledger_id": prevID,
				"new_ledger_id":      newID,
				"detected_at":        str(pending["detected_at"]),
				"sampled_at":         snap["sampled_at"],
			}
		}
	}
	return out
}

func (t Traffic) AcceptPendingReplacement(node, previousID, newID string, fallback *Snapshot) M {
	validIdentity(node)
	validIdentity(previousID)
	validIdentity(newID)
	if previousID == newID {
		fail("LEDGER_REPLACEMENT_INVALID", "新旧账本身份不能相同", 422)
	}
	var snap *Snapshot
	transaction(t.Path, false, func(d *DB) {
		pendingRaw := str(d.Value("SELECT value FROM meta WHERE key=?", "pending-ledger:"+node))
		if pendingRaw == "" {
			return
		}
		pending := object([]byte(pendingRaw))
		if str(pending["previous_ledger_id"]) == previousID && str(pending["new_ledger_id"]) == newID && pending["snapshot"] != nil {
			var decoded Snapshot
			decode(canonical(pending["snapshot"]), &decoded)
			snap = &decoded
		}
	})
	if snap == nil {
		snap = fallback
	}
	if snap == nil {
		fail("LEDGER_REPLACEMENT_INVALID", "缺少新账本采样快照，请等待节点上报后重试", 409)
	}
	if snap.LedgerID != newID {
		fail("LEDGER_CHANGED", "节点返回的新账本身份与请求不一致", 409)
	}
	t.RegisterReplacement(node, previousID, *snap)
	transaction(t.Path, true, func(d *DB) {
		d.Exec("DELETE FROM meta WHERE key=?", "pending-ledger:"+node)
	})
	return M{
		"node_id":            node,
		"previous_ledger_id": previousID,
		"ledger_id":          newID,
		"replaced":           true,
	}
}

func (t Traffic) Failed(node, code string) {
	t.failed(node, code, true)
}

func (t Traffic) failed(node, code string, exportNow bool) {
	transaction(t.Path, true, func(d *DB) {
		d.Exec("INSERT INTO observations VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET error_code=excluded.error_code,checked_at=excluded.checked_at", node, code, now())
	})
	if exportNow {
		t.WriteExport()
	} else {
		bumpTrafficTelemetryMem(t.Path)
	}
}

type trafficMemEntry struct {
	version      uint64
	builtVersion uint64
	nodes        M
	exportPath   string
	exportSize   int64
	exportMod    int64
	exportIno    uint64
}

var trafficTelemetryMem = struct {
	sync.Mutex
	entries map[string]*trafficMemEntry
}{entries: map[string]*trafficMemEntry{}}

func bumpTrafficTelemetryMem(dbPath string) {
	if dbPath == "" {
		return
	}
	trafficTelemetryMem.Lock()
	e := trafficTelemetryMem.entries[dbPath]
	if e == nil {
		e = &trafficMemEntry{}
		trafficTelemetryMem.entries[dbPath] = e
	}
	e.version++
	trafficTelemetryMem.Unlock()
}

func invalidateTrafficTelemetryMem(dbPath string) {
	if dbPath == "" {
		return
	}
	trafficTelemetryMem.Lock()
	delete(trafficTelemetryMem.entries, dbPath)
	trafficTelemetryMem.Unlock()
	bumpHistoryGen()
}

func decodeTelemetryNodesFromDB(dbPath string) M {
	nodes := M{}
	transaction(dbPath, false, func(d *DB) {
		for _, r := range d.Rows("SELECT * FROM snapshots") {
			nodes[str(r["node_id"])] = M{"snapshot": objectTrusted([]byte(str(r["document"]))), "source_checksum": r["checksum"], "synced_at": r["synced_at"]}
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
		for _, r := range d.Rows("SELECT key,value FROM meta WHERE key LIKE ?", ledgerBaselinePrefix+"%") {
			nid := strings.TrimPrefix(str(r["key"]), ledgerBaselinePrefix)
			if nid != "" && nodes[nid] != nil {
				mapping(nodes[nid])["ledger_baseline"] = objectTrusted([]byte(str(r["value"])))
			}
		}
	})
	return nodes
}

func rawJSONObjectOrDecode(raw string) any {
	b := []byte(raw)
	if len(b) >= 2 && b[0] == '{' && b[len(b)-1] == '}' && json.Valid(b) {
		return json.RawMessage(b)
	}
	return object(b)
}

func (t Traffic) WriteExport() {
	// Serialize the read and rename across concurrent telemetry and CLI writers.
	unlock := fileLock(t.Export+".lock", 5*time.Second)
	defer unlock()
	t.writeHistoryExport()
	trafficTelemetryMem.Lock()
	var startVer uint64
	if e := trafficTelemetryMem.entries[t.Path]; e != nil {
		startVer = e.version
	}
	trafficTelemetryMem.Unlock()
	nodes := M{}
	decodedNodes := M{}
	transaction(t.Path, false, func(d *DB) {
		for _, r := range d.Rows("SELECT * FROM snapshots") {
			id := str(r["node_id"])
			rawDoc := str(r["document"])
			nodes[id] = M{"snapshot": rawJSONObjectOrDecode(rawDoc), "source_checksum": r["checksum"], "synced_at": r["synced_at"]}
			decodedNodes[id] = M{"snapshot": objectTrusted([]byte(rawDoc)), "source_checksum": r["checksum"], "synced_at": r["synced_at"]}
		}
		for _, r := range d.Rows("SELECT * FROM observations") {
			id := str(r["node_id"])
			entry := mapping(nodes[id])
			entry["error_code"] = r["error_code"]
			entry["checked_at"] = r["checked_at"]
			nodes[id] = entry
			dEntry := mapping(decodedNodes[id])
			dEntry["error_code"] = r["error_code"]
			dEntry["checked_at"] = r["checked_at"]
			decodedNodes[id] = dEntry
		}
		for _, r := range d.Rows("SELECT * FROM history_nodes") {
			id := str(r["node_id"])
			mapping(nodes[id])["history_started_at"] = r["started_at"]
			mapping(decodedNodes[id])["history_started_at"] = r["started_at"]
		}
		for _, r := range d.Rows("SELECT key,value FROM meta WHERE key LIKE ?", ledgerBaselinePrefix+"%") {
			nid := strings.TrimPrefix(str(r["key"]), ledgerBaselinePrefix)
			if nid != "" && nodes[nid] != nil {
				rawVal := str(r["value"])
				mapping(nodes[nid])["ledger_baseline"] = rawJSONObjectOrDecode(rawVal)
				mapping(decodedNodes[nid])["ledger_baseline"] = objectTrusted([]byte(rawVal))
			}
		}
	})
	atomicWrite(t.Export, canonical(M{"schema_version": 1, "nodes": nodes}), 0644)
	if info, err := os.Stat(t.Export); err == nil {
		// Warm file-based telemetryCache so Views.Telemetry avoids re-reading & re-parsing traffic.json after WriteExport.
		telemetryCache.Prime(t.Export, info, decodedNodes)
		trafficTelemetryMem.Lock()
		e := trafficTelemetryMem.entries[t.Path]
		if e == nil {
			e = &trafficMemEntry{}
			trafficTelemetryMem.entries[t.Path] = e
		}
		if e.version == startVer {
			e.version++
			e.builtVersion = e.version
			e.nodes = decodedNodes
		}
		e.exportPath = t.Export
		e.exportSize = info.Size()
		e.exportMod = info.ModTime().UnixNano()
		e.exportIno = inode(info)
		trafficTelemetryMem.Unlock()
	}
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
		runPurge := func() {
			transaction(t.Path, true, func(d *DB) {
				d.Exec("DELETE FROM observations WHERE node_id=?", nodeID)
				d.Exec("DELETE FROM live_minutes WHERE node_id=?", nodeID)
				d.Exec("DELETE FROM connections WHERE node_id=?", nodeID)
				d.Exec("DELETE FROM connection_cursors WHERE node_id=?", nodeID)
				d.Exec("DELETE FROM connection_gap_events WHERE node_id=?", nodeID)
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
			}
		}
		if strings.TrimSpace(t.Export) != "" {
			unlockExport := fileLock(t.Export+".lock", 10*time.Second)
			func() {
				defer unlockExport()
				runPurge()
			}()
			t.WriteExport()
		} else {
			runPurge()
			bumpTrafficTelemetryMem(t.Path)
		}
		bumpHistoryGen()
	}); err != nil {
		logInternalError("purge_node_runtime", err, "node_id", nodeID)
	}
}
