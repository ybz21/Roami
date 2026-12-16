package antigravity

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
)

const maxAntigravityTranscriptBytes = 256 << 20

// ValidConversationID enforces Antigravity's canonical lowercase UUID conversation ID format.
func ValidConversationID(id string) bool {
	parsed, err := uuid.Parse(id)
	return err == nil && parsed.String() == id
}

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

// openVerifiedTranscript enforces mandatory canonical ProviderHome + ProviderHomeProof
// and opens transcript.jsonl through the shared descriptor-walk primitive (NOFOLLOW, owner, 0022, Nlink==1).
func openVerifiedTranscript(binding record.SessionBinding) (*agentstartup.AntigravityTranscriptFile, os.FileInfo, error) {
	if !ValidConversationID(binding.ProviderID) {
		return nil, nil, os.ErrInvalid
	}
	if binding.ProviderHome == "" || !filepath.IsAbs(binding.ProviderHome) || binding.ProviderHomeProof == "" {
		return nil, nil, os.ErrPermission
	}
	canonical, err := record.CanonicalDirectory(binding.ProviderHome)
	if err != nil || canonical != binding.ProviderHome {
		return nil, nil, os.ErrPermission
	}
	if agentlifecycle.DirectoryProof(binding.ProviderHome) != binding.ProviderHomeProof {
		return nil, nil, os.ErrPermission
	}
	tf, err := agentstartup.OpenAntigravityTranscriptInProviderHome(binding.ProviderHome, binding.ProviderID)
	if err != nil {
		return nil, nil, err
	}
	info, err := tf.Stat()
	if err != nil || info.Size() <= 0 || info.Size() > maxAntigravityTranscriptBytes {
		_ = tf.Close()
		return nil, nil, os.ErrPermission
	}
	return tf, info, nil
}

func transcriptUnchanged(binding record.SessionBinding, original *agentstartup.AntigravityTranscriptFile, info os.FileInfo) bool {
	latest, latestInfo, err := openVerifiedTranscript(binding)
	if err != nil {
		return false
	}
	_ = latest.Close()
	return latest.Device == original.Device &&
		latest.Inode == original.Inode &&
		latestInfo.Size() == info.Size() &&
		latestInfo.ModTime().Equal(info.ModTime())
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

// TranscriptTail reads the bounded assistant tail from a stopped Antigravity transcript
// using the same verified descriptor-walk and mandatory ProviderHomeProof checks.
func TranscriptTail(binding record.SessionBinding) (record.TranscriptTail, error) {
	unavailable := fmt.Errorf("ROLLOVER_TRANSCRIPT_UNAVAILABLE")
	tf, info, err := openVerifiedTranscript(binding)
	if err != nil {
		return record.TranscriptTail{}, unavailable
	}
	defer tf.Close()

	end := info.Size()
	start := max(int64(0), end-(256<<10))
	data := make([]byte, end-start)
	if _, err := tf.ReadAt(data, start); err != nil || len(data) == 0 || data[len(data)-1] != '\n' {
		return record.TranscriptTail{}, unavailable
	}
	if start > 0 {
		cut := bytes.IndexByte(data, '\n') + 1
		if cut <= 0 || cut > len(data) {
			return record.TranscriptTail{}, unavailable
		}
		start += int64(cut)
		data = data[cut:]
	}
	if !transcriptUnchanged(binding, tf, info) {
		return record.TranscriptTail{}, unavailable
	}
	lines := bytes.Split(data, []byte{'\n'})
	var excerpts []string
	for i := len(lines) - 1; i >= 0 && len(excerpts) < 6; i-- {
		var step antigravityStep
		if json.Unmarshal(lines[i], &step) != nil || step.Type != "PLANNER_RESPONSE" || step.Status != "DONE" {
			continue
		}
		if text := strings.TrimSpace(step.Content); text != "" {
			excerpts = append(excerpts, output.Truncate(text, 550))
		}
	}
	if len(excerpts) == 0 {
		return record.TranscriptTail{}, unavailable
	}
	for i, j := 0, len(excerpts)-1; i < j; i, j = i+1, j-1 {
		excerpts[i], excerpts[j] = excerpts[j], excerpts[i]
	}
	return record.TranscriptTail{SHA256: record.Hash(string(data)), Start: start, End: end, Text: strings.Join(excerpts, "\n\n")}, nil
}

// TranscriptOutcome verifies read-only turn completion evidence from agy's transcript.jsonl.
// Any missing proof, unsafe permissions, incomplete write, running step, pending tool call,
// or subsequent user turn fails closed.
func TranscriptOutcome(binding record.SessionBinding, turnID, promptHash string, cancelled bool) (*record.Result, string) {
	if !ValidConversationID(binding.ProviderID) || turnID == "" || promptHash == "" {
		return nil, ""
	}
	tf, info, err := openVerifiedTranscript(binding)
	if err != nil {
		return nil, ""
	}
	defer tf.Close()

	var tailByte [1]byte
	if _, err := tf.ReadAt(tailByte[:], info.Size()-1); err != nil || tailByte[0] != '\n' {
		return nil, ""
	}
	if _, err := tf.Seek(0, io.SeekStart); err != nil {
		return nil, ""
	}

	wantStep, hasStepTurn := parseStepTurnID(turnID)
	hash := sha256.New()
	limited := &io.LimitedReader{R: io.TeeReader(tf.File, hash), N: maxAntigravityTranscriptBytes + 1}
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
	if !transcriptUnchanged(binding, tf, info) {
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
