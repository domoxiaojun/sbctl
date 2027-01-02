package sbctl

import (
	"bytes"
	"fmt"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"
)

func (rt *apiRouter) registerSessionRoutes() {
	c, s := rt.c, rt.s
	rt.mux.HandleFunc("POST /api/v1/session", func(w http.ResponseWriter, r *http.Request) {
		body := requestBody(w, r)
		var input struct {
			LoginName string `json:"login_name"`
			Password  string `json:"password"`
			TOTPCode  string `json:"totp_code,omitempty"`
		}
		decode(body, &input)
		if utf8.RuneCountInString(input.LoginName) < 1 || utf8.RuneCountInString(input.LoginName) > 80 || utf8.RuneCountInString(input.Password) < 1 || utf8.RuneCountInString(input.Password) > 1024 || utf8.RuneCountInString(input.TOTPCode) > 32 {
			fail("INVALID_REQUEST", "请求参数不符合接口约定", 422)
		}
		origin(s, r)
		t, a := LoginWithTOTP(c, input.LoginName, input.Password, input.TOTPCode, clientAddress(s, r))
		setSessionCookie(w, s, t, effectiveSessionSeconds(s))
		a["csrf_token"] = c.Vault.CSRF(t)
		jsonResponse(w, 200, a)
	})
	rt.auth("GET /api/v1/session", func(w http.ResponseWriter, r *http.Request, a M) {
		a["csrf_token"] = c.Vault.CSRF(cookie(r))
		jsonResponse(w, 200, a)
	})
	rt.auth("DELETE /api/v1/session", func(w http.ResponseWriter, r *http.Request, a M) {
		c.clearEphemeralForActor(str(a["admin_id"]))
		Logout(s, cookie(r))
		http.SetCookie(w, &http.Cookie{Name: CookieName, MaxAge: -1, HttpOnly: true, Secure: s.SecureCookie, SameSite: http.SameSiteStrictMode, Path: "/"})
		w.WriteHeader(204)
	})
	rt.auth("GET /api/v1/session/security", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.AdminSecurity(str(a["admin_id"]), cookie(r)))
	})
	rt.auth("POST /api/v1/session/password", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ChangeAdminPassword(str(a["admin_id"]), cookie(r), r.Header.Get("Idempotency-Key"), input.CurrentPassword, input.NewPassword, clientAddress(s, r)))
	})
	rt.auth("POST /api/v1/session/revoke-others", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RevokeOtherSessions(str(a["admin_id"]), cookie(r), r.Header.Get("Idempotency-Key")))
	})
	rt.auth("POST /api/v1/session/policy", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			SessionSeconds int `json:"session_seconds"`
		}
		decode(requestBody(w, r), &input)
		res := c.UpdateSessionPolicy(str(a["admin_id"]), cookie(r), r.Header.Get("Idempotency-Key"), input.SessionSeconds)
		setSessionCookie(w, s, cookie(r), int(integer(res["session_seconds"])))
		jsonResponse(w, 200, res)
	})
	rt.auth("POST /api/v1/session/totp/setup", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			CurrentPassword string `json:"current_password"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SetupAdminTOTP(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.CurrentPassword, clientAddress(s, r)))
	})
	rt.auth("POST /api/v1/session/totp/enable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			Code string `json:"code"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.EnableAdminTOTP(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.Code, clientAddress(s, r)))
	})
	rt.auth("POST /api/v1/session/totp/disable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			CurrentPassword string `json:"current_password"`
			Code            string `json:"code"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DisableAdminTOTP(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.CurrentPassword, input.Code, clientAddress(s, r)))
	})
}

func (rt *apiRouter) registerSystemRoutes() {
	c := rt.c
	rt.auth("GET /api/v1/system/health", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SystemHealth())
	})
	rt.auth("GET /api/v1/system/releases", func(w http.ResponseWriter, r *http.Request, a M) {
		refresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
		jsonResponse(w, 200, c.ReleaseStatus(refresh))
	})
	rt.auth("POST /api/v1/system/upgrade/policy", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UpgradePolicyInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateUpgradePolicy(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/system/upgrade", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		var input TriggerUpgradeInput
		if body := requestBody(w, r); len(bytes.TrimSpace(body)) > 0 {
			decode(body, &input)
		}
		jsonResponse(w, 200, c.TriggerUpgrade(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/system/backup", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		jsonResponse(w, 201, c.TriggerBackup(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	rt.auth("GET /api/v1/system/backup/{name}/download", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		c.StreamBackupArchive(w, r.PathValue("name"))
	})
	rt.auth("DELETE /api/v1/system/backup/{name}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteBackup(str(a["admin_id"]), r.PathValue("name")))
	})
	rt.auth("GET /api/v1/system/backup/remote", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RemoteBackupSettings())
	})
	rt.auth("POST /api/v1/system/backup/remote", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RemoteBackupSettingsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveRemoteBackupSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/system/backup/remote/sync", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(3 * time.Minute))
		var input RemoteBackupSyncInput
		if body := requestBody(w, r); len(bytes.TrimSpace(body)) > 0 {
			decode(body, &input)
		}
		jsonResponse(w, 200, c.SyncRemoteBackup(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("GET /api/v1/system/backup/remote/snapshots", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ListRemoteBackupSnapshots())
	})
	rt.auth("POST /api/v1/system/backup/remote/pull", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		var input RemoteBackupPullInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PullRemoteBackupSnapshot(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/system/backup/policy", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BackupPolicyInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateBackupPolicy(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/system/backup/verify", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		var input BackupVerifyInput
		if body := requestBody(w, r); len(bytes.TrimSpace(body)) > 0 {
			decode(body, &input)
		}
		jsonResponse(w, 200, c.VerifyBackup(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/system/storage/retention", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		var input struct {
			ConnectionRetentionDays int `json:"connection_retention_days"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateStorageRetention(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.ConnectionRetentionDays))
	})
	rt.auth("POST /api/v1/system/storage/compact", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		jsonResponse(w, 200, c.CompactStorage(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
}

func (rt *apiRouter) registerSettingsAndOpsRoutes() {
	c, s, v := rt.c, rt.s, rt.v
	rt.auth("GET /api/v1/events/stream", func(w http.ResponseWriter, r *http.Request, a M) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			fail("STREAM_UNSUPPORTED", "当前连接不支持流式响应", 503)
		}
		ch, unsub := c.hub().SubscribeState()
		defer unsub()

		rc := http.NewResponseController(w)
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Connection", "keep-alive")
		w.Header().Set("X-Accel-Buffering", "no")
		w.WriteHeader(200)

		writeFrame := func(ev stateEvent) bool {
			_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
			if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", canonical(ev)); err != nil {
				return false
			}
			flusher.Flush()
			return true
		}
		if !writeFrame(stateEvent{Version: c.hub().StateVersion(), Scopes: []string{"init"}}) {
			return
		}
		pingTicker := time.NewTicker(20 * time.Second)
		defer pingTicker.Stop()
		authTicker := time.NewTicker(30 * time.Second)
		defer authTicker.Stop()

		var pendingScopes map[string]struct{}
		var latestVer uint64
		var flushTimer *time.Timer
		var flushCh <-chan time.Time
		stopFlush := func() {
			if flushTimer != nil {
				flushTimer.Stop()
				flushTimer = nil
				flushCh = nil
			}
		}
		defer stopFlush()

		for {
			select {
			case <-r.Context().Done():
				return
			case ev := <-ch:
				if ev.Version > latestVer {
					latestVer = ev.Version
				}
				if pendingScopes == nil {
					pendingScopes = map[string]struct{}{}
				}
				for _, sc := range ev.Scopes {
					pendingScopes[sc] = struct{}{}
				}
				if flushTimer == nil {
					flushTimer = time.NewTimer(150 * time.Millisecond)
					flushCh = flushTimer.C
				}
			case <-flushCh:
				stopFlush()
				scopes := make([]string, 0, len(pendingScopes))
				for sc := range pendingScopes {
					scopes = append(scopes, sc)
				}
				pendingScopes = nil
				if !writeFrame(stateEvent{Version: latestVer, Scopes: scopes}) {
					return
				}
			case <-pingTicker.C:
				_ = rc.SetWriteDeadline(time.Now().Add(15 * time.Second))
				if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
					return
				}
				flusher.Flush()
			case <-authTicker.C:
				if Attempt(func() { Authenticate(s, cookie(r)) }) != nil {
					return
				}
			}
		}
	})
	rt.auth("GET /api/v1/overview", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, v.Overview()) })
	rt.auth("GET /api/v1/overview/costs", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, v.FleetCostSummary(time.Now())) })
	rt.auth("GET /api/v1/overview/daily-traffic", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.OverviewDailyTraffic(r.URL.Query()))
	})
	rt.auth("GET /api/v1/audit", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.AuditPage(r.URL.Query()))
	})
	rt.auth("GET /api/v1/requests/{key}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.FindRequest(str(a["admin_id"]), r.PathValue("key")))
	})
	rt.auth("GET /api/v1/operations", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, Paginate(v.Operations(), filters(r)))
	})
	rt.auth("GET /api/v1/operations/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.Operation(r.PathValue("id")))
	})
	rt.auth("POST /api/v1/operations/{id}/retry", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RetryOperation(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("GET /api/v1/alerts", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, Paginate(v.Alerts(), filters(r)))
	})
	rt.auth("POST /api/v1/alerts/{id}/ack", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.Acknowledge(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	rt.auth("POST /api/v1/alerts/ack-batch", func(w http.ResponseWriter, r *http.Request, a M) {
		var input AckAlertsBatchInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.AcknowledgeBatch(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("GET /api/v1/settings/notifications", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NotificationSettings())
	})
	rt.auth("POST /api/v1/settings/notifications", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NotificationSettingsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveNotificationSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("POST /api/v1/settings/notifications/test", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.TestNotificationSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	rt.auth("POST /api/v1/settings/notifications/digest", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SendDailyDigestNow(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	rt.auth("GET /api/v1/settings/failover", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeFailoverPolicy())
	})
	rt.auth("POST /api/v1/settings/failover", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeFailoverPolicyInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveNodeFailoverPolicy(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("GET /api/v1/settings/agent-access", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.AgentAccessSettings())
	})
	rt.auth("POST /api/v1/settings/agent-access", func(w http.ResponseWriter, r *http.Request, a M) {
		var input AgentAccessSettingsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveAgentAccessSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	rt.auth("GET /api/v1/settings/ip-geo", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.IPGeoSettings())
	})
	rt.auth("POST /api/v1/settings/ip-geo/config", func(w http.ResponseWriter, r *http.Request, a M) {
		var input IPGeoUpdaterConfigInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateIPGeoUpdaterConfig(input, str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	rt.auth("POST /api/v1/settings/ip-geo/update", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		jsonResponse(w, 200, c.UpdateIPGeoNow(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	rt.auth("POST /api/v1/settings/ip-geo/reload", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ReloadIPGeo(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	rt.auth("POST /api/v1/settings/ip-geo/lookup", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			IP string `json:"ip"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.LookupIPGeo(input.IP))
	})
	rt.auth("GET /api/v1/settings/audit-policy", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.TrafficAuditPolicyView())
	})
	rt.auth("POST /api/v1/settings/audit-policy", func(w http.ResponseWriter, r *http.Request, a M) {
		var input TrafficAuditPolicyInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveTrafficAuditPolicy(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
}
