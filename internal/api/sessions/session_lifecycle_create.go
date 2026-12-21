package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"

	"github.com/ybz21/Roami/internal/agent"
	agentlifecycle "github.com/ybz21/Roami/internal/agent/lifecycle"
	agentproviders "github.com/ybz21/Roami/internal/agent/providers"
	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
	agentapi "github.com/ybz21/Roami/internal/api/agent"
	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/cli/spawn"
	"github.com/ybz21/Roami/internal/modelgateway"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	sessioncoord "github.com/ybz21/Roami/internal/session/coord"

	life "github.com/ybz21/Roami/internal/session/lifecycle"

	sessionreview "github.com/ybz21/Roami/internal/session/review"

	sessmeta "github.com/ybz21/Roami/internal/session/store"

	runtime "github.com/ybz21/Roami/internal/runtime"
	"github.com/ybz21/Roami/internal/worktree"
)

type lifecycleWorkspace struct {
	worktree.CreateResp
	Snapshot string `json:"snapshot"`
	Owned    bool   `json:"owned"`
}
type lifecycleSession struct {
	Identity string                      `json:"identity"`
	Pane     *sessionbackend.PaneProcess `json:"pane,omitempty"`
}
type lifecycleLaunchResult struct {
	HandedOff bool   `json:"handedOff,omitempty"`
	AgentUUID string `json:"agentUuid,omitempty"`
	TaskID    string `json:"taskId,omitempty"`
}

type lifecycleWorkspaceIntent struct {
	Path string `json:"path"`
}

const (
	workspaceFailureReceipt  = "workspace-failure"
	workspaceLocalBaseIntent = "workspace-local-base-intent"
	workspaceRefreshIntent   = "workspace-refresh-head-intent"
	localBaseChanged         = "LIFECYCLE_WORKSPACE_LOCAL_BASE_CHANGED"
)

type lifecycleWorkspaceFailure struct {
	Remote    worktree.RemoteFailure `json:"remote"`
	LocalBase *worktree.LocalBase    `json:"localBase,omitempty"`
}

func canAutoFallbackToLocalBase(o life.Operation, remote worktree.RemoteFailure) bool {
	if o.Intent.Existing || o.Has(workspaceLocalBaseIntent) || o.CancelRequested {
		return false
	}
	switch remote.Kind {
	case "timeout", "dns", "proxy", "tls", "ssh":
		return true
	default:
		return false
	}
}

func canContinueWithLocalBase(o *life.Operation) bool {
	return o.Kind == "create" && o.State == "attention" && o.Stage == "workspace" &&
		o.ErrorCode == life.WorkspaceFetchFailed && o.Intent.Worktree && !o.Intent.Existing && !o.CancelRequested && !o.Has("workspace")
}

func (a *Handler) lifecycleLocalBase(ctx context.Context, o life.Operation) (worktree.LocalBase, error) {
	var previous lifecycleWorkspaceFailure
	if o.Has(workspaceFailureReceipt) {
		if err := o.Receipt(workspaceFailureReceipt, &previous); err != nil {
			return worktree.LocalBase{}, err
		}
	}
	base, err := a.WT.FindLocalBase(ctx, o.Intent.Dir, o.Intent.Base, o.Intent.Remote, previous.Remote)
	if err != nil {
		return base, errors.New(worktree.LocalBaseUnavailable)
	}
	if previous.LocalBase != nil && base != *previous.LocalBase {
		return base, errors.New(localBaseChanged)
	}
	return base, nil
}

