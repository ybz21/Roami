package im

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

const (
	storageAccountsKey = "connector_accounts_v1"
)

// SendPolicy controls how Agent-initiated outbound messages are gated.
// "confirm" (default) requires user confirmation; "whitelist" auto-sends to
// whitelisted chats/users; "draft" only saves a draft without sending.
const (
	SendPolicyConfirm   = "confirm"
	SendPolicyWhitelist = "whitelist"
	SendPolicyDraft     = "draft"
)

// ConnectorAccount represents one personal IM/email account bound inside roam.im-bridge.
// Supports multiple accounts per platform (e.g. multiple Feishu tenants, DingTalk orgs, emails).
type ConnectorAccount struct {
	ID              string   `json:"id"`
	Platform        string   `json:"platform"` // feishu | dingtalk | email | slack | github
	Name            string   `json:"name"`
	Profile         string   `json:"profile,omitempty"`
	UserID          string   `json:"user_id,omitempty"`
	CLIHome         string   `json:"cli_home,omitempty"`
	Connected       bool     `json:"connected"`
	CanSend         bool     `json:"can_send"`
	IsDefault       bool     `json:"is_default"`
	SendPolicy      string   `json:"send_policy"`
	Whitelist       []string `json:"whitelist,omitempty"`
	RequireConfirm  []string `json:"require_confirm,omitempty"`
	EnabledForAgent bool     `json:"enabled_for_agent"`
	UpdatedAt       string   `json:"updated_at"`
}

var (
	kvGet = func(ctx *sdk.Ctx, key string) (string, error) { return ctx.StorageGet(key) }
	kvSet = func(ctx *sdk.Ctx, key, value string) error { return ctx.StorageSet(key, value) }
)

func loadAccounts(ctx *sdk.Ctx) ([]ConnectorAccount, error) {
	raw, err := kvGet(ctx, storageAccountsKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return []ConnectorAccount{}, nil
	}
	var list []ConnectorAccount
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, fmt.Errorf("decode accounts: %w", err)
	}
	return list, nil
}

func saveAccounts(ctx *sdk.Ctx, list []ConnectorAccount) error {
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return kvSet(ctx, storageAccountsKey, string(raw))
}

func randomHexID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func normalizePolicy(p string) string {
	switch strings.ToLower(strings.TrimSpace(p)) {
	case SendPolicyWhitelist:
		return SendPolicyWhitelist
	case SendPolicyDraft:
		return SendPolicyDraft
	default:
		return SendPolicyConfirm
	}
}

func parseCSV(s string) []string {
	if strings.TrimSpace(s) == "" {
		return nil
	}
	var out []string
	for _, part := range strings.Split(s, ",") {
		if v := strings.TrimSpace(part); v != "" {
			out = append(out, v)
		}
	}
	return out
}

func accountsList(ctx *sdk.Ctx, args map[string]string) (any, error) {
	list, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	platform := strings.ToLower(strings.TrimSpace(args["platform"]))
	var filtered []ConnectorAccount
	for _, a := range list {
		if platform != "" && platform != "all" && a.Platform != platform {
			continue
		}
		filtered = append(filtered, a)
	}
	if filtered == nil {
		filtered = []ConnectorAccount{}
	}
	return map[string]any{
		"accounts": filtered,
		"items":    filtered,
		"count":    len(filtered),
	}, nil
}

