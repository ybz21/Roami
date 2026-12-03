package sessions

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/session"
)

func (a *Handler) SessionProcesses(c *gin.Context) {
	ctx := c.Request.Context()
	if state, ok := a.NativeSession(ctx, c.Param("name")); ok {
		c.Header("Cache-Control", "no-store")
		result, err := session.InspectNativeProcesses(ctx, state)
		if err != nil {
			sessionProcessError(c, err.Error())
			return
		}
		c.JSON(http.StatusOK, result)
		return
	}
	a.sessionProcessCommand(c, "processes", []string{c.Param("name"), "--json"})
}

func (a *Handler) SessionProcessStop(c *gin.Context) {
	var req struct {
		Start string `json:"start"`
		Force bool   `json:"force"`
	}
	pid, err := strconv.Atoi(c.Param("pid"))
	if err != nil || pid <= 1 || c.ShouldBindJSON(&req) != nil || req.Start == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "SESSION_PROCESS_STALE"}})
		return
	}
	if state, ok := a.NativeSession(c.Request.Context(), c.Param("name")); ok {
		c.Header("Cache-Control", "no-store")
		release, err := lifecycleRuntime(c.Request.Context()).InputLease("=" + state.SessionID)
		if err == nil {
			defer release()
			err = session.StopNativeProcess(state, pid, req.Start, req.Force)
		}
		if err != nil {
			sessionProcessError(c, err.Error())
			return
		}
		c.JSON(http.StatusOK, gin.H{"signalled": true})
		return
	}
	args := []string{c.Param("name"), strconv.Itoa(pid), req.Start, "--json"}
	if req.Force {
		args = append(args, "--force")
	}
	a.sessionProcessCommand(c, "process-stop", args)
}

func (a *Handler) sessionProcessCommand(c *gin.Context, command string, args []string) {
	c.Header("Cache-Control", "no-store")
	out, err := a.CLI.RunCtx(c.Request.Context(), append([]string{command}, args...)...)
	if err != nil {
		sessionProcessError(c, out+err.Error())
		return
	}
	var result any
	if json.Unmarshal([]byte(out), &result) != nil {
		c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"code": "SESSION_PROCESS_UNAVAILABLE"}})
		return
	}
	c.JSON(http.StatusOK, result)
}

func sessionProcessError(c *gin.Context, detail string) {
	code := "SESSION_PROCESS_UNAVAILABLE"
	for _, known := range []string{"SESSION_PROCESS_STALE", "SESSION_PROCESS_PROTECTED", "SESSION_PROCESS_SHARED_PANE", "SESSION_PROCESS_STOP_FAILED"} {
		if strings.Contains(detail, known) {
			code = known
			break
		}
	}
	c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": code}})
}
