package sbctl

import (
	"fmt"
	"strings"
)

const maxNodeConfigHistory = 20

var sensitiveConfigKeys = map[string]bool{
	"password":       true,
	"uuid":           true,
	"private_key":    true,
	"secret":         true,
	"secret_key":     true,
	"token":          true,
	"auth":           true,
	"auth_str":       true,
	"pre_shared_key": true,
	"key":            true,
	"short_id":       true,
	"obfs_password":  true,
}

func sanitizeConfigValue(key string, v any) any {
	lower := strings.ToLower(strings.TrimSpace(key))
	if sensitiveConfigKeys[lower] {
		switch s := v.(type) {
		case string:
			if s == "" {
				return ""
			}
			return "••••••"
		case []any:
			if len(s) == 0 {
				return []any{}
			}
			out := make([]any, len(s))
			for i := range s {
				out[i] = "••••••"
			}
			return out
		}
	}
	switch typed := v.(type) {
	case map[string]any:
		out := make(M, len(typed))
		for k, child := range typed {
			out[k] = sanitizeConfigValue(k, child)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = sanitizeConfigValue("", item)
		}
		return out
	default:
		return v
	}
}

func sanitizeNodeConfig(cfg M) M {
	if cfg == nil {
		return M{}
	}
	sanitized, _ := sanitizeConfigValue("", cfg).(M)
	if sanitized == nil {
		return M{}
	}
	return sanitized
}

func recordNodeConfigHistory(d *DB, nodeID string, eventSeq int64, semanticHash, source, state, summary string, rawConfig M) {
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
	sanitized := sanitizeNodeConfig(rawConfig)
	d.Exec(
		"INSERT INTO node_config_history(node_id,event_seq,semantic_hash,source,state,summary,config_json,created_at) VALUES (?,?,?,?,?,?,?,?)",
		nodeID, eventSeq, semanticHash, source, state, summary, string(canonical(sanitized)), now(),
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
				cfg = object([]byte(raw))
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
