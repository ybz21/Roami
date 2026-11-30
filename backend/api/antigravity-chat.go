package api

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agentstartup"
	"github.com/ybz21/Roami/internal/sessionbackend"
)

type antigravityPane struct {
	identity, id string
	pid          int
}

func activeAntigravityPanes(panes []sessionPane) map[string]antigravityPane {
	active := map[string]antigravityPane{}
	for _, pane := range panes {
		if !pane.active || pane.identity == "" || pane.pid <= 0 {
			continue
		}
		if _, seen := active[pane.session]; seen {
			active[pane.session] = antigravityPane{}
			continue
		}
		active[pane.session] = antigravityPane{pane.identity, pane.id, pane.pid}
	}
	return active
}

func (a *API) currentAntigravityPane(ctx context.Context, name string) antigravityPane {
	if state, ok := a.nativeSession(ctx, name); ok {
		if state.Status != sessionbackend.StatusAlive || state.HostInstanceID == "" || state.ActivePaneID == "" {
			return antigravityPane{}
		}
		return antigravityPane{nativeSessionIdentity(state.HostInstanceID, state.SessionID), state.ActivePaneID, state.PID}
	}
	out, err := a.TT.RunCtx(ctx, "list-panes", "-t", "="+name+":", "-F", sessionPaneFormat)
	if err != nil {
		return antigravityPane{}
	}
	return activeAntigravityPanes(parseSessionPanes(string(out)))[name]
}

func (a *API) paneAntigravityConversation(pane antigravityPane) (agentstartup.AntigravityConversation, bool) {
	if a.Lifecycle == nil {
		return agentstartup.AntigravityConversation{}, false
	}
	return agentstartup.FindAntigravityConversation(a.Lifecycle.LockDir, pane.pid)
}

func antigravityMessage(line transcriptLine) (cMsg, bool) {
	var step struct {
		Type    string `json:"type"`
		Status  string `json:"status"`
		Content string `json:"content"`
		Created string `json:"created_at"`
	}
	if json.Unmarshal(line.Text, &step) != nil || step.Status != "DONE" || step.Content == "" {
		return cMsg{}, false
	}
	role := ""
	switch step.Type {
	case "USER_INPUT":
		role = "user"
		if body, ok := strings.CutPrefix(step.Content, "<USER_REQUEST>\n"); ok {
			if end := strings.LastIndex(body, "\n</USER_REQUEST>"); end >= 0 {
				step.Content = body[:end]
			}
		}
	case "PLANNER_RESPONSE":
		role = "assistant"
	default:
		return cMsg{}, false
	}
	return cMsg{at: line.At, Role: role, Ts: step.Created, ID: strconv.FormatInt(line.At, 10),
		Blocks: []cBlock{{Kind: "text", Text: clip(step.Content)}}}, true
}

func (a *API) AntigravityTranscript(c *gin.Context) {
	ctx := c.Request.Context()
	name := a.sessionTarget(c)
	empty := func() {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": "", "replace": true}})
	}
	pane := a.currentAntigravityPane(ctx, name)
	binding, ok := a.paneAntigravityConversation(pane)
	if !ok || binding.ID == "" || c.Query("binding") != binding.Process {
		empty()
		return
	}
	f, err := agentstartup.OpenAntigravityTranscript(binding)
	if err != nil {
		empty()
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		empty()
		return
	}
	// Agy rewrites its JSONL projection. Tie byte cursors to one version of
	// that projection and one active-stream generation.
	file := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s:%d:%s:%d:%d:%d:%d",
		binding.Process, binding.Generation, binding.ID, f.Device, f.Inode, info.ModTime().UnixNano(), info.Size())))
	offset, _ := strconv.ParseInt(c.Query("offset"), 10, 64)
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	if before > 0 && (before > info.Size() || c.Query("file") != file) {
		empty()
		return
	}
	messages := []cMsg{}
	next, earlier := int64(0), int64(0)
	if before == 0 && offset > 0 && offset <= info.Size() && c.Query("file") == file {
		next = offset
	} else {
		limit := tailLimit(c, 0)
		lines, more, err := antigravityPage(f.ReadAt, info.Size(), before, limit)
		if err != nil {
			empty()
			return
		}
		window := newTranscriptWindow(limit)
		for _, line := range lines {
			if msg, ok := antigravityMessage(line); ok {
				window.add(msg)
			}
		}
		window.dropped = window.dropped || more
		var truncated bool
		messages, truncated = window.out()
		next = lastComplete(lines, 0)
		if truncated {
			earlier = transcriptBefore(messages, lines)
		}
	}
	currentPane := a.currentAntigravityPane(ctx, name)
	current, live := a.paneAntigravityConversation(currentPane)
	if currentPane != pane || !live || current != binding {
		empty()
		return
	}
	latest, err := agentstartup.OpenAntigravityTranscript(binding)
	if err != nil {
		empty()
		return
	}
	latestInfo, statErr := latest.Stat()
	_ = latest.Close()
	if statErr != nil || latest.Device != f.Device || latest.Inode != f.Inode ||
		latestInfo.Size() != info.Size() || latestInfo.ModTime() != info.ModTime() {
		empty()
		return
	}
	data := gin.H{"messages": messages, "nextOffset": next, "file": file}
	if before > 0 || offset == 0 || c.Query("file") != file {
		data["replace"] = true
		data["truncated"] = earlier > 0
		data["before"] = earlier
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func antigravityPage(readAt func([]byte, int64) (int, error), size, before int64, limit int) ([]transcriptLine, bool, error) {
	if before > 0 {
		size = before
	}
	start := max(int64(0), size-2*tailChunkSize)
	data := make([]byte, size-start)
	if _, err := readAt(data, start); err != nil {
		return nil, false, err
	}
	if start > 0 {
		first := bytes.IndexByte(data, '\n')
		if first == -1 {
			return []transcriptLine{{At: start}}, true, nil
		}
		data, start = data[first+1:], start+int64(first)+1
	}
	lines := splitLines(data, start)
	more := start > 0
	if len(lines) > limit*tailLineFactor {
		lines = lines[len(lines)-limit*tailLineFactor:]
		more = true
	}
	return lines, more, nil
}
