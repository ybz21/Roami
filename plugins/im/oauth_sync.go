package im

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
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
	JobID            string   `json:"job_id,omitempty"`
	AccountID        string   `json:"account_id"`
	Platform         string   `json:"platform"`
	Step             string   `json:"step,omitempty"` // config | login
	State            string   `json:"state"`          // starting | waiting_app | waiting | completed | failed
	AuthorizationURL string   `json:"authorization_url,omitempty"`
	ApplicationURL   string   `json:"application_url,omitempty"`
	AppMissingScopes []string `json:"app_missing_scopes,omitempty"`
	Message          string   `json:"message,omitempty"`
	PID              int      `json:"pid,omitempty"`
	LogFile          string   `json:"log_file,omitempty"`
	Profile          string   `json:"profile,omitempty"`
	RequestedScopes  []string `json:"requested_scopes,omitempty"`
	UpdatedAt        string   `json:"updated_at"`
}

// OAuthPermissionScope reports whether a single OAuth scope is granted and enabled on the app.
type OAuthPermissionScope struct {
	Scope      string `json:"scope"`
	Name       string `json:"name,omitempty"`
	Default    bool   `json:"default,omitempty"`
	Granted    bool   `json:"granted"`
	AppEnabled *bool  `json:"app_enabled"`
}

// OAuthPermissionGroup groups related Feishu scopes for UI presentation.
type OAuthPermissionGroup struct {
	ID          string                 `json:"id"`
	Name        string                 `json:"name,omitempty"`
	Description string                 `json:"description,omitempty"`
	Tier        string                 `json:"tier,omitempty"` // basic | advanced
	Ready       bool                   `json:"ready"`
	Granted     int                    `json:"granted"`
	Total       int                    `json:"total"`
	Scopes      []OAuthPermissionScope `json:"scopes"`
}

// OAuthPermissionsResult is the structured permission status returned to the Web UI.
type OAuthPermissionsResult struct {
	AccountID     string                 `json:"account_id"`
	Platform      string                 `json:"platform"`
	Profile       string                 `json:"profile"`
	AppConfigured bool                   `json:"app_configured"`
	UserAvailable bool                   `json:"user_available"`
	GrantedScopes []string               `json:"granted_scopes"`
	DefaultScopes []string               `json:"default_scopes"`
	Groups        []OAuthPermissionGroup `json:"groups"`
}

var validScopeRe = regexp.MustCompile(`^[a-zA-Z0-9:._-]+$`)

func parseScopeList(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
	})
	seen := make(map[string]bool, len(parts))
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || !validScopeRe.MatchString(p) || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func hasFeishuScope(granted map[string]bool, scope string) bool {
	if granted[scope] {
		return true
	}
	if scope == "im:message.send_as_user" && granted["im:message:send_as_user"] {
		return true
	}
	if scope == "im:message:send_as_user" && granted["im:message.send_as_user"] {
		return true
	}
	return false
}

func includesFeishuSendScope(scopes []string) bool {
	for _, s := range scopes {
		if s == "im:message.send_as_user" || s == "im:message:send_as_user" {
			return true
		}
	}
	return false
}

func buildFeishuLoginArgs(profile string, requestedScopes []string) []string {
	if len(requestedScopes) > 0 {
		return []string{"auth", "login", "--scope", strings.Join(requestedScopes, " "), "--no-wait", "--json", "--profile", profile}
	}
	return []string{"auth", "login", "--domain", "im,contact", "--scope", "im:message.send_as_user", "--no-wait", "--json", "--profile", profile}
}

// oauthPermissions returns structured Feishu permission group status for the Web UI.
func oauthPermissions(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "oauth-permissions"); err != nil {
		return nil, err
	}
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
	if acc.Platform != "feishu" {
		return nil, fmt.Errorf("platform %q does not support oauth-permissions", acc.Platform)
	}
	bin := findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
	if bin == "" {
		return nil, fmt.Errorf("未检测到飞书官方 CLI")
	}
	profile := acc.Profile
	if profile == "" {
		profile = acc.ID
	}

	statusOut, statusErr := runFeishuCLIJSON(acc, bin, []string{"auth", "status", "--json", "--profile", profile}, 8*time.Second)
	var statusParsed map[string]any
	if json.Unmarshal(statusOut, &statusParsed) != nil {
		if statusErr != nil {
			return nil, fmt.Errorf("读取飞书权限状态失败: %v", statusErr)
		}
		return nil, fmt.Errorf("飞书 CLI 返回了无法解析的权限状态")
	}
	var scopesOut []byte
	if strings.TrimSpace(anyString(statusParsed["appId"])) != "" {
		scopesOut, _ = runFeishuCLIJSON(acc, bin, []string{"auth", "scopes", "--json", "--profile", profile}, 8*time.Second)
	}

	return parseFeishuOAuthPermissions(acc.ID, profile, statusOut, scopesOut), nil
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
	safeFileRe  = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)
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

func oauthRuntimeDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join("/tmp", "roami-im-oauth")
	}
	return filepath.Join(home, ".roami", "plugins", "roam.im-bridge", "oauth")
}

var (
	oauthMu            sync.Mutex
	oauthTransitioning = map[string]string{}
)

func saveOAuthJob(ctx *sdk.Ctx, job OAuthJob) {
	oauthMu.Lock()
	defer oauthMu.Unlock()
	job.UpdatedAt = time.Now().Format(time.RFC3339)
	jobs, _ := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey)
	jobs[job.AccountID] = job
	_ = saveJSONMap(ctx, storageOAuthJobsKey, jobs)
}

func saveOAuthJobIfCurrent(ctx *sdk.Ctx, job OAuthJob) (OAuthJob, bool) {
	oauthMu.Lock()
	defer oauthMu.Unlock()
	jobs, _ := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey)
	if cur, exists := jobs[job.AccountID]; exists && job.JobID != "" && cur.JobID != "" && cur.JobID != job.JobID {
		return cur, false
	}
	job.UpdatedAt = time.Now().Format(time.RFC3339)
	jobs[job.AccountID] = job
	_ = saveJSONMap(ctx, storageOAuthJobsKey, jobs)
	return job, true
}

func truncateRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[:maxRunes])
}

func tailRunes(s string, maxRunes int) string {
	r := []rune(s)
	if len(r) <= maxRunes {
		return s
	}
	return string(r[len(r)-maxRunes:])
}

func sanitizeOAuthErrText(raw string) string {
	clean := strings.TrimSpace(ansiStripRe.ReplaceAllString(raw, ""))
	if clean == "" {
		return ""
	}
	lower := strings.ToLower(clean)
	for _, secretKey := range []string{"device_code", "access_token", "refresh_token", "client_secret"} {
		if strings.Contains(lower, secretKey) {
			return "飞书返回异常，请重试"
		}
	}
	return tailRunes(clean, 220)
}

func isPIDAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	return syscall.Kill(pid, 0) == nil
}

func stopOAuthPID(pid int) {
	if pid > 0 {
		_ = syscall.Kill(pid, syscall.SIGTERM)
	}
}

func extractURLFromText(raw string) string {
	clean := ansiStripRe.ReplaceAllString(raw, "")
	clean = strings.NewReplacer(`\u0026`, "&", `\/`, "/").Replace(clean)
	for _, candidate := range urlRe.FindAllString(clean, -1) {
		candidate = strings.TrimRight(candidate, "),.;")
		if safeOAuthURL(candidate) {
			return candidate
		}
	}
	return ""
}

func spawnDetachedCLI(acc ConnectorAccount, bin string, cliArgs []string, logPath string) (int, error) {
	if err := os.MkdirAll(filepath.Dir(logPath), 0o700); err != nil {
		return 0, err
	}
	logFile, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return 0, err
	}
	defer logFile.Close()

	cmd := exec.Command(bin, cliArgs...)
	cmd.Env = sanitizedCLIEnv(acc)
	if acc.CLIHome != "" {
		_ = os.MkdirAll(acc.CLIHome, 0o700)
		cmd.Dir = acc.CLIHome
	}
	cmd.Stdin = nil
	cmd.Stdout = logFile
	cmd.Stderr = logFile
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	_ = cmd.Process.Release()
	return pid, nil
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

func newOAuthJobID() string {
	return fmt.Sprintf("job_%d", time.Now().UnixNano())
}

