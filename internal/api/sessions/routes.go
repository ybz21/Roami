package sessions

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/api/command"
	"github.com/ybz21/Roami/internal/api/respond"
	"github.com/ybz21/Roami/internal/id"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

// SanitizeSessionName 把不允许出现在会话名中的分隔符替换掉（'.' 和 ':' 替换为 '_'）。
func SanitizeSessionName(name string) string {
	return strings.NewReplacer(".", "_", ":", "_").Replace(name)
}

// sessionParam 读取路由 :name 参数并净化（点号/冒号 → 下划线）。
func sessionParam(c *gin.Context) string {
	return SanitizeSessionName(c.Param("name"))
}

// sessionTarget resolves a display name from an older link to the stable session ID.
func (a *Handler) SessionTarget(c *gin.Context) string {
	return a.resolveSession(sessionParam(c))
}

func (a *Handler) resolveSession(token string) string {
	if token == "" || id.Valid(token) {
		return token
	}
	if a.NativeBackend != nil {
		if st, ok := a.NativeSession(context.Background(), token); ok {
			return st.SessionID
		}
		for _, s := range a.ListNativeSummaries(context.Background()) {
			if s.ID == token || strings.TrimSpace(s.Label) == token {
				return s.ID
			}
		}
	}

	return token
}

// Sessions GET /sessions[?tree=1] —— tree=1 返回 parent 投影树（ls --tree --json，
// 节点带 parent/children，供 W2 父子分组）；缺省平铺（兼容旧调用方）。
func (a *Handler) Sessions(c *gin.Context) {
	transform := func(raw []byte) []byte {
		return a.projectSessionRoster(c.Request.Context(), raw)
	}
	if c.Query("tree") == "1" {
		a.command().WriteJSON(c, transform, "ls", "--tree", "--json")
		return
	}
	a.command().WriteJSON(c, transform, "ls", "--json")
}

func (a *Handler) SessionRoster(ctx context.Context) ([]byte, error) {
	out, err := a.CLI.RunCtx(ctx, "ls", "--json")
	if err != nil {
		return nil, err
	}
	return a.projectSessionRoster(ctx, []byte(out)), nil
}

func (a *Handler) projectSessionRoster(ctx context.Context, raw []byte) []byte {
	merged := a.mergeNativeSessionsJSON(ctx, raw)
	return a.enrichSessionLedgerJSON(a.Live.projectSessionActivity(merged))
}

func (a *Handler) NewSession(c *gin.Context) {
	var b struct {
		Name      string `json:"name"`
		Dir       string `json:"dir"`
		ProjectID string `json:"projectId"`
	}
	if err := c.ShouldBindJSON(&b); err != nil || b.Name == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	sess, err := a.createNativeSession(c.Request.Context(), "", b.Name, b.Dir)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "LIFECYCLE_UNAVAILABLE", "message": err.Error()}})
		return
	}
	// 在哪个目录建的，就永远属于那个项目——之后终端里 cd 去哪都不改归属。
	// （不等轮询采样才钉：新会话头几秒就 cd 走的话会钉错。）
	dir := strings.TrimSpace(b.Dir)
	a.WT.BindSessionHome(sess, dir)
	a.recordSessionProject(sess, a.resolveSessionProjectID(b.ProjectID, dir, ""))
	c.JSON(http.StatusOK, gin.H{"data": sess, "name": sess, "label": strings.TrimSpace(b.Name)})
}

// SessionHistory GET /sessions/history —— 已结束的会话。
//
// 会话死了行不删（M2），所以「那天下午干了什么」翻得回来：每条带着原归属目录、
// 展示名快照、结束原因，以及 agent 那一侧的对话 id。
func (a *Handler) SessionHistory(c *gin.Context) {
	args := []string{"db", "history", "--json"}
	if n := c.Query("limit"); n != "" {
		args = append(args, "--limit", n)
	}
	a.command().JSON(c, args...)
}

