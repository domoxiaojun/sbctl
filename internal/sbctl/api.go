package sbctl

import (
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.DefaultCompression)
		return w
	},
}

func shouldGzipRequest(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		return false
	}
	p := r.URL.Path
	// Never compress SSE streams, auth/token endpoints or public subscriptions (BREACH defense), agent polling, or already-compressed binaries.
	if strings.HasSuffix(p, "/stream") || strings.HasSuffix(p, "/download") || strings.HasPrefix(p, "/api/v1/session") || strings.HasPrefix(p, "/api/v1/agent/") || strings.HasPrefix(p, "/s/") || strings.Contains(p, "/subscription-link") || strings.Contains(p, "/subscription-preview") {
		return false
	}
	for _, ext := range []string{".woff2", ".woff", ".png", ".jpg", ".jpeg", ".webp", ".gif", ".ico", ".gz", ".br", ".zip"} {
		if strings.HasSuffix(p, ext) {
			return false
		}
	}
	return true
}

type gzipResponseWriter struct {
	http.ResponseWriter
	gz          *gzip.Writer
	wroteHeader bool
	compressed  bool
}

func (g *gzipResponseWriter) Unwrap() http.ResponseWriter { return g.ResponseWriter }

func (g *gzipResponseWriter) start(code int) {
	if g.wroteHeader {
		return
	}
	g.wroteHeader = true
	h := g.ResponseWriter.Header()
	ct := h.Get("Content-Type")
	if code == http.StatusNoContent || code == http.StatusNotModified || code < 200 || strings.HasPrefix(ct, "text/event-stream") || h.Get("Content-Encoding") != "" {
		g.ResponseWriter.WriteHeader(code)
		return
	}
	h.Del("Content-Length")
	h.Set("Content-Encoding", "gzip")
	h.Add("Vary", "Accept-Encoding")
	g.compressed = true
	g.gz = gzipWriterPool.Get().(*gzip.Writer)
	g.gz.Reset(g.ResponseWriter)
	g.ResponseWriter.WriteHeader(code)
}

func (g *gzipResponseWriter) WriteHeader(code int) { g.start(code) }

func (g *gzipResponseWriter) Write(p []byte) (int, error) {
	if !g.wroteHeader {
		if g.ResponseWriter.Header().Get("Content-Type") == "" {
			g.ResponseWriter.Header().Set("Content-Type", http.DetectContentType(p))
		}
		g.start(http.StatusOK)
	}
	if g.compressed && g.gz != nil {
		return g.gz.Write(p)
	}
	return g.ResponseWriter.Write(p)
}

func (g *gzipResponseWriter) close() {
	if g.gz != nil {
		_ = g.gz.Close()
		gzipWriterPool.Put(g.gz)
		g.gz = nil
	}
}

const CookieName = "sbctl_session"

func tryJSONResponse(w http.ResponseWriter, status int, value any) error {
	b := canonical(value)
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, err := w.Write(b)
	return err
}
func jsonResponse(w http.ResponseWriter, status int, value any) {
	_ = tryJSONResponse(w, status, value)
}
func securityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; font-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
}

func isHTTPSRequest(r *http.Request, s *Settings) bool {
	if r.TLS != nil {
		return true
	}
	if s == nil {
		return false
	}
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	peer, err := netip.ParseAddr(host)
	if err != nil || !s.trustsProxy(peer.Unmap()) {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https")
}

func protect(next http.Handler) http.Handler {
	return protectWithSettings(next, nil)
}

func protectWithSettings(next http.Handler, s *Settings) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		securityHeaders(w)
		if isHTTPSRequest(r, s) {
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}
		reqID := strings.TrimSpace(r.Header.Get("X-Request-Id"))
		if len(reqID) < 4 || len(reqID) > 64 || strings.ContainsAny(reqID, "\r\n\t \x00") {
			reqID = identifier("req")[:18]
		}
		w.Header().Set("X-Request-Id", reqID)
		sw := &statusResponseWriter{ResponseWriter: w}
		var target http.ResponseWriter = sw
		var gzw *gzipResponseWriter
		if shouldGzipRequest(r) {
			gzw = &gzipResponseWriter{ResponseWriter: sw}
			target = gzw
		}
		start := time.Now()
		err := Attempt(func() { next.ServeHTTP(target, r) })
		if err != nil {
			f := PublicFault(err)
			var domainErr *Fault
			if !errors.As(err, &domainErr) || f.Status >= 500 {
				logInternalError("http", err, "method", r.Method, "path", sanitizeLogPath(r.URL.Path), "request_id", reqID, "status", f.Status)
			}
			// Only emit a JSON error body if headers have not already been committed (protects streaming CSV/downloads/SSE).
			if sw.status == 0 {
				jsonResponse(target, f.Status, f)
			}
		}
		if gzw != nil {
			gzw.close()
		}
		status := sw.status
		if status == 0 {
			status = http.StatusOK
		}
		dur := time.Since(start)
		globalMetrics.observeHTTP(r.Method, r.Pattern, status, dur)
		safePath := sanitizeLogPath(r.URL.Path)
		attrs := []any{"method", r.Method, "path", safePath, "status", status, "duration_ms", dur.Milliseconds(), "bytes", sw.bytes, "request_id", reqID}
		switch {
		case status >= 500:
			getLogger().Error("http_request", attrs...)
		case status >= 400:
			getLogger().Warn("http_request", attrs...)
		case r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/api/v1/agent/poll":
			getLogger().Debug("http_request", attrs...)
		default:
			getLogger().Info("http_request", attrs...)
		}
	})
}