func startFeishuUserLogin(ctx *sdk.Ctx, acc ConnectorAccount, bin, profile, jobID string, requestedScopes []string, logPath string, replace bool) OAuthJob {
	if jobID == "" {
		jobID = newOAuthJobID()
	}
	persist := func(job OAuthJob) OAuthJob {
		if replace {
			saveOAuthJob(ctx, job)
			return job
		}
		saved, ok := saveOAuthJobIfCurrent(ctx, job)
		if !ok && job.PID > 0 {
			stopOAuthPID(job.PID)
		}
		return saved
	}

	startCtx, startCancel := context.WithTimeout(context.Background(), 20*time.Second)
	cmd := exec.CommandContext(startCtx, bin, buildFeishuLoginArgs(profile, requestedScopes)...)
	cmd.Env = sanitizedCLIEnv(acc)
	if acc.CLIHome != "" {
		_ = os.MkdirAll(acc.CLIHome, 0o700)
		cmd.Dir = acc.CLIHome
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	startCancel()

	var dev map[string]any
	_ = json.Unmarshal(stdout.Bytes(), &dev)
	verifyURL, _ := dev["verification_url"].(string)
	deviceCode, _ := dev["device_code"].(string)
	if runErr != nil || deviceCode == "" || !safeOAuthURL(verifyURL) {
		var errMsg string
		switch {
		case deviceCode != "" && !safeOAuthURL(verifyURL):
			errMsg = "飞书未返回有效授权地址，请重试"
		case deviceCode != "" && runErr != nil:
			// Never echo raw JSON stdout when device_code is present.
			errMsg = truncateRunes(runErr.Error(), 220)
		default:
			errMsg = sanitizeOAuthErrText(stderr.String())
			if errMsg == "" {
				errMsg = sanitizeOAuthErrText(stdout.String())
			}
			if errMsg == "" && runErr != nil {
				errMsg = truncateRunes(runErr.Error(), 220)
			}
		}
		job := OAuthJob{
			JobID:           jobID,
			AccountID:       acc.ID,
			Platform:        acc.Platform,
			Step:            "login",
			State:           "failed",
			Profile:         profile,
			RequestedScopes: requestedScopes,
			Message:         fmt.Sprintf("获取飞书本人授权二维码失败（请确认已完成第 1 步配置应用）：%s", errMsg),
		}
		return persist(job)
	}

	pid, err := spawnDetachedCLI(acc, bin, []string{"auth", "login", "--device-code", deviceCode, "--json", "--profile", profile}, logPath)
	if err != nil {
		job := OAuthJob{
			JobID:           jobID,
			AccountID:       acc.ID,
			Platform:        acc.Platform,
			Step:            "login",
			State:           "failed",
			Profile:         profile,
			RequestedScopes: requestedScopes,
			Message:         fmt.Sprintf("启动飞书授权监听进程失败：%v", err),
		}
		return persist(job)
	}

	waitMsg := "请使用手机飞书扫码完成本人授权（二维码 2/2）"
	if len(requestedScopes) > 0 {
		waitMsg = "请使用手机飞书扫码完成所选权限授权"
	}
	job := OAuthJob{
		JobID:            jobID,
		AccountID:        acc.ID,
		Platform:         acc.Platform,
		Step:             "login",
		State:            "waiting",
		AuthorizationURL: verifyURL,
		PID:              pid,
		LogFile:          logPath,
		Profile:          profile,
		RequestedScopes:  requestedScopes,
		Message:          waitMsg,
	}
	return persist(job)
}

// oauthStart initiates a detached asynchronous QR OAuth flow for Feishu (2-step:
// config init -> auth login) or DingTalk (1-step: dws auth login --device).
// Using a detached child process ensures the CLI survives after the short-lived
// `roami plugin run` invocation exits, and waits briefly so the QR URL is
// returned immediately on the first call.
func oauthStart(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "oauth-start"); err != nil {
		return nil, err
	}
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

	jobID := newOAuthJobID()
	if bin == "" {
		job := OAuthJob{
			JobID:     jobID,
			AccountID: acc.ID,
			Platform:  acc.Platform,
			Step:      step,
			State:     "failed",
			Message:   fmt.Sprintf("未检测到 %s 官方 CLI，请点击上方「一键安装官方 CLI」后再扫码授权", platformDisplayName(acc.Platform)),
		}
		saveOAuthJob(ctx, job)
		return job, nil
	}

	// Stop any previous detached OAuth child for this account.
	oauthMu.Lock()
	prevJobs, _ := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey)
	delete(oauthTransitioning, acc.ID)
	oauthMu.Unlock()
	if prev, ok := prevJobs[acc.ID]; ok && prev.PID > 0 {
		stopOAuthPID(prev.PID)
	}

	profile := acc.Profile
	if profile == "" {
		profile = acc.ID
	}
	var requestedScopes []string
	if acc.Platform == "feishu" && step == "login" {
		rawScopes := strings.TrimSpace(args["scopes"])
		if rawScopes != "" {
			requestedScopes = parseScopeList(rawScopes)
			if len(requestedScopes) == 0 {
				return nil, fmt.Errorf("所选权限参数无效")
			}
		}
	}
	safeID := safeFileRe.ReplaceAllString(acc.ID, "_")
	logPath := filepath.Join(oauthRuntimeDir(), fmt.Sprintf("%s_%s.log", safeID, step))

	// Fast-path: if this step is already satisfied, skip re-spawning the CLI.
	if ok, msg, userID := verifyPlatformAuth(acc, profile, step, requestedScopes); ok {
		if acc.Platform == "dingtalk" || step == "login" {
			markAccountConnected(ctx, acc.ID, profile, userID)
		} else if acc.Profile == "" {
			for i := range accounts {
				if accounts[i].ID == acc.ID {
					accounts[i].Profile = profile
					accounts[i].UpdatedAt = time.Now().Format(time.RFC3339)
				}
			}
			_ = saveAccounts(ctx, accounts)
		}
		job := OAuthJob{
			JobID:           jobID,
			AccountID:       acc.ID,
			Platform:        acc.Platform,
			Step:            step,
			State:           "completed",
			Profile:         profile,
			RequestedScopes: requestedScopes,
			Message:         msg,
		}
		saveOAuthJob(ctx, job)
		return job, nil
	}

	// Feishu Step 2 (login): check app scopes first (if known), then call --no-wait --json
	// for immediate verification_url and spawn a detached `--device-code` waiter.
	if acc.Platform == "feishu" && step == "login" {
		if appID, brand, missing, known := checkFeishuAppMissingScopes(acc, bin, profile, requestedScopes); known && len(missing) > 0 {
			job := OAuthJob{
				JobID:            jobID,
				AccountID:        acc.ID,
				Platform:         acc.Platform,
				Step:             "login",
				State:            "waiting_app",
				ApplicationURL:   feishuScopeApplyURL(brand, appID, missing),
				AppMissingScopes: missing,
				LogFile:          logPath,
				Profile:          profile,
				RequestedScopes:  requestedScopes,
				Message:          "等待本次选择的应用权限开通，可在飞书开通后自动继续，或减少权限后重新申请",
			}
			saveOAuthJob(ctx, job)
			return job, nil
		}
		return startFeishuUserLogin(ctx, acc, bin, profile, jobID, requestedScopes, logPath, true), nil
	}

	// Feishu Step 1 (config init --new) OR DingTalk Step 1 (dws auth login --device)
	var cliArgs []string
	var startMsg, waitMsg string
	if acc.Platform == "feishu" {
		cliArgs = []string{"config", "init", "--new", "--name", profile}
		startMsg = "正在获取飞书应用配置二维码（二维码 1/2）..."
		waitMsg = "请使用手机飞书扫码创建/配置应用（二维码 1/2），完成后将自动进入第 2 步本人授权"
	} else {
		cliArgs = []string{"auth", "login", "--device", "--no-browser", "--format", "json"}
		startMsg = "正在获取钉钉扫码授权地址..."
		waitMsg = "请使用手机钉钉扫码完成本人授权"
	}

	pid, err := spawnDetachedCLI(acc, bin, cliArgs, logPath)
	if err != nil {
		job := OAuthJob{
			JobID:     jobID,
			AccountID: acc.ID,
			Platform:  acc.Platform,
			Step:      step,
			State:     "failed",
			Profile:   profile,
			Message:   fmt.Sprintf("启动 %s 授权进程失败：%v", platformDisplayName(acc.Platform), err),
		}
		saveOAuthJob(ctx, job)
		return job, nil
	}

	// Wait up to 8s for the detached CLI to emit its QR URL so the modal renders
	// the QR code immediately instead of spinning!
	foundURL := ""
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		if data, rerr := os.ReadFile(logPath); rerr == nil && len(data) > 0 {
			if u := extractURLFromText(string(data)); u != "" {
				foundURL = u
				break
			}
		}
		if !isPIDAlive(pid) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}

	job := OAuthJob{
		JobID:            jobID,
		AccountID:        acc.ID,
		Platform:         acc.Platform,
		Step:             step,
		State:            "starting",
		AuthorizationURL: foundURL,
		PID:              pid,
		LogFile:          logPath,
		Profile:          profile,
		Message:          startMsg,
	}
	if foundURL != "" {
		job.State = "waiting"
		job.Message = waitMsg
	} else if !isPIDAlive(pid) {
		data, _ := os.ReadFile(logPath)
		tail := sanitizeOAuthErrText(string(data))
		job.State = "failed"
		job.Message = fmt.Sprintf("获取授权二维码失败：%s", tail)
	}
	saveOAuthJob(ctx, job)
	return job, nil
}

