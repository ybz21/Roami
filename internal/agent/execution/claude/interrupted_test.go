package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeInterruptedEvidenceReadsLongOwnedHistory(t *testing.T) {
	binding, path, _, prompt := fixture.ReportFixture(t)
	since := time.Now().Add(-time.Minute).UnixMilli()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	encoder := json.NewEncoder(file)
	history := map[string]any{"type": "file-history-snapshot", "description": strings.Repeat("x", 1<<20)}
	for range 65 {
		if err := encoder.Encode(history); err != nil {
			t.Fatal(err)
		}
	}
	for _, record := range fixture.InterruptedClaudeRecords(binding, prompt, "turn", since, true) {
		if err := encoder.Encode(record); err != nil {
			t.Fatal(err)
		}
	}
	result, digest, completed := ClaudeInterruptedEvidence(binding, "turn", execrecord.Hash(prompt), since)
	if result == nil || result.ErrorCode != "CLAUDE_SESSION_INTERRUPTED" || len(digest) != 64 || len(completed) != 2 {
		t.Fatalf("missing scoped interruption after retained history: result=%+v completed=%v", result, completed)
	}
	if err := encoder.Encode(map[string]any{"type": "user", "promptId": "new-turn", "sessionId": binding.ProviderID}); err != nil {
		t.Fatal(err)
	}
	if result, _, _ := ClaudeInterruptedEvidence(binding, "turn", execrecord.Hash(prompt), since); result != nil {
		t.Fatal("accepted an interruption before a later input")
	}
}

func TestClaudeInterruptedEvidenceRequiresCompleteScopedTerminalWindow(t *testing.T) {
	for _, mode := range []string{"normal", "compact", "tool search", "file history delta", "late file history delta", "ai title", "late ai title", "foreign ai title", "wrong hash", "wrong prompt", "wrong provider", "wrong cwd", "sidechain", "wrong parent", "duplicate uuid", "missing result", "duplicate call", "missing marker", "marker in output", "old marker", "future marker", "wrong marker turn", "later user", "later assistant", "later request", "unknown metadata", "background", "untyped background", "agent", "historical agent", "compact gap", "hidden summary", "untracked summary", "malformed", "writable", "symlink", "oversize"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, _, prompt := fixture.ReportFixture(t)
			since := time.Now().UnixMilli()
			records := fixture.InterruptedClaudeRecords(binding, prompt, "turn", since, mode == "compact" || mode == "compact gap" || mode == "hidden summary" || mode == "untracked summary")
			hash := execrecord.Hash(prompt)
			marker := len(records) - 2
			switch mode {
			case "file history delta":
				records = append(records[:marker], append([]map[string]any{{"type": "file-history-delta", "messageId": "calls", "trackingPath": "report.md"}}, records[marker:]...)...)
			case "late file history delta":
				records = append(records, map[string]any{"type": "file-history-delta", "messageId": "calls", "trackingPath": "report.md"})
			case "ai title":
				records = append(records[:2], append([]map[string]any{{"type": "ai-title", "title": "Observed task"}}, records[2:]...)...)
			case "late ai title":
				records = append(records, map[string]any{"type": "ai-title", "title": "Observed task"})
			case "foreign ai title":
				records = append(records, map[string]any{"type": "ai-title", "sessionId": "other"})
			case "wrong hash":
				hash = execrecord.Hash("other")
			case "wrong prompt":
				records[0]["promptId"] = "other"
			case "wrong provider":
				records[1]["sessionId"] = "other"
			case "wrong cwd":
				records[1]["cwd"] = t.TempDir()
			case "sidechain":
				records[2]["isSidechain"] = true
			case "wrong parent":
				records[2]["parentUuid"] = "foreign"
			case "duplicate uuid":
				records[2]["uuid"] = "calls"
			case "missing result":
				records = append(records[:2], records[3:]...)
			case "duplicate call":
				records[1]["message"].(map[string]any)["content"].([]any)[1].(map[string]any)["id"] = "read"
			case "missing marker":
				records = records[:marker]
			case "marker in output":
				records[2]["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["content"] = "[Request interrupted by user]"
				records = records[:marker]
			case "old marker":
				records[marker]["timestamp"] = time.UnixMilli(since - 1).UTC().Format(time.RFC3339Nano)
			case "future marker":
				records[marker]["timestamp"] = time.Now().Add(time.Hour).UTC().Format(time.RFC3339Nano)
			case "wrong marker turn":
				records[marker]["promptId"] = "other"
			case "later user", "later assistant", "later request":
				kind := map[string]string{"later user": "user", "later assistant": "assistant", "later request": "api-request"}[mode]
				records = append(records, map[string]any{"type": kind, "message": map[string]any{"content": "later"}})
			case "unknown metadata":
				records = append(records[:2], append([]map[string]any{{"type": "new-unproved-action"}}, records[2:]...)...)
			case "background":
				records[1]["message"].(map[string]any)["content"].([]any)[1].(map[string]any)["input"].(map[string]any)["run_in_background"] = true
			case "untyped background":
				records[1]["message"].(map[string]any)["content"].([]any)[1].(map[string]any)["input"].(map[string]any)["run_in_background"] = "true"
			case "agent":
				records[1]["message"].(map[string]any)["content"].([]any)[1].(map[string]any)["name"] = "Agent"
			case "historical agent":
				records = append([]map[string]any{{"type": "assistant", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "name": "Agent"}}}}}, records...)
			case "tool search":
				records[1]["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["name"] = "ToolSearch"
			case "compact gap":
				records[4]["logicalParentUuid"] = "foreign"
			case "hidden summary":
				records[5]["isVisibleInTranscriptOnly"] = false
			case "untracked summary":
				records = append(records[:4], records[5:]...)
			}
			fixture.WriteReportRecords(t, path, records)
			switch mode {
			case "malformed":
				if err := os.WriteFile(path, []byte("broken"), 0600); err != nil {
					t.Fatal(err)
				}
			case "writable":
				if err := os.Chmod(path, 0666); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				original := path + ".original"
				if err := os.Rename(path, original); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(original, path); err != nil {
					t.Fatal(err)
				}
			case "oversize":
				if err := os.Truncate(path, (64<<20)+1); err != nil {
					t.Fatal(err)
				}
			}
			result, digest, completed := ClaudeInterruptedEvidence(binding, "turn", hash, since)
			want := mode == "normal" || mode == "compact" || mode == "tool search" || mode == "file history delta" || mode == "late file history delta" || mode == "ai title" || mode == "late ai title"
			if !want {
				if result != nil {
					t.Fatalf("unproved %s accepted", mode)
				}
				return
			}
			if result == nil || result.State != "failed" || result.ErrorCode != "CLAUDE_SESSION_INTERRUPTED" || len(digest) != 64 || len(completed) != 2 {
				t.Fatalf("missing interruption proof: %+v %q %+v", result, digest, completed)
			}
		})
	}
}

