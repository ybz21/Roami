package server

import (
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/api"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
	metadb "github.com/ybz21/Roami/internal/storage"
)

func TestAgentRoutesUseExistingAuthAndDoNotExposeLocalCallbacks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	gate := auth.New("test-only-login", "", "", 5, 30, nil)
	group := router.Group("/api", gate.Middleware())
	mountAgentRuntime(group, Config{DataDir: t.TempDir()})
	for _, path := range []string{"/api/agent/improvement/cycles", "/api/agent/improvement/cycles/probe", "/api/agent/improvement/cases", "/api/agent/improvement/pipeline/runs/probe/results"} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("improvement report bypassed auth: %s: %d", path, recorder.Code)
		}
	}
	for _, path := range []string{"/api/agent/conversations/probe/wake", "/api/agent/conversations/probe/identity", "/api/agent/conversations/probe/debug", "/api/agent/conversations/probe/debug/trace", "/api/agent/traces", "/api/agent/capability-settings", "/api/agent/main-conversation", "/api/agent/notification-deliveries", "/api/agent/reminders", "/api/agent/notification-preferences", "/api/agent/status", "/api/agent/conversations", "/api/agent/notifications/summary", "/api/agent/notification-list", "/api/agent/task-list", "/api/agent/conversations/probe/messages/probe", "/api/agent/notifications", "/api/agent/artifacts", "/api/agent/artifacts/probe", "/api/agent/artifacts/probe/content", "/api/agent/tasks/probe/resources", "/api/agent/tasks/probe/activities", "/api/agent/tasks/probe/activities/tool:probe", "/api/agent/tasks/probe/conversation?runId=run", "/api/agent/native-sessions", "/api/agent/native-sessions/probe", "/api/agent/native-sessions/probe/conversation", "/api/agent/native-sessions/probe/events", "/api/agent/resources/probe", "/api/agent/tasks/probe/steering/operation"} {
		recorder := httptest.NewRecorder()
		method := "GET"
		if path == "/api/agent/main-conversation" || path == "/api/agent/conversations/probe/wake" {
			method = "POST"
		}
		router.ServeHTTP(recorder, httptest.NewRequest(method, path, nil))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("%s bypassed auth: %d", path, recorder.Code)
		}
	}
	for _, action := range []string{"pause", "resume"} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest("POST", "/api/agent/resources/probe/"+action, nil))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("control %s bypassed auth: %d", action, recorder.Code)
		}
	}
	for _, request := range []struct{ method, path string }{
		{"GET", "/api/agent/model-gateway/plugins/sources/probe/usage"},
		{"POST", "/api/agent/model-gateway/plugins/sources/probe/check-in"},
		{"GET", "/api/agent/model-gateway/plugins/sources/probe/calls"},
		{"GET", "/api/agent/swarms"},
		{"POST", "/api/agent/swarms"},
		{"GET", "/api/agent/swarms/probe"},
		{"GET", "/api/agent/swarms/probe/events"},
		{"GET", "/api/agent/swarms/probe/inbox"},
		{"GET", "/api/agent/swarms/probe/members"},
		{"POST", "/api/agent/swarms/probe/members"},
		{"POST", "/api/agent/swarms/probe/members/lifecycle"},
		{"POST", "/api/agent/swarms/probe/execution-migrations"},
		{"POST", "/api/agent/swarms/probe/recovery/run"},
		{"GET", "/api/agent/swarms/probe/pulse"},
		{"GET", "/api/agent/swarms/probe/schedule"},
		{"PUT", "/api/agent/swarms/probe/schedule"},
		{"GET", "/api/agent/swarms/probe/approvals"},
		{"POST", "/api/agent/swarms/probe/approvals/intent/decision"},
		{"GET", "/api/agent/conversations/probe/execution"},
		{"PUT", "/api/agent/conversations/probe/execution"},
		{"POST", "/api/agent/conversations/probe/execution/model"},
		{"DELETE", "/api/agent/conversations/probe/execution/model"},
		{"POST", "/api/agent/conversations/probe/execution/model/reconcile"},
		{"PUT", "/api/agent/conversations/probe/execution/review-model"},
		{"POST", "/api/agent/conversations/probe/execution/retry"},
		{"GET", "/api/agent/swarms/probe/members/member"},
		{"GET", "/api/agent/swarms/probe/members/member/messages"},
		{"POST", "/api/agent/swarms/probe/members/member/model"},
		{"DELETE", "/api/agent/swarms/probe/members/member/model"},
		{"POST", "/api/agent/swarms/probe/members/member/model/reconcile"},
		{"POST", "/api/agent/swarms/probe/plan"},
		{"POST", "/api/agent/swarms/probe/dependencies"},
		{"POST", "/api/agent/swarms/probe/control"},
		{"POST", "/api/agent/swarms/probe/messages"},
		{"PUT", "/api/agent/swarms/probe/memory"},
		{"PUT", "/api/agent/swarms/probe/profile"},
		{"GET", "/api/agent/capability-markets"},
		{"PUT", "/api/agent/capability-markets"},
		{"GET", "/api/agent/capability-markets/npm/search?query=cli"},
		{"POST", "/api/agent/capability-markets/preview"},
		{"POST", "/api/agent/capability-markets/prepare"},
		{"POST", "/api/agent/capability-markets/install"},
		{"POST", "/api/agent/notifications/read"},
		{"POST", "/api/agent/tasks/probe/close-session"},
		{"POST", "/api/agent/tasks/probe/reconcile"},
		{"PATCH", "/api/agent/native-sessions/probe"},
		{"DELETE", "/api/agent/conversations/probe/messages/probe"},
		{"POST", "/api/agent/capability-imports/skills"},
		{"PUT", "/api/agent/capability-imports/cli/fixture"},
		{"DELETE", "/api/agent/capability-imports/mcp/fixture"},
		{"POST", "/api/agent/capability-imports/mcp/fixture/connect"},
	} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest(request.method, request.path, nil))
		if recorder.Code != http.StatusUnauthorized {
			t.Errorf("capability import bypassed auth: %s %s: %d", request.method, request.path, recorder.Code)
		}
	}

	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest("POST", "/api/agent/tasks/probe/steer", nil))
	if recorder.Code != http.StatusUnauthorized {
		t.Errorf("steer bypassed auth: %d", recorder.Code)
	}
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest("POST", "/api/agent/internal/report", nil))
	if recorder.Code != http.StatusNotFound {
		t.Errorf("private route mounted publicly: %d", recorder.Code)
	}
	for _, path := range []string{"member-posts", "member-inbox", "member-credential"} {
		recorder = httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest("POST", "/api/agent/swarms/probe/"+path, nil))
		if recorder.Code != http.StatusNotFound {
			t.Errorf("private swarm route mounted publicly: %s: %d", path, recorder.Code)
		}
	}
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest("POST", "/api/agent/internal/installation/quiesce", nil))
	if recorder.Code != http.StatusNotFound {
		t.Errorf("private installation route mounted publicly: %d", recorder.Code)
	}
}

