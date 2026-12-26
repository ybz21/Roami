package im

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

const (
	storageOAuthJobsKey   = "connector_oauth_jobs_v1"
	storageSyncCursorsKey = "connector_sync_cursors_v1"
)

// OAuthJob tracks a Feishu/DingTalk personal OAuth authorization session.
type OAuthJob struct {
	AccountID        string `json:"account_id"`
	Platform         string `json:"platform"`
	State            string `json:"state"` // waiting | completed | failed
	AuthorizationURL string `json:"authorization_url,omitempty"`
	Message          string `json:"message,omitempty"`
	UpdatedAt        string `json:"updated_at"`
}

// SyncCursor tracks per-account incremental pull and rule-evaluation watermarks.
type SyncCursor struct {
	LastPullS       int64  `json:"last_pull_s"`
	LastEvaluatedMs int64  `json:"last_evaluated_ms"`
	LastSyncAt      string `json:"last_sync_at"`
	LastError       string `json:"last_error,omitempty"`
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

// syncAccount pulls incremental messages from connected Feishu/DingTalk CLIs
// (when available), deduplicates them into local storage, and evaluates ONLY
// messages newer than each account's incremental cursor watermark.
func syncAccount(ctx *sdk.Ctx, args map[string]string) (any, error) {
	now := time.Now()
	accountID := strings.TrimSpace(args["account_id"])
	rescan := args["rescan"] == "true" || args["rescan"] == "1"
	shouldPull := args["pull"] != "false" && args["pull"] != "0"

	cursors, err := loadJSONMap[SyncCursor](ctx, storageSyncCursorsKey)
	if err != nil {
		return nil, err
	}
	accounts, _ := loadAccounts(ctx)
	pulledCount := 0
	var partialErrors []string

	if shouldPull {
		for _, acc := range accounts {
			if accountID != "" && acc.ID != accountID {
				continue
			}
			if !acc.Connected {
				continue
			}
			cur := cursors[acc.ID]
			pulled, nextPullS, pullErr := pullAccountMessages(ctx, acc, cur.LastPullS, now)
			if pullErr != nil {
				cur.LastError = pullErr.Error()
				cursors[acc.ID] = cur
				partialErrors = append(partialErrors, acc.ID+": "+pullErr.Error())
				continue
			}
			if len(pulled) > 0 {
				if merged, err := mergeMessagesDedup(ctx, pulled); err == nil {
					pulledCount += merged
				}
			}
			if nextPullS > cur.LastPullS {
				cur.LastPullS = nextPullS
			}
			cur.LastError = ""
			cursors[acc.ID] = cur
		}
	}

	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}
	var newInbound []ConnectorMessage
	maxSeenByAcc := map[string]int64{}
	for _, m := range msgs {
		if accountID != "" && m.AccountID != accountID {
			continue
		}
		if m.Direction != "inbound" {
			continue
		}
		cur := cursors[m.AccountID]
		if !rescan && m.CreatedAtMs <= cur.LastEvaluatedMs {
			continue
		}
		newInbound = append(newInbound, m)
		if m.CreatedAtMs > maxSeenByAcc[m.AccountID] {
			maxSeenByAcc[m.AccountID] = m.CreatedAtMs
		}
	}

	envelopes, err := evaluateInboundMessages(ctx, newInbound, now)
	if err != nil {
		return nil, err
	}
	delivered := 0
	for _, env := range envelopes {
		if err := pushInboundToPersonalAgent(env); err == nil {
			delivered++
		}
	}

	// Advance per-account evaluation cursors so repeated syncs never re-evaluate old messages.
	for accKey, maxMs := range maxSeenByAcc {
		cur := cursors[accKey]
		if maxMs > cur.LastEvaluatedMs {
			cur.LastEvaluatedMs = maxMs
		}
		cur.LastSyncAt = now.Format(time.RFC3339)
		cursors[accKey] = cur
	}
	_ = saveJSONMap(ctx, storageSyncCursorsKey, cursors)

	resp := map[string]any{
		"synced":    len(newInbound),
		"newItems":  pulledCount,
		"pulled":    pulledCount,
		"scanned":   len(newInbound),
		"triggered": len(envelopes),
		"delivered": delivered,
		"envelopes": envelopes,
		"cursors":   cursors,
	}
	if len(partialErrors) > 0 {
		resp["partialErrors"] = partialErrors
	}
	return resp, nil
}

