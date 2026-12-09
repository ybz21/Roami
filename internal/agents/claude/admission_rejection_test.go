package claude

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestClaudeCompactionRefusalRequiresTypedTerminalError(t *testing.T) {
	for _, scenario := range []string{"complete", "wrong code", "wrong status", "ordinary text", "wrong failure", "extra block", "invalid JSON"} {
		t.Run(scenario, func(t *testing.T) {
			r := claudeFailureRecord{Failure: "invalid_request"}
			text := `Prompt is too long · automatic compaction failed: API Error: 503 {"error":{"code":"MODEL_ROUTE_NO_AVAILABLE_MEMBER"}}. This is a server-side issue.`
			switch scenario {
			case "wrong code":
				text = strings.ReplaceAll(text, "MODEL_ROUTE_NO_AVAILABLE_MEMBER", "OTHER")
			case "wrong status":
				r.APIStatus = 503
			case "ordinary text":
				text = "API Error: 503 MODEL_ROUTE_NO_AVAILABLE_MEMBER"
			case "wrong failure":
				r.Failure = "other"
			case "invalid JSON":
				text = strings.ReplaceAll(text, `{"error":`, `{broken:`)
			}
			blocks := []map[string]string{{"type": "text", "text": text}}
			if scenario == "extra block" {
				blocks = append(blocks, map[string]string{"type": "tool_use"})
			}
			r.Message.Content, _ = json.Marshal(blocks)
			if claudeCompactionRefusal(r) != (scenario == "complete") {
				t.Fatal("unexpected refusal evidence", scenario)
			}
		})
	}
}
