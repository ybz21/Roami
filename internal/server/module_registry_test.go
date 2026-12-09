package server

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/server/config"
)

type spyServerModule struct {
	name   string
	events []string
	modes  []ServerMode
}

func (m *spyServerModule) Name() string { return m.name }

func (m *spyServerModule) Prepare(ctx MountContext) {
	m.events = append(m.events, "prepare")
	m.modes = append(m.modes, ctx.Mode)
}

func (m *spyServerModule) Middleware(ctx MountContext) []gin.HandlerFunc {
	m.events = append(m.events, "middleware")
	return []gin.HandlerFunc{
		func(c *gin.Context) {
			c.Header("X-Test-Module", m.name)
			c.Next()
		},
	}
}

func (m *spyServerModule) MountPublic(r *gin.Engine, ctx MountContext) {
	m.events = append(m.events, "public")
	r.GET("/api/test-module/public", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"mode": ctx.Mode})
	})
}

func (m *spyServerModule) MountProtected(g *gin.RouterGroup, ctx MountContext) {
	m.events = append(m.events, "protected")
	g.GET("/test-module/protected", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"mode": ctx.Mode})
	})
}

func TestServerModuleLifecycleInStandaloneAndHubModes(t *testing.T) {
	expectedOrder := []string{"prepare", "middleware", "public", "protected"}

	t.Run("standalone", func(t *testing.T) {
		spy := &spyServerModule{name: "spy-standalone"}
		engine := New(Config{
			DataDir:  t.TempDir(),
			Password: "pass-123",
			Version:  "test-1.0",
			Modules:  []ServerModule{nil, spy},
		})

		if !reflect.DeepEqual(spy.events, expectedOrder) {
			t.Fatalf("unexpected lifecycle order: got %v want %v", spy.events, expectedOrder)
		}
		if len(spy.modes) != 1 || spy.modes[0] != ModeStandalone {
			t.Fatalf("expected ModeStandalone, got %v", spy.modes)
		}

		// Public route mounted and middleware header attached.
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/test-module/public", nil))
		if w.Code != http.StatusOK || w.Header().Get("X-Test-Module") != "spy-standalone" {
			t.Fatalf("expected 200 with module header, got code=%d header=%q", w.Code, w.Header().Get("X-Test-Module"))
		}

		// Protected route sits behind auth middleware.
		w = httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/test-module/protected", nil))
		if w.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 on protected module route without auth, got %d", w.Code)
		}
	})

	t.Run("hub", func(t *testing.T) {
		spy := &spyServerModule{name: "spy-hub"}
		engine := NewHub(Config{
			DataDir:  t.TempDir(),
			Password: "pass-123",
			Version:  "test-1.0",
			SDK: config.SDK{
				Enabled:        true,
				AllowedOrigins: []string{"https://embed.example.com"},
			},
			Modules: []ServerModule{nil, spy},
		})

		if !reflect.DeepEqual(spy.events, expectedOrder) {
			t.Fatalf("unexpected hub lifecycle order: got %v want %v", spy.events, expectedOrder)
		}
		if len(spy.modes) != 1 || spy.modes[0] != ModeHub {
			t.Fatalf("expected ModeHub, got %v", spy.modes)
		}

		// Built-in SDK module mounts public health + CORS on Hub, while keeping standalone-only routes off Hub.
		req := httptest.NewRequest(http.MethodGet, "/api/sdk/health", nil)
		req.Header.Set("Origin", "https://embed.example.com")
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK || w.Header().Get("Access-Control-Allow-Origin") != "https://embed.example.com" {
			t.Fatalf("expected hub SDK health 200 with CORS, got code=%d acao=%q", w.Code, w.Header().Get("Access-Control-Allow-Origin"))
		}

		// Standalone-only /api/sdk/agents is not mounted directly on Hub (requests proxy through /n/:nodeId/*).
		w = httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/sdk/agents", nil))
		if w.Code == http.StatusOK {
			t.Fatalf("did not expect standalone /api/sdk/agents to be served directly on hub")
		}

		// Custom module public route works on Hub too.
		w = httptest.NewRecorder()
		engine.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/test-module/public", nil))
		if w.Code != http.StatusOK || w.Header().Get("X-Test-Module") != "spy-hub" {
			t.Fatalf("expected hub custom module 200, got code=%d header=%q", w.Code, w.Header().Get("X-Test-Module"))
		}
	})
}
