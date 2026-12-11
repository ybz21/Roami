package agentinventory

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

func claudeQuota(ctx context.Context, connection QuotaConnection) AgentQuota {
	if connection.Custom || quotaEnvValue(ctx, "ANTHROPIC_BASE_URL") != "" && quotaEnvValue(ctx, "ANTHROPIC_BASE_URL") != "https://api.anthropic.com" {
		return providerQuota(ctx, connection)
	}
	if quotaEnvValue(ctx, "ANTHROPIC_API_KEY") != "" || quotaEnvValue(ctx, "ANTHROPIC_AUTH_TOKEN") != "" {
		return unavailableQuota("provider_managed")
	}
	token := quotaEnvValue(ctx, "CLAUDE_CODE_OAUTH_TOKEN")
	if token == "" {
		home, _ := os.UserHomeDir()
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			dir = filepath.Join(home, ".claude")
		}
		var credentials struct {
			OAuth struct {
				AccessToken string `json:"accessToken"`
				ExpiresAt   int64  `json:"expiresAt"`
			} `json:"claudeAiOauth"`
		}
		if readQuotaJSON(filepath.Join(dir, ".credentials.json"), &credentials) != nil || credentials.OAuth.AccessToken == "" {
			return unavailableQuota("login_required")
		}
		if credentials.OAuth.ExpiresAt > 0 && credentials.OAuth.ExpiresAt <= time.Now().UnixMilli() {
			return unavailableQuota("login_expired")
		}
		token = credentials.OAuth.AccessToken
	}
	return claudeSubscriptionQuota(ctx, token)
}

func claudeSubscriptionQuota(ctx context.Context, token string) AgentQuota {
	return cachedQuota(ctx, "claude\x00"+token, 5*time.Minute, func(ctx context.Context) AgentQuota {
		return fetchClaudeQuota(ctx, http.DefaultClient, token, "https://api.anthropic.com/api/oauth/usage")
	})
}

func fetchClaudeQuota(ctx context.Context, client *http.Client, token, endpoint string) AgentQuota {
	var body struct {
		FiveHour *claudeWindow `json:"five_hour"`
		SevenDay *claudeWindow `json:"seven_day"`
		Sonnet   *claudeWindow `json:"seven_day_sonnet"`
		Opus     *claudeWindow `json:"seven_day_opus"`
	}
	if reason := requestQuota(ctx, client, endpoint, token, map[string]string{"anthropic-beta": "oauth-2025-04-20"}, &body); reason != "" {
		return unavailableQuota(reason)
	}
	var windows []quotaWindow
	for _, bucket := range []struct {
		window  *claudeWindow
		minutes int
		label   string
	}{{body.FiveHour, 300, ""}, {body.SevenDay, 10080, ""}, {body.Sonnet, 10080, "Sonnet"}, {body.Opus, 10080, "Opus"}} {
		if bucket.window == nil || bucket.window.Utilization == nil {
			continue
		}
		if reset := resetTime(bucket.window.ResetsAt); reset != 0 {
			windows = appendQuotaWindow(windows, max(0, 100-*bucket.window.Utilization), bucket.minutes, reset, bucket.label)
		}
	}
	return quotaWithWindows("Claude", windows)
}

type claudeWindow struct {
	Utilization *float64 `json:"utilization"`
	ResetsAt    string   `json:"resets_at"`
}
