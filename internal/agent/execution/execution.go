// Package agentexecution runs registry-backed coding tasks in observable terminal sessions.
package agentexecution

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	execoutput "github.com/ybz21/Roami/internal/agent/execution/output"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/agent/execution/structured"
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/procctl"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionipc "github.com/ybz21/Roami/internal/session/ipc"
	runtime "github.com/ybz21/Roami/internal/terminal/tmux"
)

type Service struct {
	Terminal   *sessionipc.Manager
	Runtime    runtime.Runtime
	Executable string
}

func (s Service) directory(key string) (string, error) {
	if key == "" || len(key) > 300 {
		return "", fmt.Errorf("INVALID_LAUNCH_KEY")
	}
	hash := sha256.Sum256([]byte(key))
	return filepath.Join(s.executionsRoot(), hex.EncodeToString(hash[:])), nil
}

// Launch journals intent before starting tmux. An uncertain launch is reconciled, never replayed.
func (s Service) Launch(ctx context.Context, spec Spec) (Status, error) {
	if spec.Executor == "mcode" && !spec.Persistent {
		return Status{}, fmt.Errorf("MCODE_RESIDENT_TUI_REQUIRED")
	}
	if err := validateResidentLaunch(spec); err != nil {
		return Status{}, err
	}
	if spec.PromptFormat != "" && spec.PromptFormat != "markdown" && spec.PromptFormat != "markdown-session" {
		return Status{}, fmt.Errorf("INVALID_EXECUTION_SPEC")
	}
	if spec.ShortExecutionLabel && spec.PromptFormat != "markdown-session" {
		return Status{}, fmt.Errorf("INVALID_EXECUTION_SPEC")
	}
	if spec.SessionID != "" {
		if !spec.RestoreBinding {
			return s.continueSession(ctx, spec)
		}
		if spec.ResumeFrom == "" || spec.ResumeProvider == "" || spec.Model == "" || spec.AllowMetered || spec.PreparedFrom != "" {
			return Status{}, fmt.Errorf("INVALID_SESSION_EXECUTION_SPEC")
		}
		current, adopted, err := s.automaticRecoverySpec(spec)
		if err != nil {
			return Status{}, err
		}
		if adopted != nil {
			return *adopted, nil
		}
		status, err := s.continueSession(ctx, current)
		status.RecoveryLaunchKey, status.RecoverySourceKey = current.Key, current.ResumeFrom
		return status, err
	}
	if spec.ResumeFrom != "" || spec.ResumeProvider != "" || spec.PreparedFrom != "" || spec.RestoreBinding {
		return Status{}, fmt.Errorf("INVALID_SESSION_EXECUTION_SPEC")
	}
	dir, err := s.directory(spec.Key)
	if err != nil {
		return Status{}, err
	}
	a := agent.Get(spec.Executor)
	if a == nil || a.Kind() != spec.Executor {
		return Status{}, fmt.Errorf("INVALID_EXECUTOR")
	}
	descriptor := agent.Describe(a)
	if !descriptor.Managed {
		return Status{}, fmt.Errorf("EXECUTOR_AUTH_REQUIRED")
	}
	if spec.Persistent && (!descriptor.Interactive || !supportsResidentTUI(spec.Executor)) {
		return Status{}, fmt.Errorf("EXECUTOR_PERSISTENCE_UNSUPPORTED")
	}
	invalidTarget := (spec.ProjectID == "" && !filepath.IsAbs(spec.Directory)) ||
		(spec.ProjectID != "" && spec.Directory != "") ||
		(spec.ProjectID == "" && (spec.Base != "" || spec.Remote != "" || spec.WorkspaceID != "")) ||
		(spec.WorkspaceID != "" && (spec.Base != "" || spec.Remote != ""))
	if invalidTarget || strings.TrimSpace(spec.Prompt) == "" || !validExecutionTimeout(spec.TimeoutSeconds) {
		return Status{}, fmt.Errorf("INVALID_EXECUTION_SPEC")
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
		if previous != spec {
			return Status{}, fmt.Errorf("LAUNCH_KEY_CONFLICT")
		}
		return s.Status(spec.Key)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Status{}, err
	}
	if _, err = agent.ResolveBinary(spec.Executor); err != nil {
		return Status{}, err
	}
	if err = ctx.Err(); err != nil {
		return Status{}, err
	}
	if err = journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
		return Status{}, err
	}
	receipt := Receipt{State: "preparing", DeadlineMS: executionDeadline(spec.TimeoutSeconds)}
	if err = s.writeExecutionReceipt(dir, receipt); err != nil {
		return Status{}, err
	}
	hash := filepath.Base(dir)
	prepareCtx, cancel := process.Context(ctx, receipt.DeadlineMS)
	workspace, prepErr := s.prepareWorkspace(prepareCtx, spec, hash)
	cancel()
	if prepErr != nil {
		result := Result{State: "failed", Summary: preparationCode(prepErr), ExitCode: -1, FinishedMS: time.Now().UnixMilli()}
		if err = journal.Write(filepath.Join(dir, "result.json"), result); err != nil {
			return Status{}, err
		}
		return s.Status(spec.Key)
	}
	receipt.Workspace = &workspace
	receipt.State = "starting"
	if err = s.writeExecutionReceipt(dir, receipt); err != nil {
		return Status{}, err
	}
	return s.startExecutionSession(ctx, dir, spec, receipt)
}

