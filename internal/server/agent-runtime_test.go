package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent/runtime"
	"github.com/ybz21/Roami/internal/api"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/server/config"
	corestorage "github.com/ybz21/Roami/internal/storage"
)

func TestAgentRoutesUseExistingAuthAndDoNotExposeLocalCallbacks(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	gate := auth.New("test-only-login", "", "", 5, 30, nil)
	group := router.Group("/api", gate.Middleware())
	mountAgentRuntime(group, Config{DataDir: t.TempDir()})
	for _, path := range []string{"/api/agent/improvement", "/api/agent/improvement/cycles", "/api/agent/improvement/cases"} {
		recorder := httptest.NewRecorder()
		router.ServeHTTP(recorder, httptest.NewRequest("GET", path, nil))
		if recorder.Code != http.StatusNotFound {
			t.Errorf("offline improvement route should not be mounted: %s: %d", path, recorder.Code)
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
		{"POST", "/api/agent/swarms/probe/members/member/retry"},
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
		{"POST", "/api/agent/capability-skills/roami/install"},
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
	storage, err := corestorage.ResolvePaths(config.Home(), data)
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

func setupAgentProxyTestServer(t *testing.T) (string, *httptest.Server, *http.Cookie) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	data := t.TempDir()
	t.Setenv("ROAMI_HOME", data)
	t.Setenv("ROAMI_DATA", data)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(data, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(data, "backups"))
	storage, err := corestorage.ResolvePaths(config.Home(), data)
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
	return paths.Socket, proxy, cookies[0]
}

func TestAgentProxyRetriesGetAndPreDialPostAcrossBriefSidecarRestart(t *testing.T) {
	socket, proxy, cookie := setupAgentProxyTestServer(t)
	var getHits, postHits atomic.Int32
	const wantGet = `{"data":{"state":"healthy"}}`
	const postPayload = `{"text":"resume after restart"}`
	const wantPost = `{"data":{"accepted":true}}`

	// Start the sidecar 400ms after the GET is fired to simulate a rolling restart.
	srv1Ch := make(chan *http.Server, 1)
	go func() {
		time.Sleep(400 * time.Millisecond)
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Errorf("failed to bind sidecar socket: %v", err)
			srv1Ch <- nil
			return
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodGet && r.URL.Path == "/v1/swarms/team/pulse" {
				getHits.Add(1)
				_, _ = io.WriteString(w, wantGet)
				return
			}
			w.WriteHeader(http.StatusNotFound)
		})}
		srv1Ch <- srv
		_ = srv.Serve(listener)
	}()

	getStart := time.Now()
	getReq, err := http.NewRequest(http.MethodGet, proxy.URL+"/api/agent/swarms/team/pulse", nil)
	if err != nil {
		t.Fatal(err)
	}
	getReq.AddCookie(cookie)
	getResp, err := proxy.Client().Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	getBody, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || string(getBody) != wantGet {
		t.Fatalf("GET did not recover across restart: %d %s", getResp.StatusCode, getBody)
	}
	if time.Since(getStart) < 350*time.Millisecond {
		t.Fatalf("GET finished before sidecar outage elapsed: %v", time.Since(getStart))
	}
	if srv1 := <-srv1Ch; srv1 != nil {
		_ = srv1.Close()
	}

	// Shut down the sidecar completely and verify a pre-dial POST retries safely without losing its body.
	_ = os.Remove(socket)
	go func() {
		time.Sleep(400 * time.Millisecond)
		listener, err := net.Listen("unix", socket)
		if err != nil {
			t.Errorf("failed to rebind sidecar socket: %v", err)
			return
		}
		srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			postHits.Add(1)
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != postPayload {
				t.Errorf("unexpected POST body on recovery: %q (%v)", body, err)
			}
			_, _ = io.WriteString(w, wantPost)
		})}
		t.Cleanup(func() { _ = srv.Close() })
		_ = srv.Serve(listener)
	}()

	postStart := time.Now()
	postReq, err := http.NewRequest(http.MethodPost, proxy.URL+"/api/agent/swarms/team/messages", strings.NewReader(postPayload))
	if err != nil {
		t.Fatal(err)
	}
	postReq.AddCookie(cookie)
	postResp, err := proxy.Client().Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusOK || string(postBody) != wantPost {
		t.Fatalf("pre-dial POST did not recover across restart: %d %s", postResp.StatusCode, postBody)
	}
	if time.Since(postStart) < 350*time.Millisecond {
		t.Fatalf("POST finished before sidecar outage elapsed: %v", time.Since(postStart))
	}
	if getHits.Load() != 1 || postHits.Load() != 1 {
		t.Fatalf("unexpected upstream hit counts: get=%d post=%d", getHits.Load(), postHits.Load())
	}
}

