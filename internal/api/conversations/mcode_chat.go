package conversations

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/agent/mcode"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

var mcodeManagedSessionName = regexp.MustCompile(`^exec-[0-9a-f]{24}$`)

type mcodeConversationBinding struct {
	Home    string
	Session mcode.Session
	Token   string
	Process mcode.PaneProcessProof
}

func mcodeConversation(observed sessionbackend.SessionState, pid int) (mcodeConversationBinding, bool) {
	var result mcodeConversationBinding
	if observed.Status != sessionbackend.StatusAlive || !filepath.IsAbs(observed.Cwd) || !mcode.InteractiveProcess(pid) {
		return result, false
	}
	pane, ok := observed.ProcessForPane(observed.ActivePaneID)
	rootToken, native := strings.CutPrefix(pane.ProcessID, "linux:"+strconv.Itoa(pane.PID)+":")
	if !ok || !native || !mcode.WithinPane(pid, pane.PID, rootToken) {
		return result, false
	}
	result.Token = mcode.StartToken(pid)
	dir := processDirectory(pid)
	if result.Token == "" || dir == "" {
		return result, false
	}
	rt := runtime.NewReadOnly()
	binding, managed, err := agentlifecycle.SessionTranscriptBinding(rt.DataDir, observed, "mcode")
	if err != nil {
		return result, false
	}
	home, id := binding.ProviderHome, binding.ProviderID
	if managed {
		result.Process = binding.MCodeProcess
		if !result.Process.Matches(pid, home) {
			return result, false
		}
	} else {
		if mcodeManagedSessionName.MatchString(observed.SessionID) {
			return result, false
		}
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		if row, ok := meta.Get(observed.SessionID); ok && row.CreatedBy == "agent-execution" {
			return result, false
		}
		home, id = mcode.Discover(pid, dir, processStart(pid))
	}
	if home == "" || id == "" {
		return result, false
	}
	session, err := mcode.Lookup(home, id)
	if err != nil || session.Directory != dir || mcode.StartToken(pid) != result.Token ||
		!mcode.WithinPane(pid, pane.PID, rootToken) || !mcode.InteractiveProcess(pid) {
		return result, false
	}
	result.Home, result.Session = home, session
	return result, true
}

func sameMCodeConversation(a, b mcodeConversationBinding) bool {
	return a.Home == b.Home && a.Session.ID == b.Session.ID && a.Session.Directory == b.Session.Directory &&
		a.Token == b.Token && reflect.DeepEqual(a.Process, b.Process)
}

func recheckMCodeConversation(before mcodeConversationBinding, observed, latest sessionbackend.SessionState, pid int) bool {
	if !sameMCodePane(observed, latest) {
		return false
	}
	current, ok := mcodeConversation(latest, pid)
	return ok && sameMCodeConversation(before, current)
}

func (a *Handler) mcodePaneConversation(ctx context.Context, name string) (sessionbackend.SessionState, int, mcodeConversationBinding, bool) {
	observed, ok := a.Sessions.NativeSession(ctx, name)
	if !ok {
		return observed, 0, mcodeConversationBinding{}, false
	}
	_, pid, _ := a.paneToolProc(ctx, name, mcode.InteractiveProcess, nil)
	conversation, ok := mcodeConversation(observed, pid)
	return observed, pid, conversation, ok
}

func (a *Handler) mcodeChatCapability(ctx context.Context, name string) string {
	observed, pid, conversation, ok := a.mcodePaneConversation(ctx, name)
	if !ok {
		return ""
	}
	latest, ok := a.Sessions.NativeSession(ctx, name)
	if !ok || !recheckMCodeConversation(conversation, observed, latest, pid) {
		return ""
	}
	return strconv.Itoa(pid) + ":" + conversation.Token + ":" + conversation.Session.ID
}

func (a *Handler) MCodeTranscript(c *gin.Context) {
	name := a.Sessions.SessionTarget(c)
	ctx := c.Request.Context()
	data := gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": ""}
	defer func() { c.JSON(http.StatusOK, gin.H{"data": data}) }()
	observed, pid, binding, ok := a.mcodePaneConversation(ctx, name)
	if !ok {
		return
	}
	home, session := binding.Home, binding.Session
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
	if err != nil || !alive || !recheckMCodeConversation(binding, observed, latest, pid) {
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
	left, leftOK := a.ProcessForPane(a.ActivePaneID)
	right, rightOK := b.ProcessForPane(b.ActivePaneID)
	return a.Status == sessionbackend.StatusAlive && b.Status == a.Status && a.PID == b.PID &&
		a.ActivePaneID != "" && a.ActivePaneID == b.ActivePaneID && a.HostInstanceID == b.HostInstanceID &&
		a.SessionID == b.SessionID && a.CreatedAt.Equal(b.CreatedAt) && leftOK && rightOK && left == right && a.Cwd == b.Cwd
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
