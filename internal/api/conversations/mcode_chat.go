package conversations

import (
	"encoding/json"
	"net/http"
	"path/filepath"
	"regexp"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/agent/mcode"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

var mcodeManagedSessionName = regexp.MustCompile(`^exec-[0-9a-f]{24}$`)

func mcodeConversation(observed sessionbackend.SessionState, pid int) (string, mcode.Session) {
	if observed.Status != sessionbackend.StatusAlive || !filepath.IsAbs(observed.Cwd) {
		return "", mcode.Session{}
	}
	dir := processDirectory(pid)
	if dir == "" {
		return "", mcode.Session{}
	}
	rt := runtime.NewReadOnly()
	binding, managed, err := agentlifecycle.SessionTranscriptBinding(rt.DataDir, observed, "mcode")
	if err != nil && managed {
		return "", mcode.Session{}
	}
	home, id := binding.ProviderHome, binding.ProviderID
	if !managed {
		if mcodeManagedSessionName.MatchString(observed.SessionID) {
			return "", mcode.Session{}
		}
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		if row, ok := meta.Get(observed.SessionID); ok && row.CreatedBy == "agent-execution" {
			return "", mcode.Session{}
		}
	}
	if managed {
		if home == "" || !mcode.ValidConversationID(id) || !mcode.LiveStore(pid, home) {
			return "", mcode.Session{}
		}
	} else {
		home, id = mcode.Discover(pid, dir, processStart(pid))
	}
	if home == "" || id == "" {
		return "", mcode.Session{}
	}
	session, err := mcode.Lookup(home, id)
	if err != nil || session.Directory != dir {
		return "", mcode.Session{}
	}
	return home, session
}

func (a *Handler) MCodeTranscript(c *gin.Context) {
	name := a.Sessions.SessionTarget(c)
	ctx := c.Request.Context()
	data := gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": ""}
	defer func() { c.JSON(http.StatusOK, gin.H{"data": data}) }()
	observed, ok := a.Sessions.NativeSession(ctx, name)
	if !ok {
		return
	}
	_, pid, _ := a.paneToolProc(ctx, name, func(pid int) bool { return mcode.MatchesProcess(mcode.ProcessArgv(pid)) }, nil)
	if pid == 0 {
		return
	}
	start := processStart(pid)
	home, session := mcodeConversation(observed, pid)
	if session.ID == "" || start.IsZero() {
		return
	}
	offset, _ := strconv.ParseInt(c.Query("offset"), 10, 64)
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	if file := c.Query("file"); file != "" && file != session.ID {
		if before > 0 {
			return
		}
		offset, before = 0, 0
		data["replace"] = true
	}
	if offset < 0 || before < 0 {
		return
	}
	// The last row is repeated so a streaming display message can be updated.
	limit := tailLimit(c, int(offset))
	if limit == 0 {
		limit = 200
	}
	rows, more, err := mcode.Display(home, session.ID, offset, before, limit)
	latest, alive := a.Sessions.NativeSession(ctx, name)
	if err != nil || !alive || !sameMCodePane(observed, latest) || !processStart(pid).Equal(start) {
		return
	}
	out := make([]cMsg, 0, len(rows))
	next := offset
	for _, row := range rows {
		next = max(next, row.Row)
		if message, ok := mcodeMessage(row); ok {
			out = append(out, message)
		}
	}
	if len(rows) != 0 {
		data["before"] = rows[0].Row
	}
	data["messages"], data["nextOffset"], data["file"] = out, next, session.ID
	data["pending"] = session.Status == "running" || session.Status == "busy"
	if offset == 0 {
		data["truncated"] = more
	}
}

func sameMCodePane(a, b sessionbackend.SessionState) bool {
	return a.Status == sessionbackend.StatusAlive && b.Status == a.Status && a.PID == b.PID &&
		a.ActivePaneID != "" && a.ActivePaneID == b.ActivePaneID && a.HostInstanceID == b.HostInstanceID &&
		a.SessionID == b.SessionID && a.CreatedAt.Equal(b.CreatedAt)
}

func mcodeMessage(row mcode.DisplayMessage) (cMsg, bool) {
	var wire struct {
		Text   string `json:"msg_content"`
		Reason string `json:"finish_reason"`
	}
	if row.Role != "user" && row.Role != "assistant" || row.ID == "" || row.Time <= 0 ||
		json.Unmarshal(row.Data, &wire) != nil || wire.Text == "" {
		return cMsg{}, false
	}
	return cMsg{Role: row.Role, ID: row.ID, Ts: time.UnixMilli(row.Time).UTC().Format(time.RFC3339Nano),
		Blocks: []cBlock{{Kind: "text", Text: clip(wire.Text)}}, Final: wire.Reason == "stop"}, true
}
