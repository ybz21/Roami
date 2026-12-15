package server

import (
	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api"
	"github.com/ybz21/Roami/internal/server/auth"
)

// ServerMode identifies whether the Gin engine is assembled for a standalone node or a cluster hub.
type ServerMode string

const (
	ModeStandalone ServerMode = "standalone"
	ModeHub        ServerMode = "hub"
)

// MountContext carries shared server dependencies into ServerModule lifecycle hooks.
type MountContext struct {
	Mode   ServerMode
	Config Config
	Auth   *auth.Auth
	API    *api.API // nil in ModeHub
}

// ServerModule encapsulates a self-contained HTTP subsystem so server.go and hub.go
// do not inline feature-specific middleware, auth setup, or route lists.
type ServerModule interface {
	Name() string
	Prepare(ctx MountContext)
	Middleware(ctx MountContext) []gin.HandlerFunc
	MountPublic(r *gin.Engine, ctx MountContext)
	MountProtected(g *gin.RouterGroup, ctx MountContext)
}

type moduleSet struct {
	modules []ServerModule
}

func defaultServerModules() []ServerModule {
	return []ServerModule{
		newSDKModule(),
	}
}

func newModuleSet(extra []ServerModule) *moduleSet {
	defaults := defaultServerModules()
	list := make([]ServerModule, 0, len(defaults)+len(extra))
	list = append(list, defaults...)
	for _, m := range extra {
		if m != nil {
			list = append(list, m)
		}
	}
	return &moduleSet{modules: list}
}

func (s *moduleSet) Prepare(ctx MountContext) {
	for _, m := range s.modules {
		m.Prepare(ctx)
	}
}

func (s *moduleSet) ApplyMiddleware(r *gin.Engine, ctx MountContext) {
	for _, m := range s.modules {
		if mw := m.Middleware(ctx); len(mw) > 0 {
			r.Use(mw...)
		}
	}
}

func (s *moduleSet) MountPublic(r *gin.Engine, ctx MountContext) {
	for _, m := range s.modules {
		m.MountPublic(r, ctx)
	}
}

func (s *moduleSet) MountProtected(g *gin.RouterGroup, ctx MountContext) {
	for _, m := range s.modules {
		m.MountProtected(g, ctx)
	}
}

func (s *moduleSet) canAttachSDKNativeSession(claims *auth.SDKClaims, sessionID string) bool {
	for _, m := range s.modules {
		if sm, ok := m.(*sdkModule); ok && sm.handler != nil {
			return sm.handler.CanAttachNativeSession(claims, sessionID)
		}
	}
	return false
}