func requestBody(w http.ResponseWriter, r *http.Request, limit ...int64) []byte {
	size := int64(32768)
	if len(limit) > 0 {
		size = limit[0]
	}
	r.Body = http.MaxBytesReader(w, r.Body, size)
	b, e := io.ReadAll(r.Body)
	if e != nil {
		fail("INPUT_TOO_LARGE", "请求超过大小限制", 413)
	}
	return b
}
func filters(r *http.Request) Filters {
	return parseListFilters(r, false)
}

func userFilters(r *http.Request) Filters {
	return parseListFilters(r, true)
}

func parseListFilters(r *http.Request, allowUserExtra bool) Filters {
	f := defaultsFilters()
	for k, v := range r.URL.Query() {
		if len(v) != 1 {
			fail("INVALID_REQUEST", "重复的筛选参数", 422)
		}
		switch k {
		case "q":
			f.Q = v[0]
		case "archived":
			if !contains([]string{"", "false", "true", "all"}, v[0]) {
				fail("INVALID_REQUEST", "归档筛选无效", 422)
			}
			f.Archived = v[0]
		case "status":
			f.Status = v[0]
		case "region":
			f.Region = v[0]
		case "sort":
			f.Sort = v[0]
		case "group_id":
			if !allowUserExtra {
				fail("INVALID_REQUEST", "未知筛选参数", 422)
			}
			if v[0] != "" {
				validIdentity(v[0])
			}
			f.GroupID = v[0]
		case "subscription_state":
			if !allowUserExtra {
				fail("INVALID_REQUEST", "未知筛选参数", 422)
			}
			if !contains([]string{"", "published", "pending", "revoked", "revoke_pending"}, v[0]) {
				fail("INVALID_REQUEST", "订阅状态筛选无效", 422)
			}
			f.SubscriptionState = v[0]
		case "attention":
			if !allowUserExtra {
				fail("INVALID_REQUEST", "未知筛选参数", 422)
			}
			if !contains([]string{"", "expiring_7d", "expired", "quota_warning", "quota_exceeded", "ip_exceeded", "unlimited", "limited"}, v[0]) {
				fail("INVALID_REQUEST", "运营关注筛选无效", 422)
			}
			f.Attention = v[0]
		case "page", "page_size":
			n, e := strconv.Atoi(v[0])
			if e != nil {
				fail("INVALID_REQUEST", "分页参数无效", 422)
			}
			if k == "page" {
				f.Page = n
			} else {
				f.PageSize = n
			}
		default:
			fail("INVALID_REQUEST", "未知筛选参数", 422)
		}
	}
	if f.Page < 1 || f.Page > 100000 || f.PageSize < 1 || f.PageSize > 50 || utf8.RuneCountInString(f.Q) > 100 || utf8.RuneCountInString(f.Status) > 32 || utf8.RuneCountInString(f.Region) > 80 || !contains([]string{"name", "bytes", "created"}, f.Sort) {
		fail("INVALID_REQUEST", "筛选参数无效", 422)
	}
	return f
}
func cookie(r *http.Request) string {
	c, e := r.Cookie(CookieName)
	if e != nil {
		return ""
	}
	return c.Value
}
func origin(s Settings, r *http.Request) {
	if !contains(s.AllowedOrigins, r.Header.Get("Origin")) {
		fail("ORIGIN_REJECTED", "请求来源不被允许", 403)
	}
}

func clientAddress(s Settings, r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	peer, err := netip.ParseAddr(host)
	if err != nil || !s.trustsProxy(peer.Unmap()) {
		return host
	}
	hops := strings.Split(strings.Join(r.Header.Values("X-Forwarded-For"), ","), ",")
	for i := len(hops) - 1; i >= 0; i-- {
		a, err := netip.ParseAddr(strings.TrimSpace(hops[i]))
		if err != nil {
			break
		}
		if a = a.Unmap(); !s.trustsProxy(a) {
			return a.String()
		}
	}
	return host
}

func API(c *Control) http.Handler {
	return buildAPI(c, true)
}

func AdminOnlyAPI(c *Control) http.Handler {
	return buildAPI(c, false)
}

// Compare browser origins, including default HTTP(S) ports. A different
// listener on the same host is a valid deployment.
func sameHTTPOrigin(a, b string) bool {
	originKey := func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || u.Hostname() == "" {
			return ""
		}
		port := u.Port()
		if port == "" {
			switch u.Scheme {
			case "http":
				port = "80"
			case "https":
				port = "443"
			}
		}
		return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
	}
	return originKey(a) != "" && originKey(a) == originKey(b)
}

