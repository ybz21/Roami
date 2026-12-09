package antigravity

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
)

func makePrivateProviderHome(t *testing.T) (userHome, providerHome string) {
	t.Helper()
	userHome = t.TempDir()
	if err := os.Chmod(userHome, 0700); err != nil {
		t.Fatal(err)
	}
	providerHome = filepath.Join(userHome, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(providerHome, 0700); err != nil {
		t.Fatal(err)
	}
	return userHome, providerHome
}

func writeAntigravityTranscript(t *testing.T, providerHome, convID string, lines []string) string {
	t.Helper()
	dir := filepath.Join(providerHome, "brain", convID, ".system_generated", "logs")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "transcript.jsonl")
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestArgsRespectsAPIKeyVsOAuthMode(t *testing.T) {
	const id = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	spec := record.Spec{Model: "gemini-4-neon-high", Permission: "auto"}

	t.Setenv("GEMINI_API_KEY", "api-key")
	withKey := Args(spec, id)
	if !slices.Contains(withKey, "--settings") || !slices.Contains(withKey, agent.AntigravityAPIKeySettings) {
		t.Fatalf("API key mode missing settings: %v", withKey)
	}

	t.Setenv("GEMINI_API_KEY", "")
	withOAuth := Args(spec, id)
	if slices.Contains(withOAuth, "--settings") || slices.Contains(withOAuth, agent.AntigravityAPIKeySettings) {
		t.Fatalf("OAuth mode must not inject API key settings: %v", withOAuth)
	}
}

func TestTranscriptOutcomeRealFormatVerification(t *testing.T) {
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	const prompt = "Run tests and report summary"
	promptHash := record.Hash(prompt)

	makeBinding := func(t *testing.T, providerHome string) record.SessionBinding {
		t.Helper()
		return record.SessionBinding{
			ProviderID:        convID,
			ProviderHome:      providerHome,
			ProviderHomeProof: agentlifecycle.DirectoryProof(providerHome),
		}
	}

	t.Run("settled multi-step turn succeeds", func(t *testing.T) {
		_, providerHome := makePrivateProviderHome(t)
		writeAntigravityTranscript(t, providerHome, convID, []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:21:30Z","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-09T18:21:30+08:00.\n</ADDITIONAL_METADATA>"}`,
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:21:31Z","model":"gemini-4-neon-high","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"go test ./...\""}}]}`,
			`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-09T10:21:35Z","content":"Created At: 2026-12-09T18:21:35+08:00\nCompleted At: 2026-12-09T18:21:36+08:00\nok"}`,
			`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:21:37Z","model":"gemini-4-neon-high","content":"All tests passed."}`,
		})
		binding := makeBinding(t, providerHome)
		result, evidence := TranscriptOutcome(binding, "step-0", promptHash, false)
		if result == nil || result.State != "succeeded" || result.Summary != "All tests passed." || !record.EvidenceDigest.MatchString(evidence) {
			t.Fatalf("unexpected outcome: result=%+v evidence=%q", result, evidence)
		}
		if !VerifyRecoveryTranscript(binding, "step-0", promptHash, "succeeded") {
			t.Fatal("VerifyRecoveryTranscript rejected settled succeeded turn")
		}
		if VerifyRecoveryTranscript(binding, "step-0", promptHash, "failed") {
			t.Fatal("VerifyRecoveryTranscript accepted mismatched result state")
		}
	})

	t.Run("step-index disambiguates repeated identical prompts", func(t *testing.T) {
		_, providerHome := makePrivateProviderHome(t)
		writeAntigravityTranscript(t, providerHome, convID, []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:21:30Z","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:21:31Z","content":"First answer."}`,
			`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:22:00Z","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
			`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:22:05Z","content":"Second answer."}`,
		})
		binding := makeBinding(t, providerHome)
		if res, _ := TranscriptOutcome(binding, "step-0", promptHash, false); res != nil {
			t.Fatalf("turn followed by later user input must fail closed: %+v", res)
		}
		res, _ := TranscriptOutcome(binding, "step-2", promptHash, false)
		if res == nil || res.Summary != "Second answer." {
			t.Fatalf("step-2 outcome=%+v", res)
		}
	})

	t.Run("running step or unpaired tool call fails closed", func(t *testing.T) {
		for name, lines := range map[string][]string{
			"running planner": {
				`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
				`{"step_index":1,"type":"PLANNER_RESPONSE","status":"RUNNING","content":"partial"}`,
			},
			"pending tool result": {
				`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
				`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command"}]}`,
			},
			"running background generic tool": {
				`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
				`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command"}]}`,
				`{"step_index":2,"type":"GENERIC","status":"RUNNING","content":"running in background"}`,
			},
			"tool finished without final planner response": {
				`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
				`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","tool_calls":[{"name":"run_command"}]}`,
				`{"step_index":2,"type":"GENERIC","status":"DONE","content":"ok"}`,
			},
		} {
			t.Run(name, func(t *testing.T) {
				_, providerHome := makePrivateProviderHome(t)
				writeAntigravityTranscript(t, providerHome, convID, lines)
				if res, _ := TranscriptOutcome(makeBinding(t, providerHome), "step-0", promptHash, false); res != nil {
					t.Fatalf("%s must fail closed, got %+v", name, res)
				}
			})
		}
	})

	t.Run("error message step settles as failed never succeeded", func(t *testing.T) {
		_, providerHome := makePrivateProviderHome(t)
		writeAntigravityTranscript(t, providerHome, convID, []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:25:22Z","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"source":"SYSTEM_SDK","type":"ERROR_MESSAGE","status":"DONE","error":"quota exceeded","created_at":"2026-12-09T10:25:23Z"}`,
		})
		binding := makeBinding(t, providerHome)
		res, evidence := TranscriptOutcome(binding, "step-0", promptHash, false)
		if res == nil || res.State != "failed" || res.Summary != "quota exceeded" || !record.EvidenceDigest.MatchString(evidence) {
			t.Fatalf("unexpected error outcome: %+v %q", res, evidence)
		}
		cancelledRes, _ := TranscriptOutcome(binding, "step-0", promptHash, true)
		if cancelledRes == nil || cancelledRes.State != "cancelled" {
			t.Fatalf("cancelled turn outcome=%+v", cancelledRes)
		}
	})

	t.Run("mandatory ProviderHome and ProviderHomeProof reject empty or foreign proofs", func(t *testing.T) {
		userHome, providerHome := makePrivateProviderHome(t)
		t.Setenv("HOME", userHome)
		writeAntigravityTranscript(t, providerHome, convID, []string{
			`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"done"}`,
		})
		_, otherHome := makePrivateProviderHome(t)
		linkHome := filepath.Join(t.TempDir(), "linked-provider")
		if err := os.Symlink(providerHome, linkHome); err != nil {
			t.Fatal(err)
		}
		for name, bad := range map[string]record.SessionBinding{
			"empty home":              {ProviderID: convID, ProviderHome: "", ProviderHomeProof: agentlifecycle.DirectoryProof(providerHome)},
			"empty proof":             {ProviderID: convID, ProviderHome: providerHome, ProviderHomeProof: ""},
			"proof from another home": {ProviderID: convID, ProviderHome: providerHome, ProviderHomeProof: agentlifecycle.DirectoryProof(otherHome)},
			"symlinked home":          {ProviderID: convID, ProviderHome: linkHome, ProviderHomeProof: agentlifecycle.DirectoryProof(linkHome)},
		} {
			if res, _ := TranscriptOutcome(bad, "step-0", promptHash, false); res != nil {
				t.Fatalf("%s accepted by TranscriptOutcome: %+v", name, res)
			}
			if VerifyRecoveryTranscript(bad, "step-0", promptHash, "succeeded") {
				t.Fatalf("%s accepted by VerifyRecoveryTranscript", name)
			}
			if _, err := TranscriptTail(bad); err == nil {
				t.Fatalf("%s accepted by TranscriptTail", name)
			}
		}
	})

	t.Run("group-writable files and dirs, hardlinks, symlinks, and unterminated writes fail closed", func(t *testing.T) {
		userHome, providerHome := makePrivateProviderHome(t)
		validLines := []string{
			`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"done"}`,
		}
		path := writeAntigravityTranscript(t, providerHome, convID, validLines)
		binding := makeBinding(t, providerHome)

		// Group-writable transcript files (0664, 0620) must be rejected.
		for _, perm := range []os.FileMode{0664, 0620} {
			if err := os.Chmod(path, perm); err != nil {
				t.Fatal(err)
			}
			if res, _ := TranscriptOutcome(binding, "step-0", promptHash, false); res != nil {
				t.Fatalf("group-writable transcript (%#o) accepted", perm)
			}
			if _, err := TranscriptTail(binding); err == nil {
				t.Fatalf("group-writable transcript (%#o) accepted by TranscriptTail", perm)
			}
		}
		if err := os.Chmod(path, 0600); err != nil {
			t.Fatal(err)
		}

		// Group-writable parent directories (logs, .gemini, providerHome) must be rejected.
		for _, dir := range []string{filepath.Dir(path), filepath.Join(userHome, ".gemini"), providerHome} {
			if err := os.Chmod(dir, 0770); err != nil {
				t.Fatal(err)
			}
			if res, _ := TranscriptOutcome(binding, "step-0", promptHash, false); res != nil {
				t.Fatalf("group-writable dir %s accepted", dir)
			}
			if _, err := TranscriptTail(binding); err == nil {
				t.Fatalf("group-writable dir %s accepted by TranscriptTail", dir)
			}
			if err := os.Chmod(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}

		// Hardlinked transcript (Nlink == 2) must be rejected.
		hardlink := filepath.Join(filepath.Dir(path), "hardlink.jsonl")
		if err := os.Link(path, hardlink); err != nil {
			t.Fatal(err)
		}
		if res, _ := TranscriptOutcome(binding, "step-0", promptHash, false); res != nil {
			t.Fatal("hardlinked transcript accepted")
		}
		_ = os.Remove(hardlink)

		// Symlinked transcript must be rejected.
		target := filepath.Join(t.TempDir(), "real.jsonl")
		validBody := strings.Join(validLines, "\n") + "\n"
		if err := os.WriteFile(target, []byte(validBody), 0600); err != nil {
			t.Fatal(err)
		}
		_ = os.Remove(path)
		if err := os.Symlink(target, path); err != nil {
			t.Fatal(err)
		}
		if res, _ := TranscriptOutcome(binding, "step-0", promptHash, false); res != nil {
			t.Fatal("symlinked transcript accepted")
		}
		_ = os.Remove(path)

		// Missing trailing newline must fail closed.
		if err := os.WriteFile(path, []byte(strings.TrimSuffix(validBody, "\n")), 0600); err != nil {
			t.Fatal(err)
		}
		if res, _ := TranscriptOutcome(binding, "step-0", promptHash, false); res != nil {
			t.Fatal("unterminated transcript accepted")
		}
	})
}

func TestTranscriptTailReadsAssistantExcerptsAndFailsClosed(t *testing.T) {
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	_, providerHome := makePrivateProviderHome(t)
	writeAntigravityTranscript(t, providerHome, convID, []string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"RUNNING","content":"ignored partial"}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","content":"First final answer."}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","content":"ignored tool output"}`,
		`{"step_index":4,"type":"PLANNER_RESPONSE","status":"DONE","content":"Second final answer."}`,
	})
	binding := record.SessionBinding{
		ProviderID:        convID,
		ProviderHome:      providerHome,
		ProviderHomeProof: agentlifecycle.DirectoryProof(providerHome),
	}
	tail, err := TranscriptTail(binding)
	if err != nil {
		t.Fatalf("TranscriptTail: %v", err)
	}
	want := "First final answer.\n\nSecond final answer."
	if tail.Text != want || !record.EvidenceDigest.MatchString(tail.SHA256) || tail.End <= 0 {
		t.Fatalf("unexpected tail: %+v", tail)
	}

	missing := binding
	missing.ProviderID = "b1b2c3d4-1234-5678-9abc-0123456789ab"
	if _, err := TranscriptTail(missing); err == nil || err.Error() != "ROLLOVER_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("missing transcript err=%v", err)
	}
}

