package fixture

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func ClaudeCompactEvent(t *testing.T) execrecord.SessionEvent {
	t.Helper()
	var event execrecord.SessionEvent
	if err := json.Unmarshal([]byte(`{"hook_event_name":"SessionStart","source":"compact","session_id":"provider-thread"}`), &event); err != nil {
		t.Fatal(err)
	}
	return event
}

func ClaudeFailureRecords(binding execrecord.SessionBinding, prompt, turn string) []map[string]any {
	stamp := time.Now().Add(-time.Second)
	return []map[string]any{
		{"type": "user", "sessionId": binding.ProviderID, "promptId": turn, "cwd": binding.Directory, "timestamp": stamp.Format(time.RFC3339Nano), "message": map[string]any{"content": prompt}},
		{"type": "assistant", "uuid": "error-message", "sessionId": binding.ProviderID, "cwd": binding.Directory, "timestamp": stamp.Add(time.Millisecond).Format(time.RFC3339Nano), "isApiErrorMessage": true, "failedResponseHadNoToolCall": true, "apiErrorStatus": 400, "message": map[string]any{"model": "<synthetic>", "role": "assistant", "stop_reason": "stop_sequence", "usage": map[string]any{"input_tokens": 0, "output_tokens": 0}, "content": []any{map[string]any{"type": "text", "text": "API Error: 400 configuration rejected"}}}},
		{"type": "system", "subtype": "turn_duration", "parentUuid": "error-message", "sessionId": binding.ProviderID, "cwd": binding.Directory, "timestamp": stamp.Add(2 * time.Millisecond).Format(time.RFC3339Nano), "durationMs": 2},
	}
}

