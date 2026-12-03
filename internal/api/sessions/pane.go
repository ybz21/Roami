// Structured pane and window operations for the native terminal host.
package sessions

import (
	"context"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/terminal/pty"
)

var nativePaneIDPattern = regexp.MustCompile(`^p-\d+$`)

type paneInfo struct {
	PaneID        string `json:"paneId"`
	Left          int    `json:"left"`
	Top           int    `json:"top"`
	Width         int    `json:"width"`
	Height        int    `json:"height"`
	Cwd           string `json:"cwd"`
	Cmd           string `json:"cmd"`
	PanesInWindow int    `json:"panesInWindow"`
}

type windowSummary struct {
	ID           string                     `json:"id"`
	Index        int                        `json:"index"`
	Name         string                     `json:"name"`
	Active       bool                       `json:"active"`
	Panes        int                        `json:"panes"`
	ActivePaneID string                     `json:"activePaneId,omitempty"`
	Version      int64                      `json:"version,omitempty"`
	Layout       *sessionbackend.LayoutNode `json:"layout,omitempty"`
}

type sessionWindowsReply struct {
	Backend        string          `json:"backend"`
	ActiveWindowID string          `json:"activeWindowId"`
	ActivePaneID   string          `json:"activePaneId"`
	PanesInWindow  int             `json:"panesInWindow"`
	Windows        []windowSummary `json:"windows"`
}

func nativeActiveWindow(st sessionbackend.SessionState) *sessionbackend.Window {
	for i := range st.Windows {
		if st.Windows[i].ID == st.ActiveWindowID {
			return &st.Windows[i]
		}
	}
	if len(st.Windows) > 0 {
		return &st.Windows[0]
	}
	return nil
}

func buildNativeWindowsReply(st sessionbackend.SessionState) sessionWindowsReply {
	reply := sessionWindowsReply{
		Backend:        string(sessionbackend.BackendNative),
		ActiveWindowID: st.ActiveWindowID,
		ActivePaneID:   st.ActivePaneID,
		Windows:        make([]windowSummary, 0, len(st.Windows)),
	}
	for i, w := range st.Windows {
		panes := 1
		if w.Layout != nil {
			panes = len(w.Layout.PaneIDs())
		}
		active := w.ID == st.ActiveWindowID
		if active {
			reply.PanesInWindow = panes
		}
		name := w.Name
		if name == "" {
			name = w.ID
		}
		reply.Windows = append(reply.Windows, windowSummary{
			ID:           w.ID,
			Index:        i + 1,
			Name:         name,
			Active:       active,
			Panes:        panes,
			ActivePaneID: w.ActivePaneID,
			Version:      w.Version,
			Layout:       w.Layout.Clone(),
		})
	}
	return reply
}

// ActivePane GET /sessions/:name/panes/active —— 当前活动 pane 的几何 + cwd + 前台进程。
func (a *Handler) ActivePane(c *gin.Context) {
	rawName := c.Param("name")
	if st, ok := a.NativeSession(c.Request.Context(), rawName); ok {
		win := nativeActiveWindow(st)
		activePaneID := ""
		if win != nil {
			activePaneID = win.ActivePaneID
		}
		if activePaneID == "" {
			activePaneID = st.ActivePaneID
		}
		if win == nil || activePaneID == "" {
			c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "PANE_NOT_FOUND"}})
			return
		}
		panesInWin := 1
		if win.Layout != nil {
			panesInWin = len(win.Layout.PaneIDs())
		}
		cols, _ := strconv.Atoi(c.Query("cols"))
		rows, _ := strconv.Atoi(c.Query("rows"))
		if cols <= 0 {
			cols = 80
		}
		if rows <= 0 {
			rows = 24
		}
		// Match nativeattach status bar reservation (bottom 1 row when rows >= 6).
		contentRows := rows
		if rows >= 6 {
			contentRows = rows - 1
		}
		left, top, width, height := 0, 0, cols, contentRows
		layout := sessionbackend.ComputeCellLayout(win.Layout, cols, contentRows)
		for _, r := range layout.Panes {
			if r.PaneID == activePaneID {
				left, top, width, height = r.X, r.Y, r.W, r.H
				break
			}
		}
		c.JSON(http.StatusOK, gin.H{"data": paneInfo{
			PaneID:        activePaneID,
			Left:          left,
			Top:           top,
			Width:         width,
			Height:        height,
			Cwd:           st.Cwd,
			Cmd:           "shell",
			PanesInWindow: panesInWin,
		}})
		return
	}

	c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
}

// ClosePane POST /sessions/:name/panes/:paneId/close —— 结构化关闭指定 pane。
func (a *Handler) ClosePane(c *gin.Context) {
	paneID := c.Param("paneId")
	if !nativePaneIDPattern.MatchString(paneID) {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_PANE_ID"}})
		return
	}
	st, ok := a.NativeSession(c.Request.Context(), c.Param("name"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	lb, ok := a.NativeBackend.(sessionbackend.LayoutBackend)
	if !ok {
		c.JSON(http.StatusNotImplemented, gin.H{"error": gin.H{"code": "UNSUPPORTED"}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()
	if _, err := lb.ClosePane(ctx, st.SessionID, paneID); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "KILL_PANE_FAILED", "message": err.Error()}})
		return
	}
	nextPane := ""
	resp := gin.H{"closed": paneID}
	if updated, ok := a.NativeSession(c.Request.Context(), st.SessionID); ok {
		nextPane = updated.ActivePaneID
		resp["layout"] = buildNativeWindowsReply(updated)
	}
	pty.NotifyNativeLayout(st.SessionID, nextPane)
	c.JSON(http.StatusOK, gin.H{"data": resp})
}

// SessionWindows returns windows and active pane information for a native session.
func (a *Handler) SessionWindows(c *gin.Context) {
	st, ok := a.NativeSession(c.Request.Context(), c.Param("name"))
	if !ok {
		c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"data": buildNativeWindowsReply(st)})
}

