package sbctl

import (
	"net"
	"net/http"
	"strings"
)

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
	serveSub := func(w http.ResponseWriter, r *http.Request, tok, requested string) {
		ua := r.UserAgent()
		ip := publicClientIP(r, trustedProxies)
		w.Header().Set("X-Robots-Tag", "noindex, nofollow")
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
			w.Header().Add("Vary", "User-Agent")
			name = negotiateSubscriptionFile(r)
		}
		filter := parseSubscriptionFilter(r.URL.Query())
		filterSuffix := ""
		if filter.Active() {
			filterSuffix = hash([]byte(r.URL.RawQuery))[:16]
		}
		b, meta, notModified := store.ReadConditional(tok, name, r.Header.Get("If-None-Match"), filterSuffix)
		if ui := str(meta["userinfo"]); ui != "" {
			w.Header().Set("Subscription-Userinfo", ui)
		}
		if etag := str(meta["etag"]); etag != "" {
			w.Header().Set("ETag", etag)
			w.Header().Set("Cache-Control", "private, no-store, no-transform")
		}
		w.Header().Set("Profile-Update-Interval", "24")
		if notModified {
			recordAccessSafe(tok, ip, ua, name, "delivered")
			w.WriteHeader(http.StatusNotModified)
			return
		}
		if filter.Active() {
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
		_, _ = w.Write(b)
	}
	mux.HandleFunc("GET /s/{token}", func(w http.ResponseWriter, r *http.Request) {
		serveSub(w, r, r.PathValue("token"), "")
	})
	mux.HandleFunc("GET /s/{token}/{filename}", func(w http.ResponseWriter, r *http.Request) {
		serveSub(w, r, r.PathValue("token"), r.PathValue("filename"))
	})
	return protect(mux)
}
