package agentinventory

import (
	"context"
	"net/http"
	"time"
)

func miniMaxQuota(ctx context.Context, connection QuotaConnection) AgentQuota {
	if connection.Custom || connection.BaseURL != "" {
		return providerQuota(ctx, connection)
	}
	return miniMaxPlanQuota(ctx, "https://www.minimax.io/v1/token_plan/remains", quotaEnvValue(ctx, "MINIMAX_API_KEY"))
}

func miniMaxPlanQuota(ctx context.Context, endpoint, key string) AgentQuota {
	if key == "" {
		return unavailableQuota("login_required")
	}
	return cachedQuota(ctx, "minimax\x00"+endpoint+"\x00"+key, time.Minute, func(ctx context.Context) AgentQuota {
		return fetchMiniMaxQuota(ctx, http.DefaultClient, endpoint, key)
	})
}

func fetchMiniMaxQuota(ctx context.Context, client *http.Client, endpoint, key string) AgentQuota {
	var body struct {
		Status struct {
			Code int `json:"status_code"`
		} `json:"base_resp"`
		Models []struct {
			Name              string   `json:"model_name"`
			IntervalRemaining *float64 `json:"current_interval_remaining_percent"`
			WeeklyRemaining   *float64 `json:"current_weekly_remaining_percent"`
			IntervalEnd       int64    `json:"end_time"`
			WeeklyEnd         int64    `json:"weekly_end_time"`
		} `json:"model_remains"`
	}
	if reason := requestQuota(ctx, client, endpoint, key, nil, &body); reason != "" {
		return unavailableQuota(reason)
	}
	if body.Status.Code != 0 {
		return unavailableQuota("plan_unavailable")
	}
	var windows []quotaWindow
	for _, model := range body.Models {
		if model.IntervalRemaining != nil {
			windows = appendQuotaWindow(windows, *model.IntervalRemaining, 300, model.IntervalEnd/1000, model.Name)
		}
		if model.WeeklyRemaining != nil {
			windows = appendQuotaWindow(windows, *model.WeeklyRemaining, 10080, model.WeeklyEnd/1000, model.Name)
		}
	}
	return quotaWithWindows("MiniMax Token Plan", windows)
}
