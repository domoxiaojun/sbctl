package ops

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sbctl/internal/sqlitepool"
	"strings"
	"testing"
	"time"
)

func TestSecretRedactionLatencyAndUpdaterAuth(t *testing.T) {
	t.Parallel()
	msg := SanitizeErrorMessage("GET https://user:pass@api.telegram.org/bot123456:ABCDEFGHIJKLMNOPQRSTUVWX/sendMessage?token=abc Authorization: Bearer secret_token_123")
	if strings.Contains(msg, "secret_token_123") || strings.Contains(msg, "pass") || strings.Contains(msg, "ABCDEFGHIJKLMNOPQRSTUVWX") {
		t.Fatalf("redaction leaked secret: %s", msg)
	}
	if got := SanitizeLogPath("/s/my_secret_token_123/mihomo.yaml"); got != "/s/[redacted]/mihomo.yaml" {
		t.Fatalf("unexpected log path redaction: %s", got)
	}

	var b DBLatencyBucket
	for i := 1; i <= 100; i++ {
		b.Record(sqlitepool.TxTiming{Total: time.Duration(i*10) * time.Microsecond, LockWait: time.Duration(i) * time.Microsecond})
	}
	if s := b.Summary(); s.Count != 100 || s.TotalP50Us == 0 || s.TotalP99Us < s.TotalP50Us {
		t.Fatalf("unexpected latency summary: %+v", s)
	}

	h := NewUpdaterHandler(UpdaterDaemonConfig{Secret: "top-secret", Version: "0.35.0"}, func(ctx context.Context, img, ver string) error {
		return nil
	})
	body := []byte(`{"target_image":"ghcr.io/domoxiaojun/sbctl@sha256:` + strings.Repeat("a", 64) + `","target_version":"v0.35.1"}`)
	ts := fmt.Sprint(time.Now().UTC().Unix())
	req := httptest.NewRequest("POST", "/upgrade?sync=1", bytes.NewReader(body))
	req.Header.Set("X-Sbctl-Updater-Timestamp", ts)
	req.Header.Set("X-Sbctl-Updater-Signature", SignUpdaterPayload("top-secret", ts, body))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 OK from updater handler, got %d %s", rec.Code, rec.Body.String())
	}
}
