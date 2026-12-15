package sessions

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	sessionhost "github.com/ybz21/Roami/internal/session/host"
)

func doJSON(t *testing.T, r *gin.Engine, method, path string) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var body map[string]any
	if w.Body.Len() > 0 {
		if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
			t.Fatalf("bad json response: %v\nbody=%s", err, w.Body.String())
		}
	}
	return w.Code, body
}

func TestNativeTerminalActionAndWindowsAPI(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("unix shell integration test")
	}
	gin.SetMode(gin.TestMode)
	host := sessionhost.NewHost(sessionhost.Config{HostID: "api-pane-test", LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	defer host.Shutdown(context.Background())

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ref, err := host.Create(ctx, sessionbackend.CreateSpec{
		SessionID: "native-api-demo",
		Exe:       "/bin/sh",
		Cols:      100,
		Rows:      30,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	h := &Handler{NativeBackend: host}
	r := gin.New()
	r.GET("/sessions/:name/panes/active", h.ActivePane)
	r.POST("/sessions/:name/panes/:paneId/close", h.ClosePane)
	r.GET("/sessions/:name/windows", h.SessionWindows)
	r.POST("/sessions/:name/terminal-action", h.SessionTerminalAction)

	postJSON := func(path string, payload map[string]any) (int, map[string]any) {
		raw, _ := json.Marshal(payload)
		req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var out map[string]any
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		return w.Code, out
	}

	// 1. Initial GET /windows & GET /panes/active.
	code, winBody := doJSON(t, r, http.MethodGet, "/sessions/"+ref.SessionID+"/windows")
	if code != http.StatusOK {
		t.Fatalf("GET /windows = %d body=%v", code, winBody)
	}
	data := winBody["data"].(map[string]any)
	if data["backend"] != "native" || int(data["panesInWindow"].(float64)) != 1 {
		t.Fatalf("unexpected initial windows reply: %+v", data)
	}

	// 2. split-right -> panesInWindow becomes 2, next-pane cycles focus, ActivePane returns new pane.
	code, splitBody := postJSON("/sessions/"+ref.SessionID+"/terminal-action", map[string]any{"action": "split-right"})
	if code != http.StatusOK {
		t.Fatalf("split-right = %d body=%v", code, splitBody)
	}
	splitData := splitBody["data"].(map[string]any)
	if int(splitData["panesInWindow"].(float64)) != 2 {
		t.Fatalf("expected 2 panes after split-right, got %+v", splitData)
	}
	secondPane := splitData["activePaneId"].(string)

	// Verify GET /panes/active?cols=160&rows=48 matches compositor 1-cell divider + status bar math:
	// contentRows = 47, leftW = round(159*0.5) = 80, divider at col 80, right pane at x=81 w=79 h=47.
	code, activePaneBody := doJSON(t, r, http.MethodGet, "/sessions/"+ref.SessionID+"/panes/active?cols=160&rows=48")
	if code != http.StatusOK {
		t.Fatalf("GET /panes/active = %d body=%v", code, activePaneBody)
	}
	ap := activePaneBody["data"].(map[string]any)
	if ap["paneId"] != secondPane || int(ap["left"].(float64)) != 81 || int(ap["top"].(float64)) != 0 || int(ap["width"].(float64)) != 79 || int(ap["height"].(float64)) != 47 || int(ap["panesInWindow"].(float64)) != 2 {
		t.Fatalf("unexpected active pane rect after split-right: %+v", ap)
	}

	code, nextBody := postJSON("/sessions/"+ref.SessionID+"/terminal-action", map[string]any{"action": "next-pane"})
	if code != http.StatusOK {
		t.Fatalf("next-pane = %d body=%v", code, nextBody)
	}
	firstPane := nextBody["data"].(map[string]any)["activePaneId"].(string)
	if firstPane == secondPane {
		t.Fatalf("next-pane did not move focus away from %s", secondPane)
	}

	// Verify direct focus-pane by paneId and resize-split on layout tree node.
	code, focusBody := postJSON("/sessions/"+ref.SessionID+"/terminal-action", map[string]any{"action": "focus-pane", "paneId": secondPane})
	if code != http.StatusOK || focusBody["data"].(map[string]any)["activePaneId"].(string) != secondPane {
		t.Fatalf("focus-pane by paneId failed: code=%d body=%v", code, focusBody)
	}
	win0 := focusBody["data"].(map[string]any)["windows"].([]any)[0].(map[string]any)
	splitNode := win0["layout"].(map[string]any)
	code, resizeBody := postJSON("/sessions/"+ref.SessionID+"/terminal-action", map[string]any{
		"action":          "resize-split",
		"windowId":        win0["id"].(string),
		"nodeId":          splitNode["id"].(string),
		"ratio":           0.35,
		"expectedVersion": int64(win0["version"].(float64)),
	})
	if code != http.StatusOK {
		t.Fatalf("resize-split failed: code=%d body=%v", code, resizeBody)
	}
	resizedLayout := resizeBody["data"].(map[string]any)["windows"].([]any)[0].(map[string]any)["layout"].(map[string]any)
	if r := resizedLayout["ratio"].(float64); r < 0.34 || r > 0.36 {
		t.Fatalf("expected split ratio ~0.35, got %v", r)
	}

	// 3. ClosePane closes the split pane cleanly via REST API.
	code, closeBody := doJSON(t, r, http.MethodPost, "/sessions/"+ref.SessionID+"/panes/"+url.PathEscape(secondPane)+"/close")
	if code != http.StatusOK {
		t.Fatalf("ClosePane(%s) = %d body=%v", secondPane, code, closeBody)
	}

	state, err := host.Observe(ctx, ref.SessionID)
	if err != nil || state.ActivePaneID != firstPane || len(state.Windows[0].Layout.PaneIDs()) != 1 {
		t.Fatalf("closing split pane did not preserve its sibling: %+v (%v)", state, err)
	}

	// 4. new-window -> 2 windows; prev-window -> back to window 1; close-window -> back to 1 window.
	code, newWinBody := postJSON("/sessions/"+ref.SessionID+"/terminal-action", map[string]any{"action": "new-window"})
	if code != http.StatusOK {
		t.Fatalf("new-window = %d body=%v", code, newWinBody)
	}
	wins := newWinBody["data"].(map[string]any)["windows"].([]any)
	if len(wins) != 2 {
		t.Fatalf("expected 2 windows after new-window, got %d", len(wins))
	}
	win2ID := newWinBody["data"].(map[string]any)["activeWindowId"].(string)

	code, prevBody := postJSON("/sessions/"+ref.SessionID+"/terminal-action", map[string]any{"action": "prev-window"})
	if code != http.StatusOK || prevBody["data"].(map[string]any)["activeWindowId"].(string) == win2ID {
		t.Fatalf("prev-window failed: code=%d body=%v", code, prevBody)
	}

	code, selectBody := postJSON("/sessions/"+ref.SessionID+"/terminal-action", map[string]any{"action": "select-window", "windowId": win2ID})
	if code != http.StatusOK || selectBody["data"].(map[string]any)["activeWindowId"].(string) != win2ID {
		t.Fatalf("select-window failed: code=%d body=%v", code, selectBody)
	}

	code, closeWinBody := postJSON("/sessions/"+ref.SessionID+"/terminal-action", map[string]any{"action": "close-window", "windowId": win2ID})
	if code != http.StatusOK || len(closeWinBody["data"].(map[string]any)["windows"].([]any)) != 1 {
		t.Fatalf("close-window failed: code=%d body=%v", code, closeWinBody)
	}
	code, malformed := doJSON(t, r, http.MethodPost, "/sessions/"+ref.SessionID+"/panes/%251/close")
	if code != http.StatusBadRequest {
		t.Fatalf("malformed pane returned %d: %v", code, malformed)
	}
	code, last := doJSON(t, r, http.MethodPost, "/sessions/"+ref.SessionID+"/panes/"+firstPane+"/close")
	if code != http.StatusOK {
		t.Fatalf("closing the last pane returned %d: %v", code, last)
	}
	code, absent := doJSON(t, r, http.MethodGet, "/sessions/"+ref.SessionID+"/windows")
	if code != http.StatusNotFound {
		t.Fatalf("closed session windows returned %d: %v", code, absent)
	}

}

func TestNativeSendForkAndIdentityResolution(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix /bin/sh integration test")
	}
	tmp := t.TempDir()
	apitest.IsolateStorage(t, tmp)
	host := sessionhost.NewHost(sessionhost.Config{
		HostID:         "host-api-test",
		LogsDir:        tmp,
		TerminateGrace: 50 * time.Millisecond,
	})
	t.Cleanup(func() { host.Shutdown(context.Background()) })

	ref, err := host.Create(context.Background(), sessionbackend.CreateSpec{
		SessionID: "2026-1128-1455-aaaa",
		Label:     "native-root",
		Dir:       tmp,
		Exe:       "/bin/sh",
	})
	if err != nil {
		t.Fatalf("create native session: %v", err)
	}

	gin.SetMode(gin.TestMode)
	h := newSessionFixture(tmp)
	h.CLI = apitest.Command{Bin: filepath.Join(tmp, "roami-absent")}
	h.NativeBackend = host
	r := gin.New()
	r.POST("/tasks/_/send", h.Send)
	r.POST("/sessions/:name/fork", h.SessionFork)

	// 1. resolveSessionIdentity resolves native sessions without tmux.
	identity, err := h.resolveSessionIdentity(context.Background(), ref.SessionID)
	if err != nil || identity != "native:host-api-test:"+ref.SessionID {
		t.Fatalf("resolveSessionIdentity = (%q, %v)", identity, err)
	}

	// 2. Send routes cleanly to native PTY and delivers command.
	body, _ := json.Marshal(map[string]any{"sess": ref.SessionID, "msg": "echo API_NATIVE_SEND_OK"})
	req := httptest.NewRequest(http.MethodPost, "/tasks/_/send", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("POST /tasks/_/send = %d: %s", w.Code, w.Body.String())
	}

	// 3. SessionFork creates a native child session inheriting parent cwd.
	forkBody, _ := json.Marshal(map[string]any{"child": "native-child"})
	forkReq := httptest.NewRequest(http.MethodPost, "/sessions/"+ref.SessionID+"/fork", bytes.NewReader(forkBody))
	forkReq.Header.Set("Content-Type", "application/json")
	forkW := httptest.NewRecorder()
	r.ServeHTTP(forkW, forkReq)
	if forkW.Code != http.StatusOK {
		t.Fatalf("POST /sessions/:name/fork = %d: %s", forkW.Code, forkW.Body.String())
	}
	var forkResp struct {
		Name string `json:"name"`
		Data struct {
			Session string `json:"session"`
			Parent  string `json:"parent"`
		} `json:"data"`
	}
	if err := json.Unmarshal(forkW.Body.Bytes(), &forkResp); err != nil || forkResp.Name == "" || forkResp.Data.Parent != ref.SessionID {
		t.Fatalf("unexpected fork response: %s (%v)", forkW.Body.String(), err)
	}
	if _, ok := h.NativeSession(context.Background(), forkResp.Name); !ok {
		t.Fatalf("forked child %q not found on native backend", forkResp.Name)
	}
}
