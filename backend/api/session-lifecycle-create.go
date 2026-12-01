package api

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ybz21/Roami/backend/worktree"
	"github.com/ybz21/Roami/internal/agent"
	"github.com/ybz21/Roami/internal/memguard"
	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessioncoord"
	life "github.com/ybz21/Roami/internal/sessionlifecycle"
	"github.com/ybz21/Roami/internal/sessionreview"
	"github.com/ybz21/Roami/internal/sessionstore"
	"github.com/ybz21/Roami/internal/tmuxruntime"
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

type lifecycleWorkspaceIntent struct {
	Path string `json:"path"`
}

func (a *API) lifecycleSteps(o life.Operation) []life.Step {
	if o.Kind == "close" {
		return a.lifecycleCloseSteps()
	}
	steps := []life.Step{
		// Remote resolution and two fetch attempts share the stage with checkout.
		{Name: "workspace", Timeout: 3 * time.Minute, Run: a.lifecyclePrepareWorkspace},
		{Name: "session", Run: a.lifecyclePrepareSession},
		{Name: "track", Run: a.lifecycleTrack},
	}
	if o.Intent.Review != nil || o.OriginalIntent.Review != nil {
		steps = append(steps, life.Step{Name: "review", Run: a.lifecycleReview})
	}
	return append(steps, life.Step{Name: "launch", Run: a.lifecycleLaunch}, life.Step{Name: "compensate", Run: a.lifecycleCompensate})
}

func (a *API) lifecyclePrepareWorkspace(ctx context.Context, o life.Operation) (any, error) {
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
		if o.Has("workspace-intent") {
			if err = o.Receipt("workspace-intent", &planned); err != nil {
				return nil, err
			}
		} else {
			repo, e := a.WT.ResolveRepo(ctx, o.Intent.Dir)
			if e != nil {
				return nil, e
			}
			planned.Path = filepath.Join(repo.Root, ".worktrees", o.ResourceID)
			encoded, _ := json.Marshal(planned)
			o, e = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error { o.Receipts["workspace-intent"] = encoded; return nil })
			if e != nil {
				return nil, e
			}
		}
		branch := o.Intent.Branch
		if branch == "" {
			branch = o.ResourceID
		}
		prepared.CreateResp, err = a.WT.Create(ctx, worktree.CreateReq{Dir: o.Intent.Dir, Branch: branch, Base: o.Intent.Base, Remote: o.Intent.Remote, Dirname: o.ResourceID, Existing: o.Intent.Existing, OperationID: o.ID, ExpectedPath: planned.Path})
		if err != nil {
			var gitErr *worktree.Err
			if errors.As(err, &gitErr) && gitErr.Code == "FETCH_FAILED" {
				return nil, &life.Failure{Code: life.WorkspaceFetchFailed, Err: err}
			}
			return nil, lifecycleFailure(err)
		}
		prepared.Owned = true
		prepared.Snapshot, err = a.WT.Snapshot(ctx, prepared.Path)
		if err != nil {
			return nil, err
		}
	}
	return prepared, nil
}

