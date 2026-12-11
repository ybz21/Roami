package agentinventory

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func openCodeQuota(ctx context.Context, binary, version string, connection QuotaConnection) AgentQuota {
	if connection.Custom || connection.BaseURL != "" {
		return providerQuota(ctx, connection)
	}
	if connection.Provider != "opencode-go" {
		return unavailableQuota("provider_managed")
	}
	home, _ := os.UserHomeDir()
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".local", "share")
	}
	if openCodeHasIntegrationStore(version) {
		return cachedQuota(ctx, "opencode-go-cli\x00"+binary+"\x00"+version, time.Minute, func(ctx context.Context) AgentQuota {
			probe, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			output, err := quotaCommand(probe, binary, "auth", "export", "opencode-go")
			if err != nil {
				return unavailableQuota("request_failed")
			}
			key, err := openCodeGoCredential(output)
			if err != nil {
				return unavailableQuota("request_failed")
			}
			if key == "" {
				key = quotaEnvValue(ctx, "OPENCODE_API_KEY")
			}
			if key == "" {
				return unavailableQuota("login_required")
			}
			return fetchOpenCodeGoQuota(ctx, http.DefaultClient, openCodeGoUsageURL, key)
		})
	}
	key := localQuotaCredentials(filepath.Join(dir, "opencode", "auth.json"), "opencode-go").Key
	if key == "" {
		key = quotaEnvValue(ctx, "OPENCODE_API_KEY")
	}
	return openCodeGoQuota(ctx, key)
}

func openCodeHasIntegrationStore(version string) bool {
	for _, field := range strings.Fields(version) {
		major, _, ok := strings.Cut(strings.TrimPrefix(field, "v"), ".")
		if ok && major == "2" {
			return true
		}
	}
	return false
}

func openCodeGoCredential(output []byte) (string, error) {
	var accounts []struct {
		IntegrationID string
		Active        bool
		Value         struct{ Type, Key string }
	}
	if err := json.Unmarshal(output, &accounts); err != nil {
		return "", err
	}
	for _, account := range accounts {
		if account.IntegrationID == "opencode-go" && account.Active && account.Value.Type == "key" {
			return account.Value.Key, nil
		}
	}
	return "", nil
}

func openCodeGoQuota(ctx context.Context, key string) AgentQuota {
	if key == "" {
		return unavailableQuota("login_required")
	}
	return cachedQuota(ctx, "opencode-go\x00"+key, time.Minute, func(ctx context.Context) AgentQuota {
		return fetchOpenCodeGoQuota(ctx, http.DefaultClient, openCodeGoUsageURL, key)
	})
}

func fetchOpenCodeGoQuota(ctx context.Context, client *http.Client, endpoint, key string) AgentQuota {
	var body struct {
		Usage struct {
			Rolling, Weekly, Monthly struct {
				Percent  *float64
				ResetsAt string
			}
		}
	}
	if reason := requestQuota(ctx, client, endpoint, key, nil, &body); reason != "" {
		return unavailableQuota(reason)
	}
	var windows []quotaWindow
	if v := body.Usage.Rolling; v.Percent != nil {
		windows = appendQuotaWindow(windows, 100-*v.Percent, 300, resetTime(v.ResetsAt), "")
	}
	if v := body.Usage.Weekly; v.Percent != nil {
		windows = appendQuotaWindow(windows, 100-*v.Percent, 10080, resetTime(v.ResetsAt), "")
	}
	if v := body.Usage.Monthly; v.Percent != nil {
		windows = appendQuotaWindow(windows, 100-*v.Percent, 0, resetTime(v.ResetsAt), "Monthly")
	}
	return quotaWithWindows("OpenCode Go", windows)
}

type quotaCredentials struct {
	Type, Key, Access string
	Expires           int64
}

func localQuotaCredentials(path, provider string) quotaCredentials {
	var body map[string]quotaCredentials
	if readQuotaJSON(path, &body) != nil {
		return quotaCredentials{}
	}
	return body[provider]
}
