package agentexecution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/memguard"
	sessionrecovery "github.com/ybz21/Roami/internal/session/recovery"
)

type providerRecoverySource struct {
	Spec      Spec             `json:"spec"`
	Receipt   Receipt          `json:"receipt"`
	Lifecycle record.Lifecycle `json:"lifecycle"`
}

func (s Service) recheckProviderRecovery(ctx context.Context, dir string, spec Spec) (providerRecoverySource, error) {
	var saved, current providerRecoverySource
	if journal.Read(filepath.Join(dir, "provider-restore-source.json"), &saved) != nil || saved.Receipt.Binding == nil {
		return saved, fmt.Errorf("SESSION_RECOVERY_BINDING_CONFLICT")
	}
	priorDir, err := s.directory(spec.ResumeFrom)
	if err != nil {
		return saved, err
	}
	path, err := s.lifecycleFile(*saved.Receipt.Binding)
	if err != nil {
		return saved, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return saved, err
	}
	defer unlock()
	var claim Spec
	if journal.Read(filepath.Join(filepath.Dir(path), "recovery-claim.json"), &claim) != nil || claim != spec || journal.Read(filepath.Join(priorDir, "spec.json"), &current.Spec) != nil || journal.Read(filepath.Join(priorDir, "receipt.json"), &current.Receipt) != nil || journal.Read(path, &current.Lifecycle) != nil || !reflect.DeepEqual(current, saved) {
		return saved, fmt.Errorf("SESSION_RECOVERY_SOURCE_CHANGED")
	}
	if spec.RestoreBinding && spec.AllowMetered != current.Lifecycle.EffectiveAllowMetered(current.Spec.AllowMetered) {
		return saved, fmt.Errorf("SESSION_RECOVERY_SOURCE_CHANGED")
	}
	if err := s.resolveExecutionSession(spec.SessionID); err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" {
		return saved, fmt.Errorf("SESSION_RECOVERY_TARGET_OBSERVATION_FAILED")
	}
	_, err = s.providerRecovery(ctx, spec, current)
	return current, err
}

func (s Service) restoreProviderSession(ctx context.Context, dir string, spec Spec) (Status, error) {
	if spec.ResumeFrom == "" || spec.ResumeFrom == spec.Key || spec.ResumeProvider == "" {
		return Status{}, fmt.Errorf("INVALID_SESSION_EXECUTION_SPEC")
	}
	if err := s.resolveExecutionSession(spec.SessionID); err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" {
		return Status{}, fmt.Errorf("SESSION_RECOVERY_TARGET_OBSERVATION_FAILED")
	}
	priorDir, err := s.directory(spec.ResumeFrom)
	if err != nil {
		return Status{}, err
	}
	var source providerRecoverySource
	if journal.Read(filepath.Join(priorDir, "spec.json"), &source.Spec) != nil || journal.Read(filepath.Join(priorDir, "receipt.json"), &source.Receipt) != nil || source.Receipt.Binding == nil {
		return Status{}, fmt.Errorf("SESSION_RECOVERY_BINDING_CONFLICT")
	}
	path, err := s.lifecycleFile(*source.Receipt.Binding)
	if err != nil {
		return Status{}, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	if journal.Read(path, &source.Lifecycle) != nil {
		return Status{}, fmt.Errorf("SESSION_LIFECYCLE_UNAVAILABLE")
	}
	if spec.RestoreBinding {
		spec.AllowMetered = source.Lifecycle.EffectiveAllowMetered(source.Spec.AllowMetered)
	}
	workspace, err := s.providerRecovery(ctx, spec, source)
	if err != nil {
		return Status{}, err
	}
	routes := recoveryRoutes(spec, source)
	if adapter, ok := residentTUIAdapter(routes.Executor); ok {
		if configurer, ok := adapter.(LaunchConfigurer); ok {
			if err = configurer.ValidateRecoveryRoutes(ctx, s, routes, *source.Receipt.Binding); err != nil {
				return Status{}, err
			}
		}
	}
	claim := filepath.Join(filepath.Dir(path), "recovery-claim.json")
	previous, err := s.availableRecoveryClaim(claim, spec)
	if err != nil {
		return Status{}, err
	}
	if _, err := agent.ResolveBinary(spec.Executor); err != nil {
		return Status{}, err
	}
	root, release, err := s.lockWorkspaceWriter(ctx, workspace.Directory)
	if err != nil {
		return Status{}, err
	}
	defer release()
	if err := s.workspaceWriterReady(root); err != nil {
		return Status{}, err
	}
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		return Status{}, err
	}
	if err := journal.Write(filepath.Join(dir, "provider-restore-source.json"), source); err != nil {
		return Status{}, err
	}
	if previous != nil {
		if err := journal.Write(filepath.Join(dir, "provider-restore-prior-claim.json"), previous); err != nil {
			return Status{}, err
		}
	}
	if err := journal.Write(claim, spec); err != nil {
		return Status{}, err
	}
	receipt := Receipt{
		State: "starting", Workspace: &workspace, DeadlineMS: executionDeadline(spec.TimeoutSeconds),
		RecoveredFrom: spec.ResumeFrom,
	}
	if err := s.writeExecutionReceipt(dir, receipt); err != nil {
		return Status{}, err
	}
	return s.startExecutionSession(ctx, dir, spec, receipt)
}

