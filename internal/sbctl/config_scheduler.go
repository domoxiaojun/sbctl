package sbctl

import (
	"sync"
	"time"
)

func (w *Worker) nodeLock(id string) func() {
	return fileLock(w.Control.Settings.ControlDB+".node-"+hash([]byte(id))+".lock", 0)
}
func agentOnline(state, lastSeen string) bool {
	return state == "online" && lastSeen != "" && lastSeen >= nowMinus(agentHeartbeatTimeoutSecs)
}

func (w *Worker) backgroundTransport() Transport {
	if at, ok := w.Transport.(AgentTransport); ok && at.Timeout <= 0 {
		at.Timeout = 5 * time.Second
		return at
	}
	return w.Transport
}

func (w *Worker) refreshNodeCatalog(id string, link NodeConnection) {
	_ = Attempt(func() {
		body, discovery := w.Control.protocolRequest(id)
		raw := w.backgroundTransport().Call(link, body, false)
		if str(raw["node_id"]) != id {
			return
		}
		var typed ProtocolCatalog
		decode(canonical(raw), &typed)
		if typed.NodeID != id || !hashRE.MatchString(typed.Hash) {
			return
		}
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			if d.One("SELECT 1 FROM nodes WHERE id=?", id) == nil {
				return
			}
			discovery.commit(d, &typed)
			d.Exec("INSERT INTO node_catalog(node_id,catalog_json,checked_at) VALUES (?,?,?) ON CONFLICT(node_id) DO UPDATE SET catalog_json=excluded.catalog_json,checked_at=excluded.checked_at", id, string(canonical(typed)), now())
		})
	})
}

func (w *Worker) SyncProtocolCatalogs() {
	w.syncProtocolCatalogs(nil)
}

func (w *Worker) syncProtocolCatalogs(skip map[string]bool) {
	var nodes []M
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		nodes = d.Rows(`SELECT n.id,n.connection_json,cs.updated_at AS snapshot_updated_at,cs.state AS sync_state,nc.checked_at AS catalog_checked_at,a.state AS agent_state,a.last_seen AS agent_last_seen,
EXISTS(SELECT 1 FROM outbox o WHERE o.node_id=n.id AND o.state<>'done') AS has_pending_outbox,
EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=n.id AND j.state IN ('queued','running')) AS has_active_job
FROM nodes n
LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id
LEFT JOIN node_catalog nc ON nc.node_id=n.id
LEFT JOIN agents a ON a.node_id=n.id
ORDER BY n.id`)
	})
	_, isAgent := w.Transport.(AgentTransport)
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	for _, n := range nodes {
		id := str(n["id"])
		if skip[id] || integer(n["has_pending_outbox"]) > 0 || integer(n["has_active_job"]) > 0 {
			continue
		}
		if isAgent && !agentOnline(str(n["agent_state"]), str(n["agent_last_seen"])) {
			continue
		}
		syncState := str(n["sync_state"])
		if syncState == "conflict" || syncState == "pending_restart" || syncState == "pending_sync" {
			continue
		}
		catalogChecked := str(n["catalog_checked_at"])
		snapshotUpdated := str(n["snapshot_updated_at"])
		if isAgent && snapshotUpdated == "" {
			continue
		}
		if catalogChecked != "" && (snapshotUpdated == "" || catalogChecked >= snapshotUpdated) {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(nodeID, rawConnection string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("protocol_catalog_sync_node")
			_ = Attempt(func() {
				link := parseConnection(object([]byte(rawConnection)))
				unlock := w.nodeLock(nodeID)
				defer unlock()
				w.refreshNodeCatalog(nodeID, link)
			})
		}(id, str(n["connection_json"]))
	}
	wg.Wait()
}

func (w *Worker) SyncConfigSnapshots() {
	w.syncConfigSnapshots()
}

