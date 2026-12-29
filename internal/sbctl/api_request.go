package sbctl

import (
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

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