func recoveryRoutes(spec Spec, source providerRecoverySource) Spec {
	if spec.RestoreBinding {
		if spec.ClassifierModel == "" && spec.Model == source.Lifecycle.Model &&
			(source.Lifecycle.SelectedModel == nil || source.Lifecycle.SelectedModel.Model == "") {
			spec.Model = ""
		}
	}
	return spec
}

const recoveryReadinessPrompt = "Restore this conversation and confirm readiness with READY. Take no actions, call no tools, and await the next turn."

// A recovery can be requested through its prepared origin or its settled continuation.
func (s Service) recoveryClaimMatches(prior, next Spec) bool {
	if prior.Key == "" || prior.SessionID != next.SessionID || prior.Executor != next.Executor ||
		prior.ResumeProvider != next.ResumeProvider {
		return false
	}
	if prior.ResumeFrom == next.ResumeFrom {
		return true
	}
	first, firstOK := s.recoverySource(prior)
	second, secondOK := s.recoverySource(next)
	if !firstOK || !secondOK {
		return false
	}
	if first.Spec.PreparedFrom == second.Spec.Key {
		first, second = second, first
	}
	if second.Spec.PreparedFrom != first.Spec.Key || second.Spec.SessionID != next.SessionID ||
		second.Spec.ResumeFrom != "" || second.Spec.Model != "" || first.Receipt.Workspace == nil ||
		second.Receipt.Workspace == nil || *first.Receipt.Workspace != *second.Receipt.Workspace {
		return false
	}
	dir, err := s.directory(first.Spec.Key)
	var result Result
	return err == nil && journal.Read(filepath.Join(dir, "result.json"), &result) == nil &&
		preparedModelOriginAllowed(first.Spec, first.Receipt) &&
		record.PreparedOriginMatches(second.Spec, record.Lifecycle{
			Binding: *second.Receipt.Binding, Executor: first.Spec.Executor,
			Model: first.Spec.Model, ClassifierModel: first.Spec.ClassifierModel,
		}, first.Spec, first.Receipt, result)
}

func (s Service) recoverySource(spec Spec) (providerRecoverySource, bool) {
	var source providerRecoverySource
	dir, err := s.directory(spec.ResumeFrom)
	ok := err == nil && journal.Read(filepath.Join(dir, "spec.json"), &source.Spec) == nil &&
		journal.Read(filepath.Join(dir, "receipt.json"), &source.Receipt) == nil &&
		source.Spec.Key == spec.ResumeFrom && source.Spec.Executor == spec.Executor && source.Spec.Persistent &&
		source.Receipt.Binding != nil && source.Receipt.Session == spec.SessionID &&
		source.Receipt.Binding.ID == spec.SessionID && source.Receipt.Binding.ProviderID == spec.ResumeProvider
	return source, ok
}

