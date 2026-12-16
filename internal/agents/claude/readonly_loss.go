package claude

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/fsguard"
)

const ClaudeReadonlyLossCode = "CLAUDE_READONLY_EXECUTION_LOST"

var claudeReadonlyCommand = regexp.MustCompile(`^(/[a-zA-Z0-9_./-]+) agent capability call (native_context_read|tool_list) --context (/[a-zA-Z0-9_./-]+) --call [a-zA-Z0-9_-]+ --input '([^'\r\n]*)'$`)

type claudeReadonlyScope struct {
	binary, context string
}

func claudeReadonlyPromptScope(prompt string) claudeReadonlyScope {
	var scope claudeReadonlyScope
	for _, line := range strings.Split(prompt, "\n") {
		if value, ok := strings.CutPrefix(line, "ROAMI_BIN="); ok {
			if scope.binary != "" || !filepath.IsAbs(value) || filepath.Clean(value) != value || filepath.Base(value) != "roami" {
				return claudeReadonlyScope{}
			}
			scope.binary = value
		}
		if value, ok := strings.CutPrefix(line, "ROAMI_MAIN_CONTEXT="); ok {
			if scope.context != "" || !filepath.IsAbs(value) || filepath.Clean(value) != value {
				return claudeReadonlyScope{}
			}
			scope.context = value
		}
	}
	return scope
}

func (scope claudeReadonlyScope) trusted(dataRoot string) bool {
	if filepath.Dir(scope.context) != filepath.Join(dataRoot, "agents", "capability-contexts") || filepath.Ext(scope.context) != ".json" {
		return false
	}
	info, err := os.Lstat(scope.binary)
	return err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0100 != 0 &&
		info.Mode().Perm()&0022 == 0 && fsguard.OwnedByCurrentUser(info)
}

func (scope claudeReadonlyScope) admits(block claudeInterruptedBlock) bool {
	if block.Name != "Bash" || !synchronousClaudeTool(block) {
		return false
	}
	for key := range block.Input {
		switch key {
		case "command", "description", "timeout", "run_in_background":
		default:
			return false
		}
	}
	command, _ := block.Input["command"].(string)
	match := claudeReadonlyCommand.FindStringSubmatch(command)
	if len(match) == 0 || match[1] != scope.binary || match[3] != scope.context {
		return false
	}
	var arguments map[string]json.RawMessage
	return json.Unmarshal([]byte(match[4]), &arguments) == nil && arguments != nil
}

