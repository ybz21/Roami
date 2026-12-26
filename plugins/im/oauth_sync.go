package im

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

const (
	storageOAuthJobsKey   = "connector_oauth_jobs_v1"
	storageSyncCursorsKey = "connector_sync_cursors_v1"
)

// OAuthJob tracks a Feishu/DingTalk personal OAuth authorization session.
// Feishu uses two QR steps: step="config" (create/bind app via lark-cli config init)
// followed by step="login" (user OAuth via lark-cli auth login).
type OAuthJob struct {
	AccountID        string `json:"account_id"`
	Platform         string `json:"platform"`
	Step             string `json:"step,omitempty"` // config | login
	State            string `json:"state"`          // starting | waiting | completed | failed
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

var (
	urlRe       = regexp.MustCompile(`https://[^\s"'<>\\]+`)
	ansiStripRe = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)

	liveOAuthMu      sync.Mutex
	liveOAuthJobs    = map[string]OAuthJob{}
	liveOAuthCancels = map[string]context.CancelFunc{}
)

func safeOAuthURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || len(raw) > 8192 || u.Scheme != "https" || u.User != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	for _, domain := range []string{"feishu.cn", "larksuite.com", "larkoffice.com", "dingtalk.com", "dingtalk.io"} {
		if host == domain || strings.HasSuffix(host, "."+domain) {
			return true
		}
	}
	return false
}

func setLiveOAuthJob(ctx *sdk.Ctx, job OAuthJob) {
	job.UpdatedAt = time.Now().Format(time.RFC3339)
	liveOAuthMu.Lock()
	liveOAuthJobs[job.AccountID] = job
	liveOAuthMu.Unlock()
	jobs, _ := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey)
	jobs[job.AccountID] = job
	_ = saveJSONMap(ctx, storageOAuthJobsKey, jobs)
}

type lineScanWriter struct {
	mu     sync.Mutex
	buf    string
	onLine func(string)
}

func (w *lineScanWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.buf += string(p)
	for {
		i := strings.IndexByte(w.buf, '\n')
		if i < 0 {
			break
		}
		w.onLine(w.buf[:i])
		w.buf = w.buf[i+1:]
	}
	if len(w.buf) > 64<<10 {
		w.buf = ""
	}
	return len(p), nil
}

func (w *lineScanWriter) flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.buf != "" {
		w.onLine(w.buf)
		w.buf = ""
	}
}

// cliInstall installs the official Feishu (@larksuite/cli) or DingTalk
// (dingtalk-workspace-cli) CLI into the plugin's private tools directory (user-only).
func cliInstall(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "cli-install"); err != nil {
		return nil, err
	}
	platform := strings.ToLower(strings.TrimSpace(args["platform"]))
	var pkg, binName, envOverride string
	switch platform {
	case "feishu":
		pkg = "@larksuite/cli@1.0.97"
		binName = "lark-cli"
		envOverride = os.Getenv("ROAMI_LARK_CLI")
	case "dingtalk":
		pkg = "dingtalk-workspace-cli@1.0.63"
		binName = "dws"
		envOverride = os.Getenv("ROAMI_DWS_CLI")
	default:
		return nil, fmt.Errorf("unsupported platform %q for cli-install", platform)
	}

	if existing := findPlatformBinary(binName, envOverride); existing != "" {
		return map[string]any{"ok": true, "platform": platform, "binary": existing, "already_installed": true}, nil
	}
	npmBin, err := exec.LookPath("npm")
	if err != nil {
		return nil, fmt.Errorf("未找到 npm，请先安装 Node.js/npm 后重试")
	}
	toolsDir := pluginToolsDir(platform)
	if err := os.MkdirAll(toolsDir, 0o755); err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(cctx, npmBin, "install", "--prefix", toolsDir, "--no-audit", "--no-fund", pkg)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	if err := cmd.Run(); err != nil {
		tail := strings.TrimSpace(out.String())
		if len(tail) > 400 {
			tail = tail[len(tail)-400:]
		}
		return nil, fmt.Errorf("安装 %s 失败: %v (%s)", pkg, err, tail)
	}
	bin := findPlatformBinary(binName, envOverride)
	if bin == "" {
		return nil, fmt.Errorf("已执行 npm install，但未找到可执行文件 %s", binName)
	}
	return map[string]any{"ok": true, "platform": platform, "binary": bin}, nil
}

