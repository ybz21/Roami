package claude

import (
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeChangedInputRequiresExplicitRejectedWindowProof(t *testing.T) {
	for _, modelCommand := range []bool{false, true} {
		t.Run(map[bool]string{false: "continue", true: "model then continue"}[modelCommand], func(t *testing.T) {
			binding, path, _, prompt := fixture.ReportFixture(t)
			records := fixture.ClaudeChangedFailureRecords(binding, prompt, "prompt", modelCommand)
			records = append(records[:3], append([]map[string]any{{"type": "file-history-snapshot"}}, records[3:]...)...)
			fixture.WriteReportRecords(t, path, records)
			if result, _ := ClaudeRejectedResponse(binding, "prompt", record.Hash(prompt)); result != nil {
				t.Fatal("automatic status accepted changed input")
			}
			if result, digest := claudeRejectedWindow(binding, "prompt", record.Hash(prompt), true); result == nil || len(digest) != 64 {
				t.Fatal("complete rejected window not proved")
			}
		})
	}
}

func TestClaudeChangedInputRejectsIncompleteOrUncertainWindow(t *testing.T) {
	for _, mode := range []string{"no changed input", "no end", "pending request", "normal assistant", "tool block", "server error", "wrong provider", "sidechain", "wrong model command", "wrong model parent", "wrong model prompt", "missing model caveat", "incomplete model command", "later user"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, _, prompt := fixture.ReportFixture(t)
			records := fixture.ClaudeChangedFailureRecords(binding, prompt, "prompt", true)
			switch mode {
			case "no changed input":
				records = records[:3]
			case "no end":
				records = records[:len(records)-1]
			case "pending request":
				records = append(records[:6], records[6], map[string]any{"type": "api-request"})
			case "normal assistant":
				records[7]["message"].(map[string]any)["model"] = "real-model"
			case "tool block":
				records[7]["message"].(map[string]any)["content"] = []any{map[string]any{"type": "tool_use"}}
			case "server error":
				records[7]["apiErrorStatus"] = 500
			case "wrong provider":
				records[6]["sessionId"] = "foreign"
			case "sidechain":
				records[6]["isSidechain"] = true
			case "wrong model command":
				records[4]["message"].(map[string]any)["content"] = "<command-name>/clear</command-name>"
			case "wrong model parent":
				records[4]["parentUuid"] = "foreign"
			case "wrong model prompt":
				records[5]["promptId"] = "foreign"
			case "missing model caveat":
				records[3]["isMeta"] = false
			case "incomplete model command":
				records = records[:5]
			case "later user":
				records = append(records, map[string]any{"type": "user", "promptId": "later", "uuid": "later-user", "message": map[string]any{"content": "A separate request"}})
			}
			fixture.WriteReportRecords(t, path, records)
			if result, _ := claudeRejectedWindow(binding, "prompt", record.Hash(prompt), true); result != nil {
				t.Fatalf("%s accepted", mode)
			}
		})
	}
}
