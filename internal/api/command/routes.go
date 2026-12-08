package command

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// json 透传 Roami 的 --json 输出
func (a *Handler) JSON(c *gin.Context, args ...string) {
	a.WriteJSON(c, nil, args...)
}

func (a *Handler) WriteJSON(c *gin.Context, transform func([]byte) []byte, args ...string) {
	// 只认 stdout。日志走 stderr（插件 SDK 的 Logf 就是这么写的），混进来会让整份
	// 响应不再是 JSON，浏览器那边只剩一句「Unexpected token 'r'」——定时任务保存
	// 明明成功了，界面上却是一条报错，就是这么来的。
	out, errOut, err := a.CLI.RunJSON(args...)
	if err != nil {
		msg := strings.TrimSpace(StripANSI(errOut))
		if msg == "" {
			msg = StripANSI(out)
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "COMMAND_FAILED", "message": msg}})
		return
	}
	body := strings.TrimSpace(StripANSI(out))
	if !json.Valid([]byte(body)) {
		// 命令说自己成功了，吐的却不是 JSON。把 stderr 原样报出去：那里通常写着原因，
		// 而前端拿到半截 JSON 只会抛解析错，把真正的话盖掉。
		msg := strings.TrimSpace(StripANSI(errOut))
		if msg == "" {
			msg = firstLine(body)
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "BAD_JSON", "message": msg}})
		return
	}
	payload := []byte(body)
	if transform != nil {
		payload = transform(payload)
	}
	c.Data(http.StatusOK, "application/json; charset=utf-8", payload)
}

// firstLine 截第一行给错误消息用：命令失败时输出可能是一整屏。
func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}

// text 返回写操作的纯文本结果（去 ANSI）
func (a *Handler) Text(c *gin.Context, args ...string) {
	out, err := a.CLI.Run(args...)
	writeTextResult(c, out, err)
}

func writeTextResult(c *gin.Context, out string, err error) {
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "COMMAND_FAILED", "message": StripANSI(out)}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": StripANSI(out)})
}

// Tasks（命令 + Agent 统一）
func (a *Handler) Tasks(c *gin.Context) { a.JSON(c, "group", "ls", "--json") }

func (a *Handler) TaskStatus(c *gin.Context) { a.JSON(c, "status", c.Param("g"), "--json") }

func (a *Handler) TaskCollect(c *gin.Context) { a.JSON(c, "collect", c.Param("g"), "--json") }

func (a *Handler) TaskKill(c *gin.Context) { a.Text(c, "group", "kill", c.Param("g")) }

// Env
func (a *Handler) Env(c *gin.Context) { a.JSON(c, "env", "--json") }

func (a *Handler) EnvDelete(c *gin.Context) { a.Text(c, "env", "rm", c.Param("key")) }

func (a *Handler) EnvPushPreview(c *gin.Context) { a.JSON(c, "env", "push", "--preview", "--json") }

func (a *Handler) EnvPush(c *gin.Context) { a.JSON(c, "env", "push", "--json") }

func (a *Handler) EnvSet(c *gin.Context) {
	var b struct {
		Key   string `json:"key"`
		Value string `json:"value"`
	}
	if err := c.ShouldBindJSON(&b); err != nil || b.Key == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST"}})
		return
	}
	a.Text(c, "env", "set", b.Key+"="+b.Value)
}
