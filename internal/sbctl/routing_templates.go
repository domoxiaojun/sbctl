package sbctl

import (
	"fmt"
	"sbctl/internal/routing"
	"strings"
)

const (
	routingTemplatesMetaKey        = routing.TemplatesMetaKey
	routingTemplateHistoryMetaKey  = routing.TemplateHistoryMetaKey
	routingNodeBindingsMetaKey     = routing.NodeBindingsMetaKey
	routingNodeAppliedMetaPrefix   = routing.NodeAppliedMetaPrefix
	maxRoutingTemplates            = routing.MaxTemplates
	maxRoutingTemplateHistoryPerID = routing.MaxTemplateHistoryPerID
	maxRoutingRulesPerTemplate     = routing.MaxRulesPerTemplate
	maxRoutingRuleSetsPerTemplate  = routing.MaxRuleSetsPerTemplate
	maxRoutingCustomRulesPerNode   = routing.MaxCustomRulesPerNode
)

type RoutingTemplateRevision = routing.TemplateRevision
type RoutingRuleSet = routing.RuleSet
type RoutingTemplateRule = routing.TemplateRule
type RoutingTemplate = routing.Template
type NodeRoutingBinding = routing.NodeBinding
type NodeRoutingBindingInput = routing.NodeBindingInput
type RoutingSyncInput = routing.SyncInput
type storedRoutingNodeApplied = routing.StoredNodeApplied
type RoutingRuleSetCatalogItem = routing.RuleSetCatalogItem
type compiledNodeRouting = routing.CompiledPlan

var builtinRuleSetCatalog = routing.BuiltinRuleSetCatalog()

func defaultRoutingTemplates() []RoutingTemplate { return routing.DefaultTemplates() }
func loadRoutingTemplateHistory(d *DB) map[string][]RoutingTemplateRevision {
	return routing.LoadHistory(d)
}
func saveRoutingTemplateHistory(d *DB, hist map[string][]RoutingTemplateRevision) {
	routing.SaveHistory(d, hist)
}
func recordRoutingTemplateRevision(d *DB, tpl RoutingTemplate, actor, note string) {
	routing.RecordRevision(d, tpl, actor, note)
}
func loadRoutingTemplates(d *DB) []RoutingTemplate       { return routing.LoadTemplates(d) }
func saveRoutingTemplates(d *DB, list []RoutingTemplate) { routing.SaveTemplates(d, list) }
func loadNodeRoutingBindings(d *DB) map[string]NodeRoutingBinding {
	return routing.LoadNodeBindings(d)
}
func saveNodeRoutingBindings(d *DB, bindings map[string]NodeRoutingBinding) {
	routing.SaveNodeBindings(d, bindings)
}
func loadRoutingNodeApplied(d *DB, nodeID string) *storedRoutingNodeApplied {
	return routing.LoadNodeApplied(d, nodeID)
}
func saveRoutingNodeApplied(d *DB, nodeID string, applied storedRoutingNodeApplied) {
	routing.SaveNodeApplied(d, nodeID, applied)
}
func normalizeRoutingRuleSet(rs RoutingRuleSet) RoutingRuleSet {
	return routing.NormalizeRuleSet(rs)
}
func normalizeRoutingRule(r RoutingTemplateRule, idx int) RoutingTemplateRule {
	return routing.NormalizeRule(r, idx)
}
func normalizeRoutingTemplate(in RoutingTemplate) RoutingTemplate {
	return routing.NormalizeTemplate(in)
}
func resolveOutboundSlot(raw string, outboundMap map[string]string) string {
	return routing.ResolveOutboundSlot(raw, outboundMap)
}
func compileRoutingRuleToSingBox(r RoutingTemplateRule, outboundMap map[string]string) M {
	return routing.CompileRuleToSingBox(r, outboundMap)
}
func compileRoutingRuleSetToSingBox(rs RoutingRuleSet) M {
	return routing.CompileRuleSetToSingBox(rs)
}
func compileNodeRoutingPlan(templates []RoutingTemplate, binding NodeRoutingBinding) compiledNodeRouting {
	return routing.CompileNodePlan(templates, binding)
}
func mergeCompiledRoutingIntoRoute(route M, prev *storedRoutingNodeApplied, plan compiledNodeRouting, protectedRuleHashes ...map[string]bool) (M, []string, []string) {
	return routing.MergeCompiledIntoRoute(route, prev, plan, protectedRuleHashes...)
}
func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}