func InterruptedClaudeRecords(binding execrecord.SessionBinding, prompt, turn string, since int64, compact bool) []map[string]any {
	record := func(kind, id, parent string, offset int64, content any) map[string]any {
		return map[string]any{"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID, "promptId": turn, "cwd": binding.Directory, "timestamp": time.UnixMilli(since + offset).UTC().Format(time.RFC3339Nano), "message": map[string]any{"content": content}}
	}
	records := []map[string]any{
		record("user", "root", "", -100, prompt),
		record("assistant", "calls", "root", -80, []any{map[string]any{"type": "tool_use", "id": "read", "name": "Read", "input": map[string]any{"file_path": "report.md"}}, map[string]any{"type": "tool_use", "id": "blocked", "name": "Bash", "input": map[string]any{"command": "true"}}}),
		record("user", "read-result", "calls", -60, []any{map[string]any{"type": "tool_result", "tool_use_id": "read", "content": "retained evidence"}}),
		record("user", "blocked-result", "read-result", -40, []any{map[string]any{"type": "tool_result", "tool_use_id": "blocked", "is_error": true, "content": "permission check unavailable"}}),
	}
	parent := "blocked-result"
	if compact {
		boundary := record("system", "compact", "", -30, nil)
		boundary["subtype"], boundary["logicalParentUuid"] = "compact_boundary", parent
		summary := record("user", "summary", "compact", -20, "provider compaction summary")
		summary["isCompactSummary"], summary["isVisibleInTranscriptOnly"] = true, true
		records = append(records, boundary, summary)
		parent = "summary"
	}
	records = append(records, record("user", "interrupted", parent, 1, "[Request interrupted by user]"), map[string]any{"type": "cost-state"})
	return records
}

const ClaudeEvidenceCapability = "project_evidence_check"

func ClaudeReviewFixture(binding execrecord.SessionBinding) ([]map[string]any, string, string) {
	readCall := "native-main-" + execrecord.Hash("current-turn:read-body")
	response := map[string]any{"data": map[string]any{
		"state": "succeeded", "result": map[string]any{"text": "当前冻结内容 <正文>."}, "requestId": "read-body",
		"toolCallId": readCall, "finishedMs": 12345,
	}}
	raw, _ := json.Marshal(response)
	body := []map[string]any{{"type": "tool_result", "tool_use_id": "read-body-id", "content": string(raw)}}
	image := []map[string]any{{"type": "tool_result", "tool_use_id": "read-image-id", "content": []map[string]any{
		{"type": "image", "source": map[string]any{"type": "base64", "media_type": "image/png", "data": "ZnJvemVuIGltYWdl"}},
	}}}
	message := func(kind, id, parent string, content any) map[string]any {
		return map[string]any{"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID,
			"cwd": binding.Directory, "promptId": "current-turn", "message": map[string]any{"content": content}}
	}
	call := func(name, id string, input map[string]any) []map[string]any {
		return []map[string]any{{"type": "tool_use", "id": id, "name": name, "input": input}}
	}
	result := func(id, parent string, content []map[string]any) map[string]any {
		record := message("user", id, parent, content)
		record["sourceToolAssistantUUID"] = parent
		return record
	}
	api := func(id, base string, keep int, tail ...string) map[string]any {
		return map[string]any{
			"type": "api-request", "id": id, "keep": keep, "tail": tail, "base": base, "querySource": "repl_main_thread",
			"sessionId": binding.ProviderID, "requestDigest": execrecord.Hash(id),
		}
	}
	msgSHA := func(content any) string { return claudeInputDigest(map[string]any{"role": "user", "content": content}) }
	return []map[string]any{
		api("history", "", 0, execrecord.Hash("older turn")),
		message("user", "prompt", "end-history", "Read the frozen draft."),
		api("request-start", "history", 1, execrecord.Hash("current prompt")),
		message("assistant", "body", "prompt", call("Bash", "read-body-id", nil)),
		result("body-result", "body", body),
		api("request-body", "request-start", 2, msgSHA(body)),
		message("assistant", "image", "body-result", call("Read", "read-image-id", nil)),
		result("image-result", "image", image),
		api("request-image", "request-body", 3, msgSHA(image)),
		api("request-review", "request-image", 3, msgSHA(image)),
		message("assistant", "review", "image-result", call("Bash", "review-id", map[string]any{
			"command": `"$ROAMI_BIN" agent capability call project_evidence_check --context "$ROAMI_MAIN_CONTEXT" --call approve --input '{}'`,
		})),
	}, readCall, claudeInputDigest(response)
}

func ClaudeNotificationRecord(binding execrecord.SessionBinding, prompt string) map[string]any {
	return map[string]any{"type": "attachment", "sessionId": binding.ProviderID, "cwd": binding.Directory, "attachment": map[string]any{
		"type": "queued_command", "prompt": prompt, "commandMode": "task-notification",
		"origin": map[string]any{"kind": "task-notification", "producer": "session-task"},
	}}
}

func ClaudeChangedFailureRecords(binding execrecord.SessionBinding, prompt, turn string, modelCommand bool) []map[string]any {
	records := ClaudeFailureRecords(binding, prompt, turn)
	stamp, _ := time.Parse(time.RFC3339Nano, records[2]["timestamp"].(string))
	if modelCommand {
		parent := "first-end"
		for i, text := range []string{"<local-command-caveat>Local CLI command context</local-command-caveat>", "<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args></command-args>", "<local-command-stdout>Model unchanged</local-command-stdout>"} {
			uuid := []string{"model-caveat", "model-command", "model-output"}[i]
			records = append(records, map[string]any{"type": "user", "uuid": uuid, "parentUuid": parent, "sessionId": binding.ProviderID, "promptId": "model-selection", "cwd": binding.Directory, "timestamp": stamp.Add(time.Duration(i+1) * time.Millisecond).Format(time.RFC3339Nano), "isMeta": i == 0, "message": map[string]any{"content": text}})
			parent = uuid
		}
	}
	next := ClaudeFailureRecords(binding, "Continue", "followup")
	next[0]["uuid"] = "next-user"
	next[1]["uuid"] = "next-error"
	next[2]["parentUuid"] = "next-error"
	for i := range next {
		next[i]["timestamp"] = stamp.Add(time.Duration(i+5) * time.Millisecond).Format(time.RFC3339Nano)
	}
	return append(records, next...)
}

const ReportProviderID = "92fde746-24a1-4990-a8f8-f5f786fddbdd"

func ReportFixture(t *testing.T) (execrecord.SessionBinding, string, string, string) {
	t.Helper()
	root := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", root)
	directory := filepath.Join(root, "workspace")
	if err := os.MkdirAll(filepath.Join(directory, "page"), 0700); err != nil {
		t.Fatal(err)
	}
	projects := filepath.Join(root, "projects", "workspace")
	if err := os.MkdirAll(projects, 0700); err != nil {
		t.Fatal(err)
	}
	launch := filepath.Join(root, "launch")
	if err := os.Mkdir(launch, 0700); err != nil {
		t.Fatal(err)
	}
	return execrecord.SessionBinding{ProviderID: ReportProviderID, Directory: directory}, filepath.Join(projects, ReportProviderID+".jsonl"), launch, "Create a research page with retained files"
}

func WriteReportRecords(t *testing.T, path string, records []map[string]any) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	for _, record := range records {
		if err = json.NewEncoder(file).Encode(record); err != nil {
			t.Fatal(err)
		}
	}
}