type stubReconcileHost struct {
	dir        string
	writerRoot string
	onLock     func()
}

func (h stubReconcileHost) Directory(string) (string, error) { return h.dir, nil }
func (h stubReconcileHost) LockWorkspaceWriter(context.Context, string) (string, func(), error) {
	if h.onLock != nil {
		h.onLock()
	}
	return h.writerRoot, func() {}, nil
}

func TestReconcileCancelErrorsBindingMismatchAndConcurrentCancel(t *testing.T) {
	snapshot, scope, scoped, err := process.PaneSnapshot(os.Getpid())
	if err != nil {
		t.Skip("pane process snapshot unavailable in current environment")
	}
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	_, providerHome := makePrivateProviderHome(t)
	workdir := t.TempDir()
	execDir := t.TempDir()
	statePath := filepath.Join(t.TempDir(), "state.json")

	binding := record.SessionBinding{
		Name: "s1", ID: "s1", TmuxID: "$1", Created: "1792200000", Server: "srv", Pane: "%1",
		PID: os.Getpid(), Directory: workdir, ProviderID: convID,
		HostProof: agentlifecycle.HostProof(), DirectoryProof: agentlifecycle.DirectoryProof(workdir),
		ProviderHome: providerHome, ProviderHomeProof: agentlifecycle.DirectoryProof(providerHome),
		Scope: scope, Processes: scoped, ForeignProcesses: map[int]string{},
	}
	descendants := process.Descendants(snapshot, binding.PID)
	for pid, token := range scoped {
		if descendants[pid] == "" {
			binding.ForeignProcesses[pid] = token
		}
	}

	spec := record.Spec{Key: "k1", Executor: "antigravity", Persistent: true, Directory: workdir, Prompt: "do work"}
	prompt := record.SessionPrompt(execDir, spec)
	if err := journal.Write(filepath.Join(execDir, "spec.json"), spec); err != nil {
		t.Fatal(err)
	}
	writeAntigravityTranscript(t, providerHome, convID, []string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONForTest(prompt) + `\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:30:02Z","content":"done"}`,
	})

	baseState := func(st string) record.Lifecycle {
		return record.Lifecycle{
			Binding: binding, Executor: "antigravity", State: st, LaunchKey: "k1",
			TurnID: "step-0", PromptHash: record.Hash(prompt), Tools: map[string]bool{},
			UpdatedMS: time.Now().UnixMilli(),
		}
	}

	t.Run("ReconcileCompletion rejects any mismatched security binding field", func(t *testing.T) {
		_, otherHome := makePrivateProviderHome(t)
		cases := map[string]func(*record.SessionBinding){
			"ProviderHome":      func(b *record.SessionBinding) { b.ProviderHome = otherHome },
			"ProviderHomeProof": func(b *record.SessionBinding) { b.ProviderHomeProof = agentlifecycle.DirectoryProof(otherHome) },
			"HostProof":         func(b *record.SessionBinding) { b.HostProof = "other-host" },
			"DirectoryProof":    func(b *record.SessionBinding) { b.DirectoryProof = "other-dir-proof" },
			"Scope":             func(b *record.SessionBinding) { b.Scope = "/other/scope" },
			"Processes": func(b *record.SessionBinding) {
				cp := map[int]string{}
				for k, v := range b.Processes {
					cp[k] = v
				}
				cp[b.PID] = "tampered-token"
				b.Processes = cp
			},
		}
		sess := Session{Host: stubReconcileHost{dir: execDir}}
		for name, mutate := range cases {
			mismatched := binding
			mutate(&mismatched)
			st := baseState("busy")
			_, settled, err := sess.ReconcileCompletion("k1", record.Status{Receipt: record.Receipt{Binding: &mismatched}}, &st, statePath)
			if err != nil || settled {
				t.Fatalf("mismatched %s should fail closed without settling: settled=%v err=%v", name, settled, err)
			}
		}
	})

	t.Run("non-NotExist cancel.json error fails closed", func(t *testing.T) {
		badExecDir := t.TempDir()
		if err := journal.Write(filepath.Join(badExecDir, "spec.json"), spec); err != nil {
			t.Fatal(err)
		}
		// Making cancel.json a directory triggers non-regular fail-closed error.
		if err := os.Mkdir(filepath.Join(badExecDir, "cancel.json"), 0700); err != nil {
			t.Fatal(err)
		}
		badPrompt := record.SessionPrompt(badExecDir, spec)
		writeAntigravityTranscript(t, providerHome, convID, []string{
			`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONForTest(badPrompt) + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:30:02Z","content":"done"}`,
		})
		st := baseState("busy")
		st.PromptHash = record.Hash(badPrompt)
		sess := Session{Host: stubReconcileHost{dir: badExecDir}}
		if _, settled, err := sess.ReconcileCompletion("k1", record.Status{Receipt: record.Receipt{Binding: &binding}}, &st, statePath); err == nil || settled || !strings.Contains(err.Error(), "SESSION_CANCEL_CHECK_FAILED") {
			t.Fatalf("non-regular cancel.json must fail closed: settled=%v err=%v", settled, err)
		}

		// Explicit Reconcile also fails closed on unreadable/non-regular cancel.json.
		st.State = "unknown"
		writerRoot := t.TempDir()
		_ = journal.Write(filepath.Join(writerRoot, "writer.json"), map[string]string{"key": "k1"})
		ws := record.Workspace{Directory: workdir}
		receipt := record.Receipt{Binding: &binding, Workspace: &ws}
		if _, err := sess.Reconcile(context.Background(), "k1", badExecDir, statePath, spec, receipt, binding, &st, record.Result{}, false); err == nil || !strings.Contains(err.Error(), "SESSION_CANCEL_CHECK_FAILED") {
			t.Fatalf("Reconcile non-regular cancel.json err=%v", err)
		}
	})

	t.Run("concurrent cancel during Reconcile aborts instead of writing succeeded", func(t *testing.T) {
		raceDir := t.TempDir()
		writerRoot := t.TempDir()
		if err := journal.Write(filepath.Join(raceDir, "spec.json"), spec); err != nil {
			t.Fatal(err)
		}
		if err := journal.Write(filepath.Join(writerRoot, "writer.json"), map[string]string{"key": "k1"}); err != nil {
			t.Fatal(err)
		}
		racePrompt := record.SessionPrompt(raceDir, spec)
		writeAntigravityTranscript(t, providerHome, convID, []string{
			`{"step_index":0,"type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:30:00Z","content":"<USER_REQUEST>\n` + escapeJSONForTest(racePrompt) + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:30:02Z","content":"done"}`,
		})
		var once sync.Once
		sess := Session{Host: stubReconcileHost{
			dir:        raceDir,
			writerRoot: writerRoot,
			onLock: func() {
				// Simulate concurrent Cancel() landing right before result.json write.
				once.Do(func() {
					_ = journal.Write(filepath.Join(raceDir, "cancel.json"), map[string]bool{"cancel": true})
				})
			},
		}}
		st := baseState("unknown")
		st.PromptHash = record.Hash(racePrompt)
		ws := record.Workspace{Directory: workdir}
		receipt := record.Receipt{Binding: &binding, Workspace: &ws}
		if _, err := sess.Reconcile(context.Background(), "k1", raceDir, statePath, spec, receipt, binding, &st, record.Result{}, false); err == nil || err.Error() != "SESSION_RECONCILIATION_EVIDENCE_CHANGED" {
			t.Fatalf("concurrent cancel during Reconcile err=%v, want SESSION_RECONCILIATION_EVIDENCE_CHANGED", err)
		}
		if _, statErr := os.Stat(filepath.Join(raceDir, "result.json")); !os.IsNotExist(statErr) {
			t.Fatal("Reconcile wrote result.json despite concurrent cancel")
		}
		// Subsequent reconcile observes cancel.json and settles cleanly as cancelled.
		got, err := sess.Reconcile(context.Background(), "k1", raceDir, statePath, spec, receipt, binding, &st, record.Result{}, false)
		if err != nil || got.Result == nil || got.Result.State != "cancelled" {
			t.Fatalf("second Reconcile after cancel=%+v err=%v", got, err)
		}
	})
}

func escapeJSONForTest(s string) string {
	b := strings.ReplaceAll(s, `\`, `\\`)
	b = strings.ReplaceAll(b, `"`, `\"`)
	b = strings.ReplaceAll(b, "\n", `\n`)
	return b
}
