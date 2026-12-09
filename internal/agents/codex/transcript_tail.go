package codex

import (
	"encoding/json"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TranscriptTail(binding record.SessionBinding) (record.TranscriptTail, error) {
	path, info := ownedTranscriptPath(binding)
	return record.ReadTranscriptTail(path, info, func(line []byte) string {
		var entry codexRecord
		var payload codexPayload
		if json.Unmarshal(line, &entry) != nil || entry.Type != "response_item" ||
			json.Unmarshal(entry.Payload, &payload) != nil || payload.Type != "message" || payload.Role != "assistant" {
			return ""
		}
		var text []string
		for _, item := range payload.Content {
			if item.Type == "output_text" {
				text = append(text, item.Text)
			}
		}
		return strings.Join(text, "\n")
	})
}
