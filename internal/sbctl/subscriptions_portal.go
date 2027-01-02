package sbctl

import (
	"net/http"
	"sbctl/internal/publicstore"
)

func formatHumanBytes(n int64) string {
	return publicstore.FormatHumanBytes(n)
}

func renderSubscriptionPortalHTML(r *http.Request, tok string, meta M, entries []M, trustedProxies ...string) []byte {
	return publicstore.RenderPortalHTML(r, tok, meta, entries, trustedProxies...)
}

func renderPortalQRSVG(r *http.Request, tok string, store PublicStore, trustedProxies ...string) []byte {
	return publicstore.RenderPortalQRSVG(r, tok, store, trustedProxies...)
}
