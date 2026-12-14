package conversations

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io/fs"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/agent"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

type antigravityPane struct {
	identity, id string
	pid          int
}

func activeAntigravityPanes(panes []Pane) map[string]antigravityPane {
	active := map[string]antigravityPane{}
	for _, pane := range panes {
		if !pane.Active || pane.Identity == "" || pane.PID <= 0 {
			continue
		}
		if _, seen := active[pane.Session]; seen {
			active[pane.Session] = antigravityPane{}
			continue
		}
		active[pane.Session] = antigravityPane{pane.Identity, pane.ID, pane.PID}
	}
	return active
}

func (a *Handler) currentAntigravityPane(ctx context.Context, name string) antigravityPane {
	if state, ok := a.Sessions.NativeSession(ctx, name); ok {
		if state.Status != sessionbackend.StatusAlive || state.HostInstanceID == "" || state.ActivePaneID == "" {
			return antigravityPane{}
		}
		return antigravityPane{NativeIdentity(state.HostInstanceID, state.SessionID), state.ActivePaneID, state.PID}
	}
	return antigravityPane{}
}

func antigravityResolveOptions(observed sessionbackend.SessionState, hasObserved bool) agentstartup.AntigravityResolveOptions {
	if !hasObserved || observed.Status != sessionbackend.StatusAlive || observed.HostInstanceID == "" {
		return agentstartup.AntigravityResolveOptions{}
	}
	var opts agentstartup.AntigravityResolveOptions
	rt := runtime.NewReadOnly()
	provider, managed, err := agentlifecycle.SessionTranscriptProvider(rt.DataDir, observed, "antigravity")
	opts.Managed = managed
	if managed && err != nil {
		opts.ManagedFailed = true
		return opts
	}
	if provider != "" && agent.ValidAntigravityConversationID(provider) {
		opts.ManagedID = provider
	}
	return opts
}

// ResolvePaneAntigravityConversation resolves the active Antigravity conversation binding
// for a live pane using process-level proofs only:
// relay -> unique live process FD -> host-verified lifecycle binding -> explicit CLI resume UUID.
// Only bindings carrying a valid non-empty canonical conversation UUID are considered active.
func ResolvePaneAntigravityConversation(
	lockDir string,
	panePID int,
	observed sessionbackend.SessionState,
	hasObserved bool,
) (agentstartup.AntigravityConversation, bool) {
	binding, ok := agentstartup.ResolveAntigravityConversation(lockDir, panePID, antigravityResolveOptions(observed, hasObserved))
	if !ok || !agent.ValidAntigravityConversationID(binding.ID) {
		return agentstartup.AntigravityConversation{}, false
	}
	return binding, true
}

func (a *Handler) paneAntigravityConversation(ctx context.Context, name string, pane antigravityPane) (agentstartup.AntigravityConversation, bool) {
	if pane.pid <= 0 {
		return agentstartup.AntigravityConversation{}, false
	}
	lockDir := ""
	if a.Lifecycle != nil {
		lockDir = a.Lifecycle.LockDir
	}
	var observed sessionbackend.SessionState
	hasObserved := false
	if name != "" && a.Sessions != nil {
		observed, hasObserved = a.Sessions.NativeSession(ctx, name)
		if IsNativeIdentity(pane.identity) && !hasObserved {
			return agentstartup.AntigravityConversation{}, false
		}
		if hasObserved && (observed.Status != sessionbackend.StatusAlive ||
			observed.HostInstanceID == "" ||
			observed.ActivePaneID == "" ||
			observed.PID != pane.pid ||
			(IsNativeIdentity(pane.identity) && NativeIdentity(observed.HostInstanceID, observed.SessionID) != pane.identity)) {
			return agentstartup.AntigravityConversation{}, false
		}
	}
	return ResolvePaneAntigravityConversation(lockDir, pane.pid, observed, hasObserved)
}

type antigravityToolCall struct {
	Name string                     `json:"name"`
	Args map[string]json.RawMessage `json:"args"`
}