func (c *Control) RoutingTemplatesOverview() M {
	var out M
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		templates := loadRoutingTemplates(d)
		bindings := loadNodeRoutingBindings(d)
		nodes := d.Rows("SELECT n.id,n.name,n.region,n.location,n.enabled,COALESCE(a.state,'offline') AS agent_state,COALESCE(a.last_seen,'') AS agent_last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id ORDER BY n.created_at DESC, n.id ASC")
		nodeViews := make([]M, 0, len(nodes))
		driftedCount := 0
		for _, row := range nodes {
			nodeID := str(row["id"])
			b, hasBinding := bindings[nodeID]
			if !hasBinding {
				b = NodeRoutingBinding{
					NodeID:          nodeID,
					TemplateIDs:     []string{},
					OutboundMap:     map[string]string{},
					DisabledRuleIDs: []string{},
					CustomRules:     []RoutingTemplateRule{},
				}
			}
			plan := compileNodeRoutingPlan(templates, b)
			applied := loadRoutingNodeApplied(d, nodeID)
			syncState := "unbound"
			hasDesired := len(b.TemplateIDs) > 0 || len(b.CustomRules) > 0 || b.FinalOutbound != ""
			hasStaleApplied := applied != nil && (len(applied.RuleHashes) > 0 || len(applied.RuleSetTags) > 0)
			if hasDesired || hasStaleApplied {
				if applied != nil && applied.CompiledHash == plan.Hash {
					syncState = "synced"
				} else {
					syncState = "drifted"
					driftedCount++
				}
			}
			appliedAt := ""
			if applied != nil {
				appliedAt = applied.AppliedAt
			}
			nodeViews = append(nodeViews, M{
				"node_id":             nodeID,
				"node_name":           str(row["name"]),
				"region":              str(row["region"]),
				"location":            str(row["location"]),
				"enabled":             integer(row["enabled"]) != 0,
				"agent_state":         func() string { if agentOnline(str(row["agent_state"]), str(row["agent_last_seen"])) { return "online" }; return "offline" }(),
				"binding":             b,
				"sync_state":          syncState,
				"compiled_rule_count": len(plan.Rules),
				"rule_set_count":      len(plan.RuleSets),
				"active_slots":        plan.ActiveSlots,
				"applied_at":          appliedAt,
			})
		}
		out = M{
			"templates":        templates,
			"node_bindings":    nodeViews,
			"drifted_count":    driftedCount,
			"rule_set_catalog": builtinRuleSetCatalog,
		}
	})
	return out
}

func (c *Control) runRoutingIdempotent(actor, key, path string, req any, fn func() M) M {
	if strings.TrimSpace(key) == "" {
		return fn()
	}
	var out M
	c.withIdempotencyLock(actor, path, key, func() {
		transaction(c.Settings.ControlDB, false, func(d *DB) {
			out = c.replay(d, actor, key, path, req)
		})
		if out != nil {
			return
		}
		res := fn()
		out = res
		transaction(c.Settings.ControlDB, true, func(d *DB) {
			if replayed := c.replay(d, actor, key, path, req); replayed != nil {
				out = replayed
				return
			}
			c.remember(d, actor, key, path, req, out, 200, false)
		})
	})
	return out
}

func (c *Control) SaveRoutingTemplateWithKey(actor, key string, in RoutingTemplate) M {
	return c.runRoutingIdempotent(actor, key, "/routing/templates", in, func() M {
		return c.SaveRoutingTemplate(in, actor)
	})
}

func (c *Control) DeleteRoutingTemplateWithKey(actor, key, id string) M {
	return c.runRoutingIdempotent(actor, key, "/routing/templates/"+id+"/delete", M{"id": id}, func() M {
		return c.DeleteRoutingTemplate(id, actor)
	})
}

func (c *Control) RollbackRoutingTemplateWithKey(actor, key, templateID, revisionID string) M {
	return c.runRoutingIdempotent(actor, key, "/routing/templates/"+templateID+"/rollback", M{"revision_id": revisionID}, func() M {
		return c.RollbackRoutingTemplate(templateID, revisionID, actor)
	})
}

func (c *Control) UpdateNodeRoutingBindingWithKey(actor, key, nodeID string, in NodeRoutingBindingInput) M {
	return c.runRoutingIdempotent(actor, key, "/nodes/"+nodeID+"/routing-binding", in, func() M {
		return c.UpdateNodeRoutingBinding(nodeID, in, actor)
	})
}

