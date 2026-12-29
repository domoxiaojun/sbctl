package sbctl

import (
	"bytes"
	"net/http"
	"net/http/httptest"
)

func agentHTTPRequest(handler http.Handler) func(string, string, any, string, string, string, string, string, *http.Cookie) *httptest.ResponseRecorder {
	return func(method, path string, body any, peer, bearerTok, origin, csrf, key string, cookie *http.Cookie) *httptest.ResponseRecorder {
		var r *http.Request
		if body != nil {
			r = httptest.NewRequest(method, path, bytes.NewReader(canonical(body)))
			r.Header.Set("Content-Type", "application/json")
		} else {
			r = httptest.NewRequest(method, path, nil)
		}
		r.RemoteAddr = peer
		if bearerTok != "" {
			r.Header.Set("Authorization", "Bearer "+bearerTok)
		}
		if origin != "" {
			r.Header.Set("Origin", origin)
		}
		if csrf != "" {
			r.Header.Set("X-CSRF-Token", csrf)
		}
		if key != "" {
			r.Header.Set("Idempotency-Key", key)
		}
		if cookie != nil {
			r.AddCookie(cookie)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		return w
	}
}
