package sessions

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/ybz21/Roami/internal/api/conversations"
	"github.com/ybz21/Roami/internal/project"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"

	life "github.com/ybz21/Roami/internal/session/lifecycle"

	sessionreview "github.com/ybz21/Roami/internal/session/review"

	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/worktree"
)

type lifecycleClosePlan struct {
	Workspace worktree.Worktree `json:"workspace"`
	Repo      string            `json:"repo"`
}
type lifecycleSeal struct {
	FilesHash     string `json:"filesHash"`
	UntrackedHash string `json:"untrackedHash"`
	Branch        string `json:"branch"`
	Snapshot      string `json:"snapshot"`
	Head          string `json:"head"`
}

func dormantClosePrefix(name string) string {
	return "dormant:" + name + ":"
}

func (a *Handler) resolveCloseSessionIdentity(ctx context.Context, name string) (string, error) {
	identity, err := a.observeSessionIdentity(ctx, name, true)
	if err != nil || identity != "" {
		return identity, err
	}
	rt := lifecycleRuntime(ctx)
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	stamp, err := meta.DormantCloseStamp(name)
	if err != nil {
		return "", err
	}
	return dormantClosePrefix(name) + stamp, nil
}

func (a *Handler) lifecycleCloseSteps() []life.Step {
	return []life.Step{
		{Name: "inspect", Run: a.lifecycleInspectClose},
		{Name: "stop", Run: a.lifecycleStop},
		{Name: "seal", Run: a.lifecycleSeal},
		{Name: "commit", Run: a.lifecycleCommit},
		{Name: "merge", Run: a.lifecycleMerge},
		{Name: "remove", Run: a.lifecycleRemove},
		{Name: "branch", Run: a.lifecycleDeleteBranch},
		{Name: "trace", Run: a.lifecycleTrace},
	}
}

