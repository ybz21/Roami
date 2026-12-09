package agentexecution

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	execoutput "github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionrecovery "github.com/ybz21/Roami/internal/session/recovery"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

const paneIdentityFormat = "#{session_name}\t#{session_id}\t#{session_created}\t#{pid}\t#{pane_id}\t#{pane_pid}\t#{pane_current_path}"

func (s Service) paneBinding(target string, pane bool) (SessionBinding, error) {
	return s.observePaneBinding(target, pane, "")
}

func (s Service) observePaneBinding(target string, pane bool, missingDirectory string) (SessionBinding, error) {
	if pane && strings.HasPrefix(target, "p-") && os.Getenv("ROAMI_SESSION") != "" {
		return s.nativePaneBinding(os.Getenv("ROAMI_SESSION"), target, missingDirectory)
	}
	if !pane && s.Terminal != nil {
		binding, err := s.nativePaneBinding(target, "", missingDirectory)
		if err == nil || err.Error() != "SESSION_TARGET_NOT_FOUND" || strings.HasPrefix(target, executionSessionPrefix) || s.Runtime.TmuxBin == "" {
			return binding, err
		}
	}
	var output string
	var err error
	if pane {
		if !strings.HasPrefix(target, "%") {
			return SessionBinding{}, fmt.Errorf("SESSION_PANE_REQUIRED")
		}
		output, err = s.Runtime.TmuxOutput("display-message", "-p", "-t", target, paneIdentityFormat)
	} else {
		row, resolveErr := s.Runtime.ResolveStrict(target)
		if resolveErr != nil {
			return SessionBinding{}, resolveErr
		}
		output, err = s.Runtime.TmuxOutput("list-panes", "-s", "-t", "="+row.Name, "-F", paneIdentityFormat)
	}
	if err != nil {
		return SessionBinding{}, fmt.Errorf("SESSION_OBSERVATION_FAILED")
	}
	lines := strings.Split(strings.TrimRight(output, "\n"), "\n")
	if len(lines) != 1 {
		return SessionBinding{}, fmt.Errorf("SESSION_PANE_AMBIGUOUS")
	}
	fields := strings.SplitN(lines[0], "\t", 7)
	if len(fields) != 7 {
		return SessionBinding{}, fmt.Errorf("SESSION_OBSERVATION_FAILED")
	}
	pid, err := strconv.Atoi(fields[5])
	if err != nil || pid < 1 || !strings.HasPrefix(fields[4], "%") || !filepath.IsAbs(fields[6]) {
		return SessionBinding{}, fmt.Errorf("SESSION_OBSERVATION_FAILED")
	}
	directory, err := paneBindingDirectory(fields[6], missingDirectory, pid)
	if err != nil {
		return SessionBinding{}, err
	}
	created, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil || created <= 0 || fields[0] == "" || !strings.HasPrefix(fields[1], "$") || fields[3] == "" {
		return SessionBinding{}, fmt.Errorf("SESSION_OBSERVATION_FAILED")
	}
	row := runtime.SessionRow{Name: fields[0], TmuxID: fields[1], Created: created}
	return SessionBinding{Name: fields[0], ID: row.ID(), TmuxID: fields[1], Created: fields[2], Server: fields[3], Pane: fields[4], PID: pid, Directory: directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(directory)}, nil
}

func paneBindingDirectory(directory, missingDirectory string, pid int) (string, error) {
	canonical, err := record.CanonicalDirectory(directory)
	if missingDirectory != "" && errors.Is(err, os.ErrNotExist) {
		if directory == missingDirectory {
			return missingDirectory, nil
		}
		if directory == missingDirectory+" (deleted)" {
			if cwd, err := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd")); err == nil && cwd == directory {
				return missingDirectory, nil
			}
		}
	}
	return canonical, err
}

func (s Service) lifecycleFile(binding SessionBinding) (string, error) {
	dir := filepath.Join(s.Runtime.DataDir, "agents", "session-lifecycle", binding.ResourceID())
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	return filepath.Join(dir, "state.json"), nil
}

