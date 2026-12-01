package plugin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/cli/spawn"
	"github.com/ybz21/Roami/internal/id"
	"github.com/ybz21/Roami/internal/plugin/rpc"
	"github.com/ybz21/Roami/internal/procctl"
	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessionstore"
	"github.com/ybz21/Roami/internal/tmuxruntime"
)

// HostAPI serves roam/* platform calls for one hosted plugin. 它是"平台 API →
// Roami 原语"的唯一翻译处:权限检查与审计都发生在这里
// (docs/design/plugin/04-architecture.md 2.4 铁律)。
type HostAPI struct {
	Env     Env
	Store   *Store
	Plugin  RegisteredPlugin
	Actor   string // 发起方,如 cli:user
	Workdir string // 调用方工作区(CLI cwd)
	// dispatchDepth guards against sink cascades re-dispatching forever.
	dispatchDepth int
}

// Handle implements rpc.Handler for the host side of a plugin connection.
func (h *HostAPI) Handle(method string, params json.RawMessage) (any, error) {
	switch method {
	case "roam/workspace.diff":
		return h.workspaceDiff(params)
	case "roam/agent.providers":
		return h.agentProviders()
	case "roam/agent.spawn":
		return h.agentSpawn(params)
	case "roam/agent.run":
		return h.agentRun(params)
	case "roam/session.wait":
		return h.sessionWait(params)
	case "roam/session.alive":
		return h.sessionAlive(params)
	case "roam/session.kill":
		return h.sessionKill(params)
	case "roam/session.capture":
		return h.sessionCapture(params)
	case "roam/session.log":
		return h.sessionLog(params)
	case "roam/session.list":
		return h.sessionList(params)
	case "roam/session.listAll":
		return h.sessionListAll(params)
	case "roam/session.send":
		return h.sessionSend(params)
	case "roam/storage.get":
		return h.storageGet(params)
	case "roam/storage.set":
		return h.storageSet(params)
	case "roam/command.exec":
		return h.commandExec(params)
	case "roam/finding.create":
		return h.findingCreate(params)
	case "roam/finding.list":
		return h.findingList(params)
	case "roam/notification.publish":
		return h.notificationPublish(params)
	case "$/log": // 插件侧日志通知(已走 stderr,此处兜底忽略)
		return nil, nil
	}
	return nil, &rpc.Error{Code: rpc.CodeUnknownMethod, Message: "unknown method: " + method}
}

func (h *HostAPI) requirePerm(perm, action, target string) error {
	if !h.Plugin.Manifest.HasPerm(perm) {
		h.audit(action, target, "denied", "missing permission "+perm)
		return &rpc.Error{Code: rpc.CodePermissionDenied, Message: "permission denied: " + perm}
	}
	return nil
}

func (h *HostAPI) audit(action, target, decision, result string) {
	h.Env.Audit(AuditEntry{
		Plugin:   h.Plugin.Manifest.ID,
		Version:  h.Plugin.Manifest.Version,
		Actor:    h.Actor,
		Action:   action,
		Target:   target,
		Decision: decision,
		Result:   result,
	})
}

// ── workspace ──

type diffResult struct {
	Branch string `json:"branch"`
	Stat   string `json:"stat"`
	Diff   string `json:"diff"`
}