func (c *Control) SyncRoutingTemplatesWithKey(actor, key string, in RoutingSyncInput) M {
	return c.runRoutingIdempotent(actor, key, "/routing/sync", in, func() M {
		return c.SyncRoutingTemplates(in, actor)
	})
}

func (c *Control) SaveRoutingTemplate(in RoutingTemplate, actor string) M {
	tpl := normalizeRoutingTemplate(in)
	var out M
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		list := loadRoutingTemplates(d)
		replaced := false
		for i := range list {
			if list[i].ID == tpl.ID {
				tpl.Builtin = list[i].Builtin
				list[i] = tpl
				replaced = true
				break
			}
		}
		if !replaced {
			if len(list) >= maxRoutingTemplates {
				fail("INVALID_REQUEST", fmt.Sprintf("最多支持 %d 个分流规则模板", maxRoutingTemplates), 422)
			}
			list = append(list, tpl)
		}
		saveRoutingTemplates(d, list)
		recordRoutingTemplateRevision(d, tpl, actor, fmt.Sprintf("保存 %d 条规则 / %d 个规则集", len(tpl.Rules), len(tpl.RuleSets)))
		audit(d, actor, "save_routing_template", tpl.ID, fmt.Sprintf("保存分流规则模板 %s（%d 条规则，%d 个规则集）", tpl.Name, len(tpl.Rules), len(tpl.RuleSets)))
	})
	out = c.RoutingTemplatesOverview()
	out["saved_template"] = tpl
	return out
}

func (c *Control) DeleteRoutingTemplate(id string, actor string) M {
	id = strings.TrimSpace(id)
	if id == "" {
		fail("INVALID_REQUEST", "模板 ID 不能为空", 422)
	}
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		list := loadRoutingTemplates(d)
		next := make([]RoutingTemplate, 0, len(list))
		found := false
		for _, t := range list {
			if t.ID == id {
				found = true
				continue
			}
			next = append(next, t)
		}
		if !found {
			fail("NOT_FOUND", "分流规则模板不存在", 404)
		}
		saveRoutingTemplates(d, next)
		bindings := loadNodeRoutingBindings(d)
		for nodeID, b := range bindings {
			filtered := make([]string, 0, len(b.TemplateIDs))
			for _, tid := range b.TemplateIDs {
				if tid != id {
					filtered = append(filtered, tid)
				}
			}
			b.TemplateIDs = filtered
			bindings[nodeID] = b
		}
		saveNodeRoutingBindings(d, bindings)
		hist := loadRoutingTemplateHistory(d)
		if _, ok := hist[id]; ok {
			delete(hist, id)
			saveRoutingTemplateHistory(d, hist)
		}
		audit(d, actor, "delete_routing_template", id, "删除分流规则模板 "+id)
	})
	return c.RoutingTemplatesOverview()
}

