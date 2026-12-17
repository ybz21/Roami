package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

func claudeChangedInputEvidence(state record.Lifecycle, since int64) (*record.Result, string) {
	path, info := ownedClaudeTranscriptPath(state.Binding)
	if info == nil || state.TurnID == "" || state.PromptHash == "" || since <= 0 {
		return nil, ""
	}
	file, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return nil, ""
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameClaudeInputFile(info, opened) {
		return nil, ""
	}
	digest := sha256.New()
	input := io.TeeReader(io.NewSectionReader(file, 0, info.Size()), digest)
	finished, _ := readClaudeChangedInputStopWith(input, state, since, "")
	if finished == 0 || !stableClaudeTranscript(path, file, info) {
		return nil, ""
	}
	return &record.Result{FinishedMS: finished}, hex.EncodeToString(digest.Sum(nil))
}

func claudeChangedContinuationEvidence(state record.Lifecycle, expectedHash string, since int64) (*record.Result, string, string) {
	path, info := ownedClaudeTranscriptPath(state.Binding)
	if info == nil || expectedHash == "" || since <= 0 {
		return nil, "", ""
	}
	file, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return nil, "", ""
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !sameClaudeInputFile(info, opened) {
		return nil, "", ""
	}
	digest := sha256.New()
	input := io.TeeReader(io.NewSectionReader(file, 0, info.Size()), digest)
	finished, turnID := readClaudeChangedInputStopWith(input, state, since, expectedHash)
	if finished == 0 || turnID == "" || !stableClaudeTranscript(path, file, info) {
		return nil, "", ""
	}
	return &record.Result{FinishedMS: finished}, hex.EncodeToString(digest.Sum(nil)), turnID
}

type claudeChangedInputStop struct {
	anchor, hook string
	answeredAt   time.Time
	finishedMS   int64
}

func (s claudeChangedInputStop) duration(r claudeCompletionRecord, provider string, latest time.Time) int64 {
	stamp, err := time.Parse(time.RFC3339Nano, r.Timestamp)
	if s.anchor == "" || (r.Parent != s.anchor && (s.hook == "" || r.Parent != s.hook)) ||
		r.SessionID != provider || r.DurationMS == nil || *r.DurationMS < 0 ||
		err != nil || stamp.Before(s.answeredAt) || stamp.After(latest) {
		return 0
	}
	return stamp.UnixMilli()
}

func readClaudeChangedInputStop(input io.Reader, state record.Lifecycle, since int64) int64 {
	finished, _ := readClaudeChangedInputStopWith(input, state, since, "")
	return finished
}

