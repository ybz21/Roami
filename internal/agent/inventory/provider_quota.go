package agentinventory

import (
	"context"
	"net/url"
	"strings"
)

const openCodeGoUsageURL = "https://opencode.ai/inference/go/v1/usage"

func quotaEndpoint(baseURL string) (string, string) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Port() != "" {
		return "", ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "opencode.ai":
		if strings.HasPrefix(u.Path+"/", "/inference/go/") || strings.HasPrefix(u.Path+"/", "/go/") {
			return "opencode-go", openCodeGoUsageURL
		}
	case "api.minimax.io", "www.minimax.io":
		return "minimax", "https://www.minimax.io/v1/token_plan/remains"
	case "api.minimaxi.com", "www.minimaxi.com", "api.minimax.cn", "www.minimax.cn":
		return "minimax", "https://www.minimaxi.com/v1/token_plan/remains"
	}
	return "", ""
}

func providerQuota(ctx context.Context, connection QuotaConnection) AgentQuota {
	provider, endpoint := quotaEndpoint(connection.BaseURL)
	switch provider {
	case "opencode-go":
		return openCodeGoQuota(ctx, connection.Key)
	case "minimax":
		return miniMaxPlanQuota(ctx, endpoint, connection.Key)
	default:
		return unavailableQuota("provider_managed")
	}
}