// Return an existing preparation only after checking the replacement and its original scope.
func (s Service) adoptedRecovery(spec, prior Spec, source providerRecoverySource) (*Status, error) {
	if spec.Prompt != recoveryReadinessPrompt || spec.PromptFormat != "" || spec.Permission != "" ||
		!spec.Persistent || spec.Directory != "" || spec.ProjectID != "" || spec.WorkspaceID != "" ||
		spec.Base != "" || spec.Remote != "" ||
		!validExecutionTimeout(spec.TimeoutSeconds) {
		return nil, fmt.Errorf("SESSION_RECOVERY_ALREADY_CLAIMED")
	}
	if err := s.resolveExecutionSession(spec.SessionID); err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" {
		return nil, fmt.Errorf("SESSION_RECOVERY_TARGET_OBSERVATION_FAILED")
	}
	dir, err := s.directory(prior.Key)
	if err != nil {
		return nil, err
	}
	var stored Spec
	var saved providerRecoverySource
	actual, ok := s.recoverySource(prior)
	if !ok || journal.Read(filepath.Join(dir, "spec.json"), &stored) != nil || stored != prior ||
		journal.Read(filepath.Join(dir, "provider-restore-source.json"), &saved) != nil ||
		saved.Spec != actual.Spec || !reflect.DeepEqual(saved.Receipt, actual.Receipt) ||
		prior.AllowMetered != saved.Lifecycle.EffectiveAllowMetered(saved.Spec.AllowMetered) {
		return nil, fmt.Errorf("SESSION_RECOVERY_ALREADY_CLAIMED")
	}
	proof, err := s.PreparedSession(prior.Key)
	if err != nil {
		return nil, fmt.Errorf("SESSION_RECOVERY_ALREADY_CLAIMED")
	}
	original, replacement := *source.Receipt.Binding, proof.Binding
	if !proof.Ready || proof.RecoveredFrom != prior.ResumeFrom || proof.SessionID == spec.SessionID ||
		proof.Executor != spec.Executor || proof.ConfiguredModel != spec.Model ||
		proof.ClassifierModel != spec.ClassifierModel || source.Receipt.Workspace == nil ||
		proof.Workspace != *source.Receipt.Workspace || !sameRecoveryProfile(original, replacement) ||
		s.recoverySessionClosed(original) || s.recoverySessionClosed(replacement) {
		return nil, fmt.Errorf("SESSION_RECOVERY_BINDING_CONFLICT")
	}
	status, err := s.Status(prior.Key)
	if err != nil || status.State != "succeeded" || status.Result == nil || status.Result.InputStopped == nil ||
		!*status.Result.InputStopped || status.Result.OutcomeKnown == nil || !*status.Result.OutcomeKnown ||
		status.Session != proof.SessionID || status.Binding == nil ||
		!record.SamePreparedProvider(*status.Binding, replacement) {
		return nil, fmt.Errorf("SESSION_RECOVERY_BINDING_CONFLICT")
	}
	status.RecoveryLaunchKey, status.RecoverySourceKey, status.RecoveryAdopted = prior.Key, prior.ResumeFrom, true
	return &status, nil
}

func (s Service) recoverySessionClosed(binding SessionBinding) bool {
	_, err := os.Stat(filepath.Join(s.Runtime.DataDir, "agents", "closed-sessions", binding.ResourceID()+".json"))
	return !errors.Is(err, os.ErrNotExist)
}