func TestClaudeInterruptedEvidenceRequiresClosureForDismissedQuestion(t *testing.T) {
	for _, mode := range []string{"dismissed", "missing answer", "missing interruption"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, _, prompt := fixture.ReportFixture(t)
			since := time.Now().Add(-time.Second).UnixMilli()
			records := fixture.InterruptedClaudeRecords(binding, prompt, "turn", since, false)
			blocks := records[1]["message"].(map[string]any)["content"].([]any)
			blocks[1] = map[string]any{
				"type": "tool_use", "id": "blocked", "name": "AskUserQuestion",
				"input": map[string]any{"questions": []any{map[string]any{"question": "Continue preparing the draft?"}}},
			}
			records[3]["timestamp"] = time.UnixMilli(since + 1).UTC().Format(time.RFC3339Nano)
			records[4]["message"] = map[string]any{"content": []any{map[string]any{
				"type": "text", "text": "[Request interrupted by user for tool use]",
			}}}
			switch mode {
			case "missing answer":
				records[4]["parentUuid"] = records[2]["uuid"]
				records = append(records[:3], records[4:]...)
			case "missing interruption":
				records = records[:4]
			}
			fixture.WriteReportRecords(t, path, records)
			result, _, completed := ClaudeInterruptedEvidence(binding, "turn", execrecord.Hash(prompt), since)
			if mode == "dismissed" {
				if result == nil || result.ErrorCode != "CLAUDE_SESSION_INTERRUPTED" || completed["blocked"] != since+1 {
					t.Fatalf("dismissed question was not recognized: result=%+v, completed=%v", result, completed)
				}
			} else if result != nil {
				t.Fatalf("unsettled question accepted: %+v", result)
			}
		})
	}
}

