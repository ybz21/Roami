package agentinventory

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"time"

	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
)

type codexQuotaWindow struct {
	Used    *float64 `json:"usedPercent"`
	Minutes int      `json:"windowDurationMins"`
	Reset   int64    `json:"resetsAt"`
}

type codexQuotaBucket struct {
	ID        string `json:"limitId"`
	Name      string `json:"limitName"`
	Primary   *codexQuotaWindow
	Secondary *codexQuotaWindow
}

type codexQuotaResponse struct {
	Main    codexQuotaBucket            `json:"rateLimits"`
	Buckets map[string]codexQuotaBucket `json:"rateLimitsByLimitId"`
}

func codexQuota(ctx context.Context, binary string, connection QuotaConnection) AgentQuota {
	if connection.Custom || connection.Provider != "" && connection.Provider != "openai" {
		return providerQuota(ctx, connection)
	}
	home, _ := os.UserHomeDir()
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".codex")
	}
	identity := "codex\x00" + binary + "\x00" + fileIdentity(filepath.Join(dir, "auth.json"))
	return cachedQuota(ctx, identity, time.Minute, func(ctx context.Context) AgentQuota {
		env := quotaProcessEnv(ctx)
		var response codexQuotaResponse
		if err := agentlifecycle.ReadCodexAppServerWithEnv(ctx, binary, home, env, "account/rateLimits/read", nil, &response); err != nil {
			var account struct {
				Account *struct{ Type string }
			}
			if agentlifecycle.ReadCodexAppServerWithEnv(ctx, binary, home, env, "account/read", map[string]bool{"refreshToken": false}, &account) == nil {
				if account.Account == nil {
					return unavailableQuota("login_required")
				}
				if account.Account.Type == "apiKey" {
					return unavailableQuota("provider_managed")
				}
			}
			return unavailableQuota("request_failed")
		}
		return parseCodexQuota(response)
	})
}

func parseCodexQuota(response codexQuotaResponse) AgentQuota {
	var windows []quotaWindow
	mainID := response.Main.ID
	if mainID == "" {
		mainID = "codex"
	}
	appendBucket := func(bucket codexQuotaBucket, label string) {
		for _, window := range []*codexQuotaWindow{bucket.Primary, bucket.Secondary} {
			if window != nil && window.Used != nil {
				windows = appendQuotaWindow(windows, 100-*window.Used, window.Minutes, window.Reset, label)
			}
		}
	}
	if main, ok := response.Buckets[mainID]; ok {
		appendBucket(main, main.Name)
	} else {
		appendBucket(response.Main, response.Main.Name)
	}
	var ids []string
	for id := range response.Buckets {
		if id != mainID {
			ids = append(ids, id)
		}
	}
	sort.Strings(ids)
	for _, id := range ids {
		bucket := response.Buckets[id]
		label := bucket.Name
		if label == "" {
			label = id
		}
		appendBucket(bucket, label)
	}
	return quotaWithWindows("Codex", windows)
}

func fileIdentity(path string) string {
	if info, err := os.Stat(path); err == nil {
		return path + "\x00" + info.ModTime().UTC().Format(time.RFC3339Nano)
	}
	return path
}