func verifyPlatformAuth(acc ConnectorAccount, profile, step string, requestedScopes []string) (bool, string, string) {
	cctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	switch acc.Platform {
	case "feishu":
		bin := findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
		if bin == "" {
			return false, "未检测到飞书官方 CLI", ""
		}
		cmd := exec.CommandContext(cctx, bin, "auth", "status", "--json", "--profile", profile)
		cmd.Env = sanitizedCLIEnv(acc)
		if acc.CLIHome != "" {
			cmd.Dir = acc.CLIHome
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		_ = cmd.Run()
		var parsed map[string]any
		if json.Unmarshal(out.Bytes(), &parsed) == nil {
			appID, _ := parsed["appId"].(string)
			if step == "config" {
				if appID != "" {
					return true, "飞书应用配置已完成，请继续第 2 步本人扫码授权", ""
				}
				return false, "", ""
			}
			identities, _ := parsed["identities"].(map[string]any)
			userObj, _ := identities["user"].(map[string]any)
			scopeStr, _ := userObj["scope"].(string)
			avail, _ := userObj["available"].(bool)
			if !avail {
				return false, "", ""
			}
			openID, _ := userObj["openId"].(string)
			grantedSet := make(map[string]bool)
			for _, s := range parseScopeList(scopeStr) {
				grantedSet[s] = true
			}
			if len(requestedScopes) > 0 {
				onlyOffline := true
				for _, req := range requestedScopes {
					if req != "offline_access" {
						onlyOffline = false
						break
					}
				}
				if onlyOffline {
					if !hasFeishuScope(grantedSet, "offline_access") {
						return false, "", ""
					}
				} else if len(grantedSet) == 0 || len(missingFeishuScopes(requestedScopes, grantedSet)) > 0 {
					return false, "", ""
				}
				if includesFeishuSendScope(requestedScopes) {
					return true, "飞书本人授权已完成（含发信权限），可以开始同步与发信", openID
				}
				return true, "飞书所选权限已授权，可以开始同步消息", openID
			}
			if hasFeishuScope(grantedSet, "im:message.send_as_user") {
				return true, "飞书本人授权已完成（含收发消息权限），可以开始同步与发信", openID
			}
		}
		return false, "", ""
	case "dingtalk":
		bin := findPlatformBinary("dws", os.Getenv("ROAMI_DWS_CLI"))
		if bin == "" {
			return false, "未检测到钉钉官方 CLI", ""
		}
		cmd := exec.CommandContext(cctx, bin, "auth", "status", "--readonly", "--format", "json")
		cmd.Env = sanitizedCLIEnv(acc)
		if acc.CLIHome != "" {
			cmd.Dir = acc.CLIHome
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		raw := out.String()
		if err == nil && (strings.Contains(raw, `"authenticated":true`) || strings.Contains(raw, `"available":true`)) {
			return true, "钉钉本人授权已完成，可以开始同步消息", ""
		}
		return false, "", ""
	}
	return false, "", ""
}

func markAccountConnected(ctx *sdk.Ctx, accountID, profile, userID string) {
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
			if userID != "" {
				accounts[i].UserID = userID
			}
			accounts[i].UpdatedAt = now
		}
	}
	_ = saveAccounts(ctx, accounts)
}

