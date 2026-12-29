package sbctl

import (
	"crypto/hmac"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

func API(c *Control) http.Handler {
	return buildAPI(c, true)
}

func AdminOnlyAPI(c *Control) http.Handler {
	return buildAPI(c, false)
}

type adminRoute func(string, func(http.ResponseWriter, *http.Request, M))

func buildAPI(c *Control, includeAgent bool) http.Handler {
	mux := http.NewServeMux()
	s := c.Settings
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
			hasProxyHeaders := r.Header.Get("X-Forwarded-For") != "" || r.Header.Get("X-Real-IP") != "" || r.Header.Get("Forwarded") != ""
			host := strings.TrimSpace(r.RemoteAddr)
			if h, _, err := net.SplitHostPort(host); err == nil {
				host = h
			}
			if addr, err := netip.ParseAddr(host); err == nil && addr.Unmap().IsLoopback() && !hasProxyHeaders {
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
	auth("POST /api/v1/system/backup", func(w http.ResponseWriter, r *http.Request, a M) {
		_ = http.NewResponseController(w).SetWriteDeadline(time.Now().Add(5 * time.Minute))
		jsonResponse(w, 201, c.TriggerBackup(str(a["admin_id"]), r.Header.Get("Idempotency-Key")))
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
	auth("DELETE /api/v1/session", func(w http.ResponseWriter, r *http.Request, a M) {
		c.clearEphemeralForActor(str(a["admin_id"]))
		Logout(s, cookie(r))
		http.SetCookie(w, &http.Cookie{Name: CookieName, MaxAge: -1, HttpOnly: true, Secure: s.SecureCookie, SameSite: http.SameSiteStrictMode, Path: "/"})
		w.WriteHeader(204)
	})

	v := Views{s}
	registerTrafficRoutes(auth, c)
	registerNodeRoutes(auth, c, includeAgent)
	if includeAgent {
		registerAgentRoutes(mux, c, false)
	}
	for _, route := range []struct {
		path string
		get  func() []M
	}{{"nodes", v.Nodes}, {"users", v.Users}, {"operations", v.Operations}, {"alerts", v.Alerts}} {
		auth("GET /api/v1/"+route.path, func(w http.ResponseWriter, r *http.Request, a M) {
			f := filters(r)
			jsonResponse(w, 200, Paginate(route.get(), f))
		})
	}
	auth("GET /api/v1/nodes/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.Node(r.PathValue("id")))
	})
	auth("GET /api/v1/users/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.User(r.PathValue("id")))
	})
	auth("GET /api/v1/operations/{id}", func(w http.ResponseWriter, r *http.Request, a M) {
		jsonResponse(w, 200, v.Operation(r.PathValue("id")))
	})
	registerUserRoutes(auth, c)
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
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		assetServer.ServeHTTP(w, r)
	}))
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") || strings.HasPrefix(r.URL.Path, "/s/") {
			fail("NOT_FOUND", "页面不存在", 404)
		}
		path := filepath.Join(s.WebDir, "index.html")
		if r.URL.Path == "/favicon.svg" {
			path = filepath.Join(s.WebDir, "favicon.svg")
		} else if r.URL.Path == "/theme-init.js" {
			path = filepath.Join(s.WebDir, "theme-init.js")
			w.Header().Set("Cache-Control", "public, max-age=3600")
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