// SessionRestore POST /sessions/:name/restore —— 按台账重开一个壳。
//
// 重开的是**壳**不是现场：pane 里的进程死了就是死了。同目录、同展示名，
// 有 agent 对话 id 就顺带接回原对话；旧行保持 dead，新会话是新 id。
func (a *Handler) SessionRestore(c *gin.Context) {
	out, err := a.CLI.Run("db", "restore", c.Param("name"), "--json")
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{
			"code": "RESTORE_FAILED", "message": command.StripANSI(out)}})
		return
	}
	var res map[string]string
	if json.Unmarshal([]byte(out), &res) != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{
			"code": "RESTORE_FAILED", "message": command.StripANSI(out)}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": res})
}

// RenameSession PATCH /sessions/:name {name} —— 改会话的**展示名**。
// 会话名即稳定 id、永远不动：终端标签、URL、归属、meta 外键、logs/meta 路径
// 一个都不用跟着搬，重名也无所谓。
func (a *Handler) RenameSession(c *gin.Context) {
	var b struct {
		Name string `json:"name"`
	}
	sess := a.SessionTarget(c)
	if err := c.ShouldBindJSON(&b); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	label := strings.TrimSpace(b.Name)
	if sess == "" || label == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	if _, ok := a.NativeSession(c.Request.Context(), sess); ok {
		if err := a.NativeBackend.Rename(c.Request.Context(), sess, label); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "NATIVE_ERROR", "message": err.Error()}})
			return
		}
		rt := lifecycleRuntime(c.Request.Context())
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		_ = meta.SetLabel(sess, label)
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"name": sess, "label": label}})
		return
	}
	out, err := a.CLI.Run("rename", sess, label)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "COMMAND_FAILED", "message": command.StripANSI(out)}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"name": sess, "label": label}})
}

// 走 roami session kill --yes（非交互）：孤儿收养/meta 清理在 CLI 内完成；?cascade=1 级联杀子树。
func (a *Handler) KillSession(c *gin.Context) {
	name := a.SessionTarget(c)
	if _, ok := a.NativeSession(c.Request.Context(), name); ok {
		if err := a.NativeBackend.Close(c.Request.Context(), name); err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "NATIVE_ERROR", "message": err.Error()}})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": "ok"})
		return
	}
	args := []string{"kill", name, "--yes"}
	if c.Query("cascade") == "1" {
		args = append(args, "--cascade")
	}
	// 不用手动清归属：死会话的残行由下一轮 sessionHomes 的 reconcile 收敛。
	// 这里主动删反而有风险——kill 万一失败，活会话丢了绑定，下次采样会按当时的 cwd 重钉。
	a.command().Text(c, args...)
}

func (a *Handler) Capture(c *gin.Context) {
	name := a.SessionTarget(c)
	if _, ok := a.NativeSession(c.Request.Context(), name); ok {
		lines, _ := strconv.Atoi(c.DefaultQuery("lines", "200"))
		res, err := a.NativeBackend.Capture(c.Request.Context(), sessionbackend.Target{SessionID: name}, sessionbackend.CaptureOpts{Lines: lines})
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "NATIVE_ERROR", "message": err.Error()}})
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": res.Text})
		return
	}
	a.command().Text(c, "capture", name, "--lines", c.DefaultQuery("lines", "200"))
}

// Keys POST /sessions/:name/keys —— 向会话注入原始按键（不追加回车）。
// body: {"keys":["Down","Enter"]} 或 {"keys":["2"]}。
// 之所以单列一个端点：/tasks/_/send 只能发「文本+回车」，无法发方向键/裸数字/Esc，
// 而 Claude/Codex 的权限确认/选项菜单需要这些键来选择。
func (a *Handler) Keys(c *gin.Context) {
	name := a.SessionTarget(c)
	if _, ok := a.NativeSession(c.Request.Context(), name); ok {
		var b struct {
			Keys []string `json:"keys"`
		}
		if err := c.ShouldBindJSON(&b); err != nil || len(b.Keys) == 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
			return
		}
		release, err := lifecycleRuntime(c.Request.Context()).InputLease("=" + name)
		if err != nil {
			respond.LifecycleError(c, err)
			return
		}
		defer release()
		a.writeNativeKeys(c, name, b.Keys)
		return
	}
	c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
}

