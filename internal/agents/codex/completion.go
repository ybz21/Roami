package codex

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

const maxCodexTranscriptBytes = 256 << 20

var codexCommandID = regexp.MustCompile(`^exec-[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

type codexRecord struct {
	Type      string          `json:"type"`
	Timestamp string          `json:"timestamp"`
	Payload   json.RawMessage `json:"payload"`
}

type codexCommandItem struct {
	Type      string `json:"type"`
	ID        string `json:"id"`
	ProcessID string `json:"process_id"`
	Status    string `json:"status"`
	ExitCode  *int   `json:"exit_code"`
	Server    string `json:"server"`
	Tool      string `json:"tool"`
}

type codexPayload struct {
	ThreadID      string            `json:"thread_id"`
	StartedMS     int64             `json:"started_at_ms"`
	CompletedMS   int64             `json:"completed_at_ms"`
	Item          *codexCommandItem `json:"item"`
	Type          string            `json:"type"`
	ID            string            `json:"id"`
	Cwd           string            `json:"cwd"`
	TurnID        string            `json:"turn_id"`
	RootTurnID    string            `json:"root_turn_id"`
	LastAssistant string            `json:"last_agent_message"`
	CallID        string            `json:"call_id"`
	Role          string            `json:"role"`
	Phase         string            `json:"phase"`
	Status        string            `json:"status"`
	Content       []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	} `json:"content"`
}

// A stable provider transcript can reconcile a lost callback, without replaying input.
func codexCompletion(binding execrecord.SessionBinding, turn, promptHash string) (*execrecord.Result, string) {
	return CodexOutcome(binding, turn, promptHash, false)
}

func CodexOutcome(binding execrecord.SessionBinding, turn, promptHash string, cancelled bool) (*execrecord.Result, string) {
	return codexTranscriptOutcome(binding, turn, promptHash, cancelled, false)
}

func codexTranscriptOutcome(binding execrecord.SessionBinding, turn, promptHash string, cancelled, initial bool) (*execrecord.Result, string) {
	result, evidence, _ := codexObservedOutcome(binding, turn, promptHash, cancelled, initial)
	return result, evidence
}

func codexObservedOutcome(binding execrecord.SessionBinding, turn, promptHash string, cancelled, initial bool) (*execrecord.Result, string, map[string]int64) {
	return codexObservedTerminal(binding, turn, promptHash, cancelled, initial, false)
}

func codexObservedTerminal(binding execrecord.SessionBinding, turn, promptHash string, cancelled, initial, reconcileInput bool) (*execrecord.Result, string, map[string]int64) {
	if !execrecord.ConversationID.MatchString(binding.ProviderID) || turn == "" || promptHash == "" {
		return nil, "", nil
	}
	path, info := ownedTranscriptPath(binding)
	if info == nil {
		return nil, "", nil
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, "", nil
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) {
		return nil, "", nil
	}
	// Active histories normally end in tool or token records; avoid scanning them repeatedly.
	tail := make([]byte, min(info.Size(), 256<<10))
	if _, err = file.ReadAt(tail, info.Size()-int64(len(tail))); err != nil {
		return nil, "", nil
	}
	tail = bytes.TrimSpace(tail)
	line := tail[bytes.LastIndexByte(tail, '\n')+1:]
	var last codexRecord
	var end codexPayload
	if json.Unmarshal(line, &last) != nil || last.Type != "event_msg" || json.Unmarshal(last.Payload, &end) != nil || (end.Type != "task_complete" && !(cancelled && end.Type == "turn_aborted")) || end.TurnID != turn {
		return nil, "", nil
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return nil, "", nil
	}
	hash := sha256.New()
	decoder := json.NewDecoder(io.TeeReader(io.LimitReader(file, maxCodexTranscriptBytes+1), hash))
	active, assistant := "", ""
	metadata, matched, finalAnswer, aborted := false, false, false, false
	startedTurns := 0
	followups := 0
	calls := map[string]bool{}
	commands := map[string]int64{}
	var result *execrecord.Result
	for {
		var record codexRecord
		if err = decoder.Decode(&record); errors.Is(err, io.EOF) {
			break
		} else if err != nil {
			return nil, "", nil
		}
		var value codexPayload
		if json.Unmarshal(record.Payload, &value) != nil {
			return nil, "", nil
		}
		switch record.Type {
		case "session_meta":
			directory, e := execrecord.CanonicalDirectory(value.Cwd)
			if e != nil || directory != binding.Directory || value.ID != binding.ProviderID {
				return nil, "", nil
			}
			metadata = true
		case "event_msg":
			if value.Type == "task_started" {
				startedTurns++
				if initial && (startedTurns != 1 || value.TurnID != turn || value.RootTurnID != turn) {
					return nil, "", nil
				}
				active, assistant, matched, result = value.TurnID, "", false, nil
				finalAnswer, aborted = false, false
				calls = map[string]bool{}
				commands = map[string]int64{}
			} else if active == turn && value.Type == "item_completed" && value.Item != nil && (value.Item.Type == "CommandExecution" || value.Item.Type == "McpToolCall") && codexCommandID.MatchString(value.Item.ID) {
				item := value.Item
				_, duplicate := commands[item.ID]
				commands[item.ID] = 0
				stopped := item.Type == "CommandExecution" && item.ProcessID != "" && item.ExitCode != nil || item.Type == "McpToolCall" && item.Server != "" && item.Tool != ""
				if !duplicate && value.ThreadID == binding.ProviderID && value.TurnID == turn && value.StartedMS > 0 && value.CompletedMS >= value.StartedMS && stopped && (item.Status == "completed" || item.Status == "failed") {
					commands[item.ID] = value.CompletedMS
				}
			} else if active == turn && (value.Type == "turn_aborted" || value.Type == "task_failed") {
				aborted = true
				if cancelled && value.Type == "turn_aborted" && value.TurnID == turn && (value.RootTurnID == "" || value.RootTurnID == turn) && matched && len(calls) == 0 {
					stamp, e := time.Parse(time.RFC3339Nano, record.Timestamp)
					if e != nil {
						return nil, "", nil
					}
					result = &execrecord.Result{State: "cancelled", Summary: "Session task stopped after cancellation request", FinishedMS: stamp.UnixMilli()}
				}
			} else if value.Type == "task_complete" {
				if active != turn {
					continue
				}
				stamp, e := time.Parse(time.RFC3339Nano, record.Timestamp)
				if e != nil || active != turn || value.TurnID != turn || (value.RootTurnID != "" && value.RootTurnID != turn) || !matched || len(calls) != 0 || !finalAnswer || aborted || assistant == "" || assistant != value.LastAssistant {
					return nil, "", nil
				}
				result = &execrecord.Result{State: "succeeded", Summary: output.Truncate(assistant, 32000), FinishedMS: stamp.UnixMilli()}
			}
		case "response_item":
			if active != turn {
				continue
			}
			switch value.Type {
			case "message":
				text := ""
				for _, part := range value.Content {
					if part.Type == "input_text" || part.Type == "output_text" || part.Type == "text" {
						text += part.Text
					}
				}
				if value.Role == "user" {
					if matched {
						if !reconcileInput {
							return nil, "", nil
						}
						followups++
						assistant, finalAnswer, result = "", false, nil
					} else {
						matched = execrecord.Hash(text) == promptHash
						if reconcileInput && !matched {
							return nil, "", nil
						}
					}
				} else if value.Role == "assistant" {
					assistant = text
					finalAnswer = value.Phase == "final_answer"
				}
			case "function_call", "custom_tool_call":
				if value.CallID == "" || calls[value.CallID] {
					return nil, "", nil
				}
				calls[value.CallID] = true
			case "function_call_output", "custom_tool_call_output":
				if !calls[value.CallID] {
					return nil, "", nil
				}
				delete(calls, value.CallID)
			default:
				if strings.HasSuffix(value.Type, "_call") && value.Status != "completed" {
					return nil, "", nil
				}
			}
		}
	}
	after, err := file.Stat()
	if err != nil || !metadata || result == nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, "", nil
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || current.Mode().Perm()&0002 != 0 {
		return nil, "", nil
	}
	if reconcileInput {
		if followups == 0 {
			return nil, "", nil
		}
		// A changed input settles as a failed execution, never the original task's success.
		result.State, result.Summary = "failed", "SESSION_SCOPE_CHANGED_STOPPED"
	}
	return result, hex.EncodeToString(hash.Sum(nil)), commands
}

func (s Session) ReconcileCompletion(key string, status execrecord.Status, state *execrecord.Lifecycle, path string) (execrecord.Status, bool, error) {
	if state.Executor != "codex" || (state.State != "unknown" && state.State != "busy") || state.LaunchKey != key || state.Binding.ProviderID != status.Binding.ProviderID {
		return status, false, nil
	}
	dir, _ := s.Host.Directory(key)
	var spec execrecord.Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Executor != "codex" {
		return status, false, nil
	}
	untracked := untrackedCodexLaunch(state, spec, key) && state.Binding.ResourceID() == status.Binding.ResourceID() && state.Binding.PID == status.Binding.PID && state.Binding.Directory == status.Binding.Directory
	if !untracked && execrecord.Hash(execrecord.SessionPrompt(dir, spec)) != state.PromptHash {
		return status, false, nil
	}
	_, cancelErr := os.Stat(filepath.Join(dir, "cancel.json"))
	if cancelErr == nil && !untracked {
		switch state.UnknownReason {
		case "", "SESSION_INTERRUPTED", "SESSION_STOP_UNCONFIRMED", "SESSION_COMPLETION_MISMATCH":
		default:
			return status, false, nil
		}
	}
	var result *execrecord.Result
	var evidence string
	var commands map[string]int64
	if untracked {
		result, evidence, commands = codexUntrackedLaunchStop(*status.Binding, dir, spec)
	} else {
		result, evidence, commands = codexObservedOutcome(*status.Binding, state.TurnID, state.PromptHash, cancelErr == nil, false)
	}
	if result == nil || !process.Stopped(*status.Binding) {
		return status, false, nil
	}
	if len(state.Tools) != 0 {
		for tool := range state.Tools {
			if strings.HasPrefix(tool, "subagent:") {
				return status, false, nil
			}
		}
		completed := true
		for tool := range state.Tools {
			completed = completed && commands[tool] > 0 && commands[tool] <= result.FinishedMS
		}
		if !completed {
			var interrupt execrecord.Interrupt
			if result.State != "cancelled" || journal.Read(filepath.Join(dir, "interrupt-request.json"), &interrupt) != nil || !interrupt.Delivered || interrupt.ResourceID != status.Binding.ResourceID() || interrupt.ProviderID != state.Binding.ProviderID || interrupt.TurnID != state.TurnID || interrupt.PromptHash != state.PromptHash {
				return status, false, nil
			}
		}
	}
	stopped := true
	result.InputStopped, result.OutcomeKnown = &stopped, &stopped
	if _, err := os.Stat(filepath.Join(dir, "cancel.json")); err == nil {
		result.State, result.Summary = "cancelled", "Session task stopped after cancellation request"
	}
	sourceTurn := state.TurnID
	if untracked {
		// This is a stopped launch window, not success of the stale authenticated turn.
		sourceTurn = ""
		result.StopEvidence = evidence
	}
	proof := execrecord.CompletionSource{ProviderID: state.Binding.ProviderID, TurnID: sourceTurn, TranscriptSHA256: evidence, FinishedMS: result.FinishedMS}
	proofPath := filepath.Join(dir, "completion-source.json")
	var prior execrecord.CompletionSource
	if err := journal.Read(proofPath, &prior); errors.Is(err, os.ErrNotExist) {
		if err := journal.Write(proofPath, proof); err != nil {
			return status, false, err
		}
	} else if err != nil {
		return status, false, err
	} else if prior != proof {
		return status, false, fmt.Errorf("SESSION_COMPLETION_EVIDENCE_CHANGED")
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return status, false, err
	}
	state.State, state.LaunchKey, state.Tools = "idle", "", map[string]bool{}
	state.CompletedKey, state.EndedIdle = key, false
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(path, state); err != nil {
		return status, false, err
	}
	status.State, status.Result = result.State, result
	return status, true, nil
}

func ownedTranscriptPath(binding execrecord.SessionBinding) (string, os.FileInfo) {
	if !execrecord.ConversationID.MatchString(binding.ProviderID) {
		return "", nil
	}
	home := binding.ProviderHome
	if home == "" {
		home = os.Getenv("CODEX_HOME")
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", nil
		}
		home = filepath.Join(userHome, ".codex")
	}
	root, err := filepath.EvalSymlinks(filepath.Join(home, "sessions"))
	if err != nil {
		return "", nil
	}
	paths, err := filepath.Glob(filepath.Join(root, "*", "*", "*", "rollout-*-"+binding.ProviderID+".jsonl"))
	if err != nil || len(paths) != 1 {
		return "", nil
	}
	path := paths[0]
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return "", nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0002 != 0 || info.Size() > maxCodexTranscriptBytes {
		return "", nil
	}
	if !fsguard.OwnedByCurrentUser(info) {
		return "", nil
	}
	return path, info
}