func buildAPI(c *Control, includeAgent bool) http.Handler {
	mux := http.NewServeMux()
	s := c.Settings
	v := Views{s}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, M{"status": "ok", "version": Version, "language": "go"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ready, detail := c.Readiness()
		status := 200
		if !ready {
			status = 503
		}
		jsonResponse(w, status, detail)
	})
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		authorized := false
		if t := cookie(r); t != "" {
			if Attempt(func() { Authenticate(s, t) }) == nil {
				authorized = true
			}
		}
		if !authorized {
			hasProxyHeaders := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" || r.Header.Get("Forwarded") != "" || r.Header.Get("X-Forwarded-Host") != ""
			hasBrowserOrigin := r.Header.Get("Origin") != "" || r.Header.Get("Referer") != "" || r.Header.Get("Sec-Fetch-Site") != ""
			host := strings.TrimSpace(r.RemoteAddr)
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			if addr, err := netip.ParseAddr(host); err == nil && addr.Unmap().IsLoopback() && !hasProxyHeaders && !hasBrowserOrigin {
				authorized = true
			}
		}
		if !authorized {
			fail("FORBIDDEN", "仅允许本机监控采集或已登录管理员访问指标", 403)
		}
		w.Header().Set("Content-Type", "text/plain; version=0.0.4; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, renderPrometheus(c))
	})
	mux.HandleFunc("POST /api/v1/session", func(w http.ResponseWriter, r *http.Request) {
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
		http.SetCookie(w, &http.Cookie{Name: CookieName, Value: t, MaxAge: s.SessionSeconds, HttpOnly: true, Secure: s.SecureCookie, SameSite: http.SameSiteStrictMode, Path: "/"})
		a["csrf_token"] = c.Vault.CSRF(t)
		jsonResponse(w, 200, a)
	})
	auth := func(pattern string, fn func(http.ResponseWriter, *http.Request, M)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			t := cookie(r)
			a := Authenticate(s, t)
			if r.Method != "GET" && r.Method != "HEAD" {
				origin(s, r)
				if !hmac.Equal([]byte(r.Header.Get("X-CSRF-Token")), []byte(c.Vault.CSRF(t))) {
					fail("CSRF_REJECTED", "会话校验失败，请刷新后重试", 403)
				}
			}
			fn(w, r, a)
		})
	}
	auth("GET /api/v1/session", func(w http.ResponseWriter, r *http.Request, a M) {
		a["csrf_token"] = c.Vault.CSRF(cookie(r))
		jsonResponse(w, 200, a)
	})
	auth("GET /api/v1/session/security", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.AdminSecurity(str(a["admin_id"]), cookie(r)))
	})
	auth("POST /api/v1/session/password", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			CurrentPassword string `json:"current_password"`
			NewPassword     string `json:"new_password"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ChangeAdminPassword(str(a["admin_id"]), cookie(r), r.Header.Get("Idempotency-Key"), input.CurrentPassword, input.NewPassword, clientAddress(s, r)))
	})
	auth("POST /api/v1/session/revoke-others", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RevokeOtherSessions(str(a["admin_id"]), cookie(r), r.Header.Get("Idempotency-Key")))
	})
	auth("POST /api/v1/session/totp/setup", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			CurrentPassword string `json:"current_password"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SetupAdminTOTP(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.CurrentPassword, clientAddress(s, r)))
	})
	auth("POST /api/v1/session/totp/enable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			Code string `json:"code"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.EnableAdminTOTP(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.Code, clientAddress(s, r)))
	})
	auth("POST /api/v1/session/totp/disable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			CurrentPassword string `json:"current_password"`
			Code            string `json:"code"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DisableAdminTOTP(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.CurrentPassword, input.Code, clientAddress(s, r)))
	})
	auth("GET /api/v1/system/health", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SystemHealth())
	})
	auth("GET /api/v1/system/releases", func(w http.ResponseWriter, r *http.Request, a M) {
		refresh := r.URL.Query().Get("refresh") == "1" || strings.EqualFold(r.URL.Query().Get("refresh"), "true")
		jsonResponse(w, 200, c.ReleaseStatus(refresh))
	})
	auth("POST /api/v1/system/upgrade/policy", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UpgradePolicyInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateUpgradePolicy(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/system/upgrade", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		var input TriggerUpgradeInput
		if body := requestBody(w, r); len(bytes.TrimSpace(body)) > 0 {
			decode(body, &input)
		}
		jsonResponse(w, 200, c.TriggerUpgrade(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/system/backup", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		jsonResponse(w, 201, c.TriggerBackup(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	auth("GET /api/v1/system/backup/{name}/download", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		c.StreamBackupArchive(w, r.PathValue("name"))
	})
	auth("DELETE /api/v1/system/backup/{name}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteBackup(str(a["admin_id"]), r.PathValue("name")))
	})
	auth("GET /api/v1/system/backup/remote", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RemoteBackupSettings())
	})
	auth("POST /api/v1/system/backup/remote", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RemoteBackupSettingsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveRemoteBackupSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/system/backup/remote/sync", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(3 * time.Minute))
		var input RemoteBackupSyncInput
		if body := requestBody(w, r); len(bytes.TrimSpace(body)) > 0 {
			decode(body, &input)
		}
		jsonResponse(w, 200, c.SyncRemoteBackup(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("GET /api/v1/system/backup/remote/snapshots", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ListRemoteBackupSnapshots())
	})
	auth("POST /api/v1/system/backup/remote/pull", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		var input RemoteBackupPullInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PullRemoteBackupSnapshot(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/system/backup/policy", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BackupPolicyInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateBackupPolicy(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/system/backup/verify", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		var input BackupVerifyInput
		if body := requestBody(w, r); len(bytes.TrimSpace(body)) > 0 {
			decode(body, &input)
		}
		jsonResponse(w, 200, c.VerifyBackup(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/system/storage/retention", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		var input struct {
			ConnectionRetentionDays int `json:"connection_retention_days"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateStorageRetention(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input.ConnectionRetentionDays))
	})
	auth("POST /api/v1/system/storage/compact", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		jsonResponse(w, 200, c.CompactStorage(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	auth("GET /api/v1/settings/notifications", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NotificationSettings())
	})
	auth("POST /api/v1/settings/notifications", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NotificationSettingsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveNotificationSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/settings/notifications/test", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.TestNotificationSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	auth("POST /api/v1/settings/notifications/digest", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SendDailyDigestNow(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	auth("GET /api/v1/settings/failover", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeFailoverPolicy())
	})
	auth("POST /api/v1/settings/failover", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeFailoverPolicyInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveNodeFailoverPolicy(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("GET /api/v1/settings/agent-access", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.AgentAccessSettings())
	})
	auth("POST /api/v1/settings/agent-access", func(w http.ResponseWriter, r *http.Request, a M) {
		var input AgentAccessSettingsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveAgentAccessSettings(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("GET /api/v1/audit", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.AuditPage(r.URL.Query()))
	})
	auth("GET /api/v1/user-plans", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.UserPlans())
	})
	auth("POST /api/v1/user-plans", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UserPlanInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveUserPlan(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("DELETE /api/v1/user-plans/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteUserPlan(str(a["admin_id"]), r.PathValue("id")))
	})
	auth("DELETE /api/v1/session", func(w http.ResponseWriter, r *http.Request, a M) {
		c.clearEphemeralForActor(str(a["admin_id"]))
		Logout(s, cookie(r))
		http.SetCookie(w, &http.Cookie{Name: CookieName, MaxAge: -1, HttpOnly: true, Secure: s.SecureCookie, SameSite: http.SameSiteStrictMode, Path: "/"})
		w.WriteHeader(204)
	})
	auth("GET /api/v1/overview", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, v.Overview()) })
	auth("GET /api/v1/overview/costs", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, v.FleetCostSummary(time.Now())) })
	auth("GET /api/v1/traffic", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.TrafficReport(r.URL.Query()))
	})
	auth("GET /api/v1/traffic/history/summary", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.TrafficHistorySummary(r.URL.Query()))
	})
	auth("POST /api/v1/traffic/history/purge", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		var input TrafficHistoryPurgeInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PurgeTrafficHistory(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("GET /api/v1/traffic/managed-users", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.ManagedUserTraffic(r.URL.Query()))
	})
	auth("GET /api/v1/settings/ip-geo", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.IPGeoSettings())
	})
	auth("GET /api/v1/settings/audit-policy", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.TrafficAuditPolicyView())
	})
	auth("POST /api/v1/settings/audit-policy", func(w http.ResponseWriter, r *http.Request, a M) {
		var input TrafficAuditPolicyInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveTrafficAuditPolicy(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/traffic/connections/block", func(w http.ResponseWriter, r *http.Request, a M) {
		var input TrafficQuickBlockInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.QuickBlockTrafficTarget(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/tools/protocol-keygen", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ProtocolKeygenInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.GenerateProtocolKeypair(input))
	})
	auth("GET /api/v1/protocol-templates", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ListProtocolTemplates())
	})
	auth("GET /api/v1/routing/templates", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RoutingTemplatesOverview())
	})
	auth("POST /api/v1/routing/templates", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RoutingTemplate
		decode(requestBody(w, r, 256*1024), &input)
		jsonResponse(w, 200, c.SaveRoutingTemplateWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/routing/templates/{id}/delete", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteRoutingTemplateWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("GET /api/v1/routing/templates/{id}/history", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RoutingTemplateHistory(r.PathValue("id")))
	})
	auth("POST /api/v1/routing/templates/{id}/rollback", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			RevisionID string `json:"revision_id"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.RollbackRoutingTemplateWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.RevisionID))
	})
	auth("POST /api/v1/nodes/{id}/routing-binding", func(w http.ResponseWriter, r *http.Request, a M) {
		var input NodeRoutingBindingInput
		decode(requestBody(w, r, 256*1024), &input)
		jsonResponse(w, 200, c.UpdateNodeRoutingBindingWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/routing/preview", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RoutingSyncInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PreviewRoutingSync(input))
	})
	auth("POST /api/v1/routing/sync", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		var input RoutingSyncInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SyncRoutingTemplatesWithKey(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/protocol-templates", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SaveProtocolTemplateInput
		decode(requestBody(w, r, 64*1024), &input)
		jsonResponse(w, 200, c.SaveProtocolTemplate(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("DELETE /api/v1/protocol-templates/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteProtocolTemplate(str(a["admin_id"]), r.PathValue("id")))
	})
	auth("GET /api/v1/external-outbounds", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ListExternalOutbounds())
	})
	auth("POST /api/v1/external-outbounds/parse", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			Raw string `json:"raw"`
		}
		decodeLimited(requestBody(w, r, 1<<20), &input, 1<<20)
		jsonResponse(w, 200, c.ParseExternalOutbounds(input.Raw))
	})
	auth("POST /api/v1/external-outbounds", func(w http.ResponseWriter, r *http.Request, a M) {
		var input M
		decodeLimited(requestBody(w, r, 1<<20), &input, 1<<20)
		jsonResponse(w, 200, c.CreateExternalOutbounds(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("PATCH /api/v1/external-outbounds/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		var input M
		decodeLimited(requestBody(w, r, 128*1024), &input, 128*1024)
		jsonResponse(w, 200, c.UpdateExternalOutbound(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("DELETE /api/v1/external-outbounds/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteExternalOutbound(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("POST /api/v1/external-outbounds/probe-all", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(30 * time.Second))
		jsonResponse(w, 200, c.ProbeAllExternalOutbounds(str(a["admin_id"])))
	})
	auth("POST /api/v1/external-outbounds/{id}/probe", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ProbeExternalOutbound(str(a["admin_id"]), r.PathValue("id")))
	})
	auth("POST /api/v1/external-outbounds/{id}/push", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			NodeIDs []string `json:"node_ids"`
			Tag     string   `json:"tag,omitempty"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PushExternalOutboundToNodes(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.NodeIDs, input.Tag))
	})
	auth("POST /api/v1/settings/ip-geo/config", func(w http.ResponseWriter, r *http.Request, a M) {
		var input IPGeoUpdaterConfigInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateIPGeoUpdaterConfig(input, str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	auth("POST /api/v1/settings/ip-geo/update", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		jsonResponse(w, 200, c.UpdateIPGeoNow(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	auth("POST /api/v1/settings/ip-geo/reload", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ReloadIPGeo(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
	})
	auth("POST /api/v1/settings/ip-geo/lookup", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			IP string `json:"ip"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.LookupIPGeo(input.IP))
	})
	auth("GET /api/v1/traffic/connections", func(w http.ResponseWriter, r *http.Request, a M) {
		g := c.geo()
		report := v.TrafficConnectionsWithGeo(r.URL.Query(), g)
		g.annotate(report)
		jsonResponse(w, 200, report)
	})
	auth("GET /api/v1/traffic/connections/export.csv", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		v.WriteTrafficConnectionsCSV(w, r.URL.Query(), c.geo())
	})
	auth("GET /api/v1/traffic/interface", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.hostInterface(r.URL.Query(), time.Now()))
	})
	auth("GET /api/v1/traffic/live/minutes", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.liveMinutes(r.URL.Query(), time.Now()))
	})
	auth("GET /api/v1/traffic/live", func(w http.ResponseWriter, r *http.Request, a M) {
		filterNodes := parseNodeFilter(r.URL.Query())
		snap := c.hub().LiveSnapshot(v.liveNodeIDsFor(filterNodes))
		c.geo().annotateLive(snap)
		jsonResponse(w, 200, snap)
	})
	auth("GET /api/v1/traffic/live/stream", func(w http.ResponseWriter, r *http.Request, a M) {
		filterNodes := parseNodeFilter(r.URL.Query())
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
				payload = c.hub().LiveFrameWithAnnotator(nodeIDs, func(snap M) {
					c.geo().annotateLive(snap)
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
		input.PendingRoutingApplied = nil
		input.PendingAuditApplied = nil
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
	if includeAgent {
		registerAgentRoutes(mux, c, false)
	}
	auth("POST /api/v1/nodes/{id}/metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input struct {
			Draft   NodeDraft    `json:"draft"`
			Version int64        `json:"version"`
			Billing *NodeBilling `json:"billing,omitempty"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateNodeLabels(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.Version, input.Draft, input.Billing))
	})
	for _, route := range []struct {
		path string
		get  func() []M
	}{{"nodes", v.Nodes}, {"operations", v.Operations}, {"alerts", v.Alerts}} {
		auth("GET /api/v1/"+route.path, func(w http.ResponseWriter, r *http.Request, a M) {
			f := filters(r)
			page := Paginate(route.get(), f)
			if route.path == "nodes" {
				if items, ok := page["items"].([]M); ok {
					c.geo().annotateNodes(items)
				}
			}
			jsonResponse(w, 200, page)
		})
	}
	auth("GET /api/v1/users", func(w http.ResponseWriter, r *http.Request, a M) {
		f := userFilters(r)
		jsonResponse(w, 200, PaginateUsers(v.Users(), f))
	})
	auth("GET /api/v1/nodes/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		node := v.Node(r.PathValue("id"))
		c.geo().annotateNode(node)
		jsonResponse(w, 200, node)
	})
	auth("GET /api/v1/users/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.User(r.PathValue("id")))
	})
	auth("GET /api/v1/operations/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.Operation(r.PathValue("id")))
	})
	auth("POST /api/v1/operations/{id}/retry", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.RetryOperation(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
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
	auth("POST /api/v1/nodes/{id}/failover/clear", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.ClearNodeFailover(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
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
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		var input struct {
			PreviousLedgerID string `json:"previous_ledger_id"`
			LedgerID         string `json:"ledger_id"`
		}
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ReplaceNodeLedger(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input.PreviousLedgerID, input.LedgerID))
	})
	auth("POST /api/v1/nodes/{id}/tls-check", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		jsonResponse(w, 200, c.CheckNodeTLS(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("POST /api/v1/nodes/{id}/probe", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		jsonResponse(w, 200, c.ProbeNodeEndpoints(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("GET /api/v1/nodes/{id}/probe/history", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeProbeHistory(r.PathValue("id")))
	})
	auth("GET /api/v1/nodes/{id}/config/history", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.NodeConfigHistory(r.PathValue("id")))
	})
	auth("POST /api/v1/nodes/{id}/config/history/{historyId}/rollback", func(w http.ResponseWriter, r *http.Request, a M) {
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
	auth("POST /api/v1/nodes/{id}/route/simulate", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RouteSimulateInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SimulateNodeRoute(r.PathValue("id"), input))
	})
	auth("GET /api/v1/nodes/{id}/logs", func(w http.ResponseWriter, r *http.Request, a M) {
		limit := defaultNodeLogLines
		if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil {
				limit = n
			}
		}
		jsonResponse(w, 200, c.NodeLogs(r.PathValue("id"), limit, r.URL.Query().Get("level"), r.URL.Query().Get("q")))
	})
	auth("GET /api/v1/nodes/{id}/metrics", func(w http.ResponseWriter, r *http.Request, a M) {
		refresh := strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "1") || strings.EqualFold(strings.TrimSpace(r.URL.Query().Get("refresh")), "true")
		jsonResponse(w, 200, c.NodeHostMetrics(r.PathValue("id"), refresh))
	})
	auth("POST /api/v1/nodes/{id}/inbounds/{inboundId}/users", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UpdateInboundUsersInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.UpdateInboundUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), r.PathValue("inboundId"), input))
	})
	auth("GET /api/v1/groups", func(w http.ResponseWriter, r *http.Request, a M) { jsonResponse(w, 200, v.Groups()) })
	auth("POST /api/v1/groups", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SaveGroupInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.SaveGroup(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("DELETE /api/v1/groups/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.DeleteGroup(str(a["admin_id"]), r.PathValue("id")))
	})
	auth("POST /api/v1/users", func(w http.ResponseWriter, r *http.Request, a M) {
		var input CreateUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.CreateUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input, nil))
	})
	auth("POST /api/v1/users/batch", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BatchCreateUsersInput
		decode(requestBody(w, r, 256*1024), &input)
		jsonResponse(w, 202, c.BatchCreateUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/batch-metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BatchUserMetadataInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.BatchEditUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/batch-grants", func(w http.ResponseWriter, r *http.Request, a M) {
		var input BatchUserGrantsInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.BatchUpdateGrants(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/{id}/metadata", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UserMetadata
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.EditUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/archive", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ArchiveUsers
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ArchiveUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/delete", func(w http.ResponseWriter, r *http.Request, a M) {
		var input DeleteUsers
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.DeleteUsers(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	auth("POST /api/v1/users/{id}/subscription-reset", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ResetSubscription
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ResetSubscription(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/quota-reset", func(w http.ResponseWriter, r *http.Request, a M) {
		var input ResetUserQuota
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.ResetUserQuota(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/disable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input DisableUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.DisableUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/enable", func(w http.ResponseWriter, r *http.Request, a M) {
		var input EnableUser
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.EnableUser(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/rotate-credentials", func(w http.ResponseWriter, r *http.Request, a M) {
		var input RotateCredentials
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.RotateCredentials(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/grants/preview", func(w http.ResponseWriter, r *http.Request, a M) {
		var input GrantSelection
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.PreviewGrants(r.PathValue("id"), input))
	})
	auth("POST /api/v1/users/{id}/grants", func(w http.ResponseWriter, r *http.Request, a M) {
		var input UpdateGrants
		decode(requestBody(w, r), &input)
		jsonResponse(w, 202, c.UpdateGrants(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id"), input))
	})
	auth("GET /api/v1/users/{id}/audit", func(w http.ResponseWriter, r *http.Request, a M) {
		rows := []M{}
		transaction(s.ControlDB, false, func(d *DB) {
			userManagement(d, r.PathValue("id"))
			rows = d.Rows("SELECT action,summary,created_at FROM audit WHERE target_id=? ORDER BY id DESC LIMIT 30", r.PathValue("id"))
		})
		jsonResponse(w, 200, rows)
	})
	auth("GET /api/v1/users/{id}/traffic", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.UserTrafficDetail(r.PathValue("id"), r.URL.Query()))
	})
	auth("GET /api/v1/users/{id}/connections", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.UserConnectionsAudit(r.PathValue("id"), r.URL.Query(), c.geo()))
	})
	auth("GET /api/v1/users/{id}/connections/export", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(2 * time.Minute))
		v.ExportUserConnectionsCSV(w, r.PathValue("id"), r.URL.Query(), c.geo())
	})
	auth("GET /api/v1/users/{id}/subscription", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.Subscription(r.PathValue("id")))
	})
	auth("GET /api/v1/users/{id}/subscription/publications", func(w http.ResponseWriter, r *http.Request, a M) {
		var revision int64
		if values, ok := r.URL.Query()["revision"]; ok {
			var err error
			revision, err = strconv.ParseInt(values[0], 10, 64)
			if len(values) != 1 || err != nil || revision < 1 {
				fail("INVALID_REQUEST", "发布版本必须是正整数", 422)
			}
		}
		jsonResponse(w, 200, c.SubscriptionPublications(r.PathValue("id"), revision))
	})
	auth("GET /api/v1/users/{id}/subscription-access", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SubscriptionAccess(r.PathValue("id")))
	})
	auth("POST /api/v1/users/{id}/subscription-link", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.SubscriptionLink(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("POST /api/v1/users/{id}/subscription-preview", func(w http.ResponseWriter, r *http.Request, a M) {
		var input SubscriptionPreviewInput
		if r.ContentLength != 0 {
			decode(requestBody(w, r), &input)
		}
		jsonResponse(w, 200, c.PreviewSubscription(r.PathValue("id"), input))
	})
	auth("GET /api/v1/requests/{key}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.FindRequest(str(a["admin_id"]), r.PathValue("key")))
	})
	auth("POST /api/v1/alerts/{id}/ack", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, c.Acknowledge(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), r.PathValue("id")))
	})
	auth("POST /api/v1/alerts/ack-batch", func(w http.ResponseWriter, r *http.Request, a M) {
		var input AckAlertsBatchInput
		decode(requestBody(w, r), &input)
		jsonResponse(w, 200, c.AcknowledgeBatch(str(a["admin_id"]), r.Header.Get("Idempotency-Key"), input))
	})
	assetServer := http.StripPrefix("/assets/", http.FileServer(http.Dir(filepath.Join(s.WebDir, "assets"))))
	mux.Handle("GET /assets/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", "Accept-Encoding")
		assetServer.ServeHTTP(&immutableAssetWriter{ResponseWriter: w}, r)
	}))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/s/") {
			fail("NOT_FOUND", "页面不存在", 404)
		}
		path := filepath.Join(s.WebDir, "index.html")
		if r.URL.Path == "/favicon.svg" {
			path = filepath.Join(s.WebDir, "favicon.svg")
		}
		if _, e := os.Stat(path); e != nil {
			fail("NOT_FOUND", "页面不存在", 404)
		}
		http.ServeFile(w, r, path)
	})
	if !includeAgent {
		return protectWithSettings(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/agent" || strings.HasPrefix(r.URL.Path, "/api/v1/agent/") {
				fail("NOT_FOUND", "页面不存在", 404)
			}
			mux.ServeHTTP(w, r)
		}), &s)
	}
	return protectWithSettings(mux, &s)
}

