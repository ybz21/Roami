package agentinventory

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestCodexQuotaUsesLiveBuckets(t *testing.T) {
	var response codexQuotaResponse
	data := fmt.Sprintf(`{"rateLimits":{"limitId":"codex","primary":{"usedPercent":42,"windowDurationMins":300,"resetsAt":%d}},"rateLimitsByLimitId":{"fast":{"limitName":"Fast","primary":{"usedPercent":100,"windowDurationMins":10080},"secondary":{"usedPercent":0,"resetsAt":1}},"missing":{"primary":{"windowDurationMins":60}}}}`, time.Now().Add(time.Hour).Unix())
	if err := json.Unmarshal([]byte(data), &response); err != nil {
		t.Fatal(err)
	}
	q := parseCodexQuota(response)
	if q.State != "available" || len(q.Windows) != 2 || q.Windows[0].Remaining != 58 || q.Windows[0].WindowMin != 300 ||
		q.Windows[1].Remaining != 0 || q.Windows[1].Label != "Fast" {
		t.Fatalf("unexpected quota: %+v", q)
	}
}

func TestAntigravityQuotaReadsModelGroups(t *testing.T) {
	data := []byte(`{"command":{"data":{"groups":[{"name":"Gemini Models","buckets":[{"window":"weekly","remaining_fraction":0.72},{"window":"5h","remaining_fraction":0},{"window":"5h"}]}]}}}`)
	q := parseAntigravityQuota(data)
	if q.State != "available" || len(q.Windows) != 2 || q.Windows[0].Remaining != 72 || q.Windows[0].WindowMin != 10080 ||
		q.Windows[1].Remaining != 0 || q.Windows[1].Label != "Gemini Models" {
		t.Fatalf("unexpected quota: %+v", q)
	}
}

func TestSubscriptionAdaptersReadProviderValues(t *testing.T) {
	for _, tc := range []struct {
		name, body, label string
		fetch             func(context.Context, *http.Client, string, string) AgentQuota
	}{
		{"MiniMax", `{"base_resp":{"status_code":0},"model_remains":[{"model_name":"general","current_interval_remaining_percent":0},{"model_name":"unused","current_interval_total_count":100}]}`, "general", fetchMiniMaxQuota},
		{"OpenCode Go", `{"usage":{"monthly":{"percent":100},"weekly":{"status":"ok"}}}`, "Monthly", fetchOpenCodeGoQuota},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "Bearer fixture" {
					t.Error("missing provider credential")
				}
				fmt.Fprint(w, tc.body)
			}))
			defer srv.Close()
			q := tc.fetch(context.Background(), srv.Client(), srv.URL, "fixture")
			if q.State != "available" || len(q.Windows) != 1 || q.Windows[0].Remaining != 0 || q.Windows[0].Label != tc.label {
				t.Fatalf("unexpected quota: %+v", q)
			}
		})
	}
}

func TestProviderQuotaUsesKnownHTTPSOrigins(t *testing.T) {
	for _, base := range []string{"https://opencode.ai.evil.test/go/v1", "https://opencode.ai/zen/v1", "http://api.minimax.io", "https://api.minimax.io@elsewhere.test"} {
		if provider, endpoint := quotaEndpoint(base); provider != "" || endpoint != "" {
			t.Fatalf("unexpected endpoint for %s: %s %s", base, provider, endpoint)
		}
	}
	if provider, endpoint := quotaEndpoint("https://opencode.ai/inference/go/openai/v1"); provider != "opencode-go" || endpoint != openCodeGoUsageURL {
		t.Fatalf("Go endpoint not recognized: %s %s", provider, endpoint)
	}
}

func TestOpenCodeGoCredentialUsesActiveIntegration(t *testing.T) {
	key, err := openCodeGoCredential([]byte(`[
		{"integrationID":"opencode-go","active":false,"value":{"type":"key","key":"inactive"}},
		{"integrationID":"opencode","active":true,"value":{"type":"key","key":"zen"}},
		{"integrationID":"opencode-go","active":true,"value":{"type":"key","key":"current"}}
	]`))
	if err != nil || key != "current" || !openCodeHasIntegrationStore("opencode v2.2.7") || openCodeHasIntegrationStore("1.2.0") {
		t.Fatalf("unexpected OpenCode credential selection: %q %v", key, err)
	}
}

