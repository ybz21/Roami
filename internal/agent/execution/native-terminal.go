package agentexecution

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/project"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/ipc"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/worktree"
)

const executionSessionPrefix = "exec-"

func nativeExecutionSession(dir string) string {
	return executionSessionPrefix + filepath.Base(dir)[:24]
}

func (s Service) nativeTerminal() (sessionbackend.SessionBackend, context.Context, context.CancelFunc, error) {
	ctx := s.Runtime.Context
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	if s.Backend != nil {
		return s.Backend, ctx, cancel, nil
	}
	if s.Terminal == nil {
		return nil, ctx, cancel, fmt.Errorf("NATIVE_TERMINAL_UNAVAILABLE")
	}
	router, err := s.Terminal.ExistingRouter(ctx)
	return router, ctx, cancel, err
}

func (s Service) startNativeExecution(ctx context.Context, dir string, spec Spec, receipt Receipt) (Status, error) {
	workspace := *receipt.Workspace
	rt := s.Runtime
	rt.Context = ctx
	release, err := rt.WorkspaceLease(workspace.Directory)
	if err != nil {
		return Status{}, err
	}
	defer release()
	projectID := s.nativeExecutionProject(ctx, workspace)
	receipt.Session = nativeExecutionSession(dir)
	if err := s.writeExecutionReceipt(dir, receipt); err != nil {
		return Status{}, err
	}
	var backend sessionbackend.SessionBackend
	if s.Backend != nil {
		backend = s.Backend
	} else {
		if s.Terminal == nil {
			return Status{}, fmt.Errorf("NATIVE_TERMINAL_UNAVAILABLE")
		}
		backend, err = s.Terminal.Router(ctx)
		if err != nil {
			return Status{}, err
		}
	}
	env := append([]string{}, s.Runtime.EnvPairs()...)
	env = append(env, "ROAMI_HOME="+s.Runtime.HomeDir, "ROAMI_DATA="+s.Runtime.DataDir,
		"PATH="+os.Getenv("PATH"), "ROAMI_AGENT_LAUNCH="+filepath.Base(dir))
	ref, err := backend.Create(ctx, sessionbackend.CreateSpec{
		SessionID: receipt.Session, OperationID: "agent-execution:" + filepath.Base(dir),
		Label: executionTitle(spec), Dir: workspace.Directory, Exe: s.Executable,
		Args: []string{"agent", "execution", "run", "--key", spec.Key}, Env: env,
	})
	if err != nil {
		return Status{}, fmt.Errorf("EXECUTION_LAUNCH_UNCERTAIN: %w", err)
	}
	meta := sessmeta.New(s.Runtime.HomeDir)
	meta.DataDir = s.Runtime.DataDir
	if err := meta.Put(sessmeta.Row{Session: ref.SessionID, Label: executionTitle(spec), InitialCwd: workspace.Directory, Home: workspace.Directory,
		CreatedBy: "agent-execution", ProjectID: projectID, Backend: "native", HostInstanceID: ref.HostInstanceID}); err != nil {
		_ = backend.Close(ctx, ref.SessionID)
		return Status{}, err
	}
	if err := meta.SetAgentKind(ref.SessionID, spec.Executor); err != nil {
		_ = backend.Close(ctx, ref.SessionID)
		return Status{}, err
	}
	if spec.ResumeFrom != "" {
		_ = meta.SetRestoredFrom(ref.SessionID, spec.SessionID)
	}
	if workspace.ProjectID != "" {
		s.bindWorkspace(ctx, ref.SessionID, workspace)
	}
	receipt.State = "launched"
	if err := s.writeExecutionReceipt(dir, receipt); err != nil {
		return Status{}, err
	}
	return s.Status(spec.Key)
}

func (s Service) nativeExecutionProject(ctx context.Context, workspace Workspace) string {
	if workspace.ProjectID != "" {
		return workspace.ProjectID
	}
	db, err := s.platform(ctx)
	if err != nil {
		return ""
	}
	repo, _ := worktree.New(s.Runtime.DataDir, db).ResolveRepo(ctx, workspace.Directory)
	id, _ := project.NewStore(s.Runtime.DataDir, db).MatchDir(workspace.Directory, repo.Root)
	return id
}