func (c *Control) applyCompiledRoutingToNode(nodeID string, actor string) M {
	var templates []RoutingTemplate
	var binding NodeRoutingBinding
	var prev *storedRoutingNodeApplied
	var hasNode bool
	var isAgentOnline bool
	var baseHash string
	var currentRoute M
	var draft NodeDraft
	var expectedVersion int64
	var auditHashes map[string]bool

	transaction(c.Settings.ControlDB, false, func(d *DB) {
		row := d.One("SELECT n.id,COALESCE(a.state,'offline') AS agent_state,COALESCE(a.last_seen,'') AS agent_last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id WHERE n.id=?", nodeID)
		if row == nil {
			return
		}
		hasNode = true
		isAgentOnline = agentOnline(str(row["agent_state"]), str(row["agent_last_seen"]))
		templates = loadRoutingTemplates(d)
		bindings := loadNodeRoutingBindings(d)
		binding = bindings[nodeID]
		binding.NodeID = nodeID
		prev = loadRoutingNodeApplied(d, nodeID)
		if rawAudit := str(d.Value("SELECT value FROM meta WHERE key=?", trafficAuditNodeAppliedPrefix+nodeID)); rawAudit != "" {
			var appliedAudit storedAuditNodeApplied
			if Attempt(func() { decode([]byte(rawAudit), &appliedAudit) }) == nil && len(appliedAudit.RuleHashes) > 0 {
				auditHashes = make(map[string]bool, len(appliedAudit.RuleHashes))
				for _, h := range appliedAudit.RuleHashes {
					auditHashes[h] = true
				}
			}
		}

		var ok bool
		draft, expectedVersion, ok = loadNodeDraftAndVersionTx(d, nodeID)
		if !ok {
			hasNode = false
			return
		}
		snap := d.One("SELECT config_ciphertext FROM node_config_snapshots WHERE node_id=?", nodeID)
		if snap != nil {
			if rawCipher := str(snap["config_ciphertext"]); rawCipher != "" {
				var cfg M
				if err := Attempt(func() { cfg = mapping(c.Vault.Decrypt(rawCipher)) }); err == nil && cfg != nil {
					baseHash = configSectionsHash(cfg)
					if cfg["route"] != nil {
						currentRoute = mapping(cfg["route"])
					}
				}
			}
		}
	})

	if !hasNode {
		return M{"node_id": nodeID, "status": "failed", "message": "节点不存在"}
	}
	if !isAgentOnline {
		return M{"node_id": nodeID, "status": "skipped", "message": "节点 Agent 离线，已保存绑定配置，上线后可一键同步"}
	}
	if baseHash == "" {
		return M{"node_id": nodeID, "status": "skipped", "message": "尚未读取过节点配置基线，请先在节点详情读取一次配置"}
	}
	if currentRoute == nil {
		currentRoute = M{}
	}

	plan := compileNodeRoutingPlan(templates, binding)
	mergedRoute, newRuleHashes, newRSTags := mergeCompiledRoutingIntoRoute(currentRoute, prev, plan, auditHashes)

	pendingApplied := &storedRoutingNodeApplied{
		CompiledHash: plan.Hash,
		RuleHashes:   newRuleHashes,
		RuleSetTags:  newRSTags,
	}
	var jobResp M
	err := Attempt(func() {
		jobKey := "routing-sync-" + identifier("job")
		jobResp = c.SubmitNodeJob(actor, jobKey, NodeJobInput{
			Kind:            "config_change",
			Draft:           draft,
			ExpectedVersion: expectedVersion,
			ConfigChange: &ConfigChange{
				BaseHash: baseHash,
				Section:  "route",
				Content:  mergedRoute,
			},
			PendingRoutingApplied: pendingApplied,
		})
	})
	if err != nil {
		return M{"node_id": nodeID, "status": "failed", "message": PublicFault(err).Message}
	}
	return M{
		"node_id": nodeID,
		"status":  "queued",
		"job_id":  str(jobResp["job_id"]),
		"message": "已提交分流配置预检与热生效任务",
	}
}

func (c *Control) UpdateNodeRoutingBinding(nodeID string, in NodeRoutingBindingInput, actor string) M {
	nodeID = strings.TrimSpace(nodeID)
	if len(in.CustomRules) > maxRoutingCustomRulesPerNode {
		fail("INVALID_REQUEST", fmt.Sprintf("单节点自定义规则最多支持 %d 条", maxRoutingCustomRulesPerNode), 422)
	}
	var saved NodeRoutingBinding
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		if d.Value("SELECT 1 FROM nodes WHERE id=?", nodeID) == nil {
			fail("NOT_FOUND", "节点不存在", 404)
		}
		templates := loadRoutingTemplates(d)
		validTpl := map[string]bool{}
		for _, t := range templates {
			validTpl[t.ID] = true
		}
		tplIDs := make([]string, 0, len(in.TemplateIDs))
		seen := map[string]bool{}
		for _, id := range in.TemplateIDs {
			id = strings.TrimSpace(id)
			if id == "" || seen[id] || !validTpl[id] {
				continue
			}
			seen[id] = true
			tplIDs = append(tplIDs, id)
		}
		outMap := map[string]string{}
		for k, v := range in.OutboundMap {
			k = strings.TrimSpace(k)
			v = strings.TrimSpace(v)
			if k != "" && v != "" {
				if !match(`^[a-zA-Z0-9._-]{1,64}$`, k) || !match(`^[a-zA-Z0-9._-]{1,80}$`, v) {
					fail("INVALID_REQUEST", "出站槽位映射包含无效标识", 422)
				}
				outMap[k] = v
			}
		}
		finalOut := strings.TrimSpace(in.FinalOutbound)
		routing.ValidateOutboundRef(finalOut)
		disabled := make([]string, 0, len(in.DisabledRuleIDs))
		seenDis := map[string]bool{}
		for _, id := range in.DisabledRuleIDs {
			id = strings.TrimSpace(id)
			if id != "" && !seenDis[id] {
				seenDis[id] = true
				disabled = append(disabled, id)
			}
		}
		custom := make([]RoutingTemplateRule, 0, len(in.CustomRules))
		for i, r := range in.CustomRules {
			custom = append(custom, normalizeRoutingRule(r, i))
		}
		saved = NodeRoutingBinding{
			NodeID:          nodeID,
			TemplateIDs:     tplIDs,
			OutboundMap:     outMap,
			DisabledRuleIDs: disabled,
			CustomRules:     custom,
			FinalOutbound:   finalOut,
			UpdatedAt:       now(),
		}
		bindings := loadNodeRoutingBindings(d)
		bindings[nodeID] = saved
		saveNodeRoutingBindings(d, bindings)
		audit(d, actor, "update_node_routing_binding", nodeID, fmt.Sprintf("更新节点分流绑定（%d 个模板，%d 条节点自定义规则）", len(tplIDs), len(custom)))
	})

	var applyResult M
	if in.Apply {
		applyResult = c.applyCompiledRoutingToNode(nodeID, actor)
	}
	out := c.RoutingTemplatesOverview()
	out["binding"] = saved
	if applyResult != nil {
		out["apply_result"] = applyResult
	}
	return out
}

