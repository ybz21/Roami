package im

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

const storageOAuthJobsKey = "connector_oauth_jobs_v1"

// OAuthJob tracks a Feishu/DingTalk personal OAuth authorization session.
type OAuthJob struct {
	AccountID        string `json:"account_id"`
	Platform         string `json:"platform"`
	State            string `json:"state"` // waiting | completed | failed
	AuthorizationURL string `json:"authorization_url,omitempty"`
	Message          string `json:"message,omitempty"`
	UpdatedAt        string `json:"updated_at"`
}

var urlRe = regexp.MustCompile(`https?://[^\s"'<>]+`)

// oauthStart initiates a platform CLI OAuth status/login check for a bound account.
func oauthStart(ctx *sdk.Ctx, args map[string]string) (any, error) {
	accountID := strings.TrimSpace(args["account_id"])
	if accountID == "" {
		return nil, fmt.Errorf("account_id is required")
	}
	accounts, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	acc, err := resolveTargetAccount(accounts, accountID, "")
	if err != nil {
		return nil, err
	}
	var bin string
	var cliArgs []string
	switch acc.Platform {
	case "feishu":
		bin = findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
		cliArgs = []string{"auth", "status", "--json", "--verify"}
	case "dingtalk":
		bin = findPlatformBinary("dws", os.Getenv("ROAMI_DWS_CLI"))
		cliArgs = []string{"auth", "status", "--readonly", "--format", "json"}
	default:
		return nil, fmt.Errorf("platform %q does not use CLI OAuth wizard", acc.Platform)
	}

	job := OAuthJob{
		AccountID: acc.ID,
		Platform:  acc.Platform,
		State:     "waiting",
		UpdatedAt: time.Now().Format(time.RFC3339),
	}
	if bin == "" {
		job.State = "failed"
		job.Message = fmt.Sprintf("未找到 %s 官方 CLI，请安装并加入 PATH 后重试", platformDisplayName(acc.Platform))
	} else {
		cctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		cmd := exec.CommandContext(cctx, bin, cliArgs...)
		cmd.Env = sanitizedCLIEnv(acc)
		if acc.CLIHome != "" {
			cmd.Dir = acc.CLIHome
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		raw := strings.TrimSpace(out.String())
		if err == nil && (strings.Contains(raw, `"available":true`) || strings.Contains(raw, `"authenticated":true`)) {
			job.State = "completed"
			job.Message = "本人 OAuth 授权已验证通过"
			// Persist connected=true on the account.
			for i := range accounts {
				if accounts[i].ID == acc.ID {
					accounts[i].Connected = true
					accounts[i].UpdatedAt = time.Now().Format(time.RFC3339)
				}
			}
			_ = saveAccounts(ctx, accounts)
		} else {
			if u := urlRe.FindString(raw); u != "" {
				job.AuthorizationURL = u
			}
			job.State = "waiting"
			job.Message = fmt.Sprintf("请在终端或浏览器完成 %s 本人扫码授权，然后点击重新验证", platformDisplayName(acc.Platform))
		}
	}

	jobs, _ := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey)
	jobs[acc.ID] = job
	_ = saveJSONMap(ctx, storageOAuthJobsKey, jobs)
	return job, nil
}

func oauthStatus(ctx *sdk.Ctx, args map[string]string) (any, error) {
	accountID := strings.TrimSpace(args["account_id"])
	jobs, err := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey)
	if err != nil {
		return nil, err
	}
	if accountID != "" {
		if j, ok := jobs[accountID]; ok {
			return j, nil
		}
		return OAuthJob{AccountID: accountID, State: "idle"}, nil
	}
	return map[string]any{"items": jobs}, nil
}

// syncAccount triggers an incremental message evaluation & personal-agent push
// for newly ingested or synced messages.
func syncAccount(ctx *sdk.Ctx, args map[string]string) (any, error) {
	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}
	accountID := strings.TrimSpace(args["account_id"])
	var scope []ConnectorMessage
	for _, m := range msgs {
		if accountID != "" && m.AccountID != accountID {
			continue
		}
		if m.Direction == "inbound" {
			scope = append(scope, m)
		}
	}
	envelopes, err := evaluateInboundMessages(ctx, scope, time.Now())
	if err != nil {
		return nil, err
	}
	delivered := 0
	for _, env := range envelopes {
		if err := pushInboundToPersonalAgent(env); err == nil {
			delivered++
		}
	}
	return map[string]any{
		"scanned":   len(scope),
		"triggered": len(envelopes),
		"delivered": delivered,
		"envelopes": envelopes,
	}, nil
}
