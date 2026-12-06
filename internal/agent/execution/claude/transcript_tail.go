package claude

import (
	"encoding/json"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TranscriptTail(binding record.SessionBinding) (record.TranscriptTail, error) {
	path, info := ownedClaudeTranscriptPath(binding)
	return record.ReadTranscriptTail(path, info, func(line []byte) string {
		var entry struct {
			Type      string `json:"type"`
			Sidechain bool   `json:"isSidechain"`
			SessionID string `json:"sessionId"`
			Directory string `json:"cwd"`
			Message   struct {
				Role    string `json:"role"`
				Content []struct {
					Type string `json:"type"`
					Text string `json:"text"`
				} `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &entry) != nil || entry.Type != "assistant" || entry.Sidechain ||
			entry.SessionID != binding.ProviderID || entry.Directory != binding.Directory || entry.Message.Role != "assistant" {
			return ""
		}
		var text []string
		for _, item := range entry.Message.Content {
			if item.Type == "text" {
				text = append(text, item.Text)
			}
		}
		return strings.Join(text, "\n")
	})
}
