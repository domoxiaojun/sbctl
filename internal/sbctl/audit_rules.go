package sbctl

import (
	"fmt"
	"net/netip"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	trafficAuditPolicyMetaKey     = "traffic-audit-policy"
	trafficAuditNodeAppliedPrefix = "traffic-audit-applied:"
)

type TrafficAuditPolicy struct {
	BlockBitTorrent       bool     `json:"block_bittorrent"`
	BlockSMTP             bool     `json:"block_smtp"`
	BlockPrivateIP        bool     `json:"block_private_ip"`
	BlockSensitivePorts   bool     `json:"block_sensitive_ports"`
	BlockedDomains        []string `json:"blocked_domains"`
	BlockedDomainSuffixes []string `json:"blocked_domain_suffixes"`
	BlockedIPCIDRs        []string `json:"blocked_ip_cidrs"`
	BlockedPorts          []int    `json:"blocked_ports"`
	AlertBlockedThreshold int      `json:"alert_blocked_threshold"`
	UpdatedAt             string   `json:"updated_at,omitempty"`
}

type TrafficAuditPolicyInput struct {
	BlockBitTorrent       *bool    `json:"block_bittorrent,omitempty"`
	BlockSMTP             *bool    `json:"block_smtp,omitempty"`
	BlockPrivateIP        *bool    `json:"block_private_ip,omitempty"`
	BlockSensitivePorts   *bool    `json:"block_sensitive_ports,omitempty"`
	BlockedDomains        []string `json:"blocked_domains,omitempty"`
	BlockedDomainSuffixes []string `json:"blocked_domain_suffixes,omitempty"`
	BlockedIPCIDRs        []string `json:"blocked_ip_cidrs,omitempty"`
	BlockedPorts          []int    `json:"blocked_ports,omitempty"`
	AlertBlockedThreshold *int     `json:"alert_blocked_threshold,omitempty"`
	ApplyScope            string   `json:"apply_scope,omitempty"` // "" | "none" | "all" | "selected"
	NodeIDs               []string `json:"node_ids,omitempty"`
}

type TrafficQuickBlockInput struct {
	Kind   string `json:"kind"`            // "domain" | "domain_suffix" | "ip_cidr" | "port"
	Value  string `json:"value"`           // domain, suffix, ip/cidr, or port string
	Scope  string `json:"scope,omitempty"` // "all" | "node" | "policy_only"
	NodeID string `json:"node_id,omitempty"`
}

type storedAuditNodeApplied struct {
	PolicyHash string   `json:"policy_hash"`
	RuleHashes []string `json:"rule_hashes"`
	AppliedAt  string   `json:"applied_at"`
}

func defaultTrafficAuditPolicy() TrafficAuditPolicy {
	return TrafficAuditPolicy{
		BlockedDomains:        []string{},
		BlockedDomainSuffixes: []string{},
		BlockedIPCIDRs:        []string{},
		BlockedPorts:          []int{},
		AlertBlockedThreshold: 0,
	}
}

