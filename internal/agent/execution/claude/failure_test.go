package claude

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeRejectedFirstResponseProof(t *testing.T) {
	binding, path, _, prompt := fixture.ReportFixture(t)
	records := fixture.ClaudeFailureRecords(binding, prompt, "prompt")
	records = append(records[:1], append([]map[string]any{{"type": "attachment", "attachment": map[string]any{"type": "environment"}}, {"type": "api-request"}}, records[1:]...)...)
	records = append(records, map[string]any{"type": "last-prompt"})
	fixture.WriteReportRecords(t, path, records)
	result, digest := ClaudeRejectedResponse(binding, "prompt", record.Hash(prompt))
	if result == nil || result.State != "failed" || result.ErrorCode != "CLAUDE_API_REQUEST_FAILED" || len(digest) != 64 {
		t.Fatalf("rejection proof: %+v %q", result, digest)
	}
}

func TestClaudeRejectionRejectsUncertainOrActiveEvidence(t *testing.T) {
	for _, mode := range []string{"prior user", "prior assistant", "prior compaction", "wrong prompt", "wrong hash", "foreign provider", "foreign assistant", "foreign end", "wrong cwd", "sidechain", "normal response", "not api error", "tool flag absent", "tool flag false", "server error", "input tokens", "output tokens", "missing usage", "tool block", "earlier reply", "tool result", "later user", "missing end", "wrong end parent", "missing error id", "past end", "future error", "retry after end", "unknown attachment", "malformed", "writable", "symlink", "ambiguous", "oversize"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, _, prompt := fixture.ReportFixture(t)
			records := fixture.ClaudeFailureRecords(binding, prompt, "prompt")
			message := records[1]["message"].(map[string]any)
			hash := record.Hash(prompt)
			switch mode {
			case "prior user":
				records = append([]map[string]any{{"type": "user", "promptId": "earlier"}}, records...)
			case "prior assistant":
				records = append([]map[string]any{{"type": "assistant"}}, records...)
			case "prior compaction":
				records = append([]map[string]any{{"type": "system", "subtype": "compact_boundary"}}, records...)
			case "wrong prompt":
				records[0]["promptId"] = "foreign"
			case "wrong hash":
				hash = record.Hash("another request")
			case "foreign provider":
				records[0]["sessionId"] = "foreign"
			case "foreign assistant":
				records[1]["sessionId"] = "foreign"
			case "foreign end":
				records[2]["sessionId"] = "foreign"
			case "wrong cwd":
				records[1]["cwd"] = t.TempDir()
			case "sidechain":
				records[1]["isSidechain"] = true
			case "normal response":
				message["model"] = "real-model"
			case "not api error":
				records[1]["isApiErrorMessage"] = false
			case "tool flag absent":
				delete(records[1], "failedResponseHadNoToolCall")
			case "tool flag false":
				records[1]["failedResponseHadNoToolCall"] = false
			case "server error":
				records[1]["apiErrorStatus"] = 500
			case "input tokens":
				message["usage"].(map[string]any)["input_tokens"] = 1
			case "output tokens":
				message["usage"].(map[string]any)["output_tokens"] = 1
			case "missing usage":
				delete(message, "usage")
			case "tool block":
				message["content"] = []any{map[string]any{"type": "tool_use", "id": "tool"}}
			case "earlier reply":
				records = append(records[:1], append([]map[string]any{{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "Working"}}}}}, records[1:]...)...)
			case "tool result":
				records = append(records[:1], append([]map[string]any{{"type": "user", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result"}}}}}, records[1:]...)...)
			case "later user":
				records = append(records, map[string]any{"type": "user", "promptId": "next", "message": map[string]any{"content": "next"}})
			case "missing end":
				records = records[:2]
			case "wrong end parent":
				records[2]["parentUuid"] = "foreign-error"
			case "missing error id":
				delete(records[1], "uuid")
			case "past end":
				records[2]["timestamp"] = time.Now().Add(-time.Hour).Format(time.RFC3339Nano)
			case "future error":
				records[1]["timestamp"] = time.Now().Add(time.Hour).Format(time.RFC3339Nano)
			case "retry after end":
				records = append(records, map[string]any{"type": "api-request"})
			case "unknown attachment":
				records = append(records[:1], append([]map[string]any{{"type": "attachment", "attachment": map[string]any{"type": "async-task"}}}, records[1:]...)...)
			}
			fixture.WriteReportRecords(t, path, records)
			switch mode {
			case "malformed":
				if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			case "writable":
				if err := os.Chmod(path, 0666); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				target := path + ".real"
				if err := os.Rename(path, target); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			case "ambiguous":
				other := filepath.Join(filepath.Dir(filepath.Dir(path)), "other")
				if err := os.Mkdir(other, 0700); err != nil {
					t.Fatal(err)
				}
				fixture.WriteReportRecords(t, filepath.Join(other, binding.ProviderID+".jsonl"), records)
			case "oversize":
				if err := os.Truncate(path, (64<<20)+1); err != nil {
					t.Fatal(err)
				}
			}
			if result, _ := ClaudeRejectedResponse(binding, "prompt", hash); result != nil {
				t.Fatalf("%s accepted: %+v", mode, result)
			}
		})
	}
}