// SessionTerminalAction applies a layout operation to a native session.
func (a *Handler) SessionTerminalAction(c *gin.Context) {
	rawName := c.Param("name")
	var req struct {
		Action          string  `json:"action"`
		Direction       string  `json:"direction"`
		WindowID        string  `json:"windowId"`
		PaneID          string  `json:"paneId"`
		NodeID          string  `json:"nodeId"`
		Ratio           float64 `json:"ratio"`
		ExpectedVersion int64   `json:"expectedVersion"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Action) == "" {
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "action required"}})
		return
	}

	if st, ok := a.NativeSession(c.Request.Context(), rawName); ok {
		a.runNativeTerminalAction(c, st.SessionID, st, req.Action, req.Direction, req.WindowID, req.PaneID, req.NodeID, req.Ratio, req.ExpectedVersion)
		return
	}
	c.JSON(http.StatusNotFound, gin.H{"error": gin.H{"code": "SESSION_NOT_FOUND"}})
}

func (a *Handler) runNativeTerminalAction(c *gin.Context, name string, st sessionbackend.SessionState, action, direction, windowID, paneID, nodeID string, ratio float64, expectedVersion int64) {
	lb, ok := a.NativeBackend.(sessionbackend.LayoutBackend)
	if !ok {
		c.JSON(http.StatusNotImplemented, gin.H{"error": gin.H{"code": "UNSUPPORTED"}})
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 5*time.Second)
	defer cancel()

	targetPane := paneID
	if targetPane == "" {
		targetPane = st.ActivePaneID
	}
	win := nativeActiveWindow(st)

	var err error
	switch action {
	case "split-right":
		_, _, err = lb.SplitPane(ctx, name, targetPane, sessionbackend.SplitSpec{Dir: sessionbackend.SplitHorizontal, LoginShell: true})
	case "split-down":
		_, _, err = lb.SplitPane(ctx, name, targetPane, sessionbackend.SplitSpec{Dir: sessionbackend.SplitVertical, LoginShell: true})
	case "next-pane":
		if win != nil && win.Layout != nil {
			panes := win.Layout.PaneIDs()
			if len(panes) > 1 {
				next := panes[0]
				for i, pid := range panes {
					if pid == targetPane {
						next = panes[(i+1)%len(panes)]
						break
					}
				}
				_, err = lb.FocusPane(ctx, name, win.ID, next)
			}
		}
	case "focus-pane":
		if direction == "" && paneID != "" {
			targetWin := windowID
			if targetWin == "" && win != nil {
				targetWin = win.ID
			}
			_, err = lb.FocusPane(ctx, name, targetWin, paneID)
			break
		}
		var dir sessionbackend.FocusDir
		switch direction {
		case "up":
			dir = sessionbackend.FocusUp
		case "down":
			dir = sessionbackend.FocusDown
		case "left":
			dir = sessionbackend.FocusLeft
		case "right":
			dir = sessionbackend.FocusRight
		default:
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_DIRECTION"}})
			return
		}
		if win != nil {
			if nb, found := win.FindNeighbor(targetPane, dir); found {
				_, err = lb.FocusPane(ctx, name, win.ID, nb)
			}
		}
	case "resize-split":
		targetWin := windowID
		if targetWin == "" && win != nil {
			targetWin = win.ID
		}
		if targetWin == "" || nodeID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "BAD_REQUEST", "message": "windowId and nodeId required"}})
			return
		}
		_, err = lb.ResizeSplit(ctx, name, targetWin, nodeID, ratio, expectedVersion)
	case "new-window":
		_, err = lb.NewWindow(ctx, name, sessionbackend.WindowSpec{LoginShell: true})
	case "next-window", "prev-window":
		if len(st.Windows) > 1 {
			cur := 0
			for i, w := range st.Windows {
				if w.ID == st.ActiveWindowID {
					cur = i
					break
				}
			}
			delta := 1
			if action == "prev-window" {
				delta = -1
			}
			next := st.Windows[(cur+delta+len(st.Windows))%len(st.Windows)]
			err = lb.SelectWindow(ctx, name, next.ID)
		}
	case "select-window":
		if windowID == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "WINDOW_ID_REQUIRED"}})
			return
		}
		err = lb.SelectWindow(ctx, name, windowID)
	case "close-window":
		targetWin := windowID
		if targetWin == "" {
			targetWin = st.ActiveWindowID
		}
		err = lb.CloseWindow(ctx, name, targetWin)
	default:
		c.JSON(http.StatusBadRequest, gin.H{"error": gin.H{"code": "UNKNOWN_ACTION", "message": action}})
		return
	}
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "ACTION_FAILED", "message": err.Error()}})
		return
	}
	if updated, ok := a.NativeSession(c.Request.Context(), name); ok {
		pty.NotifyNativeLayout(name, updated.ActivePaneID)
		c.JSON(http.StatusOK, gin.H{"data": buildNativeWindowsReply(updated)})
		return
	}
	pty.NotifyNativeLayout(name, "")
	c.JSON(http.StatusOK, gin.H{"data": gin.H{"ok": true}})
}