func mergeMessagesDedup(ctx *sdk.Ctx, incoming []ConnectorMessage) (int, error) {
	existing, err := loadMessages(ctx)
	if err != nil {
		return 0, err
	}
	seen := make(map[string]bool, len(existing))
	for _, m := range existing {
		seen[m.AccountID+":"+m.ID] = true
	}
	added := 0
	for _, m := range incoming {
		key := m.AccountID + ":" + m.ID
		if m.ID == "" || seen[key] {
			continue
		}
		seen[key] = true
		existing = append(existing, m)
		added++
	}
	if added > 0 {
		if err := saveMessages(ctx, existing); err != nil {
			return 0, err
		}
	}
	return added, nil
}

func pullAccountMessages(ctx *sdk.Ctx, acc ConnectorAccount, lastPullS int64, now time.Time) ([]ConnectorMessage, int64, error) {
	if acc.Platform == "email" {
		return pullEmailMessages(ctx, acc, lastPullS, now)
	}
	endS := now.Unix() - 5
	startS := lastPullS - 60
	if lastPullS <= 0 || startS < 0 {
		startS = endS - 3600 // Default first pull window: last 1 hour
	}
	switch acc.Platform {
	case "feishu":
		bin := findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
		if bin == "" {
			return nil, lastPullS, nil
		}
		cliArgs := []string{
			"im", "+messages-search", "--as", "user", "--query", "",
			"--start", time.Unix(startS, 0).UTC().Format(time.RFC3339),
			"--end", time.Unix(endS, 0).UTC().Format(time.RFC3339),
			"--page-size", "50", "--no-reactions", "--format", "json",
		}
		raw, err := runPlatformPullCLI(acc, bin, cliArgs)
		if err != nil {
			return nil, lastPullS, err
		}
		return parseFeishuPull(acc, raw), endS, nil
	case "dingtalk":
		bin := findPlatformBinary("dws", os.Getenv("ROAMI_DWS_CLI"))
		if bin == "" {
			return nil, lastPullS, nil
		}
		zone := time.FixedZone("Asia/Shanghai", 8*3600)
		fmtT := func(s int64) string { return time.Unix(s, 0).In(zone).Format("2006-01-02 15:04:05") }
		cliArgs := []string{
			"chat", "message", "list-all",
			"--start", fmtT(startS), "--end", fmtT(endS),
			"--no-reactions", "--format", "json",
		}
		raw, err := runPlatformPullCLI(acc, bin, cliArgs)
		if err != nil {
			return nil, lastPullS, err
		}
		return parseDingTalkPull(acc, raw), endS, nil
	default:
		return nil, lastPullS, nil
	}
}

func runPlatformPullCLI(acc ConnectorAccount, bin string, cliArgs []string) (map[string]any, error) {
	cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, cliArgs...)
	cmd.Env = sanitizedCLIEnv(acc)
	if acc.CLIHome != "" {
		cmd.Dir = acc.CLIHome
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("%s pull failed: %s", acc.Platform, msg)
	}
	var parsed map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return nil, fmt.Errorf("%s pull returned invalid JSON", acc.Platform)
	}
	return parsed, nil
}

