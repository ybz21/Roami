package conversations

import (
	"encoding/json"
	"testing"
)

func TestClaudeTranscriptLocalCommandSource(t *testing.T) {
	const command = "<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args></command-args>"
	const notice = "<local-command-caveat>Client notice</local-command-caveat>"
	const output = "<local-command-stdout>Selected model</local-command-stdout>"
	for _, tc := range []struct {
		name         string
		rowSource    any
		meta         bool
		content      any
		text, source string
	}{
		{"command", "local", false, command, command, "claude_local_command"},
		{"notice", "harness", true, notice, notice, "claude_local_notice"},
		{"output", "local", false, output, output, "claude_local_output"},
		{"legacy", "", false, command, command, ""},
		{"unknown source shape", map[string]string{"kind": "local"}, false, command, command, ""},
		{"recorded", "recorded", false, "  " + output + "\n", "  " + output + "\n", ""},
		{"text block", "recorded", true, []map[string]any{{"type": "text", "text": " " + notice + "\n"}}, " " + notice + "\n", ""},
		{"envelope missing", "local", false, command + "\nPlain text", command + "\nPlain text", ""},
		{"notice missing metadata", "harness", false, notice, notice, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			line, err := json.Marshal(map[string]any{
				"type": "user", "rowSource": tc.rowSource, "isMeta": tc.meta, "promptId": "prompt",
				"message": map[string]any{"role": "user", "content": tc.content},
			})
			if err != nil {
				t.Fatal(err)
			}
			msg := parseLine(string(line))
			if msg == nil || len(msg.Blocks) != 1 || msg.Blocks[0].Text != tc.text || msg.Source != tc.source {
				t.Fatalf("unexpected transcript row %#v", msg)
			}
			prompt := ""
			if tc.source != "" {
				prompt = "prompt"
			}
			if msg.SourcePromptID != prompt {
				t.Fatalf("unexpected source prompt %q, want %q", msg.SourcePromptID, prompt)
			}
		})
	}
}
