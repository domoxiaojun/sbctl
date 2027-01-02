package publicstore

import (
	"net"
	"net/http"
	"net/netip"
	"sbctl/internal/subrender"
	"strings"
	"sync"
	"time"
)

type tokenBucket struct {
	tokens float64
	last   time.Time
}

type rateLimiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*tokenBucket
	lastGC  time.Time
}

func newRateLimiter(rate, burst float64) *rateLimiter {
	return &rateLimiter{rate: rate, burst: burst, buckets: map[string]*tokenBucket{}, lastGC: time.Now()}
}

func (l *rateLimiter) allow(key string) bool {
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
		b = &tokenBucket{tokens: l.burst, last: nowTime}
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

func rateLimitSourceKey(client string) string {
	a, err := netip.ParseAddr(client)
	if err != nil {
		return client
	}
	if a = a.Unmap(); a.Is6() {
		p, _ := a.Prefix(64)
		return p.Masked().String()
	}
	return a.String()
}

func IsCrawlerUA(ua string) bool {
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

func resolveClientIP(r *http.Request, trustedProxies []string) string {
	remote := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(remote); err == nil {
		remote = h
	}
	if !isTrustedProxyAddr(r.RemoteAddr, trustedProxies) {
		return remote
	}
	if xff := strings.TrimSpace(r.Header.Get("X-Forwarded-For")); xff != "" {
		parts := strings.Split(xff, ",")
		for i := len(parts) - 1; i >= 0; i-- {
			cand := strings.TrimSpace(parts[i])
			if cand == "" {
				continue
			}
			if !isTrustedProxyAddr(cand, trustedProxies) {
				if addr, err := netip.ParseAddr(cand); err == nil {
					return addr.Unmap().String()
				}
				return cand
			}
		}
	}
	if xrip := strings.TrimSpace(r.Header.Get("X-Real-IP")); xrip != "" {
		if addr, err := netip.ParseAddr(xrip); err == nil {
			return addr.Unmap().String()
		}
	}
	return remote
}

type HandlerOptions struct {
	Version        string
	TrustedProxies []string
	ClientIP       func(r *http.Request, trusted []string) string
	Wrap           func(next http.Handler, trusted []string) http.Handler
}

func NewHandler(store PublicStore, opts HandlerOptions) http.Handler {
	limiter := newRateLimiter(30, 60)
	mux := http.NewServeMux()
	clientIPFn := opts.ClientIP
	if clientIPFn == nil {
		clientIPFn = resolveClientIP
	}
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(canonical(M{"status": "ok", "version": opts.Version, "language": "go"}))
	})
	recordAccessSafe := func(tok, ip, ua, format, status string) {
		notifyObserveSub(format, status)
		if err := Attempt(func() { store.RecordAccessAsync(tok, ip, ua, format, status) }); err != nil {
			notifyError("subscription_access", err)
		}
	}
	checkPublicLimit := func(w http.ResponseWriter, ip string) bool {
		if !limiter.allow(rateLimitSourceKey(ip)) {
			w.Header().Set("Retry-After", "5")
			http.Error(w, "429 Too Many Requests", http.StatusTooManyRequests)
			return false
		}
		return true
	}
	serveSub := func(w http.ResponseWriter, r *http.Request, tok, requested string) {
		ua := r.UserAgent()
		ip := clientIPFn(r, opts.TrustedProxies)
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if !checkPublicLimit(w, ip) {
			return
		}
		if IsCrawlerUA(ua) {
			logFormat := "adaptive"
			if requested != "" {
				if contains(subrender.SubscriptionFiles, requested) {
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
			name = subrender.NegotiateFile(r)
		}
		b, meta := store.ReadWithMeta(tok, name)
		if filter := subrender.ParseFilter(r.URL.Query()); filter.Active() {
			b, _, _ = subrender.FilterContent(name, b, store.ReadInternalMeta(tok), filter)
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
		ip := clientIPFn(r, opts.TrustedProxies)
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if !checkPublicLimit(w, ip) {
			return
		}
		if IsCrawlerUA(ua) {
			recordAccessSafe(tok, ip, ua, "portal", "blocked_bot")
			http.Error(w, "403 Forbidden: crawler access is blocked", http.StatusForbidden)
			return
		}
		meta, entries := store.ReadPortalInfo(tok)
		recordAccessSafe(tok, ip, ua, "portal", "delivered")
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		_, _ = w.Write(RenderPortalHTML(r, tok, meta, entries, opts.TrustedProxies...))
	})
	mux.HandleFunc("GET /s/{token}/qr.svg", func(w http.ResponseWriter, r *http.Request) {
		tok := r.PathValue("token")
		ua := r.UserAgent()
		ip := clientIPFn(r, opts.TrustedProxies)
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
		if !checkPublicLimit(w, ip) {
			return
		}
		if IsCrawlerUA(ua) {
			http.Error(w, "403 Forbidden: crawler access is blocked", http.StatusForbidden)
			return
		}
		svg := RenderPortalQRSVG(r, tok, store, opts.TrustedProxies...)
		w.Header().Set("Content-Type", "image/svg+xml; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(svg)
	})
	mux.HandleFunc("GET /s/{token}/{filename}", func(w http.ResponseWriter, r *http.Request) {
		serveSub(w, r, r.PathValue("token"), r.PathValue("filename"))
	})
	if opts.Wrap != nil {
		return opts.Wrap(mux, opts.TrustedProxies)
	}
	return mux
}
