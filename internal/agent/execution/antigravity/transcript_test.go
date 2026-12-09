package antigravity

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
)

func writeAntigravityTranscript(t *testing.T, home, convID string, lines []string) string {
	t.Helper()
	dir := filepath.Join(home, "brain", convID, ".system_generated", "logs")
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

	makeBinding := func(t *testing.T, home string) record.SessionBinding {
		t.Helper()
		return record.SessionBinding{
			ProviderID:        convID,
			ProviderHome:      home,
			ProviderHomeProof: agentlifecycle.DirectoryProof(home),
		}
	}

	t.Run("settled multi-step turn succeeds", func(t *testing.T) {
		home := t.TempDir()
		writeAntigravityTranscript(t, home, convID, []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:21:30Z","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>\n<ADDITIONAL_METADATA>\nThe current local time is: 2026-12-09T18:21:30+08:00.\n</ADDITIONAL_METADATA>"}`,
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:21:31Z","model":"gemini-4-neon-high","tool_calls":[{"name":"run_command","args":{"CommandLine":"\"go test ./...\""}}]}`,
			`{"step_index":2,"source":"MODEL","type":"GENERIC","status":"DONE","created_at":"2026-12-09T10:21:35Z","content":"Created At: 2026-12-09T18:21:35+08:00\nCompleted At: 2026-12-09T18:21:36+08:00\nok"}`,
			`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:21:37Z","model":"gemini-4-neon-high","content":"All tests passed."}`,
		})
		binding := makeBinding(t, home)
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
		home := t.TempDir()
		writeAntigravityTranscript(t, home, convID, []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:21:30Z","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:21:31Z","content":"First answer."}`,
			`{"step_index":2,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:22:00Z","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
			`{"step_index":3,"source":"MODEL","type":"PLANNER_RESPONSE","status":"DONE","created_at":"2026-12-09T10:22:05Z","content":"Second answer."}`,
		})
		binding := makeBinding(t, home)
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
				home := t.TempDir()
				writeAntigravityTranscript(t, home, convID, lines)
				if res, _ := TranscriptOutcome(makeBinding(t, home), "step-0", promptHash, false); res != nil {
					t.Fatalf("%s must fail closed, got %+v", name, res)
				}
			})
		}
	})

	t.Run("error message step settles as failed never succeeded", func(t *testing.T) {
		home := t.TempDir()
		writeAntigravityTranscript(t, home, convID, []string{
			`{"step_index":0,"source":"USER_EXPLICIT","type":"USER_INPUT","status":"DONE","created_at":"2026-12-09T10:25:22Z","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}`,
			`{"step_index":1,"source":"SYSTEM_SDK","type":"ERROR_MESSAGE","status":"DONE","error":"quota exceeded","created_at":"2026-12-09T10:25:23Z"}`,
		})
		binding := makeBinding(t, home)
		res, evidence := TranscriptOutcome(binding, "step-0", promptHash, false)
		if res == nil || res.State != "failed" || res.Summary != "quota exceeded" || !record.EvidenceDigest.MatchString(evidence) {
			t.Fatalf("unexpected error outcome: %+v %q", res, evidence)
		}
		cancelledRes, _ := TranscriptOutcome(binding, "step-0", promptHash, true)
		if cancelledRes == nil || cancelledRes.State != "cancelled" {
			t.Fatalf("cancelled turn outcome=%+v", cancelledRes)
		}
	})

	t.Run("symlink, missing trailing newline, and proof mismatch fail closed", func(t *testing.T) {
		home := t.TempDir()
		dir := filepath.Join(home, "brain", convID, ".system_generated", "logs")
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		target := filepath.Join(t.TempDir(), "real.jsonl")
		validBody := `{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\n` + prompt + `\n</USER_REQUEST>"}` + "\n" +
			`{"step_index":1,"type":"PLANNER_RESPONSE","status":"DONE","content":"done"}` + "\n"
		if err := os.WriteFile(target, []byte(validBody), 0600); err != nil {
			t.Fatal(err)
		}
		link := filepath.Join(dir, "transcript.jsonl")
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
		if res, _ := TranscriptOutcome(makeBinding(t, home), "step-0", promptHash, false); res != nil {
			t.Fatal("symlinked transcript accepted")
		}
		_ = os.Remove(link)
		if err := os.WriteFile(link, []byte(strings.TrimSuffix(validBody, "\n")), 0600); err != nil {
			t.Fatal(err)
		}
		if res, _ := TranscriptOutcome(makeBinding(t, home), "step-0", promptHash, false); res != nil {
			t.Fatal("unterminated transcript accepted")
		}
		if err := os.WriteFile(link, []byte(validBody), 0600); err != nil {
			t.Fatal(err)
		}
		badProof := makeBinding(t, home)
		badProof.ProviderHomeProof = "wrong-proof"
		if res, _ := TranscriptOutcome(badProof, "step-0", promptHash, false); res != nil {
			t.Fatal("mismatched provider home proof accepted")
		}
	})
}

func TestTranscriptTailReadsAssistantExcerptsAndFailsClosed(t *testing.T) {
	const convID = "a1b2c3d4-1234-5678-9abc-0123456789ab"
	home := t.TempDir()
	writeAntigravityTranscript(t, home, convID, []string{
		`{"step_index":0,"type":"USER_INPUT","status":"DONE","content":"<USER_REQUEST>\nhi\n</USER_REQUEST>"}`,
		`{"step_index":1,"type":"PLANNER_RESPONSE","status":"RUNNING","content":"ignored partial"}`,
		`{"step_index":2,"type":"PLANNER_RESPONSE","status":"DONE","content":"First final answer."}`,
		`{"step_index":3,"type":"GENERIC","status":"DONE","content":"ignored tool output"}`,
		`{"step_index":4,"type":"PLANNER_RESPONSE","status":"DONE","content":"Second final answer."}`,
	})
	binding := record.SessionBinding{
		ProviderID:        convID,
		ProviderHome:      home,
		ProviderHomeProof: agentlifecycle.DirectoryProof(home),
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
