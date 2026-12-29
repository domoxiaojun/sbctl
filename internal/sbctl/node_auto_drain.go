package sbctl

import (
	"encoding/json"
	"math/big"
	"time"
)

// Store one proof alongside the pause, not a growing history. A lower
// partial reading can result from a missing export or an interface change;
// it is not evidence of a new billing cycle or a larger quota.
type autoDrainEvidence struct {
	Cycle  string `json:"cycle"`
	Policy string `json:"policy"`
	Used   string `json:"used"`
}

func drainEvidence(view M) autoDrainEvidence {
	return autoDrainEvidence{
		Cycle:  str(view["cycle_from"]),
		Policy: digest(pick(view, "cycle_timezone", "reset_day", "source", "accounting_mode")),
		Used:   str(view["used_bytes"]),
	}
}

func belowDrainLimit(used, quota *big.Int, pct int64) bool {
	return pct == 0 || quota.Sign() == 0 || new(big.Int).Mul(used, big.NewInt(100)).Cmp(new(big.Int).Mul(quota, big.NewInt(pct))) < 0
}

func canResumeBilling(view M, evidence string) bool {
	pct := integer(view["auto_drain_percent"])
	quota := bytesInt(view["quota_bytes"])
	// Explicitly removing either control is an operator decision, not a measurement.
	if pct == 0 || quota.Sign() == 0 {
		return true
	}
	if (view["completeness"] != "complete" && view["completeness"] != "partial") || !belowDrainLimit(bytesInt(view["used_bytes"]), quota, pct) {
		return false
	}
	var prior autoDrainEvidence
	if json.Unmarshal([]byte(evidence), &prior) != nil {
		return false // A legacy pause can still be released manually.
	}
	current := drainEvidence(view)
	previous, err := time.Parse(time.DateOnly, prior.Cycle)
	used, ok := new(big.Int).SetString(prior.Used, 10)
	if err != nil || !ok || used.Sign() <= 0 || prior.Policy != current.Policy {
		return false
	}
	return current.Cycle > previous.Format(time.DateOnly) ||
		(current.Cycle == prior.Cycle && belowDrainLimit(used, quota, pct))
}

func drainConfig(d *DB, id string) NodeBilling {
	return nodeBillingFromRow(d.One("SELECT * FROM node_billing WHERE node_id=?", id))
}

func billingWindowCurrent(view M, cfg NodeBilling) bool {
	loc, err := time.LoadLocation(cfg.CycleTimezone)
	if err != nil {
		return false
	}
	start, _ := billingCycleWindowIn(time.Now(), cfg.ResetDay, loc)
	return start.Format(time.DateOnly) == view["cycle_from"]
}

func autoDrainNode(c *Control, id, reason string) {
	var cfg NodeBilling
	transaction(c.Settings.ControlDB, false, func(d *DB) { cfg = drainConfig(d, id) })
	if cfg.AutoDrainPercent < 50 || cfg.autoDrained {
		return
	}
	view := computeNodeBillingView(c.Settings, id, cfg, time.Now())
	quotaPre := bytesInt(view["quota_bytes"])
	usedPre := bytesInt(view["used_bytes"])
	if belowDrainLimit(usedPre, quotaPre, int64(cfg.AutoDrainPercent)) {
		return
	}
	var affected []string
	drained := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		n := d.One("SELECT name,revision,enabled FROM nodes WHERE id=?", id)
		if n == nil || integer(n["enabled"]) == 0 || hasMutatingNodeJob(d, id) || drainConfig(d, id) != cfg || !billingWindowCurrent(view, cfg) {
			return
		}
		putMeta(d, "auto-drain:"+id, string(canonical(drainEvidence(view))))
		affected, _ = drainNodeCredentials(d, id, str(n["name"]), integer(n["revision"]))
		d.Exec("UPDATE node_billing SET auto_drained=1,updated_at=? WHERE node_id=?", now(), id)
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,1,'{}') ON CONFLICT(node_id) DO UPDATE SET version=node_management.version+1", id)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=?", "telemetry:"+id)
		alert(d, "auto-drain:"+id, "节点流量触发自动熔断", reason, "high", id)
		audit(d, "system", "auto_drain_node", id, reason)
		drained = true
	})
	if drained {
		c.hub().invalidateAgentAuth(id)
		c.refreshAffectedUsers(affected)
		NewWorker(c, nil).ExportInventory()
	}
}

func autoResumeDrainedNode(c *Control, id, reason string) {
	var cfg NodeBilling
	transaction(c.Settings.ControlDB, false, func(d *DB) { cfg = drainConfig(d, id) })
	if !cfg.autoDrained {
		return
	}
	// Read telemetry outside the control write transaction; bind the decision
	// to the same policy, cycle and atomic pause evidence before reissuing.
	view := computeNodeBillingView(c.Settings, id, cfg, time.Now())
	var affected []string
	resumed := false
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		n := d.One("SELECT enabled FROM nodes WHERE id=?", id)
		if n == nil || integer(n["enabled"]) != 0 || hasMutatingNodeJob(d, id) || drainConfig(d, id) != cfg || !billingWindowCurrent(view, cfg) {
			return
		}
		if !canResumeBilling(view, str(d.Value("SELECT value FROM meta WHERE key=?", "auto-drain:"+id))) {
			return
		}
		if str(d.Value("SELECT state FROM node_config_snapshots WHERE node_id=?", id)) == "conflict" {
			return
		}
		d.Exec("UPDATE nodes SET enabled=1 WHERE id=?", id)
		d.Exec("UPDATE node_billing SET auto_drained=0,updated_at=? WHERE node_id=?", now(), id)
		d.Exec("DELETE FROM meta WHERE key=?", "auto-drain:"+id)
		d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key IN (?,?)", "billing:"+id, "auto-drain:"+id)
		d.Exec("INSERT INTO node_management(node_id,version,binding_json) VALUES (?,1,'{}') ON CONFLICT(node_id) DO UPDATE SET version=node_management.version+1", id)
		affected, _ = reconcileNodeUsers(d, c, "system", id, reason)
		audit(d, "system", "auto_resume_node", id, reason)
		resumed = true
	})
	if resumed {
		c.hub().invalidateAgentAuth(id)
		c.refreshAffectedUsers(affected)
		NewWorker(c, nil).ExportInventory()
	}
}
