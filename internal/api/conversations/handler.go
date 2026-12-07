// Package conversations serves agent status and conversation history.
package conversations

import (
	"context"

	"github.com/gin-gonic/gin"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionlifecycle "github.com/ybz21/Roami/internal/session/lifecycle"
)

type sessionReader interface {
	SessionTarget(*gin.Context) string
	NativeSession(context.Context, string) (sessionbackend.SessionState, bool)
	ListNativeSummaries(context.Context) []sessionbackend.SessionSummary
	NativeAgentPanes(context.Context, []sessionbackend.SessionSummary) []Pane
	CaptureAgentScreen(context.Context, string, int, bool) string
}

type Handler struct {
	Sessions  sessionReader
	Lifecycle *sessionlifecycle.Store
}

func FindRunningAgent(root int) (string, int) {
	return registeredAgentInTree(root, procChildren(), func(pid int) []string {
		if procStopped(pid) {
			return nil
		}
		return processArgv(pid)
	})
}

func FindClaudeSessionTranscript(observed sessionbackend.SessionState, p AgentProcess) string {
	provider, managed := terminalTranscriptProvider(observed, "claude")
	return claudeTranscriptSource(p, provider, func() bool { return !managed && uniqueTranscriptProcess(p, procChildren()) })
}
