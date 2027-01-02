package sbctl

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

func (rt *apiRouter) registerNodeRoutes() {
	c, v := rt.c, rt.v
	rt.auth("GET /api/v1/node-onboarding", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, c.Onboarding()) })
	rt.auth("GET /api/v1/cluster/join-token", func(w http.ResponseWriter, r *http.Request, a M) {
		trustedOrigin := ""
		if cand := r.Header.Get("Origin"); cand != "" && contains(rt.s.AllowedOrigins, cand) {
			trustedOrigin = cand
		}
		jsonResponse(w, 200, c.ClusterJoinSettings(trustedOrigin))
	})
	rt.auth("POST /api/v1/cluster/join-token", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ClusterJoinSettingsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveClusterJoinSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input, r.Header.Get("Origin")))
	})
	rt.auth("POST /api/v1/nodes/auto-regions", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.AutoDetectNodeRegions(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	rt.auth("POST /api/v1/nodes/enroll", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			Draft      NodeDraft    `json:"draft"`
			Billing    *NodeBilling `json:"billing,omitempty"`
			ControlURL string       `json:"control_url,omitempty"`
			NodeBootstrapOptions
		}
		decode(requestBody(w, r), &input)
		baseURL := strings.TrimRight(strings.TrimSpace(input.ControlURL), "/")
		if baseURL == "" {
			baseURL = strings.TrimRight(strings.TrimSpace(c.Settings.AgentControlURL), "/")
		}
		adminOrigin := r.Header.Get("Origin")
		// The split admin listener never handles Agent registration. Do not
		// consume a node ID or issue a registration code for that destination.
		if !rt.includeAgent && (baseURL == "" || sameHTTPOrigin(baseURL, adminOrigin)) {
			fail("INVALID_REQUEST", "管理端口不接受 Agent 注册，请填写独立的 Agent 控制地址或设置 agent_control_url", 422)
		}
		if baseURL == "" {
			baseURL = adminOrigin
		}
		jsonResponse(w, 201, c.EnrollNode(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.Draft, input.Billing, baseURL, input.NodeBootstrapOptions))
	})
	rt.auth("POST /api/v1/nodes/{id}/agent-registration", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 201, c.CreateAgentRegistration(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("POST /api/v1/node-jobs", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeJobInput
		decode(requestBody(w, r, 2*maxConfigSection), &input)
		input.PendingRoutingApplied = nil
		input.PendingAuditApplied = nil
		jsonResponse(w, 202, c.SubmitNodeJob(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("GET /api/v1/node-jobs/{id}", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, c.NodeJob(r.PathValue("id"))) })
	rt.auth("POST /api/v1/node-jobs/{id}/retry", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 202, c.RetryNodeJob(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("GET /api/v1/nodes", func(w http.ResponseWriter, r *http.Request, a M) {
		f := nodeFilters(r)
		if f.View == "summary" {
			jsonResponse(w, 200, Paginate(v.NodesSummary(), f))
			return
		}
		page := Paginate(v.Nodes(), f)
		if items, ok := page["items"].([]M); ok {
			g, release := c.acquireGeo()
			g.AnnotateNodes(items)
			release()
		}
		jsonResponse(w, 200, page)
	})
	rt.auth("GET /api/v1/nodes/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		node := v.Node(r.PathValue("id"))
		g, release := c.acquireGeo()
		g.AnnotateNode(node)
		release()
		jsonResponse(w, 200, node)
	})
	rt.auth("GET /api/v1/nodes/{id}/jobs", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, c.NodeJobs(r.PathValue("id"))) })
	rt.auth("GET /api/v1/nodes/{id}/config", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeConfig(r.PathValue("id")))
	})
	rt.auth("POST /api/v1/nodes/{id}/metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			Draft   NodeDraft    `json:"draft"`
			Version int64        `json:"version"`
			Billing *NodeBilling `json:"billing,omitempty"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateNodeLabels(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.Version, input.Draft, input.Billing))
	})
	rt.auth("POST /api/v1/nodes/{id}/disable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeDisableInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DisableNode(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/nodes/{id}/enable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeEnableInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.EnableNode(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/nodes/{id}/delete", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeDeleteInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DeleteNode(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/nodes/{id}/reconcile", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeReconcileInput
		if body := requestBody(w, r); len(body) > 0 {
			decode(body, &input)
		}
		jsonResponse(w, 200, c.ReconcileNodeGrants(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/nodes/{id}/failover/clear", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ClearNodeFailover(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("GET /api/v1/nodes/{id}/billing/history", func(w http.ResponseWriter, r *http.Request, a M) {
		cycles := 6
		if raw := strings.TrimSpace(r.URL.Query().Get("cycles")); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > 12 {
				fail("INVALID_REQUEST", "账单历史周期数必须在 1 至 12 之间", 422)
			}
			cycles = n
		}
		jsonResponse(w, 200, v.NodeBillingHistory(r.PathValue("id"), cycles, time.Now()))
	})
	rt.auth("GET /api/v1/nodes/{id}/routes", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeRoutes(r.PathValue("id")))
	})
	rt.auth("POST /api/v1/nodes/{id}/routes", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SaveNodeRoutesInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveNodeRoutes(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("GET /api/v1/nodes/{id}/ledger", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeLedger(r.PathValue("id")))
	})
	rt.auth("POST /api/v1/nodes/{id}/ledger/replace", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		var input struct {
			PreviousLedgerID string `json:"previous_ledger_id"`
			LedgerID         string `json:"ledger_id"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ReplaceNodeLedger(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.PreviousLedgerID, input.LedgerID))
	})
	rt.auth("POST /api/v1/nodes/{id}/tls-check", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		jsonResponse(w, 200, c.CheckNodeTLS(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("POST /api/v1/nodes/{id}/probe", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		jsonResponse(w, 200, c.ProbeNodeEndpoints(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("GET /api/v1/nodes/{id}/probe/history", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeProbeHistory(r.PathValue("id")))
	})
	rt.auth("GET /api/v1/nodes/{id}/config/history", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeConfigHistory(r.PathValue("id")))
	})
	rt.auth("POST /api/v1/nodes/{id}/config/history/{historyId}/rollback", func(w http.ResponseWriter, r *http.Request, a M) {
		hid, err := strconv.ParseInt(strings.TrimSpace(r.PathValue("historyId")), 10, 64)
		if err != nil || hid <= 0 {
			fail("INVALID_REQUEST", "历史快照标识无效", 422)
		}
		var input struct {
			Section string `json:"section"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.RollbackNodeConfigHistory(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), hid, input.Section))
	})
	rt.auth("POST /api/v1/nodes/{id}/route/simulate", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RouteSimulateInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SimulateNodeRoute(r.PathValue("id"), input))
	})
	rt.auth("GET /api/v1/nodes/{id}/logs", func(w http.ResponseWriter, r *http.Request, a M) {
		limit := defaultNodeLogLines
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil {
				limit = n
			}
		}
		jsonResponse(w, 200, c.NodeLogs(r.PathValue("id"), limit, r.URL.Query().Get("level"), r.URL.Query().Get("q")))
	})
	rt.auth("GET /api/v1/nodes/{id}/metrics", func(w http.ResponseWriter, r *http.Request, a M) {
		refresh := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "1") || strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "true")
		jsonResponse(w, 200, c.NodeHostMetrics(r.PathValue("id"), refresh))
	})
	rt.auth("POST /api/v1/nodes/{id}/inbounds/{inboundId}/users", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UpdateInboundUsersInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateInboundUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), r.PathValue("inboundId"), input))
	})
}

func (rt *apiRouter) registerRoutingAndOutboundRoutes() {
	c := rt.c
	rt.auth("POST /api/v1/tools/protocol-keygen", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ProtocolKeygenInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.GenerateProtocolKeypair(input))
	})
	rt.auth("GET /api/v1/protocol-templates", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ListProtocolTemplates())
	})
	rt.auth("POST /api/v1/protocol-templates", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SaveProtocolTemplateInput
		decode(requestBody(w, r, 64*1024), &input)
		jsonResponse(w, 200, c.SaveProtocolTemplate(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("DELETE /api/v1/protocol-templates/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteProtocolTemplate(str(a["admin_id"]), r.PathValue("id")))
	})
	rt.auth("GET /api/v1/routing/templates", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RoutingTemplatesOverview())
	})
	rt.auth("POST /api/v1/routing/templates", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RoutingTemplate
		decode(requestBody(w, r, 256*1024), &input)
		jsonResponse(w, 200, c.SaveRoutingTemplateWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/routing/templates/{id}/delete", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteRoutingTemplateWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("GET /api/v1/routing/templates/{id}/history", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RoutingTemplateHistory(r.PathValue("id")))
	})
	rt.auth("POST /api/v1/routing/templates/{id}/rollback", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			RevisionID string `json:"revision_id"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.RollbackRoutingTemplateWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.RevisionID))
	})
	rt.auth("POST /api/v1/nodes/{id}/routing-binding", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeRoutingBindingInput
		decode(requestBody(w, r, 256*1024), &input)
		jsonResponse(w, 200, c.UpdateNodeRoutingBindingWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("POST /api/v1/routing/preview", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RoutingSyncInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PreviewRoutingSync(input))
	})
	rt.auth("POST /api/v1/routing/sync", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		var input RoutingSyncInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SyncRoutingTemplatesWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("GET /api/v1/external-outbounds", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ListExternalOutbounds())
	})
	rt.auth("POST /api/v1/external-outbounds/parse", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			Raw string `json:"raw"`
		}
		decodeLimited(requestBody(w, r, 1<<20), &input, 1<<20)
		jsonResponse(w, 200, c.ParseExternalOutbounds(input.Raw))
	})
	rt.auth("POST /api/v1/external-outbounds", func(w http.ResponseWriter, r *http.Request, a M) {
		var input M
		decodeLimited(requestBody(w, r, 1<<20), &input, 1<<20)
		jsonResponse(w, 200, c.CreateExternalOutbounds(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("PATCH /api/v1/external-outbounds/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		var input M
		decodeLimited(requestBody(w, r, 128*1024), &input, 128*1024)
		jsonResponse(w, 200, c.UpdateExternalOutbound(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	rt.auth("DELETE /api/v1/external-outbounds/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteExternalOutbound(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("POST /api/v1/external-outbounds/probe-all", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
		jsonResponse(w, 200, c.ProbeAllExternalOutbounds(str(a["admin_id"])))
	})
	rt.auth("POST /api/v1/external-outbounds/{id}/probe", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ProbeExternalOutbound(str(a["admin_id"]), r.PathValue("id")))
	})
	rt.auth("POST /api/v1/external-outbounds/{id}/push", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			NodeIDs []string `json:"node_ids"`
			Tag     string   `json:"tag,omitempty"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PushExternalOutboundToNodes(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.NodeIDs, input.Tag))
	})
}
