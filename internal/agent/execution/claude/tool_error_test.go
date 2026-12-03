package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeClassifierActivityKeepsCurrentFailuresSeparateFromHistory(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	records := classifierRecords(binding, prompt)
	appendTool := func(id, tool, stamp, content string, failed bool) {
		records = append(records,
			map[string]any{"type": "assistant", "sessionId": binding.ProviderID, "cwd": binding.Directory,
				"message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": id, "name": tool}}}},
			map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "prompt", "cwd": binding.Directory, "timestamp": stamp,
				"message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": id, "is_error": failed, "content": content}}}},
		)
	}
	serverError := strings.Replace(classifierFailure, "(timed out)", "(server error)", 1)
	appendTool("bash-2", "Bash", "2026-11-19T04:58:00Z", serverError, true)
	fixture.WriteReportRecords(t, path, records)
	_, report, first := ClaudeReport(binding, "prompt", execrecord.Hash(prompt), launch)
	if report == nil || report.ToolUseID != "bash-2" || first == nil ||
		first.ConsecutiveClassifierErrors != 2 || first.PendingTools != 0 ||
		first.ProviderID != binding.ProviderID || first.PromptID != "prompt" || len(first.SourceDigest) != 64 {
		t.Fatalf("classifier failure sequence missing: %+v %+v", report, first)
	}
	_, _, cached := ClaudeReport(binding, "prompt", execrecord.Hash(prompt), launch)
	if cached == nil || *cached != *first {
		t.Fatalf("unchanged transcript lost its observation: %+v", cached)
	}

	appendTool("read-1", "Read", "2026-11-19T04:58:30Z", "file read succeeded", false)
	fixture.WriteReportRecords(t, path, records)
	_, _, mixed := ClaudeReport(binding, "prompt", execrecord.Hash(prompt), launch)
	if mixed == nil || mixed.ClassifierTool != "Bash" || mixed.ConsecutiveClassifierErrors != 2 {
		t.Fatalf("unrelated Read success erased the Bash failure sequence: %+v", mixed)
	}
	appendTool("bash-3", "Bash", "2026-11-19T04:59:00Z", "command succeeded", false)
	records = append(records, map[string]any{"type": "assistant", "sessionId": binding.ProviderID, "cwd": binding.Directory,
		"message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "bash-4", "name": "Bash"}}}})
	fixture.WriteReportRecords(t, path, records)
	_, historical, recovered := ClaudeReport(binding, "prompt", execrecord.Hash(prompt), launch)
	if historical == nil || *historical != *report || recovered == nil ||
		recovered.ConsecutiveClassifierErrors != 0 || recovered.PendingTools != 1 ||
		recovered.LastSuccessfulToolResultMS <= report.ObservedMS || recovered.SourceDigest == first.SourceDigest {
		t.Fatalf("new success and pending call did not invalidate the old state: %+v %+v", historical, recovered)
	}

	records = append(records, map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "new",
		"cwd": binding.Directory, "message": map[string]any{"content": "a later prompt"}})
	fixture.WriteReportRecords(t, path, records)
	_, historical, recovered = ClaudeReport(binding, "prompt", execrecord.Hash(prompt), launch)
	if historical != nil || recovered != nil {
		t.Fatal("diagnosis escaped its original input")
	}
}

const classifierFailure = "roami-claude/free is temporarily unavailable (timed out), so auto mode cannot determine the safety of Bash right now. Wait a moment and then try this action again. If it keeps failing, continue with other tasks that don't require this action and come back to it later."

func classifierRecords(binding execrecord.SessionBinding, prompt string) []map[string]any {
	return []map[string]any{
		{"type": "user", "sessionId": binding.ProviderID, "promptId": "prompt", "cwd": binding.Directory, "message": map[string]any{"content": prompt}},
		{"type": "assistant", "sessionId": binding.ProviderID, "cwd": binding.Directory, "message": map[string]any{"stop_reason": "tool_use", "content": []any{map[string]any{"type": "tool_use", "id": "bash-1", "name": "Bash"}}}},
		{"type": "user", "sessionId": binding.ProviderID, "promptId": "prompt", "cwd": binding.Directory, "timestamp": "2026-11-19T04:57:48.936Z", "message": map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "bash-1", "is_error": true, "content": classifierFailure}}}},
	}
}

