package mcode

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	provider "github.com/ybz21/Roami/internal/agent/mcode"
)

func TranscriptTail(binding record.SessionBinding) (record.TranscriptTail, error) {
	unavailable := fmt.Errorf("ROLLOVER_TRANSCRIPT_UNAVAILABLE")
	if !bindingValid(binding) {
		return record.TranscriptTail{}, unavailable
	}
	session, err := provider.Lookup(binding.ProviderHome, binding.ProviderID)
	if err != nil || session.Directory != binding.Directory || session.Status != "idle" {
		return record.TranscriptTail{}, unavailable
	}
	rows, _, err := provider.Display(binding.ProviderHome, binding.ProviderID, 0, 0, 30)
	if err != nil || len(rows) == 0 {
		return record.TranscriptTail{}, unavailable
	}
	var text []string
	for _, row := range rows {
		if row.Role != "assistant" {
			continue
		}
		var msg struct {
			Text   string `json:"msg_content"`
			Reason string `json:"finish_reason"`
		}
		if json.Unmarshal(row.Data, &msg) == nil && msg.Reason == "stop" && strings.TrimSpace(msg.Text) != "" {
			text = append(text, output.Truncate(msg.Text, 550))
		}
	}
	if len(text) == 0 {
		return record.TranscriptTail{}, unavailable
	}
	out := strings.Join(text[max(0, len(text)-6):], "\n\n")
	raw, err := json.Marshal(rows)
	if err != nil {
		return record.TranscriptTail{}, unavailable
	}
	return record.TranscriptTail{SHA256: record.Hash(string(raw)), Start: rows[0].Row, End: rows[len(rows)-1].Row, Text: out}, nil
}
