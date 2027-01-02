package sbctl

import (
	"fmt"
	"sbctl/internal/singbox"
	"strings"
)

const maxNodeConfigHistory = 20

func sanitizeNodeConfig(cfg M) M {
	return singbox.SanitizeConfig(cfg)
}

func recordNodeConfigHistory(d *DB, vault *Vault, nodeID string, eventSeq int64, semanticHash, source, state, summary string, rawConfig M) {
	if nodeID == "" || semanticHash == "" || rawConfig == nil {
		return
	}
	latest := d.One("SELECT id,semantic_hash,state FROM node_config_history WHERE node_id=? ORDER BY id DESC LIMIT 1", nodeID)
	if latest != nil && str(latest["semantic_hash"]) == semanticHash {
		if str(latest["state"]) != state {
			d.Exec("UPDATE node_config_history SET state=? WHERE id=?", state, latest["id"])
		}
		return
	}
	var stored string
	if vault != nil {
		// Store full config under Vault encryption so sections with keys (endpoints/certificate/dns) remain rollbackable;
		// NodeConfigHistory() redacts on read before returning to the API.
		stored = "enc:" + vault.Encrypt(rawConfig)
	} else {
		stored = string(canonical(sanitizeNodeConfig(rawConfig)))
	}
	d.Exec(
		"INSERT INTO node_config_history(node_id,event_seq,semantic_hash,source,state,summary,config_json,created_at) VALUES (?,?,?,?,?,?,?,?)",
		nodeID, eventSeq, semanticHash, source, state, summary, stored, now(),
	)
	d.Exec(
		`DELETE FROM node_config_history WHERE node_id=? AND id NOT IN (
			SELECT id FROM node_config_history WHERE node_id=? ORDER BY id DESC LIMIT ?
		)`,
		nodeID, nodeID, maxNodeConfigHistory,
	)
}

func (c *Control) NodeConfigHistory(nodeID string) M {
	validIdentity(nodeID)
	items := []M{}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		rows := d.Rows(
			"SELECT id,event_seq,semantic_hash,source,state,summary,config_json,created_at FROM node_config_history WHERE node_id=? ORDER BY id DESC LIMIT ?",
			nodeID, maxNodeConfigHistory,
		)
		for _, r := range rows {
			cfg := M{}
			if raw := str(r["config_json"]); raw != "" {
				if strings.HasPrefix(raw, "enc:") {
					cfg = sanitizeNodeConfig(mapping(c.Vault.Decrypt(strings.TrimPrefix(raw, "enc:"))))
				} else {
					var parsed M
					decodeTrusted([]byte(raw), &parsed)
					cfg = sanitizeNodeConfig(parsed)
				}
			}
			items = append(items, M{
				"id":            integer(r["id"]),
				"event_seq":     integer(r["event_seq"]),
				"semantic_hash": str(r["semantic_hash"]),
				"source":        str(r["source"]),
				"state":         str(r["state"]),
				"summary":       str(r["summary"]),
				"created_at":    str(r["created_at"]),
				"config":        cfg,
			})
		}
		// If no history rows exist yet (e.g. immediately after upgrading),
		// expose the latest observed snapshot as an initial read-only baseline.
		if len(items) == 0 {
			snap := d.One("SELECT event_seq,semantic_hash,state,config_ciphertext,updated_at FROM node_config_snapshots WHERE node_id=?", nodeID)
			if snap != nil && str(snap["config_ciphertext"]) != "" {
				var cfg M
				if err := Attempt(func() {
					cfg = sanitizeNodeConfig(mapping(c.Vault.Decrypt(str(snap["config_ciphertext"]))))
				}); err == nil && cfg != nil {
					items = append(items, M{
						"id":            int64(0),
						"event_seq":     integer(snap["event_seq"]),
						"semantic_hash": str(snap["semantic_hash"]),
						"source":        "snapshot",
						"state":         str(snap["state"]),
						"summary":       fmt.Sprintf("当前运行配置基线（事件 #%d）", integer(snap["event_seq"])),
						"created_at":    str(snap["updated_at"]),
						"config":        cfg,
					})
				}
			}
		}
	})
	return M{"node_id": nodeID, "items": items}
}

func containsRedactedPlaceholder(v any) bool {
	switch typed := v.(type) {
	case string:
		return typed == "••••••"
	case map[string]any:
		for _, child := range typed {
			if containsRedactedPlaceholder(child) {
				return true
			}
		}
	case []any:
		for _, item := range typed {
			if containsRedactedPlaceholder(item) {
				return true
			}
		}
	}
	return false
}

// RollbackNodeConfigHistory rolls back one safe configuration section
// (route/dns/log/ntp/endpoints/certificate) from a stored historical snapshot by submitting a validated config_change node job.
func (c *Control) RollbackNodeConfigHistory(actor, key, nodeID string, historyID int64, section string) M {
	validIdentity(nodeID)
	section = strings.ToLower(strings.TrimSpace(section))
	if !contains(configSections, section) {
		fail("INVALID_REQUEST", "仅支持回滚 route、dns、log、ntp、endpoints 或 certificate 配置片段", 422)
	}
	if historyID <= 0 {
		fail("INVALID_REQUEST", "历史快照标识无效", 422)
	}

	var (
		eventSeq int64
		target   any
		baseHash string
		draft    NodeDraft
		version  int64
	)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		var ok bool
		draft, version, ok = loadNodeDraftAndVersionTx(d, nodeID)
		if !ok {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		hRow := d.One("SELECT id,event_seq,config_json FROM node_config_history WHERE node_id=? AND id=?", nodeID, historyID)
		if hRow == nil {
			fail("NOT_FOUND", "未找到指定的历史配置快照", 404)
		}
		eventSeq = integer(hRow["event_seq"])
		var histCfg M
		if raw := str(hRow["config_json"]); raw != "" {
			if strings.HasPrefix(raw, "enc:") {
				histCfg = mapping(c.Vault.Decrypt(strings.TrimPrefix(raw, "enc:")))
			} else {
				decodeTrusted([]byte(raw), &histCfg)
			}
		}
		secVal := configSectionValue(section, histCfg[section])
		if configSectionEmpty(secVal) {
			fail("INVALID_REQUEST", fmt.Sprintf("快照 #%d 不包含可回滚的 %s 配置片段", eventSeq, section), 422)
		}
		if containsRedactedPlaceholder(secVal) {
			fail("INVALID_REQUEST", fmt.Sprintf("快照 #%d 的 %s 片段包含已脱敏敏感字段，无法直接回滚", eventSeq, section), 422)
		}
		target = secVal

		snap := d.One("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", nodeID)
		if snap == nil || str(snap["config_ciphertext"]) == "" {
			fail("CONFLICT", "节点当前尚未上报完整配置基线，请先刷新节点配置", 409)
		}
		curCfg := mapping(c.Vault.Decrypt(str(snap["config_ciphertext"])))
		baseHash = configSectionsHash(curCfg)
	})

	jobRes := c.SubmitNodeJob(actor, key, NodeJobInput{
		Kind:            "config_change",
		Draft:           draft,
		ExpectedVersion: version,
		ConfigChange: &ConfigChange{
			BaseHash: baseHash,
			Section:  section,
			Content:  target,
		},
	})
	return M{
		"node_id":    nodeID,
		"history_id": historyID,
		"event_seq":  eventSeq,
		"section":    section,
		"job_id":     str(jobRes["job_id"]),
	}
}
