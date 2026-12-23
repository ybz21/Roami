package deviceactivity

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// Hub serves REST snapshots and lightweight SSE updates backed by the ledger file.
// File stat polling runs ONLY while at least one SSE client is connected.
type Hub struct {
	root string

	mu          sync.Mutex
	clients     map[chan []byte]struct{}
	stop        chan struct{}
	lastMod     time.Time
	lastPayload []byte
	hasExpiring bool
}

func NewHub(root string) *Hub {
	return &Hub{
		root:    root,
		clients: map[chan []byte]struct{}{},
	}
}

// SnapshotHandler handles GET /api/device-activity.
func (h *Hub) SnapshotHandler(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"data": ReadSnapshot(h.root)})
}

// EventsHandler handles GET /api/device-activity/events (SSE).
func (h *Hub) EventsHandler(c *gin.Context) {
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")

	ch := h.subscribe()
	defer h.unsubscribe(ch)

	// Send initial snapshot immediately.
	if b, err := json.Marshal(ReadSnapshot(h.root)); err == nil {
		_, _ = c.Writer.Write([]byte("event: snapshot\ndata: " + string(b) + "\n\n"))
		c.Writer.Flush()
	}

	heartbeat := time.NewTicker(25 * time.Second)
	defer heartbeat.Stop()

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case payload, ok := <-ch:
			if !ok {
				return
			}
			_, _ = c.Writer.Write([]byte("event: snapshot\ndata: " + string(payload) + "\n\n"))
			c.Writer.Flush()
		case <-heartbeat.C:
			_, _ = c.Writer.Write([]byte(": keepalive\n\n"))
			c.Writer.Flush()
		}
	}
}

func (h *Hub) subscribe() chan []byte {
	ch := make(chan []byte, 4)
	h.mu.Lock()
	h.clients[ch] = struct{}{}
	if len(h.clients) == 1 && h.stop == nil {
		h.stop = make(chan struct{})
		go h.watchLoop(h.stop)
	}
	h.mu.Unlock()
	return ch
}

func (h *Hub) unsubscribe(ch chan []byte) {
	h.mu.Lock()
	delete(h.clients, ch)
	if len(h.clients) == 0 && h.stop != nil {
		close(h.stop)
		h.stop = nil
	}
	h.mu.Unlock()
	close(ch)
}

func snapshotHasExpiring(snap Snapshot) bool {
	for _, r := range snap.Records {
		if r.InFlight || r.ConflictWith != nil {
			return true
		}
	}
	return false
}

func (h *Hub) watchLoop(stop <-chan struct{}) {
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()

	path := ledgerPath(h.root)
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			st, err := os.Stat(path)
			fileChanged := false
			if err == nil {
				mod := st.ModTime()
				h.mu.Lock()
				if !mod.Equal(h.lastMod) {
					h.lastMod = mod
					fileChanged = true
				}
				expiring := h.hasExpiring
				h.mu.Unlock()
				if !fileChanged && !expiring {
					continue
				}
			} else {
				continue
			}

			snap := ReadSnapshot(h.root)
			b, err := json.Marshal(snap)
			if err != nil {
				continue
			}
			h.mu.Lock()
			h.hasExpiring = snapshotHasExpiring(snap)
			if bytes.Equal(b, h.lastPayload) {
				h.mu.Unlock()
				continue
			}
			h.lastPayload = b
			for ch := range h.clients {
				select {
				case ch <- b:
				default:
				}
			}
			h.mu.Unlock()
		}
	}
}
