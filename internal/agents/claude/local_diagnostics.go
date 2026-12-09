package claude

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"strings"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func claudeLocalCommand(text, name string) (string, bool) {
	lines := strings.SplitN(text, "\n", 3)
	if len(lines) != 3 || lines[0] != "<command-name>/"+name+"</command-name>" ||
		strings.TrimSpace(lines[1]) != "<command-message>"+name+"</command-message>" {
		return "", false
	}
	args, ok := strings.CutPrefix(strings.TrimSpace(lines[2]), "<command-args>")
	if !ok {
		return "", false
	}
	return strings.CutSuffix(args, "</command-args>")
}

// Only complete local diagnostics may follow a settled, unchanged managed refusal.
func claudeLocalDiagnosticsAfterRefusal(data []byte, binding execrecord.SessionBinding, stopDigest string) bool {
	return readClaudeLocalDiagnostics(bytes.NewReader(data), binding, stopDigest)
}

func readClaudeLocalDiagnostics(input io.Reader, binding execrecord.SessionBinding, stopDigest string) bool {
	lines := transcriptLines(input)
	if binding.ProviderID == "" || binding.Directory == "" {
		return false
	}
	digest := sha256.New()
	found := false
	for lines.Scan() {
		digest.Write(lines.Bytes())
		if hex.EncodeToString(digest.Sum(nil)) == stopDigest {
			found = true
			break
		}
	}
	if !found {
		return false
	}
	const (
		idle = iota
		compactCommand
		compactError
		contextOutput
		contextSummary
	)
	phase := idle
	parent, prompt := "", ""
	for lines.Scan() {
		var record struct {
			claudeInterruptedRecord
			Content string `json:"content"`
		}
		if json.Unmarshal(lines.Bytes(), &record) != nil || record.Sidechain || record.Compact || record.VisibleOnly ||
			record.SessionID != "" && record.SessionID != binding.ProviderID ||
			record.Cwd != "" && record.Cwd != binding.Directory {
			return false
		}
		switch record.Type {
		case "file-history-snapshot", "last-prompt", "mode", "permission-mode", "atis-latch", "cost-state":
			continue
		}
		if record.SessionID != binding.ProviderID || record.Cwd != binding.Directory || record.UUID == "" ||
			record.UUID == parent || parent != "" && record.Parent != parent {
			return false
		}
		parent = record.UUID
		local := record.Type == "system" && record.Subtype == "local_command" && !record.Meta
		var text string
		user := record.Type == "user" && record.PromptID != "" && json.Unmarshal(record.Message.Content, &text) == nil
		switch phase {
		case idle:
			if user && record.Meta && text == ClaudeLocalCommandCaveat {
				prompt, phase = record.PromptID, compactCommand
			} else if args, ok := claudeLocalCommand(record.Content, "context"); local && ok && args == "" {
				phase = contextOutput
			} else {
				return false
			}
		case compactCommand:
			if _, ok := claudeLocalCommand(text, "compact"); !user || record.Meta || record.PromptID != prompt || !ok {
				return false
			}
			phase = compactError
		case compactError:
			if !local || record.Content != "<local-command-stderr>Error during compaction: API Error: 400 MODEL_HTTP_400</local-command-stderr>" {
				return false
			}
			phase = idle
		case contextOutput:
			if !local || !strings.HasPrefix(record.Content, "<local-command-stdout> \x1b[1mContext usage\x1b[22m\n") ||
				!strings.HasSuffix(record.Content, "</local-command-stdout>") {
				return false
			}
			phase = contextSummary
		case contextSummary:
			if !user || !record.Meta || !strings.HasPrefix(text, "## Context Usage\n\n**Model:** ") {
				return false
			}
			phase = idle
		}
	}
	return lines.Err() == nil && phase == idle
}