func (s Service) startExecutionSession(ctx context.Context, dir string, spec Spec, receipt Receipt) (Status, error) {
	if s.Terminal == nil {
		return Status{}, fmt.Errorf("NATIVE_TERMINAL_UNAVAILABLE")
	}
	return s.startNativeExecution(ctx, dir, spec, receipt)
}

func executionTitle(spec Spec) string {
	if title := strings.Join(strings.Fields(spec.Title), " "); title != "" {
		return execoutput.Truncate(title, 80)
	}
	if spec.ResumeFrom != "" || spec.RestoreBinding || strings.HasPrefix(spec.Key, "native-restore:") {
		return "swarm.session.restore"
	}
	if strings.HasPrefix(spec.Key, "native-rebuild:") {
		return "swarm.session.rebuild"
	}
	return executionPromptTitle(spec.Prompt)
}

func executionPromptTitle(prompt string) string {
	trimmed := strings.TrimSpace(prompt)
	if trimmed == "" {
		return "execution.session.managed"
	}
	flat := strings.Join(strings.Fields(trimmed), " ")
	lower := strings.ToLower(flat)
	switch {
	case strings.Contains(lower, "restore this conversation") && strings.Contains(lower, "readiness"):
		return "swarm.session.restore"
	case strings.Contains(lower, "replacement persistent session") && strings.Contains(lower, "readiness"):
		return "swarm.session.rebuild"
	case strings.Contains(lower, "confirm readiness with ready"),
		strings.Contains(lower, "reply with exactly roami_ready"),
		strings.Contains(lower, "replying with roami_ready"),
		strings.Contains(lower, "reply with ready"),
		strings.Contains(lower, "replying with ready"):
		return "swarm.session.prepare"
	case strings.HasPrefix(lower, "continue the bound conversation."),
		strings.HasPrefix(lower, "roami delegated task ["),
		strings.HasPrefix(trimmed, "{"):
		return "execution.session.managed"
	}
	for _, line := range strings.Split(trimmed, "\n") {
		candidate := strings.TrimSpace(line)
		if candidate == "" {
			continue
		}
		lowerLine := strings.ToLower(candidate)
		if candidate == "# 任务：" || candidate == "# 任务:" || lowerLine == "# task:" {
			continue
		}
		for _, prefix := range []string{"# 任务：", "# 任务:", "# Task:", "# task:"} {
			if strings.HasPrefix(candidate, prefix) {
				candidate = strings.TrimSpace(strings.TrimPrefix(candidate, prefix))
				break
			}
		}
		if candidate != "" {
			return execoutput.Truncate(strings.Join(strings.Fields(candidate), " "), 80)
		}
	}
	return execoutput.Truncate(flat, 80)
}

