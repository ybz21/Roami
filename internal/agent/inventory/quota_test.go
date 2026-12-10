package agentinventory

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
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