func (a *Handler) lifecycleSteps(o life.Operation) []life.Step {
	if o.Kind == "close" {
		return a.lifecycleCloseSteps()
	}
	steps := []life.Step{
		{Name: "workspace", Timeout: worktree.DefaultRemoteBudget().WorkspaceTimeout(), Run: a.lifecyclePrepareWorkspace},
		{Name: "session", Run: a.lifecyclePrepareSession},
		{Name: "track", Run: a.lifecycleTrack},
	}
	if o.Intent.Review != nil || o.OriginalIntent.Review != nil {
		steps = append(steps, life.Step{Name: "review", Run: a.lifecycleReview})
	}
	return append(steps, life.Step{Name: "launch", Run: a.lifecycleLaunch}, life.Step{Name: "compensate", Run: a.lifecycleCompensate})
}

func (a *Handler) lifecyclePrepareWorkspace(ctx context.Context, o life.Operation) (any, error) {
	if o.CancelRequested {
		return lifecycleWorkspace{}, nil
	}
	rt := lifecycleRuntime(ctx)
	if err := rt.CheckLifecycle(o.Intent.Parent, o.Intent.Dir); err != nil {
		return nil, lifecycleFailure(err)
	}
	if o.Intent.Parent != "" {
		identity, err := a.resolveSessionIdentity(ctx, o.Intent.Parent)
		if err != nil || identity == "" || (o.Intent.ParentIdentity != "" && identity != o.Intent.ParentIdentity) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_PARENT_UNAVAILABLE"))
		}
	}
	info, err := os.Stat(o.Intent.Dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("not a directory")
	}
	prepared := lifecycleWorkspace{CreateResp: worktree.CreateResp{Path: o.Intent.Dir, Branch: o.Intent.Branch, Base: o.Intent.Base}}
	if o.Intent.Worktree {
		planned := lifecycleWorkspaceIntent{}
		slug := o.ResourceID
		if o.Has("workspace-intent") {
			if err = o.Receipt("workspace-intent", &planned); err != nil {
				return nil, err
			}
		} else {
			repo, e := a.WT.ResolveRepo(ctx, o.Intent.Dir)
			if e != nil {
				return nil, e
			}
			planned.Path = filepath.Join(repo.Root, ".worktrees", slug)
			encoded, _ := json.Marshal(planned)
			o, e = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error { o.Receipts["workspace-intent"] = encoded; return nil })
			if e != nil {
				return nil, e
			}
		}
		branch := o.Intent.Branch
		if branch == "" {
			branch = slug
		}
		req := worktree.CreateReq{Dir: o.Intent.Dir, Branch: branch, Base: o.Intent.Base, Remote: o.Intent.Remote,
			Dirname: slug, Existing: o.Intent.Existing, OperationID: o.ID, ExpectedPath: planned.Path,
			RefreshRemoteHead: o.Has(workspaceRefreshIntent)}
		created, err := a.createLifecycleWorktree(ctx, o, req)
		if err != nil {
			return nil, err
		}
		if created.Path == "" {
			return lifecycleWorkspace{}, nil
		}
		prepared.CreateResp = created
		prepared.Owned = true
		prepared.Snapshot, err = a.WT.Snapshot(ctx, prepared.Path)
		if err != nil {
			return nil, err
		}
	}
	return prepared, nil
}

