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

func settlementEntryJSON(id, parentID, ts, sessionID, turnID string, aborted any, stopReason, outcome string) string {
	data := map[string]any{
		"version":    1,
		"sessionId":  sessionID,
		"turnId":     turnID,
		"stopReason": stopReason,
		"outcome":    outcome,
	}
	if aborted != nil {
		data["aborted"] = aborted
	}
	raw, _ := json.Marshal(map[string]any{
		"type":       "custom",
		"customType": SettlementEntryType,
		"id":         id,
		"parentId":   parentID,
		"timestamp":  ts,
		"data":       data,
	})
	return string(raw)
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

func TestPiTranscriptRequiresSettlementMarkerAndVerifiesTail(t *testing.T) {
	piHome := t.TempDir()
	workdir := t.TempDir()
	canonicalWorkdir, err := execrecord.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	convID := "01a1192f-ed4a-70f2-a07a-74f2eca63a48"
	turnID := "turn-3b-1"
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
		"message":   map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []map[string]any{{"type": "toolCall", "id": "call-1", "name": "codemode"}}},
	})
	toolRes, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "r1",
		"parentId":  "a1",
		"timestamp": "2026-12-09T10:00:04.000Z",
		"message": map[string]any{
			"role":       "toolResult",
			"toolCallId": "call-1",
			"content":    []map[string]any{{"type": "text", "text": "ok"}},
			"nestedCalls": map[string]any{
				"complete": true,
				"calls":    []map[string]any{{"id": "call-1/1", "status": "ok"}},
			},
		},
	})
	finalAns, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "a2",
		"parentId":  "r1",
		"timestamp": "2026-12-09T10:00:05.000Z",
		"message":   map[string]any{"role": "assistant", "stopReason": "stop", "content": []map[string]any{{"type": "text", "text": "Phase 3b complete"}}},
	})

	binding := execrecord.SessionBinding{
		ProviderID:   convID,
		ProviderHome: piHome,
		Directory:    canonicalWorkdir,
	}

	// P0-1 & P2-2: Assistant stop WITHOUT roami.settlement marker MUST fail closed (run may still continue).
	writePiSessionFile(t, piHome, "--work--", convID, []string{
		string(header), string(userMsg), string(abandoned), string(toolCall), string(toolRes), string(finalAns),
	})
	if res, _, _ := observedTerminal(binding, turnID, promptHash, false, false); res != nil {
		t.Fatalf("accepted assistant stop without roami.settlement marker: %+v", res)
	}
	if VerifyRecoveryTranscript(&binding, turnID, promptHash, "succeeded") {
		t.Fatal("VerifyRecoveryTranscript accepted transcript without settlement marker")
	}

	// P0-3: Settlement marker missing boolean aborted MUST fail closed.
	missingAborted := settlementEntryJSON("s1", "a2", "2026-12-09T10:00:06.000Z", convID, turnID, nil, "stop", "succeeded")
	writePiSessionFile(t, piHome, "--work--", convID, []string{
		string(header), string(userMsg), string(abandoned), string(toolCall), string(toolRes), string(finalAns), missingAborted,
	})
	if res, _, _ := observedTerminal(binding, turnID, promptHash, false, false); res != nil {
		t.Fatalf("accepted settlement marker with missing aborted: %+v", res)
	}

	// Valid settlement marker with explicit aborted=false succeeds and proves nested tool completion.
	settled := settlementEntryJSON("s1", "a2", "2026-12-09T10:00:06.000Z", convID, turnID, false, "stop", "succeeded")
	writePiSessionFile(t, piHome, "--work--", convID, []string{
		string(header), string(userMsg), string(abandoned), string(toolCall), string(toolRes), string(finalAns), settled,
	})
	if !VerifyRecoveryTranscript(&binding, turnID, promptHash, "succeeded") {
		t.Fatal("VerifyRecoveryTranscript rejected valid settled Pi session")
	}
	if VerifyRecoveryTranscript(&binding, "wrong-turn", promptHash, "succeeded") {
		t.Fatal("VerifyRecoveryTranscript accepted mismatched turnID")
	}
	if VerifyRecoveryTranscript(&binding, turnID, execrecord.Hash("other prompt"), "succeeded") {
		t.Fatal("VerifyRecoveryTranscript accepted wrong prompt hash")
	}
	result, digest, tools := observedTerminal(binding, turnID, promptHash, false, false)
	if result == nil || result.State != "succeeded" || result.Summary != "Phase 3b complete" || !execrecord.EvidenceDigest.MatchString(digest) {
		t.Fatalf("observedTerminal = %+v digest=%q", result, digest)
	}
	if !toolCompletedBefore("call-1", result.FinishedMS, tools) ||
		!toolCompletedBefore("nested:call-1:call-1/1", result.FinishedMS, tools) ||
		!toolCompletedBefore("call-1/1", result.FinishedMS, tools) {
		t.Fatalf("nested/parent tool completion not recognized: tools=%v finished=%d", tools, result.FinishedMS)
	}
	if toolCompletedBefore("nested:call-1:call-1/999", result.FinishedMS, tools) ||
		toolCompletedBefore("call-1/999", result.FinishedMS, tools) {
		t.Fatalf("unlisted nested tool wrongly satisfied by parent completion: tools=%v", tools)
	}

	tail, err := TranscriptTail(binding)
	if err != nil || !strings.Contains(tail.Text, "Phase 3b complete") || !execrecord.EvidenceDigest.MatchString(tail.SHA256) {
		t.Fatalf("TranscriptTail = %+v err=%v", tail, err)
	}
}