type antigravityStep struct {
	StepIndex       int                   `json:"step_index"`
	Type            string                `json:"type"`
	Status          string                `json:"status"`
	Content         string                `json:"content"`
	Thinking        string                `json:"thinking"`
	Created         string                `json:"created_at"`
	Model           string                `json:"model"`
	InputTokens     int                   `json:"input_tokens"`
	CacheReadTokens int                   `json:"cache_read_tokens"`
	ToolCalls       []antigravityToolCall `json:"tool_calls"`
}

func decodeAntigravityArg(raw json.RawMessage) any {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return string(raw)
	}
	// Agy encodes each tool argument value as a JSON string inside args.
	if s, ok := v.(string); ok {
		var inner any
		if json.Unmarshal([]byte(s), &inner) == nil {
			return inner
		}
		return s
	}
	return v
}

func antigravityToolInput(name string, rawArgs map[string]json.RawMessage) string {
	if len(rawArgs) == 0 {
		return "{}"
	}
	args := make(map[string]any, len(rawArgs))
	for k, v := range rawArgs {
		args[k] = decodeAntigravityArg(v)
	}
	out := make(map[string]any, len(args)+4)
	for k, v := range args {
		out[k] = v
	}
	switch name {
	case "run_command":
		if v, ok := args["CommandLine"]; ok {
			out["command"] = v
		}
		if v, ok := args["toolSummary"]; ok {
			out["description"] = v
		}
	case "read_file":
		if v, ok := args["Path"]; ok {
			out["file_path"] = v
		}
		if v, ok := args["StartLine"]; ok {
			out["offset"] = v
		}
	case "edit_file":
		if v, ok := args["Path"]; ok {
			out["file_path"] = v
		}
		if v, ok := args["Target"]; ok {
			out["old_string"] = v
		}
		if v, ok := args["Replacement"]; ok {
			out["new_string"] = v
		}
	case "write_file":
		if v, ok := args["Path"]; ok {
			out["file_path"] = v
		}
		if v, ok := args["Content"]; ok {
			out["content"] = v
		}
	case "invoke_subagent":
		if v, ok := args["Prompt"]; ok {
			out["prompt"] = v
		}
		if v, ok := args["Role"]; ok {
			out["description"] = v
		}
		if v, ok := args["TypeName"]; ok {
			out["subagent_type"] = v
		}
	case "update_steps":
		if steps, ok := args["steps"].([]any); ok {
			todos := make([]map[string]any, 0, len(steps))
			for _, item := range steps {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				status, _ := m["status"].(string)
				if status == "done" {
					status = "completed"
				}
				todos = append(todos, map[string]any{"content": m["title"], "status": status})
			}
			out["todos"] = todos
		}
	case "ask_question":
		if qs, ok := args["questions"].([]any); ok {
			norm := make([]map[string]any, 0, len(qs))
			for _, item := range qs {
				m, ok := item.(map[string]any)
				if !ok {
					continue
				}
				q := map[string]any{"question": m["question"], "multiSelect": m["is_multi_select"]}
				if opts, ok := m["options"].([]any); ok {
					outOpts := make([]map[string]any, 0, len(opts))
					for _, opt := range opts {
						if s, ok := opt.(string); ok {
							outOpts = append(outOpts, map[string]any{"label": s})
						} else if om, ok := opt.(map[string]any); ok {
							outOpts = append(outOpts, om)
						}
					}
					q["options"] = outOpts
				}
				norm = append(norm, q)
			}
			out["questions"] = norm
		}
	}
	b, err := json.Marshal(out)
	if err != nil {
		return "{}"
	}
	return string(b)
}

func trimAntigravityToolMeta(content string) string {
	rest := content
	for {
		line, after, hasNL := strings.Cut(rest, "\n")
		if strings.HasPrefix(line, "Created At: ") || strings.HasPrefix(line, "Completed At: ") {
			if !hasNL {
				return ""
			}
			rest = after
			continue
		}
		break
	}
	trimmed := strings.TrimSpace(rest)
	if trimmed == "" {
		return strings.TrimSpace(content)
	}
	return trimmed
}