func readClaudeReadonlyLoss(binding execrecord.SessionBinding, turn, promptHash string, since int64, scope claudeReadonlyScope, input io.Reader) (*execrecord.Result, map[string]bool) {
	scanner := bufio.NewScanner(input)
	scanner.Buffer(make([]byte, 64<<10), 64<<20)
	reachable, pending, completed := map[string]bool{}, map[string]bool{}, map[string]bool{}
	matched := false
	lastExit := int64(0)
	now := time.Now().Add(time.Second)
	for scanner.Scan() {
		var record claudeCompletionRecord
		if json.Unmarshal(bytes.TrimSpace(scanner.Bytes()), &record) != nil {
			return nil, nil
		}
		if !matched {
			if record.Type != "user" || record.PromptID != turn || ClaudeInputHash(claudeReportText(record.Message.Content), promptHash) != promptHash {
				continue
			}
			stamp, err := time.Parse(time.RFC3339Nano, record.Timestamp)
			if err != nil || stamp.UnixMilli() < since || stamp.After(now) || record.UUID == "" || record.SessionID != binding.ProviderID || record.Cwd != binding.Directory || record.Sidechain || record.Meta || record.Compact {
				return nil, nil
			}
			matched, reachable[record.UUID] = true, true
			continue
		}
		if record.Sidechain || record.Compact || record.SessionID != "" && record.SessionID != binding.ProviderID || record.Cwd != "" && record.Cwd != binding.Directory {
			return nil, nil
		}
		switch record.Type {
		case "last-prompt", "mode", "permission-mode", "atis-latch", "tools-used", "api-request-blob", "api-request", "api-request-shape", "api-request-route", "file-history-snapshot", "file-history-delta", "cost-state", "ai-title":
			continue
		case "attachment", "user", "assistant":
		default:
			return nil, nil
		}
		linked := reachable[record.Parent] || reachable[record.LogicalParent]
		if !linked || record.UUID == "" || reachable[record.UUID] || record.SessionID != binding.ProviderID || record.PromptID != "" && record.PromptID != turn {
			return nil, nil
		}
		reachable[record.UUID] = true
		if record.Type == "attachment" {
			continue
		}
		stamp, err := time.Parse(time.RFC3339Nano, record.Timestamp)
		if err != nil || stamp.UnixMilli() < since || stamp.After(now) || record.Meta || lastExit != 0 {
			return nil, nil
		}
		var blocks []struct {
			claudeInterruptedBlock
			Content json.RawMessage `json:"content"`
		}
		if json.Unmarshal(record.Message.Content, &blocks) != nil || len(blocks) == 0 {
			return nil, nil
		}
		for _, block := range blocks {
			if record.Type == "assistant" {
				switch block.Type {
				case "text", "thinking", "redacted_thinking":
				case "tool_use":
					if block.ID == "" || pending[block.ID] || completed[block.ID] || !scope.admits(block.claudeInterruptedBlock) {
						return nil, nil
					}
					pending[block.ID] = true
				default:
					return nil, nil
				}
				continue
			}
			if record.PromptID != turn || block.Type != "tool_result" || !pending[block.ToolUseID] {
				return nil, nil
			}
			delete(pending, block.ToolUseID)
			completed[block.ToolUseID] = true
			if block.IsError && bytes.Equal(block.Content, []byte(`"Exit code 137"`)) {
				lastExit = stamp.UnixMilli()
			}
		}
	}
	if scanner.Err() != nil || !matched || len(pending) != 0 || lastExit == 0 {
		return nil, nil
	}
	return &execrecord.Result{State: "failed", Summary: "SESSION_SCOPE_CHANGED_STOPPED", ErrorCode: ClaudeReadonlyLossCode, ExitCode: -1, FinishedMS: lastExit}, completed
}

func claudeReadonlyLossEvidence(binding execrecord.SessionBinding, turn, promptHash string, since int64, scope claudeReadonlyScope) (*execrecord.Result, string, map[string]bool) {
	path, info := ownedClaudeTranscriptPath(binding)
	if info == nil || turn == "" || since <= 0 || scope.binary == "" || scope.context == "" {
		return nil, "", nil
	}
	file, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return nil, "", nil
	}
	defer file.Close()
	opened, err := file.Stat()
	var end [1]byte
	if err != nil || !sameClaudeInputFile(info, opened) || info.Size() == 0 {
		return nil, "", nil
	}
	if _, err := file.ReadAt(end[:], info.Size()-1); err != nil || end[0] != '\n' {
		return nil, "", nil
	}
	digest := sha256.New()
	result, tools := readClaudeReadonlyLoss(binding, turn, promptHash, since, scope, io.TeeReader(file, digest))
	after, err := file.Stat()
	current, problem := os.Lstat(path)
	if result == nil || err != nil || problem != nil || !sameClaudeInputFile(info, after) || !sameClaudeInputFile(info, current) {
		return nil, "", nil
	}
	return result, hex.EncodeToString(digest.Sum(nil)), tools
}

func (s Session) ReadonlyLossRecoveryProven(state execrecord.Lifecycle, dir string, spec execrecord.Spec, receipt execrecord.Receipt, result execrecord.Result) bool {
	scope := claudeReadonlyPromptScope(execrecord.SessionPrompt(dir, spec))
	since, err := storedClaudeSubmissionTime(dir, spec, receipt)
	if err != nil || !scope.trusted(s.DataDir) {
		return false
	}
	proof, digest, _ := claudeReadonlyLossEvidence(state.Binding, state.TurnID, state.PromptHash, since, scope)
	return proof != nil && proof.FinishedMS == result.FinishedMS && digest == result.StopEvidence
}
