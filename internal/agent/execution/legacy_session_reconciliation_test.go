package agentexecution

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/internal/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/session/ipc"
)

func TestLegacyClaudeReconciliationSettlesOnlyTheConfirmedOriginalInput(t *testing.T) {
	if _, err := os.Stat("/sys/fs/cgroup/cgroup.controllers"); !legacyReconciliationSupported || err != nil {
		t.Skip("legacy pane scopes require Linux cgroup v2")
	}
	s, spec, receipt, transcript := missingClaudeRejection(t)
	s.Runtime.TmuxBin = ""
	s.Terminal = sessionipc.NewManager(s.Runtime.DataDir, "", "")
	dir, _ := s.directory(spec.Key)
	path, _ := s.lifecycleFile(*receipt.Binding)
	var state record.Lifecycle
	if err := journal.Read(path, &state); err != nil {
		t.Fatal(err)
	}
	binding := *receipt.Binding
	binding.Scope = "/sys/fs/cgroup/" + filepath.Base(t.TempDir()) + "/tmux-spawn-b980c01b-c4f3-4f18-9dfb-2a5d94f04833.scope"
	spec.PreparedFrom = "prepared-original"
	now := time.Now().Add(-5 * time.Second)
	receipt.Binding, receipt.DeadlineMS = &binding, now.Add(time.Duration(spec.TimeoutSeconds)*time.Second).UnixMilli()
	state.Binding = binding
	state.State, state.UnknownReason, state.Model = "busy", "", "free-fixture"
	state.Tools = map[string]bool{"old-write": true}
	preparedDir, _ := s.directory(spec.PreparedFrom)
	if err := os.MkdirAll(preparedDir, 0700); err != nil {
		t.Fatal(err)
	}
	prepared := Spec{Key: spec.PreparedFrom, Executor: "claude", Model: state.Model, Persistent: true}
	for filename, data := range map[string]any{
		path:                                       state,
		filepath.Join(dir, "spec.json"):            spec,
		filepath.Join(dir, "receipt.json"):         receipt,
		filepath.Join(dir, "cancel.json"):          map[string]bool{"cancelled": true},
		filepath.Join(preparedDir, "spec.json"):    prepared,
		filepath.Join(preparedDir, "receipt.json"): receipt,
		filepath.Join(preparedDir, "result.json"):  Result{State: "succeeded", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)},
	} {
		if err := journal.Write(filename, data); err != nil {
			t.Fatal(err)
		}
	}
	entry := func(kind, id, parent string, ms int, message map[string]any) map[string]any {
		return map[string]any{"type": kind, "uuid": id, "parentUuid": parent, "promptId": state.TurnID,
			"sessionId": binding.ProviderID, "cwd": binding.Directory, "timestamp": now.Add(time.Duration(ms) * time.Millisecond).UTC().Format(time.RFC3339Nano), "message": message}
	}
	stop := entry("system", "s1", "a2", 50, nil)
	stop["subtype"], stop["session_id"], stop["preventedContinuation"] = "stop_hook_summary", binding.ProviderID, false
	stop["hookErrors"] = []string{"Failed with non-blocking status code: SESSION_OBSERVATION_FAILED"}
	stop["failedHookErrorIndexes"], stop["hookAdditionalContext"] = []int{0}, []string{}
	transcriptRows := []map[string]any{
		entry("user", "u1", "", 10, map[string]any{"content": record.SessionPrompt(dir, spec)}),
		entry("assistant", "a1", "u1", 20, map[string]any{"content": []map[string]any{{"type": "tool_use", "id": "old-write", "name": "Write"}}}),
		entry("user", "u2", "a1", 30, map[string]any{"content": []map[string]any{{"type": "tool_result", "tool_use_id": "old-write", "content": "saved draft"}}}),
		entry("assistant", "a2", "u2", 40, map[string]any{"stop_reason": "end_turn", "content": []map[string]any{{"type": "text", "text": "Draft saved"}}}),
		stop,
	}
	fixture.WriteReportRecords(t, transcript, transcriptRows)
	ctx := context.Background()
	preview, err := s.ReconcileLegacySession(ctx, spec.Key, "")
	if err != nil || preview.State != "prepared" || !record.EvidenceDigest.MatchString(preview.EvidenceSHA256) {
		t.Fatalf("dry-run: %+v %v", preview, err)
	}
	queued := entry("attachment", "next", "a2", 45, nil)
	queued["attachment"] = map[string]string{"type": "queued_command", "prompt": "next task"}
	enqueue := entry("queue-operation", "pending", "a2", 46, nil)
	enqueue["operation"] = "enqueue"
	for _, row := range []map[string]any{queued, enqueue} {
		fixture.WriteReportRecords(t, transcript, append(append([]map[string]any{}, transcriptRows[:4]...), row, stop))
		if _, err := s.ReconcileLegacySession(ctx, spec.Key, ""); err == nil {
			t.Fatalf("claimed the original turn was safe to retire with %s", row["type"])
		}
	}
	fixture.WriteReportRecords(t, transcript, transcriptRows)
	if _, err := s.ReconcileLegacySession(ctx, spec.Key, strings.Repeat("0", 64)); err == nil || err.Error() != "SESSION_RECONCILIATION_EVIDENCE_CHANGED" {
		t.Fatalf("wrong confirmation accepted: %v", err)
	}
	stale := preview
	stale.EvidenceSHA256 = strings.Repeat("1", 64)
	if err := writeLegacyRetirement(dir, stale, "", false); err != nil {
		t.Fatal(err)
	}
	if retry, err := s.ReconcileLegacySession(ctx, spec.Key, ""); err != nil || retry != preview {
		t.Fatalf("abandoned freeze pinned stale evidence: %+v %v", retry, err)
	}
	resultPath := filepath.Join(dir, "result.json")
	if _, err := os.Stat(resultPath); !os.IsNotExist(err) {
		t.Fatalf("preflight released the writer: %v", err)
	}
	for range 2 {
		settled, err := s.ReconcileLegacySession(ctx, spec.Key, preview.EvidenceSHA256)
		if err != nil || settled.State != "reconciled" || settled.Session != binding.ID {
			t.Fatalf("reconcile: %+v %v", settled, err)
		}
	}
	if err := os.Remove(resultPath); err != nil {
		t.Fatal(err)
	}
	if unlock, err := s.claimWorkspace(ctx, binding.Directory, "next-writer"); err == nil {
		unlock()
		t.Fatal("the idle lifecycle alone released the writer before its result was durable")
	}
	if repaired, err := s.ReconcileLegacySession(ctx, spec.Key, preview.EvidenceSHA256); err != nil || repaired.State != "reconciled" {
		t.Fatalf("failed to resume settlement: %+v %v", repaired, err)
	}
	var result Result
	if err := journal.Read(resultPath, &result); err != nil || result.State != "cancelled" || result.ErrorCode != claude.LegacyCompletionCode || result.OutcomeKnown == nil || !*result.OutcomeKnown {
		t.Fatalf("original cancellation not preserved: %+v %v", result, err)
	}
	if err := journal.Read(path, &state); err != nil || state.CompletedKey != spec.Key || len(state.Tools) != 0 || state.Binding.ProviderID != binding.ProviderID {
		t.Fatalf("provider binding not preserved: %+v %v", state, err)
	}
}

