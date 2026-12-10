package agentinventory

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func antigravityQuota(ctx context.Context, binary string) AgentQuota {
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, ".gemini", "antigravity-cli")
	identity := "antigravity\x00" + binary + "\x00" + fileIdentity(filepath.Join(dir, "antigravity-oauth-token")) + "\x00" + fileIdentity(filepath.Join(dir, "settings.json"))
	return cachedQuota(ctx, identity, time.Minute, func(ctx context.Context) AgentQuota {
		data, err := quotaCommand(ctx, binary, "usage", "--json")
		q := parseAntigravityQuota(data)
		if err != nil && q.Reason == "request_failed" {
			message := strings.ToLower(string(data))
			if strings.Contains(message, "not logged in") || strings.Contains(message, "agy login") {
				return unavailableQuota("login_required")
			}
		}
		return q
	})
}

func parseAntigravityQuota(data []byte) AgentQuota {
	var body struct {
		Command struct {
			Data struct {
				Groups []struct {
					Name    string
					Buckets []struct {
						Name, Window string
						Fraction     *float64 `json:"remaining_fraction"`
						Reset        string   `json:"reset_time"`
					}
				}
			}
		}
	}
	if json.Unmarshal(data, &body) != nil {
		return unavailableQuota("request_failed")
	}
	var windows []quotaWindow
	for _, group := range body.Command.Data.Groups {
		for _, bucket := range group.Buckets {
			if bucket.Fraction == nil {
				continue
			}
			minutes := 0
			label := group.Name
			switch bucket.Window {
			case "5h":
				minutes = 300
			case "weekly":
				minutes = 10080
			default:
				label = strings.TrimSpace(group.Name + " " + bucket.Name)
			}
			windows = appendQuotaWindow(windows, 100*(*bucket.Fraction), minutes, resetTime(bucket.Reset), label)
		}
	}
	return quotaWithWindows("Antigravity CLI", windows)
}
