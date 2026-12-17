package swarmapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/swarm"
)

const defaultSSEHeartbeat = 20 * time.Second

func (h *handler) streamEvents(c *gin.Context) {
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

	// Flush an initial comment frame so clients complete the fetch handshake immediately.
	if _, err := fmt.Fprint(c.Writer, ": connected\n\n"); err != nil {
		return
	}
	flusher.Flush()

	heartbeat := time.NewTicker(h.heartbeat)
	defer heartbeat.Stop()

	ctx := c.Request.Context()
	for {
		select {
		case <-ctx.Done():
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(c.Writer, ": heartbeat\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case ev, open := <-ch:
			if !open {
				return
			}
			if ev.Type == swarm.EventResyncRequired {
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
			if err := writeSSEEvent(c.Writer, ev); err != nil {
				return
			}
			flusher.Flush()
		}
	}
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