func TestClaudeToolPreflightFailureIsBoundReportedEvidence(t *testing.T) {
	for _, wrapped := range []bool{false, true} {
		t.Run(fmt.Sprint(wrapped), func(t *testing.T) {
			binding, path, launch, prompt := fixture.ReportFixture(t)
			records := classifierRecords(binding, prompt)
			if wrapped {
				records[0]["message"].(map[string]any)["content"] = "\n\n<pasted_content id=\"fixture\">\n" + prompt + "\n</pasted_content id=\"fixture\">\n"
			}
			fixture.WriteReportRecords(t, path, records)
			progress, report := claudeReportedState(binding, "prompt", execrecord.Hash(prompt), launch)
			if progress != nil || report == nil || report.Code != "CLAUDE_AUTO_CLASSIFIER_UNAVAILABLE" || report.Tool != "Bash" || report.ToolUseID != "bash-1" || report.ProviderID != binding.ProviderID || report.PromptID != "prompt" || len(report.SourceDigest) != 64 || report.ObservedMS != 1795064268936 {
				t.Fatalf("missing bound diagnostic: %+v %+v", progress, report)
			}
			_, cached := claudeReportedState(binding, "prompt", execrecord.Hash(prompt), launch)
			if cached == nil || *cached != *report {
				t.Fatal("unstable diagnostic cache")
			}
			if _, err := os.Stat(launch + "/result.json"); !os.IsNotExist(err) {
				t.Fatal("diagnostic created an execution result")
			}
		})
	}
}

func TestClaudeToolPreflightRejectsAmbiguousOrUnboundEvidence(t *testing.T) {
	for _, mode := range []string{"wrong prompt", "changed paste", "foreign provider", "later user", "changed same prompt", "outside directory", "sidechain", "unknown tool", "wrong tool", "not error", "quoted text", "ordinary failure", "missing time", "malformed", "writable"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, launch, prompt := fixture.ReportFixture(t)
			records := classifierRecords(binding, prompt)
			block := records[2]["message"].(map[string]any)["content"].([]any)[0].(map[string]any)
			switch mode {
			case "wrong prompt":
				records[0]["promptId"] = "other"
			case "changed paste":
				records[0]["message"].(map[string]any)["content"] = "\n\n<pasted_content id=\"fixture\">\nchanged\n</pasted_content id=\"fixture\">\n"
			case "foreign provider":
				records[2]["sessionId"] = "foreign"
			case "later user":
				records = append(records, map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "new", "cwd": binding.Directory, "message": map[string]any{"content": "new request"}})
			case "changed same prompt":
				records = append(records, map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "prompt", "cwd": binding.Directory, "message": map[string]any{"content": "different user input"}})
			case "outside directory":
				records[2]["cwd"] = t.TempDir()
			case "sidechain":
				records[2]["isSidechain"] = true
			case "unknown tool":
				block["tool_use_id"] = "foreign"
			case "wrong tool":
				records[1]["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["name"] = "Read"
			case "not error":
				block["is_error"] = false
			case "quoted text":
				records[2]["message"].(map[string]any)["content"] = []any{map[string]any{"type": "text", "text": classifierFailure}}
			case "ordinary failure":
				block["content"] = "Exit code 1: " + classifierFailure
			case "missing time":
				delete(records[2], "timestamp")
			}
			fixture.WriteReportRecords(t, path, records)
			if mode == "malformed" {
				if err := os.WriteFile(path, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if mode == "writable" {
				if err := os.Chmod(path, 0666); err != nil {
					t.Fatal(err)
				}
			}
			_, report := claudeReportedState(binding, "prompt", execrecord.Hash(prompt), launch)
			if report != nil {
				t.Fatalf("unsafe %s: %+v", mode, report)
			}
		})
	}
}

func TestClaudeToolDiagnosticCacheDoesNotSurviveNewInput(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	records := classifierRecords(binding, prompt)
	fixture.WriteReportRecords(t, path, records)
	_, first := claudeReportedState(binding, "prompt", execrecord.Hash(prompt), launch)
	if first == nil {
		t.Fatal("initial report missing")
	}
	records = append(records, map[string]any{"type": "user", "sessionId": binding.ProviderID, "promptId": "new", "cwd": binding.Directory, "message": map[string]any{"content": "new request"}})
	fixture.WriteReportRecords(t, path, records)
	_, report := claudeReportedState(binding, "prompt", execrecord.Hash(prompt), launch)
	if report != nil {
		t.Fatal("diagnostic leaked into another input")
	}
}

func TestClaudeWrappedPromptRetainsReportedProgress(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	records := fixture.ReportRecords(binding, prompt)
	records[0]["message"].(map[string]any)["content"] = "\n\n<pasted_content id=\"fixture\">\n" + prompt + "\n</pasted_content id=\"fixture\">\n"
	fixture.WriteReportRecords(t, path, records)
	progress := ClaudeReportedProgress(binding, "prompt", execrecord.Hash(prompt), launch)
	if progress == nil || progress.PromptID != "prompt" {
		t.Fatal("paste wrapper discarded current report")
	}
}

func TestClaudeCurrentInputMayUseAProjectSubdirectory(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	records := classifierRecords(binding, prompt)
	for _, record := range records {
		record["cwd"] = filepath.Join(binding.Directory, "page")
	}
	fixture.WriteReportRecords(t, path, records)
	_, report := claudeReportedState(binding, "prompt", execrecord.Hash(prompt), launch)
	if report == nil || report.Directory != filepath.Join(binding.Directory, "page") {
		t.Fatal("valid current-project subdirectory lost")
	}
}
