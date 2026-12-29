package sbctl

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

func registerTrafficRoutes(auth adminRoute, c *Control) {
	s := c.Settings
	v := Views{s}
	auth("GET /api/v1/overview", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, v.Overview()) })
	auth("GET /api/v1/traffic", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.TrafficReport(r.URL.Query()))
	})
	auth("POST /api/v1/traffic/ip-locations", func(w http.ResponseWriter, r *http.Request, a M) {
		var req ipLocationRequest
		decode(requestBody(w, r), &req)
		jsonResponse(w, 200, c.connectionGeo.batch(req))
	})
	auth("GET /api/v1/traffic/managed-users", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.ManagedUserTraffic(r.URL.Query()))
	})
	auth("GET /api/v1/traffic/connections", func(w http.ResponseWriter, r *http.Request, a M) {
		report := v.TrafficConnections(r.URL.Query())
		c.connectionGeo.annotate(report)
		jsonResponse(w, 200, report)
	})
	auth("GET /api/v1/traffic/interface", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.hostInterface(r.URL.Query(), time.Now()))
	})
	auth("GET /api/v1/traffic/live/minutes", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.liveMinutes(r.URL.Query(), time.Now()))
	})
	auth("GET /api/v1/traffic/live", func(w http.ResponseWriter, r *http.Request, a M) {
		nodeFilter := strings.TrimSpace(r.URL.Query().Get("node"))
		if nodeFilter != "" {
			validIdentity(nodeFilter)
		}
		jsonResponse(w, 200, c.hub().LiveSnapshot(v.liveNodeIDs(nodeFilter)))
	})
	auth("GET /api/v1/traffic/live/stream", func(w http.ResponseWriter, r *http.Request, a M) {
		nodeFilter := strings.TrimSpace(r.URL.Query().Get("node"))
		if nodeFilter != "" {
			validIdentity(nodeFilter)
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			fail("STREAM_UNSUPPORTED", "当前连接不支持流式响应", 503)
		}
		ch, unsub := c.hub().SubscribeLive(nodeFilter)
		defer unsub()
		nodeIDs := v.liveNodeIDs(nodeFilter)

		rc := http.NewResponseController(w)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(200)

		send := func() bool {
			var payload []byte
			if err := Attempt(func() {
				_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
				payload = c.hub().LiveFrame(nodeIDs)
			}); err != nil {
				return false
			}
			if _, err := fmt.Fprintf(w, "data: %s\n\n", payload); err != nil {
				return false
			}
			flusher.Flush()
			return true
		}
		if !send() {
			return
		}
		// All nodes can report independently; each browser needs at most one frame per second.
		frames := time.NewTicker(time.Second)
		defer frames.Stop()
		nextCheck := time.Now().Add(10 * time.Second)
		for {
			select {
			case <-r.Context().Done():
				return
			case at := <-frames.C:
				changed := false
				select {
				case <-ch:
					changed = true
				default:
				}
				if !at.Before(nextCheck) {
					if Attempt(func() {
						Authenticate(s, cookie(r))
						nodeIDs = v.liveNodeIDs(nodeFilter)
					}) != nil {
						return
					}
					nextCheck = at.Add(10 * time.Second)
					changed = true
				}
				if changed && !send() {
					return
				}
			}
		}
	})
}
