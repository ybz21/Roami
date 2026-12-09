package worktree

import (
	"context"
	"strings"
)

const LocalBaseUnavailable = "LIFECYCLE_WORKSPACE_LOCAL_BASE_UNAVAILABLE"

// LocalBase is a server-resolved snapshot. The lifecycle stores it before resuming.
type LocalBase struct {
	Base         string `json:"base"`
	BaseRef      string `json:"baseRef"`
	StartOid     string `json:"startOid"`
	Remote       string `json:"remote"`
	RemoteBranch string `json:"remoteBranch"`
}

func (s *Service) FindLocalBase(ctx context.Context, dir, base, remote string, failed RemoteFailure) (LocalBase, error) {
	repo, err := s.ResolveRepo(ctx, dir)
	if err != nil {
		return LocalBase{}, err
	}
	target, err := s.resolveBaseTarget(ctx, repo, strings.TrimSpace(base), strings.TrimSpace(remote))
	if err != nil {
		return LocalBase{}, err
	}
	if target.remote == "" || (failed.Remote != "" && failed.Remote != target.remote) {
		return LocalBase{}, errf(LocalBaseUnavailable, "the original remote is unavailable")
	}

	branch := target.branch
	if branch == "" {
		branch = failed.Branch
	}
	if branch == "" {
		prefix := "refs/remotes/" + target.remote + "/"
		symbol, _ := git(ctx, repo.Root, "symbolic-ref", prefix+"HEAD")
		if name, ok := strings.CutPrefix(symbol, prefix); ok {
			branch = name
		}
	}

	branches := []string{branch}
	if branch == "" {
		branches = []string{"main", "master"}
	}
	for _, branch := range branches {
		label := target.label
		if label == "" {
			label = branch
		}
		for _, ref := range []string{"refs/remotes/" + target.remote + "/" + branch, "refs/heads/" + label} {
			if _, err := git(ctx, repo.Root, "check-ref-format", ref); err != nil {
				continue
			}
			if oid, err := commitOID(ctx, repo, ref); err == nil {
				return LocalBase{Base: label, BaseRef: ref, StartOid: oid, Remote: target.remote, RemoteBranch: branch}, nil
			}
		}
	}
	return LocalBase{}, errf(LocalBaseUnavailable, "no usable local branch or remote-tracking ref")
}

func (s *Service) CreateFromLocalBase(ctx context.Context, req CreateReq, snapshot LocalBase) (CreateResp, error) {
	req.localBase = &snapshot
	return s.create(ctx, req, nil)
}
