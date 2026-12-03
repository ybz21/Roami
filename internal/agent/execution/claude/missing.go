package claude

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
)

// A missing session can be settled only with conclusive evidence for the original input.
func (s Session) ReconcileMissingClaudeExecution(ctx context.Context, key, dir string, spec record.Spec, receipt record.Receipt, previous record.Result, hasResult bool) (record.Status, error) {
	empty := record.Status{}
	binding := *receipt.Binding
	if binding.HostProof == "" || !s.Host.SessionExecutionMissing(binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	path, err := s.Host.LifecycleFile(binding)
	if err != nil {
		return empty, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return empty, err
	}
	defer unlock()
	var state record.Lifecycle
	if journal.Read(path, &state) != nil || state.Executor != "claude" || state.Structured || state.ProviderConflict != nil || !reflect.DeepEqual(state.Binding, binding) || state.Workspace == nil || receipt.Workspace == nil || *state.Workspace != *receipt.Workspace {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_BINDING_REQUIRED")
	}
	if hasResult && state.CompletedKey == key && state.LaunchKey == "" {
		receipt.State = previous.State
		return record.Status{Receipt: receipt, Result: &previous}, nil
	}
	observe := s.missingClaudeOutcome(key, dir, spec, receipt, state)
	if observe == nil {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	result, digest := observe()
	if result == nil || (hasResult && previous.StopEvidence != digest) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	if binding.Directory != receipt.Workspace.Directory || binding.DirectoryProof == "" || agentlifecycle.DirectoryProof(binding.Directory) != binding.DirectoryProof || binding.ProviderHomeProof == "" || agentlifecycle.DirectoryProof(binding.ProviderHome) != binding.ProviderHomeProof {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_REQUIRED")
	}
	root, release, err := s.Host.LockWorkspaceWriter(ctx, binding.Directory)
	if err != nil {
		return empty, err
	}
	defer release()
	var writer struct {
		Key string `json:"key"`
	}
	if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || (!hasResult && writer.Key != key) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	checked, again := observe()
	if checked == nil || again != digest || !s.Host.SessionExecutionMissing(binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	stopped := true
	result.State, result.Summary, result.InputStopped, result.OutcomeKnown, result.StopEvidence = "failed", "SESSION_SCOPE_CHANGED_STOPPED", &stopped, &stopped, digest
	if result.ErrorCode == ClaudeUnsubmittedModelCode {
		source := ClaudeUnsubmittedModelSource{Previous: state.CompletedKey}
		if err := journal.Write(filepath.Join(dir, ClaudeUnsubmittedModelSourceFile), source); err != nil {
			return empty, err
		}
	}
	if err := journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
		return empty, err
	}
	state.State, state.UnknownReason, state.LaunchKey, state.CompletedKey, state.EndedIdle = "idle", "", "", key, true
	state.Tools, state.ClaudeStop = nil, nil
	state.UpdatedMS = time.Now().UnixMilli()
	if err := journal.Write(path, state); err != nil {
		return empty, err
	}
	receipt.State = "failed"
	return record.Status{Receipt: receipt, Result: result}, nil
}

func (s Session) missingClaudeOutcome(key, dir string, spec record.Spec, receipt record.Receipt, state record.Lifecycle) func() (*record.Result, string) {
	prompt := record.SessionPrompt(dir, spec)
	if state.LaunchKey != key {
		return nil
	}
	if (state.State == "submitting" && state.UnknownReason == "" ||
		state.State == "unknown" && state.UnknownReason == "SESSION_INTERRUPTED") &&
		state.CompletedKey != "" && len(state.Tools) == 0 && state.ModelSelection == nil &&
		receipt.State == "submitting" && state.PromptHash != record.Hash(prompt) {
		source := ClaudeUnsubmittedModelSource{Previous: state.CompletedKey}
		return func() (*record.Result, string) {
			digest := s.unsubmittedModelEvidence(dir, spec, receipt, state, source)
			if digest == "" {
				return nil, ""
			}
			started := false
			return &record.Result{ErrorCode: ClaudeUnsubmittedModelCode, ExecutionStarted: &started, ExitCode: -1, FinishedMS: time.Now().UnixMilli()}, digest
		}
	}
	if state.State == "busy" && state.UnknownReason == "" && !state.InitialLaunch && !state.EndedIdle &&
		spec.Persistent && spec.SessionID == receipt.Session && spec.PreparedFrom != "" && state.PromptHash == record.Hash(prompt) {
		scope := claudeReadonlyPromptScope(prompt)
		since, err := storedClaudeSubmissionTime(dir, spec, receipt)
		if err != nil || !scope.trusted(s.DataDir) {
			return nil
		}
		return func() (*record.Result, string) {
			result, digest, completed := claudeReadonlyLossEvidence(state.Binding, state.TurnID, state.PromptHash, since, scope)
			for id := range state.Tools {
				if !completed[id] {
					return nil, ""
				}
			}
			return result, digest
		}
	}
	unsubmitted := state.UnknownReason == "SESSION_START_UNTRACKED" && receipt.State == "submitting" && spec.Persistent && spec.SessionID != ""
	if state.State != "unknown" || len(state.Tools) != 0 || (!unsubmitted &&
		(state.PromptHash != record.Hash(prompt) || (state.UnknownReason != "" && state.UnknownReason != "SESSION_PROMPT_MISMATCH" && state.UnknownReason != "SESSION_INTERRUPTED"))) {
		return nil
	}
	if unsubmitted {
		return func() (*record.Result, string) { return s.claudeUnsubmittedCompaction(state, spec, receipt) }
	}
	return func() (*record.Result, string) {
		return claudeExplicitRejectionEvidence(state.Binding, state.TurnID, state.PromptHash)
	}
}