func antigravityToolResultIsError(status, content string) bool {
	if status == "ERROR" || status == "FAILED" {
		return true
	}
	for _, line := range strings.Split(content, "\n") {
		if code, ok := strings.CutPrefix(strings.TrimSpace(line), "Command exited with code "); ok {
			code = strings.TrimSuffix(strings.TrimSpace(code), ".")
			return code != "" && code != "0"
		}
	}
	return false
}

func stripAntigravityUserRequest(content string) string {
	if body, ok := strings.CutPrefix(content, "<USER_REQUEST>\n"); ok {
		if end := strings.LastIndex(body, "\n</USER_REQUEST>"); end >= 0 {
			return body[:end]
		}
		return body
	}
	return content
}

func antigravityToolCallIDs(at int64, calls []antigravityToolCall) []string {
	var ids []string
	for i, call := range calls {
		if call.Name == "" {
			continue
		}
		ids = append(ids, fmt.Sprintf("agy-%d-%d", at, i))
	}
	return ids
}

func antigravityNeedsLeadingPending(lines []transcriptLine) bool {
	for _, line := range lines {
		var step antigravityStep
		if json.Unmarshal(line.Text, &step) != nil {
			continue
		}
		switch step.Type {
		case "USER_INPUT":
			if step.Status == "DONE" && strings.TrimSpace(stripAntigravityUserRequest(step.Content)) != "" {
				return false
			}
		case "PLANNER_RESPONSE":
			if step.Status == "DONE" {
				return false
			}
		case "GENERIC":
			if step.Status == "DONE" || step.Status == "ERROR" || step.Status == "FAILED" {
				return true
			}
		}
	}
	return false
}

// antigravityPendingBefore scans backward from endOffset to recover unpaired tool_use IDs
// from the preceding PLANNER_RESPONSE when a pagination window starts mid-turn.
func antigravityPendingBefore(readAt func([]byte, int64) (int, error), endOffset int64) ([]string, error) {
	const maxScanBytes = 64 << 20
	pos := endOffset
	chunk := int64(tailChunkSize)
	scanned := int64(0)
	consumed := 0

	for pos > 0 && scanned < maxScanBytes {
		start := max(int64(0), pos-chunk)
		buf := make([]byte, pos-start)
		if _, err := readAt(buf, start); err != nil {
			return nil, err
		}
		data, base := buf, start
		if start > 0 {
			first := bytes.IndexByte(data, '\n')
			if first == -1 || start+int64(first)+1 >= pos {
				if chunk >= pos || chunk >= maxScanBytes {
					return nil, nil
				}
				chunk *= 2
				continue
			}
			data, base = data[first+1:], start+int64(first)+1
		}
		lines := splitLines(data, base)
		for i := len(lines) - 1; i >= 0; i-- {
			var step antigravityStep
			if json.Unmarshal(lines[i].Text, &step) != nil {
				continue
			}
			switch step.Type {
			case "GENERIC":
				if step.Status == "DONE" || step.Status == "ERROR" || step.Status == "FAILED" {
					consumed++
				}
			case "USER_INPUT":
				if step.Status == "DONE" && strings.TrimSpace(stripAntigravityUserRequest(step.Content)) != "" {
					return nil, nil
				}
			case "PLANNER_RESPONSE":
				if step.Status != "DONE" {
					continue
				}
				ids := antigravityToolCallIDs(lines[i].At, step.ToolCalls)
				if consumed < len(ids) {
					return ids[consumed:], nil
				}
				return nil, nil
			}
		}
		scanned += pos - base
		pos = base
		chunk = tailChunkSize
	}
	return nil, nil
}