func (h *HostAPI) workspaceDiff(params json.RawMessage) (any, error) {
	if err := h.requirePerm("workspace:read", "workspace.diff", h.Workdir); err != nil {
		return nil, err
	}
	var req struct {
		Base string `json:"base"`
		Dir  string `json:"dir"` // 可选:显式工作区(watcher 触发的自动互审带 workdir 标签)
	}
	_ = json.Unmarshal(params, &req)
	dir := h.Workdir
	if strings.TrimSpace(req.Dir) != "" {
		if !filepath.IsAbs(req.Dir) {
			return nil, fmt.Errorf("workspace.diff: dir must be absolute, got %q", req.Dir)
		}
		if st, err := os.Stat(req.Dir); err != nil || !st.IsDir() {
			return nil, fmt.Errorf("workspace.diff: dir not found: %s", req.Dir)
		}
		dir = req.Dir
	}
	base := orDefault(req.Base, "HEAD")
	branch := h.git(dir, "rev-parse", "--abbrev-ref", "HEAD")
	stat := h.git(dir, "diff", "--stat", base)
	diff := h.git(dir, "diff", base)
	if strings.TrimSpace(diff) == "" {
		// 无未提交变更时退回最近一次提交的 diff,便于"刚提交完求 review"的场景
		diff = h.git(dir, "show", "--format=commit %h %s", base)
		stat = h.git(dir, "show", "--stat", "--format=", base)
	}
	const capBytes = 120 * 1024
	if len(diff) > capBytes {
		diff = diff[:capBytes] + "\n...[diff truncated by roam host]"
	}
	h.audit("workspace.diff", dir, "allowed", fmt.Sprintf("%d bytes", len(diff)))
	return diffResult{Branch: strings.TrimSpace(branch), Stat: stat, Diff: diff}, nil
}

func (h *HostAPI) git(dir string, args ...string) string {
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	_ = cmd.Run()
	return out.String()
}

// ── agent ──

func (h *HostAPI) agentProviders() (any, error) {
	providers := map[string]bool{}
	for _, kind := range agent.Kinds() {
		_, err := agent.ResolveBinary(kind)
		providers[kind] = err == nil
	}
	return providers, nil
}

type spawnReq struct {
	Provider    string            `json:"provider"`
	Prompt      string            `json:"prompt"`
	SessionName string            `json:"sessionName"`
	Workdir     string            `json:"workdir"`
	Job         string            `json:"job"`
	Labels      map[string]string `json:"labels"`
	Interactive bool              `json:"interactive"` // 交互 TUI 会话(可持续对话),非一次性
}

