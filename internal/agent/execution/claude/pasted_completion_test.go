package claude

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeTerminalEvidenceReadsLongProviderHistory(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	since := time.Now().Add(-time.Minute).UnixMilli()
	records := completionCompanionTrace(binding, prompt, since)
	file, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	padding := []byte(`{"type":"file-history-snapshot","description":"` + strings.Repeat("x", 1<<20) + `"}` + "\n")
	for range 65 {
		if _, err := file.Write(padding); err != nil {
			t.Fatal(err)
		}
	}
	encoder := json.NewEncoder(file)
	for _, record := range records {
		if err := encoder.Encode(record); err != nil {
			t.Fatal(err)
		}
	}

	result, digest, completed := claudeCompletedEvidence(binding, "prompt", execrecord.Hash(prompt), since)
	if result == nil || result.State != "succeeded" || len(digest) != 64 || completed["bash-1"] == 0 {
		t.Fatal("missing bound terminal outcome after retained history")
	}

	result.StopEvidence = digest
	state := execrecord.Lifecycle{Binding: binding, TurnID: "prompt", PromptHash: execrecord.Hash(prompt), EndedIdle: true}
	spec := execrecord.Spec{TimeoutSeconds: 60}
	receipt := execrecord.Receipt{DeadlineMS: since + 60_000}
	if err := encoder.Encode(map[string]any{"type": "cost-state", "sessionId": binding.ProviderID}); err != nil {
		t.Fatal(err)
	}
	if !claudeSuccessfulRecoveryProven(state, launch, spec, receipt, *result) {
		t.Fatal("recovery lost the completed turn after the large transcript and idle bookkeeping")
	}
	mismatch := *result
	mismatch.FinishedMS++
	if claudeSuccessfulRecoveryProven(state, launch, spec, receipt, mismatch) {
		t.Fatal("recovery accepted a different completion time")
	}
	if err := encoder.Encode(map[string]any{"type": "user", "promptId": "later", "sessionId": binding.ProviderID}); err != nil {
		t.Fatal(err)
	}
	if result, _, _ := claudeCompletedEvidence(binding, "prompt", execrecord.Hash(prompt), since); result != nil {
		t.Fatal("accepted an earlier outcome with a later user input")
	}
	if claudeSuccessfulRecoveryProven(state, launch, spec, receipt, *result) {
		t.Fatal("recovery accepted a later user input")
	}
}

func TestLegacyRecoveryDigestRejectsSettledTurnWithQueuedInput(t *testing.T) {
	binding, path, launch, prompt := fixture.ReportFixture(t)
	since := time.Now().Add(-time.Minute).UnixMilli()
	rows := completionCompanionTrace(binding, prompt, since)
	fixture.WriteReportRecords(t, path, rows)
	hash := execrecord.Hash(prompt)
	result, digest, _ := claudeCompletedEvidence(binding, "prompt", hash, since)
	if result == nil {
		t.Fatal("fixture has no settled turn")
	}
	result.StopEvidence = digest
	state := execrecord.Lifecycle{Binding: binding, TurnID: "prompt", PromptHash: hash, EndedIdle: true}
	spec := execrecord.Spec{TimeoutSeconds: 60}
	receipt := execrecord.Receipt{Binding: &binding, DeadlineMS: since + 60_000}
	session := Session{}
	if proof := session.LegacyRecoveryDigest(launch, spec, receipt, state, *result); proof != digest {
		t.Fatalf("settled turn lost its proof: %q", proof)
	}
	for _, queued := range []map[string]any{
		{"type": "queue-operation", "operation": "enqueue"},
		{"type": "attachment", "attachment": map[string]string{"type": "queued_command"}},
	} {
		fixture.WriteReportRecords(t, path, append(rows, queued))
		if proof := session.LegacyRecoveryDigest(launch, spec, receipt, state, *result); proof != "" {
			t.Fatalf("settled turn accepted %s after completion", queued["type"])
		}
	}
}

