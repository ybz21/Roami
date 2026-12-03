package conversations

import (
	"context"

	"github.com/gin-gonic/gin"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type testSessions struct {
	sessionReader
	backend sessionbackend.SessionBackend
}

func (testSessions) SessionTarget(c *gin.Context) string { return c.Param("name") }

func (s testSessions) NativeSession(ctx context.Context, name string) (sessionbackend.SessionState, bool) {
	if s.backend == nil {
		return sessionbackend.SessionState{}, false
	}
	state, err := s.backend.Observe(ctx, name)
	return state, err == nil && state.Backend == sessionbackend.BackendNative
}

func (testSessions) CaptureAgentScreen(context.Context, string, int, bool) string { return "" }
