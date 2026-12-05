package agentexecution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/memguard"
)

type legacyScope interface {
	Close()
	Identity() string
	Frozen() (bool, error)
	Freeze(context.Context) error
	Thaw() error
	StopFrozen(context.Context) (bool, error)
	VerifyMembers(func([]int) bool) error
}

type LegacySessionReconciliation struct {
	State          string `json:"state"`
	Session        string `json:"session"`
	LaunchKey      string `json:"launchKey"`
	EvidenceSHA256 string `json:"evidenceSha256"`
}

type legacyRetirement struct {
	Evidence      LegacySessionReconciliation `json:"evidence"`
	ScopeIdentity string                      `json:"scopeIdentity,omitempty"`
	Committed     bool                        `json:"committed"`
	StartedMS     int64                       `json:"startedMs"`
}

// ReconcileLegacySession requires explicit confirmation before stopping the recorded pane scope.
func (s Service) ReconcileLegacySession(ctx context.Context, key, evidence string) (_ LegacySessionReconciliation, returnErr error) {
	empty := LegacySessionReconciliation{}
	if !legacyReconciliationSupported {
		return empty, fmt.Errorf("SESSION_LEGACY_SCOPE_UNSUPPORTED")
	}
	if evidence != "" && !record.EvidenceDigest.MatchString(evidence) {
		return empty, fmt.Errorf("INVALID_LEGACY_STOP_EVIDENCE")
	}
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
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Key != key || spec.Executor != "claude" || !spec.Persistent ||
		journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil || receipt.Binding == nil || receipt.Workspace == nil {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_BINDING_REQUIRED")
	}
	binding := *receipt.Binding
	if binding.NativeProcess != "" || binding.ID != receipt.Session || binding.Name != receipt.Session ||
		(spec.SessionID != receipt.Session && !record.PreparedModelOrigin(spec, receipt)) ||
		!memguard.IsLegacyPaneScope(binding.Scope) ||
		binding.HostProof == "" || binding.HostProof != sessionHostProof() || !record.ConversationID.MatchString(binding.ProviderID) ||
		binding.Directory != receipt.Workspace.Directory || binding.DirectoryProof == "" || sessionDirectoryProof(binding.Directory) != binding.DirectoryProof ||
		binding.ProviderHomeProof == "" || sessionDirectoryProof(binding.ProviderHome) != binding.ProviderHomeProof {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_BINDING_CHANGED")
	}
	if _, err := s.nativePaneBinding(binding.Name, ""); err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" {
		return empty, fmt.Errorf("SESSION_LEGACY_NATIVE_CONFLICT")
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return empty, err
	}
	releaseLifecycle, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return empty, err
	}
	defer releaseLifecycle()
	for _, closed := range []string{filepath.Join(dir, "closed.json"), filepath.Join(s.Runtime.DataDir, "agents", "closed-sessions", binding.ResourceID()+".json")} {
		if _, err := os.Stat(closed); !errors.Is(err, os.ErrNotExist) {
			return empty, fmt.Errorf("SESSION_RECOVERY_EXPLICITLY_CLOSED")
		}
	}
	var state record.Lifecycle
	if journal.Read(path, &state) != nil || state.Executor != "claude" || state.Structured || state.InitialLaunch || state.ProviderConflict != nil || state.ModelSelection != nil ||
		state.Workspace == nil || *state.Workspace != *receipt.Workspace || !reflect.DeepEqual(state.Binding, binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_BINDING_CHANGED")
	}
	var previous Result
	resultPath := filepath.Join(dir, "result.json")
	resultErr := journal.Read(resultPath, &previous)
	idle := state.CompletedKey == key && state.LaunchKey == "" && state.State == "idle" && state.UnknownReason == "" && len(state.Tools) == 0
	settled := resultErr == nil && idle
	resuming := errors.Is(resultErr, os.ErrNotExist) && idle
	if settled {
		if previous.OutcomeKnown == nil || !*previous.OutcomeKnown || previous.InputStopped == nil || !*previous.InputStopped ||
			(previous.State != "failed" && previous.State != "cancelled" && previous.State != "succeeded") {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_RESULT_CONFLICT")
		}
	} else {
		busy := state.State == "busy" && state.LaunchKey == key && state.UnknownReason == ""
		if spec.PreparedFrom == "" || !(busy && errors.Is(resultErr, os.ErrNotExist) || resuming) {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_SCOPE_REQUIRED")
		}
		if err := s.preparedContinuation(spec, state); err != nil {
			return empty, err
		}
	}
	root, releaseWriter, err := s.lockWorkspaceWriter(ctx, binding.Directory)
	if err != nil {
		return empty, err
	}
	defer releaseWriter()
	if settled {
		if err := s.workspaceWriterReady(root); err != nil {
			return empty, err
		}
	} else {
		var writer struct{ Key string }
		if journal.Read(filepath.Join(root, "writer.json"), &writer) != nil || writer.Key != key {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_WORKSPACE_CHANGED")
		}
	}
	prior, err := readLegacyRetirement(dir, receipt.Session, key)
	if err != nil || resuming && (prior == nil || !prior.Committed || !providerStopped(binding)) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	var scope legacyScope
	defer func() {
		if scope != nil {
			scope.Close()
		}
	}()
	verify := func(pids []int) bool {
		snapshot, err := process.ProcessSnapshot()
		return err == nil && legacyScopeMatches(binding, pids, snapshot, prior != nil && prior.Committed)
	}
	if !providerStopped(binding) {
		rollback := prior != nil && !prior.Committed && evidence != "" && prior.Evidence.EvidenceSHA256 == evidence
		if rollback && prior.ScopeIdentity != "" {
			if err := thawRecordedLegacyScope(binding.Scope, prior.ScopeIdentity); err != nil {
				return empty, err
			}
			if err := clearLegacyRetirement(dir); err != nil {
				return empty, err
			}
			prior = nil
			rollback = false
		}
		scope, err = openLegacyScope(binding.Scope, verify)
		if err != nil {
			return empty, fmt.Errorf("SESSION_LEGACY_SCOPE_UNCONFIRMED: %w", err)
		}
		frozen, err := scope.Frozen()
		if err != nil || frozen && (prior == nil || !prior.Committed && !rollback) {
			return empty, fmt.Errorf("SESSION_LEGACY_SCOPE_UNCONFIRMED")
		}
		// An interrupted freeze can be undone even if the transcript no longer proves a stop.
		if rollback && prior.ScopeIdentity == "" {
			if err := scope.Thaw(); err != nil {
				return empty, err
			}
			if err := clearLegacyRetirement(dir); err != nil {
				return empty, err
			}
			prior = nil
		}
	}
	observe := func() (*Result, string, error) {
		if !settled {
			return claude.LegacyCompletedOutcome(dir, spec, receipt, state)
		}
		digest := s.claude().LegacyRecoveryDigest(dir, spec, receipt, state, previous)
		if digest == "" {
			return nil, "", fmt.Errorf("SESSION_RECONCILIATION_RESULT_CONFLICT")
		}
		return &previous, digest, nil
	}
	result, digest, err := observe()
	if err != nil {
		return empty, err
	}
	confirmed := record.Hash(key + "\x00" + binding.ResourceID() + "\x00" + digest)
	view := LegacySessionReconciliation{State: "prepared", Session: receipt.Session, LaunchKey: key, EvidenceSHA256: confirmed}
	if evidence != "" && evidence != confirmed || prior != nil && prior.Committed && prior.Evidence != view {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if evidence == "" {
		return view, nil
	}
	if !settled {
		if _, err := os.Stat(filepath.Join(dir, "cancel.json")); err == nil {
			result.State = "cancelled"
		} else if !errors.Is(err, os.ErrNotExist) {
			return empty, err
		}
	}
	if scope != nil {
		scopeIdentity := scope.Identity()
		if scopeIdentity == "" || prior != nil && prior.Committed && prior.ScopeIdentity != "" && prior.ScopeIdentity != scopeIdentity {
			return empty, fmt.Errorf("SESSION_LEGACY_SCOPE_CHANGED")
		}
		if prior == nil || !prior.Committed {
			if err := writeLegacyRetirement(dir, view, scopeIdentity, false); err != nil {
				return empty, err
			}
		}
		stopped := false
		committed := prior != nil && prior.Committed
		defer func() {
			if stopped {
				return
			}
			if err := scope.Thaw(); err != nil {
				returnErr = errors.Join(returnErr, err)
			} else if !committed {
				returnErr = errors.Join(returnErr, clearLegacyRetirement(dir))
			}
		}()
		if err := scope.Freeze(ctx); err != nil {
			return empty, err
		}
		_, again, err := observe()
		if err != nil || again != digest {
			return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
		}
		if _, err := s.nativePaneBinding(binding.Name, ""); err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" {
			return empty, fmt.Errorf("SESSION_LEGACY_NATIVE_CONFLICT")
		}
		if err := scope.VerifyMembers(verify); err != nil {
			return empty, fmt.Errorf("SESSION_LEGACY_SCOPE_CHANGED: %w", err)
		}
		if err := ctx.Err(); err != nil {
			return empty, err
		}
		if err := writeLegacyRetirement(dir, view, scopeIdentity, true); err != nil {
			return empty, err
		}
		committed = true
		if stopped, err = scope.StopFrozen(ctx); err != nil {
			if !stopped && (prior == nil || !prior.Committed) {
				rollbackErr := writeLegacyRetirement(dir, view, scopeIdentity, false)
				committed = rollbackErr != nil
				return empty, errors.Join(err, rollbackErr)
			}
			return empty, err
		}
	}
	_, again, err := observe()
	if err != nil || again != digest || !providerStopped(binding) {
		return empty, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	if !settled {
		if scope == nil && (prior == nil || !prior.Committed) {
			if err := writeLegacyRetirement(dir, view, "", true); err != nil {
				return empty, err
			}
		}
		yes := true
		result.InputStopped, result.OutcomeKnown, result.StopEvidence, result.ErrorCode = &yes, &yes, digest, claude.LegacyCompletionCode
		state.State, state.LaunchKey, state.UnknownReason, state.CompletedKey = "idle", "", "", key
		state.Tools, state.ClaudeStop = nil, nil
		state.UpdatedMS = time.Now().UnixMilli()
		if err := journal.Write(path, state); err != nil {
			return empty, err
		}
		if err := journal.Write(resultPath, result); err != nil {
			return empty, err
		}
	}
	view.State = "reconciled"
	return view, nil
}

