package sbctl

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

func configObservationPath(s NodeSettings) string {
	return filepath.Join(s.StateDir, "config-observation.json")
}
func currentConfig(s NodeSettings) (M, []byte) {
	raw := read(filepath.Join(s.ConfigDir, "config.json"))
	return object(raw), raw
}
func configObservation(s NodeSettings) M {
	if exists(configObservationPath(s)) {
		return object(read(configObservationPath(s)))
	}
	return M{}
}
func observedConfigChanged(s NodeSettings) bool {
	if !exists(filepath.Join(s.ConfigDir, "config.json")) {
		return false
	}
	config, _ := currentConfig(s)
	obs := configObservation(s)
	if str(obs["adopted_hash"]) != "" {
		return digest(config) != str(obs["adopted_hash"]) || boolean(obs["pending_sync"])
	}
	// Upgrade baseline: comparing parsed JSON ignores harmless reformatting.
	a := NewAgent(s, nil)
	var previous M
	if exists(a.DBPath) {
		transaction(a.DBPath, false, func(d *DB) {
			previous = d.One("SELECT document FROM requests WHERE applied_at IS NOT NULL ORDER BY revision DESC LIMIT 1")
		})
	}
	if previous != nil {
		var expected []byte
		if Attempt(func() { expected = a.Render(parseRequest(object([]byte(str(previous["document"]))))) }) == nil {
			return digest(config) != digest(object(expected))
		}
	}
	if exists(filepath.Join(s.SafetyDir, "runtime.json")) {
		binding := object(read(filepath.Join(s.SafetyDir, "runtime.json")))
		return hash(read(filepath.Join(s.ConfigDir, "config.json"))) != str(binding["config_hash"])
	}
	return false
}

// Called only for a write already owned by the authorization/maintenance locks.
func recordControlledConfig(s NodeSettings, data []byte) {
	obs := configObservation(s)
	h := digest(object(data))
	seq := integer(obs["event_seq"])
	if seq == 0 || h != str(obs["semantic_hash"]) {
		seq++
	}
	atomicWrite(configObservationPath(s), canonical(M{"event_seq": seq, "semantic_hash": h, "adopted_hash": h, "pending_sync": false}), 0600)
}

func configProjection(_ NodeSettings, config M) M {
	endpoints := []M{}
	for _, raw := range array(config["inbounds"]) {
		in := mapping(raw)
		if !isManagedProtocol(str(in["type"])) {
			continue
		}
		users := []M{}
		for _, rawUser := range array(in["users"]) {
			u := mapping(rawUser)
			users = append(users, M{"name": str(u["name"]), "fingerprint": hash(canonical(pick(u, "password", "uuid")))})
		}
		endpoints = append(endpoints, M{"tag": str(in["tag"]), "protocol": str(in["type"]), "port": integer(in["listen_port"]), "users": users})
	}
	return M{"endpoints": endpoints}
}

func snapshotConfig(s NodeSettings, engine Engine) NodeConfigSnapshot {
	config, raw := currentConfig(s)
	before := engine.Runtime()
	obs := configObservation(s)
	h := digest(config)
	seq := integer(obs["event_seq"])
	if seq == 0 || h != str(obs["semantic_hash"]) {
		seq++
	}
	external := observedConfigChanged(s)
	// A startup marker reports the file actually loaded, rather than the file
	// presently on disk. Editing a live bind mount must not publish unused secrets.
	applied := before.Running && !before.Paused && !before.Restarting && before.ConfigHash == hash(raw)
	if !external && before.Running && !before.Paused && !before.Restarting && hashRE.MatchString(before.ConfigHash) {
		applied = true
	}
	if str(obs["loaded_epoch"]) == before.Epoch() && str(obs["loaded_semantic_hash"]) == h && before.Running {
		applied = true
	}
	after := engine.Runtime()
	if before.Epoch() != after.Epoch() || before.ConfigHash != after.ConfigHash || !after.Running {
		applied = false
	}
	if hash(read(filepath.Join(s.ConfigDir, "config.json"))) != hash(raw) {
		fail("CONFIG_CHANGED", "读取配置期间文件发生变化，稍后重试", 409)
	}
	obs["event_seq"], obs["semantic_hash"], obs["pending_sync"] = seq, h, external
	if applied {
		obs["loaded_epoch"], obs["loaded_semantic_hash"] = before.Epoch(), h
	}
	atomicWrite(configObservationPath(s), canonical(obs), 0600)
	rev := before.NodeRevision
	transaction(filepath.Join(s.StateDir, "node.db"), false, func(d *DB) { rev = max(rev, integer(d.Value("SELECT max(revision) FROM requests"))) })
	return NodeConfigSnapshot{s.NodeID, seq, h, hash(raw), before.Epoch(), rev, s.TemplateHash, applied, external, config, configProjection(s, config)}
}