func TestWrappedClaudeCompletionRequiresUnblockedStopAndAllToolResults(t *testing.T) {
	for _, scenario := range []string{"complete", "missing tool result", "blocked stop", "missing stop fields", "new request", "async tool", "wrong input", "legacy observation failed", "legacy another hook failed", "legacy missing tool result", "legacy null failed hook index"} {
		t.Run(scenario, func(t *testing.T) {
			binding, path, _, _ := fixture.ReportFixture(t)
			raw := "owned task"
			payload := "\n\n<pasted_content id=\"84f2\">\n" + raw + "\n</pasted_content id=\"84f2\">\n"
			if scenario == "wrong input" {
				payload += "extra"
			}
			since := time.Now().Add(-10 * time.Second).UnixMilli()
			stamp := func(ms int64) string { return time.UnixMilli(since + ms).UTC().Format(time.RFC3339Nano) }
			r := func(kind, id, parent string, ms int64) map[string]any {
				return map[string]any{"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID, "cwd": binding.Directory, "timestamp": stamp(ms)}
			}
			user := r("user", "u1", "", 1000)
			user["promptId"] = "owned"
			user["message"] = map[string]any{"content": payload}
			tool := r("assistant", "a1", "u1", 2000)
			name := "Read"
			if scenario == "async tool" {
				name = "Agent"
			}
			tool["message"] = map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "read-1", "name": name, "input": map[string]any{}}}}
			output := r("user", "u2", "a1", 3000)
			output["promptId"] = "owned"
			output["message"] = map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "read-1", "content": "actual file"}}}
			final := r("assistant", "a2", "u2", 4000)
			final["message"] = map[string]any{"stop_reason": "end_turn", "content": []any{map[string]any{"type": "text", "text": "Draft retained"}}}
			stop := r("system", "s1", "a2", 5000)
			stop["subtype"] = "stop_hook_summary"
			stop["session_id"] = binding.ProviderID
			stop["preventedContinuation"] = scenario == "blocked stop"
			stop["hookErrors"] = []any{}
			stop["failedHookErrorIndexes"] = []any{}
			stop["hookAdditionalContext"] = []any{}
			if strings.HasPrefix(scenario, "legacy") {
				stop["hookErrors"] = []any{"Failed with non-blocking status code: SESSION_OBSERVATION_FAILED"}
				stop["failedHookErrorIndexes"] = []any{0}
				if scenario == "legacy another hook failed" {
					stop["hookErrors"] = []any{"Failed with non-blocking status code: SESSION_OBSERVATION_FAILED", "another hook failed"}
					stop["failedHookErrorIndexes"] = []any{0, 1}
				}
				if scenario == "legacy null failed hook index" {
					stop["failedHookErrorIndexes"] = []any{nil}
				}
			}
			if scenario == "missing stop fields" {
				delete(stop, "hookErrors")
			}
			rows := []map[string]any{user, tool, output, final, stop}
			if strings.HasSuffix(scenario, "missing tool result") {
				rows = []map[string]any{user, tool, final, stop}
			}
			if scenario == "new request" {
				next := r("user", "u3", "s1", 6000)
				next["promptId"] = "foreign"
				next["message"] = map[string]any{"content": "new work"}
				rows = append(rows, next)
			}
			fixture.WriteReportRecords(t, path, rows)
			result, _, _ := claudeCompletedEvidence(binding, "owned", execrecord.Hash(raw), since)
			if scenario == "complete" {
				if result == nil || result.State != "succeeded" || result.Summary != "Draft retained" {
					t.Fatal("missing actual completion", result)
				}
			} else if result != nil {
				t.Fatal("unconfirmed completion accepted", scenario)
			}
			policy := claudeCompletionPolicy{allowUnobservedLegacyStop: true}
			legacy, _, _ := observeClaudeTerminalEvidence(binding, "owned", execrecord.Hash(raw), since, "", policy)
			wantLegacy := scenario == "complete" || scenario == "legacy observation failed"
			if (legacy != nil) != wantLegacy {
				t.Fatalf("legacy completion = %+v, want observed=%v", legacy, wantLegacy)
			}
		})
	}
}

