package publicstore

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsolatedPublicStorePublishServePortalAndRevoke(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	store := Store{Root: filepath.Join(dir, "pub"), AccessDir: filepath.Join(dir, "access")}
	tok := strings.Repeat("aB3_xY9-", 6) // 48 chars
	key := hash([]byte(tok))
	store.Publish(key, 1, map[string]string{
		"surge.conf":  "[Proxy]\nHK = direct\n",
		"mihomo.yaml": "proxies:\n  - name: HK\n    type: direct\n",
		"clash.yaml":  "proxies:\n  - name: HK\n    type: direct\n",
	}, M{"userinfo": "upload=100; download=200; total=1000", "portal": M{"name": "Alice"}})

	h := NewHandler(store, HandlerOptions{Version: "0.35.0"})

	// 1. /healthz
	recH := httptest.NewRecorder()
	h.ServeHTTP(recH, httptest.NewRequest("GET", "/healthz", nil))
	if recH.Code != http.StatusOK || !strings.Contains(recH.Body.String(), "0.35.0") {
		t.Fatalf("unexpected healthz: %d %s", recH.Code, recH.Body.String())
	}

	// 2. Crawler blocked with 403
	reqBot := httptest.NewRequest("GET", "/s/"+tok, nil)
	reqBot.Header.Set("User-Agent", "TelegramBot (like TwitterBot)")
	recBot := httptest.NewRecorder()
	h.ServeHTTP(recBot, reqBot)
	if recBot.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for crawler UA, got %d", recBot.Code)
	}

	// 3. Surge adaptive delivery + portal + QR
	reqSub := httptest.NewRequest("GET", "/s/"+tok, nil)
	reqSub.Header.Set("User-Agent", "Surge iOS/3200")
	recSub := httptest.NewRecorder()
	h.ServeHTTP(recSub, reqSub)
	if recSub.Code != http.StatusOK || !strings.Contains(recSub.Body.String(), "[Proxy]") {
		t.Fatalf("unexpected surge sub response: %d %s", recSub.Code, recSub.Body.String())
	}

	recPortal := httptest.NewRecorder()
	h.ServeHTTP(recPortal, httptest.NewRequest("GET", "/s/"+tok+"/portal", nil))
	if recPortal.Code != http.StatusOK || !strings.Contains(recPortal.Body.String(), "Alice") {
		t.Fatalf("unexpected portal response: %d", recPortal.Code)
	}

	recQR := httptest.NewRecorder()
	h.ServeHTTP(recQR, httptest.NewRequest("GET", "/s/"+tok+"/qr.svg", nil))
	if recQR.Code != http.StatusOK || !strings.Contains(recQR.Body.String(), "<svg") {
		t.Fatalf("unexpected qr response: %d", recQR.Code)
	}

	FlushAccess()
	store.Revoke(key)
	if len(store.Current()) != 0 {
		t.Fatal("expected empty index after revoke")
	}
}