func nodeConfigSnapshotWithEngine(s NodeSettings, engine Engine) M {
	unlock := fileLock(filepath.Join(s.StateDir, "management.lock"), 20*time.Second)
	defer unlock()
	executor := fileLock(filepath.Join(s.StateDir, "executor.lock"), 0)
	defer executor()
	security := NewAgent(s, nil).Lock()
	defer security()
	if exists(filepath.Join(s.StateDir, "maintenance-pending.json")) {
		fail("NODE_BUSY", "节点维护中，稍后同步配置", 409)
	}
	snap := snapshotConfig(s, engine)
	return object(canonical(snap))
}

func projectedConfig(s NodeSettings, config M) (NodeSettings, M, []Credential) {
	var creds []Credential
	s.Endpoints, config, creds = projectedEndpoints(s.Endpoints, config)
	return s, config, creds
}

func adoptConfig(s NodeSettings, settingsPath string, engine Engine, adoption ConfigAdoption) M {
	unlock := fileLock(filepath.Join(s.StateDir, "management.lock"), 20*time.Second)
	defer unlock()
	executor := fileLock(filepath.Join(s.StateDir, "executor.lock"), 0)
	defer executor()
	security := NewAgent(s, nil).Lock()
	defer security()
	if exists(filepath.Join(s.StateDir, "maintenance-pending.json")) {
		fail("NODE_BUSY", "请先恢复节点维护任务", 409)
	}
	adoption.Request.Verify()
	snap := snapshotConfig(s, engine)
	if !snap.Applied || snap.EventSeq != adoption.EventSeq || snap.SemanticHash != adoption.SemanticHash || snap.RuntimeEpoch != adoption.RuntimeEpoch {
		fail("CONFIG_CHANGED", "节点配置或运行周期已变化，重新同步", 409)
	}
	next, template, _ := projectedConfig(s, snap.Config)
	templateBytes := append(canonical(template), '\n')
	next.TemplateHash = hash(templateBytes)
	r := adoption.Request
	if r.NodeID != s.NodeID || r.TemplateHash != next.TemplateHash || (r.EngineBuildID != "" && r.EngineBuildID != s.EngineBuildID) {
		fail("NODE_BINDING", "配置接管目标不一致", 409)
	}
	observed := map[string]string{}
	for _, e := range next.Endpoints {
		for _, raw := range array(findInbound(snap.Config, e.Tag)["users"]) {
			u := mapping(raw)
			if strings.HasPrefix(str(u["name"]), "usr_") {
				observed[str(u["name"])+":"+e.InboundID] = digest(pick(u, "password", "uuid"))
			}
		}
	}
	if len(observed) != len(r.Users) {
		fail("CONFIG_CHANGED", "接管授权与节点配置不一致", 409)
	}
	for _, u := range r.Users {
		value := M{"password": u.Password, "uuid": nil}
		if u.UUID != nil {
			value["uuid"] = *u.UUID
		}
		ep, ok := credentialEndpoint(next.Endpoints, u)
		if !ok || observed[u.UserID+":"+ep.InboundID] != digest(value) {
			fail("CONFIG_CHANGED", "接管凭据与节点配置不一致", 409)
		}
	}
	a := NewAgent(s, engine)
	var old M
	transaction(a.DBPath, false, func(d *DB) {
		old = d.One("SELECT * FROM requests WHERE id=?", r.RequestID)
		latest := integer(d.Value("SELECT max(revision) FROM requests"))
		if r.NodeRevision < latest || (old == nil && r.NodeRevision == latest) {
			fail("STALE_REVISION", "配置接管版本已过期", 409)
		}
		for _, item := range d.Rows("SELECT fingerprint FROM revoked") {
			if !contains(r.Revoked, str(item["fingerprint"])) {
				fail("REVOKED_CREDENTIAL", "配置接管请求遗漏撤销记录", 409)
			}
		}
		for _, credential := range r.Users {
			endpoint, _ := credentialEndpoint(next.Endpoints, credential)
			if d.One("SELECT 1 FROM retiring_inbounds WHERE inbound_id=?", endpoint.InboundID) != nil {
				fail("RETIREMENT_PENDING", "拒绝将手工凭据重新接管到退役入口", 409)
			}
		}
	})
	if old != nil && old["payload_hash"] != r.PayloadHash {
		fail("REQUEST_CONFLICT", "配置接管回执冲突", 409)
	}
	// Durable, replayable before-images are not needed: adoption never writes the
	// active config. Its journal repairs template/settings after an interruption.
	journal := filepath.Join(s.StateDir, "config-adoption.json")
	atomicWrite(journal, canonical(M{"adoption": adoption, "settings": next, "template": string(templateBytes)}), 0600)
	atomicWrite(next.TemplateFile, templateBytes, 0600)
	settings, err := toml.Marshal(next)
	check(err)
	atomicWrite(settingsPath, settings, 0600)
	if hash(read(filepath.Join(s.ConfigDir, "config.json"))) != snap.ConfigHash || engine.Runtime().Epoch() != snap.RuntimeEpoch {
		fail("CONFIG_CHANGED", "接管期间节点配置发生变化，重新同步", 409)
	}
	transaction(a.DBPath, true, func(d *DB) {
		if old == nil {
			d.Exec("UPDATE requests SET state='superseded' WHERE state NOT IN ('verified','superseded')")
			d.Exec("INSERT INTO requests(id,revision,payload_hash,document,state,accepted_at,applied_at,verified_at,config_hash,applied_epoch) VALUES (?,?,?,?,'verified',?,?,?,?,?)", r.RequestID, r.NodeRevision, r.PayloadHash, string(canonical(r)), now(), now(), now(), snap.ConfigHash, snap.RuntimeEpoch)
		}
		for _, fp := range r.Revoked {
			d.Exec("INSERT OR IGNORE INTO revoked VALUES (?)", fp)
		}
	})
	runtimePath := filepath.Join(s.SafetyDir, "runtime.json")
	users := []string{}
	for _, c := range r.Users {
		users = append(users, c.UserID)
	}
	writeSafety(next, runtimePath, canonical(M{"node_revision": r.NodeRevision, "config_hash": snap.ConfigHash, "users": unique(users)}))
	NewAgent(next, engine).Guard(true, snap.ConfigHash, r.NodeRevision)
	obs := configObservation(s)
	obs["adopted_hash"], obs["pending_sync"] = snap.SemanticHash, false
	atomicWrite(configObservationPath(s), canonical(obs), 0600)
	checkRemove(journal)
	proof := M{"template_hash": next.TemplateHash, "endpoints_hash": digest(normalizeEndpoints(next.Endpoints)), "runtime_epoch": snap.RuntimeEpoch, "config_hash": snap.ConfigHash, "checked_at": now()}
	return M{"node_id": s.NodeID, "event_seq": snap.EventSeq, "semantic_hash": snap.SemanticHash, "template_hash": next.TemplateHash, "endpoints": next.Endpoints, "node_revision": r.NodeRevision, "request_id": r.RequestID, "probe_verification": proof}
}
func checkRemove(path string) {
	if exists(path) {
		check(os.Remove(path))
	}
}

func writeSafety(_ NodeSettings, path string, data []byte) {
	atomicWrite(path, data, 0640)
}
