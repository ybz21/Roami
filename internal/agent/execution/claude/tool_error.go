package claude

import (
	"encoding/json"
	"strings"
	"time"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

type claudeToolErrorState struct {
	Discarded        bool
	Tools            map[string]string
	Report           *execrecord.ReportedToolError
	Activity         execrecord.NativeToolActivity
	ClassifierErrors map[string]int
	Incomplete       bool
}

func classifierUnavailable(text, tool string) bool {
	model, rest, found := strings.Cut(text, " is temporarily unavailable (")
	if !found || model == "" || len(model) > 256 || strings.ContainsAny(model, " \r\n\t") {
		return false
	}
	reason, body, found := strings.Cut(rest, "), so auto mode cannot determine the safety of ")
	return found && (reason == "timed out" || reason == "server error") &&
		strings.HasPrefix(body, tool+" right now. Wait a moment and then try this action again.")
}

func (s *claudeToolErrorState) observe(binding execrecord.SessionBinding, turn string, record claudeReportRecord) {
	if s.Discarded {
		return
	}
	var blocks []struct {
		Type      string          `json:"type"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		ToolUseID string          `json:"tool_use_id"`
		IsError   bool            `json:"is_error"`
		Content   json.RawMessage `json:"content"`
	}
	if json.Unmarshal(record.Message.Content, &blocks) != nil {
		return
	}
	directory, ok := reportDirectory(binding.Directory, record.Cwd)
	if !ok {
		for _, block := range blocks {
			if block.Type == "tool_use" || block.Type == "tool_result" {
				s.Incomplete = true
			}
		}
		return
	}
	for _, block := range blocks {
		if record.Type == "assistant" && block.Type == "tool_use" && block.ID != "" && len(block.ID) <= 256 && block.Name != "" && len(block.Name) <= 256 {
			if s.Tools[block.ID] != "" {
				s.Incomplete = true
			}
			s.Tools[block.ID] = block.Name
			continue
		}
		if record.Type != "user" || block.Type != "tool_result" {
			continue
		}
		tool := s.Tools[block.ToolUseID]
		delete(s.Tools, block.ToolUseID)
		if tool == "" {
			s.Incomplete = true
			continue
		}
		stamp, err := time.Parse(time.RFC3339Nano, record.Timestamp)
		if err != nil || stamp.UnixMilli() <= 0 || stamp.After(time.Now().Add(time.Second)) {
			s.Incomplete = true
			continue
		}
		if stamp.UnixMilli() < s.Activity.LastToolResultMS {
			s.Incomplete = true
		}
		s.Activity.LastToolResultMS = stamp.UnixMilli()
		if !block.IsError {
			s.Activity.LastSuccessfulToolResultMS = stamp.UnixMilli()
		}
		var text string
		if !block.IsError || json.Unmarshal(block.Content, &text) != nil || !classifierUnavailable(text, tool) {
			delete(s.ClassifierErrors, tool)
			continue
		}
		s.ClassifierErrors[tool]++
		report := &execrecord.ReportedToolError{Source: "provider_transcript", Code: "CLAUDE_AUTO_CLASSIFIER_UNAVAILABLE", Tool: tool, ToolUseID: block.ToolUseID, Directory: directory, ProviderID: binding.ProviderID, PromptID: turn, ObservedMS: stamp.UnixMilli()}
		proof, _ := json.Marshal(struct {
			Report        *execrecord.ReportedToolError
			ContentSHA256 string
		}{report, execrecord.Hash(text)})
		report.SourceDigest = execrecord.Hash(string(proof))
		s.Report = report
	}
}
