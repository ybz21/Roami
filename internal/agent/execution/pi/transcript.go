package pi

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
	"regexp"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/output"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

const (
	maxPiTranscriptBytes = 256 << 20
	tailPrecheckBytes    = 256 << 10
	SettlementEntryType  = "roami.settlement"
)

// Pi CLI accepts alphanumeric start/end with internal letters, numbers, '.', '_', and '-'.
var conversationIDPattern = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9._-]{0,126}[A-Za-z0-9])?$`)

// ValidConversationID checks Pi's session ID syntax and rejects path traversal sequences.
func ValidConversationID(id string) bool {
	return conversationIDPattern.MatchString(id) && !strings.Contains(id, "..")
}

type transcriptEntry struct {
	Type       string          `json:"type"`
	ID         string          `json:"id"`
	ParentID   string          `json:"parentId"`
	Timestamp  string          `json:"timestamp"`
	Cwd        string          `json:"cwd"`
	CustomType string          `json:"customType"`
	Data       json.RawMessage `json:"data"`
	Message    json.RawMessage `json:"message"`
}

type settlementData struct {
	Version    int    `json:"version"`
	SessionID  string `json:"sessionId"`
	TurnID     string `json:"turnId"`
	Aborted    *bool  `json:"aborted"`
	StopReason string `json:"stopReason"`
	Outcome    string `json:"outcome"`
}

type nestedToolCallRecord struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

type nestedToolCalls struct {
	Calls    []nestedToolCallRecord `json:"calls"`
	Complete bool                   `json:"complete"`
}

type transcriptMessage struct {
	Role         string           `json:"role"`
	Content      json.RawMessage  `json:"content"`
	ToolCallID   string           `json:"toolCallId"`
	NestedCalls  *nestedToolCalls `json:"nestedCalls"`
	StopReason   string           `json:"stopReason"`
	ErrorMessage string           `json:"errorMessage"`
	Timestamp    int64            `json:"timestamp"`
}

type messagePart struct {
	Type string `json:"type"`
	Text string `json:"text"`
	ID   string `json:"id"`
}

func extractMessageTextAndToolCalls(raw json.RawMessage) (text string, toolCallIDs []string, ok bool) {
	if len(raw) == 0 {
		return "", nil, true
	}
	var plain string
	if json.Unmarshal(raw, &plain) == nil {
		return plain, nil, true
	}
	var parts []messagePart
	if json.Unmarshal(raw, &parts) != nil {
		return "", nil, false
	}
	var texts []string
	for _, part := range parts {
		switch part.Type {
		case "text":
			texts = append(texts, part.Text)
		case "toolCall":
			toolCallIDs = append(toolCallIDs, part.ID)
		}
	}
	return strings.Join(texts, "\n"), toolCallIDs, true
}

func assistantLineText(line []byte) string {
	var entry transcriptEntry
	if json.Unmarshal(line, &entry) != nil || entry.Type != "message" {
		return ""
	}
	var msg transcriptMessage
	if json.Unmarshal(entry.Message, &msg) != nil || msg.Role != "assistant" {
		return ""
	}
	text, _, ok := extractMessageTextAndToolCalls(msg.Content)
	if !ok {
		return ""
	}
	if msg.StopReason == "aborted" && strings.TrimSpace(text) == "" {
		return ""
	}
	return text
}

// TranscriptTail reads the bounded assistant tail of a verified, stopped Pi session transcript.
func TranscriptTail(binding execrecord.SessionBinding) (execrecord.TranscriptTail, error) {
	path, info := ownedTranscriptPath(binding)
	return execrecord.ReadTranscriptTail(path, info, assistantLineText)
}

// VerifyRecoveryTranscript confirms the persisted Pi session JSONL proves the recorded stopped outcome.
func VerifyRecoveryTranscript(binding *execrecord.SessionBinding, turnID, promptHash, resultState string) bool {
	if binding == nil || turnID == "" || promptHash == "" {
		return false
	}
	switch resultState {
	case "succeeded":
		result, _, _ := observedTerminal(*binding, turnID, promptHash, false, false)
		return result != nil && result.State == "succeeded"
	case "cancelled":
		result, _, _ := observedTerminal(*binding, turnID, promptHash, true, false)
		return result != nil
	case "failed":
		if result, _, _ := observedTerminal(*binding, turnID, promptHash, false, false); result != nil && result.State == "failed" {
			return true
		}
		result, _, _ := observedTerminal(*binding, turnID, promptHash, false, true)
		return result != nil && result.State == "failed"
	default:
		return false
	}
}

func entryTimestampMS(entryTS string, messageMS int64) int64 {
	if entryTS != "" {
		if stamp, err := time.Parse(time.RFC3339Nano, entryTS); err == nil && !stamp.IsZero() {
			return stamp.UnixMilli()
		}
	}
	if messageMS > 0 {
		return messageMS
	}
	return 0
}

func parseSettlementEntry(entry transcriptEntry) (settlementData, bool) {
	if entry.Type != "custom" || entry.CustomType != SettlementEntryType {
		return settlementData{}, false
	}
	var data settlementData
	if json.Unmarshal(entry.Data, &data) != nil {
		return settlementData{}, false
	}
	if data.Version != 1 || data.SessionID == "" || data.TurnID == "" || data.Aborted == nil {
		return settlementData{}, false
	}
	return data, true
}

// tailHasSettlementMarker avoids full-file scans while Pi is actively streaming non-settled records.
func tailHasSettlementMarker(file *os.File, size int64, sessionID, turnID string, reconcileInput bool) bool {
	if size <= 0 {
		return false
	}
	n := min(size, tailPrecheckBytes)
	tail := make([]byte, n)
	if _, err := file.ReadAt(tail, size-n); err != nil || tail[len(tail)-1] != '\n' {
		return false
	}
	trimmed := bytes.TrimRight(tail, " \t\r\n")
	if len(trimmed) == 0 {
		return false
	}
	line := trimmed[bytes.LastIndexByte(trimmed, '\n')+1:]
	var last transcriptEntry
	if json.Unmarshal(line, &last) != nil {
		return false
	}
	data, ok := parseSettlementEntry(last)
	if !ok || data.SessionID != sessionID {
		return false
	}
	if !reconcileInput && data.TurnID != turnID {
		return false
	}
	return true
}

func summaryOr(fallback, candidate string) string {
	if strings.TrimSpace(candidate) != "" {
		return output.Truncate(candidate, 32000)
	}
	return fallback
}

func observedTerminal(binding execrecord.SessionBinding, turnID, promptHash string, cancelled, reconcileInput bool) (*execrecord.Result, string, map[string]int64) {
	if !ValidConversationID(binding.ProviderID) || turnID == "" || promptHash == "" {
		return nil, "", nil
	}
	path, info := ownedTranscriptPath(binding)
	if info == nil || info.Size() == 0 {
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
	if !tailHasSettlementMarker(file, info.Size(), binding.ProviderID, turnID, reconcileInput) {
		return nil, "", nil
	}
	if _, err = file.Seek(0, io.SeekStart); err != nil {
		return nil, "", nil
	}

	hash := sha256.New()
	limited := io.LimitReader(file, maxPiTranscriptBytes+1)
	reader := bufio.NewReaderSize(io.TeeReader(limited, hash), 64<<10)

	var totalBytes int64
	headerSeen := false
	entries := map[string]transcriptEntry{}
	leaf := ""

	for {
		line, readErr := reader.ReadBytes('\n')
		if len(line) > 0 {
			totalBytes += int64(len(line))
			if totalBytes > maxPiTranscriptBytes {
				return nil, "", nil
			}
			// Reject partially written trailing lines so reconciliation only trusts complete JSONL records.
			if line[len(line)-1] != '\n' {
				return nil, "", nil
			}
			trimmed := strings.TrimSpace(string(line))
			if trimmed == "" {
				if errors.Is(readErr, io.EOF) {
					break
				}
				continue
			}
			var entry transcriptEntry
			if json.Unmarshal([]byte(trimmed), &entry) != nil || entry.Type == "" {
				return nil, "", nil
			}
			if !headerSeen {
				if entry.Type != "session" || entry.ID != binding.ProviderID {
					return nil, "", nil
				}
				canonicalDir, dirErr := execrecord.CanonicalDirectory(entry.Cwd)
				if dirErr != nil || canonicalDir != binding.Directory {
					return nil, "", nil
				}
				headerSeen = true
			} else if entry.Type != "session" {
				if entry.ID == "" {
					return nil, "", nil
				}
				if _, dup := entries[entry.ID]; dup {
					return nil, "", nil
				}
				entries[entry.ID] = entry
				leaf = entry.ID
			}
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return nil, "", nil
		}
	}
	if !headerSeen || leaf == "" {
		return nil, "", nil
	}

	// Reconstruct the active branch from leaf to root; fail closed on cycles or broken links.
	branch := make([]transcriptEntry, 0, len(entries))
	visited := make(map[string]bool, len(entries))
	cursor := leaf
	for cursor != "" {
		if visited[cursor] {
			return nil, "", nil
		}
		entry, ok := entries[cursor]
		if !ok {
			return nil, "", nil
		}
		visited[cursor] = true
		branch = append(branch, entry)
		cursor = entry.ParentID
	}
	for i, j := 0, len(branch)-1; i < j; i, j = i+1, j-1 {
		branch[i], branch[j] = branch[j], branch[i]
	}

	finalIdx := len(branch) - 1
	finalSettlement, ok := parseSettlementEntry(branch[finalIdx])
	if !ok || finalSettlement.SessionID != binding.ProviderID {
		return nil, "", nil
	}

	// Bind strictly to the unique settlement marker carrying turnID on the active branch.
	targetIdx := -1
	var targetSettlement settlementData
	prevSettlementIdx := -1
	for i, entry := range branch {
		if entry.Type != "custom" || entry.CustomType != SettlementEntryType {
			continue
		}
		data, valid := parseSettlementEntry(entry)
		if !valid {
			return nil, "", nil
		}
		if data.SessionID == binding.ProviderID && data.TurnID == turnID {
			if targetIdx >= 0 {
				return nil, "", nil
			}
			targetIdx = i
			targetSettlement = data
		} else if targetIdx < 0 {
			prevSettlementIdx = i
		}
	}
	if targetIdx < 0 {
		return nil, "", nil
	}
	if !reconcileInput && targetIdx != finalIdx {
		return nil, "", nil
	}

	// Locate the initial user message of this bound turn and verify it against promptHash.
	userIdx := -1
	var matchedUserMS int64
	for i := prevSettlementIdx + 1; i < targetIdx; i++ {
		if branch[i].Type != "message" {
			continue
		}
		var msg transcriptMessage
		if json.Unmarshal(branch[i].Message, &msg) != nil || msg.Role != "user" {
			continue
		}
		text, _, textOK := extractMessageTextAndToolCalls(msg.Content)
		if !textOK {
			return nil, "", nil
		}
		if execrecord.Hash(text) != promptHash {
			return nil, "", nil
		}
		userIdx = i
		matchedUserMS = entryTimestampMS(branch[i].Timestamp, msg.Timestamp)
		break
	}
	if userIdx < 0 {
		return nil, "", nil
	}

	followups := 0
	calls := map[string]bool{}
	toolCompletedAt := map[string]int64{}
	hasAssistant := false
	assistantText := ""
	stopReason := ""
	errorMessage := ""
	var finishedMS int64

	for _, entry := range branch[userIdx+1 : finalIdx] {
		if entry.Type != "message" {
			continue
		}
		var msg transcriptMessage
		if json.Unmarshal(entry.Message, &msg) != nil {
			return nil, "", nil
		}
		switch msg.Role {
		case "user":
			if !reconcileInput {
				return nil, "", nil
			}
			followups++
			hasAssistant, assistantText, stopReason, errorMessage, finishedMS = false, "", "", "", 0
		case "assistant":
			text, toolCallIDs, textOK := extractMessageTextAndToolCalls(msg.Content)
			if !textOK {
				return nil, "", nil
			}
			for _, id := range toolCallIDs {
				if id == "" || calls[id] {
					return nil, "", nil
				}
				calls[id] = true
			}
			ts := entryTimestampMS(entry.Timestamp, msg.Timestamp)
			if ts <= 0 {
				return nil, "", nil
			}
			hasAssistant = true
			assistantText = text
			stopReason = msg.StopReason
			errorMessage = msg.ErrorMessage
			finishedMS = ts
		case "toolResult":
			if msg.ToolCallID == "" || !calls[msg.ToolCallID] {
				return nil, "", nil
			}
			delete(calls, msg.ToolCallID)
			ts := entryTimestampMS(entry.Timestamp, msg.Timestamp)
			if ts > 0 {
				toolCompletedAt[msg.ToolCallID] = ts
			}
			if msg.NestedCalls != nil {
				for _, nested := range msg.NestedCalls.Calls {
					if nested.Status == "unfinished" {
						return nil, "", nil
					}
					if nested.ID != "" && (nested.Status == "ok" || nested.Status == "error") && ts > 0 {
						toolCompletedAt[nested.ID] = ts
						toolCompletedAt["nested:"+msg.ToolCallID+":"+nested.ID] = ts
					}
				}
			}
		}
	}

	if len(calls) != 0 {
		return nil, "", nil
	}

	settledMS := max(finishedMS, entryTimestampMS(branch[finalIdx].Timestamp, 0))
	if settledMS <= 0 {
		settledMS = matchedUserMS
	}
	if settledMS <= 0 {
		return nil, "", nil
	}

	var result *execrecord.Result
	switch {
	case reconcileInput:
		if followups == 0 {
			return nil, "", nil
		}
		if !*finalSettlement.Aborted {
			if !hasAssistant || stopReason != finalSettlement.StopReason {
				return nil, "", nil
			}
			switch stopReason {
			case "stop", "error", "aborted", "length", "deferred":
			default:
				return nil, "", nil
			}
		}
		// A changed input settles as a failed execution, never the original task's success.
		result = &execrecord.Result{
			State:      "failed",
			ErrorCode:  "SESSION_SCOPE_CHANGED_STOPPED",
			Summary:    "SESSION_SCOPE_CHANGED_STOPPED",
			FinishedMS: settledMS,
		}
	case cancelled:
		if !*targetSettlement.Aborted {
			if hasAssistant && stopReason != targetSettlement.StopReason {
				return nil, "", nil
			}
			switch targetSettlement.StopReason {
			case "aborted", "stop", "error", "length", "deferred":
			default:
				return nil, "", nil
			}
		}
		result = &execrecord.Result{
			State:      "cancelled",
			Summary:    "Session task stopped after cancellation request",
			FinishedMS: settledMS,
		}
	default:
		if *targetSettlement.Aborted || !hasAssistant || stopReason != targetSettlement.StopReason {
			return nil, "", nil
		}
		switch stopReason {
		case "stop":
			if targetSettlement.Outcome != "succeeded" || strings.TrimSpace(assistantText) == "" {
				return nil, "", nil
			}
			result = &execrecord.Result{
				State:      "succeeded",
				Summary:    output.Truncate(assistantText, 32000),
				FinishedMS: settledMS,
			}
		case "error":
			if targetSettlement.Outcome != "failed" {
				return nil, "", nil
			}
			result = &execrecord.Result{
				State:      "failed",
				ErrorCode:  "PI_TURN_ERROR",
				Summary:    summaryOr("PI_TURN_ERROR", errorMessage),
				FinishedMS: settledMS,
			}
		case "length":
			if targetSettlement.Outcome != "length" {
				return nil, "", nil
			}
			result = &execrecord.Result{
				State:      "failed",
				ErrorCode:  "PI_OUTPUT_LIMIT_REACHED",
				Summary:    summaryOr("PI_OUTPUT_LIMIT_REACHED", assistantText),
				FinishedMS: settledMS,
			}
		case "deferred":
			if targetSettlement.Outcome != "deferred" {
				return nil, "", nil
			}
			result = &execrecord.Result{
				State:      "failed",
				ErrorCode:  "PI_RESPONSE_DEFERRED",
				Summary:    "PI_RESPONSE_DEFERRED",
				FinishedMS: settledMS,
			}
		default:
			return nil, "", nil
		}
	}

	after, err := file.Stat()
	if err != nil || after.Size() != info.Size() || !after.ModTime().Equal(info.ModTime()) {
		return nil, "", nil
	}
	current, err := os.Lstat(path)
	if err != nil || !os.SameFile(info, current) || current.Mode().Perm()&0002 != 0 {
		return nil, "", nil
	}
	return result, hex.EncodeToString(hash.Sum(nil)), toolCompletedAt
}

func ownedTranscriptPath(binding execrecord.SessionBinding) (string, os.FileInfo) {
	if !ValidConversationID(binding.ProviderID) {
		return "", nil
	}
	home := binding.ProviderHome
	if home == "" {
		home = strings.TrimSpace(os.Getenv("PI_CODING_AGENT_DIR"))
	}
	if home == "" {
		userHome, err := os.UserHomeDir()
		if err != nil {
			return "", nil
		}
		home = filepath.Join(userHome, ".pi", "agent")
	}
	root, err := filepath.EvalSymlinks(filepath.Join(home, "sessions"))
	if err != nil {
		return "", nil
	}
	seen := map[string]bool{}
	var matches []string
	for _, pattern := range []string{
		filepath.Join(root, "*_"+binding.ProviderID+".jsonl"),
		filepath.Join(root, "*", "*_"+binding.ProviderID+".jsonl"),
	} {
		paths, globErr := filepath.Glob(pattern)
		if globErr != nil {
			return "", nil
		}
		for _, candidate := range paths {
			if !seen[candidate] {
				seen[candidate] = true
				matches = append(matches, candidate)
			}
		}
	}
	if len(matches) != 1 {
		return "", nil
	}
	path := matches[0]
	resolved, err := filepath.EvalSymlinks(path)
	if err != nil || resolved != path {
		return "", nil
	}
	rel, err := filepath.Rel(root, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", nil
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0002 != 0 || info.Size() > maxPiTranscriptBytes {
		return "", nil
	}
	if !fsguard.OwnedByCurrentUser(info) {
		return "", nil
	}
	return path, info
}