func TestRuntimeCapabilitySettingsCoexistWithSessionCapabilityGuide(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	group := router.Group("/api")
	group.GET("/agent/capabilities", (&api.API{}).AgentCapabilities)
	mountAgentRuntime(group, Config{DataDir: t.TempDir()})
	routes := map[string]bool{}
	for _, route := range router.Routes() {
		routes[route.Method+" "+route.Path] = true
	}
	for _, route := range []string{"GET /api/agent/capabilities", "GET /api/agent/capability-settings", "PUT /api/agent/capability-settings"} {
		if !routes[route] {
			t.Fatalf("missing independent capability route: %s", route)
		}
	}
}

func TestSwarmPulseScheduleAndDecisionForwardAuthenticatedRequests(t *testing.T) {
	gin.SetMode(gin.TestMode)
	data := t.TempDir()
	t.Setenv("ROAMI_HOME", data)
	t.Setenv("ROAMI_DATA", data)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(data, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(data, "backups"))
	storage, err := metadb.ResolvePaths(config.Home(), data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := storage.Ensure(); err != nil {
		t.Fatal(err)
	}
	paths, err := agentruntime.Resolve(config.Home(), data)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(paths.Socket), 0700); err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("unix", paths.Socket)
	if err != nil {
		t.Fatal(err)
	}
	const payload = `{"baseVersionId":"version","decision":"approved"}`
	const pulse = `{"data":{"state":"stalled","recovery":{"unresolvedCount":1,"blocked":true}}}`
	const schedule = `{"data":{"enabled":false,"configEpoch":1,"recent":[]}}`
	const scheduleUpdate = `{"enabled":false,"expectedConfigEpoch":0}`
	runtime := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Roami-Owner") != "local" || r.Header.Get("X-Roami-Member-Credential") != "" || r.Header.Get("Cookie") != "" {
			t.Error("runtime received an untrusted identity header")
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/swarms/team/pulse" {
			_, _ = io.WriteString(w, pulse)
			return
		}
		if r.URL.Path == "/v1/swarms/team/schedule" {
			body, err := io.ReadAll(r.Body)
			if err != nil || (r.Method == http.MethodPut && string(body) != scheduleUpdate) {
				t.Errorf("unexpected schedule update: %s %v", body, err)
			}
			_, _ = io.WriteString(w, schedule)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || r.Method != http.MethodPost || r.URL.Path != "/v1/swarms/team/approvals/intent/decision" || string(body) != payload {
			t.Errorf("unexpected upstream request %s %s %s: %v", r.Method, r.URL.Path, body, err)
		}
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"error":{"code":"ACTION_VERSION_SUPERSEDED"}}`)
	})}
	go func() { _ = runtime.Serve(listener) }()
	t.Cleanup(func() { _ = runtime.Close() })

	router := gin.New()
	gate := auth.New("test-only-login", "", "", 5, 30, nil)
	router.POST("/login", gate.Login)
	mountAgentRuntime(router.Group("/api", gate.Middleware()), Config{DataDir: data})
	login := httptest.NewRecorder()
	router.ServeHTTP(login, httptest.NewRequest(http.MethodPost, "/login", strings.NewReader(`{"password":"test-only-login"}`)))
	cookies := login.Result().Cookies()
	if login.Code != http.StatusOK || len(cookies) != 1 {
		t.Fatalf("fixture login returned %d, expected a session cookie", login.Code)
	}
	proxy := httptest.NewServer(router)
	t.Cleanup(proxy.Close)
	for _, check := range []struct {
		method, path, request, response string
		status                          int
	}{
		{http.MethodGet, "/pulse", "", pulse, http.StatusOK},
		{http.MethodGet, "/schedule", "", schedule, http.StatusOK},
		{http.MethodPut, "/schedule", scheduleUpdate, schedule, http.StatusOK},
		{http.MethodPost, "/approvals/intent/decision", payload, `{"error":{"code":"ACTION_VERSION_SUPERSEDED"}}`, http.StatusConflict},
	} {
		req, err := http.NewRequest(check.method, proxy.URL+"/api/agent/swarms/team"+check.path, strings.NewReader(check.request))
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookies[0])
		req.Header.Set("X-Roami-Owner", "spoofed")
		req.Header.Set("X-Roami-Member-Credential", "member")
		result, err := proxy.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(result.Body)
		_ = result.Body.Close()
		if err != nil || result.StatusCode != check.status || string(body) != check.response {
			t.Fatalf("unexpected %s response %d %s: %v", check.path, result.StatusCode, body, err)
		}
	}
}
