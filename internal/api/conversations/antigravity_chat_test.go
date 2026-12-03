package conversations

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
)

func TestAntigravityPageMessagesShortReadAfterTruncate(t *testing.T) {
	// 真实临时文件：Stat 取旧 size 后原地截短，ReadAt 按旧 size 读提前 EOF。
	//  handler 须把这种短读落到绑定/版本复核走 retry，而非直接 empty 清空快照。
	line := `{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}` + "\n"
	path := filepath.Join(t.TempDir(), "transcript.jsonl")
	if err := os.WriteFile(path, []byte(strings.Repeat(line, 40)), 0o600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		t.Fatal(err)
	}
	oldSize := info.Size()
	if _, _, _, _, _, err := antigravityPageMessages(f.ReadAt, oldSize, 0, 50); err != nil {
		t.Fatalf("intact file read failed: %v", err)
	}
	if err := f.Truncate(oldSize / 2); err != nil {
		t.Fatal(err)
	}
	if _, _, _, _, _, err := antigravityPageMessages(f.ReadAt, oldSize, 0, 50); err == nil {
		t.Fatal("expected short-read error after in-place truncate")
	}
}

func TestAntigravityConversationIdentityStableAcrossAppend(t *testing.T) {
	binding := agentstartup.AntigravityConversation{Process: "linux:42:99", Generation: 1, ID: "conv-uuid"}
	base := antigravityConversationIdentity(binding)
	// 同一绑定：append、原地重写、原子替换（inode 变）都不改对话身份——那些留给 file 版本校验，
	// 前端按同一对话向新版本补页恢复锚点。
	if again := antigravityConversationIdentity(binding); again != base {
		t.Fatalf("same binding changed identity: %s != %s", again, base)
	}
	// 新对话（Generation/ID 变）或换绑（Process 变）→ 身份变
	if g := antigravityConversationIdentity(agentstartup.AntigravityConversation{Process: binding.Process, Generation: 2, ID: binding.ID}); g == base {
		t.Fatal("generation bump kept identity")
	}
	if id := antigravityConversationIdentity(agentstartup.AntigravityConversation{Process: binding.Process, Generation: 1, ID: "other-uuid"}); id == base {
		t.Fatal("conversation id change kept identity")
	}
	if p := antigravityConversationIdentity(agentstartup.AntigravityConversation{Process: "linux:43:1", Generation: 1, ID: binding.ID}); p == base {
		t.Fatal("rebind kept identity")
	}
}

func TestAntigravitySelectsOnlyActivePane(t *testing.T) {
	const active = "session-a\t$3:42\t%7\t31\t99\t1\t80\t40\t/tmp/synthetic"
	const inactive = "session-a\t$3:42\t%5\t19\t99\t0\t80\t40\t/tmp/synthetic"
	want := antigravityPane{identity: "$3:42", id: "%7", pid: 31}
	if got := activeAntigravityPanes(ParseSessionPanes(inactive + "\n" + active))["session-a"]; got != want {
		t.Fatalf("pane %+v, want %+v", got, want)
	}
	if got := activeAntigravityPanes(ParseSessionPanes(active + "\n" + active))["session-a"]; got.pid != 0 {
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

func TestAntigravityPaginationPairsToolsAcrossRawWindow(t *testing.T) {
	traverse := func(t *testing.T, raw string) []cMsg {
		t.Helper()
		source := strings.NewReader(raw)
		var all []cMsg
		before := int64(0)
		for pages := 0; pages < 10; pages++ {
			msgs, _, _, earlier, _, err := antigravityPageMessages(source.ReadAt, source.Size(), before, defaultTranscriptTail)
			if err != nil {
				t.Fatalf("page %d (before=%d): %v", pages, before, err)
			}
			all = append(msgs, all...)
			if earlier == 0 {
				return all
			}
			if before > 0 && earlier >= before {
				t.Fatalf("pagination did not advance: before=%d earlier=%d", before, earlier)
			}
			before = earlier
		}
		t.Fatalf("did not reach beginning of transcript: remaining before=%d", before)
		return nil
	}

	t.Run("single call separated by 210 raw lines", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"echo hi\""}}]}` + "\n")
		for i := 1; i <= 210; i++ {
			b.WriteString(`{"step_index":` + jsonInt(i) + `,"type":"RUN_COMMAND","status":"RUNNING","content":"noise"}` + "\n")
		}
		b.WriteString(`{"step_index":211,"type":"GENERIC","status":"DONE","content":"hi"}` + "\n")
		b.WriteString(`{"step_index":212,"type":"PLANNER_RESPONSE","status":"DONE","content":"Finished."}` + "\n")

		all := traverse(t, b.String())
		if len(all) != 3 || all[0].Role != "assistant" || all[1].Role != "tool" || all[2].Role != "assistant" {
			t.Fatalf("unexpected messages: %+v", all)
		}
		if all[1].Blocks[0].ToolUseID != all[0].Blocks[0].ID {
			t.Fatalf("tool_result ID = %q, want %q", all[1].Blocks[0].ToolUseID, all[0].Blocks[0].ID)
		}
	})

	t.Run("multi call split across raw window", func(t *testing.T) {
		var b strings.Builder
		b.WriteString(`{"step_index":0,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"echo hi\""}},{"name":"read_file","args":{"Path":"\"/repo/x.go\""}}]}` + "\n")
		b.WriteString(`{"step_index":1,"type":"GENERIC","status":"DONE","content":"hi"}` + "\n")
		for i := 2; i < 215; i++ {
			b.WriteString(`{"step_index":` + jsonInt(i) + `,"type":"RUN_COMMAND","status":"RUNNING","content":"noise"}` + "\n")
		}
		b.WriteString(`{"step_index":215,"type":"GENERIC","status":"DONE","content":"package main"}` + "\n")
		b.WriteString(`{"step_index":216,"type":"PLANNER_RESPONSE","status":"DONE","content":"Finished."}` + "\n")

		all := traverse(t, b.String())
		roles := make([]string, len(all))
		for i, m := range all {
			roles[i] = m.Role
		}
		wantRoles := []string{"assistant", "tool", "tool", "assistant"}
		if strings.Join(roles, ",") != strings.Join(wantRoles, ",") {
			t.Fatalf("roles = %v, want %v", roles, wantRoles)
		}
		if all[1].Blocks[0].ToolUseID != all[0].Blocks[0].ID {
			t.Fatalf("first tool_result ID = %q, want %q", all[1].Blocks[0].ToolUseID, all[0].Blocks[0].ID)
		}
		if all[2].Blocks[0].ToolUseID != all[0].Blocks[1].ID {
			t.Fatalf("second tool_result ID = %q, want %q", all[2].Blocks[0].ToolUseID, all[0].Blocks[1].ID)
		}
	})
}

func jsonInt(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}