func TestPiTranscriptRejectsSamePromptRetrySettlingOriginalTurn(t *testing.T) {
	// P0-2 regression: turn-1 failed/aborted (or never settled), then user re-ran the EXACT same
	// prompt in turn-2 which succeeded. Reconciling turn-1 must NEVER inherit turn-2's success.
	piHome := t.TempDir()
	workdir := t.TempDir()
	canonicalWorkdir, err := execrecord.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	convID := "pi-same-prompt-1"
	prompt := "Deploy release"
	promptHash := execrecord.Hash(prompt)

	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": convID, "cwd": canonicalWorkdir})
	u1, _ := json.Marshal(map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt}})
	a1Fail, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "aborted", "content": []any{}}})
	s1Abort := settlementEntryJSON("s1", "a1", "2026-12-09T10:00:03.000Z", convID, "turn-1", true, "aborted", "aborted")
	u2, _ := json.Marshal(map[string]any{"type": "message", "id": "u2", "parentId": "s1", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "user", "content": prompt}})
	a2OK, _ := json.Marshal(map[string]any{"type": "message", "id": "a2", "parentId": "u2", "timestamp": "2026-12-09T10:00:05.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "Deployed"}})
	s2OK := settlementEntryJSON("s2", "a2", "2026-12-09T10:00:06.000Z", convID, "turn-2", false, "stop", "succeeded")

	writePiSessionFile(t, piHome, "--work--", convID, []string{string(header), string(u1), string(a1Fail), s1Abort, string(u2), string(a2OK), s2OK})
	binding := execrecord.SessionBinding{ProviderID: convID, ProviderHome: piHome, Directory: canonicalWorkdir}

	if res, _, _ := observedTerminal(binding, "turn-1", promptHash, false, false); res != nil {
		t.Fatalf("turn-1 wrongly settled from later same-prompt turn-2: %+v", res)
	}
	if VerifyRecoveryTranscript(&binding, "turn-1", promptHash, "succeeded") {
		t.Fatal("VerifyRecoveryTranscript wrongly succeeded turn-1 from turn-2")
	}
	// turn-2 itself settles cleanly with its own turnID.
	if res, _, _ := observedTerminal(binding, "turn-2", promptHash, false, false); res == nil || res.State != "succeeded" || res.Summary != "Deployed" {
		t.Fatalf("turn-2 failed to settle: %+v", res)
	}
}

func TestPiTranscriptFailsClosedOnUnresolvedOrUnfinishedNestedToolsAndSymlinks(t *testing.T) {
	piHome := t.TempDir()
	workdir := t.TempDir()
	canonicalWorkdir, err := execrecord.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	convID := "01a1192f-ed4a-70f2-a07a-74f2eca63a49"
	turnID := "turn-tool-1"
	prompt := "Run tool"
	promptHash := execrecord.Hash(prompt)

	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": convID, "cwd": canonicalWorkdir})
	userMsg, _ := json.Marshal(map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt}})
	openTool, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "toolUse", "content": []map[string]any{{"type": "toolCall", "id": "call-open"}}}})
	settledOpen := settlementEntryJSON("s1", "a1", "2026-12-09T10:00:03.000Z", convID, turnID, true, "aborted", "aborted")

	file := writePiSessionFile(t, piHome, "", convID, []string{string(header), string(userMsg), string(openTool), settledOpen})
	binding := execrecord.SessionBinding{ProviderID: convID, ProviderHome: piHome, Directory: canonicalWorkdir}

	if VerifyRecoveryTranscript(&binding, turnID, promptHash, "succeeded") || VerifyRecoveryTranscript(&binding, turnID, promptHash, "cancelled") {
		t.Fatal("accepted transcript with open top-level tool call")
	}

	// Unfinished nested call inside parent toolResult must fail closed.
	unfinishedNested, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "r1",
		"parentId":  "a1",
		"timestamp": "2026-12-09T10:00:03.000Z",
		"message": map[string]any{
			"role":       "toolResult",
			"toolCallId": "call-open",
			"content":    "done",
			"nestedCalls": map[string]any{
				"complete": true,
				"calls":    []map[string]any{{"id": "call-open/1", "status": "unfinished"}},
			},
		},
	})
	done, _ := json.Marshal(map[string]any{"type": "message", "id": "a2", "parentId": "r1", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "finished"}})
	settledDone := settlementEntryJSON("s1", "a2", "2026-12-09T10:00:05.000Z", convID, turnID, false, "stop", "succeeded")
	writePiSessionFile(t, piHome, "", convID, []string{string(header), string(userMsg), string(openTool), string(unfinishedNested), string(done), settledDone})
	if res, _, _ := observedTerminal(binding, turnID, promptHash, false, false); res != nil {
		t.Fatalf("accepted transcript with unfinished nested tool call: %+v", res)
	}

	// Incomplete nestedCalls summary (complete=false after >256 calls) must NOT grant blanket completion
	// to dropped or pending nested tools whose PostToolUse was lost.
	incompleteNested, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "r1",
		"parentId":  "a1",
		"timestamp": "2026-12-09T10:00:03.000Z",
		"message": map[string]any{
			"role":       "toolResult",
			"toolCallId": "call-open",
			"content":    "done",
			"nestedCalls": map[string]any{
				"complete": false,
				"calls":    []map[string]any{{"id": "call-open/1", "status": "ok"}},
			},
		},
	})
	writePiSessionFile(t, piHome, "", convID, []string{string(header), string(userMsg), string(openTool), string(incompleteNested), string(done), settledDone})
	resIncomplete, _, toolsIncomplete := observedTerminal(binding, turnID, promptHash, false, false)
	if resIncomplete == nil {
		t.Fatal("observedTerminal rejected complete top-level result with no unfinished nested calls")
	}
	if toolCompletedBefore("nested:call-open:call-open/257", resIncomplete.FinishedMS, toolsIncomplete) ||
		toolCompletedBefore("call-open/257", resIncomplete.FinishedMS, toolsIncomplete) ||
		toolCompletedBefore("nested:call-open:call-open/1", resIncomplete.FinishedMS, toolsIncomplete) {
		t.Fatalf("complete=false nestedCalls granted completion to pending nested tool: tools=%v", toolsIncomplete)
	}
	// Incomplete nestedCalls with an unfinished nested entry also fails closed at observedTerminal.
	incompleteUnfinished, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "r1",
		"parentId":  "a1",
		"timestamp": "2026-12-09T10:00:03.000Z",
		"message": map[string]any{
			"role":       "toolResult",
			"toolCallId": "call-open",
			"content":    "done",
			"nestedCalls": map[string]any{
				"complete": false,
				"calls":    []map[string]any{{"id": "call-open/1", "status": "unfinished"}},
			},
		},
	})
	writePiSessionFile(t, piHome, "", convID, []string{string(header), string(userMsg), string(openTool), string(incompleteUnfinished), string(done), settledDone})
	if res, _, _ := observedTerminal(binding, turnID, promptHash, false, false); res != nil {
		t.Fatalf("accepted complete=false transcript with unfinished nested call: %+v", res)
	}

	// Empty ProviderHome must fail closed even if PI_CODING_AGENT_DIR holds a matching session ID.
	t.Setenv("PI_CODING_AGENT_DIR", piHome)
	emptyHomeBinding := binding
	emptyHomeBinding.ProviderHome = ""
	writePiSessionFile(t, piHome, "", convID, []string{string(header), string(userMsg), string(openTool), string(incompleteNested), string(done), settledDone})
	if res, _, _ := observedTerminal(emptyHomeBinding, turnID, promptHash, false, false); res != nil {
		t.Fatalf("empty ProviderHome fell back to PI_CODING_AGENT_DIR: %+v", res)
	}
	if _, err := TranscriptTail(emptyHomeBinding); err == nil {
		t.Fatal("TranscriptTail with empty ProviderHome fell back to PI_CODING_AGENT_DIR")
	}

	// Complete the nested call cleanly -> passes; then check cwd mismatch & symlink escape.
	toolRes, _ := json.Marshal(map[string]any{
		"type":      "message",
		"id":        "r1",
		"parentId":  "a1",
		"timestamp": "2026-12-09T10:00:03.000Z",
		"message": map[string]any{
			"role":       "toolResult",
			"toolCallId": "call-open",
			"content":    "done",
			"nestedCalls": map[string]any{
				"complete": true,
				"calls":    []map[string]any{{"id": "call-open/1", "status": "ok"}},
			},
		},
	})
	writePiSessionFile(t, piHome, "", convID, []string{string(header), string(userMsg), string(openTool), string(toolRes), string(done), settledDone})
	if !VerifyRecoveryTranscript(&binding, turnID, promptHash, "succeeded") {
		t.Fatal("flat --session-dir transcript should verify")
	}

	wrongBinding := binding
	wrongBinding.Directory = t.TempDir()
	if VerifyRecoveryTranscript(&wrongBinding, turnID, promptHash, "succeeded") {
		t.Fatal("accepted transcript with mismatched cwd")
	}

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
	if VerifyRecoveryTranscript(&binding, turnID, promptHash, "succeeded") {
		t.Fatal("accepted symlinked transcript")
	}
	if _, err := TranscriptTail(binding); err == nil {
		t.Fatal("TranscriptTail accepted symlinked transcript")
	}
}