func agentPeerCheck(c *Control, r *http.Request, directOnly bool) string {
	s := c.Settings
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
		if !c.allowsAgentPeer(peerAddr.String()) {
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
		if realAddr == peerAddr || s.trustsProxy(realAddr) || realAddr.IsLoopback() || !c.allowsAgentPeer(realAddr.String()) {
			fail("AGENT_ORIGIN_REJECTED", "仅允许受控管理网络接入 Agent", 403)
		}
		return realAddr.String()
	}
	if peerAddr.IsLoopback() && hasProxyHeaders {
		fail("AGENT_ORIGIN_REJECTED", "禁止经未受信任代理访问 Agent 控制通道", 403)
	}
	if !c.allowsAgentPeer(peerAddr.String()) {
		fail("AGENT_ORIGIN_REJECTED", "仅允许受控管理网络接入 Agent", 403)
	}
	return peerAddr.String()
}

func registerAgentRoutes(mux *http.ServeMux, c *Control, directOnly bool) {
	agentPeer := func(r *http.Request) string { return agentPeerCheck(c, r, directOnly) }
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

func isCrawlerUA(ua string) bool {
	low := strings.ToLower(ua)
	for _, bot := range []string{
		"telegrambot", "whatsapp", "twitterbot", "facebookexternalhit",
		"discordbot", "slackbot", "linkedinbot", "googlebot",
		"bingbot", "baiduspider", "yandexbot", "petalbot",
		"bytespider", "semrushbot", "ahrefsbot",
	} {
		if strings.Contains(low, bot) {
			return true
		}
	}
	return false
}

func negotiateSubscriptionFile(r *http.Request) string {
	switch strings.ToLower(strings.TrimSpace(r.URL.Query().Get("format"))) {
	case "":
	case "surge", "surge.conf":
		return "surge.conf"
	case "mihomo", "mihomo.yaml":
		return "mihomo.yaml"
	case "clash", "clash.yaml", "full":
		return "clash.yaml"
	case "proxies", "proxies.yaml", "substore":
		return "proxies.yaml"
	case "sing-box", "singbox", "sing-box.json":
		return "sing-box.json"
	case "singbox-profile", "sing-box-profile", "sing-box-profile.json":
		return "sing-box-profile.json"
	case "v2ray", "shadowrocket", "base64", "v2ray.txt":
		return "v2ray.txt"
	default:
		fail("INVALID_REQUEST", "不支持的订阅格式参数", 422)
	}
	ua := strings.ToLower(r.UserAgent())
	switch {
	case strings.Contains(ua, "surge"):
		return "surge.conf"
	case strings.Contains(ua, "clash"), strings.Contains(ua, "mihomo"), strings.Contains(ua, "stash"),
		strings.Contains(ua, "flclash"), strings.Contains(ua, "nyanpasu"), strings.Contains(ua, "verge"):
		return "mihomo.yaml"
	case strings.Contains(ua, "sing-box"), strings.Contains(ua, "singbox"), strings.Contains(ua, "sfa"),
		strings.Contains(ua, "sfi"), strings.Contains(ua, "sfm"), strings.Contains(ua, "hiddify"),
		strings.Contains(ua, "nekobox"), strings.Contains(ua, "nekoray"):
		return "sing-box.json"
	case strings.Contains(ua, "shadowrocket"), strings.Contains(ua, "quantumult"), strings.Contains(ua, "v2ray"),
		strings.Contains(ua, "loon"), strings.Contains(ua, "karing"), strings.Contains(ua, "streisand"):
		return "v2ray.txt"
	default:
		return "mihomo.yaml"
	}
}

func publicClientIP(r *http.Request, trustedProxies []string) string {
	if len(trustedProxies) > 0 {
		return clientAddress(Settings{TrustedProxies: trustedProxies}, r)
	}
	addr := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return host
	}
	return addr
}