func TestLegacyScopeOpenFailureHasNoHandleToClose(t *testing.T) {
	scope, err := openLegacyScope(t.TempDir(), func([]int) bool { return true })
	if err == nil || scope != nil {
		t.Fatalf("invalid scope returned a usable handle: %v %v", scope, err)
	}
}

func TestLegacyReconciliationRequiresOriginalPaneAndMembers(t *testing.T) {
	binding := SessionBinding{PID: 501, Processes: map[int]string{501: "root-created", 502: "child-created"}}
	snapshot := map[int]process.Identity{
		501: {Token: "root-created"},
		502: {Token: "child-created"},
		503: {Token: "unrelated"},
	}
	for _, check := range []struct {
		name string
		pids []int
		want bool
	}{
		{"same process identities", []int{501, 502}, true},
		{"live child outside the scope", []int{501}, false},
		{"unrecorded child", []int{501, 502, 503}, false},
		{"lost original pane", []int{502}, false},
		{"missing scope", nil, false},
	} {
		t.Run(check.name, func(t *testing.T) {
			if got := legacyScopeMatches(binding, check.pids, snapshot, false); got != check.want {
				t.Fatalf("membership accepted = %v, want %v", got, check.want)
			}
		})
	}
	snapshot[501] = process.Identity{Token: "reused-pid"}
	if legacyScopeMatches(binding, []int{501, 502}, snapshot, false) {
		t.Fatal("a reused root PID must not authorize scope retirement")
	}
	if !legacyScopeMatches(binding, []int{502}, snapshot, true) {
		t.Fatal("the same retirement must be able to stop a surviving bound child")
	}
	binding.ForeignProcesses = map[int]string{502: "child-created"}
	if legacyScopeMatches(binding, []int{502}, snapshot, true) {
		t.Fatal("retirement would stop a foreign process")
	}
}