func sameRecoveryProfile(original, replacement SessionBinding) bool {
	return original.HostProof != "" && original.HostProof == replacement.HostProof &&
		original.Directory != "" && original.Directory == replacement.Directory &&
		original.DirectoryProof != "" && original.DirectoryProof == replacement.DirectoryProof &&
		original.ProviderID != "" && original.ProviderID == replacement.ProviderID &&
		original.ProviderHome != "" && original.ProviderHome == replacement.ProviderHome &&
		original.ProviderHomeProof != "" && original.ProviderHomeProof == replacement.ProviderHomeProof &&
		reflect.DeepEqual(original.ProviderHomeExplicit, replacement.ProviderHomeExplicit)
}

// The saved claim is the current automatic attempt, even across scheduler restarts.
func (s Service) automaticRecoverySpec(spec Spec) (Spec, *Status, error) {
	source, ok := s.recoverySource(spec)
	if !ok {
		return Spec{}, nil, fmt.Errorf("SESSION_RECOVERY_BINDING_CONFLICT")
	}
	lifecycle, err := s.lifecycleFile(*source.Receipt.Binding)
	if err != nil {
		return Spec{}, nil, err
	}
	var prior Spec
	err = journal.Read(filepath.Join(filepath.Dir(lifecycle), "recovery-claim.json"), &prior)
	if errors.Is(err, os.ErrNotExist) {
		return spec, nil, nil
	}
	if err != nil {
		return Spec{}, nil, err
	}
	if !s.recoveryClaimMatches(prior, spec) {
		return Spec{}, nil, fmt.Errorf("SESSION_RECOVERY_ALREADY_CLAIMED")
	}
	if s.recoveryAttemptNotStarted(prior) {
		spec.Key = "native-restore:" + record.Hash(prior.Key)
		return spec, nil, nil
	}
	current := spec
	current.Key, current.AllowMetered = prior.Key, prior.AllowMetered
	if current == prior {
		spec.Key = prior.Key
		return spec, nil, nil
	}
	status, err := s.adoptedRecovery(spec, prior, source)
	return spec, status, err
}

func (s Service) recoveryAttemptNotStarted(prior Spec) bool {
	dir, err := s.directory(prior.Key)
	var stored Spec
	var receipt Receipt
	var result Result
	if err != nil || journal.Read(filepath.Join(dir, "spec.json"), &stored) != nil ||
		stored != prior || journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil ||
		receipt.Session == "" || receipt.Binding != nil ||
		journal.Read(filepath.Join(dir, "result.json"), &result) != nil || !recoveryNeverSubmitted(result) {
		return false
	}
	err = s.resolveExecutionSession(receipt.Session)
	return err != nil && err.Error() == "SESSION_TARGET_NOT_FOUND"
}

func recoveryNeverSubmitted(result Result) bool {
	if result.State != "failed" || result.ExecutionStarted == nil || *result.ExecutionStarted || result.ExitCodeSource != "not_started" {
		return false
	}
	if result.InputStopped != nil && result.OutcomeKnown != nil {
		return *result.InputStopped && *result.OutcomeKnown
	}
	// An unknown workspace outcome belongs to the preceding writer, before this launch began.
	return result.InputStopped == nil && result.OutcomeKnown == nil && result.ExitCode == -1 &&
		result.Failure != nil && result.Failure.Phase == "workspace_claim" &&
		(result.ErrorCode == "WORKSPACE_BUSY" || result.ErrorCode == "WORKSPACE_OUTCOME_UNKNOWN")
}

func (s Service) availableRecoveryClaim(path string, spec Spec) (*Spec, error) {
	var prior Spec
	if err := journal.Read(path, &prior); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	} else if err != nil || prior.Key == spec.Key || !s.recoveryClaimMatches(prior, spec) ||
		!s.recoveryAttemptNotStarted(prior) {
		return nil, fmt.Errorf("SESSION_RECOVERY_ALREADY_CLAIMED")
	}
	return &prior, nil
}

