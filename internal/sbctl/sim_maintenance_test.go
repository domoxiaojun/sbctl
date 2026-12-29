package sbctl

import (
	"github.com/pelletier/go-toml/v2"

	"os"
	"path/filepath"
	"time"
)

type NodeMaintenance struct {
	Settings     NodeSettings
	SettingsPath string
	Engine       func(NodeSettings) Engine
}

func (m NodeMaintenance) finishRetirement(jobID string, result M) {
	if id := str(mapping(result["retirement"])["inbound_id"]); id != "" {
		transaction(filepath.Join(m.Settings.StateDir, "node.db"), true, func(d *DB) {
			d.Exec("DELETE FROM retiring_inbounds WHERE inbound_id=? AND job_id=?", id, jobID)
		})
	}
}

// ReceiptStatus reconciles a durable completed receipt. An unfinished plan is
// never resumed ahead of a queued authorization.
func (m NodeMaintenance) ReceiptStatus(id, inputHash string) M {
	validIdentity(id)
	if !hashRE.MatchString(inputHash) {
		fail("REQUEST_INVALID", "维护请求摘要无效", 422)
	}
	unlock := fileLock(filepath.Join(m.Settings.StateDir, "management.lock"), 3*time.Second)
	defer unlock()
	receiptPath := filepath.Join(m.Settings.StateDir, "maintenance-"+id+".json")
	pendingPath := filepath.Join(m.Settings.StateDir, "maintenance-pending.json")
	if exists(receiptPath) {
		r := object(read(receiptPath))
		if r["input_hash"] != inputHash {
			fail("REQUEST_CONFLICT", "任务内容与回执不同", 409)
		}
		m.finishRetirement(id, mapping(r["result"]))
		// A crash can happen between committing the receipt and removing the
		// maintenance barrier. Clear only this completed request's barrier.
		if exists(pendingPath) {
			if object(read(pendingPath))["id"] != id {
				fail("REQUEST_CONFLICT", "其他节点维护任务仍在恢复", 409)
			}
			check(os.Remove(pendingPath))
		}
		return M{"state": "completed", "result": r["result"]}
	}
	planPath := filepath.Join(m.Settings.StateDir, "maintenance-plan-"+id+".json")
	if exists(planPath) && exists(pendingPath) {
		plan, pending := object(read(planPath)), object(read(pendingPath))
		if plan["input_hash"] != inputHash || pending["id"] != id {
			fail("REQUEST_CONFLICT", "节点维护计划与请求不符", 409)
		}
		return M{"state": "pending"}
	}
	return M{"state": "missing"}
}

func (m NodeMaintenance) Apply(id string, p *ProtocolChange) M { return m.apply(id, p, nil) }