func (s Service) Status(key string) (status Status, err error) {
	// A controller identity is not a confirmed native conversation binding.
	defer func() {
		if status.Binding != nil && status.Binding.ProviderID == "" {
			status.Binding = nil
		}
	}()
	dir, err := s.directory(key)
	if err != nil {
		return Status{}, err
	}
	if err = journal.Read(filepath.Join(dir, "receipt.json"), &status.Receipt); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			if _, specErr := os.Stat(filepath.Join(dir, "spec.json")); errors.Is(specErr, os.ErrNotExist) {
				return Status{Receipt: Receipt{State: "not_started"}}, nil
			}
			return Status{Receipt: Receipt{State: "unknown"}}, nil
		}
		return status, err
	}
	var spec Spec
	if journal.Read(filepath.Join(dir, "spec.json"), &spec) == nil && spec.Key == key {
		allowMetered := spec.AllowMetered
		status.SpecAllowMetered = &allowMetered
		if !spec.RestoreBinding {
			status.SpecPermission = &spec.Permission
		}
		if status.Binding != nil {
			if path, lerr := s.lifecycleFile(*status.Binding); lerr == nil {
				var state record.Lifecycle
				if journal.Read(path, &state) == nil {
					allowMetered = state.EffectiveAllowMetered(spec.AllowMetered)
					if spec.RestoreBinding {
						perm := state.Permission
						status.SpecPermission = &perm
					}
				}
			}
		}
	}
	var result Result
	if err = journal.Read(filepath.Join(dir, "result.json"), &result); err == nil {
		status.State = result.State
		status.Result = &result
		var closed Status
		if err := journal.Read(filepath.Join(dir, "closed.json"), &closed); err == nil && closed.State == "closed" {
			status.SessionClosed = true
			status.ClosedCompletedKey = closed.ClosedCompletedKey
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return status, err
		}
		return status, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return status, err
	}
	if status.Binding != nil {
		return s.sessionExecutionStatus(key, status)
	}
	if adapter, ok := s.adapterForKey(key); ok {
		if initial, ok := adapter.(InitialLaunchController); ok {
			if recovered, handled, problem := initial.ReconcileInitial(s, key, status); handled || problem != nil {
				return recovered, problem
			}
		}
	}
	if strings.HasPrefix(status.Session, executionSessionPrefix) {
		router, ctx, cancel, err := s.nativeTerminal()
		defer cancel()
		if err != nil {
			return status, fmt.Errorf("EXECUTION_OBSERVATION_FAILED: %w", err)
		}
		native, err := router.Observe(ctx, status.Session)
		if err != nil && !errors.Is(err, sessionbackend.ErrSessionNotFound) {
			return status, fmt.Errorf("EXECUTION_OBSERVATION_FAILED: %w", err)
		}
		if native.Status == sessionbackend.StatusAlive && executionLaunchMarker(SessionBinding{PID: native.PID, Pane: native.ActivePaneID}, filepath.Base(dir)) {
			status.State = "running"
		} else if journal.Read(filepath.Join(dir, "result.json"), &result) == nil {
			status.State, status.Result = result.State, &result
		} else {
			status.State = "unknown"
		}
		return status, nil
	}
	if s.Runtime.TmuxBin == "" && s.Terminal != nil {
		status.State = "unknown"
		return status, nil
	}
	// Query success matters: a transport failure is not proof that an agent stopped.
	out, err := s.Runtime.TmuxOutput("list-sessions", "-F", "#{session_name}\t#{ROAMI_AGENT_LAUNCH}")
	if err != nil {
		// The runner can persist its result and exit during observation.
		if resultErr := journal.Read(filepath.Join(dir, "result.json"), &result); resultErr == nil {
			status.State, status.Result = result.State, &result
			return status, nil
		} else if !errors.Is(resultErr, os.ErrNotExist) {
			return status, resultErr
		}
		if !runtime.NoServer(out) {
			return status, fmt.Errorf("EXECUTION_OBSERVATION_FAILED: %w", err)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		name, hash, ok := strings.Cut(line, "\t")
		if ok && hash == filepath.Base(dir) {
			status.Session = name
			status.State = "running"
			return status, nil
		}
	}
	status.State = "unknown"
	return status, nil
}

// Cancel asks only this execution's runner to stop; it never kills a reused session.
func (s Service) Cancel(key string) (Status, error) {
	status, err := s.Status(key)
	if err != nil || status.Result != nil {
		return status, err
	}
	if status.Binding != nil {
		return s.cancelSession(key, status)
	}
	if status.State != "running" {
		return status, fmt.Errorf("EXECUTION_STATE_UNKNOWN")
	}
	if adapter, ok := s.adapterForKey(key); ok {
		if initial, ok := adapter.(InitialLaunchController); ok {
			if cancelled, handled, problem := initial.CancelInitial(s, key, status); handled || problem != nil {
				return cancelled, problem
			}
		}
	}
	dir, _ := s.directory(key)
	if err = journal.Write(filepath.Join(dir, "cancel.json"), map[string]bool{"cancel": true}); err != nil {
		return status, err
	}
	status.State = "cancelling"
	return status, nil
}

