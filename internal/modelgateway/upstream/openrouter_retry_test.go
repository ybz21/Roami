package upstream

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestOpenRouterFreeLimitPreservesBodyAndRecognizesOnlySharedQuota(t *testing.T) {
	now := time.Date(2026, time.November, 30, 23, 57, 0, 0, time.UTC)
	for _, tc := range []struct {
		source string
		wait   time.Duration
		shared bool
	}{
		{"openrouter_free_tier_daily", 3 * time.Minute, true},
		{"openrouter_free_tier_per_minute", 0, true},
		{"upstream_provider_shared_pool", 0, false},
		{"", 0, false},
	} {
		t.Run(tc.source, func(t *testing.T) {
			raw := `{"error":{"metadata":{"limit_source":"` + tc.source + `"}}}`
			response := &http.Response{StatusCode: 429, Body: io.NopCloser(strings.NewReader(raw))}
			wait, shared := OpenRouterFreeLimit(response, now)
			body, err := io.ReadAll(response.Body)
			if wait != tc.wait || shared != tc.shared || err != nil || string(body) != raw {
				t.Fatalf("wait=%v shared=%t body=%q err=%v", wait, shared, body, err)
			}
		})
	}
}