func (s Service) recoveryWorkspace(ctx context.Context, saved Workspace) (Workspace, error) {
	directory, err := record.CanonicalDirectory(saved.Directory)
	if err != nil || directory != saved.Directory || saved.ID != record.Hash(saved.ProjectID+"\x00"+directory) {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_WORKSPACE_CHANGED")
	}
	var registered Workspace
	if journal.Read(filepath.Join(s.Runtime.DataDir, "agents", "workspaces", saved.ID+".json"), &registered) != nil || registered != saved {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_WORKSPACE_CHANGED")
	}
	if saved.ProjectID != "" {
		return s.reuseWorkspace(ctx, Spec{ProjectID: saved.ProjectID, WorkspaceID: saved.ID})
	}
	return saved, nil
}

func providerProcessesGone(binding SessionBinding, snapshot map[int]process.Identity, scoped []int) bool {
	if binding.PID < 1 || binding.Processes[binding.PID] == "" || len(scoped) != 0 {
		return false
	}
	for pid, token := range binding.Processes {
		if token == "" || snapshot[pid].Token == token {
			return false
		}
	}
	return true
}

func providerStopped(binding SessionBinding) bool {
	if binding.HostProof == "" || binding.HostProof != sessionHostProof() || binding.Scope == "" {
		return false
	}
	scoped, err := memguard.RecordedScopeProcesses(binding.Scope)
	if err != nil {
		return false
	}
	snapshot, err := process.ProcessSnapshot()
	return err == nil && providerProcessesGone(binding, snapshot, scoped)
}

// A bound continuation can provide the stop proof while recovery keeps the original binding key.
func (s Service) providerRecoveryTerminalSource(source providerRecoverySource) (providerRecoverySource, error) {
	state := source.Lifecycle
	changed := fmt.Errorf("SESSION_RECOVERY_SOURCE_CHANGED")
	if source.Receipt.Binding != nil && source.Receipt.Workspace != nil &&
		state.LaunchKey == "" && len(state.Tools) == 0 && state.ProviderConflict == nil {
		if dir, err := s.directory(source.Spec.Key); err == nil {
			if _, err := os.Stat(filepath.Join(dir, "closed.json")); !os.IsNotExist(err) {
				return providerRecoverySource{}, fmt.Errorf("SESSION_RECOVERY_EXPLICITLY_CLOSED")
			}
		}
	}
	if state.CompletedKey == source.Spec.Key {
		return source, nil
	}
	if source.Receipt.Binding == nil || source.Receipt.Workspace == nil ||
		!preparedModelOriginAllowed(source.Spec, source.Receipt) || state.CompletedKey == "" {
		return providerRecoverySource{}, changed
	}
	dir, err := s.directory(source.Spec.Key)
	if err != nil {
		return providerRecoverySource{}, changed
	}
	if _, err := os.Stat(filepath.Join(dir, "closed.json")); !os.IsNotExist(err) {
		return providerRecoverySource{}, fmt.Errorf("SESSION_RECOVERY_EXPLICITLY_CLOSED")
	}
	latest, err := s.directory(state.CompletedKey)
	if err != nil {
		return providerRecoverySource{}, changed
	}
	var initial Result
	var proof PreparedTurnProof
	if journal.Read(filepath.Join(dir, "result.json"), &initial) != nil ||
		journal.Read(filepath.Join(latest, "spec.json"), &proof.Spec) != nil ||
		journal.Read(filepath.Join(latest, "receipt.json"), &proof.Receipt) != nil ||
		journal.Read(filepath.Join(latest, "result.json"), &proof.Result) != nil ||
		proof.Spec.PreparedFrom != source.Spec.Key || !proof.Spec.Persistent || proof.Spec.ResumeFrom != "" ||
		!preparedTurnMatches(state, proof) ||
		!record.PreparedOriginMatches(proof.Spec, state, source.Spec, source.Receipt, initial) ||
		*proof.Receipt.Workspace != *source.Receipt.Workspace {
		return providerRecoverySource{}, changed
	}
	return providerRecoverySource{Spec: proof.Spec, Receipt: proof.Receipt, Lifecycle: state}, nil
}