func (a *API) lifecyclePrepareSession(ctx context.Context, o life.Operation) (any, error) {
	var backend sessionbackend.BackendKind
	_ = o.Receipt("session-intent", &backend)
	rt := lifecycleRuntime(ctx)
	if o.CancelRequested && !o.Has("session-intent") {
		return lifecycleSession{}, nil
	}

	// A pre-upgrade intent can only recover a tmux session already owned by this operation.
	if o.Has("session-intent") && backend != sessionbackend.BackendNative {
		identity, err := rt.SessionIdentity(o.ResourceID)
		if err != nil {
			return nil, err
		}
		if identity == "" {
			if o.CancelRequested {
				return lifecycleSession{}, nil
			}
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
		}
		if err = verifyLifecycleSessionOwner(rt, o.ResourceID, o.ID); err != nil {
			return nil, err
		}
		if o.CancelRequested {
			return lifecycleSession{Identity: identity}, nil
		}
		prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
		if err != nil {
			return nil, err
		}
		return a.recordLegacyLifecycleSession(ctx, o, rt, prepared, identity)
	}

	if o.CancelRequested {
		return a.resolveCancelledNativeCreate(ctx, rt, o)
	}
	if a.NativeBackend == nil {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_UNAVAILABLE"))
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	if o.Intent.Parent != "" {
		if !isNativeIdentity(o.Intent.ParentIdentity) {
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
	return a.lifecyclePrepareNativeSession(ctx, o, rt, prepared)
}

func (a *API) resolveCancelledNativeCreate(ctx context.Context, rt runtime.Runtime, o life.Operation) (lifecycleSession, error) {
	if previous, err := life.Result[lifecycleSession](o, "session"); err == nil && isNativeIdentity(previous.Identity) {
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
			return lifecycleSession{Identity: nativeSessionIdentity(state.HostInstanceID, state.SessionID)}, nil
		}
	}
	return lifecycleSession{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
}

func (a *API) recordLegacyLifecycleSession(ctx context.Context, o life.Operation, rt runtime.Runtime, prepared lifecycleWorkspace, identity string) (lifecycleSession, error) {
	cwd, err := rt.TmuxOutput("list-panes", "-t", "="+o.ResourceID, "-F", "#{pane_current_path}")
	if err != nil || filepath.Clean(strings.Split(strings.TrimSpace(cwd), "\n")[0]) != filepath.Clean(prepared.Path) {
		return lifecycleSession{}, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_NOT_READY"))
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	repo, _ := a.WT.ResolveRepo(ctx, prepared.Path)
	projectID := a.resolveSessionProjectID(o.Intent.ProjectID, prepared.Path, repo.Root)
	if err = meta.Put(sessmeta.Row{Session: o.ResourceID, Parent: o.Intent.Parent, CreatedBy: "lifecycle", InitialCwd: prepared.Path, ProjectID: projectID}); err != nil {
		return lifecycleSession{}, err
	}
	if err = meta.SetHome(o.ResourceID, prepared.Path, repo.Root); err != nil {
		return lifecycleSession{}, err
	}
	if projectID != "" {
		_ = meta.SetProject(o.ResourceID, projectID)
	}
	a.WT.BindSessionHome(o.ResourceID, prepared.Path)
	return lifecycleSession{Identity: identity}, nil
}

func (a *API) lifecyclePrepareNativeSession(ctx context.Context, o life.Operation, rt runtime.Runtime, prepared lifecycleWorkspace) (lifecycleSession, error) {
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
	identity := nativeSessionIdentity(ref.HostInstanceID, ref.SessionID)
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

func (a *API) lifecycleTrack(ctx context.Context, o life.Operation) (any, error) {
	if o.CancelRequested || o.Intent.Launch == nil || !o.Intent.Launch.AutoReview {
		return nil, nil
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	out, err := a.TT.RunCtx(ctx, "plugin", "track", o.ResourceID, "--label", "review:auto=true", "--label", "role=author", "--label", "workdir="+prepared.Path)
	if err != nil {
		return nil, fmt.Errorf("track: %s: %w", out, err)
	}
	return true, nil
}

// The dispatch marker is committed before submission. Unknown delivery is never blindly replayed.
func (a *API) lifecycleLaunch(ctx context.Context, o life.Operation) (any, error) {
	if o.CancelRequested || o.Intent.Launch == nil || o.Intent.Launch.Command == "" {
		return nil, nil
	}
	prepared, err := life.Result[lifecycleWorkspace](o, "workspace")
	if err != nil {
		return nil, err
	}
	session, err := life.Result[lifecycleSession](o, "session")
	if err != nil {
		return nil, err
	}
	rt := lifecycleRuntime(ctx)
	nativeSess := isNativeIdentity(session.Identity)
	if nativeSess {
		st, ok := a.nativeSession(ctx, o.ResourceID)
		if !ok || nativeSessionIdentity(st.HostInstanceID, st.SessionID) != session.Identity {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
	} else {
		actual, err := rt.SessionIdentity(o.ResourceID)
		if err != nil || actual != session.Identity {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
	}
	launch := o.Intent.Launch
	if o.Has("launch-intent") {
		if launch.Agent == "antigravity" {
			return a.waitAntigravityLaunch(ctx, o)
		}
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	var pane string
	if session.Pane != nil {
		pane = session.Pane.PaneID
	}
	if nativeSess && o.Intent.Review != nil {
		pair, err := sessionreview.Open(rt).Load(o.ResourceID)
		if err != nil || pair.Author.Session != o.ResourceID || pair.Author.Identity != session.Identity ||
			pair.Author.Agent != launch.Agent || (pane != "" && pair.Author.Pane != pane) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
		}
		pane = pair.Author.Pane
		if !a.boundReviewPaneExists(ctx, rt, pair.Author) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_NOT_READY"))
		}
	}
	command := launch.Command
	var bin string
	var args []string
	if launch.Agent == "antigravity" {
		command = a.antigravityNodeCommand(launch)
		bin, args, _ = agent.AntigravityInvocation(command)
	}
	if strings.TrimSpace(launch.Task) != "" {
		guide, err := readAgentCapabilities()
		if err != nil {
			return nil, err
		}
		executionGuide, err := readSessionExecutionGuide()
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
		prompt := launch.TaskHeading + "\n\n" + strings.TrimSpace(launch.Task) + "\n\n" + launch.SetupHeading + "\n\n" + preamble + "\n\n" + strings.TrimSpace(guide)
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
		if runner := agent.Get(launch.Agent); runner != nil {
			if flag := agent.Describe(runner).PromptFlag; flag != "" {
				command += " " + flag
				args = append(args, flag)
			}
		}
		command += " " + shellQuote(prompt)
		args = append(args, prompt)
	}
	if bin != "" {
		return a.lifecycleLaunchAntigravity(ctx, o, nativeSess, pane, bin, args)
	}
	_, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error { o.Receipts["launch-intent"] = json.RawMessage(`true`); return nil })
	if err != nil {
		return nil, err
	}
	if err := a.submitLifecycleLaunch(ctx, o.ResourceID, pane, o.ID, nativeSess, command); err != nil {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN: %w", err))
	}
	return true, nil
}

func (a *API) submitLifecycleLaunch(ctx context.Context, resource, pane, request string, native bool, command string) error {
	if native {
		_, err := a.NativeBackend.Submit(ctx, sessionbackend.Target{SessionID: resource, PaneID: pane}, sessionbackend.SubmitReq{
			RequestID:      request,
			Payload:        command,
			SubmitEnter:    true,
			BracketedPaste: false,
		})
		return err
	}
	return lifecycleRuntime(ctx).SendShellCommand("="+resource+":", command)
}

func (a *API) lifecycleCompensate(ctx context.Context, o life.Operation) (any, error) {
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
	rt := lifecycleRuntime(ctx)
	if !o.Has("session-intent") {
		return a.lifecycleCompensateWorkspace(ctx, o)
	}
	var backend sessionbackend.BackendKind
	_ = o.Receipt("session-intent", &backend)
	if backend == sessionbackend.BackendNative {
		session, err := life.Result[lifecycleSession](o, "session")
		if err != nil {
			return nil, err
		}
		if session.Identity != "" {
			if err := a.lifecycleStopNative(ctx, o.ResourceID, session.Identity); err != nil {
				return nil, err
			}
		}
		return a.lifecycleCompensateWorkspace(ctx, o)
	}
	identity, err := rt.SessionIdentity(o.ResourceID)
	if err != nil {
		return nil, err
	}
	var proof memguard.PaneStopProof
	if o.Has("cancel-stop-intent") {
		if err = o.Receipt("cancel-stop-intent", &proof); err != nil {
			return nil, err
		}
	}
	if identity == "" && len(proof.Scopes) == 0 {
		if session, e := life.Result[lifecycleSession](o, "session"); e == nil && session.Identity != "" {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED"))
		}
	}
	if identity != "" {
		session, e := life.Result[lifecycleSession](o, "session")
		if e != nil || identity != session.Identity {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		if len(proof.Scopes) == 0 {
			proof, e = memguard.CapturePaneStopProof(rt.PanePIDs(o.ResourceID))
			if e != nil {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED: %w", e))
			}
			encoded, _ := json.Marshal(proof)
			o, e = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error { o.Receipts["cancel-stop-intent"] = encoded; return nil })
			if e != nil {
				return nil, e
			}
		}
	}
	if len(proof.Scopes) > 0 {
		if err = memguard.StopPaneScopes(ctx, proof); err != nil {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED: %w", err))
		}
	}
	if current, e := rt.SessionIdentity(o.ResourceID); e == nil && current != "" {
		session, readErr := life.Result[lifecycleSession](o, "session")
		if readErr != nil || current != session.Identity {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		if err = rt.Tmux("kill-session", "-t", "="+o.ResourceID); err != nil {
			return nil, err
		}
	}
	if current, e := rt.SessionIdentity(o.ResourceID); e != nil || current != "" {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED"))
	}
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	if err = meta.OnKill(o.ResourceID); err != nil {
		return nil, err
	}
	return a.lifecycleCompensateWorkspace(ctx, o)
}

func (a *API) lifecycleCompensateWorkspace(ctx context.Context, o life.Operation) (any, error) {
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
