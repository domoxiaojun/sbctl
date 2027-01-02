package qr

import (
	"sbctl/internal/kernel"
	"strings"
	"testing"
)

func TestRenderSVGAndCapacityLimit(t *testing.T) {
	t.Parallel()
	svg := RenderSVG("https://sub.example.test/s/token_1234567890")
	if !strings.Contains(svg, "<svg ") || !strings.Contains(svg, `<path d="M`) {
		t.Fatalf("unexpected svg output: %s", svg)
	}

	err := kernel.Attempt(func() {
		_ = RenderSVG(strings.Repeat("x", 500))
	})
	if kernel.PublicFault(err).Code != "INVALID_REQUEST" {
		t.Fatalf("expected INVALID_REQUEST on oversized QR input, got %v", err)
	}
}