func antigravityMessage(line transcriptLine) (cMsg, bool) {
	msgs, _, _, _ := parseAntigravityLines([]transcriptLine{line}, 10)
	if len(msgs) == 0 {
		return cMsg{}, false
	}
	return msgs[0], true
}

func parseAntigravityLines(lines []transcriptLine, limit int) ([]cMsg, cStatus, bool, bool) {
	return parseAntigravityLinesWithPending(lines, limit, nil)
}

func parseAntigravityLinesWithPending(lines []transcriptLine, limit int, initialPending []string) ([]cMsg, cStatus, bool, bool) {
	window := newTranscriptWindow(limit)
	status := cStatus{}
	pendingCalls := append([]string(nil), initialPending...)
	lastRunning := false

	for _, line := range lines {
		var step antigravityStep
		if json.Unmarshal(line.Text, &step) != nil {
			continue
		}
		switch step.Type {
		case "USER_INPUT":
			if step.Status != "DONE" || step.Content == "" {
				continue
			}
			text := strings.TrimSpace(stripAntigravityUserRequest(step.Content))
			if text == "" {
				continue
			}
			pendingCalls = nil
			lastRunning = false
			window.add(cMsg{
				at:     line.At,
				Role:   "user",
				Ts:     step.Created,
				ID:     strconv.FormatInt(line.At, 10),
				Blocks: []cBlock{{Kind: "text", Text: clip(text)}},
			})
		case "PLANNER_RESPONSE":
			if step.Model != "" {
				status.Model = step.Model
			}
			if used := step.InputTokens + step.CacheReadTokens; used > 0 {
				status.Used = used
				status.Window = largeCtxWindow
			}
			if step.Status == "RUNNING" {
				lastRunning = true
				continue
			}
			if step.Status != "DONE" {
				continue
			}
			var blocks []cBlock
			if thinking := strings.TrimSpace(step.Thinking); thinking != "" {
				blocks = append(blocks, cBlock{Kind: "thinking", Text: clip(thinking)})
			}
			if content := strings.TrimSpace(step.Content); content != "" {
				blocks = append(blocks, cBlock{Kind: "text", Text: clip(content)})
			}
			pendingCalls = pendingCalls[:0]
			for i, call := range step.ToolCalls {
				if call.Name == "" {
					continue
				}
				id := fmt.Sprintf("agy-%d-%d", line.At, i)
				blocks = append(blocks, cBlock{
					Kind:  "tool_use",
					ID:    id,
					Name:  call.Name,
					Input: clip(antigravityToolInput(call.Name, call.Args)),
				})
				pendingCalls = append(pendingCalls, id)
			}
			lastRunning = false
			if len(blocks) == 0 {
				continue
			}
			final := len(step.ToolCalls) == 0 && strings.TrimSpace(step.Content) != ""
			window.add(cMsg{
				at:     line.At,
				Role:   "assistant",
				Ts:     step.Created,
				ID:     strconv.FormatInt(line.At, 10),
				Blocks: blocks,
				Final:  final,
			})
		case "GENERIC":
			if step.Status == "RUNNING" {
				lastRunning = true
				continue
			}
			if step.Status != "DONE" && step.Status != "ERROR" && step.Status != "FAILED" {
				continue
			}
			if len(pendingCalls) == 0 {
				continue
			}
			toolUseID := pendingCalls[0]
			pendingCalls = pendingCalls[1:]
			lastRunning = false
			window.add(cMsg{
				at:   line.At,
				Role: "tool",
				Ts:   step.Created,
				ID:   strconv.FormatInt(line.At, 10),
				Blocks: []cBlock{{
					Kind:      "tool_result",
					ToolUseID: toolUseID,
					Text:      clip(trimAntigravityToolMeta(step.Content)),
					IsError:   antigravityToolResultIsError(step.Status, step.Content),
				}},
			})
		}
	}
	messages, truncated := window.out()
	pending := lastRunning
	if !pending && len(messages) > 0 {
		last := messages[len(messages)-1]
		pending = last.Role == "user" || last.Role == "tool" ||
			(last.Role == "assistant" && len(last.Blocks) > 0 && last.Blocks[len(last.Blocks)-1].Kind == "tool_use")
	}
	return messages, status, truncated, pending
}