// ObserveSessionEvent consumes trusted local lifecycle callbacks, never screen text.
func (s Service) ObserveSessionEvent(ctx context.Context, executor, pane string, event SessionEvent) error {
	if !supportsResidentTUI(executor) {
		return fmt.Errorf("INVALID_EXECUTOR")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	binding, err := s.paneBinding(pane, true)
	if err != nil {
		return err
	}
	if binding.NativeProcess != "" && !nativeExecutionCaller(binding) {
		return fmt.Errorf("NATIVE_CALLER_SESSION_MISMATCH")
	}
	return s.applySessionEvent(executor, binding, event)
}

func markSessionUnknown(state *record.Lifecycle, reason string) {
	state.EndedIdle = false
	state.State, state.UnknownReason = sessionrecovery.MarkUnknown(state.State, state.UnknownReason, reason)
}

func (s Service) applySessionEvent(executor string, binding SessionBinding, event SessionEvent) error {
	adapter, ok := residentTUIAdapter(executor)
	if !ok {
		return fmt.Errorf("INVALID_EXECUTOR")
	}
	var completed, ignore bool
	event, completed, ignore = adapter.NormalizeEvent(event)
	if ignore {
		return nil
	}
	if !validSessionEventProviderID(adapter, event.ProviderID) {
		return fmt.Errorf("INVALID_SESSION_EVENT")
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	state := record.Lifecycle{Binding: binding, Executor: executor, State: "unknown", Tools: map[string]bool{}}
	if err = journal.Read(path, &state); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if state.Tools == nil {
		state.Tools = map[string]bool{}
	}
	if initial, ok := adapter.(InitialLaunchController); ok && initial.AuthenticateInitialEvent(s, &state, event) {
		return nil
	}
	eventAdapter, hasEventAdapter := adapter.(EventLifecycleAdapter)
	if event.Hook == "UserPromptSubmit" {
		if hasEventAdapter {
			if handled, dirty := eventAdapter.HandleTaskNotification(&state, event); handled {
				if dirty {
					state.UpdatedMS = time.Now().UnixMilli()
					return journal.Write(path, state)
				}
				return nil
			}
		}
		state.CompletedKey, state.EndedIdle = "", false
	}
	if state.Binding.ProviderID != "" && (state.Binding.ProviderID != event.ProviderID || state.Executor != executor) {
		if state.ProviderConflict == nil {
			state.ProviderConflict = &record.ProviderConflict{Executor: executor, ProviderID: event.ProviderID, TurnID: execoutput.Truncate(event.TurnID, 300), Hook: execoutput.Truncate(event.Hook, 100), Type: execoutput.Truncate(event.Type, 100)}
		}
		exemptForeignCompletion := false
		if state.Executor == executor {
			if exemptor, ok := adapter.(ForeignCompletionExemptor); ok {
				exemptForeignCompletion = exemptor.ExemptsForeignCompletion(event)
			}
		}
		if !exemptForeignCompletion {
			markSessionUnknown(&state, "SESSION_PROVIDER_CHANGED")
		}
		state.UpdatedMS = time.Now().UnixMilli()
		return journal.Write(path, state)
	}
	if (event.TurnID == "" && event.Hook != "SessionStart" && event.Hook != "SessionEnd") || len(event.TurnID) > 300 {
		markSessionUnknown(&state, "SESSION_EVENT_INVALID_TURN")
		state.ClaudeStop = nil
		state.UpdatedMS = time.Now().UnixMilli()
		if err := journal.Write(path, state); err != nil {
			return err
		}
		return fmt.Errorf("INVALID_SESSION_EVENT")
	}
	if state.LaunchKey == "" && state.Binding.ProviderHome == "" {
		if binder, ok := adapter.(interface {
			BindUnmanaged(Service, *SessionBinding, string) error
		}); ok {
			if err := binder.BindUnmanaged(s, &state.Binding, event.ProviderID); err != nil {
				return err
			}
		}
	}
	state.Binding.ProviderID, state.Executor = event.ProviderID, executor
	state.UpdatedMS = time.Now().UnixMilli()
	stopHandled, inputVerified := false, false
	if hasEventAdapter {
		var stopCompleted bool
		stopHandled, stopCompleted, inputVerified = eventAdapter.ObserveStopEvent(&state, &event)
		if stopCompleted {
			completed = true
		}
	}
	switch {
	case stopHandled:
	case event.Hook == "SessionStart":
		// Compaction keeps the authenticated turn, but invalidates an earlier Stop candidate.
		if hasEventAdapter && eventAdapter.AcceptCompactionStart(state, event) {
			break
		}
		if state.InitialLaunch {
			state.State = "submitting"
		} else {
			markSessionUnknown(&state, "SESSION_START_UNTRACKED")
		}
	case event.Hook == "UserPromptSubmit":
		promptHash := adapter.PromptHash(event.Prompt, state.PromptHash)
		if state.State == "busy" && state.TurnID == event.TurnID && state.PromptHash == promptHash {
			return nil
		}
		if state.LaunchKey != "" {
			dir, _ := s.directory(state.LaunchKey)
			var spec Spec
			specError := journal.Read(filepath.Join(dir, "spec.json"), &spec)
			expected := record.Hash(record.SessionPrompt(dir, spec))
			promptHash = adapter.PromptHash(event.Prompt, expected)
			if specError != nil || promptHash != expected || state.State != "submitting" {
				markSessionUnknown(&state, "SESSION_PROMPT_MISMATCH")
				return journal.Write(path, state)
			}
			if verifier, ok := adapter.(interface {
				VerifySubmittedTurn(Service, record.Lifecycle, SessionEvent) bool
			}); ok && !verifier.VerifySubmittedTurn(s, state, event) {
				markSessionUnknown(&state, "SESSION_TURN_ADMISSION_UNVERIFIED")
				return journal.Write(path, state)
			}
			if state.InitialLaunch {
				if err := s.bindInitialSession(dir, &state, binding, event.ProviderID); err != nil {
					return err
				}
			}
		}
		state.CompletedKey, state.EndedIdle = "", false
		state.TurnID, state.PromptHash, state.State = event.TurnID, promptHash, "busy"
	case event.Hook == "PreToolUse" || event.Hook == "PostToolUse":
		if event.Hook == "PreToolUse" && state.LaunchKey != "" && state.TurnID == event.TurnID {
			dir, _ := s.directory(state.LaunchKey)
			if _, cancelErr := os.Stat(filepath.Join(dir, "cancel.json")); cancelErr == nil {
				return fmt.Errorf("SESSION_TASK_CANCEL_REQUESTED")
			}
		}
		if state.State != "busy" || state.TurnID != event.TurnID || event.ToolID == "" {
			markSessionUnknown(&state, "SESSION_TOOL_EVENT_MISMATCH")
		} else if event.Hook == "PreToolUse" {
			state.Tools[event.ToolID] = true
		} else {
			delete(state.Tools, event.ToolID)
		}
	case event.Hook == "SubagentStart":
		if event.AgentID == "" {
			markSessionUnknown(&state, "SESSION_SUBAGENT_ID_MISSING")
		} else {
			state.Tools["subagent:"+event.AgentID] = true
		}
	case event.Hook == "Interrupt" || event.Hook == "SessionEnd":
		endedIdle := event.Hook == "SessionEnd" && (state.State == "idle" || state.State == "unknown" && state.EndedIdle && state.UnknownReason == "SESSION_INTERRUPTED") && state.CompletedKey != "" && len(state.Tools) == 0
		markSessionUnknown(&state, "SESSION_INTERRUPTED")
		state.EndedIdle = endedIdle
	case completed:
		inputMatches := inputVerified
		for _, input := range event.Inputs {
			inputMatches = inputMatches || record.Hash(input) == state.PromptHash
		}
		if state.TurnID != event.TurnID || !inputMatches || len(state.Tools) != 0 || state.State != "busy" {
			if state.State == "idle" && state.TurnID == event.TurnID {
				return nil
			}
			markSessionUnknown(&state, "SESSION_COMPLETION_MISMATCH")
		} else if state.LaunchKey != "" {
			dir, _ := s.directory(state.LaunchKey)
			var receipt Receipt
			if journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil || receipt.Binding == nil || !process.Stopped(*receipt.Binding) {
				markSessionUnknown(&state, "SESSION_STOP_UNCONFIRMED")
			} else {
				stopped := true
				result := Result{State: "succeeded", Summary: execoutput.Truncate(event.LastAssistant, 32000), FinishedMS: time.Now().UnixMilli(), InputStopped: &stopped, OutcomeKnown: &stopped}
				cancelUnlock, lockErr := journal.Lock(filepath.Join(dir, "cancel.lock"))
				if lockErr != nil {
					return lockErr
				}
				if _, cancelErr := os.Stat(filepath.Join(dir, "cancel.json")); cancelErr == nil {
					result.State, result.Summary = "cancelled", "Session task stopped after cancellation request"
				}
				err = journal.Write(filepath.Join(dir, "result.json"), result)
				cancelUnlock()
				if err != nil {
					return err
				}
				state.CompletedKey = state.LaunchKey
				state.LaunchKey, state.State = "", "idle"
				state.ClaudeStop = nil
			}
		} else {
			state.State = "idle"
		}
	}
	if state.State != "unknown" {
		state.UnknownReason = ""
	}
	if err := journal.Write(path, state); err != nil {
		return err
	}
	meta := sessmeta.New(s.Runtime.HomeDir)
	meta.DataDir = s.Runtime.DataDir
	if row, ok := meta.Get(binding.Name); ok && row.AgentKind == executor {
		return meta.SetAgentSession(binding.Name, event.ProviderID)
	}
	return nil
}

func (s Service) continueSession(ctx context.Context, spec Spec) (Status, error) {
	adapter, isResident := residentTUIAdapter(spec.Executor)
	modelOverride := spec.Model != "" && (!isResident || (!adapter.AllowsRecoveryModelChange() && !spec.RestoreBinding) || spec.ResumeFrom == "" || spec.ResumeProvider == "")
	if !isResident || spec.Directory != "" || spec.ProjectID != "" || spec.WorkspaceID != "" || spec.Base != "" || spec.Remote != "" || modelOverride || spec.Permission != "" || strings.TrimSpace(spec.Prompt) == "" || !validExecutionTimeout(spec.TimeoutSeconds) {
		return Status{}, fmt.Errorf("INVALID_SESSION_EXECUTION_SPEC")
	}
	dir, err := s.directory(spec.Key)
	if err != nil {
		return Status{}, err
	}
	if err = os.MkdirAll(dir, 0700); err != nil {
		return Status{}, err
	}
	unlock, err := journal.LockContext(ctx, filepath.Join(dir, "launch.lock"))
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	var previous Spec
	if err = journal.Read(filepath.Join(dir, "spec.json"), &previous); err == nil {
		if previous.RestoreBinding {
			previous.AllowMetered = false
		}
		if previous != spec {
			return Status{}, fmt.Errorf("LAUNCH_KEY_CONFLICT")
		}
		return s.Status(spec.Key)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Status{}, err
	}
	if spec.PreparedFrom != "" && (spec.ResumeFrom != "" || spec.ResumeProvider != "") {
		return Status{}, fmt.Errorf("INVALID_SESSION_EXECUTION_SPEC")
	}
	if spec.ResumeFrom != "" || spec.ResumeProvider != "" {
		return s.restoreProviderSession(ctx, dir, spec)
	}
	binding, err := s.paneBinding(spec.SessionID, false)
	if err != nil {
		return Status{}, err
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return Status{}, err
	}
	stateUnlock, err := journal.LockContext(ctx, filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return Status{}, err
	}
	defer func() { stateUnlock() }()
	var state record.Lifecycle
	if journal.Read(path, &state) != nil || state.Structured || state.Executor != spec.Executor || state.Binding.ProviderID == "" {
		return Status{}, fmt.Errorf("SESSION_LIFECYCLE_UNAVAILABLE")
	}
	if state.Binding.HostProof == "" || state.Binding.HostProof != binding.HostProof ||
		state.Binding.DirectoryProof == "" || state.Binding.DirectoryProof != binding.DirectoryProof {
		return Status{}, fmt.Errorf("SESSION_BINDING_UNAVAILABLE")
	}
	if state.ModelSelection != nil {
		return Status{}, fmt.Errorf("SESSION_MODEL_SELECTION_PENDING")
	}
	if spec.PreparedFrom != "" {
		if reconciler, ok := adapter.(ModelIdleReconciler); ok {
			if normalized, ok := reconciler.NormalizeModelIdle(s, state); ok {
				state = normalized
			}
		}
		if err = s.preparedContinuation(spec, state); err != nil {
			return Status{}, err
		}
		if observer, ok := adapter.(DirectIdleObserver); ok {
			if err = observer.ReconcileDirectCompletion(ctx, s, binding, &state, path, true); err != nil {
				return Status{}, err
			}
		}
		if !process.Stopped(state.Binding) {
			return Status{}, fmt.Errorf("SESSION_NOT_IDLE")
		}
	} else if observer, ok := adapter.(DirectIdleObserver); ok {
		if err = observer.ReconcileDirectCompletion(ctx, s, binding, &state, path, false); err != nil {
			return Status{}, err
		}
	}
	if state.State != "idle" || state.LaunchKey != "" || len(state.Tools) != 0 {
		return Status{}, fmt.Errorf("SESSION_NOT_IDLE")
	}
	if state.Binding.Directory != binding.Directory {
		return Status{}, fmt.Errorf("SESSION_DIRECTORY_CHANGED")
	}
	snapshot, scope, scoped, err := process.PaneSnapshot(binding.PID)
	if err != nil {
		return Status{}, err
	}
	binding.Scope, binding.Processes = scope, scoped
	binding.ForeignProcesses = map[int]string{}
	descendants := process.Descendants(snapshot, binding.PID)
	for pid, token := range scoped {
		if descendants[pid] == "" {
			binding.ForeignProcesses[pid] = token
		}
	}
	if binding.Processes[binding.PID] == "" {
		return Status{}, fmt.Errorf("SESSION_PROCESS_OBSERVATION_UNAVAILABLE")
	}
	binding.ProviderID = state.Binding.ProviderID
	binding.ProviderHome, binding.ProviderHomeProof = state.Binding.ProviderHome, state.Binding.ProviderHomeProof
	binding.ProviderHomeExplicit = state.Binding.ProviderHomeExplicit
	guard, guarded := adapter.(ContinuationInputGuard)
	guarded = guarded && guard.RequiresContinuationInputReady(spec)
	var inputVersion *sessionbackend.InputVersion
	if spec.Executor == "mcode" {
		if !guarded {
			return Status{}, fmt.Errorf("SESSION_PROCESS_IDENTITY_CHANGED")
		}
		if binding.NativeProcess != "" {
			s.Runtime.Context = ctx
			inputVersion, err = s.executionInputVersion(binding)
			if err != nil {
				return Status{}, err
			}
		}
		if err := guard.CheckContinuationInput(s, state.Binding, binding); err != nil {
			return Status{}, err
		}
	}
	var workspace Workspace
	if state.Workspace != nil {
		workspace, err = s.recoveryWorkspace(ctx, *state.Workspace)
	} else {
		workspace, err = s.rememberWorkspace(Workspace{Directory: binding.Directory})
	}
	if err != nil {
		return Status{}, err
	}
	root, lease, claimErr := s.lockWorkspaceWriter(ctx, binding.Directory)
	if claimErr == nil {
		defer lease()
		claimErr = s.workspaceWriterReady(root)
		if claimErr != nil {
			if s.workspaceSessionRunning(ctx, root, claimErr) {
				return Status{}, fmt.Errorf("SESSION_WORKSPACE_OCCUPIED")
			}
			claimErr = s.workspaceWriterReady(root)
		}
	}
	if err = ctx.Err(); err != nil {
		return Status{}, err
	}
	rt := s.Runtime
	rt.Context = ctx
	if guarded {
		var releaseInput func()
		rt, releaseInput, err = rt.ExclusivePaneInput(binding.Name, binding.Pane)
		if err != nil {
			return Status{}, err
		}
		defer releaseInput()
		s.Runtime = rt
		if spec.Executor != "mcode" {
			if err := guard.CheckContinuationInput(s, state.Binding, binding); err != nil {
				return Status{}, err
			}
		}
	}
	if err = journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		return Status{}, err
	}
	receipt := Receipt{State: "submitting", Session: binding.ID, Workspace: &workspace, Binding: &binding, DeadlineMS: executionDeadline(spec.TimeoutSeconds)}
	if err = s.writeExecutionReceipt(dir, receipt); err != nil {
		return Status{}, err
	}
	if claimErr == nil {
		claimErr = recordWorkspaceWriter(root, spec.Key)
	}
	if claimErr != nil {
		if writeErr := journal.Write(filepath.Join(dir, "result.json"), workspaceClaimResult(claimErr)); writeErr != nil {
			return Status{}, writeErr
		}
		return s.Status(spec.Key)
	}
	previousState := state
	state.Binding, state.LaunchKey, state.State, state.Workspace = binding, spec.Key, "submitting", &workspace
	if err = journal.Write(path, state); err != nil {
		return Status{}, err
	}
	s.Runtime = rt
	if spec.Executor == "mcode" {
		if err := guard.CheckContinuationInput(s, previousState.Binding, binding); err != nil {
			return Status{}, rejectContinuation(dir, path, previousState, err)
		}
	}
	if err = s.submitExecutionPaneVersion(binding, record.SessionPrompt(dir, spec), true, inputVersion); err != nil {
		if errors.Is(err, sessionbackend.ErrInputChanged) {
			return Status{}, rejectContinuation(dir, path, previousState, errors.New("MCODE_DRAFT_PENDING"))
		}
		return Status{}, fmt.Errorf("SESSION_SUBMISSION_UNKNOWN")
	}
	// A hook can now advance the durable state; never overwrite it after sending.
	stateUnlock()
	stateUnlock = func() {}
	return s.Status(spec.Key)
}

func rejectContinuation(dir, path string, previous record.Lifecycle, reason error) error {
	started, confirmed := false, true
	result := Result{
		State: "failed", Summary: reason.Error(), ErrorCode: reason.Error(), ExitCode: -1,
		ExitCodeSource: "not_started", ExecutionStarted: &started, InputStopped: &confirmed,
		OutcomeKnown: &confirmed, FinishedMS: time.Now().UnixMilli(),
	}
	resultErr := journal.Write(filepath.Join(dir, "result.json"), result)
	stateErr := journal.Write(path, previous)
	return errors.Join(reason, resultErr, stateErr)
}

func (s Service) sessionExecutionStatus(key string, status Status) (Status, error) {
	binding, err := s.paneBinding(status.Binding.Name, false)
	if err != nil || binding.ResourceID() != status.Binding.ResourceID() {
		original := status.Receipt
		status.State, status.ObservationErrorCode = "unknown", "SESSION_BINDING_UNAVAILABLE"
		return s.missingSessionStatus(key, status, original)
	}
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return status, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return status, err
	}
	defer unlock()
	dir, _ := s.directory(key)
	var completed Result
	if resultErr := journal.Read(filepath.Join(dir, "result.json"), &completed); resultErr == nil {
		status.State, status.Result = completed.State, &completed
		return status, nil
	} else if !errors.Is(resultErr, os.ErrNotExist) {
		return status, resultErr
	}
	var state record.Lifecycle
	if journal.Read(path, &state) != nil {
		status.State, status.ObservationErrorCode = "unknown", "SESSION_LIFECYCLE_UNAVAILABLE"
		return status, nil
	}
	adapter, _ := residentTUIAdapter(state.Executor)
	if adapter != nil {
		if recovered, ok, problem := adapter.ReconcileStatus(s, key, status, &state, path); ok || problem != nil {
			return recovered, problem
		}
	}
	observer, hasObserver := adapter.(StatusObservationAdapter)
	if hasObserver {
		status.Progress, status.ReportedToolError, status.NativeToolActivity = observer.ReportProgress(key, state, binding, status, dir)
	}
	if state.LaunchKey != key || state.State != "busy" {
		status.State, status.ObservationErrorCode = "unknown", state.UnknownReason
		if status.ObservationErrorCode == "" {
			if hasObserver {
				status.ObservationErrorCode = observer.UnconfirmedSubmissionCode(state, binding, status)
			}
			if status.ObservationErrorCode == "" {
				status.ObservationErrorCode = "SESSION_LIFECYCLE_UNKNOWN"
			}
		}
		if state.LaunchKey != key {
			status.ObservationErrorCode = "SESSION_LAUNCH_MISMATCH"
		}
		return status, nil
	}
	status.State = "running"
	if _, err := os.Stat(filepath.Join(dir, "cancel.json")); err == nil {
		status.State = "cancelling"
	}
	now := time.Now()
	if status.State != "cancelling" && status.DeadlineMS != 0 && now.UnixMilli() >= status.DeadlineMS {
		status.State, status.ObservationErrorCode = "unknown", "EXECUTION_DEADLINE"
	}
	if status.State == "running" && hasObserver {
		status.NativeInteraction = observer.ObserveInteraction(s, state, binding, *status.Binding, now)
	}
	return status, nil
}