func oauthStatus(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "oauth-status"); err != nil {
		return nil, err
	}
	accountID := strings.TrimSpace(args["account_id"])
	jobs, err := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey)
	if err != nil {
		return nil, err
	}
	if accountID == "" {
		return map[string]any{"items": jobs}, nil
	}
	job, ok := jobs[accountID]
	if !ok {
		return OAuthJob{AccountID: accountID, State: "idle"}, nil
	}
	if job.State == "waiting_app" {
		oauthMu.Lock()
		alreadyTransitioning := job.JobID != "" && oauthTransitioning[accountID] == job.JobID
		oauthMu.Unlock()
		if alreadyTransitioning {
			job.Message = "应用权限已开通，正在获取本人授权二维码..."
			return job, nil
		}
		accounts, _ := loadAccounts(ctx)
		if acc, rerr := resolveTargetAccount(accounts, accountID, ""); rerr == nil && acc.Platform == "feishu" {
			bin := findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
			if bin != "" {
				profile := job.Profile
				if profile == "" {
					profile = acc.Profile
				}
				if profile == "" {
					profile = acc.ID
				}
				if appID, brand, missing, known := checkFeishuAppMissingScopes(acc, bin, profile, job.RequestedScopes); known {
					if len(missing) == 0 {
						// Atomically claim transition ownership under oauthMu to prevent double-spawn
						// without ever writing a PID=0 "starting" job to storage.
						oauthMu.Lock()
						latestJobs, _ := loadJSONMap[OAuthJob](ctx, storageOAuthJobsKey)
						latest, exists := latestJobs[accountID]
						if !exists {
							oauthMu.Unlock()
							return OAuthJob{AccountID: accountID, State: "idle"}, nil
						}
						if latest.JobID != job.JobID || latest.State != "waiting_app" {
							oauthMu.Unlock()
							return latest, nil
						}
						if oauthTransitioning[accountID] == job.JobID {
							oauthMu.Unlock()
							latest.Message = "应用权限已开通，正在获取本人授权二维码..."
							return latest, nil
						}
						oauthTransitioning[accountID] = job.JobID
						oauthMu.Unlock()
						defer func() {
							oauthMu.Lock()
							if oauthTransitioning[accountID] == job.JobID {
								delete(oauthTransitioning, accountID)
							}
							oauthMu.Unlock()
						}()

						logPath := job.LogFile
						if logPath == "" {
							safeID := safeFileRe.ReplaceAllString(acc.ID, "_")
							logPath = filepath.Join(oauthRuntimeDir(), fmt.Sprintf("%s_login.log", safeID))
						}
						return startFeishuUserLogin(ctx, acc, bin, profile, job.JobID, job.RequestedScopes, logPath, false), nil
					}
					nextAppURL := feishuScopeApplyURL(brand, appID, missing)
					if nextAppURL != job.ApplicationURL || strings.Join(missing, ",") != strings.Join(job.AppMissingScopes, ",") {
						job.AppMissingScopes = missing
						job.ApplicationURL = nextAppURL
						saved, _ := saveOAuthJobIfCurrent(ctx, job)
						return saved, nil
					}
				}
			}
		}
		return job, nil
	}
	if job.State != "starting" && job.State != "waiting" {
		return job, nil
	}

	// Refresh URL from the detached child's log file if still starting.
	if job.LogFile != "" {
		if data, rerr := os.ReadFile(job.LogFile); rerr == nil && len(data) > 0 {
			if job.AuthorizationURL == "" {
				if u := extractURLFromText(string(data)); u != "" {
					job.AuthorizationURL = u
					job.State = "waiting"
					if job.Platform == "feishu" && job.Step == "config" {
						job.Message = "请使用手机飞书扫码创建/配置应用（二维码 1/2），完成后将自动进入第 2 步本人授权"
					} else if job.Platform == "feishu" {
						job.Message = "请使用手机飞书扫码完成本人授权（二维码 2/2）"
					} else {
						job.Message = "请使用手机钉钉扫码完成本人授权"
					}
					saveOAuthJob(ctx, job)
				}
			}
		}
	}

	// When the detached CLI exits, verify whether auth succeeded or failed.
	if !isPIDAlive(job.PID) {
		accounts, _ := loadAccounts(ctx)
		if acc, rerr := resolveTargetAccount(accounts, accountID, ""); rerr == nil {
			profile := job.Profile
			if profile == "" {
				profile = acc.Profile
			}
			if profile == "" {
				profile = acc.ID
			}
			if ok, msg, userID := verifyPlatformAuth(acc, profile, job.Step, job.RequestedScopes); ok {
				job.State = "completed"
				job.AuthorizationURL = ""
				job.Message = msg
				if job.Platform == "dingtalk" || job.Step == "login" {
					markAccountConnected(ctx, acc.ID, profile, userID)
				} else if acc.Profile == "" {
					// Record profile name after Feishu step 1 config init
					for i := range accounts {
						if accounts[i].ID == acc.ID {
							accounts[i].Profile = profile
							accounts[i].UpdatedAt = time.Now().Format(time.RFC3339)
						}
					}
					_ = saveAccounts(ctx, accounts)
				}
				saved, _ := saveOAuthJobIfCurrent(ctx, job)
				return saved, nil
			}
		}
		tail := ""
		if job.LogFile != "" {
			if data, rerr := os.ReadFile(job.LogFile); rerr == nil {
				tail = sanitizeOAuthErrText(string(data))
			}
		}
		job.State = "failed"
		job.AuthorizationURL = ""
		if tail != "" {
			job.Message = fmt.Sprintf("授权未完成，请重试（%s）", tail)
		} else {
			job.Message = "授权进程已退出，请点击重新获取二维码"
		}
		saved, _ := saveOAuthJobIfCurrent(ctx, job)
		return saved, nil
	}
	return job, nil
}

