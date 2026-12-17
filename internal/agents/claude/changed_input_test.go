package claude

import (
	"bytes"
	"encoding/json"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeChangedInputStopRequiresSettledTranscript(t *testing.T) {
	for _, scenario := range []string{
		"plain original only", "folded original only", "changed prompt", "missing prompt ID", "original prompt ID",
		"meta prompt", "compact summary", "visible-only prompt",
		"removed queue", "dequeued queue", "cleared queue", "pending queue", "unknown queue operation",
		"enqueue after duration", "attachment after duration", "anchored compaction", "unanchored compaction",
		"compaction with pending tool", "missing continuation flag", "blocked continuation",
		"route and stop hook attachments", "non-stop hook attachment", "route after duration", "new API request",
	} {
		t.Run(scenario, func(t *testing.T) {
			since := time.Now().Add(-time.Second).UnixMilli()
			binding := record.SessionBinding{Directory: t.TempDir(), ProviderID: fixture.ReportProviderID}
			const prompt = "Original prompt"
			state := record.Lifecycle{Binding: binding, TurnID: "prompt", PromptHash: record.Hash(prompt)}
			input := prompt
			if scenario == "folded original only" {
				input = "\n\n<pasted_content id=\"transport\">\n" + prompt + "\n</pasted_content id=\"transport\">\n"
			}
			row := func(kind, id, parent string, offset int64) map[string]any {
				return map[string]any{
					"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID,
					"cwd": binding.Directory, "timestamp": time.UnixMilli(since + offset).UTC().Format(time.RFC3339Nano),
				}
			}
			duration := func(id, parent string, offset int64) map[string]any {
				r := row("system", id, parent, offset)
				r["subtype"], r["durationMs"] = "turn_duration", 1
				return r
			}
			queue := func(operation string) map[string]any {
				return map[string]any{"type": "queue-operation", "operation": operation, "sessionId": binding.ProviderID}
			}
			hookAttachment := func(kind, event, id, parent string, offset int64) map[string]any {
				r := row("attachment", id, parent, offset)
				r["attachment"] = map[string]any{"type": kind, "hookEvent": event}
				return r
			}
			original := fixture.ClaudeDeniedCompletionTrace(binding, input, since)[:4]
			original = append(original, duration("original-duration", "owned-final", 5))
			followup := row("user", "followup", "owned-final", 6)
			followup["promptId"], followup["message"] = "next", map[string]any{"content": "Continue"}
			final := row("assistant", "final", "followup", 10)
			final["message"] = map[string]any{"stop_reason": "end_turn", "content": "Finished"}
			stop := row("system", "stop", "final", 13)
			stop["subtype"], stop["preventedContinuation"] = "stop_hook_summary", false
			stop["hookErrors"], stop["failedHookErrorIndexes"] = []string{"roami: not found"}, []int{0}
			finished := duration("final-duration", "stop", 14)
			tail := []map[string]any{final, stop, finished}
			rows := append(original, followup)
			switch scenario {
			case "plain original only", "folded original only":
				rows, tail = original, nil
			case "missing prompt ID":
				delete(followup, "promptId")
			case "original prompt ID":
				followup["promptId"] = state.TurnID
			case "meta prompt":
				followup["isMeta"] = true
			case "compact summary":
				followup["isCompactSummary"] = true
			case "visible-only prompt":
				followup["isVisibleInTranscriptOnly"] = true
			case "removed queue":
				rows = append(rows, queue("enqueue"), queue("remove"))
			case "dequeued queue":
				rows = append(rows, queue("enqueue"), queue("dequeue"))
			case "cleared queue":
				rows = append(rows, queue("enqueue"), queue("enqueue"), queue("popAll"))
			case "pending queue":
				rows = append(rows, queue("enqueue"), queue("enqueue"), queue("dequeue"))
			case "unknown queue operation":
				rows = append(rows, queue("unknown"))
			case "enqueue after duration":
				tail = append(tail, queue("enqueue"), queue("remove"))
			case "attachment after duration":
				attachment := row("attachment", "late-attachment", "final-duration", 15)
				attachment["attachment"] = map[string]any{"type": "file"}
				tail = append(tail, attachment)
			case "anchored compaction", "unanchored compaction", "compaction with pending tool":
				boundary := row("system", "boundary", "", 8)
				boundary["subtype"] = "compact_boundary"
				if scenario != "unanchored compaction" {
					boundary["logicalParentUuid"] = "followup"
				}
				final["parentUuid"] = "boundary"
				if scenario == "compaction with pending tool" {
					call := row("assistant", "tool", "followup", 7)
					call["message"] = map[string]any{"content": []map[string]any{{"type": "tool_use", "id": "read", "name": "Read"}}}
					boundary["logicalParentUuid"] = "tool"
					result := row("user", "result", "boundary", 9)
					result["message"] = map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "read", "content": "found"}}}
					rows = append(rows, call, boundary, result)
					final["parentUuid"] = "result"
				} else {
					rows = append(rows, boundary)
				}
			case "missing continuation flag":
				delete(stop, "preventedContinuation")
			case "blocked continuation":
				stop["preventedContinuation"] = true
			case "route and stop hook attachments":
				stop["parentUuid"] = "hook-success"
				tail = []map[string]any{
					final,
					{"type": "api-request-route", "sessionId": binding.ProviderID},
					hookAttachment("hook_non_blocking_error", "Stop", "hook-error", "final", 11),
					hookAttachment("hook_success", "Stop", "hook-success", "hook-error", 12),
					stop, finished,
				}
			case "non-stop hook attachment":
				stop["parentUuid"] = "other-hook"
				tail = []map[string]any{
					final, hookAttachment("hook_success", "PostToolUse", "other-hook", "final", 11), stop, finished,
				}
			case "route after duration":
				tail = append(tail, map[string]any{"type": "api-request-route", "sessionId": binding.ProviderID})
			case "new API request":
				tail = []map[string]any{final, {"type": "api-request-shape", "sessionId": binding.ProviderID}, stop, finished}
			}
			var want int64
			switch scenario {
			case "folded original only":
				want = since + 5
			case "changed prompt", "removed queue", "dequeued queue", "cleared queue", "anchored compaction",
				"route and stop hook attachments":
				want = since + 14
			}
			var transcript bytes.Buffer
			encoder := json.NewEncoder(&transcript)
			for _, r := range append(rows, tail...) {
				if err := encoder.Encode(r); err != nil {
					t.Fatal(err)
				}
			}
			if got := readClaudeChangedInputStop(&transcript, state, since); got != want {
				t.Fatalf("readClaudeChangedInputStop = %d, want %d", got, want)
			}
		})
	}
}