func TestPiTranscriptHandlesLengthDeferredScopeChangedAndCancelledOutcomes(t *testing.T) {
	piHome := t.TempDir()
	workdir := t.TempDir()
	canonicalWorkdir, err := execrecord.CanonicalDirectory(workdir)
	if err != nil {
		t.Fatal(err)
	}
	prompt := "Original prompt"
	promptHash := execrecord.Hash(prompt)

	// P1-2: length and deferred settle deterministically in normal, cancelled, and scope-changed paths.
	for _, tc := range []struct {
		name       string
		stopReason string
		outcome    string
		wantCode   string
	}{
		{"length", "length", "length", "PI_OUTPUT_LIMIT_REACHED"},
		{"deferred", "deferred", "deferred", "PI_RESPONSE_DEFERRED"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			convID := "pi-" + tc.name + "-1"
			turnID := "turn-" + tc.name
			header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": convID, "cwd": canonicalWorkdir})
			u1, _ := json.Marshal(map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt}})
			a1, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": tc.stopReason, "content": "partial"}})
			s1 := settlementEntryJSON("s1", "a1", "2026-12-09T10:00:03.000Z", convID, turnID, false, tc.stopReason, tc.outcome)
			writePiSessionFile(t, piHome, "--work--", convID, []string{string(header), string(u1), string(a1), s1})
			b := execrecord.SessionBinding{ProviderID: convID, ProviderHome: piHome, Directory: canonicalWorkdir}

			res, digest, _ := observedTerminal(b, turnID, promptHash, false, false)
			if res == nil || res.State != "failed" || res.ErrorCode != tc.wantCode || !execrecord.EvidenceDigest.MatchString(digest) {
				t.Fatalf("%s normal observedTerminal = %+v digest=%q", tc.name, res, digest)
			}
			if !VerifyRecoveryTranscript(&b, turnID, promptHash, "failed") {
				t.Fatalf("%s VerifyRecoveryTranscript(failed) returned false", tc.name)
			}
			resCancel, _, _ := observedTerminal(b, turnID, promptHash, true, false)
			if resCancel == nil || resCancel.State != "cancelled" {
				t.Fatalf("%s cancelled observedTerminal = %+v", tc.name, resCancel)
			}
		})
	}

	// Scope-changed follow-up settling with length stopReason still settles as SESSION_SCOPE_CHANGED_STOPPED.
	convScope := "pi-scope-1"
	header, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": convScope, "cwd": canonicalWorkdir})
	u1, _ := json.Marshal(map[string]any{"type": "message", "id": "u1", "parentId": nil, "timestamp": "2026-12-09T10:00:01.000Z", "message": map[string]any{"role": "user", "content": prompt}})
	a1, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "stop", "content": "First answer"}})
	u2, _ := json.Marshal(map[string]any{"type": "message", "id": "u2", "parentId": "a1", "timestamp": "2026-12-09T10:00:03.000Z", "message": map[string]any{"role": "user", "content": "Human follow-up"}})
	a2, _ := json.Marshal(map[string]any{"type": "message", "id": "a2", "parentId": "u2", "timestamp": "2026-12-09T10:00:04.000Z", "message": map[string]any{"role": "assistant", "stopReason": "length", "content": "Follow-up truncated"}})
	sScope := settlementEntryJSON("s1", "a2", "2026-12-09T10:00:05.000Z", convScope, "turn-scope", false, "length", "length")

	writePiSessionFile(t, piHome, "--work--", convScope, []string{string(header), string(u1), string(a1), string(u2), string(a2), sScope})
	binding := execrecord.SessionBinding{ProviderID: convScope, ProviderHome: piHome, Directory: canonicalWorkdir}

	if res, _, _ := observedTerminal(binding, "turn-scope", promptHash, false, false); res != nil {
		t.Fatalf("normal completion accepted follow-up scope change: %+v", res)
	}
	res, digest, _ := observedTerminal(binding, "turn-scope", promptHash, false, true)
	if res == nil || res.State != "failed" || res.Summary != "SESSION_SCOPE_CHANGED_STOPPED" || !execrecord.EvidenceDigest.MatchString(digest) {
		t.Fatalf("reconcileInput = %+v digest=%q", res, digest)
	}
	if !VerifyRecoveryTranscript(&binding, "turn-scope", promptHash, "failed") {
		t.Fatal("VerifyRecoveryTranscript rejected settled scope-changed failure")
	}

	// Aborted turn settles only when cancelled=true.
	convCancelled := "pi-cancelled-1"
	headerC, _ := json.Marshal(map[string]any{"type": "session", "version": 3, "id": convCancelled, "cwd": canonicalWorkdir})
	aborted, _ := json.Marshal(map[string]any{"type": "message", "id": "a1", "parentId": "u1", "timestamp": "2026-12-09T10:00:02.000Z", "message": map[string]any{"role": "assistant", "stopReason": "aborted", "content": []any{}}})
	sAbort := settlementEntryJSON("s1", "a1", "2026-12-09T10:00:03.000Z", convCancelled, "turn-cancel", true, "aborted", "aborted")
	writePiSessionFile(t, piHome, "--work--", convCancelled, []string{string(headerC), string(u1), string(aborted), sAbort})
	cancelBinding := execrecord.SessionBinding{ProviderID: convCancelled, ProviderHome: piHome, Directory: canonicalWorkdir}

	if res, _, _ := observedTerminal(cancelBinding, "turn-cancel", promptHash, false, false); res != nil {
		t.Fatalf("non-cancelled run accepted aborted stop: %+v", res)
	}
	if res, _, _ := observedTerminal(cancelBinding, "turn-cancel", promptHash, true, false); res == nil || res.State != "cancelled" {
		t.Fatalf("cancelled run rejected aborted stop: %+v", res)
	}
}