// The caller holds the original lifecycle lock until it records the recovery claim.
func (s Service) providerRecovery(ctx context.Context, spec Spec, source providerRecoverySource) (Workspace, error) {
	prior, receipt, state := source.Spec, source.Receipt, source.Lifecycle
	adapter, adapterOK := residentTUIAdapter(spec.Executor)
	if state.ModelSelection != nil {
		return Workspace{}, fmt.Errorf("SESSION_MODEL_SELECTION_PENDING")
	}
	if spec.RestoreBinding && (spec.Model != state.ConfiguredModel() || spec.ClassifierModel != state.ClassifierModel) ||
		adapterOK && !adapter.AllowsRecoveryModelChange() && spec.Model != "" && spec.Model != state.ConfiguredModel() {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_BINDING_CONFLICT")
	}
	if state.ClassifierModel != "" && spec.ClassifierModel == "" {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_CLASSIFIER_REQUIRED")
	}
	if spec.ResumeFrom == "" || spec.ResumeFrom == spec.Key || prior.Key != spec.ResumeFrom || !spec.Persistent || !prior.Persistent || prior.Executor != spec.Executor || !adapterOK || receipt.Binding == nil || receipt.Workspace == nil || spec.SessionID != receipt.Session || receipt.Binding.ID != receipt.Session || !adapter.ValidConversationID(spec.ResumeProvider) || receipt.Binding.ProviderID != spec.ResumeProvider {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_BINDING_CONFLICT")
	}
	terminal, err := s.providerRecoveryTerminalSource(source)
	if err != nil {
		return Workspace{}, err
	}
	prior, receipt = terminal.Spec, terminal.Receipt
	binding := *receipt.Binding
	if !reflect.DeepEqual(state.Binding, binding) || state.Workspace == nil || *state.Workspace != *receipt.Workspace || state.Executor != spec.Executor || state.InitialLaunch || state.Structured || state.ProviderConflict != nil || state.LaunchKey != "" || state.TurnID == "" || len(state.Tools) != 0 || !(state.State == "idle" && state.UnknownReason == "" || state.State == "unknown" && state.EndedIdle && state.UnknownReason == "SESSION_INTERRUPTED") {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_SOURCE_CHANGED")
	}
	dir, err := s.directory(prior.Key)
	if err != nil {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_SOURCE_CHANGED")
	}
	var result Result
	resultErr := journal.Read(filepath.Join(dir, "result.json"), &result)
	localModelOnly := false
	if resultErr == nil {
		if configurer, ok := adapter.(LaunchConfigurer); ok {
			localModelOnly = configurer.SkipRecoveryPromptHash(result)
		}
	}
	if !localModelOnly && state.PromptHash != record.Hash(record.SessionPrompt(dir, prior)) {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_SOURCE_CHANGED")
	}
	if _, err := os.Stat(filepath.Join(dir, "closed.json")); !os.IsNotExist(err) || s.recoverySessionClosed(binding) {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_EXPLICITLY_CLOSED")
	}
	if resultErr != nil || sessionrecovery.ClassifyOutcome(result.State, result.InputStopped, result.OutcomeKnown, false) != sessionrecovery.LevelSettled {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_OUTCOME_UNRESOLVED")
	}
	if binding.DirectoryProof == "" || sessionDirectoryProof(binding.Directory) != binding.DirectoryProof || binding.Directory != receipt.Workspace.Directory || !providerStopped(binding) {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_STOP_UNCONFIRMED")
	}
	if binding.ProviderHome == "" || binding.ProviderHomeProof == "" || sessionDirectoryProof(binding.ProviderHome) != binding.ProviderHomeProof {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE")
	}
	if !adapter.VerifyRecoveryTranscript(s, RecoveryTranscriptCheck{
		Dir: dir, Spec: spec, Prior: prior, Receipt: receipt, Lifecycle: state, Result: result, LocalModelOnly: localModelOnly,
	}) {
		return Workspace{}, fmt.Errorf("SESSION_RECOVERY_TRANSCRIPT_UNAVAILABLE")
	}
	return s.recoveryWorkspace(ctx, *receipt.Workspace)
}