func TestAgentProxyRetriesTransientEOFOnGetButNeverRetriesSubmittedPost(t *testing.T) {
	socket, proxy, cookie := setupAgentProxyTestServer(t)
	var getAttempts, postAttempts atomic.Int32

	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodGet:
			if getAttempts.Add(1) == 1 {
				// Simulate the sidecar closing the socket mid-request before writing headers.
				if hj, ok := w.(http.Hijacker); ok {
					conn, _, err := hj.Hijack()
					if err == nil {
						_ = conn.Close()
						return
					}
				}
			}
			_, _ = io.WriteString(w, `{"data":{"ok":true}}`)
		case http.MethodPost:
			postAttempts.Add(1)
			_, _ = io.ReadAll(r.Body)
			// Drop the connection after receiving the write request; proxy must never replay it.
			if hj, ok := w.(http.Hijacker); ok {
				conn, _, err := hj.Hijack()
				if err == nil {
					_ = conn.Close()
					return
				}
			}
		}
	})}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })

	getReq, _ := http.NewRequest(http.MethodGet, proxy.URL+"/api/agent/swarms/team/pulse", nil)
	getReq.AddCookie(cookie)
	getResp, err := proxy.Client().Do(getReq)
	if err != nil {
		t.Fatal(err)
	}
	getBody, _ := io.ReadAll(getResp.Body)
	_ = getResp.Body.Close()
	if getResp.StatusCode != http.StatusOK || string(getBody) != `{"data":{"ok":true}}` || getAttempts.Load() != 2 {
		t.Fatalf("GET EOF retry failed: status=%d body=%s attempts=%d", getResp.StatusCode, getBody, getAttempts.Load())
	}

	postReq, _ := http.NewRequest(http.MethodPost, proxy.URL+"/api/agent/swarms/team/messages", strings.NewReader(`{"text":"once-only"}`))
	postReq.AddCookie(cookie)
	postResp, err := proxy.Client().Do(postReq)
	if err != nil {
		t.Fatal(err)
	}
	postBody, _ := io.ReadAll(postResp.Body)
	_ = postResp.Body.Close()
	if postResp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(postBody), "AGENT_RUNTIME_UNAVAILABLE") {
		t.Fatalf("expected 503 for dropped POST, got %d %s", postResp.StatusCode, postBody)
	}
	if postAttempts.Load() != 1 {
		t.Fatalf("non-idempotent POST was replayed after submission: attempts=%d", postAttempts.Load())
	}
}

func TestAgentProxyRetryRespectsRequestContextCancellation(t *testing.T) {
	_, proxy, cookie := setupAgentProxyTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, proxy.URL+"/api/agent/swarms/team/pulse", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(cookie)
	started := time.Now()
	resp, err := proxy.Client().Do(req)
	elapsed := time.Since(started)
	if err == nil {
		_ = resp.Body.Close()
		t.Fatalf("expected context cancellation error, got status %d", resp.StatusCode)
	}
	if elapsed > time.Second {
		t.Fatalf("retry did not stop promptly on context cancel: elapsed=%v", elapsed)
	}
}

func TestAgentProxyNeverReplaysEmptyBodyIdempotencyKeyedWritesOnReusedConnection(t *testing.T) {
	socket, proxy, cookie := setupAgentProxyTestServer(t)
	var writeHits atomic.Int32

	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_, _ = io.WriteString(w, `{"data":{"warmed":true}}`)
			return
		}
		writeHits.Add(1)
		_, _ = io.ReadAll(r.Body)
		if hj, ok := w.(http.Hijacker); ok {
			conn, _, err := hj.Hijack()
			if err == nil {
				_ = conn.Close()
				return
			}
		}
	})}
	go func() { _ = srv.Serve(listener) }()
	t.Cleanup(func() { _ = srv.Close() })

	// Warm up the upstream keep-alive pool before issuing non-idempotent requests.
	warmReq, _ := http.NewRequest(http.MethodGet, proxy.URL+"/api/agent/swarms/team/pulse", nil)
	warmReq.AddCookie(cookie)
	warmResp, err := proxy.Client().Do(warmReq)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.ReadAll(warmResp.Body)
	_ = warmResp.Body.Close()
	if warmResp.StatusCode != http.StatusOK {
		t.Fatalf("warm-up GET failed: %d", warmResp.StatusCode)
	}

	cases := []struct {
		method, path, headerName, headerVal string
	}{
		{http.MethodPost, "/api/agent/tasks/t1/cancel", "Idempotency-Key", "idem-post-1"},
		{http.MethodPost, "/api/agent/tasks/t1/cancel", "X-Idempotency-Key", "idem-post-2"},
		{http.MethodDelete, "/api/agent/conversations/c1/messages/m1", "Idempotency-Key", "idem-del-1"},
		{http.MethodDelete, "/api/agent/conversations/c1/messages/m1", "X-Idempotency-Key", "idem-del-2"},
	}
	for _, tc := range cases {
		before := writeHits.Load()
		req, err := http.NewRequest(tc.method, proxy.URL+tc.path, nil)
		if err != nil {
			t.Fatal(err)
		}
		req.AddCookie(cookie)
		req.Header.Set(tc.headerName, tc.headerVal)
		resp, err := proxy.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusServiceUnavailable || !strings.Contains(string(body), "AGENT_RUNTIME_UNAVAILABLE") {
			t.Fatalf("%s (%s): expected 503 AGENT_RUNTIME_UNAVAILABLE, got %d %s", tc.method, tc.headerName, resp.StatusCode, body)
		}
		if got := writeHits.Load() - before; got != 1 {
			t.Fatalf("%s (%s): empty-body write replayed across dropped connection: hits=%d, want 1", tc.method, tc.headerName, got)
		}
	}
}
