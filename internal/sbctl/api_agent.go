package sbctl

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"strings"
	"time"
)

func agentPeerCheck(s Settings, r *http.Request, directOnly bool) string {
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	peerAddr, err := netip.ParseAddr(host)
	if err != nil {
		fail("AGENT_ORIGIN_REJECTED", "仅允许受控管理网络接入 Agent", 403)
	}
	peerAddr = peerAddr.Unmap()
	hasProxyHeaders := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" || r.Header.Get("Forwarded") != ""
	if directOnly {
		if hasProxyHeaders {
			fail("AGENT_ORIGIN_REJECTED", "禁止经反向代理访问专用 Agent 控制通道", 403)
		}
		if !s.allowsAgentPeer(peerAddr.String()) {
			fail("AGENT_ORIGIN_REJECTED", "仅允许受控管理网络接入 Agent", 403)
		}
		return peerAddr.String()
	}
	if s.trustsProxy(peerAddr) {
		if !hasProxyHeaders {
			fail("AGENT_ORIGIN_REJECTED", "禁止经反向代理直接访问 Agent 控制通道", 403)
		}
		realClient := clientAddress(s, r)
		realAddr, parseErr := netip.ParseAddr(realClient)
		if parseErr != nil {
			fail("AGENT_ORIGIN_REJECTED", "仅允许受控管理网络接入 Agent", 403)
		}
		realAddr = realAddr.Unmap()
		if realAddr == peerAddr || s.trustsProxy(realAddr) || realAddr.IsLoopback() || !s.allowsAgentPeer(realAddr.String()) {
			fail("AGENT_ORIGIN_REJECTED", "仅允许受控管理网络接入 Agent", 403)
		}
		return realAddr.String()
	}
	if peerAddr.IsLoopback() && hasProxyHeaders {
		fail("AGENT_ORIGIN_REJECTED", "禁止经未受信任代理访问 Agent 控制通道", 403)
	}
	if !s.allowsAgentPeer(peerAddr.String()) {
		fail("AGENT_ORIGIN_REJECTED", "仅允许受控管理网络接入 Agent", 403)
	}
	return peerAddr.String()
}

func registerAgentRoutes(mux *http.ServeMux, c *Control, directOnly bool) {
	s := c.Settings
	agentPeer := func(r *http.Request) string { return agentPeerCheck(s, r, directOnly) }
	mux.HandleFunc("POST /api/v1/agent/register", func(w http.ResponseWriter, r *http.Request) {
		client := agentPeer(r)
		var input M
		decode(requestBody(w, r), &input)
		jsonResponse(w, 201, c.AgentRegister(input, client))
	})
	mux.HandleFunc("GET /api/v1/agent/poll", func(w http.ResponseWriter, r *http.Request) {
		peer := agentPeer(r)
		wait := 20
		if raw := r.URL.Query().Get("wait"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || n > 25 {
				fail("INVALID_REQUEST", "轮询等待时间无效", 422)
			}
			wait = n
		}
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(time.Duration(wait+10) * time.Second))
		res := c.AgentPollWaitPeer(r.Context(), bearer(r), peer, time.Duration(wait)*time.Second)
		if err := tryJSONResponse(w, 200, res); err != nil {
			if cmd := mapping(res["command"]); str(cmd["id"]) != "" {
				c.releaseClaimedCommand(str(res["node_id"]), str(cmd["id"]))
			}
		}
	})
	mux.HandleFunc("POST /api/v1/agent/receipt", func(w http.ResponseWriter, r *http.Request) {
		peer := agentPeer(r)
		var input M
		decode(requestBody(w, r, MaxDocument), &input)
		jsonResponse(w, 200, c.AgentReceiptPeer(bearer(r), peer, input))
	})
	mux.HandleFunc("POST /api/v1/agent/telemetry", func(w http.ResponseWriter, r *http.Request) {
		peer := agentPeer(r)
		var input M
		decode(requestBody(w, r, MaxDocument), &input)
		jsonResponse(w, 200, c.AgentTelemetryPeer(bearer(r), peer, input))
	})
}

// AgentAPI serves only the node Agent control endpoints and /healthz on a
// dedicated private/Tailscale listener. It validates the direct socket peer
// against agent_allowed_cidrs and rejects any proxy-forwarded requests.
func AgentAPI(c *Control) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, M{"status": "ok", "version": Version, "language": "go"})
	})
	registerAgentRoutes(mux, c, true)
	return protectWithSettings(mux, &c.Settings)
}