func normalizeAuditDomain(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.TrimPrefix(s, ".")
	s = strings.TrimSuffix(s, ".")
	if s == "" || len(s) > 253 || !match(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`, s) || strings.Contains(s, "..") {
		fail("INVALID_REQUEST", fmt.Sprintf("域名格式无效：%s", raw), 422)
	}
	return s
}

func normalizeAuditIPCIDR(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		fail("INVALID_REQUEST", "IP 或 CIDR 不能为空", 422)
	}
	if pfx, err := netip.ParsePrefix(s); err == nil {
		return pfx.Masked().String()
	}
	addr := connectionIP(s)
	if !addr.IsValid() {
		fail("INVALID_REQUEST", fmt.Sprintf("IP 或 CIDR 格式无效：%s", raw), 422)
	}
	bits := 32
	if addr.Is6() {
		bits = 128
	}
	return netip.PrefixFrom(addr, bits).String()
}

func dedupStringsSorted(in []string, maxItems int) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v == "" || seen[v] {
			continue
		}
		seen[v] = true
		out = append(out, v)
		if len(out) > maxItems {
			fail("INVALID_REQUEST", fmt.Sprintf("单类审计封禁条目最多支持 %d 条", maxItems), 422)
		}
	}
	sort.Strings(out)
	return out
}

func dedupPortsSorted(in []int, maxItems int) []int {
	seen := map[int]bool{}
	out := make([]int, 0, len(in))
	for _, p := range in {
		if p < 1 || p > 65535 {
			fail("INVALID_REQUEST", fmt.Sprintf("端口号必须在 1 至 65535 之间：%d", p), 422)
		}
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
		if len(out) > maxItems {
			fail("INVALID_REQUEST", fmt.Sprintf("自定义封禁端口最多支持 %d 个", maxItems), 422)
		}
	}
	sort.Ints(out)
	return out
}

func loadTrafficAuditPolicyTx(d *DB) TrafficAuditPolicy {
	p := defaultTrafficAuditPolicy()
	if raw := str(d.Value("SELECT value FROM meta WHERE key=?", trafficAuditPolicyMetaKey)); raw != "" {
		_ = Attempt(func() { decode([]byte(raw), &p) })
	}
	if p.BlockedDomains == nil {
		p.BlockedDomains = []string{}
	}
	if p.BlockedDomainSuffixes == nil {
		p.BlockedDomainSuffixes = []string{}
	}
	if p.BlockedIPCIDRs == nil {
		p.BlockedIPCIDRs = []string{}
	}
	if p.BlockedPorts == nil {
		p.BlockedPorts = []int{}
	}
	return p
}

// compileTrafficAuditRules produces 100% standard sing-box route.rules (action: "reject")
// with zero non-standard fields so `sing-box check` always validates cleanly.
func compileTrafficAuditRules(p TrafficAuditPolicy) []M {
	rules := []M{}
	if p.BlockBitTorrent {
		rules = append(rules, M{"protocol": []string{"bittorrent"}, "action": "reject"})
	}
	if p.BlockPrivateIP {
		rules = append(rules, M{"ip_is_private": true, "action": "reject"})
	}
	blockedPorts := []int{}
	if p.BlockSMTP {
		blockedPorts = append(blockedPorts, 25, 465, 587)
	}
	if p.BlockSensitivePorts {
		blockedPorts = append(blockedPorts, 22, 23, 135, 139, 445, 1433, 3306, 3389, 5432, 6379)
	}
	blockedPorts = append(blockedPorts, p.BlockedPorts...)
	if len(blockedPorts) > 0 {
		seen := map[int]bool{}
		uniq := make([]int, 0, len(blockedPorts))
		for _, port := range blockedPorts {
			if port >= 1 && port <= 65535 && !seen[port] {
				seen[port] = true
				uniq = append(uniq, port)
			}
		}
		sort.Ints(uniq)
		if len(uniq) > 0 {
			rules = append(rules, M{"port": uniq, "action": "reject"})
		}
	}
	if len(p.BlockedDomains) > 0 {
		rules = append(rules, M{"domain": append([]string(nil), p.BlockedDomains...), "action": "reject"})
	}
	if len(p.BlockedDomainSuffixes) > 0 {
		rules = append(rules, M{"domain_suffix": append([]string(nil), p.BlockedDomainSuffixes...), "action": "reject"})
	}
	if len(p.BlockedIPCIDRs) > 0 {
		rules = append(rules, M{"ip_cidr": append([]string(nil), p.BlockedIPCIDRs...), "action": "reject"})
	}
	return rules
}

func auditPolicyHash(p TrafficAuditPolicy) string {
	return digest(compileTrafficAuditRules(p))
}

func isLeadingInfraRouteRule(rule M) bool {
	if rule == nil {
		return false
	}
	action := str(rule["action"])
	if action == "sniff" || action == "hijack-dns" || action == "resolve" {
		return true
	}
	if str(rule["outbound"]) == "dns-out" {
		return true
	}
	if proto := str(rule["protocol"]); proto == "dns" {
		return true
	}
	if protos, ok := rule["protocol"].([]any); ok && len(protos) == 1 && str(protos[0]) == "dns" {
		return true
	}
	return false
}

// mergeManagedAuditRulesIntoRoute preserves leading sniff/dns rules and all operator custom
// rules while cleanly replacing previously applied sbctl audit rules.
func mergeManagedAuditRulesIntoRoute(route M, prevHashes []string, newManaged []M) (M, []string) {
	next := M{}
	for k, v := range route {
		next[k] = v
	}
	prevSet := map[string]bool{}
	for _, h := range prevHashes {
		prevSet[h] = true
	}
	newHashes := make([]string, 0, len(newManaged))
	newSet := map[string]bool{}
	for _, r := range newManaged {
		h := digest(r)
		newHashes = append(newHashes, h)
		newSet[h] = true
	}

	var existing []any
	if raw, ok := route["rules"].([]any); ok {
		existing = raw
	}
	cleaned := make([]any, 0, len(existing))
	for _, item := range existing {
		rm := mapping(item)
		if rm != nil {
			h := digest(rm)
			if prevSet[h] || newSet[h] {
				continue
			}
		}
		cleaned = append(cleaned, item)
	}

	// Keep leading sniff / hijack-dns / dns-out rules ahead of audit block rules so
	// protocol (bittorrent) and domain sniffing execute before reject matching.
	insertAt := 0
	for insertAt < len(cleaned) {
		rm := mapping(cleaned[insertAt])
		if rm != nil && isLeadingInfraRouteRule(rm) {
			insertAt++
			continue
		}
		break
	}
	merged := make([]any, 0, len(cleaned)+len(newManaged))
	merged = append(merged, cleaned[:insertAt]...)
	for _, r := range newManaged {
		merged = append(merged, r)
	}
	merged = append(merged, cleaned[insertAt:]...)
	next["rules"] = merged
	return next, newHashes
}

func (c *Control) auditPolicyViewTx(d *DB, p TrafficAuditPolicy) M {
	compiled := compileTrafficAuditRules(p)
	pHash := digest(compiled)
	onlineMap := map[string]bool{}
	staleSec := c.Settings.StaleSeconds
	if staleSec <= 0 {
		staleSec = 180
	}
	heartbeatCutoff := time.Now().UTC().Add(-time.Duration(staleSec) * time.Second)
	for _, a := range d.Rows("SELECT node_id,state,last_seen FROM agents") {
		if str(a["state"]) == "online" {
			_ = Attempt(func() {
				if stamp(str(a["last_seen"])).After(heartbeatCutoff) {
					onlineMap[str(a["node_id"])] = true
				}
			})
		}
	}
	nodes := []M{}
	for _, n := range d.Rows("SELECT id,name,enabled FROM nodes WHERE enabled=1 ORDER BY name,id") {
		nid := str(n["id"])
		snap := d.One("SELECT semantic_hash,config_ciphertext FROM node_config_snapshots WHERE node_id=?", nid)
		hasSnap := snap != nil && str(snap["config_ciphertext"]) != ""
		var applied storedAuditNodeApplied
		if raw := str(d.Value("SELECT value FROM meta WHERE key=?", trafficAuditNodeAppliedPrefix+nid)); raw != "" {
			_ = Attempt(func() { decode([]byte(raw), &applied) })
		}
		pending := integer(d.Value("SELECT count(*) FROM node_jobs WHERE node_id=? AND kind='config_change' AND state IN ('queued','running')", nid)) > 0
		syncState := "outdated"
		if pending {
			syncState = "pending"
		} else if !hasSnap {
			syncState = "no_snapshot"
		} else if len(compiled) == 0 && len(applied.RuleHashes) == 0 {
			syncState = "synced"
		} else if applied.PolicyHash == pHash && applied.AppliedAt != "" {
			syncState = "synced"
		}
		var appliedAt any
		if applied.AppliedAt != "" {
			appliedAt = applied.AppliedAt
		}
		nodes = append(nodes, M{
			"node_id":      nid,
			"node_name":    str(n["name"]),
			"online":       onlineMap[nid],
			"has_snapshot": hasSnap,
			"sync_state":   syncState,
			"applied_at":   appliedAt,
		})
	}
	return M{
		"policy":              p,
		"managed_rules_count": len(compiled),
		"policy_hash":         pHash,
		"nodes":               nodes,
	}
}

func (c *Control) TrafficAuditPolicyView() M {
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		out = c.auditPolicyViewTx(d, loadTrafficAuditPolicyTx(d))
	})
	return out
}

func (c *Control) applyTrafficAuditPolicyToNodes(actor string, p TrafficAuditPolicy, targetNodeIDs []string) []M {
	compiled := compileTrafficAuditRules(p)
	pHash := digest(compiled)
	submitted := []M{}

	type nodeApplySpec struct {
		nodeID     string
		nodeName   string
		draft      NodeDraft
		version    int64
		baseHash   string
		nextRoute  M
		ruleHashes []string
	}
	specs := []nodeApplySpec{}

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		for _, nid := range targetNodeIDs {
			n := d.One("SELECT n.*,COALESCE(m.version,0) AS config_version,m.binding_json FROM nodes n LEFT JOIN node_management m ON n.id=m.node_id WHERE n.id=? AND n.enabled=1", nid)
			if n == nil {
				submitted = append(submitted, M{"node_id": nid, "job_id": "", "status": "skipped", "message": "节点不存在或已停用"})
				continue
			}
			snap := d.One("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", nid)
			if snap == nil || str(snap["config_ciphertext"]) == "" {
				submitted = append(submitted, M{"node_id": nid, "job_id": "", "status": "skipped", "message": "尚无节点配置快照，请先同步一次节点配置"})
				continue
			}
			var cfg M
			if err := Attempt(func() { cfg = mapping(c.Vault.Decrypt(str(snap["config_ciphertext"]))) }); err != nil || cfg == nil {
				submitted = append(submitted, M{"node_id": nid, "job_id": "", "status": "skipped", "message": "无法解密节点配置快照"})
				continue
			}
			sections := M{}
			for _, secName := range configSections {
				sections[secName] = mapping(cfg[secName])
			}
			baseHash := digest(sections)
			if !hashRE.MatchString(baseHash) {
				submitted = append(submitted, M{"node_id": nid, "job_id": "", "status": "skipped", "message": "节点配置摘要无效"})
				continue
			}
			routeSec := mapping(sections["route"])
			if routeSec == nil {
				routeSec = M{}
			}
			var prev storedAuditNodeApplied
			if raw := str(d.Value("SELECT value FROM meta WHERE key=?", trafficAuditNodeAppliedPrefix+nid)); raw != "" {
				_ = Attempt(func() { decode([]byte(raw), &prev) })
			}
			nextRoute, newHashes := mergeManagedAuditRulesIntoRoute(routeSec, prev.RuleHashes, compiled)
			binding := M{}
			if n["binding_json"] != nil {
				binding = object([]byte(str(n["binding_json"])))
			}
			gRow := d.One("SELECT g.id,g.name FROM groups g JOIN group_nodes gn ON gn.group_id=g.id WHERE gn.node_id=? ORDER BY g.id LIMIT 1", nid)
			gid, gname := "", ""
			if gRow != nil {
				gid, gname = str(gRow["id"]), str(gRow["name"])
			}
			subMode := str(n["subscription_address_mode"])
			if subMode == "" {
				subMode = "dual_stack"
			}
			draft := NodeDraft{
				ID:                      nid,
				Name:                    str(n["name"]),
				Region:                  str(n["region"]),
				Location:                str(n["location"]),
				GroupID:                 gid,
				GroupName:               gname,
				Connection:              parseConnection(object([]byte(str(n["connection_json"])))),
				Container:               str(binding["container"]),
				ConfigDir:               str(binding["config_dir"]),
				PublicHost:              str(n["public_host"]),
				PublicIPv4:              str(n["public_ipv4"]),
				PublicIPv6:              str(n["public_ipv6"]),
				SubscriptionAddressMode: subMode,
			}
			if draft.ConfigDir == "" {
				draft.ConfigDir = "/etc/sing-box"
			}
			specs = append(specs, nodeApplySpec{
				nodeID:     nid,
				nodeName:   str(n["name"]),
				draft:      draft,
				version:    integer(n["config_version"]),
				baseHash:   baseHash,
				nextRoute:  nextRoute,
				ruleHashes: newHashes,
			})
		}
	})

	for _, sp := range specs {
		var jobRes M
		err := Attempt(func() {
			jobKey := "audit-policy-" + identifier("job")
			jobRes = c.SubmitNodeJob(actor, jobKey, NodeJobInput{
				Kind:            "config_change",
				Draft:           sp.draft,
				ExpectedVersion: sp.version,
				ConfigChange: &ConfigChange{
					BaseHash: sp.baseHash,
					Section:  "route",
					Content:  sp.nextRoute,
				},
			})
		})
		if err != nil {
			submitted = append(submitted, M{
				"node_id": sp.nodeID,
				"job_id":  "",
				"status":  "failed",
				"message": PublicFault(err).Message,
			})
			continue
		}
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			rec := storedAuditNodeApplied{
				PolicyHash: pHash,
				RuleHashes: sp.ruleHashes,
				AppliedAt:  now(),
			}
			putMeta(d, trafficAuditNodeAppliedPrefix+sp.nodeID, string(canonical(rec)))
		})
		submitted = append(submitted, M{
			"node_id": sp.nodeID,
			"job_id":  str(jobRes["job_id"]),
			"status":  "queued",
			"message": fmt.Sprintf("已提交路由封禁规则热更新至节点 %s", sp.nodeName),
		})
	}
	return submitted
}

func (c *Control) SaveTrafficAuditPolicy(actor, key string, in TrafficAuditPolicyInput) M {
	if key != "" {
		validIdentity(key)
	}
	var saved TrafficAuditPolicy
	var targetNodes []string
	var replayed M
	path := "/settings/audit-policy"

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if key != "" {
			if replayed = c.replay(d, actor, key, path, in); replayed != nil {
				return
			}
		}
		p := loadTrafficAuditPolicyTx(d)
		if in.BlockBitTorrent != nil {
			p.BlockBitTorrent = *in.BlockBitTorrent
		}
		if in.BlockSMTP != nil {
			p.BlockSMTP = *in.BlockSMTP
		}
		if in.BlockPrivateIP != nil {
			p.BlockPrivateIP = *in.BlockPrivateIP
		}
		if in.BlockSensitivePorts != nil {
			p.BlockSensitivePorts = *in.BlockSensitivePorts
		}
		if in.BlockedDomains != nil {
			norm := make([]string, 0, len(in.BlockedDomains))
			for _, v := range in.BlockedDomains {
				if strings.TrimSpace(v) != "" {
					norm = append(norm, normalizeAuditDomain(v))
				}
			}
			p.BlockedDomains = dedupStringsSorted(norm, 200)
		}
		if in.BlockedDomainSuffixes != nil {
			norm := make([]string, 0, len(in.BlockedDomainSuffixes))
			for _, v := range in.BlockedDomainSuffixes {
				if strings.TrimSpace(v) != "" {
					norm = append(norm, normalizeAuditDomain(v))
				}
			}
			p.BlockedDomainSuffixes = dedupStringsSorted(norm, 200)
		}
		if in.BlockedIPCIDRs != nil {
			norm := make([]string, 0, len(in.BlockedIPCIDRs))
			for _, v := range in.BlockedIPCIDRs {
				if strings.TrimSpace(v) != "" {
					norm = append(norm, normalizeAuditIPCIDR(v))
				}
			}
			p.BlockedIPCIDRs = dedupStringsSorted(norm, 200)
		}
		if in.BlockedPorts != nil {
			p.BlockedPorts = dedupPortsSorted(in.BlockedPorts, 100)
		}
		if in.AlertBlockedThreshold != nil {
			th := *in.AlertBlockedThreshold
			if th < 0 || th > 100000 {
				fail("INVALID_REQUEST", "违规拦截告警阈值须为 0 或 1 至 100000", 422)
			}
			p.AlertBlockedThreshold = th
		}
		p.UpdatedAt = now()
		putMeta(d, trafficAuditPolicyMetaKey, string(canonical(p)))
		audit(d, actor, "update_audit_policy", "controller", fmt.Sprintf("更新全局流量审计封禁策略（共 %d 条路由规则，scope=%s）", len(compileTrafficAuditRules(p)), in.ApplyScope))
		saved = p

		switch strings.TrimSpace(in.ApplyScope) {
		case "all":
			for _, r := range d.Rows("SELECT id FROM nodes WHERE enabled=1 ORDER BY id") {
				targetNodes = append(targetNodes, str(r["id"]))
			}
		case "selected":
			for _, nid := range in.NodeIDs {
				nid = strings.TrimSpace(nid)
				if nid != "" && !slices.Contains(targetNodes, nid) {
					targetNodes = append(targetNodes, nid)
				}
			}
		}
	})
	if replayed != nil {
		return replayed
	}

	submitted := []M{}
	if len(targetNodes) > 0 {
		submitted = c.applyTrafficAuditPolicyToNodes(actor, saved, targetNodes)
	}

	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		out = c.auditPolicyViewTx(d, saved)
		out["submitted_jobs"] = submitted
		if key != "" {
			c.remember(d, actor, key, path, in, out, 200, false)
		}
	})
	return out
}

func (c *Control) QuickBlockTrafficTarget(actor, key string, in TrafficQuickBlockInput) M {
	if key != "" {
		validIdentity(key)
	}
	kind := strings.TrimSpace(in.Kind)
	if !contains([]string{"domain", "domain_suffix", "ip_cidr", "port"}, kind) {
		fail("INVALID_REQUEST", "封禁目标类型仅支持 domain、domain_suffix、ip_cidr 或 port", 422)
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "all"
	}
	if !contains([]string{"all", "node", "policy_only"}, scope) {
		fail("INVALID_REQUEST", "下发范围仅支持 all、node 或 policy_only", 422)
	}
	if scope == "node" && strings.TrimSpace(in.NodeID) == "" {
		fail("INVALID_REQUEST", "指定单节点下发时必须提供 node_id", 422)
	}

	var normVal string
	var portVal int
	switch kind {
	case "domain", "domain_suffix":
		normVal = normalizeAuditDomain(in.Value)
	case "ip_cidr":
		normVal = normalizeAuditIPCIDR(in.Value)
	case "port":
		p, err := strconv.Atoi(strings.TrimSpace(in.Value))
		if err != nil || p < 1 || p > 65535 {
			fail("INVALID_REQUEST", "封禁端口号无效（须为 1 至 65535）", 422)
		}
		portVal = p
		normVal = strconv.Itoa(p)
	}

	var saved TrafficAuditPolicy
	var targetNodes []string
	var replayed M
	path := "/traffic/connections/block"

	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if key != "" {
			if replayed = c.replay(d, actor, key, path, in); replayed != nil {
				return
			}
		}
		p := loadTrafficAuditPolicyTx(d)
		switch kind {
		case "domain":
			p.BlockedDomains = dedupStringsSorted(append(p.BlockedDomains, normVal), 200)
		case "domain_suffix":
			p.BlockedDomainSuffixes = dedupStringsSorted(append(p.BlockedDomainSuffixes, normVal), 200)
		case "ip_cidr":
			p.BlockedIPCIDRs = dedupStringsSorted(append(p.BlockedIPCIDRs, normVal), 200)
		case "port":
			p.BlockedPorts = dedupPortsSorted(append(p.BlockedPorts, portVal), 100)
		}
		p.UpdatedAt = now()
		putMeta(d, trafficAuditPolicyMetaKey, string(canonical(p)))
		audit(d, actor, "quick_block_traffic", "controller", fmt.Sprintf("流量审查一键封禁 %s=%s（scope=%s）", kind, normVal, scope))
		saved = p

		switch scope {
		case "all":
			for _, r := range d.Rows("SELECT id FROM nodes WHERE enabled=1 ORDER BY id") {
				targetNodes = append(targetNodes, str(r["id"]))
			}
		case "node":
			targetNodes = []string{strings.TrimSpace(in.NodeID)}
		}
	})
	if replayed != nil {
		return replayed
	}

	submitted := []M{}
	if len(targetNodes) > 0 {
		submitted = c.applyTrafficAuditPolicyToNodes(actor, saved, targetNodes)
	}

	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		out = c.auditPolicyViewTx(d, saved)
		out["blocked_kind"] = kind
		out["blocked_value"] = normVal
		out["submitted_jobs"] = submitted
		if key != "" {
			c.remember(d, actor, key, path, in, out, 200, false)
		}
	})
	return out
}

// checkAuditViolationAlerts inspects recent blocked connection spikes when AlertBlockedThreshold > 0.
func (w *Worker) checkAuditViolationAlerts() {
	_ = Attempt(func() {
		if !exists(w.Control.Settings.ControlDB) || !exists(w.Control.Settings.TrafficDB) {
			return
		}
		var threshold int
		transaction(w.Control.Settings.ControlDB, false, func(d *DB) {
			threshold = loadTrafficAuditPolicyTx(d).AlertBlockedThreshold
		})
		if threshold <= 0 {
			transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=? AND state<>'resolved'", "audit-policy:blocked-spike")
			})
			return
		}
		since := time.Now().UTC().Add(-time.Hour).Format(time.RFC3339Nano)
		var blockedCount int64
		var topTargets []string
		readTrafficDB(w.Control.Settings.TrafficDB, func(d *DB) {
			blockedCount = integer(d.Value("SELECT count(*) FROM connections WHERE started_at>=? AND (outbound_type IN ('block','reject') OR outbound IN ('block','reject'))", since))
			if blockedCount >= int64(threshold) {
				rows := d.Rows("SELECT COALESCE(NULLIF(domain,''), NULLIF(destination_ip,''), destination) AS tgt, count(*) AS cnt FROM connections WHERE started_at>=? AND (outbound_type IN ('block','reject') OR outbound IN ('block','reject')) GROUP BY tgt ORDER BY cnt DESC LIMIT 3", since)
				for _, r := range rows {
					if t := str(r["tgt"]); t != "" {
						topTargets = append(topTargets, fmt.Sprintf("%s(%d次)", t, integer(r["cnt"])))
					}
				}
			}
		})
		transaction(w.Control.Settings.ControlDB, true, func(d *DB) {
			if blockedCount >= int64(threshold) {
				detail := fmt.Sprintf("过去 1 小时命中拦截规则 %d 次（阈值 %d 次）", blockedCount, threshold)
				if len(topTargets) > 0 {
					detail += "，高频目标：" + strings.Join(topTargets, "、")
				}
				alert(d, "audit-policy:blocked-spike", "流量审查拦截连接异常激增", detail, "medium", nil)
			} else {
				d.Exec("UPDATE alerts SET state='resolved' WHERE dedupe_key=? AND state<>'resolved'", "audit-policy:blocked-spike")
			}
		})
	})
}