func parseFeishuPull(acc ConnectorAccount, root map[string]any) []ConnectorMessage {
	data, _ := root["data"].(map[string]any)
	rawList, _ := data["messages"].([]any)
	var out []ConnectorMessage
	for _, item := range rawList {
		r, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if deleted, _ := r["deleted"].(bool); deleted {
			continue
		}
		senderMap, _ := r["sender"].(map[string]any)
		senderID, _ := senderMap["id"].(string)
		senderName, _ := senderMap["name"].(string)
		dir := "inbound"
		if acc.UserID != "" && senderID == acc.UserID {
			dir = "outbound"
		}
		chatType, _ := r["chat_type"].(string)
		if chatType != "group" {
			chatType = "p2p"
		}
		out = append(out, ConnectorMessage{
			ID:          anyString(r["message_id"]),
			AccountID:   acc.ID,
			Platform:    "feishu",
			ChatID:      anyString(r["chat_id"]),
			ChatName:    anyString(r["chat_name"]),
			ChatType:    chatType,
			SenderID:    senderID,
			SenderName:  senderName,
			Direction:   dir,
			Text:        anyString(r["content"]),
			ReadState:   "unknown",
			CreatedAtMs: parseAnyTimestampMs(r["create_time"]),
		})
	}
	return out
}

func parseDingTalkPull(acc ConnectorAccount, root map[string]any) []ConnectorMessage {
	res, _ := root["result"].(map[string]any)
	convs, _ := res["conversationMessagesList"].([]any)
	var out []ConnectorMessage
	for _, item := range convs {
		conv, ok := item.(map[string]any)
		if !ok {
			continue
		}
		chatID := anyString(conv["openConversationId"])
		chatName := anyString(conv["title"])
		chatType := "group"
		if single, ok := conv["singleChat"].(bool); ok && single {
			chatType = "p2p"
		}
		msgs, _ := conv["messages"].([]any)
		for _, raw := range msgs {
			r, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			senderID := anyString(r["senderId"])
			dir := "inbound"
			if acc.UserID != "" && senderID == acc.UserID {
				dir = "outbound"
			}
			text := anyString(r["text"])
			if text == "" {
				text = anyString(r["content"])
			}
			out = append(out, ConnectorMessage{
				ID:          anyString(r["openMessageId"]),
				AccountID:   acc.ID,
				Platform:    "dingtalk",
				ChatID:      chatID,
				ChatName:    chatName,
				ChatType:    chatType,
				SenderID:    senderID,
				SenderName:  anyString(r["senderName"]),
				Direction:   dir,
				Text:        text,
				ReadState:   "unknown",
				CreatedAtMs: parseAnyTimestampMs(r["createTime"]),
			})
		}
	}
	return out
}

func anyString(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strconv.FormatInt(int64(x), 10)
	default:
		return ""
	}
}

func parseAnyTimestampMs(v any) int64 {
	s := strings.TrimSpace(anyString(v))
	if n, err := strconv.ParseInt(s, 10, 64); err == nil && n > 0 {
		if n < 10_000_000_000 {
			return n * 1000
		}
		return n
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UnixMilli()
	}
	return time.Now().UnixMilli()
}

// detectLocalCredentials checks local CLI availability (lark-cli / dws) and
// whether a SuperWork SQLite database exists for one-click import (user-only).
func detectLocalCredentials(ctx *sdk.Ctx, _ map[string]string) (any, error) {
	if err := requireWebActor(ctx, "detect-local"); err != nil {
		return nil, err
	}
	feishuBin := findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
	dingtalkBin := findPlatformBinary("dws", os.Getenv("ROAMI_DWS_CLI"))

	swPath := strings.TrimSpace(os.Getenv("ROAMI_SUPERWORK_DB"))
	if swPath == "" {
		swPath = "/home/ai/codes/super-work/state/core/im.sqlite3"
	}
	swAccounts := 0
	swMessages := 0
	swFound := false
	if st, err := os.Stat(swPath); err == nil && !st.IsDir() {
		swFound = true
		if db, err := sql.Open("sqlite", swPath+"?mode=ro"); err == nil {
			_ = db.QueryRow(`SELECT COUNT(*) FROM accounts`).Scan(&swAccounts)
			_ = db.QueryRow(`SELECT COUNT(*) FROM messages`).Scan(&swMessages)
			_ = db.Close()
		}
	}

	return map[string]any{
		"feishu_cli_ready":   feishuBin != "",
		"dingtalk_cli_ready": dingtalkBin != "",
		"superwork_found":    swFound,
		"superwork_db_path":  swPath,
		"superwork_accounts": swAccounts,
		"superwork_messages": swMessages,
	}, nil
}