func (c *Control) SyncRoutingTemplates(in RoutingSyncInput, actor string) M {
	targetIDs := make([]string, 0, len(in.NodeIDs))
	if len(in.NodeIDs) > 0 {
		seen := map[string]bool{}
		for _, id := range in.NodeIDs {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				targetIDs = append(targetIDs, id)
			}
		}
	} else {
		overview := c.RoutingTemplatesOverview()
		if list, ok := overview["node_bindings"].([]M); ok {
			for _, item := range list {
				if str(item["sync_state"]) == "drifted" {
					targetIDs = append(targetIDs, str(item["node_id"]))
				}
			}
		}
	}
	results := make([]M, 0, len(targetIDs))
	for _, nodeID := range targetIDs {
		results = append(results, c.applyCompiledRoutingToNode(nodeID, actor))
	}
	out := c.RoutingTemplatesOverview()
	out["sync_results"] = results
	return out
}

func (c *Control) RoutingTemplateHistory(templateID string) M {
	templateID = strings.TrimSpace(templateID)
	if templateID == "" {
		fail("INVALID_REQUEST", "模板 ID 不能为空", 422)
	}
	var revisions []RoutingTemplateRevision
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		revisions = loadRoutingTemplateHistory(d)[templateID]
	})
	if revisions == nil {
		revisions = []RoutingTemplateRevision{}
	}
	return M{"template_id": templateID, "revisions": revisions}
}

func (c *Control) RollbackRoutingTemplate(templateID, revisionID, actor string) M {
	templateID = strings.TrimSpace(templateID)
	revisionID = strings.TrimSpace(revisionID)
	if templateID == "" || revisionID == "" {
		fail("INVALID_REQUEST", "模板 ID 与版本号不能为空", 422)
	}
	var restored RoutingTemplate
	transaction(c.Settings.ControlDB, true, func(d *DB) {
		hist := loadRoutingTemplateHistory(d)
		var target *RoutingTemplateRevision
		for i := range hist[templateID] {
			if hist[templateID][i].RevisionID == revisionID {
				target = &hist[templateID][i]
				break
			}
		}
		if target == nil {
			fail("NOT_FOUND", "未找到该模板的历史版本", 404)
		}
		restored = normalizeRoutingTemplate(target.Snapshot)
		restored.ID = templateID
		restored.UpdatedAt = now()
		list := loadRoutingTemplates(d)
		replaced := false
		for i := range list {
			if list[i].ID == templateID {
				restored.Builtin = list[i].Builtin
				list[i] = restored
				replaced = true
				break
			}
		}
		if !replaced {
			if len(list) >= maxRoutingTemplates {
				fail("INVALID_REQUEST", fmt.Sprintf("分流规则模板数量已达上限（%d）", maxRoutingTemplates), 422)
			}
			list = append(list, restored)
		}
		saveRoutingTemplates(d, list)
		recordRoutingTemplateRevision(d, restored, actor, "回滚至版本 "+revisionID)
		audit(d, actor, "rollback_routing_template", templateID, "将分流模板 "+templateID+" 回滚至版本 "+revisionID)
	})
	out := c.RoutingTemplatesOverview()
	out["restored_template"] = restored
	return out
}

