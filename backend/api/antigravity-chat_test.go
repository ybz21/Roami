package api

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAntigravitySelectsOnlyActivePane(t *testing.T) {
	const active = "session-a\t$3:42\t%7\t31\t99\t1\t80\t40\t/tmp/synthetic"
	const inactive = "session-a\t$3:42\t%5\t19\t99\t0\t80\t40\t/tmp/synthetic"
	want := antigravityPane{identity: "$3:42", id: "%7", pid: 31}
	if got := activeAntigravityPanes(parseSessionPanes(inactive + "\n" + active))["session-a"]; got != want {
		t.Fatalf("pane %+v, want %+v", got, want)
	}
	if got := activeAntigravityPanes(parseSessionPanes(active + "\n" + active))["session-a"]; got.pid != 0 {
		t.Fatalf("ambiguous result %+v", got)
	}
}

func TestAntigravityTranscriptMessage(t *testing.T) {
	for _, tc := range []struct {
		record, role, text string
	}{
		{`{"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nPrompt\n</USER_REQUEST>\n<ADDITIONAL_METADATA>private metadata</ADDITIONAL_METADATA>"}`, "user", "Prompt"},
		{`{"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nTruncated prompt"}`, "user", "Truncated prompt"},
		{`{"type":"PLANNER_RESPONSE","status":"DONE","content":"Answer"}`, "assistant", "Answer"},
		{`{"type":"PLANNER_RESPONSE","status":"RUNNING","content":"partial"}`, "", ""},
		{`{"type":"RUN_COMMAND","status":"DONE","content":"tool output"}`, "", ""},
		{`{"type":"PLANNER_RESPONSE","status":`, "", ""},
	} {
		msg, ok := antigravityMessage(transcriptLine{At: 64, Text: []byte(tc.record)})
		if ok != (tc.role != "") || msg.Role != tc.role || (ok && (msg.Blocks[0].Text != tc.text || msg.ID != "64")) {
			t.Errorf("%s: %+v %t", tc.record, msg, ok)
		}
	}
}

func TestAntigravityTranscriptParsesThinkingToolsStatusAndPending(t *testing.T) {
	lines := []transcriptLine{
		{At: 0, Text: []byte(`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-01T02:11:21Z","content":"<USER_REQUEST>\nCheck repo\n</USER_REQUEST>"}`)},
		{At: 100, Text: []byte(`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-01T02:11:22Z","model":"gemini-4-neon-high","input_tokens":1200,"cache_read_tokens":800,"thinking":"Inspect git status first","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"git status\"","toolSummary":"\"Check git status\""}},{"name":"read_file","args":{"Path":"\"/repo/a.go\"","StartLine":"10"}}]}`)},
		{At: 200, Text: []byte(`{"step_index":2,"type":"GENERIC","status":"DONE","created_at":"2026-12-01T02:11:23Z","content":"Created At: 2026-12-01T10:11:23+08:00\nCompleted At: 2026-12-01T10:11:24+08:00\nCommand exited with code 128.\n\nfatal: not a git repo"}`)},
		{At: 300, Text: []byte(`{"step_index":3,"type":"GENERIC","status":"DONE","created_at":"2026-12-01T02:11:24Z","content":"Created At: 2026-12-01T10:11:24+08:00\nCompleted At: 2026-12-01T10:11:24+08:00\n10: package main"}`)},
	}
	msgs, status, truncated, pending := parseAntigravityLines(lines, 50)
	if truncated || !pending {
		t.Fatalf("truncated=%t pending=%t, want false true", truncated, pending)
	}
	if status.Model != "gemini-4-neon-high" || status.Used != 2000 || status.Window != largeCtxWindow {
		t.Fatalf("unexpected status: %+v", status)
	}
	if len(msgs) != 4 {
		t.Fatalf("len(msgs) = %d, want 4 (%+v)", len(msgs), msgs)
	}
	assistant := msgs[1]
	if assistant.Role != "assistant" || len(assistant.Blocks) != 3 {
		t.Fatalf("assistant blocks = %+v", assistant.Blocks)
	}
	if assistant.Blocks[0].Kind != "thinking" || assistant.Blocks[0].Text != "Inspect git status first" {
		t.Fatalf("thinking block = %+v", assistant.Blocks[0])
	}
	if assistant.Blocks[1].Kind != "tool_use" || assistant.Blocks[1].Name != "run_command" {
		t.Fatalf("first tool_use = %+v", assistant.Blocks[1])
	}
	var cmdArgs map[string]any
	if err := json.Unmarshal([]byte(assistant.Blocks[1].Input), &cmdArgs); err != nil || cmdArgs["command"] != "git status" || cmdArgs["description"] != "Check git status" {
		t.Fatalf("normalized run_command input = %s (err=%v)", assistant.Blocks[1].Input, err)
	}
	var readArgs map[string]any
	if err := json.Unmarshal([]byte(assistant.Blocks[2].Input), &readArgs); err != nil || readArgs["file_path"] != "/repo/a.go" {
		t.Fatalf("normalized read_file input = %s (err=%v)", assistant.Blocks[2].Input, err)
	}
	if msgs[2].Role != "tool" || msgs[2].Blocks[0].ToolUseID != assistant.Blocks[1].ID || !msgs[2].Blocks[0].IsError || strings.Contains(msgs[2].Blocks[0].Text, "Created At:") {
		t.Fatalf("first tool_result = %+v", msgs[2].Blocks[0])
	}
	if msgs[3].Role != "tool" || msgs[3].Blocks[0].ToolUseID != assistant.Blocks[2].ID || msgs[3].Blocks[0].IsError || msgs[3].Blocks[0].Text != "10: package main" {
		t.Fatalf("second tool_result = %+v", msgs[3].Blocks[0])
	}

	// Final assistant text response clears pending.
	lines = append(lines, transcriptLine{At: 400, Text: []byte(`{"step_index":4,"type":"PLANNER_RESPONSE","status":"DONE","content":"All done."}`)})
	msgs, _, _, pending = parseAntigravityLines(lines, 50)
	if pending || !msgs[len(msgs)-1].Final {
		t.Fatalf("expected non-pending final message: pending=%t last=%+v", pending, msgs[len(msgs)-1])
	}
}

func TestAntigravityTranscriptPageDropsIncompleteTail(t *testing.T) {
	source := strings.NewReader("first\nsecond\npartial")
	lines, more, err := antigravityPage(source.ReadAt, source.Size(), 0, 1)
	if err != nil || more || len(lines) != 2 || string(lines[1].Text) != "second" {
		t.Fatalf("lines %+v, more %t, err %v", lines, more, err)
	}
	if got := lastComplete(lines, 0); got != 13 {
		t.Fatalf("cursor %d", got)
	}
}