func TestClaudeGatewayRefusalAfterToolsPreservesKnownPartialOutcome(t *testing.T) {
	for _, scenario := range []string{"settled tools", "pending tool", "foreign provider", "new request", "untyped refusal", "settled HTTP 400", "HTTP 400 without tool marker", "HTTP 400 reported new tools", "HTTP 400 untyped", "HTTP 400 pending tool"} {
		t.Run(scenario, func(t *testing.T) {
			binding, path, launch, _ := fixture.ReportFixture(t)
			since := time.Now().Add(-10 * time.Second).UnixMilli()
			row := func(kind, id, parent string, ms int64) map[string]any {
				return map[string]any{
					"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID, "cwd": binding.Directory,
					"timestamp": time.UnixMilli(since + ms).UTC().Format(time.RFC3339Nano),
				}
			}
			user := row("user", "input", "", 1000)
			user["promptId"], user["message"] = "owned", map[string]any{"content": "owned task"}
			tool := row("assistant", "call", "input", 2000)
			tool["message"] = map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "bash-1", "name": "Bash"}}}
			output := row("user", "output", "call", 3000)
			output["promptId"] = "owned"
			output["message"] = map[string]any{"content": []any{map[string]any{"type": "tool_result", "tool_use_id": "bash-1", "is_error": true}}}
			failure := row("assistant", "refusal", "output", 4000)
			failure["isApiErrorMessage"], failure["failedResponseHadNoToolCall"] = true, true
			failure["apiErrorStatus"], failure["error"] = 503, "server_error"
			failure["message"] = map[string]any{
				"model": "<synthetic>", "role": "assistant", "stop_reason": "stop_sequence",
				"usage":   map[string]int{"input_tokens": 0, "output_tokens": 0},
				"content": []any{map[string]any{"type": "text", "text": `API Error: 503 {"error":{"code":"MODEL_ROUTE_NO_AVAILABLE_MEMBER"}}`}},
			}
			rows := []map[string]any{user, tool, output, failure}
			expected := "MODEL_ROUTE_NO_AVAILABLE_MEMBER"
			if strings.Contains(scenario, "HTTP 400") {
				expected = "MODEL_HTTP_400"
				failure["apiErrorStatus"], failure["apiErrorType"], failure["error"] = 400, "api_error", "unknown"
				failure["message"].(map[string]any)["content"] = []any{map[string]any{"type": "text", "text": "API Error: 400 MODEL_HTTP_400"}}
			}
			switch scenario {
			case "pending tool", "HTTP 400 pending tool":
				failure["parentUuid"] = "call"
				rows = []map[string]any{user, tool, failure}
			case "foreign provider":
				failure["sessionId"] = "foreign"
			case "new request":
				later := row("user", "next", "refusal", 5000)
				later["promptId"], later["message"] = "later", map[string]any{"content": "new work"}
				rows = append(rows, later)
			case "untyped refusal", "HTTP 400 reported new tools":
				failure["failedResponseHadNoToolCall"] = false
			case "HTTP 400 without tool marker":
				delete(failure, "failedResponseHadNoToolCall")
			case "HTTP 400 untyped":
				delete(failure, "apiErrorType")
			}
			fixture.WriteReportRecords(t, path, rows)
			result, digest, completed := claudeTerminalEvidence(binding, "owned", execrecord.Hash("owned task"), since, "", true)
			if scenario != "settled tools" && scenario != "settled HTTP 400" {
				if result != nil {
					t.Fatalf("unsafe partial outcome accepted: %+v", result)
				}
				return
			}
			if result == nil || result.State != "failed" || result.ErrorCode != "CLAUDE_MODEL_REQUEST_FAILED_AFTER_TOOLS" || result.Summary != expected || len(digest) != 64 || completed["bash-1"] == 0 {
				t.Fatalf("missing partial failure and tool proof: %+v", result)
			}
			if result, _, _ := claudeCompletedEvidence(binding, "owned", execrecord.Hash("owned task"), since); result != nil {
				t.Fatal("partial failure treated as success")
			}
			result.StopEvidence = digest
			state := execrecord.Lifecycle{Binding: binding, TurnID: "owned", PromptHash: execrecord.Hash("owned task"), EndedIdle: true}
			script := execrecord.Spec{TimeoutSeconds: 90}
			receipt := execrecord.Receipt{DeadlineMS: since + 90000}
			rows = append(rows, map[string]any{"type": "last-prompt"})
			for _, recovery := range []string{"passive exit history", "no idle proof", "changed digest", "changed refusal", "changed time", "new work"} {
				t.Run(recovery, func(t *testing.T) {
					current, saved := state, *result
					history := rows
					switch recovery {
					case "no idle proof":
						current.EndedIdle = false
					case "changed digest":
						saved.StopEvidence = strings.Repeat("a", 64)
					case "changed refusal":
						saved.Summary = "another refusal"
					case "changed time":
						saved.FinishedMS++
					case "new work":
						history = append(history, row("user", "late-request", "refusal", 5000))
					}
					fixture.WriteReportRecords(t, path, history)
					if got := claudeToolFailureRecoveryProven(current, launch, script, receipt, saved); got != (recovery == "passive exit history") {
						t.Fatalf("partial recovery accepted=%v", got)
					}
				})
			}
		})
	}
}