func (a *Handler) lifecycleInspectClose(ctx context.Context, o life.Operation) (any, error) {
	rt := lifecycleRuntime(ctx)
	stamp, dormant := strings.CutPrefix(o.Intent.SessionIdentity, dormantClosePrefix(o.ResourceID))
	switch {
	case dormant:
		if err := a.verifyDormantSessionAbsent(ctx, o.ResourceID); err != nil {
			return nil, err
		}
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		current, err := meta.DormantCloseStamp(o.ResourceID)
		if errors.Is(err, sql.ErrNoRows) || err == nil && current != stamp {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		if err != nil {
			return nil, err
		}
		if o.Intent.Mode != "keep" {
			annotations := a.WT.Annotations(ctx)
			session := annotations[o.ResourceID]
			path := life.CanonicalPath(o.Intent.Path)
			if session == nil || !session.Dormant || session.Primary == nil || session.Primary.Worktree != path {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_PROTECTED"))
			}
			for name, annotation := range annotations {
				if name != o.ResourceID && annotation.Primary != nil && annotation.Primary.Worktree == path {
					return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_PROTECTED"))
				}
			}
		}
	case conversations.IsNativeIdentity(o.Intent.SessionIdentity), isAPIBackendIdentity(o.Intent.SessionIdentity):
		identity, err := a.observeSessionIdentity(ctx, o.ResourceID, true)
		if err != nil {
			return nil, err
		}
		if identity != o.Intent.SessionIdentity {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
	default:
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	plan := lifecycleClosePlan{}
	if o.Intent.Mode != "keep" {
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		if row, exists := meta.Get(o.ResourceID); exists && row.CreatedBy == "review" {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_WORKSPACE"))
		}
		if pair, err := sessionreview.Open(rt).Load(o.ResourceID); err == nil {
			identity, err := a.resolveSessionIdentity(ctx, pair.Reviewer.Session)
			if err != nil || identity != "" {
				return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_REVIEW_WORKSPACE"))
			}
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		path, err := filepath.EvalSymlinks(o.Intent.Path)
		if err != nil {
			return nil, err
		}
		if filepath.Clean(path) != filepath.Clean(o.Intent.Path) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		repo, err := a.WT.ResolveRepo(ctx, path)
		if err != nil {
			return nil, err
		}
		plan.Repo = repo.Root
		plan.Workspace, err = a.WT.LifecycleDetails(ctx, path)
		if err != nil {
			return nil, lifecycleFailure(err)
		}
		if plan.Workspace.External {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_PROTECTED"))
		}
	}
	return plan, nil
}

func (a *Handler) verifyDormantSessionAbsent(ctx context.Context, name string) error {
	identity, err := a.observeSessionIdentity(ctx, name, true)
	if err != nil {
		return err
	}
	if identity != "" {
		return lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
	}
	return nil
}

func (a *Handler) lifecycleStop(ctx context.Context, o life.Operation) (any, error) {
	if _, err := life.Result[lifecycleClosePlan](o, "inspect"); err != nil {
		return nil, err
	}
	rt := lifecycleRuntime(ctx)
	if stamp, dormant := strings.CutPrefix(o.Intent.SessionIdentity, dormantClosePrefix(o.ResourceID)); dormant {
		if err := a.verifyDormantSessionAbsent(ctx, o.ResourceID); err != nil {
			return nil, err
		}
		meta := sessmeta.New(rt.HomeDir)
		meta.DataDir = rt.DataDir
		err := meta.CloseDormant(o.ResourceID, stamp)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		return true, err
	}
	if conversations.IsNativeIdentity(o.Intent.SessionIdentity) || isAPIBackendIdentity(o.Intent.SessionIdentity) {
		return true, a.lifecycleStopNative(ctx, o.ResourceID, o.Intent.SessionIdentity)
	}
	return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED"))
}

func (a *Handler) lifecycleStopNative(ctx context.Context, name, identity string) error {
	if a.NativeBackend == nil {
		return lifecycleFailure(fmt.Errorf("LIFECYCLE_UNAVAILABLE"))
	}
	st, err := a.NativeBackend.Observe(ctx, name)
	if err == nil {
		if sessionStateIdentity(st) != identity ||
			(st.Status != sessionbackend.StatusAlive && st.Status != sessionbackend.StatusExited) {
			return lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		err = a.NativeBackend.Close(ctx, name)
	}
	if err != nil && !errors.Is(err, sessionbackend.ErrSessionNotFound) {
		return lifecycleFailure(fmt.Errorf("LIFECYCLE_STOP_UNCONFIRMED: %w", err))
	}
	rt := lifecycleRuntime(ctx)
	meta := sessmeta.New(rt.HomeDir)
	meta.DataDir = rt.DataDir
	return meta.OnKill(name)
}

func (a *Handler) lifecycleSeal(ctx context.Context, o life.Operation) (any, error) {
	if o.Intent.Mode == "keep" {
		return lifecycleSeal{}, nil
	}
	if o.Intent.Mode == "discard" && o.Intent.Snapshot == "" {
		plan, err := life.Result[lifecycleClosePlan](o, "inspect")
		if err != nil {
			return nil, err
		}
		return lifecycleSeal{Head: plan.Workspace.Head, Branch: plan.Workspace.Branch}, nil
	}
	state, err := a.WT.SnapshotState(ctx, o.Intent.Path)
	if err != nil {
		return nil, err
	}
	if state.Fingerprint != o.Intent.Snapshot {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_CHANGED"))
	}
	return sealedSnapshot(state), nil
}

func (a *Handler) lifecycleCommit(ctx context.Context, o life.Operation) (any, error) {
	if o.Intent.Mode != "merge" {
		return nil, nil
	}
	if o.Has("commit-intent") {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	seal, err := life.Result[lifecycleSeal](o, "seal")
	if err != nil {
		return nil, err
	}
	actual, err := a.WT.Snapshot(ctx, o.Intent.Path)
	if err != nil {
		return nil, err
	}
	if actual != seal.Snapshot {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_CHANGED"))
	}
	_, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error { o.Receipts["commit-intent"] = json.RawMessage(`true`); return nil })
	if err != nil {
		return nil, err
	}
	if err = a.WT.CommitAll(ctx, o.Intent.Path, "wip: prepare session cleanup "+o.ID); err != nil {
		return nil, err
	}
	state, err := a.WT.SnapshotState(ctx, o.Intent.Path)
	if err != nil {
		return nil, err
	}
	if state.FilesHash != seal.FilesHash || state.Branch != seal.Branch || !state.Clean {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_CHANGED"))
	}
	if state.Head != seal.Head {
		matches, e := a.WT.LifecycleCommitMatches(ctx, o.Intent.Path, seal.Head, "wip: prepare session cleanup "+o.ID)
		if e != nil {
			return nil, e
		}
		if !matches {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_CHANGED"))
		}
	}
	return sealedSnapshot(state), nil
}

func (a *Handler) lifecycleMerge(ctx context.Context, o life.Operation) (any, error) {
	if o.Intent.Mode != "merge" {
		return nil, nil
	}
	if o.Has("merge-intent") {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN"))
	}
	seal, err := life.Result[lifecycleSeal](o, "commit")
	if err != nil {
		return nil, err
	}
	actual, err := a.WT.Snapshot(ctx, o.Intent.Path)
	if err != nil {
		return nil, err
	}
	if actual != seal.Snapshot {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_CHANGED"))
	}
	_, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error { o.Receipts["merge-intent"] = json.RawMessage(`true`); return nil })
	if err != nil {
		return nil, err
	}
	strategy := o.Intent.Strategy
	if strategy == "" {
		strategy = "squash"
	}
	result, err := a.WT.Merge(ctx, worktree.MergeReq{Path: o.Intent.Path, Strategy: strategy, ExpectedHead: seal.Head})
	if err != nil {
		if strings.HasPrefix(err.Error(), "LIFECYCLE_RESULT_UNKNOWN") || ctx.Err() != nil {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_RESULT_UNKNOWN: %w", err))
		}
		// A returned conflict is known, unlike a process exit between merge and checkpoint.
		latest, e := a.Lifecycle.Get(o.ID)
		if e != nil {
			return nil, e
		}
		_, e = a.Lifecycle.Mutate(o.ID, latest.Revision, func(o *life.Operation) error { delete(o.Receipts, "merge-intent"); return nil })
		if e != nil {
			return nil, e
		}
		return nil, err
	}
	state, err := a.WT.SnapshotState(ctx, o.Intent.Path)
	if err != nil {
		return nil, err
	}
	if !state.Clean || state.UntrackedHash != seal.UntrackedHash || state.Branch != seal.Branch || state.Head != result.SourceOid || (strategy != "rebase" && state.FilesHash != seal.FilesHash) {
		return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_WORKSPACE_CHANGED"))
	}
	return struct {
		lifecycleSeal
		Merge worktree.MergeResp `json:"merge"`
	}{sealedSnapshot(state), result}, nil
}

func cleanupSeal(o life.Operation) (lifecycleSeal, error) {
	if o.Intent.Mode == "merge" {
		return life.Result[lifecycleSeal](o, "merge")
	}
	return life.Result[lifecycleSeal](o, "seal")
}

func (a *Handler) lifecycleRemove(ctx context.Context, o life.Operation) (any, error) {
	if o.Intent.Mode == "keep" {
		return nil, nil
	}
	seal, err := cleanupSeal(o)
	if err != nil {
		return nil, err
	}
	plan, err := life.Result[lifecycleClosePlan](o, "inspect")
	if err != nil {
		return nil, err
	}
	verify := func() (any, error) {
		complete, e := a.WT.RemovalComplete(ctx, plan.Repo, o.Intent.Path)
		if e != nil {
			return nil, e
		}
		if !complete {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_CLEANUP_INCOMPLETE"))
		}
		return true, nil
	}
	if _, err = os.Lstat(o.Intent.Path); os.IsNotExist(err) {
		// The removal intent pins the old directory. An absent path alone is not ownership proof.
		if !o.Has("remove-intent") {
			return nil, lifecycleFailure(fmt.Errorf("LIFECYCLE_IDENTITY_CHANGED"))
		}
		if complete, e := a.WT.RemovalComplete(ctx, plan.Repo, o.Intent.Path); e == nil && !complete {
			_ = a.WT.PruneNow(ctx, plan.Repo)
		}
		return verify()
	} else if err != nil {
		return nil, err
	}
	expectedSnapshot := seal.Snapshot
	if o.Has("remove-intent") {
		// A prior attempt may have already removed files or .git; skip re-checking the pre-removal snapshot.
		expectedSnapshot = ""
	} else {
		_, err = a.Lifecycle.Mutate(o.ID, o.Revision, func(o *life.Operation) error { o.Receipts["remove-intent"] = json.RawMessage(`true`); return nil })
		if err != nil {
			return nil, err
		}
	}
	if err = a.WT.Remove(ctx, worktree.RemoveReq{Path: o.Intent.Path, ExpectedSnapshot: expectedSnapshot, ForceWorktree: o.Intent.Mode == "discard"}); err != nil {
		return nil, lifecycleFailure(err)
	}
	return verify()
}

func (a *Handler) lifecycleDeleteBranch(ctx context.Context, o life.Operation) (any, error) {
	if o.Intent.Mode == "keep" || o.Intent.KeepBranch {
		return nil, nil
	}
	plan, err := life.Result[lifecycleClosePlan](o, "inspect")
	if err != nil {
		return nil, err
	}
	if plan.Workspace.Adopted || plan.Workspace.Branch == "" {
		return nil, nil
	}
	seal, err := cleanupSeal(o)
	if err != nil {
		return nil, err
	}
	force := o.Intent.Mode == "discard" || o.Intent.Strategy == "squash" || o.Intent.Strategy == ""
	if err = a.WT.DeleteLifecycleBranch(ctx, plan.Repo, plan.Workspace.Branch, seal.Head, force); err != nil {
		return nil, lifecycleFailure(err)
	}
	return true, nil
}

func (a *Handler) lifecycleTrace(ctx context.Context, o life.Operation) (any, error) {
	if o.Intent.Mode == "keep" {
		return nil, nil
	}
	plan, err := life.Result[lifecycleClosePlan](o, "inspect")
	if err != nil {
		return nil, err
	}
	action := "discarded"
	if o.Intent.Mode == "merge" {
		action = "merged"
	} else if plan.Workspace.MergedInto != "" {
		action = "cleaned"
	}
	a.Projects.Trace(project.TraceEntry{ID: o.ID, Repo: plan.Repo, Branch: plan.Workspace.Branch, HeadOid: plan.Workspace.Head, Base: plan.Workspace.Base, Action: action, Strategy: o.Intent.Strategy, MergedInto: plan.Workspace.MergedInto, MergedKind: plan.Workspace.MergedKind})
	return true, nil
}

func sealedSnapshot(state worktree.LifecycleSnapshot) lifecycleSeal {
	return lifecycleSeal{Snapshot: state.Fingerprint, FilesHash: state.FilesHash, UntrackedHash: state.UntrackedHash, Head: state.Head, Branch: state.Branch}
}