// HookConfiguration only prints configuration; it never rewrites the user's hooks.
func HookConfiguration(executable, executor string) (map[string]any, error) {
	adapter, ok := residentTUIAdapter(executor)
	if !ok {
		return nil, fmt.Errorf("SESSION_COMPLETION_ADAPTER_UNAVAILABLE")
	}
	return adapter.HookConfig(executable)
}

func DecodeSessionEvent(content []byte) (SessionEvent, error) {
	return ReadSessionEvent(bytes.NewReader(content))
}

// Prompt text and tool output are payloads; identity metadata keeps its smaller bound.
func ReadSessionEvent(input io.Reader) (SessionEvent, error) {
	var event SessionEvent
	bounded := &io.LimitedReader{R: input, N: (64 << 20) + 1}
	decoder := json.NewDecoder(bounded)
	if err := decoder.Decode(&event); err != nil {
		return SessionEvent{}, fmt.Errorf("INVALID_SESSION_EVENT")
	}
	if decoder.Decode(new(any)) != io.EOF || bounded.N == 0 {
		return SessionEvent{}, fmt.Errorf("INVALID_SESSION_EVENT")
	}
	metadataEvent := event
	if event.Hook == "UserPromptSubmit" {
		if len(event.Prompt) > 8<<20 {
			return SessionEvent{}, fmt.Errorf("INVALID_SESSION_EVENT")
		}
		metadataEvent.Prompt = ""
	}
	metadata, err := json.Marshal(metadataEvent)
	if err != nil || len(metadata) > 100000 {
		return SessionEvent{}, fmt.Errorf("INVALID_SESSION_EVENT")
	}
	return event, nil
}
