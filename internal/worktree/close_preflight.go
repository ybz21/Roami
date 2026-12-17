package worktree

import "context"

// ClosePreflight reuses proven local merge evidence; unknown branches fetch only their base.
func (s *Service) ClosePreflight(ctx context.Context, path string) (Worktree, error) {
	repo, w, target, targetOID, err := s.inspectCloseWorktree(ctx, path)
	if err != nil || w.MergedInto != "" || w.Base == "" || w.Head == w.StartOid {
		return w, err
	}
	if _, err := git(ctx, path, "remote", "get-url", "origin"); err != nil {
		return w, nil
	}
	timeout := DefaultRemoteBudget().SyncTimeout
	// No branch enumeration or sibling worktree inspection is needed to verify this base.
	_, _ = gitRemote(ctx, path, "origin", w.Base, 1, timeout, "fetch", "--no-tags", "--no-write-fetch-head",
		"--no-recurse-submodules", "--no-auto-maintenance", "--refmap=", "origin", "+refs/heads/"+w.Base+":refs/remotes/origin/"+w.Base)
	afterTarget, afterOID := resolveMergeTarget(ctx, path, w.Base)
	if afterTarget == target && afterOID == targetOID && afterOID != "" {
		return w, nil
	}
	if repo.CommonDir != "" {
		s.invalidate(repo)
	}
	_, w, _, _, err = s.inspectCloseWorktree(ctx, path)
	return w, err
}

// VerifyMerged performs an explicit single-worktree authoritative merge check and joins sessions.
// When a squash merge is newly confirmed, it invalidates the repository list cache so subsequent
// lightweight list reads immediately reflect the cached OID merge proof.
func (s *Service) VerifyMerged(ctx context.Context, path string) (Worktree, error) {
	w, err := s.ClosePreflight(ctx, path)
	if err != nil {
		return Worktree{}, err
	}
	if w.MergedInto != "" && w.MergedKind == "squash" {
		if repo, repoErr := s.ResolveRepo(ctx, path); repoErr == nil {
			s.invalidate(repo)
		}
	}
	return s.joinSessions(ctx, []Worktree{w})[0], nil
}

func (s *Service) inspectCloseWorktree(ctx context.Context, path string) (Repo, Worktree, string, string, error) {
	repo, w, err := s.lifecycleDetailsWithRepo(ctx, path)
	if err != nil {
		return repo, w, "", "", err
	}
	target, targetOID, err := s.enrichWorktreeFull(ctx, &w, remoteState{}, repo.CommonDir, false)
	return repo, w, target, targetOID, err
}
