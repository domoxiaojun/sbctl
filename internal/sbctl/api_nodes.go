package sbctl

import (
	"net/http"
	"strconv"
	"strings"
	"time"
)

func registerNodeRoutes(auth adminRoute, c *Control, includeAgent bool) {
	s := c.Settings
	v := Views{s}
	auth("GET /api/v1/node-discovery", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, c.Discovery()) })
	auth("GET /api/v1/node-onboarding", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, c.Onboarding()) })
	auth("POST /api/v1/nodes/enroll", func(w http.ResponseWriter, r *http.Request, a M) {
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
		if !includeAgent && (baseURL == "" || sameHTTPOrigin(baseURL, adminOrigin)) {
			fail("INVALID_REQUEST", "管理端口不接受 Agent 注册，请填写独立的 Agent 控制地址或设置 agent_control_url", 422)
		}
		if baseURL == "" {
			baseURL = adminOrigin
		}
		jsonResponse(w, 201, c.EnrollNode(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.Draft, input.Billing, baseURL, input.NodeBootstrapOptions))
	})
	auth("POST /api/v1/nodes/{id}/agent-registration", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 201, c.CreateAgentRegistration(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("POST /api/v1/node-jobs", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeJobInput
		decode(requestBody(w, r, 2*maxConfigSection), &input)
		jsonResponse(w, 202, c.SubmitNodeJob(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("GET /api/v1/node-jobs/{id}", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, c.NodeJob(r.PathValue("id"))) })
	auth("POST /api/v1/node-jobs/{id}/retry", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 202, c.RetryNodeJob(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("GET /api/v1/nodes/{id}/jobs", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, c.NodeJobs(r.PathValue("id"))) })
	auth("GET /api/v1/nodes/{id}/config", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeConfig(r.PathValue("id")))
	})
	auth("POST /api/v1/nodes/{id}/metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			Draft   NodeDraft    `json:"draft"`
			Version int64        `json:"version"`
			Billing *NodeBilling `json:"billing,omitempty"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateNodeLabels(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.Version, input.Draft, input.Billing))
	})
	auth("POST /api/v1/nodes/{id}/disable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeDisableInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DisableNode(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/nodes/{id}/enable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeEnableInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.EnableNode(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/nodes/{id}/delete", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeDeleteInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DeleteNode(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/nodes/{id}/reconcile", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeReconcileInput
		if body := requestBody(w, r); len(body) > 0 {
			decode(body, &input)
		}
		jsonResponse(w, 200, c.ReconcileNodeGrants(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("GET /api/v1/nodes/{id}/billing/history", func(w http.ResponseWriter, r *http.Request, a M) {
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
	auth("GET /api/v1/nodes/{id}/routes", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeRoutes(r.PathValue("id")))
	})
	auth("POST /api/v1/nodes/{id}/routes", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SaveNodeRoutesInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveNodeRoutes(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("GET /api/v1/nodes/{id}/ledger", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeLedger(r.PathValue("id")))
	})
	auth("POST /api/v1/nodes/{id}/ledger/replace", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			PreviousLedgerID string `json:"previous_ledger_id"`
			LedgerID         string `json:"ledger_id"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ReplaceNodeLedger(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.PreviousLedgerID, input.LedgerID))
	})
	auth("POST /api/v1/nodes/{id}/tls-check", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.CheckNodeTLS(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("POST /api/v1/nodes/{id}/probe", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ProbeNodeEndpoints(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("GET /api/v1/nodes/{id}/probe/history", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeProbeHistory(r.PathValue("id")))
	})
	auth("GET /api/v1/nodes/{id}/config/history", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeConfigHistory(r.PathValue("id")))
	})
	auth("POST /api/v1/nodes/{id}/inbounds/{inboundId}/users", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UpdateInboundUsersInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateInboundUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), r.PathValue("inboundId"), input))
	})
}