func (s Service) nativePaneBinding(session, pane, missingDirectory string) (SessionBinding, error) {
	router, ctx, cancel, err := s.nativeTerminal()
	defer cancel()
	if errors.Is(err, sessionipc.ErrNoActiveHost) {
		return SessionBinding{}, fmt.Errorf("SESSION_TARGET_NOT_FOUND")
	}
	if err != nil {
		return SessionBinding{}, fmt.Errorf("SESSION_OBSERVATION_FAILED: %w", err)
	}
	var state sessionbackend.SessionState
	if session == "" && pane != "" {
		rows, listErr := router.List(ctx)
		if listErr != nil {
			return SessionBinding{}, fmt.Errorf("SESSION_OBSERVATION_FAILED: %w", listErr)
		}
		found := false
		for _, row := range rows {
			if row.Status != sessionbackend.StatusAlive {
				continue
			}
			st, obsErr := router.Observe(ctx, row.ID)
			if obsErr != nil || st.Status != sessionbackend.StatusAlive {
				continue
			}
			if _, ok := st.ProcessForPane(pane); ok {
				if found {
					return SessionBinding{}, fmt.Errorf("SESSION_PANE_AMBIGUOUS")
				}
				state, session, found = st, st.SessionID, true
			}
		}
		if !found {
			return SessionBinding{}, fmt.Errorf("SESSION_TARGET_NOT_FOUND")
		}
	} else {
		state, err = router.Observe(ctx, session)
		if errors.Is(err, sessionbackend.ErrSessionNotFound) || err == nil && state.Status == sessionbackend.StatusExited {
			return SessionBinding{}, fmt.Errorf("SESSION_TARGET_NOT_FOUND")
		}
		if err != nil || state.Status != sessionbackend.StatusAlive || state.HostInstanceID == "" {
			return SessionBinding{}, fmt.Errorf("SESSION_OBSERVATION_FAILED")
		}
	}
	if pane == "" {
		if len(state.PaneProcesses) > 1 {
			return SessionBinding{}, fmt.Errorf("SESSION_PANE_AMBIGUOUS")
		}
		pane = state.ActivePaneID
	}
	proc, ok := state.ProcessForPane(pane)
	if !ok || pane != state.ActivePaneID || proc.PID < 1 || proc.ProcessID == "" || !filepath.IsAbs(state.Cwd) {
		return SessionBinding{}, fmt.Errorf("SESSION_OBSERVATION_FAILED")
	}
	directory, err := paneBindingDirectory(state.Cwd, missingDirectory, proc.PID)
	if err != nil {
		return SessionBinding{}, err
	}
	return SessionBinding{Name: session, ID: session, NativeProcess: proc.ProcessID,
		Created: strconv.FormatInt(state.CreatedAt.UnixNano(), 10), Server: state.HostInstanceID, Pane: pane,
		PID: proc.PID, Directory: directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(directory)}, nil
}

func CurrentPane() string {
	return os.Getenv("ROAMI_PANE")
}

func (s Service) closeNativeExecution(ctx context.Context, binding SessionBinding) error {
	var router sessionbackend.SessionBackend
	var err error
	if s.Backend != nil {
		router = s.Backend
	} else {
		if s.Terminal == nil {
			return fmt.Errorf("NATIVE_TERMINAL_UNAVAILABLE")
		}
		router, err = s.Terminal.ExistingRouter(ctx)
		if err != nil {
			return err
		}
	}
	state, err := router.Observe(ctx, binding.ID)
	if err != nil {
		return err
	}
	proc, found := state.ProcessForPane(binding.Pane)
	if !found || proc.ProcessID != binding.NativeProcess || state.HostInstanceID != binding.Server {
		return fmt.Errorf("SESSION_BINDING_CONFLICT")
	}
	if err := router.Close(ctx, binding.ID); err != nil {
		return err
	}
	meta := sessmeta.New(s.Runtime.HomeDir)
	meta.DataDir = s.Runtime.DataDir
	return meta.OnKill(binding.ID)
}

