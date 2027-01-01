package sbctl

import (
	"bytes"
	"compress/gzip"
	"crypto/hmac"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

var gzipWriterPool = sync.Pool{
	New: func() any {
		w, _ := gzip.NewWriterLevel(io.Discard, gzip.BestSpeed)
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
	// /assets/ is handled by the pre-compressed immutable asset cache.
	// Never compress SSE streams, auth/token endpoints or public subscriptions (BREACH defense), agent polling, or already-compressed binaries.
	if strings.HasPrefix(p, "/assets/") || strings.HasSuffix(p, "/stream") || strings.HasSuffix(p, "/download") || strings.HasPrefix(p, "/api/v1/session") || strings.HasPrefix(p, "/api/v1/agent/") || strings.HasPrefix(p, "/s/") || strings.Contains(p, "/subscription-link") || strings.Contains(p, "/subscription-preview") {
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

func shouldETagAPIRequest(r *http.Request) bool {
	if r.Method != http.MethodGet {
		return false
	}
	p := r.URL.Path
	if !strings.HasPrefix(p, "/api/v1/") {
		return false
	}
	if strings.HasSuffix(p, "/stream") || strings.HasSuffix(p, "/download") || strings.HasSuffix(p, ".csv") || strings.HasSuffix(p, "/export") || strings.HasPrefix(p, "/api/v1/session") || strings.HasPrefix(p, "/api/v1/agent/") {
		return false
	}
	return true
}

// stripVolatileAsOf masks the ephemeral `"as_of":"..."` timestamp before computing
// a weak ETag so polling unchanged endpoints returns 304 Not Modified.
func weakETagForJSON(body []byte) string {
	const needle = `"as_of":"`
	idx := bytes.Index(body, []byte(needle))
	if idx < 0 {
		return `W/"` + hash(body)[:16] + `"`
	}
	valStart := idx + len(needle)
	relEnd := bytes.IndexByte(body[valStart:], '"')
	if relEnd < 0 {
		return `W/"` + hash(body)[:16] + `"`
	}
	valEnd := valStart + relEnd
	var norm bytes.Buffer
	norm.Grow(len(body) - (valEnd - valStart))
	norm.Write(body[:valStart])
	norm.Write(body[valEnd:])
	return `W/"` + hash(norm.Bytes())[:16] + `"`
}

func etagMatches(headerVal, etag string) bool {
	if headerVal == "" || etag == "" {
		return false
	}
	stripWeak := func(s string) string {
		s = strings.TrimSpace(s)
		return strings.TrimPrefix(s, "W/")
	}
	want := stripWeak(etag)
	for _, part := range strings.Split(headerVal, ",") {
		p := strings.TrimSpace(part)
		if p == "*" || stripWeak(p) == want {
			return true
		}
	}
	return false
}

const maxETagBufferBytes = 2 << 20

type etagResponseWriter struct {
	http.ResponseWriter
	inm         string
	status      int
	buf         bytes.Buffer
	passthrough bool
	wroteHeader bool
}

func (e *etagResponseWriter) Unwrap() http.ResponseWriter { return e.ResponseWriter }

func (e *etagResponseWriter) WriteHeader(code int) {
	if e.wroteHeader {
		return
	}
	e.wroteHeader = true
	e.status = code
	ct := e.ResponseWriter.Header().Get("Content-Type")
	if code != http.StatusOK || !strings.Contains(ct, "application/json") || e.ResponseWriter.Header().Get("ETag") != "" {
		e.passthrough = true
		e.ResponseWriter.WriteHeader(code)
	}
}

func (e *etagResponseWriter) Write(p []byte) (int, error) {
	if !e.wroteHeader {
		e.WriteHeader(http.StatusOK)
	}
	if e.passthrough {
		return e.ResponseWriter.Write(p)
	}
	if e.buf.Len()+len(p) > maxETagBufferBytes {
		e.passthrough = true
		e.ResponseWriter.WriteHeader(e.status)
		if e.buf.Len() > 0 {
			if _, err := e.ResponseWriter.Write(e.buf.Bytes()); err != nil {
				return 0, err
			}
			e.buf.Reset()
		}
		return e.ResponseWriter.Write(p)
	}
	return e.buf.Write(p)
}

func (e *etagResponseWriter) finish() {
	if e.passthrough || !e.wroteHeader {
		return
	}
	body := e.buf.Bytes()
	etag := weakETagForJSON(body)
	e.ResponseWriter.Header().Set("ETag", etag)
	if etagMatches(e.inm, etag) {
		e.ResponseWriter.Header().Del("Content-Type")
		e.ResponseWriter.Header().Del("Content-Length")
		e.ResponseWriter.WriteHeader(http.StatusNotModified)
		return
	}
	e.ResponseWriter.WriteHeader(e.status)
	_, _ = e.ResponseWriter.Write(body)
}

func routeStateScopes(p string) []string {
	switch {
	case strings.HasPrefix(p, "/api/v1/nodes"), strings.HasPrefix(p, "/api/v1/node-jobs"), strings.HasPrefix(p, "/api/v1/routing"), strings.HasPrefix(p, "/api/v1/external-outbounds"):
		return []string{"overview", "nodes", "operations"}
	case strings.HasPrefix(p, "/api/v1/users"), strings.HasPrefix(p, "/api/v1/groups"), strings.HasPrefix(p, "/api/v1/user-plans"):
		return []string{"overview", "users", "operations"}
	case strings.HasPrefix(p, "/api/v1/alerts"):
		return []string{"overview", "alerts"}
	case strings.HasPrefix(p, "/api/v1/operations"):
		return []string{"overview", "operations"}
	case strings.HasPrefix(p, "/api/v1/system"):
		return []string{"overview", "system"}
	default:
		return []string{"overview"}
	}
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
		var etw *etagResponseWriter
		if shouldETagAPIRequest(r) {
			etw = &etagResponseWriter{ResponseWriter: target, inm: r.Header.Get("If-None-Match")}
			target = etw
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
				errTarget := target
				if etw != nil {
					etw.passthrough = true
					errTarget = etw.ResponseWriter
				}
				jsonResponse(errTarget, f.Status, f)
			}
		}
		if etw != nil {
			etw.finish()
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
		case r.URL.Path == "/healthz" || r.URL.Path == "/readyz" || r.URL.Path == "/api/v1/agent/poll" || strings.HasPrefix(r.URL.Path, "/assets/"):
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
	return parseListFilters(r, false, false)
}

func nodeFilters(r *http.Request) Filters {
	return parseListFilters(r, false, true)
}

func userFilters(r *http.Request) Filters {
	return parseListFilters(r, true, true)
}

func parseListFilters(r *http.Request, allowUserExtra, allowView bool) Filters {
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
		case "view":
			if !allowView {
				fail("INVALID_REQUEST", "未知筛选参数", 422)
			}
			if !contains([]string{"", "summary"}, v[0]) {
				fail("INVALID_REQUEST", "视图模式无效", 422)
			}
			f.View = v[0]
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
	maxPageSize := 50
	if f.View == "summary" {
		maxPageSize = 500
	}
	if f.Page < 1 || f.Page > 100000 || f.PageSize < 1 || f.PageSize > maxPageSize || utf8.RuneCountInString(f.Q) > 100 || utf8.RuneCountInString(f.Status) > 32 || utf8.RuneCountInString(f.Region) > 80 || !contains([]string{"name", "bytes", "created"}, f.Sort) {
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

type apiRouter struct {
	mux          *http.ServeMux
	c            *Control
	s            Settings
	v            Views
	includeAgent bool
}

func (rt *apiRouter) auth(pattern string, fn func(http.ResponseWriter, *http.Request, M)) {
	rt.mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
		t := cookie(r)
		a := Authenticate(rt.s, t)
		isMutation := r.Method != "GET" && r.Method != "HEAD"
		if isMutation {
			origin(rt.s, r)
			if !hmac.Equal([]byte(r.Header.Get("X-CSRF-Token")), []byte(rt.c.Vault.CSRF(t))) {
				fail("CSRF_REJECTED", "会话校验失败，请刷新后重试", 403)
			}
		}
		fn(w, r, a)
		if isMutation {
			rt.c.hub().NotifyStateChange(routeStateScopes(r.URL.Path)...)
		}
	})
}

func buildAPI(c *Control, includeAgent bool) http.Handler {
	mux := http.NewServeMux()
	s := c.Settings
	rt := &apiRouter{mux: mux, c: c, s: s, v: Views{s}, includeAgent: includeAgent}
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

	rt.registerSessionRoutes()
	rt.registerSystemRoutes()
	rt.registerSettingsAndOpsRoutes()
	rt.registerTrafficRoutes()
	rt.registerNodeRoutes()
	rt.registerRoutingAndOutboundRoutes()
	rt.registerUserGroupRoutes()
	if includeAgent {
		registerAgentRoutes(mux, c, false)
	}

	assetsDir := filepath.Join(s.WebDir, "assets")
	mux.Handle("GET /assets/", newCachedAssetHandler(assetsDir))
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
	mux.HandleFunc("POST /api/v1/agent/join", func(w http.ResponseWriter, r *http.Request) {
		client := agentPeer(r)
		var input M
		decode(requestBody(w, r), &input)
		jsonResponse(w, 201, c.AgentJoin(input, client))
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
	case "surge-profile", "surge-profile.conf":
		return "surge-profile.conf"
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
		return "clash.yaml"
	case strings.Contains(ua, "sing-box"), strings.Contains(ua, "singbox"), strings.Contains(ua, "sfa"),
		strings.Contains(ua, "sfi"), strings.Contains(ua, "sfm"), strings.Contains(ua, "hiddify"),
		strings.Contains(ua, "nekobox"), strings.Contains(ua, "nekoray"):
		return "sing-box-profile.json"
	case strings.Contains(ua, "shadowrocket"), strings.Contains(ua, "quantumult"), strings.Contains(ua, "v2ray"),
		strings.Contains(ua, "loon"), strings.Contains(ua, "karing"), strings.Contains(ua, "streisand"):
		return "v2ray.txt"
	default:
		return "clash.yaml"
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

type cachedAssetEntry struct {
	inode       uint64
	size        int64
	modNano     int64
	contentType string
	etag        string
	raw         []byte
	gz          []byte
}

func isCompressibleAssetExt(ext string) bool {
	switch strings.ToLower(ext) {
	case ".js", ".mjs", ".css", ".svg", ".json", ".html", ".txt", ".map":
		return true
	default:
		return false
	}
}

func newCachedAssetHandler(assetsDir string) http.Handler {
	const (
		maxAssetCacheBytes   = 16 << 20
		maxAssetCacheEntries = 256
		maxSingleCachedAsset = 4 << 20
	)
	fallback := http.StripPrefix("/assets/", http.FileServer(http.Dir(assetsDir)))
	var mu sync.RWMutex
	entries := map[string]*cachedAssetEntry{}
	var order []string
	totalBytes := 0
	absRoot, _ := filepath.Abs(assetsDir)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rel := strings.TrimPrefix(r.URL.Path, "/assets/")
		cleanRel := strings.TrimPrefix(path.Clean("/"+rel), "/")
		if cleanRel == "" || cleanRel == "." || strings.Contains(cleanRel, "..") || strings.ContainsAny(cleanRel, "\\\x00") {
			w.Header().Add("Vary", "Accept-Encoding")
			fallback.ServeHTTP(&immutableAssetWriter{ResponseWriter: w}, r)
			return
		}
		diskPath := filepath.Join(absRoot, filepath.FromSlash(cleanRel))
		if absRoot != "" && !strings.HasPrefix(diskPath, absRoot+string(filepath.Separator)) {
			http.NotFound(w, r)
			return
		}
		mu.RLock()
		cached := entries[cleanRel]
		mu.RUnlock()
		if cached == nil {
			info, err := os.Stat(diskPath)
			if err != nil || info.IsDir() || info.Size() > maxSingleCachedAsset {
				w.Header().Add("Vary", "Accept-Encoding")
				fallback.ServeHTTP(&immutableAssetWriter{ResponseWriter: w}, r)
				return
			}
			raw, err := os.ReadFile(diskPath)
			if err != nil {
				w.Header().Add("Vary", "Accept-Encoding")
				fallback.ServeHTTP(&immutableAssetWriter{ResponseWriter: w}, r)
				return
			}
			ext := filepath.Ext(cleanRel)
			ct := mime.TypeByExtension(ext)
			if ct == "" {
				ct = http.DetectContentType(raw)
			}
			var gz []byte
			if isCompressibleAssetExt(ext) && len(raw) >= 256 {
				var buf bytes.Buffer
				if gw, gErr := gzip.NewWriterLevel(&buf, gzip.DefaultCompression); gErr == nil {
					if _, wErr := gw.Write(raw); wErr == nil && gw.Close() == nil && buf.Len() < len(raw) {
						gz = buf.Bytes()
					}
				}
			}
			etag := `"` + hash(raw)[:16] + `"`
			entry := &cachedAssetEntry{
				inode:       inode(info),
				size:        info.Size(),
				modNano:     info.ModTime().UnixNano(),
				contentType: ct,
				etag:        etag,
				raw:         raw,
				gz:          gz,
			}
			entrySize := len(raw) + len(gz)
			mu.Lock()
			if existing := entries[cleanRel]; existing != nil {
				cached = existing
			} else {
				for len(order) > 0 && (len(order) >= maxAssetCacheEntries || totalBytes+entrySize > maxAssetCacheBytes) {
					old := order[0]
					order = order[1:]
					if prev := entries[old]; prev != nil {
						totalBytes -= len(prev.raw) + len(prev.gz)
						delete(entries, old)
					}
				}
				entries[cleanRel] = entry
				order = append(order, cleanRel)
				totalBytes += entrySize
				cached = entry
			}
			mu.Unlock()
		}

		h := w.Header()
		h.Set("Content-Type", cached.contentType)
		h.Set("Cache-Control", "public, max-age=31536000, immutable")
		h.Set("ETag", cached.etag)
		h.Add("Vary", "Accept-Encoding")
		if inm := r.Header.Get("If-None-Match"); inm != "" && (inm == cached.etag || strings.Contains(inm, cached.etag)) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if len(cached.gz) > 0 && strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
			h.Set("Content-Encoding", "gzip")
			h.Set("Content-Length", strconv.Itoa(len(cached.gz)))
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write(cached.gz)
			return
		}
		h.Set("Content-Length", strconv.Itoa(len(cached.raw)))
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(cached.raw)
	})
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