func accountsSave(ctx *sdk.Ctx, args map[string]string) (any, error) {
	platform := strings.ToLower(strings.TrimSpace(args["platform"]))
	switch platform {
	case "feishu", "dingtalk", "email", "slack", "github":
	default:
		return nil, fmt.Errorf("unsupported platform %q (allowed: feishu, dingtalk, email, slack, github)", platform)
	}
	list, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}

	id := strings.TrimSpace(args["id"])
	name := strings.TrimSpace(args["name"])
	if name == "" {
		name = platformDisplayName(platform) + "账号"
	}
	policy := normalizePolicy(args["send_policy"])
	isDefault := args["is_default"] == "true" || args["is_default"] == "1"
	enabledForAgent := args["enabled_for_agent"] != "false" && args["enabled_for_agent"] != "0"
	connected := args["connected"] == "true" || args["connected"] == "1"
	canSend := args["can_send"] != "false" && args["can_send"] != "0"
	if platform == "github" {
		canSend = false
	}

	now := time.Now().Format(time.RFC3339)
	idx := -1
	if id != "" {
		for i := range list {
			if list[i].ID == id {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		if id == "" {
			id = randomHexID("acc_" + platform)
		}
		// First account of a platform becomes default automatically.
		hasSamePlatform := false
		for _, a := range list {
			if a.Platform == platform {
				hasSamePlatform = true
				break
			}
		}
		if !hasSamePlatform {
			isDefault = true
		}
		acc := ConnectorAccount{
			ID:              id,
			Platform:        platform,
			Name:            name,
			Profile:         strings.TrimSpace(args["profile"]),
			UserID:          strings.TrimSpace(args["user_id"]),
			CLIHome:         strings.TrimSpace(args["cli_home"]),
			Connected:       connected,
			CanSend:         canSend,
			IsDefault:       isDefault,
			SendPolicy:      policy,
			Whitelist:       parseCSV(args["whitelist"]),
			RequireConfirm:  parseCSV(args["require_confirm"]),
			EnabledForAgent: enabledForAgent,
			UpdatedAt:       now,
		}
		if isDefault {
			for i := range list {
				if list[i].Platform == platform {
					list[i].IsDefault = false
				}
			}
		}
		list = append(list, acc)
		if err := saveAccounts(ctx, list); err != nil {
			return nil, err
		}
		return acc, nil
	}

	acc := list[idx]
	if v, ok := args["name"]; ok && strings.TrimSpace(v) != "" {
		acc.Name = strings.TrimSpace(v)
	}
	if v, ok := args["profile"]; ok {
		acc.Profile = strings.TrimSpace(v)
	}
	if v, ok := args["user_id"]; ok {
		acc.UserID = strings.TrimSpace(v)
	}
	if v, ok := args["cli_home"]; ok {
		acc.CLIHome = strings.TrimSpace(v)
	}
	if _, ok := args["connected"]; ok {
		acc.Connected = connected
	}
	if _, ok := args["can_send"]; ok {
		acc.CanSend = canSend
	}
	if _, ok := args["send_policy"]; ok {
		acc.SendPolicy = policy
	}
	if _, ok := args["whitelist"]; ok {
		acc.Whitelist = parseCSV(args["whitelist"])
	}
	if _, ok := args["require_confirm"]; ok {
		acc.RequireConfirm = parseCSV(args["require_confirm"])
	}
	if _, ok := args["enabled_for_agent"]; ok {
		acc.EnabledForAgent = enabledForAgent
	}
	if isDefault {
		for i := range list {
			if list[i].Platform == acc.Platform {
				list[i].IsDefault = false
			}
		}
		acc.IsDefault = true
	}
	acc.UpdatedAt = now
	list[idx] = acc
	if err := saveAccounts(ctx, list); err != nil {
		return nil, err
	}
	return acc, nil
}

func accountsRemove(ctx *sdk.Ctx, args map[string]string) (any, error) {
	id := strings.TrimSpace(args["id"])
	if id == "" {
		return nil, fmt.Errorf("id is required")
	}
	list, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]ConnectorAccount, 0, len(list))
	removed := false
	for _, a := range list {
		if a.ID == id {
			removed = true
			continue
		}
		out = append(out, a)
	}
	if !removed {
		return nil, fmt.Errorf("account not found: %s", id)
	}
	if err := saveAccounts(ctx, out); err != nil {
		return nil, err
	}
	if jobs, jerr := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey); jerr == nil {
		if job, ok := jobs[id]; ok {
			stopOAuthPID(job.PID)
			delete(jobs, id)
			_ = saveJSONMap(ctx, storageOAuthJobsKey, jobs)
		}
	}
	if cursors, cerr := loadJSONMap[SyncCursor](ctx, storageSyncCursorsKey); cerr == nil {
		if _, ok := cursors[id]; ok {
			delete(cursors, id)
			_ = saveJSONMap(ctx, storageSyncCursorsKey, cursors)
		}
	}
	return map[string]any{"removed": id, "remaining": len(out)}, nil
}

func platformDisplayName(p string) string {
	switch p {
	case "feishu":
		return "飞书"
	case "dingtalk":
		return "钉钉"
	case "email":
		return "邮箱"
	case "slack":
		return "Slack"
	case "github":
		return "GitHub"
	default:
		return p
	}
}
