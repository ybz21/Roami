// Package pty connects WebSocket clients to native terminal streams.
package pty

import (
	"net/http"
	"strings"
	"time"

	"github.com/gorilla/websocket"
)

const (
	minCols = 20
	minRows = 6
)

// SanitizeSessionName preserves the canonical session name used by terminal routes.
func SanitizeSessionName(name string) string {
	return strings.NewReplacer(".", "_", ":", "_").Replace(name)
}

const maxWheelNotches = 10

type wheelState struct {
	pageAt  time.Time
	pageDir string
}

func (ws *wheelState) pageTurn(dir string, now time.Time) bool {
	if dir != "up" && dir != "down" {
		return false
	}
	if dir == ws.pageDir && now.Sub(ws.pageAt) < 250*time.Millisecond {
		return false
	}
	ws.pageAt, ws.pageDir = now, dir
	return true
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	// 同源校验：Origin 的 host 必须等于请求 Host（配合 SameSite Cookie 防跨站劫持）
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true // 非浏览器客户端
		}
		i := strings.Index(origin, "://")
		if i < 0 {
			return false
		}
		return origin[i+3:] == r.Host
	},
}

// A confirmed missing session cannot be reattached by retrying.
const closeSessionGone = 4404
