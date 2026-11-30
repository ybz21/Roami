package agentexecution

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"time"
)

// A missing session can be settled only with conclusive evidence for the original input.
func (s Service) reconcileMissingClaudeExecution(ctx context.Context, key, dir string, spec Spec, receipt Receipt, previous Result, hasResult bool) (Status, error) {
	empty := Status{}
	binding := *receipt.Binding
	if binding.HostProof == "" || !s.sessionExecutionMissing(binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return empty, err
	}
	unlock, err := lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return empty, err
	}
	defer unlock()
	var state sessionLifecycle
	if readJSON(path, &state) != nil || state.Executor != "claude" || state.Structured || state.ProviderConflict != nil || !reflect.DeepEqual(state.Binding, binding) || state.Workspace == nil || receipt.Workspace == nil || *state.Workspace != *receipt.Workspace {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_BINDING_REQUIRED")
	}
	if hasResult && state.CompletedKey == key && state.LaunchKey == "" {
		receipt.State = previous.State
		return Status{Receipt: receipt, Result: &previous}, nil
	}
	observe := s.missingClaudeOutcome(key, dir, spec, receipt, state)
	if observe == nil {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
	}
	result, digest := observe()
	if result == nil || (hasResult && previous.StopEvidence != digest) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_STOP_UNCONFIRMED")
	}
	if binding.Directory != receipt.Workspace.Directory || binding.DirectoryProof == "" || sessionDirectoryProof(binding.Directory) != binding.DirectoryProof || binding.ProviderHomeProof == "" || sessionDirectoryProof(binding.ProviderHome) != binding.ProviderHomeProof {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_REQUIRED")
	}
	root, release, err := s.lockWorkspaceWriter(ctx, binding.Directory)
	if err != nil {
		return empty, err
	}
	defer release()
	var writer struct {
		Key string `json:"key"`
	}
	if readJSON(filepath.Join(root, "writer.json"), &writer) != nil || (!hasResult && writer.Key != key) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
	}
	checked, again := observe()
	if checked == nil || again != digest || !s.sessionExecutionMissing(binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if err := ctx.Err(); err != nil {
		return empty, err
	}
	stopped := true
	result.State, result.Summary, result.InputStopped, result.OutcomeKnown, result.StopEvidence = "failed", "SESSION_SCOPE_CHANGED_STOPPED", &stopped, &stopped, digest
	if result.ErrorCode == claudeUnsubmittedModelCode {
		source := claudeUnsubmittedModelSource{Previous: state.CompletedKey}
		if err := writeJSON(filepath.Join(dir, claudeUnsubmittedModelSourceFile), source); err != nil {
			return empty, err
		}
	}
	if err := writeJSON(filepath.Join(dir, "result.json"), result); err != nil {
		return empty, err
	}
	state.State, state.UnknownReason, state.LaunchKey, state.CompletedKey, state.EndedIdle = "idle", "", "", key, true
	state.Tools, state.ClaudeStop = nil, nil
	state.UpdatedMS = time.Now().UnixMilli()
	if err := writeJSON(path, state); err != nil {
		return empty, err
	}
	receipt.State = "failed"
	return Status{Receipt: receipt, Result: result}, nil
}

func (s Service) missingClaudeOutcome(key, dir string, spec Spec, receipt Receipt, state sessionLifecycle) func() (*Result, string) {
	prompt := sessionPrompt(dir, spec)
	if state.LaunchKey != key {
		return nil
	}
	if (state.State == "submitting" && state.UnknownReason == "" ||
		state.State == "unknown" && state.UnknownReason == "SESSION_INTERRUPTED") &&
		state.CompletedKey != "" && len(state.Tools) == 0 && state.ModelSelection == nil &&
		receipt.State == "submitting" && state.PromptHash != workspaceHash(prompt) {
		source := claudeUnsubmittedModelSource{Previous: state.CompletedKey}
		return func() (*Result, string) {
			digest := s.claudeUnsubmittedModelEvidence(dir, spec, receipt, state, source)
			if digest == "" {
				return nil, ""
			}
			started := false
			return &Result{ErrorCode: claudeUnsubmittedModelCode, ExecutionStarted: &started, ExitCode: -1, FinishedMS: time.Now().UnixMilli()}, digest
		}
	}
	if state.State == "busy" && state.UnknownReason == "" && !state.InitialLaunch && !state.EndedIdle &&
		spec.Persistent && spec.SessionID == receipt.Session && spec.PreparedFrom != "" && state.PromptHash == workspaceHash(prompt) {
		scope := claudeReadonlyPromptScope(prompt)
		since, err := storedClaudeSubmissionTime(dir, spec, receipt)
		if err != nil || !scope.trusted(s.Runtime.DataDir) {
			return nil
		}
		return func() (*Result, string) {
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
		(state.PromptHash != workspaceHash(prompt) || (state.UnknownReason != "" && state.UnknownReason != "SESSION_PROMPT_MISMATCH" && state.UnknownReason != "SESSION_INTERRUPTED"))) {
		return nil
	}
	if unsubmitted {
		return func() (*Result, string) { return s.claudeUnsubmittedCompaction(state, spec, receipt) }
	}
	return func() (*Result, string) {
		return claudeExplicitRejectionEvidence(state.Binding, state.TurnID, state.PromptHash)
	}
}