func ReportRecords(binding execrecord.SessionBinding, prompt string) []map[string]any {
	return []map[string]any{
		{"type": "user", "sessionId": binding.ProviderID, "promptId": "prompt", "cwd": binding.Directory, "message": map[string]any{"content": prompt}},
		{"type": "assistant", "sessionId": binding.ProviderID, "cwd": filepath.Join(binding.Directory, "page"), "message": map[string]any{"stop_reason": "end_turn", "content": []any{map[string]string{"type": "thinking", "thinking": "must not become a report"}, map[string]string{"type": "text", "text": "[Page](index.html) and `shot.png`"}}}},
	}
}

func ClaudeDeniedCompletionTrace(binding execrecord.SessionBinding, prompt string, since int64) []map[string]any {
	record := func(kind, id, parent string, offset int64) map[string]any {
		return map[string]any{"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID, "cwd": binding.Directory, "timestamp": time.UnixMilli(since + offset).UTC().Format(time.RFC3339Nano)}
	}
	user := record("user", "owned-user", "", 1)
	user["promptId"] = "prompt"
	user["message"] = map[string]any{"content": prompt}
	tool := record("assistant", "owned-tool", "owned-user", 2)
	tool["message"] = map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "denied-bash", "name": "Bash", "input": map[string]any{"command": "python3 collect.py"}}}}
	output := record("user", "owned-result", "owned-tool", 3)
	output["promptId"] = "prompt"
	output["message"] = map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "denied-bash", "is_error": true, "content": "Classifier unavailable; command did not execute"}}}
	final := record("assistant", "owned-final", "owned-result", 4)
	final["message"] = map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "No collection occurred; source data remain unknown"}}}
	stop := record("system", "owned-stop", "owned-final", 5)
	stop["subtype"] = "stop_hook_summary"
	stop["session_id"] = binding.ProviderID
	stop["preventedContinuation"] = false
	stop["hookErrors"] = []any{}
	stop["failedHookErrorIndexes"] = []any{}
	stop["hookAdditionalContext"] = []any{}
	return []map[string]any{user, tool, output, final, stop}
}

func ClaudeModelLocalSelection(binding execrecord.SessionBinding, timestamp string) []map[string]any {
	message := []string{
		claudeLocalCommandCaveat,
		"<command-name>/model</command-name>\n<command-message>model</command-message>\n<command-args></command-args>",
		"<local-command-stdout>Set model to `gateway/model:free` and saved as your default for new sessions</local-command-stdout>",
	}
	ids := []string{"10000000-0000-4000-8000-000000000001", "10000000-0000-4000-8000-000000000002", "10000000-0000-4000-8000-000000000003"}
	var records []map[string]any
	for index, content := range message {
		record := map[string]any{
			"type": "user", "isMeta": index == 0, "uuid": ids[index], "promptId": "model-dialog",
			"cwd": binding.Directory, "sessionId": binding.ProviderID, "timestamp": timestamp,
			"message": map[string]any{"role": "user", "content": content},
		}
		if index > 0 {
			record["parentUuid"] = ids[index-1]
		}
		records = append(records, record)
	}
	return records
}

func ClaudeEvent(hook, prompt string) execrecord.SessionEvent {
	return execrecord.SessionEvent{Hook: hook, ProviderID: "provider-thread", PromptID: prompt, BackgroundTasks: []json.RawMessage{}, SessionCrons: []json.RawMessage{}}
}

func claudeInputDigest(value any) string {
	var canonical bytes.Buffer
	encoder := json.NewEncoder(&canonical)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return ""
	}
	return execrecord.Hash(strings.TrimSuffix(canonical.String(), "\n"))
}

const claudeLocalCommandCaveat = "<local-command-caveat>The command below was run directly in Claude Code, not sent to you as a request, and its output goes straight to the user. It's recorded here as context for later messages.</local-command-caveat>"