func antigravityConversationIdentity(binding agentstartup.AntigravityConversation) string {
	return fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s:%d:%s",
		binding.Process, binding.Generation, binding.ID)))
}

const maxAntigravityPrefixHashBytes = 64 << 20

type antigravityFileToken struct {
	streamID   string
	offset     int64
	prefixHash string
}

func antigravityStreamID(binding agentstartup.AntigravityConversation, dev, ino uint64) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s:%d:%s:%d:%d",
		binding.Process, binding.Generation, binding.ID, dev, ino))
	return fmt.Sprintf("%x", sum[:12])
}

func formatAntigravityFileToken(streamID string, offset int64, prefixHash string) string {
	return fmt.Sprintf("v2:%s:%d:%s", streamID, offset, prefixHash)
}

func parseAntigravityFileToken(raw string) (antigravityFileToken, bool) {
	parts := strings.Split(raw, ":")
	if len(parts) != 4 || parts[0] != "v2" || parts[1] == "" || parts[3] == "" {
		return antigravityFileToken{}, false
	}
	offset, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || offset < 0 {
		return antigravityFileToken{}, false
	}
	return antigravityFileToken{streamID: parts[1], offset: offset, prefixHash: parts[3]}, true
}

func antigravityHashPrefix(readAt func([]byte, int64) (int, error), end int64) (hash.Hash, string, error) {
	if end < 0 || end > maxAntigravityPrefixHashBytes {
		return nil, "", errors.New("prefix out of bounds")
	}
	h := sha256.New()
	var buf [32 << 10]byte
	for pos := int64(0); pos < end; {
		n := int(min(int64(len(buf)), end-pos))
		if _, err := readAt(buf[:n], pos); err != nil {
			return nil, "", err
		}
		_, _ = h.Write(buf[:n])
		pos += int64(n)
	}
	return h, fmt.Sprintf("%x", h.Sum(nil)), nil
}

func antigravityDeltaMessages(readAt func([]byte, int64) (int, error), offset, size int64) ([]cMsg, cStatus, int64, []byte, bool, bool, error) {
	buf := make([]byte, size-offset)
	if _, err := readAt(buf, offset); err != nil {
		return nil, cStatus{}, offset, nil, false, false, err
	}
	lines := splitLines(buf, offset)
	next := lastComplete(lines, offset)
	if next == offset {
		return []cMsg{}, cStatus{}, offset, nil, false, false, nil
	}
	var initialPending []string
	if len(lines) > 0 && offset > 0 && antigravityNeedsLeadingPending(lines) {
		var err error
		initialPending, err = antigravityPendingBefore(readAt, offset)
		if err != nil {
			return nil, cStatus{}, offset, nil, false, false, err
		}
	}
	messages, status, _, pending := parseAntigravityLinesWithPending(lines, max(len(lines), 1), initialPending)
	hasPendingUpdate := len(messages) > 0 || pending
	return messages, status, next, buf[:next-offset], pending, hasPendingUpdate, nil
}

