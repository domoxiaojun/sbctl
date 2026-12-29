package sbctl

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

func (c *Control) Register(v M) {
	id := str(v["id"])
	validIdentity(id)
	link := parseConnection(v["connection"])
	eps := decodeEndpoints(v["endpoints"])
	if !hashRE.MatchString(str(v["template_hash"])) || !match(`^sha256:[a-f0-9]{64}$`, str(v["image_digest"])) {
		fail("NODE_BUILD", "模板或镜像摘要无效")
	}
	g := str(v["group_id"])
	if g == "" {
		g = "grp_pilot"
	}
	validIdentity(g)
	gn := str(v["group_name"])
	if gn == "" {
		gn = "试点"
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if d.One("SELECT 1 FROM nodes WHERE id=?", id) != nil {
			fail("NODE_EXISTS", "节点已登记，拒绝覆盖")
		}
		if d.One("SELECT 1 FROM nodes WHERE management_address=?", link.Address) != nil {
			fail("NODE_EXISTS", "该管理地址已绑定其他节点", 409)
		}
		publicHost := str(v["public_host"])
		if publicHost == "" && len(eps) > 0 {
			publicHost = eps[0].Server
		}
		d.Exec("INSERT INTO nodes(id,name,region,location,management_address,public_host,connection_json,endpoints_json,template_hash,image_digest,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?)", id, str(v["name"]), str(v["region"]), str(v["location"]), link.Address, publicHost, string(canonical(link)), string(canonical(eps)), v["template_hash"], v["image_digest"], now())
		d.Exec("INSERT OR IGNORE INTO groups VALUES (?,?)", g, gn)
		d.Exec("INSERT INTO group_nodes VALUES (?,?)", g, id)
	})
	c.hub().invalidateAgentAuth(id)
	NewWorker(c, nil).ExportInventory()
}
func (c *Control) Doctor() M {
	r := M{"language": "go", "version": Version}
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		counts := M{}
		for _, t := range []string{"nodes", "users", "operations"} {
			counts[t] = d.Value("SELECT count(*) FROM " + t)
		}
		r["counts"] = counts
		r["alert_webhook"] = d.One("SELECT count(*) AS pending, count(NULLIF(last_error,'')) AS retrying, min(occurred_at) AS oldest_event_unix FROM alert_webhook_events")
		r["sqlite"] = d.Value("SELECT sqlite_version()")
		r["journal"] = d.Value("PRAGMA journal_mode")
	})
	return r
}

func (c *Control) Readiness() (bool, M) {
	checks := M{}
	ready := true
	if err := Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			requireControllerDB(d, "control")
		})
	}); err != nil {
		ready = false
		checks["control_db"] = "error:" + PublicFault(err).Code
	} else {
		checks["control_db"] = "ok"
	}
	if err := Attempt(func() {
		transaction(c.Settings.TrafficDB, false, func(d *DB) {
			requireControllerDB(d, "traffic")
		})
	}); err != nil {
		ready = false
		checks["traffic_db"] = "error:" + PublicFault(err).Code
	} else {
		checks["traffic_db"] = "ok"
	}
	running, alive, lastBeat, uptimeSecs := c.hub().workerStatus()
	if running && !alive {
		ready = false
		checks["worker"] = "stale"
	} else if running {
		checks["worker"] = "ok"
	} else {
		checks["worker"] = "disabled"
	}
	status := "ready"
	if !ready {
		status = "degraded"
	}
	out := M{
		"status":         status,
		"version":        Version,
		"uptime_seconds": uptimeSecs,
		"worker_alive":   alive,
		"checks":         checks,
	}
	if lastBeat != "" {
		out["worker_last_beat"] = lastBeat
	}
	return ready, out
}

func fileSizeBytes(path string) int64 {
	if path == "" {
		return 0
	}
	var total int64
	for _, p := range []string{path, path + "-wal"} {
		if st, err := os.Stat(p); err == nil {
			total += st.Size()
		}
	}
	return total
}

func (c *Control) SystemHealth() M {
	doc := c.Doctor()
	running, alive, lastBeat, uptimeSecs := c.hub().workerStatus()
	var totalNodes, onlineAgents, offlineAgents, openAlerts, mismatches int64
	cutoff := time.Now().Add(-agentHeartbeatTimeoutSecs * time.Second)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		nodes := d.Rows("SELECT n.id,n.management_address,COALESCE(a.state,'') AS agent_raw_state,a.last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id")
		totalNodes = int64(len(nodes))
		for _, n := range nodes {
			if !c.Settings.allowsAgentPeer(str(n["management_address"])) {
				mismatches++
			}
			if str(n["agent_raw_state"]) == "" {
				continue
			}
			online := false
			if str(n["last_seen"]) != "" {
				_ = Attempt(func() { online = !stamp(str(n["last_seen"])).Before(cutoff) })
			}
			if online {
				onlineAgents++
			} else {
				offlineAgents++
			}
		}
		openAlerts = integer(d.Value("SELECT count(*) FROM alerts WHERE state='open'"))
	})
	wh := mapping(doc["alert_webhook"])
	configured := strings.TrimSpace(c.Settings.AlertWebhookURL) != ""
	_ = Attempt(func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			cfg, _ := c.effectiveAlertWebhookConfig(d)
			configured = cfg.Enabled && strings.TrimSpace(cfg.URL) != ""
		})
	})
	wh["configured"] = configured
	backups := listControllerBackups(c.Settings.backupDir(), c.Vault)
	out := M{
		"version":        Version,
		"sqlite":         str(doc["sqlite"]),
		"journal":        str(doc["journal"]),
		"uptime_seconds": uptimeSecs,
		"worker_running": running,
		"access_policy":  M{"separate_listener": c.Settings.AgentListen != "", "secure_cookie": c.Settings.SecureCookie, "allowed_ranges": len(c.Settings.AgentAllowedCIDRs), "trusted_proxies": len(c.Settings.TrustedProxies), "address_mismatches": mismatches},
		"worker_alive":   alive,
		"counts":         doc["counts"],
		"storage": M{
			"control_db_bytes": fileSizeBytes(c.Settings.ControlDB),
			"traffic_db_bytes": fileSizeBytes(c.Settings.TrafficDB),
		},
		"agents": M{
			"total":        totalNodes,
			"online":       onlineAgents,
			"offline":      offlineAgents,
			"unregistered": max(int64(0), totalNodes-onlineAgents-offlineAgents),
		},
		"open_alerts":   openAlerts,
		"alert_webhook": wh,
		"backup_dir":    c.Settings.backupDir(),
		"backups":       backups,
		"operational":   c.operationalHealth(time.Now()),
	}
	if lastBeat != "" {
		out["worker_last_beat"] = lastBeat
	}
	return out
}

func (c *Control) TriggerBackup(actor, key string) M {
	path := "/system/backup"
	reqBody := M{"action": "backup"}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, reqBody)
		})
		if out != nil {
			return
		}
		dir := controllerBackup(c.Settings, c.Settings.backupDir(), 14)
		backups := listControllerBackups(c.Settings.backupDir(), c.Vault)
		out = M{
			"directory":  dir,
			"created_at": now(),
			"backups":    backups,
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, reqBody); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, reqBody, out, 201, false)
			audit(d, actor, "controller_backup", "controller", "在控制台创建主控一致性备份 "+filepath.Base(dir))
		})
	})
	return out
}
