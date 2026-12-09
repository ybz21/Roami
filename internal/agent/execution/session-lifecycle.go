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

	"github.com/ybz21/Roami/internal/agent/execution/claude"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	execoutput "github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/agent/execution/structured"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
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
	if executor != "codex" && executor != "claude" {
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
	if state.State != "unknown" || state.UnknownReason == "" {
		state.UnknownReason = reason
	}
	state.State = "unknown"
}

func (s Service) applySessionEvent(executor string, binding SessionBinding, event SessionEvent) error {
	if executor == "claude" {
		if event.AgentID != "" && event.Hook != "SubagentStart" && event.Hook != "SubagentStop" {
			return nil
		}
		event.TurnID = event.PromptID
		if event.Hook == "PostToolUseFailure" {
			event.Hook = "PostToolUse"
		}
	}
	completed := executor == "codex" && event.Type == "agent-turn-complete"
	if completed {
		event.ProviderID, event.TurnID = event.ThreadID, event.NotificationTurn
	}
	if event.ProviderID == "" || len(event.ProviderID) > 300 {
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
	if executor == "codex" && state.Executor == "codex" && state.InitialLaunch && state.TurnID == "" && state.PromptHash == "" {
		// SessionStart can belong to an internal thread; only assigned input authenticates a root.
		if event.Hook != "UserPromptSubmit" {
			return nil
		}
		dir, _ := s.directory(state.LaunchKey)
		var spec Spec
		var receipt Receipt
		if journal.Read(filepath.Join(dir, "spec.json"), &spec) != nil || spec.Executor != "codex" || !spec.Persistent || (spec.SessionID != "" && spec.ResumeFrom == "") || spec.Key != state.LaunchKey || journal.Read(filepath.Join(dir, "receipt.json"), &receipt) != nil || receipt.Binding != nil || record.Hash(event.Prompt) != record.Hash(record.SessionPrompt(dir, spec)) || event.TurnID == "" {
			return nil
		}
		if state.Resuming {
			if spec.ResumeFrom == "" || state.Binding.ProviderID != spec.ResumeProvider || state.State != "submitting" {
				return nil
			}
		} else {
			state.Binding.ProviderID, state.State = "", "submitting"
		}
	}
	if event.Hook == "UserPromptSubmit" {
		if executor == "claude" && claude.ClaudeTaskNotification(state, event) {
			if state.ClaudeStop != nil {
				state.ClaudeStop = nil
				state.UpdatedMS = time.Now().UnixMilli()
				return journal.Write(path, state)
			}
			return nil
		}
		state.CompletedKey, state.EndedIdle = "", false
	}
	if state.Binding.ProviderID != "" && (state.Binding.ProviderID != event.ProviderID || state.Executor != executor) {
		if state.ProviderConflict == nil {
			state.ProviderConflict = &record.ProviderConflict{Executor: executor, ProviderID: event.ProviderID, TurnID: execoutput.Truncate(event.TurnID, 300), Hook: execoutput.Truncate(event.Hook, 100), Type: execoutput.Truncate(event.Type, 100)}
		}
		// Internal Codex threads inherit notify; their completion says nothing about this turn.
		if !completed || state.Executor != executor {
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
	state.Binding.ProviderID, state.Executor = event.ProviderID, executor
	state.UpdatedMS = time.Now().UnixMilli()
	claudeHandled, claudeCompleted := false, false
	if executor == "claude" {
		claudeHandled, claudeCompleted = claude.ObserveClaudeStop(&state, &event)
		completed = claudeCompleted
	}
	switch {
	case claudeHandled:
	case event.Hook == "SessionStart":
		// Compaction keeps the authenticated turn, but invalidates an earlier Stop candidate.
		if executor == "claude" && event.Source == "compact" && !state.InitialLaunch && (state.State == "busy" || state.State == "idle") && state.TurnID != "" && state.PromptHash != "" && (event.TurnID == "" || event.TurnID == state.TurnID) {
			break
		}
		if state.InitialLaunch {
			state.State = "submitting"
		} else {
			markSessionUnknown(&state, "SESSION_START_UNTRACKED")
		}
	case event.Hook == "UserPromptSubmit":
		promptHash := record.Hash(event.Prompt)
		if executor == "claude" {
			promptHash = claude.ClaudeInputHash(event.Prompt, state.PromptHash)
		}
		if state.State == "busy" && state.TurnID == event.TurnID && state.PromptHash == promptHash {
			return nil
		}
		if state.LaunchKey != "" {
			dir, _ := s.directory(state.LaunchKey)
			var spec Spec
			specError := journal.Read(filepath.Join(dir, "spec.json"), &spec)
			expected := record.Hash(record.SessionPrompt(dir, spec))
			if executor == "claude" {
				promptHash = claude.ClaudeInputHash(event.Prompt, expected)
			}
			if specError != nil || promptHash != expected || state.State != "submitting" {
				markSessionUnknown(&state, "SESSION_PROMPT_MISMATCH")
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
		inputMatches := claudeCompleted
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
				if _, cancelErr := os.Stat(filepath.Join(dir, "cancel.json")); cancelErr == nil {
					result.State, result.Summary = "cancelled", "Session task stopped after cancellation request"
				}
				if err = journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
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
	if executor == "codex" || executor == "claude" {
		meta := sessmeta.New(s.Runtime.HomeDir)
		meta.DataDir = s.Runtime.DataDir
		if row, ok := meta.Get(binding.Name); ok && row.AgentKind == executor {
			return meta.SetAgentSession(binding.Name, event.ProviderID)
		}
	}
	return nil
}

func (s Service) continueSession(ctx context.Context, spec Spec) (Status, error) {
	modelOverride := spec.Model != "" && ((spec.Executor != "claude" && !(spec.Executor == "codex" && spec.RestoreBinding)) || spec.ResumeFrom == "" || spec.ResumeProvider == "")
	if (spec.Executor != "codex" && spec.Executor != "claude" && !structured.Supports(spec.Executor)) || spec.Directory != "" || spec.ProjectID != "" || spec.WorkspaceID != "" || spec.Base != "" || spec.Remote != "" || modelOverride || spec.Permission != "" || strings.TrimSpace(spec.Prompt) == "" || !validExecutionTimeout(spec.TimeoutSeconds) {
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
	if journal.Read(path, &state) != nil || state.Executor != spec.Executor || state.Binding.ProviderID == "" {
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
		if normalized, _, ok := s.claude().ProvenClaudeModelIdle(state); ok {
			state = normalized
		}
		if err = s.preparedContinuation(spec, state); err != nil {
			return Status{}, err
		}
		if _, err = claude.ReconcileDirectClaudeCompletion(ctx, binding, &state, path); err != nil {
			return Status{}, err
		}
		if !process.Stopped(state.Binding) {
			return Status{}, fmt.Errorf("SESSION_NOT_IDLE")
		}
	}
	if structured.Supports(spec.Executor) && (!state.Structured || !process.Stopped(state.Binding)) {
		return Status{}, fmt.Errorf("SESSION_NOT_IDLE")
	}
	if err = s.codex().ReconcileDirectCompletion(binding, &state, path); err != nil {
		return Status{}, err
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
	if spec.Executor == "claude" && spec.PreparedFrom != "" {
		var releaseInput func()
		rt, releaseInput, err = rt.ExclusivePaneInput(binding.Name, binding.Pane)
		if err != nil {
			return Status{}, err
		}
		defer releaseInput()
		s.Runtime = rt
		screen, err := s.captureExecutionPane(binding, true, false)
		if err != nil || !claude.ClaudeContinuationInputReady(screen) {
			return Status{}, fmt.Errorf("SESSION_NOT_IDLE")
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
	state.Binding, state.LaunchKey, state.State, state.Workspace = binding, spec.Key, "submitting", &workspace
	if err = journal.Write(path, state); err != nil {
		return Status{}, err
	}
	if state.Structured {
		// The resident runner consumes this journal entry exactly once.
		lease()
		stateUnlock()
		stateUnlock = func() {}
		return s.Status(spec.Key)
	}
	s.Runtime = rt
	if err = s.submitExecutionPane(binding, record.SessionPrompt(dir, spec), true); err != nil {
		return Status{}, fmt.Errorf("SESSION_SUBMISSION_UNKNOWN")
	}
	// A hook can now advance the durable state; never overwrite it after sending.
	stateUnlock()
	stateUnlock = func() {}
	return s.Status(spec.Key)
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
	if recovered, ok, problem := s.codex().ReconcileCompletion(key, status, &state, path); ok || problem != nil {
		return recovered, problem
	}
	if recovered, ok, problem := s.claude().ReconcileClaudeRejection(key, status, &state, path); ok || problem != nil {
		return recovered, problem
	}
	if recovered, ok, problem := s.claude().ReconcileClaudeCompletion(key, status, &state, path, false); ok || problem != nil {
		return recovered, problem
	}
	if state.LaunchKey == key && state.Executor == "claude" && state.Binding.ProviderID == status.Binding.ProviderID && state.Binding.ResourceID() == binding.ResourceID() {
		status.Progress, status.ReportedToolError, status.NativeToolActivity = claude.ClaudeReport(state.Binding, state.TurnID, state.PromptHash, dir)
	}
	if state.LaunchKey != key || (state.State != "busy" && !(state.Structured && state.State == "submitting")) {
		status.State, status.ObservationErrorCode = "unknown", state.UnknownReason
		if status.ObservationErrorCode == "" {
			if state.Executor == "claude" && state.State == "submitting" && !state.Structured && !state.InitialLaunch &&
				state.Binding.ProviderID != "" &&
				state.Binding.ProviderID == status.Binding.ProviderID && state.Binding.PID == binding.PID &&
				state.Binding.ResourceID() == binding.ResourceID() && state.Binding.Directory == binding.Directory {
				status.ObservationErrorCode = "SESSION_SUBMISSION_UNCONFIRMED"
			} else {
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
	if status.State == "running" {
		status.NativeInteraction = s.claude().NativeInteractionFor(state, binding, *status.Binding, now)
	}
	return status, nil
}

// HookConfiguration only prints configuration; it never rewrites the user's hooks.
func HookConfiguration(executable, executor string) (map[string]any, error) {
	return agentlifecycle.HookConfiguration(executable, executor)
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