func (a *Handler) AntigravityTranscript(c *gin.Context) {
	ctx := c.Request.Context()
	name := a.Sessions.SessionTarget(c)
	empty := func() {
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"messages": []cMsg{}, "nextOffset": 0, "file": "", "replace": true}})
	}
	pane := a.currentAntigravityPane(ctx, name)
	binding, ok := a.paneAntigravityConversation(ctx, name, pane)
	if !ok || binding.ID == "" || c.Query("binding") != binding.Process {
		empty()
		return
	}
	f, err := agentstartup.OpenAntigravityTranscript(binding)
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrPermission):
			c.JSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "ANTIGRAVITY_TRANSCRIPT_PERMISSIONS"}})
		case errors.Is(err, fs.ErrNotExist):
			empty()
		default:
			c.JSON(http.StatusInternalServerError, gin.H{"error": gin.H{"code": "ANTIGRAVITY_TRANSCRIPT_UNAVAILABLE"}})
		}
		return
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		empty()
		return
	}
	// Agy can rewrite its JSONL projection, but during normal turns it appends new steps.
	// Verify prefix bytes up to the client's cursor so pure appends stream incrementally
	// while in-place rewrites or inode replacements still fall back to full-window replace.
	legacyFile := fmt.Sprintf("%x", sha256.Sum256(fmt.Appendf(nil, "%s:%d:%s:%d:%d:%d:%d",
		binding.Process, binding.Generation, binding.ID, f.Device, f.Inode, info.ModTime().UnixNano(), info.Size())))
	streamID := antigravityStreamID(binding, f.Device, f.Inode)
	// conversation 是稳定绑定身份（Process:Generation:ID）：append、原地重写、原子替换（inode 变）
	// 都不变；仅换绑/新对话才变。inode/device/mtime/size/内容指纹留给上面的 file 版本校验——版本变化
	// 前端按同一对话向新版本补页恢复锚点，而非当成新对话清空。
	conversation := antigravityConversationIdentity(binding)
	offset, _ := strconv.ParseInt(c.Query("offset"), 10, 64)
	before, _ := strconv.ParseInt(c.Query("before"), 10, 64)
	reqFile := c.Query("file")
	reqTok, hasTok := parseAntigravityFileToken(reqFile)

	messages := []cMsg{}
	status := cStatus{}
	pending := false
	hasPendingUpdate := false
	next, earlier := int64(0), int64(0)
	parsed := false
	isAppend := false
	readFailed := false
	responseFile := legacyFile

	if before > 0 {
		if before > info.Size() {
			empty()
			return
		}
		fileValid := reqFile == legacyFile
		if !fileValid && hasTok && reqTok.streamID == streamID && before <= reqTok.offset && reqTok.offset <= info.Size() {
			if _, digest, herr := antigravityHashPrefix(f.ReadAt, reqTok.offset); herr == nil && digest == reqTok.prefixHash {
				fileValid = true
			}
		}
		if !fileValid {
			empty()
			return
		}
		limit := tailLimit(c, 0)
		var perr error
		messages, status, next, earlier, pending, perr = antigravityPageMessages(f.ReadAt, info.Size(), before, limit)
		if perr != nil {
			readFailed = true
		} else {
			parsed = true
			hasPendingUpdate = true
			responseFile = reqFile
		}
	} else {
		handled := false
		if offset > 0 && offset <= info.Size() {
			if reqFile == legacyFile {
				next = offset
				responseFile = legacyFile
				handled = true
			} else if hasTok && reqTok.streamID == streamID && reqTok.offset == offset {
				prefixHasher, digest, herr := antigravityHashPrefix(f.ReadAt, offset)
				if herr == nil && digest == reqTok.prefixHash {
					if offset == info.Size() {
						next = offset
						responseFile = reqFile
						handled = true
					} else if info.Size()-offset <= 2*tailChunkSize {
						var consumed []byte
						var derr error
						messages, status, next, consumed, pending, hasPendingUpdate, derr = antigravityDeltaMessages(f.ReadAt, offset, info.Size())
						if derr != nil {
							readFailed = true
							handled = true
						} else {
							if len(consumed) > 0 {
								_, _ = prefixHasher.Write(consumed)
								responseFile = formatAntigravityFileToken(streamID, next, fmt.Sprintf("%x", prefixHasher.Sum(nil)))
								parsed = true
								isAppend = true
							} else {
								responseFile = reqFile
							}
							handled = true
						}
					}
				}
			}
		}
		if !handled {
			limit := tailLimit(c, 0)
			var perr error
			messages, status, next, earlier, pending, perr = antigravityPageMessages(f.ReadAt, info.Size(), 0, limit)
			if perr != nil {
				// 短读（如 Stat 后文件被原地截短致 ReadAt 提前 EOF）不立即 empty：落到下方绑定/版本复核，
				// 绑定有效且版本变化走 retry，真实解绑/权限/IO 错误才清理。
				readFailed = true
			} else {
				parsed = true
				hasPendingUpdate = true
				if _, digest, herr := antigravityHashPrefix(f.ReadAt, next); herr == nil {
					responseFile = formatAntigravityFileToken(streamID, next, digest)
				}
			}
		}
	}
	currentPane := a.currentAntigravityPane(ctx, name)
	current, live := a.paneAntigravityConversation(ctx, name, currentPane)
	if currentPane != pane || !live || current != binding {
		empty()
		return
	}
	latest, err := agentstartup.OpenAntigravityTranscript(binding)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			c.JSON(http.StatusOK, gin.H{"data": gin.H{"retry": true}})
			return
		}
		empty()
		return
	}
	latestInfo, statErr := latest.Stat()
	_ = latest.Close()
	if statErr != nil || latest.Device != f.Device || latest.Inode != f.Inode ||
		latestInfo.Size() != info.Size() || latestInfo.ModTime() != info.ModTime() {
		// 绑定仍有效，仅读取期间投影版本变动（正在写入/换版本/Stat 后被截短）：可重试标记，前端保留
		// 快照与游标，下一轮重校验。区别于绑定失效/权限错误的 empty()（那些才清空）。
		c.JSON(http.StatusOK, gin.H{"data": gin.H{"retry": true}})
		return
	}
	if readFailed {
		// 版本未变但读取失败：真实 IO 错误（非版本变动），按原清理。
		empty()
		return
	}
	data := gin.H{"messages": messages, "nextOffset": next, "file": responseFile, "conversation": conversation}
	if parsed {
		data["status"] = status
		if hasPendingUpdate {
			data["pending"] = pending
		}
	}
	if isAppend {
		data["append"] = true
	} else if before > 0 || offset == 0 || reqFile != responseFile {
		data["replace"] = true
		data["truncated"] = earlier > 0
		data["before"] = earlier
	}
	c.JSON(http.StatusOK, gin.H{"data": data})
}