func (a *Handler) createLifecycleWorktree(ctx context.Context, o life.Operation, req worktree.CreateReq) (worktree.CreateResp, error) {
	if o.Has(workspaceLocalBaseIntent) {
		var base worktree.LocalBase
		if err := o.Receipt(workspaceLocalBaseIntent, &base); err != nil {
			return worktree.CreateResp{}, err
		}
		resp, err := a.WT.CreateFromLocalBase(ctx, req, base)
		if err != nil {
			return worktree.CreateResp{}, lifecycleFailure(err)
		}
		return resp, nil
	}
	resp, err := a.WT.Create(ctx, req)
	if err == nil {
		return resp, nil
	}
	var gitErr *worktree.Err
	if !errors.As(err, &gitErr) || gitErr.Code != "FETCH_FAILED" {
		return worktree.CreateResp{}, lifecycleFailure(err)
	}
	remote, _ := gitErr.Extra["remoteFailure"].(worktree.RemoteFailure)
	failure := lifecycleWorkspaceFailure{Remote: remote}
	if base, e := a.WT.FindLocalBase(ctx, req.Dir, req.Base, req.Remote, remote); e == nil {
		failure.LocalBase = &base
		if canAutoFallbackToLocalBase(o, remote) && ctx.Err() == nil {
			if latest, getErr := a.Lifecycle.Get(o.ID); getErr == nil && latest.CancelRequested {
				return worktree.CreateResp{}, nil
			}
			log.Printf("worktree remote %s failed (%s); falling back to local base %s (%s) for session %s",
				remote.Phase, remote.Kind, base.BaseRef, base.StartOid, o.ResourceID)
			resp, err = a.WT.CreateFromLocalBase(ctx, req, base)
			if err != nil {
				return worktree.CreateResp{}, lifecycleFailure(err)
			}
			return resp, nil
		}
	}
	return worktree.CreateResp{}, &life.Failure{Code: life.WorkspaceFetchFailed, Err: err, Receipt: failure}
}

func (a *Handler) lifecyclePrepareSession(ctx context.Context, o life.Operation) (any, error) {
	var backend sessionbackend.BackendKind
	_ = o.Receipt("session-intent", &backend)
	rt := lifecycleRuntime(ctx)
	if o.CancelRequested && !o.Has("session-intent") {
		return lifecycleSession{}, nil
	}

	// Older receipts cannot attest that a known backend owns this operation.
	if o.Has("session-intent") && backend != sessionbackend.BackendNative && backend != sessionbackend.BackendAgentAPI {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}

	if o.CancelRequested {
		if backend == sessionbackend.BackendAgentAPI || isAPIAgentCreate(o.Intent) {
			if row, ok := func() (sessmeta.Row, bool) {
				meta := sessmeta.New(rt.HomeDir)
				meta.DataDir = rt.DataDir
				return meta.Get(o.ResourceID)
			}(); ok && row.AgentUUID != "" {
				return lifecycleSession{Identity: "agent-native:" + row.AgentUUID}, nil
			}
			return lifecycleSession{}, nil
		}
		return a.resolveCancelledNativeCreate(ctx, rt, o)
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	if o.Intent.Parent != "" {
		if !conversations.IsNativeIdentity(o.Intent.ParentIdentity) && !isAPIBackendIdentity(o.Intent.ParentIdentity) {
			release, e := rt.InputLease("=" + o.Intent.Parent)
			if e != nil {
				return nil, lifecycleFailure(e)
			}
			defer release()
		}
		identity, e := a.resolveSessionIdentity(ctx, o.Intent.Parent)
		if e != nil || identity == "" || (o.Intent.ParentIdentity != "" && identity != o.Intent.ParentIdentity) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_PARENT_UNAVAILABLE"))
		}
	}
	if isAPIAgentCreate(o.Intent) {
		return a.lifecyclePrepareAPISession(ctx, o, rt, prepared)
	}
	if a.NativeBackend == nil {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_UNAVAILABLE"))
	}
	return a.lifecyclePrepareNativeSession(ctx, o, rt, prepared)
}

