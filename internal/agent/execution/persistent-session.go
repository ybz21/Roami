package agentexecution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/process"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/application"
	"github.com/ybz21/Roami/internal/cli/spawn"
	"github.com/ybz21/Roami/internal/gitcontext"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

func (s Service) runPersistent(ctx context.Context, dir string, spec Spec) error {
	var receipt Receipt
	if err := journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
		return err
	}
	if receipt.Workspace == nil || receipt.Session == "" {
		return fmt.Errorf("SESSION_WORKSPACE_REQUIRED")
	}
	binding, err := s.paneBinding(receipt.Session, false)
	if err != nil {
		return s.failPersistent(dir, err)
	}
	ac := spawn.DefaultAgentConfig(receipt.Workspace.Directory)
	ac.Kind, ac.Interactive, ac.Model, ac.Permission = spec.Executor, true, spec.Model, spec.Permission
	var recoveryModel string
	routeSpec := spec
	if spec.ResumeFrom != "" {
		source, problem := s.recheckProviderRecovery(ctx, dir, spec)
		if problem != nil {
			return s.failPersistent(dir, problem)
		}
		routeSpec = recoveryRoutes(spec, source)
		ac.Model, ac.Permission = source.Lifecycle.Model, source.Lifecycle.Permission
		ac.SessionUUID = spec.ResumeProvider
		binding.ProviderID = spec.ResumeProvider
		binding.ProviderHome, binding.ProviderHomeProof = source.Receipt.Binding.ProviderHome, source.Receipt.Binding.ProviderHomeProof
		binding.ProviderHomeExplicit = source.Receipt.Binding.ProviderHomeExplicit
		// Run is a dedicated process that becomes this provider; retain its original profile.
		if err := restoreProviderHome(spec.Executor, binding); err != nil {
			return s.failPersistent(dir, err)
		}
		if spec.Executor == "claude" && routeSpec.Model != "" && routeSpec.ClassifierModel == "" {
			routes, err := s.claude().RecoveryModel(ctx, spec.Model, binding)
			if err != nil {
				return s.failPersistent(dir, err)
			}
			recoveryModel, ac.ClaudeCompactWindows = routes.Primary, routes.CompactWindows
			ac.ClaudeGatewayURL = routes.GatewayURL
			ac.Model = spec.Model
		}
	}
	if spec.ClassifierModel != "" {
		profile := binding
		if spec.ResumeFrom == "" {
			profile.ProviderHome = providerHome("claude")
		}
		routes, err := s.claude().LaunchRoutes(ctx, routeSpec, profile)
		if err != nil {
			return s.failPersistent(dir, err)
		}
		recoveryModel, ac.ClaudeClassifierModel = routes.Primary, routes.Classifier
		ac.ClaudeCompactWindows = routes.CompactWindows
		ac.ClaudeGatewayURL = routes.GatewayURL
		ac.Model = spec.Model
	}
	ac, err = ac.PrepareInteractive(s.Runtime)
	if err != nil {
		return s.failPersistent(dir, err)
	}
	if spec.ResumeFrom != "" && !ac.HasLifecycleHooks() {
		return s.failPersistent(dir, fmt.Errorf("SESSION_RECOVERY_HOOKS_UNAVAILABLE"))
	}
	lease, err := s.claimWorkspace(ctx, binding.Directory, spec.Key)
	if err != nil {
		return s.failWorkspaceClaim(dir, err)
	}
	defer lease()
	snapshot, scope, processes, err := process.PaneSnapshot(binding.PID)
	if err != nil {
		return s.failPersistent(dir, err)
	}
	parent := snapshot[binding.PID].Parent
	// An inherited scope also contains the terminal host, so it cannot prove pane isolation.
	if processes[binding.PID] == "" || binding.NativeProcess != "" &&
		(parent <= 1 || processes[parent] != "" || !strings.HasPrefix(filepath.Base(scope), "roami-native-pane-")) {
		return s.failPersistent(dir, fmt.Errorf("SESSION_PROCESS_OBSERVATION_UNAVAILABLE"))
	}
	binding.Scope, binding.Processes = scope, processes
	path, err := s.lifecycleFile(binding)
	if err != nil {
		return err
	}
	state := record.Lifecycle{Binding: binding, Executor: spec.Executor, Model: ac.Model, ClassifierModel: spec.ClassifierModel, Permission: ac.Permission, Workspace: receipt.Workspace, State: "submitting", LaunchKey: spec.Key, InitialLaunch: true, Tools: map[string]bool{}, UpdatedMS: time.Now().UnixMilli()}
	state.Resuming = spec.ResumeFrom != ""
	if err = journal.Write(path, state); err != nil {
		return err
	}
	promptFile := filepath.Join(dir, "prompt.txt")
	if err = os.WriteFile(promptFile, []byte(record.SessionPrompt(dir, spec)), 0600); err != nil {
		return err
	}
	spawn.RecordAgentSession(s.Runtime, receipt.Session, ac)
	lease()
	// The TUI owns the pane and remains alive after each completion callback.
	if recoveryModel != "" {
		ac.Model = recoveryModel
	} else {
		ac.Model = s.nativeModelID(ctx, spec.Executor, ac.Model)
	}
	command := ac.InteractiveFromPromptFile(promptFile)
	if state.Resuming {
		command = ac.ResumeInteractiveFromPromptFile(spec.ResumeProvider, promptFile)
	}
	if err = syscall.Exec("/bin/sh", []string{"sh", "-c", command}, gitcontext.ForDirectory(os.Environ())); err != nil {
		return s.failPersistent(dir, err)
	}
	return nil
}

