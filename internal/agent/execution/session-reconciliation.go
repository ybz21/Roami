package agentexecution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
)

// ReconcileSession requires bound stop evidence before settling an uncertain execution.
func (s Service) ReconcileSession(ctx context.Context, key string) (Status, error) {
	empty := Status{}
	dir, err := s.directory(key)
	if err != nil {
		return empty, err
	}
	unlock, err := journal.Lock(filepath.Join(dir, "launch.lock"))
	if err != nil {
		return empty, err
	}
	defer unlock()
	var spec Spec
	var receipt Receipt
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Key != key || (spec.Executor != "codex" && spec.Executor != "claude") || journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil || receipt.Binding == nil || receipt.Binding.ProviderID == "" {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_BINDING_REQUIRED")
	}
	var previous Result
	hasResult := false
	if err = journal.Read(filepath.Join(dir, "result.json"), &previous); err == nil {
		if spec.Executor == "claude" && claude.ClaudeModelIdleResult(previous) {
			return s.claude().ReconcileClaudeModelIdle(ctx, key, receipt, previous)
		}
		if previous.Summary != "SESSION_SCOPE_CHANGED_STOPPED" || previous.InputStopped == nil || !*previous.InputStopped || previous.OutcomeKnown == nil || !*previous.OutcomeKnown || previous.State != "failed" || !record.EvidenceDigest.MatchString(previous.StopEvidence) {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_RESULT_CONFLICT")
		}
		hasResult = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return empty, err
	}
	binding, err := s.paneBinding(receipt.Binding.Name, false)
	if err != nil || binding.ResourceID() != receipt.Binding.ResourceID() || binding.PID != receipt.Binding.PID || binding.Directory != receipt.Binding.Directory {
		if spec.Executor == "claude" && s.sessionExecutionMissing(*receipt.Binding) {
			return s.claude().ReconcileMissingClaudeExecution(ctx, key, dir, spec, receipt, previous, hasResult)
		}
		return empty, fmt.Errorf("SESSION_RECONCILIATION_BINDING_CHANGED")
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return empty, err
	}
	stateUnlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return empty, err
	}
	defer stateUnlock()
	var state record.Lifecycle
	if err = journal.Read(path, &state); err != nil {
		return empty, err
	}
	if hasResult && state.LaunchKey != key {
		receipt.State = "failed"
		return Status{Receipt: receipt, Result: &previous}, nil
	}
	if spec.Executor == "claude" {
		return s.claude().Reconcile(ctx, key, dir, path, spec, receipt, binding, &state, previous, hasResult)
	}
	return s.codex().Reconcile(ctx, key, dir, path, spec, receipt, binding, &state, previous, hasResult)
}