func readLegacyRetirement(dir, session, key string) (*legacyRetirement, error) {
	var prior legacyRetirement
	if err := journal.Read(filepath.Join(dir, "legacy-retirement.json"), &prior); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	if prior.Evidence.State != "prepared" || prior.Evidence.Session != session || prior.Evidence.LaunchKey != key || !record.EvidenceDigest.MatchString(prior.Evidence.EvidenceSHA256) {
		return nil, fmt.Errorf("SESSION_RECONCILIATION_EVIDENCE_CHANGED")
	}
	return &prior, nil
}

func writeLegacyRetirement(dir string, evidence LegacySessionReconciliation, scopeIdentity string, committed bool) error {
	return journal.Write(filepath.Join(dir, "legacy-retirement.json"), legacyRetirement{Evidence: evidence, ScopeIdentity: scopeIdentity, Committed: committed, StartedMS: time.Now().UnixMilli()})
}

func clearLegacyRetirement(dir string) error {
	if err := os.Remove(filepath.Join(dir, "legacy-retirement.json")); err != nil {
		return err
	}
	parent, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer parent.Close()
	return parent.Sync()
}

func legacyScopeMatches(binding SessionBinding, pids []int, snapshot map[int]process.Identity, prior bool) bool {
	rootSeen := false
	inside := make(map[int]bool, len(pids))
	for _, pid := range pids {
		if binding.ForeignProcesses[pid] != "" || binding.Processes[pid] == "" || snapshot[pid].Token != binding.Processes[pid] {
			return false
		}
		inside[pid] = true
		rootSeen = rootSeen || pid == binding.PID
	}
	for pid, token := range binding.Processes {
		if !inside[pid] && snapshot[pid].Token == token {
			return false
		}
	}
	return rootSeen || prior && len(inside) > 0
}