func antigravityPageMessages(readAt func([]byte, int64) (int, error), size, before int64, limit int) ([]cMsg, cStatus, int64, int64, bool, error) {
	const maxEmptyPageSteps = 16
	curBefore := before
	var next int64
	var tailStatus cStatus
	tailPending := false

	for step := 0; step < maxEmptyPageSteps; step++ {
		lines, more, err := antigravityPage(readAt, size, curBefore, limit)
		if err != nil {
			return nil, cStatus{}, 0, 0, false, err
		}
		if step == 0 {
			next = lastComplete(lines, 0)
		}
		var initialPending []string
		if more && len(lines) > 0 && lines[0].At > 0 && antigravityNeedsLeadingPending(lines) {
			initialPending, err = antigravityPendingBefore(readAt, lines[0].At)
			if err != nil {
				return nil, cStatus{}, 0, 0, false, err
			}
		}
		messages, status, truncated, pending := parseAntigravityLinesWithPending(lines, limit, initialPending)
		if step == 0 {
			tailStatus = status
			tailPending = pending
		} else {
			if tailStatus.Model != "" {
				status.Model = tailStatus.Model
			}
			if tailStatus.Used > 0 {
				status.Used, status.Window = tailStatus.Used, tailStatus.Window
			}
			pending = pending || tailPending
		}
		truncated = truncated || more
		earlier := int64(0)
		if truncated {
			earlier = transcriptBefore(messages, lines)
		}
		if len(messages) > 0 || !truncated || earlier <= 0 || (curBefore > 0 && earlier >= curBefore) {
			return messages, status, next, earlier, pending, nil
		}
		curBefore = earlier
	}
	return []cMsg{}, tailStatus, next, curBefore, tailPending, nil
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