// Run is re-executed inside the terminal and writes a durable terminal result before exiting.
func (s Service) Run(ctx context.Context, key string, stdout, stderr io.Writer) error {
	dir, err := s.directory(key)
	if err != nil {
		return err
	}
	// Wait for the creator to finish the session identity and metadata receipt.
	launchUnlock, err := journal.Lock(filepath.Join(dir, "launch.lock"))
	if err != nil {
		return err
	}
	launchUnlock()
	unlock, err := journal.Lock(filepath.Join(dir, "run.lock"))
	if err != nil {
		return err
	}
	defer unlock()
	var prior Result
	if err = journal.Read(filepath.Join(dir, "result.json"), &prior); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A second runner must not repeat writes after the first runner crashed.
	marker, err := os.OpenFile(filepath.Join(dir, "started"), os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("EXECUTION_ALREADY_STARTED: %w", err)
	}
	if err = marker.Sync(); err != nil {
		marker.Close()
		return err
	}
	marker.Close()
	var spec Spec
	if err = journal.Read(filepath.Join(dir, "spec.json"), &spec); err != nil {
		return err
	}
	if spec.SessionID != "" && spec.ResumeFrom == "" {
		return fmt.Errorf("SESSION_RUNNER_UNSUPPORTED")
	}
	if spec.Persistent {
		return s.runPersistent(ctx, dir, spec)
	}
	if structured.Supports(spec.Executor) {
		return s.runStructuredOnce(ctx, dir, spec, stdout, stderr)
	}
	if spec.PromptFormat == "markdown-session" {
		spec.Prompt = record.SessionPrompt(dir, spec)
	}
	a := agent.Get(spec.Executor)
	if a == nil {
		return fmt.Errorf("INVALID_EXECUTOR")
	}
	args := a.OneShotArgs(agent.StartOpts{Model: s.nativeModelID(ctx, spec.Executor, spec.Model), Permission: spec.Permission, MaxTurns: ""})
	if promptArg, ok := a.(interface{ OneShotPromptArg() bool }); ok && promptArg.OneShotPromptArg() {
		args = append(args, spec.Prompt)
	}
	var receipt Receipt
	if err = journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
		return err
	}
	directory := spec.Directory
	if receipt.Workspace != nil {
		directory = receipt.Workspace.Directory
	}
	if spec.ProjectID != "" && (receipt.Workspace == nil || receipt.Workspace.ProjectID == "") {
		return fmt.Errorf("PROJECT_WORKSPACE_NOT_PREPARED")
	}
	workspaceUnlock, err := s.claimWorkspace(ctx, directory, key)
	if err != nil {
		return journal.Write(filepath.Join(dir, "result.json"), workspaceClaimResult(err))
	}
	defer workspaceUnlock()
	deadline := receipt.DeadlineMS
	if deadline == 0 {
		deadline = executionDeadline(spec.TimeoutSeconds)
	}
	runCtx, cancel := process.Context(ctx, deadline)
	defer cancel()
	cmd := exec.CommandContext(runCtx, a.Bin(), args...)
	cmd.Dir = directory
	cmd.Env = gitcontext.ForDirectory(os.Environ())
	cmd.Stdin = strings.NewReader(spec.Prompt)
	procctl.SetProcessGroup(cmd)
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return procctl.KillGroupErr(cmd.Process.Pid, true)
	}
	cmd.WaitDelay = 2 * time.Second
	output, diagnostics := &execoutput.Tail{Limit: 32000}, &execoutput.Tail{Limit: 8000}
	cmd.Stdout = io.MultiWriter(stdout, output)
	cmd.Stderr = io.MultiWriter(stderr, diagnostics)
	done := make(chan struct{})
	go func() {
		timer := time.NewTicker(100 * time.Millisecond)
		defer timer.Stop()
		for {
			select {
			case <-done:
				return
			case <-runCtx.Done():
				return
			case <-timer.C:
				if _, e := os.Stat(filepath.Join(dir, "cancel.json")); e == nil {
					cancel()
					return
				}
			}
		}
	}()
	err = cmd.Run()
	close(done)
	// Descendants may survive their original wrapper even after a clean exit.
	if cmd.Process != nil {
		procctl.SignalGroup(cmd.Process.Pid, true)
	}
	result := Result{State: "succeeded", Summary: output.String(), Stderr: diagnostics.String(), ExitCode: 0, FinishedMS: time.Now().UnixMilli()}
	if err != nil {
		result.State = "failed"
		result.ExitCode = -1
		if exit, ok := err.(*exec.ExitError); ok {
			result.ExitCode = exit.ExitCode()
		}
		if result.Summary == "" {
			result.Summary = "EXECUTION_FAILED"
		}
	}
	if runCtx.Err() != nil {
		result.State = "failed"
		result.Output = output.String()
		result.Summary = process.InterruptionCode(runCtx)
		if _, e := os.Stat(filepath.Join(dir, "cancel.json")); e == nil {
			result.State = "cancelled"
			result.Summary = "Execution cancelled"
		}
	}
	return journal.Write(filepath.Join(dir, "result.json"), result)
}

func quote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// Zero denotes no task-wide deadline; cancellation remains owned by the caller.
func validExecutionTimeout(seconds int) bool {
	return seconds >= 0 && int64(seconds) <= math.MaxInt64/int64(time.Second)
}

func executionDeadline(seconds int) int64 {
	if seconds == 0 {
		return 0
	}
	return time.Now().Add(time.Duration(seconds) * time.Second).UnixMilli()
}