func (c *Control) PreviewRoutingSync(in RoutingSyncInput) M {
	targetIDs := make([]string, 0, len(in.NodeIDs))
	if len(in.NodeIDs) > 0 {
		seen := map[string]bool{}
		for _, id := range in.NodeIDs {
			id = strings.TrimSpace(id)
			if id != "" && !seen[id] {
				seen[id] = true
				targetIDs = append(targetIDs, id)
			}
		}
	}
	previews := make([]M, 0)
	transaction(c.Settings.ControlDB, false, func(d *DB) {
		templates := loadRoutingTemplates(d)
		bindings := loadNodeRoutingBindings(d)
		rows := d.Rows("SELECT n.id,n.name,COALESCE(a.state,'offline') AS agent_state,COALESCE(a.last_seen,'') AS agent_last_seen FROM nodes n LEFT JOIN agents a ON a.node_id=n.id ORDER BY n.name ASC")
		if len(targetIDs) == 0 {
			for _, r := range rows {
				nid := str(r["id"])
				b := bindings[nid]
				prevApplied := loadRoutingNodeApplied(d, nid)
				hasResidual := prevApplied != nil && (len(prevApplied.RuleHashes) > 0 || len(prevApplied.RuleSetTags) > 0)
				if len(b.TemplateIDs) > 0 || len(b.CustomRules) > 0 || b.FinalOutbound != "" || hasResidual {
					targetIDs = append(targetIDs, nid)
				}
			}
		}
		nodeMeta := map[string]M{}
		for _, r := range rows {
			nodeMeta[str(r["id"])] = r
		}
		for _, nid := range targetIDs {
			meta := nodeMeta[nid]
			if meta == nil {
				continue
			}
			b := bindings[nid]
			b.NodeID = nid
			prev := loadRoutingNodeApplied(d, nid)
			var currentRoute M
			hasSnap := false
			if snap := d.One("SELECT semantic_hash,config_ciphertext FROM node_config_snapshots WHERE node_id=?", nid); snap != nil && str(snap["semantic_hash"]) != "" {
				hasSnap = true
				if rawCipher := str(snap["config_ciphertext"]); rawCipher != "" {
					if cfg := mapping(c.Vault.Decrypt(rawCipher)); cfg != nil && cfg["route"] != nil {
						currentRoute = mapping(cfg["route"])
					}
				}
			}
			plan := compileNodeRoutingPlan(templates, b)
			nextRoute, _, _ := mergeCompiledRoutingIntoRoute(currentRoute, prev, plan)

			curRules := array(currentRoute["rules"])
			nextRules := array(nextRoute["rules"])
			curSet := map[string]bool{}
			for _, r := range curRules {
				curSet[string(canonical(r))] = true
			}
			nextSet := map[string]bool{}
			added := make([]string, 0)
			for _, r := range nextRules {
				sig := string(canonical(r))
				nextSet[sig] = true
				if !curSet[sig] {
					added = append(added, summarizeRouteRule(mapping(r)))
				}
			}
			removed := make([]string, 0)
			for _, r := range curRules {
				sig := string(canonical(r))
				if !nextSet[sig] {
					removed = append(removed, summarizeRouteRule(mapping(r)))
				}
			}
			changed := string(canonical(currentRoute)) != string(canonical(nextRoute))
			previews = append(previews, M{
				"node_id":           nid,
				"node_name":         str(meta["name"]),
				"agent_online":      agentOnline(str(meta["agent_state"]), str(meta["agent_last_seen"])),
				"has_snapshot":      hasSnap,
				"changed":           changed,
				"rule_count_before": len(curRules),
				"rule_count_after":  len(nextRules),
				"rule_set_count":    len(array(nextRoute["rule_set"])),
				"added_rules":       added,
				"removed_rules":     removed,
				"current_route":     currentRoute,
				"next_route":        nextRoute,
			})
		}
	})
	return M{"previews": previews}
}

func summarizeRouteRule(r M) string {
	if r == nil {
		return "{}"
	}
	parts := []string{}
	for _, k := range []string{"domain", "domain_suffix", "domain_keyword", "ip_cidr", "rule_set", "port", "protocol", "inbound"} {
		if vals := stringListField(r[k]); len(vals) > 0 {
			label := strings.Join(vals, ",")
			if len(label) > 48 {
				label = label[:45] + "..."
			}
			parts = append(parts, k+"="+label)
		}
	}
	if r["ip_is_private"] != nil && boolean(r["ip_is_private"]) {
		parts = append(parts, "ip_is_private=true")
	}
	act := str(r["action"])
	if act == "" {
		act = "route→" + str(r["outbound"])
	}
	if len(parts) == 0 {
		return act
	}
	return strings.Join(parts, " & ") + " ⇒ " + act
}