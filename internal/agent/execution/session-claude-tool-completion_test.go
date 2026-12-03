package agentexecution

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func TestClaudeMissingToolHookRequiresCompleteBoundTranscriptAndStoppedProcesses(t *testing.T) {
	for _, unlimited := range []bool{false, true} {
		for _, scenario := range []string{"complete", "cancelled", "missing result", "unseen pending tool", "wrong input", "wrong provider", "blocked stop", "later input", "async tool", "live process", "other writer", "changed reason", "stale input", "owned subdirectory", "owned symlink", "sibling directory", "escaping symlink", "relative directory"} {
			t.Run(fmt.Sprintf("%s/unlimited=%v", scenario, unlimited), func(t *testing.T) {
				s, binding, spec, transcript, _ := rejectedClaudeTask(t)
				dir, _ := s.directory(spec.Key)
				var receipt Receipt
				if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
					t.Fatal(err)
				}
				since := receipt.DeadlineMS - int64(spec.TimeoutSeconds)*1000
				if unlimited {
					spec.TimeoutSeconds, receipt.DeadlineMS = 0, 0
					if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
						t.Fatal(err)
					}
					if err := journal.Write(filepath.Join(dir, "receipt.json"), receipt); err != nil {
						t.Fatal(err)
					}
					info, err := os.Stat(filepath.Join(dir, "spec.json"))
					if err != nil {
						t.Fatal(err)
					}
					since = info.ModTime().UnixMilli()
				}
				path, _ := s.lifecycleFile(binding)
				var state execrecord.Lifecycle
				if err := journal.Read(path, &state); err != nil {
					t.Fatal(err)
				}
				state.State, state.UnknownReason = "unknown", ""
				state.Tools = map[string]bool{"denied-bash": true}
				records := fixture.ClaudeDeniedCompletionTrace(binding, execrecord.SessionPrompt(dir, spec), since)
				directoryCase := false
				acceptedDirectory := false
				cwd := ""
				switch scenario {
				case "owned subdirectory", "owned symlink":
					directoryCase, acceptedDirectory = true, true
					cwd = filepath.Join(binding.Directory, "materials")
					if err := os.Mkdir(cwd, 0700); err != nil {
						t.Fatal(err)
					}
					if scenario == "owned symlink" {
						link := filepath.Join(binding.Directory, "materials-link")
						if err := os.Symlink(cwd, link); err != nil {
							t.Fatal(err)
						}
						cwd = link
					}
				case "sibling directory":
					directoryCase = true
					cwd = binding.Directory + "-sibling"
					if err := os.Mkdir(cwd, 0700); err != nil {
						t.Fatal(err)
					}
					defer os.RemoveAll(cwd)
				case "escaping symlink":
					directoryCase = true
					cwd = filepath.Join(binding.Directory, "escape")
					if err := os.Symlink(t.TempDir(), cwd); err != nil {
						t.Fatal(err)
					}
				case "relative directory":
					directoryCase = true
					cwd = "."
				}
				if directoryCase {
					for _, record := range records {
						record["cwd"] = cwd
					}
				}
				switch scenario {
				case "stale input":
					records[0]["timestamp"] = time.UnixMilli(since - 1).UTC().Format(time.RFC3339Nano)
				case "missing result":
					records = append(records[:2], records[3:]...)
				case "unseen pending tool":
					state.Tools["unseen"] = true
				case "wrong input":
					records[0]["message"] = map[string]any{"content": "different work"}
				case "wrong provider":
					records[2]["sessionId"] = "foreign"
				case "blocked stop":
					records[4]["preventedContinuation"] = true
				case "later input":
					records = append(records, map[string]any{"type": "user", "uuid": "later", "promptId": "later", "sessionId": binding.ProviderID, "cwd": binding.Directory, "message": map[string]any{"content": "new work"}})
				case "async tool":
					records[1]["message"] = map[string]any{"content": []any{map[string]any{"type": "tool_use", "id": "denied-bash", "name": "Agent", "input": map[string]any{}}}}
				case "changed reason":
					state.UnknownReason = "SESSION_PROMPT_MISMATCH"
				case "other writer":
					root, release, err := s.lockWorkspaceWriter(context.Background(), binding.Directory)
					if err != nil {
						t.Fatal(err)
					}
					err = journal.Write(filepath.Join(root, "writer.json"), map[string]string{"key": "another-task"})
					release()
					if err != nil {
						t.Fatal(err)
					}
				case "cancelled":
					if err := journal.Write(filepath.Join(dir, "cancel.json"), map[string]bool{"requested": true}); err != nil {
						t.Fatal(err)
					}
				}
				fixture.WriteReportRecords(t, transcript, records)
				if directoryCase {
					owned := claude.OwnedClaudePromptTurn(binding, execrecord.Hash(execrecord.SessionPrompt(dir, spec)), since, false)
					if (owned != "") != acceptedDirectory {
						t.Fatalf("owned directory boundary accepted=%v got=%q", acceptedDirectory, owned)
					}
				}

				if err := journal.Write(path, state); err != nil {
					t.Fatal(err)
				}
				if scenario == "live process" {
					child := exec.Command("sleep", "30")
					if err := child.Start(); err != nil {
						t.Fatal(err)
					}
					defer func() { _ = child.Process.Kill(); _ = child.Wait() }()
				}
				before, err := s.Status(spec.Key)
				if err != nil || before.Result != nil {
					t.Fatalf("implicit status settled pending hook: %+v %v", before, err)
				}
				result, err := s.ReconcileSession(context.Background(), spec.Key)
				if scenario != "complete" && scenario != "cancelled" && !acceptedDirectory {
					if err == nil || result.Result != nil {
						t.Fatalf("accepted %s: %+v %v", scenario, result, err)
					}
					var after execrecord.Lifecycle
					if journal.Read(path, &after) != nil || len(after.Tools) == 0 {
						t.Fatal("pending hook was discarded")
					}
					return
				}
				want := "succeeded"
				if scenario == "cancelled" {
					want = "cancelled"
				}
				if err != nil || result.Result == nil || result.State != want || result.Result.InputStopped == nil || !*result.Result.InputStopped || result.Result.OutcomeKnown == nil || !*result.Result.OutcomeKnown || len(result.Result.StopEvidence) != 64 || result.Result.Summary != "No collection occurred; source data remain unknown" {
					t.Fatalf("missing completion: %+v %v", result, err)
				}
				var after execrecord.Lifecycle
				if journal.Read(path, &after) != nil || len(after.Tools) != 0 || after.State != "idle" || after.CompletedKey != spec.Key || after.Binding.ProviderID != binding.ProviderID {
					t.Fatal("original provider was not retained")
				}
				saved, err := s.Status(spec.Key)
				if err != nil || saved.Result == nil || saved.Result.StopEvidence != result.Result.StopEvidence {
					t.Fatal("completion evidence changed")
				}
				if _, err := os.Stat(filepath.Join(dir, "result.json")); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}
