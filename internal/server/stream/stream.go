// Package stream 提供实时通道：
//
//	Status — SSE，定期推送 tasks + sessions 快照（前端免轮询）
//	Logs   — WebSocket，tail -f 指定会话日志
package stream

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/ybz21/Roami/internal/terminal/log"
)

type Hub struct {
	logsDir string
}

func New(logsDir string) *Hub { return &Hub{logsDir: logsDir} }

var upgrader = websocket.Upgrader{
	CheckOrigin: func(r *http.Request) bool {
		origin := r.Header.Get("Origin")
		if origin == "" {
			return true
		}
		i := strings.Index(origin, "://")
		return i >= 0 && origin[i+3:] == r.Host
	},
}

func writeSSE(c *gin.Context, event, data string) {
	if event != "" {
		io.WriteString(c.Writer, "event: "+event+"\n")
	}
	// 多行数据按 SSE 规范拆成多条 data: 行，客户端会以 \n 重新拼接
	for _, line := range strings.Split(data, "\n") {
		io.WriteString(c.Writer, "data: "+line+"\n")
	}
	io.WriteString(c.Writer, "\n")
}

func Status(listSessions func(context.Context) ([]byte, error)) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Header("Cache-Control", "no-cache")
		c.Header("Connection", "keep-alive")
		flusher, ok := c.Writer.(http.Flusher)
		if !ok {
			c.Status(http.StatusInternalServerError)
			return
		}

		ctx := c.Request.Context()
		send := func() {
			sessions, err := listSessions(ctx)
			if err != nil {
				return
			}
			payload, err := json.Marshal(map[string]any{
				"tasks":    []struct{}{},
				"sessions": json.RawMessage(sessions),
			})
			if err != nil {
				return
			}
			writeSSE(c, "status", string(payload))
			flusher.Flush()
		}

		send()
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				send()
			}
		}
	}
}

// LogTail returns a bounded snapshot of the latest persisted output.
func (h *Hub) LogTail(c *gin.Context) {
	name := c.Param("name")
	if name == "" || strings.ContainsAny(name, "/\\:\x00") {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_SESSION_NAME"}})
		return
	}
	lines, err := strconv.Atoi(c.DefaultQuery("lines", "200"))
	if err != nil || lines < 1 {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "INVALID_LINE_COUNT"}})
		return
	}
	data, err := terminallog.Tail(filepath.Join(h.logsDir, name+".log"), lines)
	if os.IsNotExist(err) {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_LOG_NOT_FOUND"}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "SESSION_LOG_UNAVAILABLE"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": string(data)})
}

// Logs WebSocket：tail -f 指定会话日志
func (h *Hub) Logs(c *gin.Context) {
	name := c.Param("name")
	conn, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()

	path := filepath.Join(h.logsDir, name+".log")
	f, err := terminallog.OpenSegment(path)
	if err != nil {
		conn.WriteMessage(websocket.TextMessage, []byte("[无日志: "+name+"]"))
		return
	}
	defer func() { _ = f.Close() }()
	opened, err := f.Stat()
	if err != nil {
		return
	}

	// 读取端用于探测客户端断开
	closed := make(chan struct{})
	go func() {
		for {
			if _, _, e := conn.ReadMessage(); e != nil {
				close(closed)
				return
			}
		}
	}()

	reader := bufio.NewReader(f)
	for {
		select {
		case <-closed:
			return
		default:
		}
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			if conn.WriteMessage(websocket.TextMessage, []byte(line)) != nil {
				return
			}
		}
		if err == io.EOF {
			current, err := os.Stat(path)
			if err != nil && !os.IsNotExist(err) {
				return
			}
			if current == nil || !os.SameFile(opened, current) {
				offset, err := f.Seek(0, io.SeekCurrent)
				if err != nil {
					return
				}
				if st, err := f.Stat(); err == nil && st.Size() > offset {
					continue
				}
				next, err := terminallog.OpenSegment(path)
				if err != nil {
					return
				}
				_ = f.Close()
				f = next
				opened, err = f.Stat()
				if err != nil {
					return
				}
				reader.Reset(f)
				continue
			}
			time.Sleep(400 * time.Millisecond)
		} else if err != nil {
			return
		}
	}
}
