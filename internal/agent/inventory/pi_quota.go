package agentinventory

import (
	"context"
	"os"
	"path/filepath"
	"time"
)

func piQuota(ctx context.Context, connection QuotaConnection) AgentQuota {
	if connection.Custom || connection.BaseURL != "" {
		return providerQuota(ctx, connection)
	}
	home, _ := os.UserHomeDir()
	dir := os.Getenv("PI_CODING_AGENT_DIR")
	if dir == "" {
		dir = filepath.Join(home, ".pi", "agent")
	}
	credentials := localQuotaCredentials(filepath.Join(dir, "auth.json"), connection.Provider)
	switch connection.Provider {
	case "anthropic":
		if credentials.Type == "oauth" && credentials.Access != "" {
			if credentials.Expires > 0 && credentials.Expires <= time.Now().UnixMilli() {
				return unavailableQuota("login_expired")
			}
			return claudeSubscriptionQuota(ctx, credentials.Access)
		}
	case "opencode-go":
		key := credentials.Key
		if key == "" {
			key = quotaEnvValue(ctx, "OPENCODE_API_KEY")
		}
		return openCodeGoQuota(ctx, key)
	case "minimax", "minimax-cn":
		key := credentials.Key
		if key == "" {
			key = quotaEnvValue(ctx, "MINIMAX_API_KEY")
		}
		endpoint := "https://www.minimax.io/v1/token_plan/remains"
		if connection.Provider == "minimax-cn" {
			endpoint = "https://www.minimaxi.com/v1/token_plan/remains"
		}
		return miniMaxPlanQuota(ctx, endpoint, key)
	}
	return unavailableQuota("provider_managed")
}
