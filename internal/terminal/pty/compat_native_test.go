package pty

import (
	"context"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/host"
)

func TestNativeSinglePaneWebSocketDirectAndLayoutNotify(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell integration test")
	}
	gin.SetMode(gin.TestMode)
	host := sessionhost.NewHost(sessionhost.Config{HostID: "test-host-ws", LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ref, err := host.Create(ctx, sessionbackend.CreateSpec{
		SessionID: "single-pane-ws",
		Exe:       "/bin/sh",
		Cols:      80,
		Rows:      24,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	r := gin.New()
	r.GET("/api/term/:name", HandlerWithNative(host))
	srv := httptest.NewServer(r)
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/term/" + ref.SessionID + "?pane=" + ref.PaneID + "&cols=80&rows=24"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial ws: %v", err)
	}
	defer conn.Close()

	// Write a marker command directly to this independent pane.
	if err := conn.WriteMessage(websocket.TextMessage, []byte("echo DIRECT_PANE_OK\n")); err != nil {
		t.Fatalf("write input: %v", err)
	}

	gotOutput := false
	gotLayout := false
	notified := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && (!gotOutput || !gotLayout) {
		_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
		mt, data, err := conn.ReadMessage()
		if err != nil {
			t.Fatalf("read ws: %v (gotOutput=%v gotLayout=%v)", err, gotOutput, gotLayout)
		}
		text := string(data)
		if mt == websocket.BinaryMessage {
			if strings.Contains(text, "F2:菜单") || strings.Contains(text, "F2 / Ctrl+b") {
				t.Fatalf("unexpected CLI status bar leaked into Web single-pane stream: %q", text)
			}
			if strings.Contains(text, "DIRECT_PANE_OK") {
				gotOutput = true
				if !notified {
					notified = true
					NotifyNativeLayout(ref.SessionID, ref.PaneID)
				}
			}
		} else if mt == websocket.TextMessage && strings.Contains(text, `"type":"layout"`) {
			gotLayout = true
		}
	}
	if !gotOutput {
		t.Fatalf("did not receive direct pane output")
	}
	if !gotLayout {
		t.Fatalf("did not receive layout change text frame")
	}
}

// 原生会话滚动：普通屏由前端滚本地缓冲（不发），备用屏没开鼠标上报时发翻页键，
// 开了鼠标上报时合成滚轮；翻页键按 250ms 限流。
func TestNativeScrollBytes(t *testing.T) {
	normal := sessionbackend.TerminalMode{}
	if buf, ok := nativeScrollBytes(normal, "up", 3, nil); ok || buf != nil {
		t.Fatalf("普通屏不应由后端滚动: %q", buf)
	}
	altNoMouse := sessionbackend.TerminalMode{AltScreen: true, Cols: 80, Rows: 24}
	var page wheelState
	if buf, ok := nativeScrollBytes(altNoMouse, "up", 1, &page); !ok || string(buf) != "\x1b[5~" {
		t.Fatalf("备用屏无鼠标应发 PageUp: %q ok=%v", buf, ok)
	}
	if buf, ok := nativeScrollBytes(altNoMouse, "up", 1, &page); ok {
		t.Fatalf("同向连发应被限流: %q", buf)
	}
	page = wheelState{}
	if buf, ok := nativeScrollBytes(altNoMouse, "down", 1, &page); !ok || string(buf) != "\x1b[6~" {
		t.Fatalf("备用屏无鼠标应发 PageDown: %q ok=%v", buf, ok)
	}
	altMouse := sessionbackend.TerminalMode{AltScreen: true, MouseOn: true, MouseSGR: true, Cols: 80, Rows: 24}
	if buf, ok := nativeScrollBytes(altMouse, "up", 2, nil); !ok || string(buf) != "\x1b[<64;40;12M\x1b[<64;40;12M" {
		t.Fatalf("备用屏有鼠标应合成 SGR 滚轮: %q ok=%v", buf, ok)
	}
	if buf, ok := nativeScrollBytes(altMouse, "bottom", 0, nil); !ok || strings.Count(string(buf), "\x1b[<65;40;12M") != 200 {
		t.Fatalf("备用屏回到底部应喂向下滚轮: n=%d ok=%v", strings.Count(string(buf), "\x1b[<65;40;12M"), ok)
	}
	if buf, ok := nativeScrollBytes(altNoMouse, "bottom", 0, nil); !ok || string(buf) != strings.Repeat("\x1b[6~", 10) {
		t.Fatalf("无鼠标回到底部应连发 PageDown: %q ok=%v", buf, ok)
	}
	if _, ok := nativeScrollBytes(normal, "bottom", 0, nil); ok {
		t.Fatal("普通屏回到底部应由前端滚本地缓冲")
	}
}

func TestTerminalAttachClosesDistinguishMissingSessionFromUnavailableHost(t *testing.T) {
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	for _, tc := range []struct {
		name    string
		backend sessionbackend.SessionBackend
		code    int
	}{
		{name: "confirmed missing", backend: host, code: closeSessionGone},
		{name: "host unavailable", code: websocket.CloseTryAgainLater},
	} {
		t.Run(tc.name, func(t *testing.T) {
			router := gin.New()
			router.GET("/term/:name", HandlerWithNative(tc.backend))
			server := httptest.NewServer(router)
			defer server.Close()
			url := "ws" + strings.TrimPrefix(server.URL, "http") + "/term/unknown-session?restore=0"
			conn, _, err := websocket.DefaultDialer.Dial(url, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			for {
				if _, _, err = conn.ReadMessage(); err != nil {
					if !websocket.IsCloseError(err, tc.code) {
						t.Fatalf("close error %v, want code %d", err, tc.code)
					}
					return
				}
			}
		})
	}
}

func TestTerminalAttachReplaysExitedSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell integration test")
	}
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ref, err := host.Create(ctx, sessionbackend.CreateSpec{
		SessionID: "cron-exited", Exe: "/bin/sh", Cols: 80, Rows: 6,
		Args: []string{"-c", "echo EARLY_OUTPUT; for i in 1 2 3 4 5 6 7 8 9; do echo $i; done; echo FINAL_OUTPUT; exit 7"},
	})
	if err != nil {
		t.Fatal(err)
	}
	for {
		state, err := host.Observe(ctx, ref.SessionID)
		if err != nil {
			t.Fatal(err)
		}
		output, err := host.Capture(ctx, sessionbackend.Target{SessionID: ref.SessionID}, sessionbackend.CaptureOpts{})
		if err != nil {
			t.Fatal(err)
		}
		if state.Status == sessionbackend.StatusExited && strings.Contains(output.Text, "FINAL_OUTPUT") {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("session did not finish producing output")
		case <-time.After(10 * time.Millisecond):
		}
	}

	router := gin.New()
	router.GET("/term/:name", HandlerWithNative(host))
	server := httptest.NewServer(router)
	defer server.Close()
	for _, tc := range []struct {
		name, query string
		code        int
	}{
		{"session history", "", closeSessionExited},
		{"pane history", "?pane=" + ref.PaneID + "&restore=0", closeSessionExited},
		{"missing pane", "?pane=missing-pane", closeSessionGone},
	} {
		t.Run(tc.name, func(t *testing.T) {
			url := "ws" + strings.TrimPrefix(server.URL, "http") + "/term/" + ref.SessionID + tc.query
			conn, _, err := websocket.DefaultDialer.Dial(url, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"resize","cols":40,"rows":10}`)); err != nil {
				t.Fatal(err)
			}
			_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
			kind, output, err := conn.ReadMessage()
			if tc.code == closeSessionExited {
				if err != nil || kind != websocket.BinaryMessage || !strings.Contains(string(output), "EARLY_OUTPUT\r\n") || !strings.Contains(string(output), "FINAL_OUTPUT") {
					t.Fatalf("history frame = (%d, %q, %v)", kind, output, err)
				}
				_, _, err = conn.ReadMessage()
			}
			if !websocket.IsCloseError(err, tc.code) {
				t.Fatalf("close error %v, want code %d", err, tc.code)
			}
		})
	}
	state, err := host.Observe(ctx, ref.SessionID)
	if err != nil || state.Status != sessionbackend.StatusExited || state.Attached != 0 {
		t.Fatalf("history changed the session: %+v, %v", state, err)
	}
	t.Log("Exited session and pane replay scrollback read-only; missing pane closes without replay")
}

func TestNativeSinglePanePassiveAttachDoesNotResizeUntilFocus(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix shell integration test")
	}
	gin.SetMode(gin.TestMode)
	host := sessionhost.NewHost(sessionhost.Config{HostID: "test-host-passive", LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ref, err := host.Create(ctx, sessionbackend.CreateSpec{
		SessionID: "passive-ws",
		Exe:       "/bin/sh",
		Cols:      80,
		Rows:      24,
	})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}

	r := gin.New()
	r.GET("/api/term/:name", HandlerWithNative(host))
	srv := httptest.NewServer(r)
	defer srv.Close()

	// Background tab attaches passively with different dimensions; PTY stays 80x24.
	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/api/term/" + ref.SessionID + "?pane=" + ref.PaneID + "&cols=120&rows=40&passive=1"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial passive ws: %v", err)
	}
	defer conn.Close()

	// Read initial snapshot frame to confirm stream is attached.
	_ = conn.SetReadDeadline(time.Now().Add(3 * time.Second))
	if mt, _, err := conn.ReadMessage(); err != nil || mt != websocket.BinaryMessage {
		t.Fatalf("expected snapshot binary frame, got mt=%d err=%v", mt, err)
	}

	capBefore, err := host.Capture(ctx, sessionbackend.Target{SessionID: ref.SessionID, PaneID: ref.PaneID}, sessionbackend.CaptureOpts{})
	if err != nil {
		t.Fatalf("Capture before focus: %v", err)
	}
	if capBefore.Mode.Cols != 80 || capBefore.Mode.Rows != 24 {
		t.Fatalf("passive attach unexpectedly resized pane to %dx%d, want 80x24", capBefore.Mode.Cols, capBefore.Mode.Rows)
	}

	// Focusing the tab reclaims control and applies its viewport size.
	if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"focus","cols":120,"rows":40}`)); err != nil {
		t.Fatalf("write focus: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		capAfter, err := host.Capture(ctx, sessionbackend.Target{SessionID: ref.SessionID, PaneID: ref.PaneID}, sessionbackend.CaptureOpts{})
		if err != nil {
			t.Fatalf("Capture after focus: %v", err)
		}
		if capAfter.Mode.Cols == 120 && capAfter.Mode.Rows == 40 {
			return
		}
		time.Sleep(15 * time.Millisecond)
	}
	capAfter, _ := host.Capture(ctx, sessionbackend.Target{SessionID: ref.SessionID, PaneID: ref.PaneID}, sessionbackend.CaptureOpts{})
	t.Fatalf("pane did not resize on focus: got %dx%d, want 120x40", capAfter.Mode.Cols, capAfter.Mode.Rows)
}

func TestAppendSnapshotMouseMode(t *testing.T) {
	if got := string(appendSnapshotMouseMode([]byte("snap"), nil)); got != "snap" {
		t.Fatalf("nil mode changed snapshot: %q", got)
	}
	on := &sessionbackend.TerminalMode{AltScreen: true, MouseOn: true, MouseSGR: true}
	if got := string(appendSnapshotMouseMode([]byte("snap"), on)); got != "snap\x1b[?1000h\x1b[?1006h" {
		t.Fatalf("mouse on snapshot = %q", got)
	}
	off := &sessionbackend.TerminalMode{AltScreen: false, MouseOn: false, MouseSGR: false}
	if got := string(appendSnapshotMouseMode([]byte("snap"), off)); got != "snap\x1b[?1000l\x1b[?1006l" {
		t.Fatalf("mouse off snapshot = %q", got)
	}
}
