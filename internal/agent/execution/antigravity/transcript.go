package antigravity

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	"github.com/ybz21/Roami/internal/fsguard"
)

const maxAntigravityTranscriptBytes = 256 << 20

type antigravityStep struct {
	StepIndex int    `json:"step_index"`
	Source    string `json:"source"`
	Type      string `json:"type"`
	Status    string `json:"status"`
	Content   string `json:"content"`
	Error     string `json:"error"`
	Created   string `json:"created_at"`
	ToolCalls []struct {
		Name string `json:"name"`
	} `json:"tool_calls"`
}

func ownedTranscriptPath(binding record.SessionBinding) (string, os.FileInfo) {
	if !agent.ValidAntigravityConversationID(binding.ProviderID) {
		return "", nil
	}
	home := binding.ProviderHome
	if home != "" && binding.ProviderHomeProof != "" && agentlifecycle.DirectoryProof(home) != binding.ProviderHomeProof {
		return "", nil
	}
	if home == "" {
		home = agent.AntigravityHomeDir()
	}
	if home == "" {
		return "", nil
	}
	brainRoot, err := filepath.EvalSymlinks(filepath.Join(home, "brain"))
	if err != nil {
		return "", nil
	}
	path := filepath.Join(brainRoot, binding.ProviderID, ".system_generated", "logs", "transcript.jsonl")
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return "", nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0002 != 0 || info.Size() == 0 || info.Size() > maxAntigravityTranscriptBytes {
		return "", nil
	}
	if !fsguard.OwnedByCurrentUser(info) {
		return "", nil
	}
	return path, info
}

func stripUserRequest(content string) string {
	if body, ok := strings.CutPrefix(content, "<USER_REQUEST>\n"); ok {
		if end := strings.LastIndex(body, "\n</USER_REQUEST>"); end >= 0 {
			return body[:end]
		}
		return body
	}
	return content
}

func parseStepTurnID(turnID string) (int, bool) {
	raw, ok := strings.CutPrefix(turnID, "step-")
	if !ok || raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 || strconv.Itoa(n) != raw {
		return 0, false
	}
	return n, true
}

// TranscriptTail reads the bounded assistant tail from a stopped Antigravity transcript.
func TranscriptTail(binding record.SessionBinding) (record.TranscriptTail, error) {
	path, info := ownedTranscriptPath(binding)
	return record.ReadTranscriptTail(path, info, func(line []byte) string {
		var step antigravityStep
		if json.Unmarshal(line, &step) != nil || step.Type != "PLANNER_RESPONSE" || step.Status != "DONE" {
			return ""
		}
		return step.Content
	})
}

