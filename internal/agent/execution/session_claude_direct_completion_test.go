package agentexecution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/agents/claude"
)

func TestPreparedClaudeReconcilesOnlyTheCompletedDirectInput(t *testing.T) {
	for _, mode := range []string{"automatic", "explicit", "model draft", "model picker", "retry hint", "idle suggestion", "typed suggestion text", "partly dim draft", "pending tool", "wrong model", "wrong prompt", "blocked stop", "later input", "managed input", "foreign prepared provider"} {
		t.Run(mode, func(t *testing.T) {
			s, binding, _, transcript, _ := rejectedClaudeTask(t)
			const prepared = "original-prepared"
			const directPrompt = "Check the original work"
			initialDir, _ := s.directory(prepared)
			if err := os.MkdirAll(initialDir, 0700); err != nil {
				t.Fatal(err)
			}
			known := true
			origin := binding
			if mode == "foreign prepared provider" {
				origin.ProviderID = "other-provider"
			}
			for name, value := range map[string]any{
				"spec.json":    Spec{Key: prepared, Executor: "claude", Model: "free", Persistent: true},
				"receipt.json": Receipt{Session: binding.ID, Binding: &origin, Workspace: &Workspace{Directory: binding.Directory}},
				"result.json":  Result{State: "succeeded", InputStopped: &known, OutcomeKnown: &known},
			} {
				if err := journal.Write(filepath.Join(initialDir, name), value); err != nil {
					t.Fatal(err)
				}
			}
			path, _ := s.lifecycleFile(binding)
			state := execrecord.Lifecycle{Executor: "claude", Binding: binding, Model: "free", State: "unknown",
				TurnID: "prompt", PromptHash: execrecord.Hash(directPrompt), Tools: map[string]bool{"denied-bash": true}}
			records := fixture.ClaudeDeniedCompletionTrace(binding, directPrompt, time.Now().Add(-time.Second).UnixMilli())
			for _, record := range records {
				if record["type"] == "assistant" {
					record["message"].(map[string]any)["model"] = "free"
				}
			}
			switch mode {
			case "pending tool":
				state.Tools["unmatched"] = true
			case "wrong model":
				records[3]["message"].(map[string]any)["model"] = "other-model"
			case "wrong prompt":
				state.PromptHash = execrecord.Hash("other input")
			case "blocked stop":
				records[4]["preventedContinuation"] = true
			case "later input":
				records = append(records, map[string]any{"type": "user", "promptId": "later", "message": map[string]any{"content": "later"}})
			case "managed input":
				state.LaunchKey = "other-managed-execution"
			}
			fixture.WriteReportRecords(t, transcript, records)
			if err := journal.Write(path, state); err != nil {
				t.Fatal(err)
			}
			next := Spec{Key: "next", Executor: "claude", SessionID: binding.ID, PreparedFrom: prepared, Prompt: "Read the next result"}
			if mode == "explicit" {
				prior, err := s.Status(prepared)
				if err != nil || prior.Result == nil {
					t.Fatalf("original result missing: %+v %v", prior, err)
				}
				for i := 0; i < 2; i++ {
					status, err := s.ReconcileSession(context.Background(), prepared)
					if err != nil || status.Result == nil || status.Result.Summary != prior.Result.Summary || status.Result.FinishedMS != prior.Result.FinishedMS {
						t.Fatalf("direct reconciliation changed the original result: %+v %v", status, err)
					}
				}
				if ready, err := s.PreparedSession(prepared); err != nil || !ready.Ready || ready.SessionID != binding.ID {
					t.Fatalf("original session not ready: %+v %v", ready, err)
				}
			}
			switch mode {
			case "explicit", "automatic", "model draft", "model picker", "retry hint", "idle suggestion", "typed suggestion text", "partly dim draft":
			default:
				if _, err := s.ReconcileSession(context.Background(), prepared); err == nil {
					t.Fatal("unconfirmed input explicitly reconciled")
				}
				if _, err := s.Launch(context.Background(), next); err == nil {
					t.Fatal("unconfirmed input allowed new execution")
				}
				if _, err := os.Stat(claude.DirectClaudeCompletionPath(path, state.TurnID)); !os.IsNotExist(err) {
					t.Fatal("unconfirmed input wrote completion proof")
				}
				return
			}
			// The helper fixture left a previous writer. Mark that unrelated fixture run settled.
			old, _ := s.directory("claude-rejected")
			if err := journal.Write(filepath.Join(old, "result.json"), Result{State: "failed", InputStopped: &known, OutcomeKnown: &known}); err != nil {
				t.Fatal(err)
			}
			screenFile := filepath.Join(s.Runtime.DataDir, "screen")
			stubOf(s).setAttached(binding.ID, 1)
			retryScreen := "API Error: MODEL_ROUTE_NO_AVAILABLE_MEMBER\n────\n❯ \x1b[2mResend your message to try again\x1b[0m\n────\n"
			switch mode {
			case "model draft", "model picker", "typed suggestion text", "partly dim draft":
				screen := "────\n❯ /model\n────\n"
				if mode == "model picker" {
					screen = "Select model\n❯ 1. free From gateway\n" + claude.ClaudeModelSessionOnlyHint
				}
				if mode == "typed suggestion text" {
					screen = "────\n❯ \"push it to main branch\"\n────\n"
				}
				if mode == "partly dim draft" {
					screen = "────\n❯ \"push it \x1b[2mto main branch\"\x1b[22m\n────\n"
				}
				if err := os.WriteFile(screenFile, []byte(screen), 0600); err != nil {
					t.Fatal(err)
				}
				if _, err := s.Launch(context.Background(), next); err == nil || err.Error() != "SESSION_NOT_IDLE" {
					t.Fatalf("managed prompt reached an occupied input: %v", err)
				}
				dir, _ := s.directory(next.Key)
				if _, err := os.Stat(filepath.Join(dir, "spec.json")); !os.IsNotExist(err) {
					t.Fatalf("deferral recorded a submission: %v", err)
				}
				if err := os.Remove(screenFile); err != nil {
					t.Fatal(err)
				}
			case "idle suggestion":
				screen := "────\n❯ \x1b[2m\"push it to main branch\"\x1b[22m\n────\n"
				if err := os.WriteFile(screenFile, []byte(screen), 0600); err != nil {
					t.Fatal(err)
				}
			case "retry hint":
				if err := os.WriteFile(screenFile, []byte(retryScreen), 0600); err != nil {
					t.Fatal(err)
				}
			}
			launched, err := s.Launch(context.Background(), next)
			if err != nil || launched.Session != binding.ID || launched.Binding == nil || launched.Binding.ProviderID != binding.ProviderID || launched.Result != nil {
				t.Fatalf("original session did not keep its identity: %+v %v", launched, err)
			}
			if mode == "idle suggestion" {
				replayed, err := s.Launch(context.Background(), next)
				if err != nil || replayed.Session != launched.Session || replayed.Binding == nil || replayed.Binding.ProviderID != binding.ProviderID {
					t.Fatalf("replay changed the prepared session: %+v %v", replayed, err)
				}
				submits, err := os.ReadFile(filepath.Join(s.Runtime.DataDir, "submits"))
				if err != nil || strings.Count(string(submits), "submitted") != 2 {
					t.Fatalf("expected original delivery and one continuation: %q %v", submits, err)
				}
			}
			var proof execrecord.CompletionSource
			if err := journal.Read(claude.DirectClaudeCompletionPath(path, state.TurnID), &proof); err != nil || proof.ProviderID != binding.ProviderID || len(proof.TranscriptSHA256) != 64 {
				t.Fatalf("missing direct completion proof: %+v %v", proof, err)
			}
		})
	}
}