func (s Service) executionAttached(binding SessionBinding) (bool, error) {
	router, ctx, cancel, err := s.nativeTerminal()
	defer cancel()
	if err != nil {
		return false, err
	}
	state, err := router.Observe(ctx, binding.ID)
	return state.Attached > 0, err
}

func (s Service) resolveExecutionSession(id string) error {
	_, err := s.nativePaneBinding(id, "", "")
	return err
}

func (s Service) captureExecutionPane(binding SessionBinding, styled, join bool) (string, error) {
	router, ctx, cancel, err := s.nativeTerminal()
	defer cancel()
	if err != nil {
		return "", err
	}
	capture, err := router.Capture(ctx, sessionbackend.Target{SessionID: binding.ID, PaneID: binding.Pane},
		sessionbackend.CaptureOpts{IncludeStyles: styled})
	return capture.Text, err
}

func (s Service) submitExecutionPane(binding SessionBinding, text string, enter bool) error {
	return s.submitExecutionPaneVersion(binding, text, enter, nil)
}

func (s Service) executionInputVersion(binding SessionBinding) (*sessionbackend.InputVersion, error) {
	router, ctx, cancel, err := s.nativeTerminal()
	defer cancel()
	if err != nil {
		return nil, err
	}
	capture, err := router.Capture(ctx, sessionbackend.Target{SessionID: binding.ID, PaneID: binding.Pane},
		sessionbackend.CaptureOpts{IncludeInputVersion: true, Lines: 1})
	if err != nil || capture.InputVersion == nil {
		return nil, fmt.Errorf("SESSION_PROCESS_IDENTITY_CHANGED")
	}
	return capture.InputVersion, nil
}

func (s Service) submitExecutionPaneVersion(binding SessionBinding, text string, enter bool, version *sessionbackend.InputVersion) error {
	router, ctx, cancel, err := s.nativeTerminal()
	defer cancel()
	if err != nil {
		return err
	}
	_, err = router.Submit(ctx, sessionbackend.Target{SessionID: binding.ID, PaneID: binding.Pane},
		sessionbackend.SubmitReq{RequestID: uuid.NewString(), Payload: text, BracketedPaste: true, SubmitEnter: enter, ExpectedInputVersion: version})
	return err
}

func (s Service) sendExecutionKeys(binding SessionBinding, keys ...string) error {
	router, ctx, cancel, err := s.nativeTerminal()
	defer cancel()
	if err != nil {
		return err
	}
	var input []byte
	for _, key := range keys {
		part, ok := sessionbackend.KeyBytes(key)
		if !ok {
			return fmt.Errorf("unsupported session key %q", key)
		}
		input = append(input, part...)
	}
	target := sessionbackend.Target{SessionID: binding.ID, PaneID: binding.Pane}
	lease, err := router.ClaimControl(ctx, target, "execution-"+uuid.NewString())
	if err != nil {
		return err
	}
	defer router.ReleaseControl(ctx, target, lease.Controller, lease.ControlGen)
	return router.WriteInput(ctx, target, lease.ControlGen, input)
}

func nativeExecutionCaller(binding SessionBinding) bool {
	return binding.NativeProcess != "" && memguard.ProcessDescendsFrom(os.Getpid(), binding.PID)
}

func executionLaunchMarker(binding SessionBinding, hash string) bool {
	env, err := os.ReadFile("/proc/" + strconv.Itoa(binding.PID) + "/environ")
	if err != nil {
		return false
	}
	marker, pane := false, false
	for _, entry := range strings.Split(string(env), "\x00") {
		marker = marker || entry == "ROAMI_AGENT_LAUNCH="+hash
		pane = pane || entry == "ROAMI_PANE="+binding.Pane
	}
	return marker && pane
}
