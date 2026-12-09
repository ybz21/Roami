// Package pty connects WebSocket clients to native terminal streams.
package pty

import (
	"net/http"
	"strings"
	"sync"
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

var (
	allowedOriginsMu sync.RWMutex
	allowedOrigins   []string
)

// SetAllowedOrigins configures extra browser origins allowed for remote SDK WebSocket upgrades.
func SetAllowedOrigins(origins []string) {
	cleaned := make([]string, 0, len(origins))
	for _, o := range origins {
		o = strings.TrimRight(strings.TrimSpace(o), "/")
		if o != "" {
			cleaned = append(cleaned, o)
		}
	}
	allowedOriginsMu.Lock()
	allowedOrigins = cleaned
	allowedOriginsMu.Unlock()
}

func originAllowed(origin string) bool {
	origin = strings.TrimRight(strings.TrimSpace(origin), "/")
	allowedOriginsMu.RLock()
	list := allowedOrigins
	allowedOriginsMu.RUnlock()
	for _, entry := range list {
		if entry == "*" || strings.EqualFold(entry, origin) {
			return true
		}
	}
	return false
}

var upgrader = websocket.Upgrader{
	ReadBufferSize:  4096,
	WriteBufferSize: 4096,
	Subprotocols:    []string{"roami-term"},
	// 同源校验或命中 SDK 配置的远程来源白名单
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true // 非浏览器客户端
		}
		if originAllowed(origin) {
			return true
		}
		i := strings.Index(origin, "://")
		if i < 0 {
			return false
		}
		return origin[i+3:] == r.Host
	},
}

const (
	closeSessionGone   = 4404
	closeSessionExited = 4405
)
