package pi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
)

func writePiSessionFile(t *testing.T, root, subdir, id string, lines []string) string {
	t.Helper()
	dir := filepath.Join(root, "sessions")
	if subdir != "" {
		dir = filepath.Join(dir, subdir)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "2026-12-09T10-00-00-000Z_"+id+".jsonl")
	content := strings.Join(lines, "\n") + "\n"
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestValidConversationIDRejectsTraversalAndUnsafeChars(t *testing.T) {
	for _, valid := range []string{
		"a",
		"01a1192f-ed4a-70f2-a07a-74f2eca63a48",
		"pi_session.2026-12",
		"abc123",
	} {
		if !ValidConversationID(valid) {
			t.Fatalf("ValidConversationID(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{
		"",
		".hidden",
		"-leading",
		"trailing-",
		"../escape",
		"a..b",
		"a/b",
		`a\b`,
		"with space",
		"glob*",
		strings.Repeat("a", 129),
	} {
		if ValidConversationID(invalid) {
			t.Fatalf("ValidConversationID(%q) = true, want false", invalid)
		}
	}
}

func TestPiTranscriptVerificationAndTail(t *testing.T) {
	piHome := t.TempDir()
	workdir := t.TempDir()
	canonicalWorkdir, err := execrecord.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	convID := "01a1192f-ed4a-70f2-a07a-74f2eca63a48"
	prompt := "Implement phase 3b"
	promptHash := execrecord.Hash(prompt)

	header, _ := json.Marshal(map[string]any{
		"type":      "session",
		"version":   3,
		"id":        convID,
		"timestamp": "2026-12-09T10:00:00.000Z",
		"cwd":       canonicalWorkdir,
	})
	userMsg, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "u1",
		"parentId":  nil,
		"timestamp": "2026-12-09T10:00:01.000Z",
		"message":   map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": prompt}}},
	})
	abandoned, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "a-old",
		"parentId":  "u1",
		"timestamp": "2026-12-09T10:00:02.000Z",
		"message":   map[string]any{"role": "assistant", "stopReason": "error", "content": []map[string]any{{"type": "text", "text": "Old abandoned failure"}}},
	})
	toolCall, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "a1",
		"parentId":  "u1",
		"timestamp": "2026-12-09T10:00:03.000Z",
		"message":   map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []map[string]any{{"type": "toolCall", "id": "call-1", "name": "read"}}},
	})
	toolRes, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "r1",
		"parentId":  "a1",
		"timestamp": "2026-12-09T10:00:04.000Z",
		"message":   map[string]any{"role": "toolResult", "toolCallId": "call-1", "content": []map[string]any{{"type": "text", "text": "ok"}}},
	})
	finalAns, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "a2",
		"parentId":  "r1",
		"timestamp": "2026-12-09T10:00:05.000Z",
		"message":   map[string]any{"role": "assistant", "stopReason": "stop", "content": []map[string]any{{"type": "text", "text": "Phase 3b complete"}}},
	})

	writePiSessionFile(t, piHome, "--work--", convID, []string{
		string(header), string(userMsg), string(abandoned), string(toolCall), string(toolRes), string(finalAns),
	})

	binding := execrecord.SessionBinding{
		ProviderID:   convID,
		ProviderHome: piHome,
		Directory:    canonicalWorkdir,
	}
	if !VerifyRecoveryTranscript(&binding, promptHash, "succeeded") {
		t.Fatal("VerifyRecoveryTranscript rejected valid Pi session")
	}
	if VerifyRecoveryTranscript(&binding, execrecord.Hash("other prompt"), "succeeded") {
		t.Fatal("VerifyRecoveryTranscript accepted wrong prompt hash")
	}
	result, digest, tools := observedTerminal(binding, promptHash, false, false)
	if result == nil || result.State != "succeeded" || result.Summary != "Phase 3b complete" || !execrecord.EvidenceDigest.MatchString(digest) || tools["call-1"] <= 0 {
		t.Fatalf("observedTerminal = %+v digest=%q tools=%v", result, digest, tools)
	}

	tail, err := TranscriptTail(binding)
	if err != nil || !strings.Contains(tail.Text, "Phase 3b complete") || !execrecord.EvidenceDigest.MatchString(tail.SHA256) {
		t.Fatalf("TranscriptTail = %+v err=%v", tail, err)
	}
}

