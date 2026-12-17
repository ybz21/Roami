package conversations

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/agent/mcode"
	runtime "github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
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
	data["pending"] = session.Status == "running" || session.Status == "busy" || session.Status == "started"
	if offset == 0 {
		data["truncated"] = more
	}
}

// MCodeTranscriptFromRoot resolves an SDK MiniMax Code session transcript using live pane
// discovery first and falling back to persisted SQLite lookup by providerSessionID or workdir,
// so page refresh, route switching, hibernation, and sandboxed runs never lose conversation history.
func (a *Handler) MCodeTranscriptFromRoot(c *gin.Context, mcodeHome, workdir, providerSessionID string, createdAfterMS int64) string {
	ctx := c.Request.Context()
	data := gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": ""}
	resolvedID := ""
	defer func() { c.JSON(http.StatusOK, gin.H{"data": data}) }()

	var home string
	var session mcode.Session
	var liveFound bool
	var observed sessionbackend.SessionState
	var pid int
	var binding mcodeConversationBinding
	name := ""
	if a.Sessions != nil {
		name = a.Sessions.SessionTarget(c)
		if name != "" {
			observed, pid, binding, liveFound = a.mcodePaneConversation(ctx, name)
			if liveFound {
				home, session = binding.Home, binding.Session
			}
		}
	}
	if !liveFound {
		home = strings.TrimSpace(mcodeHome)
		if home == "" {
			home = mcode.DefaultHome()
		}
		if home == "" {
			return ""
		}
		var err error
		if pidStr := strings.TrimSpace(providerSessionID); mcode.ValidConversationID(pidStr) {
			if found, lErr := mcode.Lookup(home, pidStr); lErr == nil && (workdir == "" || found.Directory == workdir) {
				session = found
				err = nil
			} else {
				err = lErr
			}
		} else {
			err = os.ErrNotExist
		}
		if err != nil && workdir != "" {
			found, fErr := mcode.FindLatestForDir(home, workdir, createdAfterMS)
			if fErr != nil {
				return ""
			}
			session = found
		} else if err != nil {
			return ""
		}
	}

	resolvedID = session.ID
	offset, _ := strconv.ParseInt(c.Query("offset"), 10, 64)
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	if file := c.Query("file"); file != "" && file != session.ID {
		if before > 0 {
			return resolvedID
		}
		offset, before = 0, 0
		data["replace"] = true
	}
	if offset < 0 || before < 0 {
		return resolvedID
	}
	limit := tailLimit(c, int(offset))
	if limit == 0 {
		limit = 200
	}
	rows, more, err := mcode.Display(home, session.ID, offset, before, limit)
	if err != nil {
		return resolvedID
	}
	if liveFound {
		latest, alive := a.Sessions.NativeSession(ctx, name)
		if !alive || !recheckMCodeConversation(binding, observed, latest, pid) {
			// Fall back safely: re-read session status from SQLite rather than dropping the transcript.
			if refreshed, lErr := mcode.Lookup(home, session.ID); lErr == nil {
				session = refreshed
			}
		}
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
	data["pending"] = session.Status == "running" || session.Status == "busy" || session.Status == "started"
	if offset == 0 {
		data["truncated"] = more
	}
	return resolvedID
}

func sameMCodePane(a, b sessionbackend.SessionState) bool {
	left, leftOK := a.ProcessForPane(a.ActivePaneID)
	right, rightOK := b.ProcessForPane(b.ActivePaneID)
	return a.Status == sessionbackend.StatusAlive && b.Status == a.Status && a.PID == b.PID &&
		a.ActivePaneID != "" && a.ActivePaneID == b.ActivePaneID && a.HostInstanceID == b.HostInstanceID &&
		a.SessionID == b.SessionID && a.CreatedAt.Equal(b.CreatedAt) && leftOK && rightOK && left == right && a.Cwd == b.Cwd
}

func mcodeToolResultText(raw json.RawMessage) (string, bool) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", false
	}
	var asStr string
	if json.Unmarshal(raw, &asStr) == nil {
		return asStr, false
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) == nil && obj != nil {
		isErr := false
		if b, ok := obj["isError"].(bool); ok && b {
			isErr = true
		} else if b, ok := obj["is_error"].(bool); ok && b {
			isErr = true
		} else if s, ok := obj["error"].(string); ok && strings.TrimSpace(s) != "" {
			return s, true
		}
		for _, key := range []string{"output", "content", "text", "result", "stdout", "message"} {
			if v, ok := obj[key].(string); ok && strings.TrimSpace(v) != "" {
				return v, isErr
			}
		}
		return trimmed, isErr
	}
	return trimmed, false
}

func mcodeMessage(row mcode.DisplayMessage) (cMsg, bool) {
	type wireToolCall struct {
		Name   string          `json:"tool_name"`
		ID     string          `json:"tool_call_id"`
		Args   string          `json:"tool_call_args"`
		Status int             `json:"tool_call_status"`
		Result json.RawMessage `json:"tool_call_result_data"`
	}
	var wire struct {
		Text      string         `json:"msg_content"`
		Thinking  string         `json:"thinking_content"`
		Reason    string         `json:"finish_reason"`
		ToolCalls []wireToolCall `json:"tool_calls"`
	}
	if row.Role != "user" && row.Role != "assistant" || row.ID == "" || row.Time <= 0 ||
		json.Unmarshal(row.Data, &wire) != nil {
		return cMsg{}, false
	}
	blocks := make([]cBlock, 0, 2+len(wire.ToolCalls)*2)
	if strings.TrimSpace(wire.Thinking) != "" {
		blocks = append(blocks, cBlock{Kind: "thinking", Text: clip(wire.Thinking)})
	}
	for _, tc := range wire.ToolCalls {
		name := strings.TrimSpace(tc.Name)
		if name == "" {
			continue
		}
		blocks = append(blocks, cBlock{
			Kind:  "tool_use",
			ID:    tc.ID,
			Name:  name,
			Input: clip(tc.Args),
		})
		if resText, isErr := mcodeToolResultText(tc.Result); strings.TrimSpace(resText) != "" {
			if tc.Status == 3 {
				isErr = true
			}
			blocks = append(blocks, cBlock{
				Kind:      "tool_result",
				ToolUseID: tc.ID,
				Text:      clip(resText),
				IsError:   isErr,
			})
		}
	}
	if strings.TrimSpace(wire.Text) != "" {
		blocks = append(blocks, cBlock{Kind: "text", Text: clip(wire.Text)})
	}
	if len(blocks) == 0 {
		return cMsg{}, false
	}
	return cMsg{
		Role:   row.Role,
		ID:     row.ID,
		Ts:     time.UnixMilli(row.Time).UTC().Format(time.RFC3339Nano),
		Blocks: blocks,
		Final:  wire.Reason == "stop",
	}, true
}
