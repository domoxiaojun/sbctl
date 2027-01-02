package sbctl

import (
	"fmt"
	"net/http"
	"strings"
	"time"
)

func (rt *apiRouter) registerTrafficRoutes() {
	c, s, v := rt.c, rt.s, rt.v
	rt.auth("GET /api/v1/traffic", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.TrafficReport(r.URL.Query()))
	})
	rt.auth("GET /api/v1/traffic/history/summary", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.TrafficHistorySummary(r.URL.Query()))
	})
	rt.auth("POST /api/v1/traffic/history/purge", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		var input TrafficHistoryPurgeInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PurgeTrafficHistory(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("GET /api/v1/traffic/managed-users", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.ManagedUserTraffic(r.URL.Query()))
	})
	rt.auth("POST /api/v1/traffic/connections/block", func(w http.ResponseWriter, r *http.Request, a M) {
		var input TrafficQuickBlockInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.QuickBlockTrafficTarget(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/traffic/connections/gaps/ack", func(w http.ResponseWriter, r *http.Request, a M) {
		var input TrafficConnectionGapAckInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.AckTrafficConnectionGaps(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("GET /api/v1/traffic/connections", func(w http.ResponseWriter, r *http.Request, a M) {
		g, release := c.acquireGeo()
		defer release()
		report := v.TrafficConnectionsWithGeo(r.URL.Query(), g)
		g.Annotate(report)
		jsonResponse(w, 200, report)
	})
	rt.auth("GET /api/v1/traffic/connections/export.csv", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		g, release := c.acquireGeo()
		defer release()
		v.WriteTrafficConnectionsCSV(w, r.URL.Query(), g)
	})
	rt.auth("GET /api/v1/traffic/interface", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.hostInterface(r.URL.Query(), time.Now()))
	})
	rt.auth("GET /api/v1/traffic/live/minutes", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.liveMinutes(r.URL.Query(), time.Now()))
	})
	rt.auth("GET /api/v1/traffic/live", func(w http.ResponseWriter, r *http.Request, a M) {
		q := r.URL.Query()
		filterNodes := parseNodeFilter(q)
		uid := strings.TrimSpace(q.Get("user_id"))
		if uid != "" {
			validateConnectionUserID(uid)
		}
		snap := c.hub().LiveSnapshotForUser(v.liveNodeIDsFor(filterNodes), uid)
		g, release := c.acquireGeo()
		annotateLiveGeo(g, snap)
		release()
		v.annotateLiveUsers(snap)
		jsonResponse(w, 200, snap)
	})
	rt.auth("GET /api/v1/traffic/live/stream", func(w http.ResponseWriter, r *http.Request, a M) {
		q := r.URL.Query()
		filterNodes := parseNodeFilter(q)
		uid := strings.TrimSpace(q.Get("user_id"))
		if uid != "" {
			validateConnectionUserID(uid)
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			fail("STREAM_UNSUPPORTED", "当前连接不支持流式响应", 503)
		}
		subKey := ""
		if len(filterNodes) == 1 {
			subKey = filterNodes[0]
		}
		ch, unsub := c.hub().SubscribeLive(subKey)
		defer unsub()
		nodeIDs := v.liveNodeIDsFor(filterNodes)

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
				payload = c.hub().LiveFrameForUserWithAnnotator(nodeIDs, uid, func(snap M) {
					g, release := c.acquireGeo()
					defer release()
					annotateLiveGeo(g, snap)
					v.annotateLiveUsers(snap)
				})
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
						nodeIDs = v.liveNodeIDsFor(filterNodes)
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
