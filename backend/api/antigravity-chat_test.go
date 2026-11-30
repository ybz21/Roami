package api

import (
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
