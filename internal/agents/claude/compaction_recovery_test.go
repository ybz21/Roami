package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"testing"
)

func TestClaudeLocalCompactionDoesNotHideExecution(t *testing.T) {
	prefix := []byte("{\"type\":\"assistant\",\"message\":{\"content\":\"previous stopped turn\"}}\n")
	digest := sha256.Sum256(prefix)
	proof := hex.EncodeToString(digest[:])
	user := func(text string) map[string]any {
		return map[string]any{"type": "user", "sessionId": "provider", "cwd": "/project", "promptId": "compact", "message": map[string]any{"content": text}}
	}
	summary := user("retained summary")
	summary["isCompactSummary"] = true
	summary["isVisibleInTranscriptOnly"] = true
	caveat := user(ClaudeLocalCommandCaveat)
	caveat["isMeta"] = true
	records := []map[string]any{
		{"type": "system", "subtype": "compact_boundary", "sessionId": "provider", "cwd": "/project"},
		summary, caveat,
		user("<command-name>/compact</command-name>\n<command-message>compact</command-message>\n<command-args>retain memory</command-args>"),
		user("<local-command-stdout>\x1b[2mCompacted (ctrl+o to see full summary)\x1b[22m</local-command-stdout>"),
		{"type": "cost-state", "sessionId": "provider"},
	}
	encode := func(values []map[string]any) []byte {
		data := append([]byte{}, prefix...)
		for _, record := range values {
			b, err := json.Marshal(record)
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, b...)
			data = append(data, '\n')
		}
		return data
	}
	if !claudeOnlyLocalCompaction(encode(records), proof, "provider", "/project") {
		t.Fatal("local compaction rejected")
	}
	for _, tc := range []struct {
		name   string
		record map[string]any
	}{
		{"assistant", map[string]any{"type": "assistant", "sessionId": "provider", "message": map[string]any{"content": "new execution"}}},
		{"user request", user("execute delegated task")},
		{"tool result", map[string]any{"type": "user", "sessionId": "provider", "cwd": "/project", "promptId": "compact", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "new"}}}}},
		{"progress", map[string]any{"type": "progress"}},
		{"foreign provider", map[string]any{"type": "cost-state", "sessionId": "foreign"}},
		{"foreign directory", map[string]any{"type": "cost-state", "cwd": "/other"}},
		{"unknown attachment", map[string]any{"type": "attachment", "attachment": map[string]any{"type": "task_result"}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := append(append([]map[string]any{}, records...), tc.record)
			if claudeOnlyLocalCompaction(encode(changed), proof, "provider", "/project") {
				t.Fatal("new activity accepted")
			}
		})
	}
	data := encode(records)
	for name, changed := range map[string][]byte{"modified prefix": append([]byte(" "), data...), "partial JSON": append(data, []byte("{")...), "missing stdout": encode(records[:4]), "no compaction": prefix} {
		t.Run(name, func(t *testing.T) {
			if claudeOnlyLocalCompaction(changed, proof, "provider", "/project") {
				t.Fatal("incomplete evidence accepted")
			}
		})
	}
}
