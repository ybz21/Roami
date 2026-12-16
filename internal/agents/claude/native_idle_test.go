package claude

import (
	"encoding/json"
	"strings"
	"testing"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeNativeIdleRequiresSameTurnStopAndActualModel(t *testing.T) {
	state := execrecord.Lifecycle{Executor: "claude", Model: "free", State: "idle", TurnID: "human-turn", PromptHash: execrecord.Hash("continue"), Binding: execrecord.SessionBinding{ProviderID: "provider", Directory: "/project"}}
	state.ClaudeStop = &execrecord.ClaudeStop{PromptID: state.TurnID, PromptHash: state.PromptHash, Summary: "Done", Idle: true}
	var data []byte
	for _, record := range []map[string]any{
		{"type": "user", "sessionId": "provider", "cwd": "/project", "promptId": "human-turn", "message": map[string]any{"content": "continue"}},
		{"type": "api-request-shape", "sessionId": "provider", "cwd": "/project"},
		{"type": "api-request-route"},
		{"type": "assistant", "sessionId": "provider", "cwd": "/project", "message": map[string]any{"model": "roami-claude/free", "content": "Done", "stop_reason": "end_turn"}},
	} {
		b, _ := json.Marshal(record)
		data = append(data, append(b, '\n')...)
	}
	if !claudeNativeIdleEvidence(data, state) {
		t.Fatal("authenticated native idle rejected")
	}
	for _, name := range []string{"model", "new input", "wrong provider", "missing idle", "wrong stop", "pending tool", "active launch", "partial", "later shape"} {
		t.Run(name, func(t *testing.T) {
			s, stop, input := state, *state.ClaudeStop, string(data)
			s.ClaudeStop = &stop
			switch name {
			case "model":
				input = strings.ReplaceAll(input, "roami-claude/free", "paid")
			case "new input":
				input += `{"type":"user","message":{"content":"new"}}` + "\n"
			case "wrong provider":
				input = strings.ReplaceAll(input, "provider", "other")
			case "missing idle":
				stop.Idle = false
			case "wrong stop":
				stop.PromptID = "old"
			case "pending tool":
				s.Tools = map[string]bool{"tool": true}
			case "active launch":
				s.LaunchKey = "running"
			case "later shape":
				input += `{"type":"api-request-shape","sessionId":"provider","cwd":"/project"}` + "\n"
			case "partial":
				input = strings.TrimSuffix(input, "\n")
			}
			if claudeNativeIdleEvidence([]byte(input), s) {
				t.Fatal("unconfirmed native idle accepted")
			}
		})
	}
}

func TestReadClaudeInterruptedEvidenceIgnoresAPIRequestRoute(t *testing.T) {
	dir := t.TempDir()
	binding := execrecord.SessionBinding{ProviderID: "provider", Directory: dir}
	turn := "turn-1"
	prompt := "hello"
	hash := execrecord.Hash(prompt)
	records := []map[string]any{
		{"type": "user", "sessionId": "provider", "cwd": dir, "uuid": "u1", "promptId": turn, "timestamp": "2026-12-16T10:00:00Z", "message": map[string]any{"content": prompt}},
		{"type": "api-request-route"},
		{"type": "assistant", "sessionId": "provider", "cwd": dir, "uuid": "a1", "parentUuid": "u1", "timestamp": "2026-12-16T10:00:01Z", "message": map[string]any{"content": []map[string]any{{"type": "tool_use", "id": "t1", "name": "Bash", "input": map[string]any{"command": "echo hi"}}}}},
		{"type": "api-request-route"},
		{"type": "user", "sessionId": "provider", "cwd": dir, "uuid": "u2", "parentUuid": "a1", "promptId": turn, "timestamp": "2026-12-16T10:00:02Z", "message": map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "t1", "content": "rejected"}}}},
		{"type": "user", "sessionId": "provider", "cwd": dir, "uuid": "u3", "parentUuid": "u2", "promptId": turn, "timestamp": "2026-12-16T10:00:03Z", "message": map[string]any{"content": []map[string]any{{"type": "text", "text": "[Request interrupted by user for tool use]"}}}},
	}
	var buf strings.Builder
	for _, r := range records {
		b, _ := json.Marshal(r)
		buf.Write(b)
		buf.WriteByte('\n')
	}
	since := int64(1797415201000) // 2026-12-16T10:00:01Z
	res, digest, _ := readClaudeInterruptedEvidence(binding, turn, hash, since, strings.NewReader(buf.String()))
	if res == nil || res.ErrorCode != "CLAUDE_SESSION_INTERRUPTED" || digest == "" {
		t.Fatalf("interrupted evidence with api-request-route should succeed, got res=%+v digest=%q", res, digest)
	}
}

func TestReadClaudeTerminalOutcomeIgnoresTrailingAPIRequestRoute(t *testing.T) {
	dir := t.TempDir()
	binding := execrecord.SessionBinding{
		Directory:  dir,
		ProviderID: "sess-1",
	}
	prompt := "hello world"
	hash := execrecord.Hash(prompt)
	turn := "turn-1"
	prevented := false
	records := []map[string]any{
		{
			"type":      "user",
			"uuid":      "u1",
			"sessionId": "sess-1",
			"cwd":       dir,
			"promptId":  turn,
			"timestamp": "2026-12-16T10:00:05.000Z",
			"message":   map[string]any{"role": "user", "content": prompt},
		},
		{
			"type":       "assistant",
			"uuid":       "a1",
			"parentUuid": "u1",
			"sessionId":  "sess-1",
			"promptId":   turn,
			"timestamp":  "2026-12-16T10:00:06.000Z",
			"message": map[string]any{
				"role":        "assistant",
				"stop_reason": "end_turn",
				"content":     []map[string]any{{"type": "text", "text": "done"}},
			},
		},
		{
			"type":                   "system",
			"subtype":                "stop_hook_summary",
			"uuid":                   "s1",
			"parentUuid":             "a1",
			"session_id":             "sess-1",
			"timestamp":              "2026-12-16T10:00:07.000Z",
			"preventedContinuation":  prevented,
			"hookErrors":             []any{},
			"failedHookErrorIndexes": []any{},
			"hookAdditionalContext":  []any{},
		},
		{"type": "system", "subtype": "turn_duration", "uuid": "s2", "parentUuid": "s1", "timestamp": "2026-12-16T10:00:07.100Z"},
		{"type": "atis-latch"},
		{"type": "api-request-route"},
	}
	var buf strings.Builder
	for _, r := range records {
		b, err := json.Marshal(r)
		if err != nil {
			t.Fatal(err)
		}
		buf.Write(b)
		buf.WriteByte('\n')
	}
	since := int64(1797415201000)
	res, _ := readClaudeTerminalOutcome(binding, turn, hash, since, "", claudeStopHook, strings.NewReader(buf.String()))
	if res == nil || res.State != "succeeded" || res.Summary != "done" {
		t.Fatalf("terminal outcome with trailing api-request-route should succeed, got %+v", res)
	}
}

func TestClaudeInputHashAcceptsPastedContentWithoutOuterNewlines(t *testing.T) {
	expected := "hello\n\n[b75d65ec]"
	hash := execrecord.Hash(expected)
	wrapped := "<pasted_content id=\"b244\">\n" + expected + "\n</pasted_content id=\"b244\">"
	if got := ClaudeInputHash(wrapped, hash); got != hash {
		t.Fatalf("expected %s, got %s", hash, got)
	}
}
