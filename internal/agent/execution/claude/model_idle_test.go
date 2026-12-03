package claude

import (
	"bytes"
	"encoding/json"
	"testing"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeIdleAfterRefusedCompactionAndLocalDiagnostics(t *testing.T) {
	const prefix = "{\"type\":\"assistant\",\"uuid\":\"stopped\"}\n"
	binding := execrecord.SessionBinding{ProviderID: "provider", Directory: "/project"}
	parent := "stopped"
	record := func(kind, id, body string, meta bool) map[string]any {
		r := map[string]any{"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID, "cwd": binding.Directory, "isMeta": meta}
		if kind == "user" {
			r["promptId"] = "diagnosis"
			r["message"] = map[string]any{"content": body}
		} else {
			r["subtype"], r["content"] = "local_command", body
		}
		parent = id
		return r
	}
	records := []map[string]any{
		{"type": "file-history-snapshot"},
		record("user", "caveat", ClaudeLocalCommandCaveat, true),
		record("user", "compact", "<command-name>/compact</command-name>\n <command-message>compact</command-message>\n <command-args>Keep the existing task</command-args>", false),
		record("system", "failed", "<local-command-stderr>Error during compaction: API Error: 400 MODEL_HTTP_400</local-command-stderr>", false),
		record("system", "context", "<command-name>/context</command-name>\n <command-message>context</command-message>\n <command-args></command-args>", false),
		record("system", "output", "<local-command-stdout> \x1b[1mContext usage\x1b[22m\n report</local-command-stdout>", false),
		record("user", "summary", "## Context Usage\n\n**Model:** roami-claude/free", true),
	}
	var transcript bytes.Buffer
	transcript.WriteString(prefix)
	for _, r := range records {
		if err := json.NewEncoder(&transcript).Encode(r); err != nil {
			t.Fatal(err)
		}
	}
	stopped := true
	result := execrecord.Result{State: "failed", ErrorCode: "CLAUDE_COMPACTION_INPUT_REJECTED",
		StopEvidence: execrecord.Hash(prefix), InputStopped: &stopped, OutcomeKnown: &stopped}
	state := execrecord.Lifecycle{Binding: binding}
	if !ClaudeModelIdleResult(result) || !claudeModelIdleTranscript(transcript.Bytes(), state, result) {
		t.Fatal("settled refusal followed by complete local diagnostics did not establish idle")
	}
	for _, fault := range []struct{ name, from, to string }{
		{"changed prefix", "\"stopped\"", "\"different\""},
		{"changed provider", "\"provider\"", "\"different\""},
		{"wrong parent", "\"parentUuid\":\"output\"", "\"parentUuid\":\"stopped\""},
		{"new request", "\"user\"", "\"api-request\""},
		{"real assistant work", "\"user\"", "\"assistant\""},
		{"different command", "/context", "/rewind"},
		{"successful compact", "API Error: 400 MODEL_HTTP_400", "Compacted"},
		{"new user input", "**Model:** roami-claude/free", "do another task"},
	} {
		t.Run(fault.name, func(t *testing.T) {
			changed := bytes.Replace(transcript.Bytes(), []byte(fault.from), []byte(fault.to), 1)
			if bytes.Equal(transcript.Bytes(), changed) || claudeModelIdleTranscript(changed, state, result) {
				t.Fatal("unproven idle accepted")
			}
		})
	}
	cut := bytes.LastIndex(bytes.TrimSuffix(transcript.Bytes(), []byte("\n")), []byte("\n"))
	if claudeModelIdleTranscript(transcript.Bytes()[:cut+1], state, result) {
		t.Fatal("partial context diagnostic accepted")
	}
	no := false
	result.OutcomeKnown = &no
	if ClaudeModelIdleResult(result) {
		t.Fatal("unknown outcome accepted")
	}
}

func TestClaudeIdleModelSelectionRequiresSameModelAndNoNewWork(t *testing.T) {
	binding := execrecord.SessionBinding{ProviderID: "provider", Directory: "/project"}
	user := func(id, text string) map[string]any {
		return map[string]any{"type": "user", "sessionId": "provider", "cwd": "/project", "promptId": id, "message": map[string]any{"content": text}}
	}
	caveat := user("picker", ClaudeLocalCommandCaveat)
	caveat["isMeta"] = true
	records := []map[string]any{user("task", "initial input"), {"type": "assistant", "sessionId": "provider", "cwd": "/project", "timestamp": "2026-11-18T00:00:00Z", "message": map[string]any{"content": []any{map[string]any{"type": "text", "text": "Ready"}}}}, caveat, user("picker", "<command-name>/model</command-name>\n <command-message>model</command-message>\n <command-args></command-args>"), user("picker", "<local-command-stdout>Set model to `free` and saved as your default for new sessions</local-command-stdout>"), {"type": "cost-state", "sessionId": "provider"}}
	encode := func(rs []map[string]any) []byte {
		var data []byte
		for _, r := range rs {
			b, err := json.Marshal(r)
			if err != nil {
				t.Fatal(err)
			}
			data = append(data, b...)
			data = append(data, '\n')
		}
		return data
	}
	verify := func(data []byte) bool {
		return claudeSameModelSuffix(data, binding, "task", execrecord.Hash("initial input"), "Ready", 1794960001000, "free")
	}
	if !verify(encode(records)) {
		t.Fatal("same-model local command rejected")
	}
	repaired := append([]map[string]any{}, records...)
	repaired[4] = user("picker", "<local-command-stdout>Set model to `workbuddy`</local-command-stdout>")
	repairCaveat := user("repair", ClaudeLocalCommandCaveat)
	repairCaveat["isMeta"] = true
	repaired = append(repaired, repairCaveat,
		user("repair", "<command-name>/model</command-name>\n <command-message>model</command-message>\n <command-args></command-args>"),
		user("repair", "<local-command-stdout>Set model to `free` for this session only</local-command-stdout>"))
	if !verify(encode(repaired)) {
		t.Fatal("a proven return to the configured model did not restore idle")
	}
	if verify(encode(append(repaired, user("later", "new work")))) {
		t.Fatal("repair acknowledged subsequent work as idle")
	}
	wrapped := append([]map[string]any{}, records...)
	wrapped[0] = user("task", "\n\n<pasted_content id=\"fixture\">\ninitial input\n</pasted_content id=\"fixture\">\n")
	if !verify(encode(wrapped)) {
		t.Fatal("same-model local command after an exact wrapped input rejected")
	}
	wrapped[0] = user("task", "\n\n<pasted_content id=\"fixture\">\nchanged input\n</pasted_content id=\"fixture\">\n")
	if verify(encode(wrapped)) {
		t.Fatal("changed wrapped input accepted")
	}
	for _, name := range []string{"different model", "new user", "tool activity", "new request", "partial picker", "foreign provider", "invalid JSON"} {
		t.Run(name, func(t *testing.T) {
			rs := append([]map[string]any{}, records...)
			switch name {
			case "different model":
				rs[4] = user("picker", "<local-command-stdout>Set model to `paid`</local-command-stdout>")
			case "new user":
				rs = append(rs, user("new", "do work"))
			case "tool activity":
				rs = append(rs, map[string]any{"type": "assistant", "sessionId": "provider", "message": map[string]any{"content": []any{map[string]any{"type": "tool_use", "name": "Bash"}}}})
			case "new request":
				rs = append(rs, map[string]any{"type": "api-request"})
			case "partial picker":
				rs = rs[:4]
			case "foreign provider":
				rs = append(rs, map[string]any{"type": "cost-state", "sessionId": "other"})
			}
			data := encode(rs)
			if name == "invalid JSON" {
				data = append(data, '{')
			}
			if verify(data) {
				t.Fatal("unproven idle accepted")
			}
		})
	}
}
