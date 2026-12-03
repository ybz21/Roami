package fixture

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

const CompletionThread = "00000000-0000-4000-8000-000000000001"

func CompletionRecords(binding execrecord.SessionBinding, turn, prompt string) []map[string]any {
	record := func(kind string, payload map[string]any) map[string]any {
		return map[string]any{"type": kind, "timestamp": "2026-10-26T11:15:35.727Z", "payload": payload}
	}
	message := func(role, text string) map[string]any {
		return record("response_item", map[string]any{"type": "message", "role": role, "phase": "final_answer", "content": []any{map[string]any{"type": "input_text", "text": text}}})
	}
	return []map[string]any{
		record("session_meta", map[string]any{"id": binding.ProviderID, "cwd": binding.Directory}),
		record("event_msg", map[string]any{"type": "task_started", "turn_id": turn}),
		message("user", prompt),
		record("response_item", map[string]any{"type": "custom_tool_call", "call_id": "call-1"}),
		record("response_item", map[string]any{"type": "custom_tool_call_output", "call_id": "call-1"}),
		message("assistant", "Verified result"),
		record("event_msg", map[string]any{"type": "task_complete", "turn_id": turn, "root_turn_id": turn, "last_agent_message": "Verified result"}),
	}
}

func SaveCompletionRecords(t *testing.T, root string, records []map[string]any) string {
	t.Helper()
	path := filepath.Join(root, "sessions", "2026", "10", "26", "rollout-2026-10-26T18-38-06-"+CompletionThread+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	var data []byte
	for _, r := range records {
		raw, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		data = append(append(data, raw...), '\n')
	}
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	return path
}
