package sbctl

import (
	"fmt"
	"strings"
)

const maxNodeConfigHistory = 20

var sensitiveConfigKeys = map[string]bool{
	"password":        true,
	"passwd":          true,
	"uuid":            true,
	"private_key":     true,
	"secret":          true,
	"secret_key":      true,
	"token":           true,
	"auth":            true,
	"auth_str":        true,
	"auth_key":        true,
	"hmac_key":        true,
	"api_key":         true,
	"api_token":       true,
	"access_key":      true,
	"pre_shared_key":  true,
	"preshared_key":   true,
	"shared_key":      true,
	"certificate_key": true,
	"tls_key":         true,
	"encryption_key":  true,
	"signing_key":     true,
	"key":             true,
	"short_id":        true,
	"short_ids":       true,
	"obfs_password":   true,
	"server_password": true,
}

var safeConfigKeyAllowlist = map[string]bool{
	"public_key":        true,
	"server_public_key": true,
	"key_path":          true,
	"key_file":          true,
	"key_id":            true,
	"key_type":          true,
	"key_usage":         true,
	"key_exchange":      true,
	"auth_type":         true,
	"auth_method":       true,
	"short_id_length":   true,
}

func isSensitiveConfigKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" || safeConfigKeyAllowlist[lower] {
		return false
	}
	if sensitiveConfigKeys[lower] {
		return true
	}
	for _, suffix := range []string{"_password", "_passwd", "_secret", "_token", "_private_key", "_auth_key", "_api_key", "_hmac_key", "_preshared_key", "_pre_shared_key", "_shared_key", "_encryption_key", "_signing_key", "_access_key", "_secret_key", "_tls_key", "_certificate_key", "_key"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	for _, sub := range []string{"secret", "password", "passwd", "private_key", "api_token", "access_key_secret"} {
		if strings.Contains(lower, sub) {
			return true
		}
	}
	return false
}

func sanitizeConfigValue(key string, v any) any {
	if isSensitiveConfigKey(key) {
		switch s := v.(type) {
		case string:
			if s == "" {
				return ""
			}
			return "••••••"
		case []string:
			if len(s) == 0 {
				return []string{}
			}
			out := make([]string, len(s))
			for i := range s {
				out[i] = "••••••"
			}
			return out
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
	sanitized := sanitizeNodeConfig(rawConfig)
	stored := string(canonical(sanitized))
	if vault != nil {
		stored = "enc:" + vault.Encrypt(sanitized)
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