func (h *HostAPI) agentSpawn(params json.RawMessage) (any, error) {
	var req spawnReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if err := h.requirePerm("agents:spawn", "agent.spawn", req.SessionName); err != nil {
		return nil, err
	}
	if req.SessionName == "" || req.Prompt == "" {
		return nil, fmt.Errorf("agent.spawn: sessionName and prompt are required")
	}
	rt := h.Env.RT
	// req.SessionName 现在是**展示名**：会话本身叫 id，名字写进 @roam_name。
	// 同名判定因此按展示名来（插件的幂等约定不变）。
	if alive, err := h.Env.sessionAlive(req.SessionName); err != nil {
		return nil, err
	} else if alive {
		return nil, fmt.Errorf("session already exists: %s", req.SessionName)
	}
	if err := rt.EnsureDirs(); err != nil {
		return nil, err
	}
	workdir := orDefault(req.Workdir, h.Workdir)
	ac := spawn.DefaultAgentConfig(workdir)
	if req.Provider != "" {
		if agent.Get(req.Provider) == nil {
			return nil, fmt.Errorf("unknown agent provider: %s", req.Provider)
		}
		ac.Kind = req.Provider
	}
	ac.Interactive = req.Interactive
	prepared, preparationError := ac.PrepareInteractive(rt)
	if preparationError != nil {
		h.audit("agent.lifecycle", req.SessionName, "unavailable", preparationError.Error())
	}
	ac = prepared
	sess := id.New()
	promptFile := filepath.Join(rt.LogsDir, sess+".prompt")
	if err := os.WriteFile(promptFile, []byte(req.Prompt), 0o600); err != nil {
		return nil, err
	}
	launch := ac.CommandFromPromptFile(promptFile)
	if req.Interactive {
		launch = ac.InteractiveFromPromptFile(promptFile)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	ref, err := h.Env.StartTerminal(ctx, sessionbackend.CreateSpec{
		SessionID: sess, Label: runtime.SanitizeLabel(req.SessionName), Dir: workdir,
		Cols: 220, Rows: 50, Exe: "/bin/sh", Args: []string{"-c", launch},
	}, false)
	if err != nil {
		_ = os.Remove(promptFile)
		return nil, err
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err := meta.Put(sessmeta.Row{
		Session: sess, Label: ref.Label, InitialCwd: workdir, CreatedBy: "plugin",
		Backend: string(ref.Backend), HostInstanceID: ref.HostInstanceID,
	}); err != nil {
		_ = h.Env.StopSession(sess)
		_ = os.Remove(promptFile)
		return nil, err
	}
	spawn.RecordAgentSession(rt, sess, ac)
	_ = rt.WriteTaskMeta(sess, "agent", "plugin:"+h.Plugin.Manifest.ID, workdir, req.SessionName)
	if err := h.Store.AddSession(SessionRow{Session: sess, Plugin: h.Plugin.Manifest.ID, Job: req.Job, Labels: req.Labels}); err != nil {
		_ = h.Env.StopSession(sess)
		_ = meta.OnKill(sess)
		_ = os.Remove(promptFile)
		return nil, err
	}
	if req.Interactive && ac.Kind == "claude" {
		spawn.LaunchNativeAutoconfirm(ref)
	}
	h.audit("agent.spawn", sess, "allowed", "provider="+ac.Kind)
	return map[string]string{"session": sess, "label": runtime.SanitizeLabel(req.SessionName), "provider": ac.Kind}, nil
}

// agentRun executes a one-shot agent (claude -p / codex exec) as a blocking
// host subprocess and returns its output. 与 agent.spawn 的区别:不占会话名
// 额度、不进会话列表——适合"审查"这类短时机器工作;输出即证据,全程审计。
func (h *HostAPI) agentRun(params json.RawMessage) (any, error) {
	var req struct {
		Provider   string `json:"provider"`
		Prompt     string `json:"prompt"`
		Workdir    string `json:"workdir"`
		TimeoutSec int    `json:"timeoutSec"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if err := h.requirePerm("agents:spawn", "agent.run", req.Provider); err != nil {
		return nil, err
	}
	if req.Prompt == "" {
		return nil, fmt.Errorf("agent.run: prompt is required")
	}
	workdir := orDefault(req.Workdir, h.Workdir)
	ac := spawn.DefaultAgentConfig(workdir)
	if req.Provider != "" {
		ac.Kind = req.Provider
	}
	timeout := req.TimeoutSec
	if timeout <= 0 || timeout > 3600 {
		timeout = 1800
	}
	cmd := exec.Command("sh", "-c", ac.Command(req.Prompt))
	// 补上全局 env 文件(http_proxy 等):track/plugind 拉起的宿主进程环境里
	// 往往没有这些变量,codex/claude 连不上网会一直挂到超时
	cmd.Env = append(os.Environ(), h.Env.RT.EnvPairs()...)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := runWithTimeout(cmd, time.Duration(timeout)*time.Second)
	exit := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else {
			h.audit("agent.run", ac.Kind, "allowed", "error: "+err.Error())
			return nil, err
		}
	}
	const capBytes = 512 * 1024
	output := out.String()
	if len(output) > capBytes {
		output = output[len(output)-capBytes:]
	}
	h.audit("agent.run", ac.Kind, "allowed", fmt.Sprintf("exit=%d %d bytes", exit, len(output)))
	return map[string]any{"exit": exit, "output": output, "provider": ac.Kind}, nil
}

// ── session ──

type sessionNameReq struct {
	Name       string `json:"name"`
	TailLines  int    `json:"tailLines"`
	TimeoutSec int    `json:"timeoutSec"`
	Job        string `json:"job"`
}

func (h *HostAPI) sessionWait(params json.RawMessage) (any, error) {
	var req sessionNameReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if err := h.requirePerm("sessions:read", "session.wait", req.Name); err != nil {
		return nil, err
	}
	timeout := req.TimeoutSec
	if timeout <= 0 || timeout > 3600 {
		timeout = 1800
	}
	// 插件给的可能是展示名（agent.spawn 时它自己起的那个），换算成会话名(=id)
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeout)*time.Second)
	defer cancel()
	backend, name, closeHost, err := h.Env.sessionTarget(ctx, req.Name)
	defer closeHost()
	if err != nil {
		return nil, err
	}
	done := false
	if backend.Kind() == sessionbackend.BackendTmux {
		done = h.Env.RT.WaitSession(name, timeout)
	} else {
		for ctx.Err() == nil {
			state, err := backend.Observe(ctx, name)
			if state.Status == sessionbackend.StatusExited || errors.Is(err, sessionbackend.ErrSessionNotFound) {
				done = true
				break
			}
			if err != nil {
				return nil, err
			}
			select {
			case <-ctx.Done():
			case <-time.After(500 * time.Millisecond):
			}
		}
	}
	if done {
		_ = h.Store.UpdateSessionStatus(name, "exited")
	}
	h.audit("session.wait", name, "allowed", fmt.Sprintf("done=%v", done))
	return map[string]bool{"done": done}, nil
}

// sessionAlive 是真实的存活判定。不能用 capture 探测代替:ReadCapture 在会话
// 消亡后会退回读日志文件"成功"返回,曾让陪跑 watch 永远等不到退出信号。
func (h *HostAPI) sessionAlive(params json.RawMessage) (any, error) {
	var req sessionNameReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if err := h.requirePerm("sessions:read", "session.alive", req.Name); err != nil {
		return nil, err
	}
	alive, err := h.Env.sessionAlive(req.Name)
	return map[string]bool{"alive": alive}, err
}

// sessionKill 终止一个会话。只允许杀本插件登记过的会话(spawn/track 的产物)
// ——sessions:write 给的是"对话"能力,不该顺带成为任意会话的处决权。
func (h *HostAPI) sessionKill(params json.RawMessage) (any, error) {
	var req sessionNameReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if err := h.requirePerm("sessions:write", "session.kill", req.Name); err != nil {
		return nil, err
	}
	rows, err := h.Store.Sessions(h.Plugin.Manifest.ID, "")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backend, name, closeHost, err := h.Env.sessionTarget(ctx, req.Name)
	defer closeHost()
	if err != nil {
		return nil, err
	}
	owned := false
	for _, r := range rows {
		if r.Session == name {
			owned = true
			break
		}
	}
	if !owned {
		h.audit("session.kill", name, "denied", "not owned by plugin")
		return nil, fmt.Errorf("session.kill: %s is not owned by plugin %s", req.Name, h.Plugin.Manifest.ID)
	}
	if err := backend.Close(ctx, name); err != nil {
		return nil, err
	}
	h.audit("session.kill", name, "allowed", "")
	return map[string]bool{"killed": true}, nil
}

func (h *HostAPI) sessionCapture(params json.RawMessage) (any, error) {
	var req sessionNameReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if err := h.requirePerm("sessions:read", "session.capture", req.Name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backend, name, closeHost, err := h.Env.sessionTarget(ctx, req.Name)
	defer closeHost()
	if err != nil {
		return nil, err
	}
	lines := req.TailLines
	if lines <= 0 {
		lines = 200
	}
	var out string
	if backend.Kind() == sessionbackend.BackendNative {
		result, captureErr := backend.Capture(ctx, sessionbackend.Target{SessionID: name}, sessionbackend.CaptureOpts{Lines: lines, IncludeHistory: true})
		out, err = result.Text, captureErr
	} else {
		out, err = h.Env.RT.ReadCapture(name, strconv.Itoa(lines))
	}
	if err != nil {
		return nil, err
	}
	h.audit("session.capture", req.Name, "allowed", "")
	return map[string]string{"output": out}, nil
}

func (h *HostAPI) sessionLog(params json.RawMessage) (any, error) {
	var req sessionNameReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if err := h.requirePerm("sessions:read", "session.log", req.Name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, name, closeHost, _ := h.Env.sessionTarget(ctx, req.Name)
	closeHost()
	b, err := os.ReadFile(h.Env.RT.LogFile(name))
	if err != nil {
		return nil, err
	}
	const capBytes = 512 * 1024
	if len(b) > capBytes {
		b = b[len(b)-capBytes:]
	}
	h.audit("session.log", req.Name, "allowed", fmt.Sprintf("%d bytes", len(b)))
	return map[string]string{"log": string(b)}, nil
}

func (h *HostAPI) sessionList(params json.RawMessage) (any, error) {
	var req sessionNameReq
	_ = json.Unmarshal(params, &req)
	if err := h.requirePerm("sessions:read", "session.list", ""); err != nil {
		return nil, err
	}
	rows, err := h.Store.Sessions(h.Plugin.Manifest.ID, "")
	if err != nil {
		return nil, err
	}
	var out []SessionRow
	for _, r := range rows {
		if req.Job != "" && r.Job != req.Job {
			continue
		}
		if alive, err := h.Env.sessionAlive(r.Session); r.Status == "running" && err == nil && !alive {
			r.Status = "exited"
			_ = h.Store.UpdateSessionStatus(r.Session, "exited")
		}
		out = append(out, r)
	}
	return out, nil
}

// AllSessionRow 是「本机所有会话」里的一行(roam/session.listAll)。它和
// sessionList 那张表不是一回事:那张只看本插件 spawn/track 登记过的会话,
// 而守护类插件(roam.keepalive)要守的恰恰是**别人建的**那些。
//
// 权限仍是 sessions:read,没有扩大能力面:capture/log/alive 本来就对任意会话
// 名放行,少的只是「有哪些名字」这一条——逼得插件去猜名字或自己敲 tmux,
// 反而绕开了审计。
type AllSessionRow struct {
	Session  string `json:"session"`  // 会话 id(= tmux 会话名,改名不变)
	Label    string `json:"label"`    // 展示名
	Agent    string `json:"agent"`    // claude | codex | opencode | pi | ""(认不出)
	Dir      string `json:"dir"`      // 归属目录
	Attached bool   `json:"attached"` // 此刻有人 attach 着
	Activity int64  `json:"activity"` // 最后一次有动静(unix 秒)
	IdleSec  int64  `json:"idleSec"`  // 安静了多久(秒)
	Created  int64  `json:"created"`
}

// sessionListAll 列出本机所有会话。`_ttmux-` 前缀的基础设施会话(plugind、
// IM 长连接、守护循环自己)一律不出现:它们不是人的工作会话,守护它们等于
// 让插件对着自己的循环发消息。
func (h *HostAPI) sessionListAll(params json.RawMessage) (any, error) {
	if err := h.requirePerm("sessions:read", "session.listAll", ""); err != nil {
		return nil, err
	}
	states := h.Env.RT.SessionStates()
	meta := sessmeta.New(h.Env.RT.HomeDir)
	panes := h.paneCommands()
	now := time.Now().Unix()
	out := make([]AllSessionRow, 0, len(states))
	for _, st := range states {
		if strings.HasPrefix(st.Name, "_ttmux-") {
			continue
		}
		row := AllSessionRow{
			Session: st.Name, Label: st.DisplayLabel(), Attached: st.Attached,
			Activity: st.Activity, Created: st.Created,
		}
		if st.Activity > 0 && now > st.Activity {
			row.IdleSec = now - st.Activity
		}
		if r, ok := meta.Get(st.Name); ok {
			row.Agent, row.Dir = r.AgentKind, r.Dir()
		}
		// 台账只认得 Roami 自己拉起的 agent 会话;人手敲 `claude` 起来的那些
		// 靠 pane 里在跑什么兜一层(只认可执行名,不扫整条命令行——prompt 就在
		// argv 里,见 backend/api/agent_kind_test.go 那桩真机误判)。
		if row.Agent == "" {
			row.Agent = panes[st.Name]
		}
		out = append(out, row)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if host, closeHost, err := h.Env.nativeSessions(ctx); err == nil {
		defer closeHost()
		if rows, err := host.List(ctx); err == nil {
			for _, st := range rows {
				if st.Status != sessionbackend.StatusAlive || strings.HasPrefix(st.ID, "_ttmux-") {
					continue
				}
				row := AllSessionRow{
					Session: st.ID, Label: st.Label, Dir: st.Dir, Attached: st.Attached > 0,
					Activity: st.LastActivityAt.Unix(), Created: st.CreatedAt.Unix(),
				}
				if r, ok := meta.Get(st.ID); ok {
					row.Agent = r.AgentKind
				}
				if row.Activity > 0 && now > row.Activity {
					row.IdleSec = now - row.Activity
				}
				out = append(out, row)
			}
		}
	}
	h.audit("session.listAll", "", "allowed", fmt.Sprintf("%d sessions", len(out)))
	return out, nil
}

// paneCommands 一次问齐所有 pane 在跑什么,认出 agent 会话(会话名 → kind)。
func (h *HostAPI) paneCommands() map[string]string {
	out := map[string]string{}
	raw, err := h.Env.RT.TmuxOutput("list-panes", "-a", "-F", "#{session_name}\t#{pane_current_command}")
	if err != nil {
		return out
	}
	for _, line := range strings.Split(strings.TrimRight(raw, "\n"), "\n") {
		sess, cmd, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || out[sess] != "" {
			continue
		}
		switch strings.TrimSpace(cmd) {
		case "claude":
			out[sess] = "claude"
		case "codex":
			out[sess] = "codex"
		case "opencode":
			out[sess] = "opencode"
		case "pi":
			out[sess] = "pi"
		}
	}
	return out
}

// sessionSend types text + Enter into a session(高危:sessions:write;
// 互审意见回灌原会话让 Agent 修改就走这里)。
func (h *HostAPI) sessionSend(params json.RawMessage) (any, error) {
	var req struct {
		Name string `json:"name"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	if err := h.requirePerm("sessions:write", "session.send", req.Name); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	backend, name, closeHost, err := h.Env.sessionTarget(ctx, req.Name)
	defer closeHost()
	if err != nil {
		return nil, err
	}
	text := strings.ReplaceAll(strings.ReplaceAll(req.Text, "\r", " "), "\n", " ")
	if _, err := backend.Submit(ctx, sessionbackend.Target{SessionID: name}, sessionbackend.SubmitReq{
		Payload: text, SubmitEnter: true, BracketedPaste: true,
	}); err != nil {
		return nil, err
	}
	h.audit("session.send", name, "allowed", fmt.Sprintf("%d chars", len(text)))
	return map[string]bool{"sent": true}, nil
}

// ── storage(插件私有 KV,落 storage/<id>/kv.json)──

func (h *HostAPI) storagePath() string { return h.Env.StoragePath(h.Plugin.Manifest.ID) }

func (h *HostAPI) loadKV() map[string]string { return h.Env.LoadStorage(h.Plugin.Manifest.ID) }

func (h *HostAPI) storageGet(params json.RawMessage) (any, error) {
	var req struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	return map[string]string{"value": h.loadKV()[req.Key]}, nil
}

func (h *HostAPI) storageSet(params json.RawMessage) (any, error) {
	var req struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	kv := h.loadKV()
	if req.Value == "" {
		delete(kv, req.Key)
	} else {
		kv[req.Key] = req.Value
	}
	if err := os.MkdirAll(filepath.Dir(h.storagePath()), 0o755); err != nil {
		return nil, err
	}
	b, _ := json.MarshalIndent(kv, "", " ")
	return map[string]bool{"ok": true}, os.WriteFile(h.storagePath(), b, 0o600)
}

// ── command.exec (白名单是 v1 唯一真正可强制的命令权限,见 06-platform-api) ──

type execReq struct {
	Argv       []string `json:"argv"`
	Cwd        string   `json:"cwd"`
	TimeoutSec int      `json:"timeoutSec"`
}

func (h *HostAPI) commandExec(params json.RawMessage) (any, error) {
	var req execReq
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	target := strings.Join(req.Argv, " ")
	if !h.Plugin.Manifest.CommandAllowed(req.Argv) {
		h.audit("command.exec", target, "denied", "not in whitelist")
		return nil, &rpc.Error{Code: rpc.CodePermissionDenied, Message: "command not in whitelist: " + target}
	}
	timeout := req.TimeoutSec
	if timeout <= 0 || timeout > 1800 {
		timeout = 600
	}
	cmd := exec.Command(req.Argv[0], req.Argv[1:]...)
	cmd.Dir = orDefault(req.Cwd, h.Workdir)
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := runWithTimeout(cmd, time.Duration(timeout)*time.Second)
	exit := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exit = ee.ExitCode()
		} else {
			h.audit("command.exec", target, "allowed", "error: "+err.Error())
			return nil, err
		}
	}
	const capBytes = 256 * 1024
	output := out.String()
	if len(output) > capBytes {
		output = output[len(output)-capBytes:]
	}
	h.audit("command.exec", target, "allowed", fmt.Sprintf("exit=%d", exit))
	return map[string]any{"exit": exit, "output": output}, nil
}

func runWithTimeout(cmd *exec.Cmd, d time.Duration) error {
	// 独立**会话**(setsid)而不只是进程组:
	//   · 超时要连 sh -c 的孙进程(codex/claude 本体)一起杀 —— Kill(-pid) 需要独立进程组,
	//     setsid 顺带就给了;
	//   · 更要紧的是**摘掉控制终端**。Setpgid 保留控制终端,于是 agent 一发现 /dev/tty 打得开
	//     就按交互式 TUI 走,把光标移动序列直接画到宿主进程的那条 tty 上——那正是互审陪跑会话
	//     里刷屏的一大片 ^[[C^[[D(截图里那几十行)。stdout/stderr 早就被收进 buffer 了,
	//     漏的就是这条 /dev/tty 的旁路。
	procctl.SetDetached(cmd)
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		procctl.SignalGroup(cmd.Process.Pid, true)
		<-done
		return fmt.Errorf("command timed out after %s", d)
	}
}