func TestClaudeChangedContinuationStopWithPrependedDraft(t *testing.T) {
	since := time.Now().Add(-time.Second).UnixMilli()
	binding := record.SessionBinding{Directory: t.TempDir(), ProviderID: fixture.ReportProviderID}
	const delegated = "Roami delegated task [b067].\nCheck members."
	expectedHash := record.Hash(delegated)
	// State still reflects the previous completed turn when UserPromptSubmit marked SESSION_PROMPT_MISMATCH.
	state := record.Lifecycle{Binding: binding, TurnID: "previous-turn", PromptHash: record.Hash("previous prompt")}
	row := func(kind, id, parent string, offset int64) map[string]any {
		return map[string]any{
			"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID,
			"cwd": binding.Directory, "timestamp": time.UnixMilli(since + offset).UTC().Format(time.RFC3339Nano),
		}
	}
	user := row("user", "u1", "prev-end", 2)
	user["promptId"] = "changed-turn"
	user["message"] = map[string]any{
		"content": "现在要让他们持续工作啊\n\n<pasted_content id=\"b244\">\n" + delegated + "\n</pasted_content id=\"b244\">\n",
	}
	thinking := row("assistant", "a1", "u1", 5)
	thinking["message"] = map[string]any{
		"stop_reason": "end_turn",
		"content":     []map[string]any{{"type": "thinking", "thinking": "checked"}},
	}
	final := row("assistant", "a2", "a1", 8)
	final["message"] = map[string]any{
		"stop_reason": "end_turn",
		"content":     []map[string]any{{"type": "text", "text": "Done"}},
	}
	hook := row("attachment", "h1", "a2", 10)
	hook["attachment"] = map[string]any{"type": "hook_success", "hookEvent": "Stop"}
	stop := row("system", "s1", "h1", 12)
	stop["subtype"], stop["preventedContinuation"] = "stop_hook_summary", false
	dur := row("system", "d1", "s1", 14)
	dur["subtype"], dur["durationMs"] = "turn_duration", 12

	var transcript bytes.Buffer
	enc := json.NewEncoder(&transcript)
	for _, r := range []map[string]any{user, thinking, final, hook, stop, dur} {
		if err := enc.Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	gotMS, gotTurn := readClaudeChangedInputStopWith(&transcript, state, since, expectedHash)
	if gotMS != since+14 || gotTurn != "changed-turn" {
		t.Fatalf("readClaudeChangedInputStopWith = (%d, %q), want (%d, %q)", gotMS, gotTurn, since+14, "changed-turn")
	}
	// Reject if prompt does not contain the expected delegated payload.
	var unrelated bytes.Buffer
	user["message"] = map[string]any{"content": "unrelated prompt"}
	enc2 := json.NewEncoder(&unrelated)
	for _, r := range []map[string]any{user, thinking, final, hook, stop, dur} {
		if err := enc2.Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	if ms, turn := readClaudeChangedInputStopWith(&unrelated, state, since, expectedHash); ms != 0 || turn != "" {
		t.Fatalf("unrelated prompt accepted: (%d, %q)", ms, turn)
	}
}