// TranscriptOutcome verifies read-only turn completion evidence from agy's transcript.jsonl.
// Any incomplete write, running step, pending tool call, or subsequent user turn fails closed.
func TranscriptOutcome(binding record.SessionBinding, turnID, promptHash string, cancelled bool) (*record.Result, string) {
	if !agent.ValidAntigravityConversationID(binding.ProviderID) || turnID == "" || promptHash == "" {
		return nil, ""
	}
	path, info := ownedTranscriptPath(binding)
	if info == nil {
		return nil, ""
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, ""
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return nil, ""
	}
	var tailByte [1]byte
	if _, err := file.ReadAt(tailByte[:], info.Size()-1); err != nil || tailByte[0] != '\n' {
		return nil, ""
	}
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		return nil, ""
	}

	wantStep, hasStepTurn := parseStepTurnID(turnID)
	hash := sha256.New()
	limited := &io.LimitedReader{R: io.TeeReader(file, hash), N: maxAntigravityTranscriptBytes + 1}
	reader := bufio.NewReaderSize(limited, 64<<10)

	matched := false
	followedByLaterTurn := false
	running := false
	pendingTools := 0
	finalAnswer := false
	errored := false
	assistant := ""
	errText := ""
	var finishedMS int64

	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			trimmed := bytes.TrimSpace(line)
			if len(trimmed) > 0 {
				var step antigravityStep
				if json.Unmarshal(trimmed, &step) != nil {
					return nil, ""
				}
				switch step.Type {
				case "USER_INPUT":
					if step.Status == "DONE" {
						if matched {
							followedByLaterTurn = true
							continue
						}
						prompt := stripUserRequest(step.Content)
						if record.Hash(prompt) == promptHash && (!hasStepTurn || step.StepIndex == wantStep) {
							matched = true
							running = false
							pendingTools = 0
							finalAnswer = false
							errored = false
							assistant = ""
							errText = ""
							if ts := parseStepTimeMS(step.Created); ts > 0 {
								finishedMS = ts
							}
						}
					} else if matched && !followedByLaterTurn && isActiveStepStatus(step.Status) {
						running = true
						finalAnswer = false
					}
				case "PLANNER_RESPONSE":
					if !matched || followedByLaterTurn {
						continue
					}
					if ts := parseStepTimeMS(step.Created); ts > 0 {
						finishedMS = ts
					}
					switch {
					case isActiveStepStatus(step.Status):
						running = true
						finalAnswer = false
					case isTerminalErrorStatus(step.Status):
						running = false
						errored = true
						finalAnswer = false
						if strings.TrimSpace(step.Error) != "" {
							errText = step.Error
						} else if strings.TrimSpace(step.Content) != "" {
							errText = step.Content
						}
					case step.Status == "DONE":
						running = false
						toolCount := 0
						for _, call := range step.ToolCalls {
							if call.Name != "" {
								toolCount++
							}
						}
						if toolCount > 0 {
							pendingTools += toolCount
							finalAnswer = false
						} else if strings.TrimSpace(step.Content) != "" {
							assistant = step.Content
							finalAnswer = pendingTools == 0 && !errored
						} else {
							finalAnswer = false
						}
					default:
						running = true
						finalAnswer = false
					}
				case "GENERIC":
					if !matched || followedByLaterTurn {
						continue
					}
					if ts := parseStepTimeMS(step.Created); ts > 0 {
						finishedMS = ts
					}
					switch {
					case isActiveStepStatus(step.Status):
						running = true
						finalAnswer = false
					case step.Status == "DONE" || step.Status == "ERROR" || step.Status == "FAILED":
						running = false
						if pendingTools > 0 {
							pendingTools--
						}
						finalAnswer = false
					default:
						running = true
						finalAnswer = false
					}
				case "ERROR_MESSAGE":
					if !matched || followedByLaterTurn {
						continue
					}
					if ts := parseStepTimeMS(step.Created); ts > 0 {
						finishedMS = ts
					}
					running = false
					errored = true
					finalAnswer = false
					if strings.TrimSpace(step.Error) != "" {
						errText = step.Error
					} else if strings.TrimSpace(step.Content) != "" {
						errText = step.Content
					}
				default:
					if matched && !followedByLaterTurn && isActiveStepStatus(step.Status) {
						running = true
						finalAnswer = false
					}
				}
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, ""
		}
	}
	if limited.N == 0 {
		return nil, ""
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || current.Size() != info.Size() || !current.ModTime().Equal(info.ModTime()) {
		return nil, ""
	}
	if !matched || followedByLaterTurn || running || pendingTools != 0 {
		return nil, ""
	}
	if finishedMS == 0 {
		finishedMS = info.ModTime().UnixMilli()
	}
	evidence := hex.EncodeToString(hash.Sum(nil))
	if cancelled {
		if !finalAnswer && !errored {
			return nil, ""
		}
		return &record.Result{
			State:      "cancelled",
			Summary:    "Session task stopped after cancellation request",
			FinishedMS: finishedMS,
		}, evidence
	}
	if errored {
		summary := strings.TrimSpace(errText)
		if summary == "" {
			summary = "ANTIGRAVITY_TURN_FAILED"
		}
		return &record.Result{
			State:      "failed",
			Summary:    output.Truncate(summary, 32000),
			FinishedMS: finishedMS,
		}, evidence
	}
	if !finalAnswer {
		return nil, ""
	}
	return &record.Result{
		State:      "succeeded",
		Summary:    output.Truncate(assistant, 32000),
		FinishedMS: finishedMS,
	}, evidence
}

// VerifyRecoveryTranscript confirms the prior Antigravity turn settled cleanly before resume.
func VerifyRecoveryTranscript(binding record.SessionBinding, turnID, promptHash, resultState string) bool {
	outcome, _ := TranscriptOutcome(binding, turnID, promptHash, resultState == "cancelled")
	return outcome != nil && outcome.State == resultState
}

func isActiveStepStatus(status string) bool {
	return status == "RUNNING" || status == "PENDING"
}

func isTerminalErrorStatus(status string) bool {
	return status == "ERROR" || status == "FAILED" || status == "CANCELLED"
}

func parseStepTimeMS(raw string) int64 {
	if raw == "" {
		return 0
	}
	at, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil || at.IsZero() {
		return 0
	}
	return at.UnixMilli()
}
