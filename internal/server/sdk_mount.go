package server

import (
	"github.com/gin-gonic/gin"
	sdkapi "github.com/ybz21/Roami/internal/api/sdk"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/terminal/pty"
	"github.com/ybz21/Roami/internal/worktree"
)

type sdkModule struct {
	handler *sdkapi.Handler
}

func newSDKModule() ServerModule {
	return &sdkModule{}
}

func (m *sdkModule) Name() string { return "sdk" }

func (m *sdkModule) Prepare(ctx MountContext) {
	if ctx.Auth != nil {
		ctx.Auth.SetSDKAPIKey(ctx.Config.SDK.APIKey)
	}
	var wt *worktree.Service
	var nativeBackend sessionbackend.SessionBackend
	if ctx.Mode == ModeStandalone {
		pty.SetAllowedOrigins(ctx.Config.SDK.AllowedOrigins)
		if ctx.API != nil {
			wt = ctx.API.WT
		}
		nativeBackend = ctx.Config.NativeSessionBackend
	}
	m.handler = sdkapi.NewHandler(
		ctx.Auth,
		ctx.Config.SDK,
		ctx.Config.DataDir,
		ctx.Config.Version,
		wt,
		nativeBackend,
	)
}

func (m *sdkModule) Middleware(ctx MountContext) []gin.HandlerFunc {
	return []gin.HandlerFunc{sdkCORSMiddleware(ctx.Config.SDK)}
}

func (m *sdkModule) MountPublic(r *gin.Engine, ctx MountContext) {
	if m.handler == nil {
		return
	}
	r.GET("/api/sdk/health", m.handler.Health)
	r.POST("/api/sdk/tokens", m.handler.IssueToken)
	r.GET("/embed/agent", sdkEmbedPage(ctx.Config.SDK))
}

func (m *sdkModule) MountProtected(g *gin.RouterGroup, ctx MountContext) {
	if m.handler == nil || ctx.Mode != ModeStandalone {
		return
	}
	g.POST("/sdk/ws-ticket", m.handler.IssueWSTicket)
	g.GET("/sdk/agents", m.handler.Agents)
	g.POST("/sdk/workspaces", m.handler.CreateWorkspace)
	g.GET("/sdk/workspaces/:id/files", m.handler.ListWorkspaceFiles)
	g.PUT("/sdk/workspaces/:id/files", m.handler.PutWorkspaceFiles)
	g.POST("/sdk/sessions", m.handler.CreateSession)
	g.GET("/sdk/sessions/:id", m.handler.GetSession)
	g.POST("/sdk/sessions/:id/messages", m.handler.SendMessage)
	g.POST("/sdk/sessions/:id/switch-agent", m.handler.SwitchAgent)
	g.PATCH("/sdk/sessions/:id/overlay", m.handler.UpdateOverlay)
	g.DELETE("/sdk/sessions/:id", m.handler.DeleteSession)
}
