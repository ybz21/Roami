package agentexecution

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestMissingClaudeReadonlyExecutionReconciliation(t *testing.T) {
	for _, mode := range []string{"stopped", "write capability", "shell suffix", "other binary", "other context", "background shell", "unmatched hook", "missing result", "later input", "live process"} {
		t.Run(mode, func(t *testing.T) {
			s, spec, receipt, transcript := missingClaudeRejection(t)
			dir, _ := s.directory(spec.Key)
			binding := *receipt.Binding
			path, _ := s.lifecycleFile(binding)
			var state record.Lifecycle
			if err := journal.Read(path, &state); err != nil {
				t.Fatal(err)
			}
			binary := filepath.Join(t.TempDir(), "roami")
			if err := os.WriteFile(binary, []byte("fixture"), 0700); err != nil {
				t.Fatal(err)
			}
			toolContext := filepath.Join(s.Runtime.DataDir, "agents", "capability-contexts", "turn.json")
			spec.PreparedFrom, spec.TimeoutSeconds = "prepared-main", 0
			spec.Prompt = "Read the current context.\nROAMI_BIN=" + binary + "\nROAMI_MAIN_CONTEXT=" + toolContext
			if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
				t.Fatal(err)
			}
			state.State, state.UnknownReason, state.PromptHash = "busy", "", record.Hash(record.SessionPrompt(dir, spec))
			state.Tools = map[string]bool{"host-lookup": true}
			if mode == "unmatched hook" {
				state.Tools["subagent:untracked"] = true
			}
			if mode == "live process" {
				binding.PID = os.Getpid()
				binding.Processes = map[int]string{binding.PID: process.Token(binding.PID)}
				receipt.Binding, state.Binding = &binding, binding
			}
			if err := journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
				t.Fatal(err)
			}
			command := binary + " agent capability call tool_list --context " + toolContext + " --call list --input '{}'"
			switch mode {
			case "write capability":
				command = binary + " agent capability call write --context " + toolContext + " --call edit --input '{}'"
			case "shell suffix":
				command += "; touch a-file"
			case "other binary":
				command = "/other/roami agent capability call tool_list --context " + toolContext + " --call list --input '{}'"
			case "other context":
				command = binary + " agent capability call tool_list --context /other/turn.json --call list --input '{}'"
			}
			input := map[string]any{"command": command}
			if mode == "background shell" {
				input["run_in_background"] = true
			}
			stamp := time.Now().Format(time.RFC3339Nano)
			entry := func(kind, id, parent string, content any) map[string]any {
				return map[string]any{
					"type": kind, "uuid": id, "parentUuid": parent, "sessionId": binding.ProviderID,
					"cwd": binding.Directory, "promptId": state.TurnID, "timestamp": stamp,
					"message": map[string]any{"content": content},
				}
			}
			records := []map[string]any{
				entry("user", "original", "", record.SessionPrompt(dir, spec)),
				entry("assistant", "query", "original", []map[string]any{{"type": "tool_use", "id": "host-lookup", "name": "Bash", "input": input}}),
			}
			if mode != "missing result" {
				records = append(records, entry("user", "returned", "query", []map[string]any{{"type": "tool_result", "tool_use_id": "host-lookup", "is_error": true, "content": "Exit code 137"}}))
			}
			if mode == "later input" {
				records = append(records, entry("user", "next", "returned", "another request"))
			}
			fixture.WriteReportRecords(t, transcript, records)
			result, err := s.ReconcileSession(context.Background(), spec.Key)
			if mode != "stopped" {
				if err == nil {
					t.Fatalf("invalid attempt settled: %+v", result)
				}
				if _, err := os.Stat(filepath.Join(dir, "result.json")); !os.IsNotExist(err) {
					t.Fatalf("invalid attempt changed the writer's receipt: %v", err)
				}
				return
			}
			if err != nil || result.State != "failed" || result.Result == nil || result.Result.ErrorCode != claude.ClaudeReadonlyLossCode ||
				result.Result.InputStopped == nil || !*result.Result.InputStopped || result.Result.OutcomeKnown == nil || !*result.Result.OutcomeKnown {
				t.Fatalf("proof failure: %+v %v", result, err)
			}
			if err := journal.Read(path, &state); err != nil {
				t.Fatal(err)
			}
			if state.State != "idle" || !state.EndedIdle || len(state.Tools) != 0 || state.CompletedKey != spec.Key {
				t.Fatal("stopped original instance not recorded")
			}
			if !s.claude().ReadonlyLossRecoveryProven(state, dir, spec, receipt, *result.Result) {
				t.Fatal("same provider cannot be restored from the settlement")
			}
			again, err := s.ReconcileSession(context.Background(), spec.Key)
			if err != nil || again.Result.StopEvidence != result.Result.StopEvidence {
				t.Fatalf("settlement changed on replay: %+v %v", again, err)
			}
		})
	}
}
