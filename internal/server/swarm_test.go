package server

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/api"
	"github.com/ybz21/Roami/internal/server/auth"
	"github.com/ybz21/Roami/internal/storage"
	"github.com/ybz21/Roami/internal/swarm"
)

func TestServerMountsSwarmV2AndUnixSocketLifecycle(t *testing.T) {
	dataDir := t.TempDir()
	t.Setenv("ROAMI_HOME", dataDir)
	t.Setenv("ROAMI_DATA", dataDir)
	t.Setenv("ROAMI_DATABASE_DIR", "")
	t.Setenv("ROAMI_BACKUP_DIR", "")
	projectDir := filepath.Join(dataDir, "workspace")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatalf("mkdir workspace: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	pass := "swarm-v2-test-pass"
	engine := New(Config{
		Lifecycle: ctx,
		DataDir:   dataDir,
		Password:  pass,
		Version:   "test",
	})
	defer Close(engine)

	// 1. Verify /api/v2/swarms requires authentication on HTTP.
	unauth := httptest.NewRecorder()
	engine.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "/api/v2/swarms", nil))
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated /api/v2/swarms status = %d, want 401", unauth.Code)
	}

	// 2. Log in and create a v2 Swarm over HTTP.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/login", strings.NewReader(`{"password":"`+pass+`"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	engine.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	var cookie *http.Cookie
	for _, ck := range loginRec.Result().Cookies() {
		if ck.Name == auth.CookieName {
			cookie = ck
			break
		}
	}
	if cookie == nil {
		t.Fatal("missing session cookie")
	}

	createBody, _ := json.Marshal(map[string]any{
		"name":       "Server Swarm",
		"projectDir": projectDir,
	})
	createReq := httptest.NewRequest(http.MethodPost, "/api/v2/swarms", strings.NewReader(string(createBody)))
	createReq.Header.Set("Content-Type", "application/json")
	createReq.AddCookie(cookie)
	createRec := httptest.NewRecorder()
	engine.ServeHTTP(createRec, createReq)
	if createRec.Code != http.StatusCreated {
		t.Fatalf("create swarm over HTTP: %d %s", createRec.Code, createRec.Body.String())
	}

	// 3. Verify local Unix socket is listening with 0600 permissions and serves the created Swarm.
	paths, err := storage.ResolvePaths("", dataDir)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	sockPath := resolveSwarmV2SocketPath(paths)
	info, err := os.Stat(sockPath)
	if err != nil {
		t.Fatalf("stat unix socket %s: %v", sockPath, err)
	}
	if perm := info.Mode().Perm(); perm != 0o600 {
		t.Fatalf("socket perm = %o, want 0600", perm)
	}

	unixClient := &http.Client{
		Transport: &http.Transport{
			DialContext: func(dctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(dctx, "unix", sockPath)
			},
		},
		Timeout: 2 * time.Second,
	}
	resp, err := unixClient.Get("http://unix/api/v2/swarms")
	if err != nil {
		t.Fatalf("unix socket GET: %v", err)
	}
	var listResp struct {
		Data []swarm.SwarmSummary `json:"data"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listResp)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK || len(listResp.Data) != 1 || listResp.Data[0].Name != "Server Swarm" {
		t.Fatalf("unexpected unix response: status=%d data=%+v", resp.StatusCode, listResp.Data)
	}

	// 4. Keep an active SSE stream open over the Unix socket and confirm Close drains it cleanly before Store.Close.
	sseResp, err := unixClient.Get("http://unix/api/v2/swarms/" + listResp.Data[0].ID + "/events")
	if err != nil {
		t.Fatalf("open unix SSE stream: %v", err)
	}
	sseReader := bufio.NewReader(sseResp.Body)
	if line, readErr := sseReader.ReadString('\n'); readErr != nil || !strings.HasPrefix(line, ": connected") {
		sseResp.Body.Close()
		t.Fatalf("expected initial SSE connected frame, got %q err=%v", line, readErr)
	}

	closeDone := make(chan struct{})
	go func() {
		defer close(closeDone)
		Close(engine)
	}()

	select {
	case <-closeDone:
	case <-time.After(4 * time.Second):
		sseResp.Body.Close()
		t.Fatal("Close hung while an SSE stream was active")
	}

	// Reading the closed stream should reach EOF cleanly rather than hanging.
	_, _ = io.ReadAll(sseReader)
	_ = sseResp.Body.Close()

	if _, err := os.Stat(sockPath); !os.IsNotExist(err) {
		t.Fatalf("expected socket %s to be removed on Close, stat err=%v", sockPath, err)
	}
}

func TestSwarmHumanAlertHandlerBroadcasts(t *testing.T) {
	h := api.New("", t.TempDir())
	handler := buildSwarmHumanAlertHandler(h)
	if handler == nil {
		t.Fatal("expected non-nil alert handler")
	}
	// Invoking with a fresh API (no panic even when metadb/push devices are absent).
	handler(context.Background(), swarm.HumanAlert{
		SwarmID:    "sw-a7k9m2p4",
		SwarmName:  "Roami Team",
		MemberName: "Writer",
		Reason:     "mention_human",
		Body:       "@human please approve",
	})
}