func (w *Worker) syncConfigSnapshots() map[string]bool {
	var nodes []M
	transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
		nodes = d.Rows(`SELECT n.id,n.connection_json,cs.event_seq,cs.semantic_hash,cs.runtime_epoch,cs.checked_at,cs.state,cs.error_code,a.state AS agent_state,a.last_seen AS agent_last_seen,
EXISTS(SELECT 1 FROM outbox o WHERE o.node_id=n.id AND o.state<>'done') AS has_pending_outbox,
EXISTS(SELECT 1 FROM node_jobs j WHERE j.node_id=n.id AND j.state IN ('queued','running')) AS has_active_job
FROM nodes n LEFT JOIN node_config_snapshots cs ON cs.node_id=n.id LEFT JOIN agents a ON a.node_id=n.id ORDER BY n.id`)
	})
	_, isAgent := w.Transport.(AgentTransport)
	// Older agents omit runtime_epoch. Bound reuse of their last verified
	// snapshot instead of either trusting it forever or polling on every tick.
	legacyCutoff := nowMinus(5 * 60)
	sem := make(chan struct{}, 4)
	var wg sync.WaitGroup
	var unreachableMu sync.Mutex
	unreachable := map[string]bool{}
	for _, n := range nodes {
		id := str(n["id"])
		if isAgent && !agentOnline(str(n["agent_state"]), str(n["agent_last_seen"])) {
			continue
		}
		state := str(n["state"])
		// Do not contend for nodeLock with active node jobs or live credential
		// deliveries unless a prior config conflict/pending state actually needs
		// a fresh snapshot to unblock authorization.
		if isAgent && (integer(n["has_active_job"]) > 0 || (integer(n["has_pending_outbox"]) > 0 && state != "conflict" && state != "pending_restart" && state != "pending_sync")) {
			continue
		}
		obsSeq, obsHash, epoch, obsExt := w.Control.hub().ObservedConfigEvent(id)
		sameRuntime := epoch != "" && epoch == str(n["runtime_epoch"])
		if epoch == "" {
			sameRuntime = str(n["checked_at"]) >= legacyCutoff
		}
		sameObserved := sameRuntime && obsSeq > 0 && integer(n["event_seq"]) == obsSeq && str(n["semantic_hash"]) == obsHash
		if sameObserved && !obsExt && state == "synced" && str(n["error_code"]) == "" {
			continue
		}
		// Nodes waiting for a restart or conflict resolution do not need a full
		// config_snapshot every 5s while runtime_epoch and event digest stay unchanged.
		if sameObserved && (state == "pending_restart" || state == "conflict") && str(n["checked_at"]) >= legacyCutoff {
			continue
		}
		sem <- struct{}{}
		wg.Add(1)
		go func(nodeID, rawConnection string) {
			defer wg.Done()
			defer func() { <-sem }()
			defer recoverRuntimePanic("config_sync_node")
			if err := Attempt(func() {
				// A malformed saved connection must not abort the rest of the fleet.
				link := parseConnection(object([]byte(rawConnection)))
				w.syncNodeConfig(nodeID, link)
			}); err != nil {
				code := PublicFault(err).Code
				if code == "NODE_UNREACHABLE" || code == "LOCK_BUSY" || code == "NODE_BUSY" {
					unreachableMu.Lock()
					unreachable[nodeID] = true
					unreachableMu.Unlock()
				}
				if code != "LOCK_BUSY" && code != "NODE_BUSY" && code != "NODE_UNREACHABLE" {
					if dbErr := Attempt(func() {
						transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
							// Keep the cause of a conflict until a trusted snapshot resolves it.
							d.Exec("UPDATE node_config_snapshots SET error_code=? WHERE node_id=? AND state<>'conflict'", code, nodeID)
						})
					}); dbErr != nil {
						logInternalError("config_sync_error_write", dbErr, "node_id", nodeID)
					}
				}
			}
		}(id, str(n["connection_json"]))
	}
	wg.Wait()
	return unreachable
}