func (s Service) failPersistent(dir string, err error) error {
	started, stopped := false, true
	if problem := journal.Write(filepath.Join(dir, "result.json"), Result{State: "failed", Summary: err.Error(), ExitCode: -1, ExecutionStarted: &started, ExitCodeSource: "not_started", InputStopped: &stopped, OutcomeKnown: &stopped, FinishedMS: time.Now().UnixMilli()}); problem != nil {
		return problem
	}
	return err
}

func (s Service) bindInitialSession(dir string, state *record.Lifecycle, binding SessionBinding, provider string) error {
	if state.Resuming && (state.Binding.ProviderID == "" || provider != state.Binding.ProviderID) {
		return fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	binding.ProviderHome = providerHome(state.Executor)
	binding.ProviderHomeProof = sessionDirectoryProof(binding.ProviderHome)
	explicit := os.Getenv(providerHomeKey(state.Executor)) != ""
	binding.ProviderHomeExplicit = &explicit
	if state.Resuming && (binding.ProviderHome == "" || binding.ProviderHome != state.Binding.ProviderHome || binding.ProviderHomeProof != state.Binding.ProviderHomeProof) {
		return fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	snapshot, scope, scoped, err := process.PaneSnapshot(binding.PID)
	if err != nil {
		return err
	}
	if (state.Executor == "codex" || state.Resuming) && (state.Binding.ResourceID() != binding.ResourceID() || state.Binding.PID != binding.PID || state.Binding.Directory != binding.Directory || state.Binding.Scope != "" && state.Binding.Scope != scope || state.Binding.Processes[binding.PID] != "" && state.Binding.Processes[binding.PID] != snapshot[binding.PID].Token) {
		return fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	binding.Scope, binding.Processes, binding.ProviderID = scope, scoped, provider
	binding.ForeignProcesses = map[int]string{}
	descendants := process.Descendants(snapshot, binding.PID)
	for pid, token := range scoped {
		if descendants[pid] == "" {
			binding.ForeignProcesses[pid] = token
		}
	}
	var receipt Receipt
	if err = journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
		return err
	}
	if receipt.Session != binding.ID || receipt.Workspace == nil || receipt.Workspace.Directory != binding.Directory {
		return fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	receipt.Binding, receipt.State = &binding, "running"
	receipt.ClassifierModel = state.ClassifierModel
	if state.Resuming {
		receipt.ConfiguredModel = state.Model
	}
	if err = s.writeExecutionReceipt(dir, receipt); err != nil {
		return err
	}
	state.Binding, state.InitialLaunch = binding, false
	return nil
}

// CloseSession is an explicit, identity-bound user action; completion never calls it.
func (s Service) CloseSession(ctx context.Context, key string) (Status, error) {
	dir, err := s.directory(key)
	if err != nil {
		return Status{}, err
	}
	var receipt Receipt
	if err = journal.Read(filepath.Join(dir, "receipt.json"), &receipt); err != nil {
		return Status{}, err
	}
	closedPath := filepath.Join(dir, "closed.json")
	if closed, err := readSessionClosure(closedPath); !errors.Is(err, os.ErrNotExist) {
		return closed, err
	}
	if receipt.Binding == nil {
		return Status{}, fmt.Errorf("SESSION_LIFECYCLE_UNAVAILABLE")
	}
	path, err := s.lifecycleFile(*receipt.Binding)
	if err != nil {
		return Status{}, err
	}
	unlock, err := journal.Lock(filepath.Join(filepath.Dir(path), "state.lock"))
	if err != nil {
		return Status{}, err
	}
	defer unlock()
	if closed, err := readSessionClosure(closedPath); !errors.Is(err, os.ErrNotExist) {
		return closed, err
	}
	var state record.Lifecycle
	if journal.Read(path, &state) != nil || state.Binding.ResourceID() != receipt.Binding.ResourceID() ||
		state.Binding.PID != receipt.Binding.PID || state.Binding.Directory != receipt.Binding.Directory ||
		state.Binding.ProviderID != receipt.Binding.ProviderID || state.Binding.HostProof != receipt.Binding.HostProof {
		return Status{}, fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	binding, err := s.observePaneBinding(receipt.Session, false, state.Binding.Directory)
	missing := err != nil
	if missing {
		if err.Error() != "SESSION_TARGET_NOT_FOUND" {
			if resolveErr := s.resolveExecutionSession(receipt.Session); resolveErr == nil || resolveErr.Error() != "SESSION_TARGET_NOT_FOUND" {
				return Status{}, err
			}
		}
	} else if binding.ResourceID() != state.Binding.ResourceID() || binding.PID != state.Binding.PID ||
		binding.Directory != state.Binding.Directory || binding.HostProof == "" || binding.HostProof != state.Binding.HostProof {
		// Explicit closure also applies to a pane whose workspace inode was replaced.
		return Status{}, fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	idle := state.State == "idle" && state.UnknownReason == "" && (missing || !state.EndedIdle)
	if missing && state.State == "unknown" && state.EndedIdle && state.UnknownReason == "SESSION_INTERRUPTED" {
		idle = true
	}
	if !idle || state.LaunchKey != "" || len(state.Tools) != 0 || state.ProviderConflict != nil || state.ModelSelection != nil {
		return Status{}, fmt.Errorf("SESSION_NOT_IDLE")
	}
	completedKey := state.CompletedKey
	completedDir, err := s.directory(completedKey)
	var result Result
	if err != nil || journal.Read(filepath.Join(completedDir, "result.json"), &result) != nil ||
		(result.State != "succeeded" && result.State != "failed" && result.State != "cancelled") ||
		result.InputStopped == nil || !*result.InputStopped || result.OutcomeKnown == nil || !*result.OutcomeKnown {
		return Status{}, fmt.Errorf("SESSION_PREPARATION_UNCONFIRMED")
	}
	if missing && !providerStopped(state.Binding) || !missing && !process.Stopped(state.Binding) {
		return Status{}, fmt.Errorf("SESSION_NOT_IDLE")
	}
	closedDir := filepath.Join(s.Runtime.DataDir, "agents", "closed-sessions")
	if err = os.MkdirAll(closedDir, 0700); err != nil {
		return Status{}, err
	}
	if !missing {
		if binding.NativeProcess != "" {
			err = s.closeNativeExecution(ctx, binding)
		} else {
			meta := sessmeta.New(s.Runtime.HomeDir)
			meta.DataDir = s.Runtime.DataDir
			err = application.NewSessions(s.Runtime, meta, nil).Kill(ctx, binding.ID, false)
		}
		if err != nil {
			return Status{}, err
		}
	}
	closed := Status{Receipt: receipt, SessionClosed: true, ClosedCompletedKey: completedKey}
	closed.State = "closed"
	if err = journal.Write(filepath.Join(closedDir, state.Binding.ResourceID()+".json"), closed); err != nil {
		return Status{}, err
	}
	if err = journal.Write(closedPath, closed); err != nil {
		return Status{}, err
	}
	return closed, nil
}

func readSessionClosure(path string) (Status, error) {
	var closed Status
	if err := journal.Read(path, &closed); err != nil {
		return Status{}, err
	}
	if closed.State != "closed" {
		return Status{}, fmt.Errorf("SESSION_LIFECYCLE_UNAVAILABLE")
	}
	closed.SessionClosed = true
	return closed, nil
}