// syncAccount pulls incremental messages from connected Feishu/DingTalk CLIs
// (when available), deduplicates them into local storage, and evaluates ONLY
// messages newer than each account's incremental cursor watermark.
func syncAccount(ctx *sdk.Ctx, args map[string]string) (any, error) {
	now := time.Now()
	accountID := strings.TrimSpace(args["account_id"])
	rescan := args["rescan"] == "true" || args["rescan"] == "1"
	shouldPull := args["pull"] != "false" && args["pull"] != "0"
	backfillHours := 0
	if h, err := strconv.Atoi(strings.TrimSpace(args["hours"])); err == nil && h > 0 {
		if h > 168 {
			h = 168
		}
		backfillHours = h
	} else if rescan {
		backfillHours = 24
	}

	cursors, err := loadJSONMap[SyncCursor](ctx, storageSyncCursorsKey)
	if err != nil {
		return nil, err
	}
	accounts, _ := loadAccounts(ctx)
	accounts = hydrateAccountUserID(ctx, accounts)
	selfByAcc := map[string]string{}
	for _, a := range accounts {
		if a.UserID != "" {
			selfByAcc[a.ID] = a.UserID
		}
	}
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
			effectiveLastPullS := cur.LastPullS
			if backfillHours > 0 {
				wantStart := now.Unix() - int64(backfillHours)*3600 + 60
				if effectiveLastPullS == 0 || wantStart < effectiveLastPullS {
					effectiveLastPullS = wantStart
				}
			}
			pulled, nextPullS, pullErr := pullAccountMessages(ctx, acc, effectiveLastPullS, now)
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
			cur.LastSyncAt = now.Format(time.RFC3339)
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
		if selfID := selfByAcc[m.AccountID]; selfID != "" && m.SenderID == selfID {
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
	sendsByMsg := indexSendsByMsgID(ctx)
	seenIdx := make(map[string]int, len(existing))
	for i, m := range existing {
		seenIdx[m.AccountID+":"+m.ID] = i
	}
	added := 0
	dirty := false
	for _, m := range incoming {
		key := m.AccountID + ":" + m.ID
		if m.ID == "" {
			continue
		}
		if idx, exists := seenIdx[key]; exists {
			prev := existing[idx]
			healed := applyReceiptOrigin(prev, sendsByMsg)
			if healed.Direction != prev.Direction || healed.SendOrigin != prev.SendOrigin ||
				healed.ViaAgent != prev.ViaAgent || healed.AgentSessionID != prev.AgentSessionID ||
				healed.AgentSessionLabel != prev.AgentSessionLabel {
				existing[idx] = healed
				dirty = true
			}
			continue
		}
		m = applyReceiptOrigin(m, sendsByMsg)
		seenIdx[key] = len(existing)
		existing = append(existing, m)
		added++
		dirty = true
	}
	if dirty {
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
		startS = endS - 86400 // Default first pull window: last 24 hours
	}
	switch acc.Platform {
	case "feishu":
		bin := findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
		if bin == "" {
			return nil, lastPullS, nil
		}
		cliArgs := []string{
			"im", "+messages-search", "--as", "user", "--query", "",
			"--start", time.Unix(startS, 0).Format(time.RFC3339),
			"--end", time.Unix(endS, 0).Format(time.RFC3339),
			"--page-size", "50", "--no-reactions", "--format", "json",
		}
		if acc.Profile != "" {
			cliArgs = append([]string{"--profile", acc.Profile}, cliArgs...)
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

// hydrateAccountUserID lazily populates missing UserID for connected Feishu
// accounts via `lark-cli auth status --json` and persists the updated list.
func hydrateAccountUserID(ctx *sdk.Ctx, accounts []ConnectorAccount) []ConnectorAccount {
	var bin string
	changed := false
	for i := range accounts {
		acc := accounts[i]
		if acc.Platform != "feishu" || !acc.Connected || strings.TrimSpace(acc.UserID) != "" {
			continue
		}
		if bin == "" {
			bin = findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
			if bin == "" {
				break
			}
		}
		cliArgs := []string{"auth", "status", "--json"}
		if profile := strings.TrimSpace(acc.Profile); profile != "" {
			cliArgs = append(cliArgs, "--profile", profile)
		}
		cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(cctx, bin, cliArgs...)
		cmd.Env = sanitizedCLIEnv(acc)
		if acc.CLIHome != "" {
			cmd.Dir = acc.CLIHome
		}
		var out bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		_ = cmd.Run()
		cancel()

		var parsed map[string]any
		if json.Unmarshal(out.Bytes(), &parsed) != nil {
			continue
		}
		identities, _ := parsed["identities"].(map[string]any)
		userObj, _ := identities["user"].(map[string]any)
		openID := strings.TrimSpace(anyString(userObj["openId"]))
		if openID == "" {
			continue
		}
		accounts[i].UserID = openID
		accounts[i].UpdatedAt = time.Now().Format(time.RFC3339)
		changed = true
	}
	if changed {
		_ = saveAccounts(ctx, accounts)
	}
	return accounts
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
		chatType, _ := r["chat_type"].(string)
		if chatType != "group" {
			chatType = "p2p"
		}
		chatName := strings.TrimSpace(anyString(r["chat_name"]))
		partnerMap, _ := r["chat_partner"].(map[string]any)
		partnerOpenID := strings.TrimSpace(anyString(partnerMap["open_id"]))

		dir := "inbound"
		if acc.UserID != "" && senderID == acc.UserID {
			dir = "outbound"
		}
		if chatType == "p2p" && partnerOpenID != "" {
			if senderID != "" && senderID != partnerOpenID {
				dir = "outbound"
			} else if senderID == partnerOpenID && chatName == "" && senderName != "" {
				chatName = senderName
			}
			if chatName == "" {
				if partnerName := strings.TrimSpace(anyString(partnerMap["name"])); partnerName != "" {
					chatName = partnerName
				}
			}
		}
		out = append(out, ConnectorMessage{
			ID:          anyString(r["message_id"]),
			AccountID:   acc.ID,
			Platform:    "feishu",
			ChatID:      anyString(r["chat_id"]),
			ChatName:    chatName,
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
	for _, layout := range []string{"2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, s, time.Local); err == nil {
			return t.UnixMilli()
		}
	}
	return time.Now().UnixMilli()
}

// detectLocalCredentials checks local official CLI availability (lark-cli / dws)
// for Feishu and DingTalk personal OAuth and message sync (user-only).
func detectLocalCredentials(ctx *sdk.Ctx, _ map[string]string) (any, error) {
	if err := requireWebActor(ctx, "detect-local"); err != nil {
		return nil, err
	}
	feishuBin := findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
	dingtalkBin := findPlatformBinary("dws", os.Getenv("ROAMI_DWS_CLI"))

	return map[string]any{
		"feishu_cli_ready":   feishuBin != "",
		"dingtalk_cli_ready": dingtalkBin != "",
	}, nil
}