// apply restarts the proxy when both changes are nil. At most one is set.
func (m NodeMaintenance) apply(id string, p *ProtocolChange, c *ConfigChange) M {
	validIdentity(id)
	s := m.Settings
	lock := fileLock(filepath.Join(s.StateDir, "management.lock"), 90*time.Second)
	defer lock()
	execute := fileLock(filepath.Join(s.StateDir, "executor.lock"), 3*time.Second)
	defer execute()
	security := fileLock(filepath.Join(s.StateDir, "security.lock"), 5*time.Second)
	defer security()
	pendingPath := filepath.Join(s.StateDir, "maintenance-pending.json")
	if exists(pendingPath) && object(read(pendingPath))["id"] != id {
		fail("NODE_BUSY", "先恢复原维护任务，再执行其他操作", 409)
	}
	inputHash := digest(p)
	if c != nil {
		inputHash = digest(c)
	}
	changing := p != nil || c != nil
	receiptPath := filepath.Join(s.StateDir, "maintenance-"+id+".json")
	if exists(receiptPath) {
		r := object(read(receiptPath))
		if r["input_hash"] != inputHash {
			fail("REQUEST_CONFLICT", "任务内容与回执不同", 409)
		}
		m.finishRetirement(id, mapping(r["result"]))
		if exists(pendingPath) {
			check(os.Remove(pendingPath))
		}
		return mapping(r["result"])
	}
	transaction(filepath.Join(s.StateDir, "node.db"), false, func(d *DB) {
		if state := d.Value("SELECT state FROM requests ORDER BY revision DESC LIMIT 1"); state != nil && state != "verified" {
			fail("NODE_BUSY", "先完成或恢复节点授权任务，再维护协议", 409)
		}
		if p != nil && p.RetireID != "" {
			row := d.One("SELECT document FROM requests WHERE revision=? AND state='verified'", p.RevokedAtRevision)
			if row == nil {
				fail("REVOCATION_PENDING", "节点没有该入口的已验证撤销版本", 409)
			}
			req := parseRequest(object([]byte(str(row["document"]))))
			if req.Retirement != p.RetireID || req.RetirementJob != id || req.TemplateHash != p.TemplateHash {
				fail("REVOCATION_PENDING", "节点撤销回执与入口退役请求不符", 409)
			}
		}
	})
	engine := m.Engine(s)
	planPath := filepath.Join(s.StateDir, "maintenance-plan-"+id+".json")
	var plan M
	if exists(planPath) {
		plan = object(read(planPath))
		if plan["input_hash"] != inputHash {
			fail("REQUEST_CONFLICT", "任务内容与恢复计划不同", 409)
		}
	} else {
		rt := engine.Runtime()
		if changing && observedConfigChanged(s) {
			fail("CONFIG_SYNC_PENDING", "配置已被手工修改，等待同步后再编辑", 409)
		}
		if !rt.Running && changing {
			fail("NODE_NOT_READY", "节点运行绑定异常，请先检查并更新绑定", 409)
		}
		paths := map[string]string{"config": filepath.Join(s.ConfigDir, "config.json"), "template": s.TemplateFile, "settings": m.SettingsPath, "runtime": filepath.Join(s.SafetyDir, "runtime.json"), "guard": filepath.Join(s.SafetyDir, "manifest"), "disabled": filepath.Join(s.StateDir, "disabled-protocols.json")}
		before := M{}
		for key, path := range paths {
			if exists(path) {
				before[key] = string(read(path))
			} else {
				before[key] = ""
			}
		}
		config, template, disabled := object([]byte(str(before["config"]))), object([]byte(str(before["template"]))), protocolState(s)
		next := s
		if p != nil {
			next, config, template, disabled = planProtocol(s, config, template, disabled, *p)
		}
		if c != nil {
			config, template = planConfig(config, template, *c)
		}
		after := object(canonical(before))
		if changing {
			after["config"] = string(append(canonical(config), '\n'))
			after["template"] = string(append(canonical(template), '\n'))
			after["disabled"] = string(canonical(disabled))
			next.TemplateHash = hash([]byte(str(after["template"])))
			next.Validate()
			settings, err := toml.Marshal(next)
			check(err)
			after["settings"] = string(settings)
			runtime := object([]byte(str(before["runtime"])))
			runtime["config_hash"] = hash([]byte(str(after["config"])))
			after["runtime"] = string(canonical(runtime))
			after["guard"] = "allowed\n2\n" + str(runtime["node_revision"]) + "\n"
		}
		candidate := filepath.Join(s.StateDir, "protocol-candidate.json")
		atomicWrite(candidate, []byte(str(after["config"])), 0600)
		m.Engine(next).Check(candidate)
		plan = M{"input_hash": inputHash, "paths": paths, "before": before, "after": after, "settings": next, "epoch_before": rt.Epoch(), "restart": !changing || hash([]byte(str(before["config"]))) != hash([]byte(str(after["config"])))}
		atomicWrite(planPath, canonical(plan), 0600)
		plan = object(canonical(plan))
	}
	var next NodeSettings
	decode(canonical(plan["settings"]), &next)
	paths, before, after := mapping(plan["paths"]), mapping(plan["before"]), mapping(plan["after"])
	for key, path := range paths {
		actual := ""
		if exists(str(path)) {
			actual = string(read(str(path)))
		}
		if actual != str(before[key]) && actual != str(after[key]) && !(key == "guard" && exists(pendingPath) && (actual == "blocked\n\n0\n" || actual == "blocked\n2\n0\n")) {
			fail("PROTOCOL_CHANGED", "维护期间配置被其他操作修改，已停止覆盖，请检查节点", 409)
		}
	}
	var original NodeSettings
	check(toml.Unmarshal([]byte(str(before["settings"])), &original))
	atomicWrite(pendingPath, canonical(M{"id": id}), 0600)
	writeSet := func(files M) {
		for _, key := range []string{"template", "settings", "disabled", "config", "runtime", "guard"} {
			path := str(paths[key])
			if path == "" {
				continue
			}
			data := []byte(str(files[key]))
			if len(data) == 0 {
				if exists(path) {
					check(os.Remove(path))
				}
				continue
			}
			mode := os.FileMode(0600)
			if key == "config" {
				mode = 0640
			}
			if key == "runtime" || key == "guard" {
				mode = 0640
			}
			atomicWrite(path, data, mode)
			if (key == "runtime" || key == "guard") && os.Geteuid() == 0 {
				check(os.Chown(path, 0, s.GID))
			}
			if key == "config" && os.Geteuid() == 0 {
				check(os.Chown(path, 0, s.GID))
			}
		}
	}
	var evidence M
	err := Attempt(func() {
		changed := str(before["config"]) != str(after["config"])
		if changed {
			NewAgent(s, engine).Guard(false, "", 0)
		}
		writeSet(after)
		if changing {
			recordControlledConfig(next, []byte(str(after["config"])))
		}
		updated := m.Engine(next)
		if boolean(plan["restart"]) {
			rt := updated.Runtime()
			if !rt.Running || rt.Epoch() == str(plan["epoch_before"]) || rt.ConfigHash != hash([]byte(str(after["config"]))) {
				updated.Restart()
			}
		}
		rt := updated.Runtime()
		if !rt.Running || rt.Paused || rt.Restarting || rt.ConfigHash != hash([]byte(str(after["config"]))) {
			fail("RUNTIME_BINDING", "维护变更未通过运行状态绑定确认", 503)
		}
		if p != nil && contains([]string{"disable", "delete"}, p.Action) {
			active, raw := currentConfig(next)
			originalConfig := object([]byte(str(before["config"])))
			originalInbound := findInbound(originalConfig, p.Tag)
			removedListener := originalInbound != nil
			state := M{}
			if str(before["disabled"]) != "" {
				state = object([]byte(str(before["disabled"])))
			}
			if originalInbound == nil {
				originalInbound = findInbound(state, p.Tag)
			}
			original.Endpoints = normalizeEndpoints(original.Endpoints)
			inboundID := inboundIdentity(original, state, originalInbound)
			if !rt.Running || rt.Paused || rt.Restarting || (removedListener && rt.Epoch() == str(plan["epoch_before"])) ||
				rt.ConfigHash != hash(raw) || rt.ConfigHash != hash([]byte(str(after["config"]))) ||
				rt.NodeRevision < p.RevokedAtRevision || findInbound(active, p.Tag) != nil {
				fail("RETIREMENT_UNVERIFIED", "目标入口退役未通过活动配置与运行版本确认", 503)
			}
			evidence = M{"inbound_id": inboundID, "tag": p.Tag, "action": p.Action, "request_id": id, "config_hash": rt.ConfigHash, "runtime_epoch": rt.Epoch(), "node_revision": rt.NodeRevision}
		}
	})
	if err != nil {
		rollback := Attempt(func() {
			writeSet(before)
			if changing {
				recordControlledConfig(original, []byte(str(before["config"])))
			}
			m.Engine(original).Restart()
			if !m.Engine(original).Runtime().Running {
				fail("ROLLBACK_FAILED", "原配置未恢复运行", 503)
			}
		})
		if rollback != nil {
			NewAgent(s, engine).Guard(false, "", 0)
			fail("ROLLBACK_FAILED", "变更与自动回退均未完成，请检查节点后重试原任务", 503)
		}
		check(os.Remove(pendingPath))
		// Retry the same durable plan; it never rebuilds against a changed source.
		fail("MAINTENANCE_ROLLED_BACK", "变更未通过运行检查，原配置已恢复；可检查原因后重试原任务", 409)
	}
	catalog := catalogFor(next, object(read(filepath.Join(next.ConfigDir, "config.json"))), protocolState(next))
	result := M{"node_id": s.NodeID, "ready": true, "catalog": catalog, "template_hash": next.TemplateHash, "endpoints": next.Endpoints, "container": next.Container, "image": next.Image, "config_dir": next.ConfigDir, "engine_build_id": next.EngineBuildID, "backup_id": id, "checked_at": now()}
	if evidence != nil {
		result["retirement"] = evidence
	}
	result = object(canonical(result))
	atomicWrite(receiptPath, canonical(M{"input_hash": inputHash, "result": result}), 0600)
	m.finishRetirement(id, result)
	check(os.Remove(pendingPath))
	return result
}