// oauthStart initiates a real asynchronous QR OAuth flow for Feishu (2-step:
// config init -> auth login) or DingTalk (1-step: dws auth login --device).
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
	step := strings.ToLower(strings.TrimSpace(args["step"]))
	if step == "" {
		if acc.Platform == "feishu" {
			step = "config"
		} else {
			step = "login"
		}
	}

	var bin string
	switch acc.Platform {
	case "feishu":
		bin = findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
	case "dingtalk":
		bin = findPlatformBinary("dws", os.Getenv("ROAMI_DWS_CLI"))
	default:
		return nil, fmt.Errorf("platform %q does not use CLI OAuth wizard", acc.Platform)
	}

	if bin == "" {
		job := OAuthJob{
			AccountID: acc.ID,
			Platform:  acc.Platform,
			Step:      step,
			State:     "failed",
			Message:   fmt.Sprintf("未检测到 %s 官方 CLI，请点击上方「一键安装 CLI」后再扫码授权", platformDisplayName(acc.Platform)),
		}
		setLiveOAuthJob(ctx, job)
		return job, nil
	}

	// Cancel any previous in-flight OAuth process for this account.
	liveOAuthMu.Lock()
	if prevCancel, ok := liveOAuthCancels[acc.ID]; ok {
		prevCancel()
		delete(liveOAuthCancels, acc.ID)
	}
	runCtx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
	liveOAuthCancels[acc.ID] = cancel
	liveOAuthMu.Unlock()

	profile := acc.Profile
	if profile == "" {
		profile = acc.ID
	}

	// Feishu Step 2 (login): use device flow JSON so verification_url is returned immediately!
	if acc.Platform == "feishu" && step == "login" {
		const readScopes = "im:message:readonly im:chat:readonly contact:user.base:readonly offline_access"
		startCtx, startCancel := context.WithTimeout(runCtx, 25*time.Second)
		cmd := exec.CommandContext(startCtx, bin, "auth", "login", "--scope", readScopes, "--no-wait", "--json", "--profile", profile)
		cmd.Env = sanitizedCLIEnv(acc)
		if acc.CLIHome != "" {
			_ = os.MkdirAll(acc.CLIHome, 0o700)
			cmd.Dir = acc.CLIHome
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		runErr := cmd.Run()
		startCancel()

		var dev map[string]any
		_ = json.Unmarshal(out.Bytes(), &dev)
		verifyURL, _ := dev["verification_url"].(string)
		deviceCode, _ := dev["device_code"].(string)
		if runErr != nil || deviceCode == "" || !safeOAuthURL(verifyURL) {
			cancel()
			errMsg := strings.TrimSpace(out.String())
			if errMsg == "" && runErr != nil {
				errMsg = runErr.Error()
			}
			if len(errMsg) > 220 {
				errMsg = errMsg[:220]
			}
			job := OAuthJob{
				AccountID: acc.ID,
				Platform:  acc.Platform,
				Step:      "login",
				State:     "failed",
				Message:   fmt.Sprintf("获取飞书本人授权二维码失败（请确认已完成第 1 步配置应用）：%s", errMsg),
			}
			setLiveOAuthJob(ctx, job)
			return job, nil
		}

		job := OAuthJob{
			AccountID:        acc.ID,
			Platform:         acc.Platform,
			Step:             "login",
			State:            "waiting",
			AuthorizationURL: verifyURL,
			Message:          "请使用手机飞书扫码完成本人授权（二维码 2/2）",
		}
		setLiveOAuthJob(ctx, job)

		go func() {
			defer cancel()
			pollCmd := exec.CommandContext(runCtx, bin, "auth", "login", "--device-code", deviceCode, "--json", "--profile", profile)
			pollCmd.Env = sanitizedCLIEnv(acc)
			if acc.CLIHome != "" {
				pollCmd.Dir = acc.CLIHome
			}
			var pollOut bytes.Buffer
			pollCmd.Stdout = &pollOut
			pollCmd.Stderr = &pollOut
			if err := pollCmd.Run(); err != nil {
				if runCtx.Err() != nil {
					return
				}
				setLiveOAuthJob(ctx, OAuthJob{
					AccountID: acc.ID,
					Platform:  acc.Platform,
					Step:      "login",
					State:     "failed",
					Message:   "飞书本人授权未完成，请重试扫码",
				})
				return
			}
			markAccountConnected(ctx, acc.ID, profile)
			setLiveOAuthJob(ctx, OAuthJob{
				AccountID: acc.ID,
				Platform:  acc.Platform,
				Step:      "login",
				State:     "completed",
				Message:   "飞书本人授权已完成，可以开始同步消息",
			})
		}()
		return job, nil
	}

	// Feishu Step 1 (config init --new) OR DingTalk Step 1 (dws auth login --device)
	var cliArgs []string
	var startMsg, waitMsg, doneMsg string
	if acc.Platform == "feishu" {
		cliArgs = []string{"config", "init", "--new", "--name", profile}
		startMsg = "正在获取飞书应用配置二维码（二维码 1/2）..."
		waitMsg = "请使用手机飞书扫码创建/配置应用（二维码 1/2），完成后将自动进入第 2 步本人授权"
		doneMsg = "飞书应用配置已完成，请继续第 2 步本人扫码授权"
	} else {
		cliArgs = []string{"auth", "login", "--device", "--no-browser", "--format", "json"}
		startMsg = "正在获取钉钉扫码授权地址..."
		waitMsg = "请使用手机钉钉扫码完成本人授权"
		doneMsg = "钉钉本人授权已完成，可以开始同步消息"
	}

	initJob := OAuthJob{
		AccountID: acc.ID,
		Platform:  acc.Platform,
		Step:      step,
		State:     "starting",
		Message:   startMsg,
	}
	setLiveOAuthJob(ctx, initJob)

	go func() {
		defer cancel()
		cmd := exec.CommandContext(runCtx, bin, cliArgs...)
		cmd.Env = sanitizedCLIEnv(acc)
		if acc.CLIHome != "" {
			_ = os.MkdirAll(acc.CLIHome, 0o700)
			cmd.Dir = acc.CLIHome
		}
		var rawLog bytes.Buffer
		w := &lineScanWriter{onLine: func(line string) {
			rawLog.WriteString(line + "\n")
			clean := ansiStripRe.ReplaceAllString(line, "")
			clean = strings.NewReplacer(`\u0026`, "&", `\/`, "/").Replace(clean)
			for _, candidate := range urlRe.FindAllString(clean, -1) {
				candidate = strings.TrimRight(candidate, "),.;")
				if !safeOAuthURL(candidate) {
					continue
				}
				setLiveOAuthJob(ctx, OAuthJob{
					AccountID:        acc.ID,
					Platform:         acc.Platform,
					Step:             step,
					State:            "waiting",
					AuthorizationURL: candidate,
					Message:          waitMsg,
				})
				break
			}
		}}
		cmd.Stdout = w
		cmd.Stderr = w
		err := cmd.Run()
		w.flush()
		if runCtx.Err() != nil {
			return
		}
		if err != nil {
			tail := strings.TrimSpace(rawLog.String())
			if len(tail) > 220 {
				tail = tail[len(tail)-220:]
			}
			setLiveOAuthJob(ctx, OAuthJob{
				AccountID: acc.ID,
				Platform:  acc.Platform,
				Step:      step,
				State:     "failed",
				Message:   fmt.Sprintf("授权未完成，请重试（%s）", tail),
			})
			return
		}
		if acc.Platform == "dingtalk" {
			markAccountConnected(ctx, acc.ID, profile)
		}
		setLiveOAuthJob(ctx, OAuthJob{
			AccountID: acc.ID,
			Platform:  acc.Platform,
			Step:      step,
			State:     "completed",
			Message:   doneMsg,
		})
	}()

	return initJob, nil
}

func markAccountConnected(ctx *sdk.Ctx, accountID, profile string) {
	accounts, err := loadAccounts(ctx)
	if err != nil {
		return
	}
	now := time.Now().Format(time.RFC3339)
	for i := range accounts {
		if accounts[i].ID == accountID {
			accounts[i].Connected = true
			if accounts[i].Profile == "" && profile != "" {
				accounts[i].Profile = profile
			}
			accounts[i].UpdatedAt = now
		}
	}
	_ = saveAccounts(ctx, accounts)
}

func oauthStatus(ctx *sdk.Ctx, args map[string]string) (any, error) {
	accountID := strings.TrimSpace(args["account_id"])
	if accountID != "" {
		liveOAuthMu.Lock()
		if j, ok := liveOAuthJobs[accountID]; ok {
			liveOAuthMu.Unlock()
			return j, nil
		}
		liveOAuthMu.Unlock()
	}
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
