package conversations

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

// SessionTranscript GET /sessions/:name/transcript[?kind=...]
// Unified transcript dispatch entry: resolves the session's agent kind from explicit ?kind=,
// live running process, or session metadata and dispatches to the matching handler.
// Falls back to ClaudeTranscript when kind is unspecified and unknown so legacy callers stay compatible.
func (a *Handler) SessionTranscript(c *gin.Context) {
	explicitKind := strings.ToLower(strings.TrimSpace(c.Query("kind")))
	kind := explicitKind
	if kind == "" {
		kind = a.detectSessionTranscriptKind(c)
	}
	switch kind {
	case "claude":
		a.ClaudeTranscript(c)
		return
	case "codex":
		a.CodexTranscript(c)
		return
	case "opencode":
		a.OpenCodeTranscript(c)
		return
	case "pi":
		a.PiTranscript(c)
		return
	case "mcode":
		a.MCodeTranscript(c)
		return
	case "antigravity":
		a.AntigravityTranscript(c)
		return
	}

	if registered := agent.Get(kind); registered != nil {
		if reader, ok := registered.(agent.TranscriptReader); ok {
			resp, err := reader.ReadTranscript(c.Request.Context(), transcriptReqFromContext(c, a.sessionTarget(c)))
			if err == nil {
				c.JSON(http.StatusOK, gin.H{"data": resp})
				return
			}
			if !errors.Is(err, agent.ErrUnsupported) {
				c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "TRANSCRIPT_READ_FAILED"}})
				return
			}
		}
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": ""}})
		return
	}

	if explicitKind != "" {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": ""}})
		return
	}
	a.ClaudeTranscript(c)
}

func (a *Handler) sessionTarget(c *gin.Context) string {
	if a.Sessions != nil {
		return a.Sessions.SessionTarget(c)
	}
	return c.Param("name")
}

func (a *Handler) detectSessionTranscriptKind(c *gin.Context) string {
	if a.Sessions == nil {
		return ""
	}
	name := a.Sessions.SessionTarget(c)
	st, ok := a.Sessions.NativeSession(c.Request.Context(), name)
	if !ok {
		return ""
	}
	if kind := strings.ToLower(strings.TrimSpace(st.AgentKind)); kind != "" {
		return kind
	}
	if st.Status == sessionbackend.StatusAlive && st.PID > 0 {
		if running, _ := FindRunningAgent(st.PID); running != "" {
			return running
		}
	}
	return ""
}

func transcriptReqFromContext(c *gin.Context, session string) agent.TranscriptReq {
	offset, _ := strconv.ParseInt(c.Query("offset"), 10, 64)
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	tail, _ := strconv.Atoi(c.Query("tail"))
	if offset < 0 {
		offset = 0
	}
	if before < 0 {
		before = 0
	}
	if tail < 0 {
		tail = 0
	}
	return agent.TranscriptReq{
		Session: session,
		File:    c.Query("file"),
		Offset:  offset,
		Before:  before,
		Tail:    tail,
		Binding: c.Query("binding"),
	}
}