func TestClaudeInterruptedEvidenceRecognizesBoundImageReadCompanion(t *testing.T) {
	for _, mode := range []string{"bound image", "arbitrary metadata", "no image result", "wrong tool", "foreign parent", "other prompt", "pending tool"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, _, prompt := fixture.ReportFixture(t)
			since := time.Now().UnixMilli()
			records := fixture.InterruptedClaudeRecords(binding, prompt, "turn", since, false)
			records[2]["toolUseResult"] = map[string]any{"type": "image", "file": map[string]any{"filePath": "receipt.png"}}
			attachment := map[string]any{"type": "attachment", "uuid": "image-hook", "parentUuid": "read-result"}
			companion := map[string]any{
				"type": "user", "uuid": "image-meta", "parentUuid": "image-hook",
				"sessionId": binding.ProviderID, "promptId": "turn", "cwd": binding.Directory,
				"timestamp": records[2]["timestamp"], "isMeta": true, "turnCompanion": true,
				"message": map[string]any{"content": "[Image: original 1080x2340, displayed at 923x2000. Multiply coordinates by 1.17 to map to original image.]"},
			}
			records[3]["parentUuid"] = "image-meta"
			switch mode {
			case "arbitrary metadata":
				companion["message"] = map[string]any{"content": "An unrelated instruction"}
			case "no image result":
				delete(records[2], "toolUseResult")
			case "wrong tool":
				records[1]["message"].(map[string]any)["content"].([]any)[0].(map[string]any)["name"] = "Grep"
			case "foreign parent":
				attachment["parentUuid"] = "root"
			case "other prompt":
				companion["promptId"] = "other"
			case "pending tool":
				records[4]["parentUuid"] = "image-meta"
				records = append(records[:3], records[4:]...)
			}
			records = append(records[:3], append([]map[string]any{attachment, companion}, records[3:]...)...)
			fixture.WriteReportRecords(t, path, records)
			result, digest, completed := ClaudeInterruptedEvidence(binding, "turn", execrecord.Hash(prompt), since)
			if mode == "bound image" {
				if result == nil || result.ErrorCode != "CLAUDE_SESSION_INTERRUPTED" || len(digest) != 64 || len(completed) != 2 {
					t.Fatalf("missing interruption proof: %+v %q %+v", result, digest, completed)
				}
			} else if result != nil {
				t.Fatalf("unproved %s accepted: %+v", mode, result)
			}
		})
	}
}

func TestClaudeInterruptedEvidenceAcceptsOnlySettledEarlierInlineSkills(t *testing.T) {
	for _, mode := range []string{"inline", "inline in subdirectory", "missing expansion", "fork result", "foreign expansion"} {
		t.Run(mode, func(t *testing.T) {
			binding, path, _, prompt := fixture.ReportFixture(t)
			since := time.Now().UnixMilli()
			history := completionCompanionTrace(binding, "Previous input", since-1000)[:5]
			history[0]["uuid"] = "previous-root"
			history[1]["parentUuid"] = "previous-root"
			switch mode {
			case "missing expansion":
				history = history[:4]
			case "fork result":
				history[2]["toolUseResult"].(map[string]any)["context"] = "fork"
			case "foreign expansion":
				history[4]["sessionId"] = "other"
			}
			current := fixture.InterruptedClaudeRecords(binding, prompt, "turn", since, false)
			if mode == "inline in subdirectory" {
				subdir := filepath.Join(binding.Directory, "project-material")
				if err := os.Mkdir(subdir, 0o700); err != nil {
					t.Fatal(err)
				}
				for _, record := range current {
					if record["cwd"] != nil {
						record["cwd"] = subdir
					}
				}
			}
			fixture.WriteReportRecords(t, path, append(history, current...))
			result, _, completed := ClaudeInterruptedEvidence(binding, "turn", execrecord.Hash(prompt), since)
			if mode == "inline" || mode == "inline in subdirectory" {
				if result == nil || len(completed) != 2 || completed["skill-1"] != 0 {
					t.Fatalf("incorrect current interruption: %+v %+v", result, completed)
				}
			} else if result != nil {
				t.Fatalf("accepted unproved earlier skill: %+v", result)
			}
		})
	}
}