func readClaudeChangedInputStopWith(input io.Reader, state record.Lifecycle, since int64, expectedContinuationHash string) (int64, string) {
	binding := state.Binding
	lines := transcriptLines(input)
	companions := newClaudeCompanions(binding)
	branches := map[string]string{}
	pending, completed := map[string]bool{}, map[string]bool{}
	var stop claudeChangedInputStop
	var lastResultMS int64
	var changed bool
	queued := 0
	active, matchedTurn := "", ""
	latest := time.Now().Add(time.Second)
	for lines.Scan() {
		line := bytes.TrimSpace(lines.Bytes())
		if len(line) == 0 {
			continue
		}
		var row struct {
			claudeCompletionRecord
			Operation  string `json:"operation"`
			Attachment struct {
				Type      string `json:"type"`
				HookEvent string `json:"hookEvent"`
			} `json:"attachment"`
		}
		if json.Unmarshal(line, &row) != nil || row.Sidechain {
			return 0, ""
		}
		r := row.claudeCompletionRecord
		r.Attachment.Type = row.Attachment.Type
		var blocks []claudeInterruptedBlock
		if content := bytes.TrimSpace(r.Message.Content); (r.Type == "user" || r.Type == "assistant") &&
			len(content) > 0 && content[0] == '[' && json.Unmarshal(content, &blocks) != nil {
			return 0, ""
		}
		if r.Type == "assistant" {
			for _, block := range blocks {
				if !companions.call(block) {
					return 0, ""
				}
			}
		}
		if active == "" {
			// A tool companion can outlive the prompt that started it.
			companions.observe(r, blocks)
			if r.Type == "user" && r.Meta {
				companions.accept(r, r.PromptID)
			}
			if r.Type != "user" || r.Meta || r.Compact || r.VisibleOnly {
				continue
			}
			text := claudeReportText(r.Message.Content)
			if expectedContinuationHash != "" {
				if r.PromptID == "" || r.PromptID == state.TurnID || !claudeContainsPastedInput(text, expectedContinuationHash) {
					continue
				}
			} else if r.PromptID != state.TurnID {
				continue
			}
			stamp, err := time.Parse(time.RFC3339Nano, r.Timestamp)
			_, owned := reportDirectory(binding.Directory, r.Cwd)
			if r.SessionID != binding.ProviderID || !filepath.IsAbs(r.Cwd) || !owned || r.UUID == "" ||
				err != nil || stamp.UnixMilli() < since || stamp.After(latest) {
				return 0, ""
			}
			if expectedContinuationHash == "" && ClaudeInputHash(text, state.PromptHash) != state.PromptHash {
				return 0, ""
			}
			for _, block := range blocks {
				if block.Type == "tool_result" || block.Type == "tool_use" {
					return 0, ""
				}
			}
			changed = expectedContinuationHash != "" || record.Hash(text) != state.PromptHash
			active, matchedTurn = r.UUID, r.PromptID
			branches[r.UUID] = active
			continue
		}
		if r.SessionID != "" && r.SessionID != binding.ProviderID || r.SnakeSessionID != "" && r.SnakeSessionID != binding.ProviderID {
			return 0, ""
		}
		if r.Cwd != "" {
			if _, owned := reportDirectory(binding.Directory, r.Cwd); !owned || !filepath.IsAbs(r.Cwd) {
				return 0, ""
			}
		}

		branch := branches[r.Parent]
		if branch == "" {
			branch = branches[r.LogicalParent]
		}
		switch r.Type {
		case "cost-state", "ai-title", "last-prompt", "mode", "permission-mode", "atis-latch",
			"tools-used", "file-history-snapshot", "file-history-delta":
			continue
		case "api-request-route":
			if stop.finishedMS != 0 {
				stop = claudeChangedInputStop{}
			}
			continue
		case "queue-operation":
			switch row.Operation {
			case "enqueue":
				queued++
				stop = claudeChangedInputStop{}
			case "dequeue", "remove":
				queued = max(0, queued-1)
			case "popAll":
				queued = 0
			default:
				return 0, ""
			}
			continue
		case "attachment":
			if stop.finishedMS != 0 || r.Attachment.Type == "queued_command" {
				stop = claudeChangedInputStop{}
			} else if stop.anchor != "" && stop.hook == "" && r.UUID != "" && r.Parent == stop.anchor &&
				row.Attachment.HookEvent == "Stop" &&
				(r.Attachment.Type == "hook_success" || r.Attachment.Type == "hook_non_blocking_error") {
				stop.anchor = r.UUID
			}
		case "system":
			switch r.Subtype {
			case "compact_boundary":
				if r.UUID == "" || r.SessionID != binding.ProviderID || branch == "" || len(pending) != 0 {
					return 0, ""
				}
				clear(branches)
				active, branch = r.UUID, r.UUID
				stop = claudeChangedInputStop{}
			case "stop_hook_summary":
				if stop.anchor == "" || r.Parent != stop.anchor || stop.hook != "" ||
					r.PreventedContinuation == nil || *r.PreventedContinuation ||
					r.AddedContext != nil && len(*r.AddedContext) != 0 {
					stop = claudeChangedInputStop{}
				} else {
					stop.hook = r.UUID
				}
			case "turn_duration":
				stop = claudeChangedInputStop{finishedMS: stop.duration(r, binding.ProviderID, latest)}
			default:
				return 0, ""
			}
		case "user", "assistant":
			stamp, err := time.Parse(time.RFC3339Nano, r.Timestamp)
			if branch == "" || r.UUID == "" || r.SessionID != binding.ProviderID ||
				err != nil || stamp.UnixMilli() < since || stamp.After(latest) {
				return 0, ""
			}
			stop = claudeChangedInputStop{}
			text := claudeReportText(r.Message.Content)
			if r.Type == "user" {
				prompt := text != ""
				for _, block := range blocks {
					switch block.Type {
					case "tool_use":
						return 0, ""
					case "tool_result":
						if !pending[block.ToolUseID] {
							return 0, ""
						}
						delete(pending, block.ToolUseID)
						completed[block.ToolUseID] = true
						lastResultMS = max(lastResultMS, stamp.UnixMilli())
					default:
						prompt = true
					}
				}
				if prompt && !r.Meta && !r.Compact && !r.VisibleOnly {
					changed = changed || r.PromptID != "" && r.PromptID != state.TurnID
					active, branch = r.UUID, r.UUID
				}
				companions.accept(r, r.PromptID)
			} else {
				for _, block := range blocks {
					switch block.Type {
					case "text", "thinking", "redacted_thinking":
					case "tool_use":
						if block.ID == "" || pending[block.ID] || completed[block.ID] {
							return 0, ""
						}
						pending[block.ID] = true
					default:
						return 0, ""
					}
				}
				if branch == active && !r.APIError && r.Message.StopReason == "end_turn" &&
					strings.TrimSpace(text) != "" && len(pending) == 0 {
					stop = claudeChangedInputStop{anchor: r.UUID, answeredAt: stamp}
				}
			}
		default:
			if r.Type != "api-request" && !strings.HasPrefix(r.Type, "api-request-") {
				return 0, ""
			}
			stop = claudeChangedInputStop{}
			continue
		}
		if branch != "" && r.UUID != "" {
			if branches[r.UUID] != "" {
				return 0, ""
			}
			branches[r.UUID] = branch
		}
		companions.observe(r, blocks)
	}
	if lines.Err() != nil || !changed || queued > 0 || stop.finishedMS < lastResultMS || len(pending) != 0 || !companions.settled() {
		return 0, ""
	}
	for tool := range state.Tools {
		if !completed[tool] {
			return 0, ""
		}
	}
	return stop.finishedMS, matchedTurn
}