func PublicAPI(root string) http.Handler {
	return PublicAPIWithOptions(
		PublicStore{Root: root, AccessDir: env("SBCTL_ACCESS_DIR", "")},
		parseCommaList(env("SBCTL_TRUSTED_PROXIES", "")),
	)
}

func PublicAPIWithOptions(store PublicStore, trustedProxies []string) http.Handler {
	limiter := newPublicRateLimiter(30, 60)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		jsonResponse(w, 200, M{"status": "ok", "version": Version, "language": "go"})
	})
	recordAccessSafe := func(tok, ip, ua, format, status string) {
		globalMetrics.observeSub(format, status)
		if err := Attempt(func() { store.RecordAccessAsync(tok, ip, ua, format, status) }); err != nil {
			logInternalError("subscription_access", err)
		}
	}
	checkPublicLimit := func(w http.ResponseWriter, ip string) bool {
		if !limiter.allow(loginSource(ip)) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "429 Too Many Requests", http.StatusTooManyRequests)
			return false
		}
		return true
	}
	serveSub := func(w http.ResponseWriter, r *http.Request, tok, requested string) {
		ua := r.UserAgent()
		ip := publicClientIP(r, trustedProxies)
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if !checkPublicLimit(w, ip) {
			return
		}
		if isCrawlerUA(ua) {
			logFormat := "adaptive"
			if requested != "" {
				if contains(subscriptionFiles, requested) {
					logFormat = requested
				} else {
					logFormat = "invalid"
				}
			}
			recordAccessSafe(tok, ip, ua, logFormat, "blocked_bot")
			http.Error(w, "403 Forbidden: crawler access is blocked", http.StatusForbidden)
			return
		}
		name := requested
		if name == "" {
			name = negotiateSubscriptionFile(r)
		}
		b, meta := store.ReadWithMeta(tok, name)
		if filter := parseSubscriptionFilter(r.URL.Query()); filter.Active() {
			b, _, _ = filterSubscriptionContent(name, b, store.ReadInternalMeta(tok), filter)
		}
		recordAccessSafe(tok, ip, ua, name, "delivered")
		contentType := "text/plain; charset=utf-8"
		switch {
		case strings.HasSuffix(name, ".json"):
			contentType = "application/json; charset=utf-8"
		case strings.HasSuffix(name, ".yaml"):
			contentType = "text/yaml; charset=utf-8"
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", `attachment; filename="`+name+`"`)
		w.Header().Set("Profile-Update-Interval", "24")
		if ui := str(meta["userinfo"]); ui != "" {
			w.Header().Set("Subscription-Userinfo", ui)
		}
		_, _ = w.Write(b)
	}
	mux.HandleFunc("GET /s/{token}", func(w http.ResponseWriter, r *http.Request) {
		serveSub(w, r, r.PathValue("token"), "")
	})
	mux.HandleFunc("GET /s/{token}/portal", func(w http.ResponseWriter, r *http.Request) {
		tok := r.PathValue("token")
		ua := r.UserAgent()
		ip := publicClientIP(r, trustedProxies)
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if !checkPublicLimit(w, ip) {
			return
		}
		if isCrawlerUA(ua) {
			recordAccessSafe(tok, ip, ua, "portal", "blocked_bot")
			http.Error(w, "403 Forbidden: crawler access is blocked", http.StatusForbidden)
			return
		}
		meta, entries := store.ReadPortalInfo(tok)
		recordAccessSafe(tok, ip, ua, "portal", "delivered")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		_, _ = w.Write(renderSubscriptionPortalHTML(r, tok, meta, entries, trustedProxies...))
	})
	mux.HandleFunc("GET /s/{token}/qr.svg", func(w http.ResponseWriter, r *http.Request) {
		tok := r.PathValue("token")
		ua := r.UserAgent()
		ip := publicClientIP(r, trustedProxies)
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if !checkPublicLimit(w, ip) {
			return
		}
		if isCrawlerUA(ua) {
			http.Error(w, "403 Forbidden: crawler access is blocked", http.StatusForbidden)
			return
		}
		svg := renderPortalQRSVG(r, tok, store, trustedProxies...)
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(svg)
	})
	mux.HandleFunc("GET /s/{token}/{filename}", func(w http.ResponseWriter, r *http.Request) {
		serveSub(w, r, r.PathValue("token"), r.PathValue("filename"))
	})
	pubSettings := &Settings{TrustedProxies: trustedProxies}
	return protectWithSettings(mux, pubSettings)
}

type immutableAssetWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func (w *immutableAssetWriter) WriteHeader(code int) {
	if !w.wroteHeader {
		w.wroteHeader = true
		if code == http.StatusOK {
			w.ResponseWriter.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else {
			w.ResponseWriter.Header().Set("Cache-Control", "no-store")
		}
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *immutableAssetWriter) Write(p []byte) (int, error) {
	if !w.wroteHeader {
		w.WriteHeader(http.StatusOK)
	}
	return w.ResponseWriter.Write(p)
}

type publicTokenBucket struct {
	tokens float64
	last   time.Time
}

type publicRateLimiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*publicTokenBucket
	lastGC  time.Time
}

func newPublicRateLimiter(rate, burst float64) *publicRateLimiter {
	return &publicRateLimiter{rate: rate, burst: burst, buckets: map[string]*publicTokenBucket{}, lastGC: time.Now()}
}

func (l *publicRateLimiter) allow(key string) bool {
	nowTime := time.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if nowTime.Sub(l.lastGC) > 5*time.Minute && len(l.buckets) > 1000 {
		for k, b := range l.buckets {
			if nowTime.Sub(b.last) > 5*time.Minute {
				delete(l.buckets, k)
			}
		}
		l.lastGC = nowTime
	}
	b := l.buckets[key]
	if b == nil {
		b = &publicTokenBucket{tokens: l.burst, last: nowTime}
		l.buckets[key] = b
	}
	elapsed := nowTime.Sub(b.last).Seconds()
	if elapsed > 0 {
		b.tokens = min(l.burst, b.tokens+elapsed*l.rate)
		b.last = nowTime
	}
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}
