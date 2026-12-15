package pty

import (
	"bytes"
	"context"
	"encoding/hex"
	"fmt"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/host"
)

func TestNativeWebSocketScroll(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix terminal tools")
	}
	for _, tc := range []struct {
		name, mode, input, probe string
	}{
		{name: "normal screen keeps scroll in browser", input: "!", probe: "!"},
		{name: "alternate screen uses page keys", mode: `\033[?1049h`, input: "\x1b[6~"},
		{name: "mouse tracking receives wheel bytes", mode: `\033[?1049h\033[?1000h\033[?1006h`, input: "\x1b[<65;40;12M"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
			t.Cleanup(func() { host.Shutdown(context.Background()) })

			const script = `stty raw -echo || exit
printf '%bSCROLL_READY\r\n' "$1"
input=$(dd bs=1 count="$2" 2>/dev/null | od -An -v -tx1 | tr -d ' \n')
printf 'SCROLL_INPUT:%s\r\n' "$input"
exec sleep 15`
			ref, err := host.Create(ctx, sessionbackend.CreateSpec{
				Exe: "/bin/sh", Args: []string{"-c", script, "scroll-test", tc.mode, strconv.Itoa(len(tc.input))},
				Cols: 80, Rows: 24,
			})
			if err != nil {
				t.Fatal(err)
			}

			router := gin.New()
			router.GET("/term/:name", HandlerWithNative(host))
			server := httptest.NewServer(router)
			defer server.Close()
			url := "ws" + strings.TrimPrefix(server.URL, "http") +
				"/term/" + ref.SessionID + "?pane=" + ref.PaneID + "&cols=80&rows=24"
			conn, _, err := websocket.DefaultDialer.DialContext(ctx, url, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Close()
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))

			readUntil := func(marker []byte) []byte {
				t.Helper()
				var output bytes.Buffer
				for !bytes.Contains(output.Bytes(), marker) {
					kind, data, err := conn.ReadMessage()
					if err != nil {
						t.Fatalf("waiting for %q: %v; output=%q", marker, err, output.String())
					}
					if kind == websocket.BinaryMessage {
						output.Write(data)
					}
				}
				return output.Bytes()
			}
			readUntil([]byte("SCROLL_READY"))
			if err := conn.WriteMessage(websocket.TextMessage, []byte(`{"type":"scroll","dir":"down","lines":1}`)); err != nil {
				t.Fatal(err)
			}
			if tc.probe != "" {
				if err := conn.WriteMessage(websocket.BinaryMessage, []byte(tc.probe)); err != nil {
					t.Fatal(err)
				}
			}
			want := fmt.Sprintf("SCROLL_INPUT:%s", hex.EncodeToString([]byte(tc.input)))
			readUntil([]byte(want))
		})
	}
}

func TestPageTurnLimitsTouchBurst(t *testing.T) {
	var ws wheelState
	now := time.Now()
	if !ws.pageTurn("up", now) || ws.pageTurn("up", now.Add(100*time.Millisecond)) {
		t.Fatal("同向滑动应在短时间内只翻一页")
	}
	if !ws.pageTurn("down", now.Add(100*time.Millisecond)) || !ws.pageTurn("down", now.Add(350*time.Millisecond)) {
		t.Fatal("反向滑动及间隔后的滑动应立即响应")
	}
}