func (a *Handler) resolveCancelledNativeCreate(ctx context.Context, rt runtime.Runtime, o life.Operation) (lifecycleSession, error) {
	if previous, err := life.Result[lifecycleSession](o, "session"); err == nil && conversations.IsNativeIdentity(previous.Identity) {
		return previous, nil
	}
	var state sessionbackend.SessionState
	var observeErr error
	if a.NativeBackend != nil {
		state, observeErr = a.NativeBackend.Observe(ctx, o.ResourceID)
		if errors.Is(observeErr, sessionbackend.ErrSessionNotFound) {
			return lifecycleSession{}, nil
		}
	}
	coordPath := filepath.Join(rt.DataDir, "session-host.db")
	if _, err := os.Stat(coordPath); os.IsNotExist(err) && (observeErr != nil || a.NativeBackend == nil) {
		return lifecycleSession{}, nil
	}
	coord, err := sessioncoord.Open(coordPath)
	if err == nil {
		defer coord.Close()
		record, err := coord.Operation(o.ID)
		if errors.Is(err, sql.ErrNoRows) && observeErr != nil {
			return lifecycleSession{}, nil
		}
		if err == nil && record.State == sessioncoord.OpStateFailed && state.SessionID == "" {
			return lifecycleSession{}, nil
		}
		if err == nil && observeErr == nil && record.State == sessioncoord.OpStateSucceeded &&
			record.SessionID == o.ResourceID && state.SessionID == record.SessionID && record.HostID == state.HostInstanceID {
			return lifecycleSession{Identity: conversations.NativeIdentity(state.HostInstanceID, state.SessionID)}, nil
		}
	}
	return lifecycleSession{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
}

func (a *Handler) lifecyclePrepareNativeSession(ctx context.Context, o life.Operation, rt runtime.Runtime, prepared lifecycleWorkspace) (lifecycleSession, error) {
	if !o.Has("session-intent") {
		var err error
		o, err = a.lifecycleCheckpoint(o, "session-intent", sessionbackend.BackendNative)
		if err != nil {
			return lifecycleSession{}, err
		}
	}
	ref, err := rt.CreateNativeSession(ctx, a.NativeBackend, sessionbackend.CreateSpec{
		SessionID:   o.ResourceID,
		OperationID: o.ID,
		Label:       o.Intent.Name,
		Dir:         prepared.Path,
		LoginShell:  true,
	})
	if err != nil {
		return lifecycleSession{}, lifecycleFailure(err)
	}
	if ref.Backend != sessionbackend.BackendNative || ref.SessionID != o.ResourceID || ref.HostInstanceID == "" {
		return lifecycleSession{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	identity := conversations.NativeIdentity(ref.HostInstanceID, ref.SessionID)
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	repo, _ := a.WT.ResolveRepo(ctx, prepared.Path)
	projectID := a.resolveSessionProjectID(o.Intent.ProjectID, prepared.Path, repo.Root)
	if err = meta.Put(sessmeta.Row{
		Session:        o.ResourceID,
		Label:          o.Intent.Name,
		Parent:         o.Intent.Parent,
		CreatedBy:      "lifecycle",
		InitialCwd:     prepared.Path,
		ProjectID:      projectID,
		Backend:        string(sessionbackend.BackendNative),
		HostInstanceID: ref.HostInstanceID,
	}); err != nil {
		return lifecycleSession{}, err
	}
	if err = meta.SetHome(o.ResourceID, prepared.Path, repo.Root); err != nil {
		return lifecycleSession{}, err
	}
	if projectID != "" {
		_ = meta.SetProject(o.ResourceID, projectID)
	}
	a.WT.BindSessionHome(o.ResourceID, prepared.Path)
	return lifecycleSession{
		Identity: identity,
		Pane:     &sessionbackend.PaneProcess{PaneID: ref.PaneID, PID: ref.PID, ProcessID: ref.ProcessID},
	}, nil
}

func (a *Handler) lifecycleTrack(ctx context.Context, o life.Operation) (any, error) {
	if o.CancelRequested || o.Intent.Launch == nil || !o.Intent.Launch.AutoReview {
		return nil, nil
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	out, err := a.CLI.RunCtx(ctx, "plugin", "track", o.ResourceID, "--label", "review:auto=true", "--label", "role=author", "--label", "workdir="+prepared.Path)
	if err != nil {
		return nil, fmt.Errorf("track: %s: %w", out, err)
	}
	return true, nil
}

// The dispatch marker is committed before submission. Unknown delivery is never blindly replayed.
func (a *Handler) lifecycleLaunch(ctx context.Context, o life.Operation) (any, error) {
	if o.CancelRequested || o.Intent.Launch == nil {
		return nil, nil
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	rt := lifecycleRuntime(ctx)
	if isAPIAgentCreate(o.Intent) {
		return a.lifecycleLaunchAPIAgent(ctx, o, rt, prepared)
	}
	if o.Intent.Launch.Command == "" {
		return nil, nil
	}
	session, err := life.Result[lifecycleSession](o, "session")
	if err != nil {
		return nil, err
	}
	st, ok := a.NativeSession(ctx, o.ResourceID)
	if !ok || conversations.NativeIdentity(st.HostInstanceID, st.SessionID) != session.Identity {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	launch := o.Intent.Launch
	if err := validateScopedLaunch(launch); err != nil {
		return nil, lifecycleFailure(err)
	}
	task := strings.TrimSpace(launch.Task)
	var descriptor agent.Descriptor
	if runner := agent.Get(launch.Agent); task != "" && runner != nil {
		descriptor = agent.Describe(runner)
	}
	deferred := descriptor.InitialPromptMode == agent.InitialPromptDeferred
	if o.Has("launch-intent") {
		if launch.Agent == "antigravity" {
			return a.waitAntigravityLaunch(ctx, o, deferred)
		}
		if _, ok := agentstartup.DecodeCLIAttempt(o.Receipts["launch-intent"]); ok {
			return a.waitCLILaunch(ctx, o, deferred)
		}
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	var pane string
	if session.Pane != nil {
		pane = session.Pane.PaneID
	}
	if o.Intent.Review != nil {
		pair, err := sessionreview.Open(rt).Load(o.ResourceID)
		if err != nil || pair.Author.Session != o.ResourceID || pair.Author.Identity != session.Identity ||
			pair.Author.Agent != launch.Agent || (pane != "" && pair.Author.Pane != pane) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
		}
		pane = pair.Author.Pane
		if !a.boundReviewPaneExists(ctx, pair.Author) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
		}
	}
	command := launch.Command
	var bin string
	var args []string
	if launch.Agent != "" {
		modelgateway.TriggerPreLaunchInject(ctx, rt.HomeDir, rt.DataDir, launch.Agent)
	}
	if launch.Agent == "antigravity" {
		command = a.antigravityNodeCommand(launch)
		bin, args, _ = agent.AntigravityInvocation(command)
		if bin != "" {
			if err := agent.EnsureAntigravityDefaultAltScreenMode(); err != nil {
				log.Printf("antigravity altScreenMode default unavailable: %v", err)
			}
			if merged, err := agentlifecycle.MergeAntigravityTrustedWorkspaceArgs(ctx, bin, prepared.Path, args); err == nil {
				args = merged
			} else {
				log.Printf("antigravity trust settings unavailable: %v", err)
			}
		}
	}
	var mcodePrompt string
	if task != "" {
		guide, err := agentapi.ReadCapabilities()
		if err != nil {
			return nil, err
		}
		executionGuide, err := agentapi.ReadSessionExecutionGuide()
		if err != nil {
			return nil, err
		}
		guide = executionGuide + "\n\n" + strings.TrimSpace(guide)
		fileBase := launch.FileBase
		if !(fileBase == "/api/file" || (strings.HasPrefix(fileBase, "/n/") && strings.HasSuffix(fileBase, "/api/file") && !strings.ContainsAny(fileBase, "\r\n?#"))) {
			fileBase = "/api/file"
		}
		guide = strings.NewReplacer("{{FILE_BASE}}", fileBase, "{{FILE_RAW_BASE}}", fileBase+"/raw", "{{FILE_SERVE_BASE}}", fileBase+"/serve").Replace(guide)
		preamble := strings.NewReplacer("{{PATH}}", prepared.Path, "{{BASE}}", prepared.Base, "{{BRANCH}}", prepared.Branch, "{{SESSION}}", o.ResourceID).Replace(launch.Preamble)
		prompt := launch.TaskHeading + "\n\n" + task + "\n\n" + launch.SetupHeading + "\n\n" + preamble + "\n\n" + strings.TrimSpace(guide)
		if o.Intent.Review != nil {
			reviewer, err := life.Result[sessionreview.Endpoint](o, "review")
			if err != nil || reviewer.Session == "" {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
			}
			if identity, err := a.resolveSessionIdentity(ctx, reviewer.Session); err != nil || identity == "" || identity != reviewer.Identity {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
			}
			prompt += authorReviewAppendix(reviewer.Session, o.Intent.Review.Trigger)
			command = reviewAgentCommand(ctx, launch.Agent, command)
		}
		if !deferred {
			if flag := descriptor.PromptFlag; descriptor.InitialPromptMode == agent.InitialPromptFlag && flag != "" {
				command += " " + flag
				args = append(args, flag)
			}
			command += " " + shellQuote(prompt)
			args = append(args, prompt)
			mcodePrompt = prompt
		}
	}
	if launch.Agent == "mcode" {
		command, err = buildMCodeInteractiveCommand(ctx, rt, prepared.Path, launch.Command, mcodePrompt)
		if err != nil {
			return nil, lifecycleFailure(err)
		}
	}
	if launch.Agent == "claude" && o.Intent.Worktree && prepared.Owned && prepared.Path != "" {
		a.inheritClaudeWorktreeTrust(ctx, o, prepared.Path)
	}
	if launch.Agent == "claude" {
		command = spawn.PrependRuntimeMemoryEnv(launch.Agent, command)
	}
	if bin != "" {
		return a.lifecycleLaunchAntigravity(ctx, o, pane, bin, args, deferred)
	}
	if launch.Agent != "" && launch.Agent != "antigravity" && goruntime.GOOS != "windows" {
		if executable, err := os.Executable(); err == nil {
			return a.lifecycleLaunchCLI(ctx, o, pane, executable, command, deferred)
		}
	}
	_, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error { o.Receipts["launch-intent"] = json.RawMessage(`true`); return nil })
	if err != nil {
		return nil, err
	}
	if err := a.submitLifecycleLaunch(ctx, o.ResourceID, pane, o.ID, command); err != nil {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN: %w", err))
	}
	if deferred {
		return lifecycleLaunchResult{HandedOff: true}, nil
	}
	return true, nil
}

func buildMCodeInteractiveCommand(ctx context.Context, rt runtime.Runtime, workdir, rawCommand, prompt string) (string, error) {
	binary, model, err := agent.MCodeInvocation(rawCommand)
	if err != nil {
		return "", err
	}
	cfg := spawn.DefaultAgentConfig(workdir)
	cfg.Kind, cfg.Interactive = "mcode", true
	if binary != "mcode" {
		cfg.MCodeBin = binary
	}
	cfg.Model = model
	cfg, err = cfg.PrepareInteractive(rt)
	if err != nil {
		return "", err
	}
	if rt.DataDir != "" {
		if resolved, syncErr := agentproviders.NewStore(rt.DataDir).EnsureMCodeGatewayLaunchConfig(ctx, cfg.Model); syncErr == nil && resolved != "" {
			cfg.Model = resolved
		}
	}
	command := cfg.Command(prompt)
	if command == "" {
		return "", fmt.Errorf("MCODE_LIFECYCLE_CONFIG_MISSING")
	}
	return command, nil
}

func (a *Handler) inheritClaudeWorktreeTrust(ctx context.Context, o life.Operation, path string) {
	if owner, err := a.WT.LifecycleOwner(ctx, path); err != nil || owner != o.ID {
		return
	}
	repoDir := o.Intent.Dir
	if repo, err := a.WT.ResolveRepo(ctx, o.Intent.Dir); err == nil && repo.Root != "" {
		repoDir = repo.Root
	}
	// A changed source directory cannot supply trust for the checkout recorded at preparation.
	if filepath.Dir(path) != filepath.Join(repoDir, ".worktrees") {
		return
	}
	if err := agentlifecycle.InheritClaudeWorktreeTrust(repoDir, path); err != nil {
		log.Printf("claude worktree trust inheritance skipped: %v", err)
		return
	}
	if o.Intent.Dir != repoDir {
		if err := agentlifecycle.InheritClaudeWorktreeTrust(o.Intent.Dir, path); err != nil {
			log.Printf("claude worktree trust inheritance skipped: %v", err)
		}
	}
}

func (a *Handler) submitLifecycleLaunch(ctx context.Context, resource, pane, request, command string) error {
	if a.NativeBackend == nil {
		return fmt.Errorf("LIFECYCLE_UNAVAILABLE")
	}
	_, err := a.NativeBackend.Submit(ctx, sessionbackend.Target{SessionID: resource, PaneID: pane}, sessionbackend.SubmitReq{
		RequestID:   request,
		Payload:     command,
		SubmitEnter: true,
	})
	return err
}

func (a *Handler) lifecycleCompensate(ctx context.Context, o life.Operation) (any, error) {
	if !o.CancelRequested {
		return nil, nil
	}
	if o.Has("review-intent") {
		if err := a.stopLifecycleReview(ctx, o); err != nil {
			return nil, err
		}
		latest, err := a.Lifecycle.Get(o.ID)
		if err != nil {
			return nil, err
		}
		o = latest
	}
	if !o.Has("session-intent") {
		return a.lifecycleCompensateWorkspace(ctx, o)
	}
	var backend sessionbackend.BackendKind
	_ = o.Receipt("session-intent", &backend)
	if backend != sessionbackend.BackendNative && backend != sessionbackend.BackendAgentAPI {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED"))
	}
	session, err := life.Result[lifecycleSession](o, "session")
	if err != nil {
		return nil, err
	}
	identity := session.Identity
	if backend == sessionbackend.BackendAgentAPI {
		rt := lifecycleRuntime(ctx)
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		if row, ok := meta.Get(o.ResourceID); ok && row.AgentUUID != "" {
			identity = "agent-native:" + row.AgentUUID
		} else {
			_ = meta.OnKill(o.ResourceID)
			identity = ""
		}
	}
	if identity != "" {
		if err := a.lifecycleStopNative(ctx, o.ResourceID, identity); err != nil {
			return nil, err
		}
	}
	return a.lifecycleCompensateWorkspace(ctx, o)
}

func (a *Handler) lifecycleCompensateWorkspace(ctx context.Context, o life.Operation) (any, error) {
	if !o.Has("workspace") {
		return true, nil
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	if prepared.Path == "" && o.Has("workspace-intent") {
		// Preparation never recorded a snapshot. Leave any partial checkout alone.
		var planned lifecycleWorkspaceIntent
		if err = o.Receipt("workspace-intent", &planned); err != nil {
			return nil, err
		}
		if _, err = os.Lstat(planned.Path); !os.IsNotExist(err) {
			return map[string]any{"retained": true, "path": planned.Path}, nil
		}
	}
	if prepared.Owned {
		if _, e := os.Lstat(prepared.Path); os.IsNotExist(e) {
			return true, nil
		}
		owner, e := a.WT.LifecycleOwner(ctx, prepared.Path)
		if e != nil || owner != o.ID {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		actual, e := a.WT.Snapshot(ctx, prepared.Path)
		if e != nil {
			return nil, e
		}
		if actual != prepared.Snapshot {
			return map[string]any{"retained": true, "path": prepared.Path}, nil
		}
		if e = a.WT.Remove(ctx, worktree.RemoveReq{Path: prepared.Path, ExpectedSnapshot: prepared.Snapshot, DeleteBranch: !o.Intent.Existing, ForceDeleteBranch: !o.Intent.Existing}); e != nil {
			return nil, lifecycleFailure(e)
		}
	}
	return true, nil
}