// ── finding ──

func (h *HostAPI) findingCreate(params json.RawMessage) (any, error) {
	var f Finding
	if err := json.Unmarshal(params, &f); err != nil {
		return nil, err
	}
	if err := h.requirePerm("findings:write", "finding.create", f.Title); err != nil {
		return nil, err
	}
	f.Plugin = h.Plugin.Manifest.ID
	id, err := h.Store.CreateFinding(f)
	if err != nil {
		return nil, err
	}
	h.audit("finding.create", fmt.Sprintf("#%d %s", id, f.Title), "allowed", "severity="+f.Severity)
	return map[string]int64{"id": id}, nil
}

func (h *HostAPI) findingList(params json.RawMessage) (any, error) {
	var req struct {
		Job    string `json:"job"`
		Status string `json:"status"`
	}
	_ = json.Unmarshal(params, &req)
	if err := h.requirePerm("findings:read", "finding.list", ""); err != nil {
		return nil, err
	}
	return h.Store.Findings(h.Plugin.Manifest.ID, req.Job, req.Status)
}

// ── notification (publish + 同步分发给 sink 插件) ──

func (h *HostAPI) notificationPublish(params json.RawMessage) (any, error) {
	var n Notification
	if err := json.Unmarshal(params, &n); err != nil {
		return nil, err
	}
	if err := h.requirePerm("notifications:publish", "notification.publish", n.Type); err != nil {
		return nil, err
	}
	n.Source = h.Plugin.Manifest.ID
	id, err := h.Store.AddNotification(n)
	if err != nil {
		return nil, err
	}
	if id == 0 {
		h.audit("notification.publish", n.Type, "allowed", "deduped")
		return map[string]any{"id": 0, "deduped": true}, nil
	}
	n.ID = id
	h.audit("notification.publish", n.Type, "allowed", n.Title)
	delivered := 0
	if h.dispatchDepth == 0 { // sink 只级联一层,防插件间互发死循环
		delivered = DispatchToSinks(h.Env, h.Store, n, h.dispatchDepth+1)
	}
	return map[string]any{"id": id, "sinks": delivered}, nil
}
