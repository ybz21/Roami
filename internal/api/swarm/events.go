package swarmapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/swarm"
)

const (
	defaultSSEHeartbeat = 20 * time.Second
	sseWriteTimeout     = 10 * time.Second
)

func (h *handler) streamEvents(c *gin.Context) {
	if h.lifecycle.Err() != nil || !h.streams.Acquire() {
		writeError(c, http.StatusServiceUnavailable, "SWARM_UNAVAILABLE", "Swarm service is shutting down")
		return
	}
	defer h.streams.Release()

	swarmID := c.Param("id")
	if _, err := h.svc.GetSwarmSnapshot(c.Request.Context(), swarmID); err != nil {
		writeServiceError(c, err)
		return
	}

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		writeError(c, http.StatusInternalServerError, "SSE_UNSUPPORTED", "streaming is unsupported")
		return
	}

	ch, unsubscribe := h.svc.Subscribe(swarmID)
	defer unsubscribe()

	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-store")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	rc := http.NewResponseController(c.Writer)

	// Flush an initial comment frame so clients complete the fetch handshake immediately.
	if err := writeSSEComment(c.Writer, rc, flusher, ": connected\n\n"); err != nil {
		return
	}

	heartbeat := time.NewTicker(h.heartbeat)
	defer heartbeat.Stop()

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-h.lifecycle.Done():
			return
		case <-heartbeat.C:
			if err := writeSSEComment(c.Writer, rc, flusher, ": heartbeat\n\n"); err != nil {
				return
			}
		case ev, open := <-ch:
			if !open {
				return
			}
			if ev.Type == swarm.EventResyncRequired {
				if ctx.Err() != nil || h.lifecycle.Err() != nil {
					return
				}
				if snap, err := h.svc.GetSwarmSnapshot(ctx, swarmID); err == nil {
					ev = swarm.Event{
						Type:      "snapshot",
						SwarmID:   swarmID,
						Seq:       ev.Seq,
						CreatedMS: ev.CreatedMS,
						Payload:   snap,
					}
				}
			}
			_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
			if err := writeSSEEvent(c.Writer, ev); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

func writeSSEComment(w http.ResponseWriter, rc *http.ResponseController, flusher http.Flusher, comment string) error {
	_ = rc.SetWriteDeadline(time.Now().Add(sseWriteTimeout))
	if _, err := fmt.Fprint(w, comment); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

func writeSSEEvent(w http.ResponseWriter, ev swarm.Event) error {
	raw, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	if ev.Seq > 0 {
		if _, err := fmt.Fprintf(w, "id: %d\n", ev.Seq); err != nil {
			return err
		}
	}
	if ev.Type != "" {
		if _, err := fmt.Fprintf(w, "event: %s\n", ev.Type); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", raw)
	return err
}