func TestCachedQuotaNonBlockingColdMissAndSWR(t *testing.T) {
	prevGrace := nonBlockingQuotaGrace
	nonBlockingQuotaGrace = 40 * time.Millisecond
	t.Cleanup(func() { nonBlockingQuotaGrace = prevGrace })

	identity := fmt.Sprintf("swr-test-%d", time.Now().UnixNano())
	key := sha256.Sum256([]byte(identity + "\x00" + quotaProxyIdentity(context.Background())))
	t.Cleanup(func() {
		quotaResults.Lock()
		delete(quotaResults.entries, key)
		quotaResults.Unlock()
	})

	var calls atomic.Int32
	gate := make(chan struct{})
	query := func(context.Context) AgentQuota {
		n := calls.Add(1)
		if n == 1 {
			<-gate
			return quotaWithWindows("Test", []quotaWindow{{Remaining: 80, WindowMin: 300}})
		}
		<-gate
		return quotaWithWindows("Test", []quotaWindow{{Remaining: 55, WindowMin: 300}})
	}

	// Cold miss returns promptly with loading+refreshing instead of blocking on slow probe.
	start := time.Now()
	first := cachedQuota(withNonBlockingQuota(context.Background()), identity, time.Minute, query)
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("cold non-blocking quota stalled for %v", elapsed)
	}
	if first.State != "unknown" || first.Reason != "loading" || !first.Refreshing {
		t.Fatalf("cold miss quota = %+v, want loading+refreshing", first)
	}

	// Complete background probe 1 and verify warm hit.
	gate <- struct{}{}
	deadline := time.Now().Add(2 * time.Second)
	var warm AgentQuota
	for time.Now().Before(deadline) {
		warm = cachedQuota(withNonBlockingQuota(context.Background()), identity, time.Minute, query)
		if warm.State == "available" {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if warm.State != "available" || warm.Refreshing || len(warm.Windows) != 1 || warm.Windows[0].Remaining != 80 {
		t.Fatalf("warm hit = %+v, want 80%% available", warm)
	}

	// Expire freshUntil while keeping staleUntil valid: SWR returns stale value immediately and refreshes asynchronously.
	quotaResults.Lock()
	entry := quotaResults.entries[key]
	entry.freshUntil = time.Now().Add(-time.Second)
	entry.staleUntil = time.Now().Add(time.Minute)
	quotaResults.entries[key] = entry
	quotaResults.Unlock()

	swrStart := time.Now()
	stale := cachedQuota(withNonBlockingQuota(context.Background()), identity, time.Minute, query)
	if elapsed := time.Since(swrStart); elapsed > 100*time.Millisecond {
		t.Fatalf("SWR hit stalled for %v", elapsed)
	}
	if stale.State != "available" || !stale.Refreshing || len(stale.Windows) != 1 || stale.Windows[0].Remaining != 80 {
		t.Fatalf("SWR hit = %+v, want stale 80%% with refreshing=true", stale)
	}

	// Complete background probe 2 and verify updated cache.
	gate <- struct{}{}
	deadline = time.Now().Add(2 * time.Second)
	var refreshed AgentQuota
	for time.Now().Before(deadline) {
		refreshed = cachedQuota(withNonBlockingQuota(context.Background()), identity, time.Minute, query)
		if refreshed.State == "available" && !refreshed.Refreshing && len(refreshed.Windows) == 1 && refreshed.Windows[0].Remaining == 55 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if refreshed.State != "available" || refreshed.Refreshing || len(refreshed.Windows) != 1 || refreshed.Windows[0].Remaining != 55 {
		t.Fatalf("post-SWR quota = %+v, want 55%% available", refreshed)
	}
	if calls.Load() != 2 {
		t.Fatalf("expected exactly 2 singleflight probes, got %d", calls.Load())
	}
}

func TestCachedQuotaProxyChangeInvalidatesFailedEntry(t *testing.T) {
	t.Setenv("http_proxy", "")
	t.Setenv("https_proxy", "")
	t.Setenv("HTTP_PROXY", "")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("no_proxy", "")
	t.Setenv("NO_PROXY", "")

	identity := fmt.Sprintf("proxy-key-%d", time.Now().UnixNano())
	query := func(ctx context.Context) AgentQuota {
		if quotaProxyConfig(ctx).HTTPSProxy == "http://127.0.0.1:7890" {
			return quotaWithWindows("Antigravity CLI", []quotaWindow{{Remaining: 63, WindowMin: 10080}})
		}
		return unavailableQuota("request_failed")
	}

	// Without proxy, fails and caches request_failed under empty proxy identity.
	noProxy := cachedQuota(context.Background(), identity, time.Minute, query)
	if noProxy.Reason != "request_failed" {
		t.Fatalf("without proxy = %+v, want request_failed", noProxy)
	}

	// Adding https_proxy via Roami global env uses a distinct cache key and succeeds immediately.
	withProxyCtx := WithQuotaEnv(context.Background(), []string{"https_proxy=http://127.0.0.1:7890"})
	withProxy := cachedQuota(withProxyCtx, identity, time.Minute, query)
	if withProxy.State != "available" || len(withProxy.Windows) != 1 || withProxy.Windows[0].Remaining != 63 {
		t.Fatalf("with proxy = %+v, want 63%% available", withProxy)
	}
}