func TestPiTranscriptFailsClosedOnUnresolvedToolsAndSymlinksAndCwdMismatch(t *testing.T) {
	piHome := t.TempDir()
	workdir := t.TempDir()
	canonicalWorkdir, err := execrecord.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	convID := "01a1192f-ed4a-70f2-a07a-74f2eca63a49"
	prompt := "Run tool"
	promptHash := execrecord.Hash(prompt)

	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": convID, "cwd": canonicalWorkdir})
	userMsg, _ := json.Marshal(map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt}})
	openTool, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []map[string]any{{"type": "toolCall", "id": "call-open"}}}})

	file := writePiSessionFile(t, piHome, "", convID, []string{string(header), string(userMsg), string(openTool)})
	binding := execrecord.SessionBinding{ProviderID: convID, ProviderHome: piHome, Directory: canonicalWorkdir}

	if VerifyRecoveryTranscript(&binding, promptHash, "succeeded") {
		t.Fatal("accepted transcript with open tool call")
	}
	if VerifyRecoveryTranscript(&binding, promptHash, "cancelled") {
		t.Fatal("accepted cancelled transcript with unresolved tool call")
	}

	// Complete the turn cleanly, then test cwd mismatch and symlink escape rejection.
	toolRes, _ := json.Marshal(map[string]any{"type": "message", "id": "r1", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "message": map[string]any{"role": "toolResult", "toolCallId": "call-open", "content": "done"}})
	done, _ := json.Marshal(map[string]any{"type": "message", "id": "a2", "parentId": "r1", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "finished"}})
	writePiSessionFile(t, piHome, "", convID, []string{string(header), string(userMsg), string(openTool), string(toolRes), string(done)})

	if !VerifyRecoveryTranscript(&binding, promptHash, "succeeded") {
		t.Fatal("flat --session-dir transcript should verify")
	}
	otherDir := t.TempDir()
	wrongBinding := binding
	wrongBinding.Directory = otherDir
	if VerifyRecoveryTranscript(&wrongBinding, promptHash, "succeeded") {
		t.Fatal("accepted transcript with mismatched cwd")
	}

	// Replace with symlink to outside file -> must fail closed.
	outside := filepath.Join(t.TempDir(), "outside.jsonl")
	raw, _ := os.ReadFile(file)
	if err := os.WriteFile(outside, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, file); err != nil {
		t.Fatal(err)
	}
	if VerifyRecoveryTranscript(&binding, promptHash, "succeeded") {
		t.Fatal("accepted symlinked transcript")
	}
	if _, err := TranscriptTail(binding); err == nil {
		t.Fatal("TranscriptTail accepted symlinked transcript")
	}
}

func TestPiTranscriptReconcileScopeChangedAndCancelledOutcomes(t *testing.T) {
	piHome := t.TempDir()
	workdir := t.TempDir()
	canonicalWorkdir, err := execrecord.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	convID := "pi-scope-1"
	prompt := "Original prompt"
	promptHash := execrecord.Hash(prompt)

	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": convID, "cwd": canonicalWorkdir})
	u1, _ := json.Marshal(map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt}})
	a1, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "First answer"}})
	u2, _ := json.Marshal(map[string]any{"type": "message", "id": "u2", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "message": map[string]any{"role": "user", "content": "Human follow-up"}})
	a2, _ := json.Marshal(map[string]any{"type": "message", "id": "a2", "parentId": "u2", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "Follow-up answer"}})

	writePiSessionFile(t, piHome, "--work--", convID, []string{string(header), string(u1), string(a1), string(u2), string(a2)})
	binding := execrecord.SessionBinding{ProviderID: convID, ProviderHome: piHome, Directory: canonicalWorkdir}

	if res, _, _ := observedTerminal(binding, promptHash, false, false); res != nil {
		t.Fatalf("normal completion accepted follow-up scope change: %+v", res)
	}
	res, digest, _ := observedTerminal(binding, promptHash, false, true)
	if res == nil || res.State != "failed" || res.Summary != "SESSION_SCOPE_CHANGED_STOPPED" || !execrecord.EvidenceDigest.MatchString(digest) {
		t.Fatalf("reconcileInput = %+v digest=%q", res, digest)
	}
	if !VerifyRecoveryTranscript(&binding, promptHash, "failed") {
		t.Fatal("VerifyRecoveryTranscript rejected settled scope-changed failure")
	}

	// Aborted turn settles only when cancelled=true.
	convCancelled := "pi-cancelled-1"
	headerC, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": convCancelled, "cwd": canonicalWorkdir})
	aborted, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "aborted", "content": []any{}}})
	writePiSessionFile(t, piHome, "--work--", convCancelled, []string{string(headerC), string(u1), string(aborted)})
	cancelBinding := execrecord.SessionBinding{ProviderID: convCancelled, ProviderHome: piHome, Directory: canonicalWorkdir}

	if res, _, _ := observedTerminal(cancelBinding, promptHash, false, false); res != nil {
		t.Fatalf("non-cancelled run accepted aborted stop: %+v", res)
	}
	if res, _, _ := observedTerminal(cancelBinding, promptHash, true, false); res == nil || res.State != "cancelled" {
		t.Fatalf("cancelled run rejected aborted stop: %+v", res)
	}
}