func TestClaudePermissionDenialSettlesOriginalTurnAsFailure(t *testing.T) {
	for _, scenario := range []string{"confirmed denial", "missing denial type", "after tool ran", "unrelated tool", "no harness marker", "wrong parent", "another tool pending", "later input"} {
		t.Run(scenario, func(t *testing.T) {
			binding, path, _, _ := fixture.ReportFixture(t)
			since := time.Now().Add(-10 * time.Second).UnixMilli()
			user := func(id, parent string, ms int64, contents any) map[string]any {
				return map[string]any{
					"type": "user", "uuid": id, "parentUuid": parent, "promptId": "owned",
					"sessionId": binding.ProviderID, "cwd": binding.Directory,
					"timestamp": time.UnixMilli(since + ms).UTC().Format(time.RFC3339Nano),
					"message":   map[string]any{"role": "user", "content": contents},
				}
			}
			input := user("input", "", 1000, "owned task")
			calls := []any{map[string]any{"type": "tool_use", "id": "bash-1", "name": "Bash"}}
			if scenario == "another tool pending" {
				calls = append(calls, map[string]any{"type": "tool_use", "id": "read-2", "name": "Read"})
			}
			call := user("call", "input", 2000, calls)
			call["type"] = "assistant"
			delete(call, "promptId")
			denial := user("denial", "call", 3000, []any{map[string]any{"type": "tool_result", "tool_use_id": "bash-1", "is_error": true}})
			denial["toolDenialBeforeRun"], denial["toolDenialKind"] = true, "user-rejected"
			denial["sourceToolAssistantUUID"], denial["toolUseResult"] = "call", "User rejected tool use"
			stopped := user("stopped", "denial", 4000, []any{map[string]any{"type": "text", "text": "[Request interrupted by user for tool use]"}})
			stopped["rowSource"] = "harness"
			rows := []map[string]any{input, call, denial, stopped}
			switch scenario {
			case "missing denial type":
				delete(denial, "toolDenialKind")
			case "after tool ran":
				denial["toolDenialBeforeRun"] = false
			case "unrelated tool":
				denial["sourceToolAssistantUUID"] = "input"
			case "no harness marker":
				delete(stopped, "rowSource")
			case "wrong parent":
				stopped["parentUuid"] = "call"
			case "later input":
				later := user("later", "stopped", 5000, "new task")
				later["promptId"] = "later"
				rows = append(rows, later)
			}
			fixture.WriteReportRecords(t, path, rows)
			hash := execrecord.Hash("owned task")
			result, digest, completed := claudeTerminalEvidence(binding, "owned", hash, since, "", true)
			if scenario != "confirmed denial" {
				if result != nil {
					t.Fatalf("unconfirmed denial settled: %+v", result)
				}
				return
			}
			if result == nil || result.State != "failed" || result.ErrorCode != ClaudeToolPermissionDenied ||
				result.FinishedMS != since+4000 || len(digest) != 64 || completed["bash-1"] != since+3000 {
				t.Fatalf("missing bound permission denial: %+v", result)
			}
			if success, _, _ := claudeCompletedEvidence(binding, "owned", hash, since); success != nil {
				t.Fatal("permission denial was accepted as success")
			}
		})
	}
}
