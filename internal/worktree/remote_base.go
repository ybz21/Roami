package worktree

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"strings"
)

// PreparedBase lets callers share a fetched commit without accepting a client-supplied OID.
type PreparedBase struct {
	repo, base, remote, remoteBranch, oid string
	localRef                              string
}

type baseTarget struct {
	label, localBranch, remote, branch, url string
}

func (s *Service) PrepareBase(ctx context.Context, dir, base, remote string) (PreparedBase, error) {
	repo, err := s.ResolveRepo(ctx, dir)
	if err != nil {
		return PreparedBase{}, err
	}
	return s.freshBase(ctx, repo, strings.TrimSpace(base), strings.TrimSpace(remote), false)
}

func (s *Service) CreateFromBase(ctx context.Context, req CreateReq, prepared PreparedBase) (CreateResp, error) {
	return s.create(ctx, req, &prepared)
}

func (s *Service) resolveBaseTarget(ctx context.Context, repo Repo, base, remote string) (baseTarget, error) {
	t := baseTarget{label: base, localBranch: base, remote: remote, branch: base}
	if t.localBranch == "" {
		t.localBranch = s.defaultBase(ctx, repo)
	}
	if t.remote == "" && t.localBranch != "" {
		if upstream, err := git(ctx, repo.Root, "config", "--get", "branch."+t.localBranch+".remote"); err == nil && upstream != "." {
			t.remote = upstream
			if base != "" {
				if merge, err := git(ctx, repo.Root, "config", "--get", "branch."+base+".merge"); err == nil {
					t.branch = strings.TrimPrefix(merge, "refs/heads/")
				}
			}
		}
	}
	if t.remote == "" {
		if _, err := git(ctx, repo.Root, "remote", "get-url", "--", "origin"); err == nil {
			t.remote = "origin"
		} else {
			names, err := git(ctx, repo.Root, "remote")
			if err != nil {
				return t, errf("REMOTE_UNRESOLVED", "cannot list remotes")
			}
			all := strings.Fields(names)
			switch len(all) {
			case 0:
				t.label, t.branch = t.localBranch, t.localBranch
				return t, nil
			case 1:
				t.remote = all[0]
			default:
				return t, errf("REMOTE_REQUIRED", "select a remote before creating a task worktree")
			}
		}
	}
	if strings.HasPrefix(t.remote, "-") {
		return t, errf("BAD_BASE", "invalid remote")
	}
	url, err := git(ctx, repo.Root, "remote", "get-url", "--", t.remote)
	if err != nil {
		return t, errf("REMOTE_UNRESOLVED", "unknown remote %q", t.remote)
	}
	t.url = url
	return t, nil
}

func commitOID(ctx context.Context, repo Repo, ref string) (string, error) {
	return git(ctx, repo.Root, "rev-parse", "--verify", "--end-of-options", ref+"^{commit}")
}

func (s *Service) freshBase(ctx context.Context, repo Repo, base, remote string, refreshHead bool) (PreparedBase, error) {
	target, err := s.resolveBaseTarget(ctx, repo, base, remote)
	if err != nil {
		return PreparedBase{}, err
	}
	if target.remote == "" {
		ref := "refs/heads/" + target.branch
		if _, err := git(ctx, repo.Root, "check-ref-format", ref); err != nil {
			return PreparedBase{}, errf("BAD_BASE", "invalid local branch %q", target.branch)
		}
		oid, err := commitOID(ctx, repo, ref)
		if err != nil {
			return PreparedBase{}, errf("BAD_BASE", "cannot resolve local branch %q", target.branch)
		}
		return PreparedBase{repo: repo.CommonDir, base: target.label, oid: oid}, nil
	}
	key := remoteHeadKey{commonDir: repo.CommonDir, remote: target.remote, url: target.url}
	if target.branch == "" {
		target.branch, err = s.remoteHead(ctx, repo, key, refreshHead)
		if err != nil {
			return PreparedBase{}, err
		}
		target.label = target.branch
	}
	if _, err := git(ctx, repo.Root, "check-ref-format", "refs/heads/"+target.branch); err != nil {
		return PreparedBase{}, errf("BAD_BASE", "invalid branch %q", target.branch)
	}
	budget := DefaultRemoteBudget()
	result := s.remoteFetches.DoChan(key.flightKey()+"\x00"+target.branch, func() (any, error) {
		// A caller leaving the flight must not cancel another caller's fetch.
		flight, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget.fetchTimeout()+budget.LocalOverhead)
		defer cancel()
		return fetchBaseOID(flight, repo, target, budget)
	})
	oid, err := awaitRemote(ctx, result)
	return PreparedBase{repo: repo.CommonDir, base: target.label, remote: target.remote, remoteBranch: target.branch, oid: oid}, err
}

func fetchBaseOID(ctx context.Context, repo Repo, target baseTarget, budget RemoteBudget) (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	ref := "refs/roami/prepares/" + hex.EncodeToString(random[:])
	defer func() {
		cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), budget.LocalOverhead)
		defer cancel()
		_, _ = git(cleanup, repo.Root, "update-ref", "-d", ref)
	}()
	trackingRef := "refs/remotes/" + target.remote + "/" + target.branch
	previous, _ := git(ctx, repo.Root, "rev-parse", "--verify", "--quiet", trackingRef)
	_, err := gitRemote(ctx, repo.Root, target.remote, target.branch, budget.FetchAttempts, budget.FetchAttemptTimeout,
		"fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--no-auto-maintenance", "--refmap=", "--",
		target.remote, "+refs/heads/"+target.branch+":"+ref)
	if err != nil {
		return "", err
	}
	oid, err := commitOID(ctx, repo, ref)
	if err != nil {
		return "", remoteFailure(target.remote, target.branch, "fetch", "remote_ref", "fetched ref is not a commit")
	}
	// Preserve a concurrent tracking update while handing this caller the exact commit it fetched.
	if out, err := git(ctx, repo.Root, "update-ref", trackingRef, oid, previous); err != nil {
		current, _ := git(ctx, repo.Root, "rev-parse", "--verify", "--quiet", trackingRef)
		if current == previous || ctx.Err() != nil {
			return "", errf("GIT_ERROR", "update tracking ref: %s", out)
		}
	}
	return oid, nil
}