// SessionCwd returns the active pane directory for the file sidebar.
func (a *Handler) SessionCwd(c *gin.Context) {
	name := a.SessionTarget(c)
	st, _ := a.NativeSession(c.Request.Context(), name)
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"dir": st.Cwd}})
}

// SessionType POST /sessions/:name/type —— 把文本字面量打进当前 pane（不追加回车）。
// 供终端页语音识别后回填用：内容停在输入行，用户复查/编辑后自行按 Enter 发送。
func (a *Handler) SessionType(c *gin.Context) {
	name := a.SessionTarget(c)
	var b struct {
		Text string `json:"text"`
	}
	if err := c.ShouldBindJSON(&b); err != nil || b.Text == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	if _, ok := a.NativeSession(c.Request.Context(), name); ok {
		if err := a.submitNativeText(c.Request.Context(), name, b.Text, false); err != nil {
			sessionInputError(c, err)
			return
		}
		c.JSON(http.StatusOK, gin.H{"data": "ok"})
		return
	}
	c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
}

func (a *Handler) Send(c *gin.Context) {
	var b struct {
		Sess               string `json:"sess"`
		Msg                string `json:"msg"`
		Activity           string `json:"activity"`
		RequireApplication bool   `json:"requireApplication"`
	}
	if err := c.ShouldBindJSON(&b); err != nil || b.Sess == "" || b.Msg == "" || (b.Activity != "" && b.Activity != "dialogue" && b.Activity != "task") {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	b.Sess = a.resolveSession(SanitizeSessionName(b.Sess))
	var requireAppErrCode string
	if agent.IsMCodeCommand(b.Msg) {
		requireAppErrCode = "LIFECYCLE_MCODE_SCOPED_LAUNCH_REQUIRED"
	} else if b.RequireApplication {
		requireAppErrCode = "LIFECYCLE_AGENT_NOT_RUNNING"
	}
	if requireAppErrCode == "" {
		if _, ok := a.NativeSession(c.Request.Context(), b.Sess); !ok {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
			return
		}
	}
	if err := a.submitNativeInput(c.Request.Context(), b.Sess, b.Msg, true, requireAppErrCode); err != nil {
		sessionInputError(c, err)
		return
	}
	if a.Footprints != nil {
		a.Footprints.Record(b.Activity, 1)
	}
	c.JSON(http.StatusOK, gin.H{"data": "ok"})
}

func sessionInputError(c *gin.Context, err error) {
	if strings.HasPrefix(err.Error(), "LIFECYCLE_") {
		respond.LifecycleError(c, err)
		return
	}
	c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "NATIVE_ERROR", "message": err.Error()}})
}

func (a *Handler) Spawn(c *gin.Context) {
	var b struct {
		Group string `json:"group"`
		Type  string `json:"type"`
		Tasks []struct {
			Name string `json:"name"`
			Cmd  string `json:"cmd"`
			Task string `json:"task"`
		} `json:"tasks"`
		Dir      string `json:"dir"`
		Model    string `json:"model"`
		Perm     string `json:"perm"`
		MaxTurns string `json:"maxTurns"`
	}
	if err := c.ShouldBindJSON(&b); err != nil || b.Group == "" || len(b.Tasks) == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}

	var args []string
	if b.Type == "agent" {
		args = append(args, "spawn", "--agent", b.Group)
		for _, t := range b.Tasks {
			args = append(args, t.Name, t.Task)
		}
		if b.Dir != "" {
			args = append(args, "--dir", b.Dir)
		}
		if b.Model != "" {
			args = append(args, "--model", b.Model)
		}
		if b.Perm != "" {
			args = append(args, "--perm", b.Perm)
		}
		if b.MaxTurns != "" {
			args = append(args, "--max-turns", b.MaxTurns)
		}
	} else {
		args = append(args, "spawn", b.Group)
		for _, t := range b.Tasks {
			args = append(args, t.Name, t.Cmd)
		}
	}
	a.command().Text(c, args...)
	if c.Writer.Status() < 400 && b.Type == "agent" && a.Footprints != nil {
		a.Footprints.Record("task", len(b.Tasks))
	}
}
