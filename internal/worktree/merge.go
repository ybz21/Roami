package worktree

import (
	"context"
	"fmt"
	"log"
	"path/filepath"
	"strings"
	"time"
)

// ── Merge ────────────────────────────────────────────────

type MergeReq struct {
	Path         string `json:"path"`
	Strategy     string `json:"strategy"` // merge | squash | rebase
	ExpectedHead string `json:"expectedHead,omitempty"`
	RequireClean bool   `json:"-"`
}

type MergeResp struct {
	SourceOid string `json:"sourceOid"`
	Strategy  string `json:"strategy"`
	Base      string `json:"base"`
	MergedOid string `json:"mergedOid"`
}

// CommitAll 把 worktree 里全部改动（含未跟踪）提交为一笔；无改动时为 no-op。
// 供 close-with-worktree 的「合并并删除」先落一笔 wip 用。
func (s *Service) CommitAll(ctx context.Context, path, msg string) error {
	if s.lifecycle != nil {
		if err := s.lifecycle.Check(ctx, "", path); err != nil {
			return err
		}
	}
	path = canonical(path)
	repo, err := s.ResolveRepo(ctx, path)
	if err != nil {
		return err
	}
	unlock, err := s.lock(ctx, repo)
	if err != nil {
		return err
	}
	defer unlock()
	if isClean(ctx, path) {
		return nil
	}
	if out, e := git(ctx, path, "add", "-A"); e != nil {
		return errf("GIT_ERROR", "add -A: %s", out)
	}
	if out, e := gitID(ctx, path, "commit", "--no-verify", "-m", msg); e != nil {
		return errf("COMMIT_FAILED", "%s", out)
	}
	return nil
}

func conflictFiles(ctx context.Context, dir string) []string {
	out, err := git(ctx, dir, "diff", "--name-only", "--diff-filter=U")
	if err != nil || strings.TrimSpace(out) == "" {
		return nil
	}
	return strings.Split(out, "\n")
}

func inProgress(ctx context.Context, dir string) string {
	for _, p := range []string{"rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD", "sequencer"} {
		gp, err := git(ctx, dir, "rev-parse", "--git-path", p)
		if err != nil {
			continue
		}
		if !filepath.IsAbs(gp) {
			gp = filepath.Join(dir, gp)
		}
		if pathExists(gp) {
			return p
		}
	}
	return ""
}

func isClean(ctx context.Context, dir string) bool {
	out, err := git(ctx, dir, "status", "--porcelain=v1")
	return err == nil && strings.TrimSpace(out) == ""
}

// baseSite 找 checkout 了 base 的 worktree；没有则建临时 integration worktree。
// 返回 (执行位路径, 清理函数, error)。
func (s *Service) baseSite(ctx context.Context, repo Repo, base string) (string, func(), error) {
	out, e := git(ctx, repo.Root, "worktree", "list", "--porcelain")
	if e != nil {
		return "", nil, errf("GIT_ERROR", "%s", out)
	}
	cur := ""
	for _, line := range strings.Split(out, "\n") {
		if p, ok := strings.CutPrefix(line, "worktree "); ok {
			cur = canonical(p)
		}
		if strings.TrimPrefix(line, "branch ") == "refs/heads/"+base && cur != "" {
			return cur, func() {}, nil
		}
	}
	// 临时 integration worktree（base 未被任何 worktree checkout 时才可能成功）
	tmp := filepath.Join(repo.Root, ".worktrees", fmt.Sprintf("_integr-%d", time.Now().UnixNano()))
	if out, e := git(ctx, repo.Root, "worktree", "add", "--", tmp, base); e != nil {
		return "", nil, errf("BASE_WORKTREE_NOT_FOUND", "base %q is not checked out anywhere and temp worktree failed: %s", base, out)
	}
	cleanup := func() {
		cleanupCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), DefaultRemoteBudget().LocalOverhead)
		defer cancel()
		if out, err := git(cleanupCtx, repo.Root, "worktree", "remove", "--force", "--", tmp); err != nil {
			log.Printf("worktree cleanup temp integration %s failed: %v (%s)", tmp, err, out)
		}
	}
	return tmp, cleanup, nil
}

func (s *Service) Merge(ctx context.Context, req MergeReq) (MergeResp, error) {
	if s.lifecycle != nil {
		if err := s.lifecycle.Check(ctx, "", req.Path); err != nil {
			return MergeResp{}, err
		}
	}
	path := canonical(req.Path)
	repo, err := s.ResolveRepo(ctx, path)
	if err != nil {
		return MergeResp{}, err
	}
	base, e := git(ctx, path, "config", "--worktree", "--get", "roam.baseref")
	if e != nil || strings.TrimSpace(base) == "" {
		return MergeResp{}, errf("BASE_UNKNOWN", "refusing to merge a worktree without recorded base")
	}
	base = strings.TrimSpace(base)
	srcBranch, e := git(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
	if e != nil || srcBranch == "HEAD" {
		return MergeResp{}, errf("DETACHED_HEAD", "source worktree is not on a branch")
	}

	unlock, err := s.lock(ctx, repo)
	if err != nil {
		return MergeResp{}, err
	}
	defer unlock()
	defer s.invalidate(repo)

	// 确认后漂移防护
	head, e := git(ctx, path, "rev-parse", "HEAD")
	if e != nil {
		return MergeResp{}, errf("GIT_ERROR", "rev-parse HEAD: %s", head)
	}
	if req.ExpectedHead != "" && !strings.HasPrefix(head, req.ExpectedHead) {
		return MergeResp{}, errf("HEAD_MOVED", "worktree HEAD changed since confirmation (expected %s, got %s)", req.ExpectedHead, head)
	}
	if p := inProgress(ctx, path); p != "" {
		return MergeResp{}, errf("OPERATION_IN_PROGRESS", "source worktree has %s in progress", p)
	}
	if req.RequireClean {
		status, err := git(ctx, path, "status", "--porcelain=v1")
		if err != nil {
			return MergeResp{}, errf("GIT_ERROR", "cannot verify source worktree status: %s", status)
		}
		if strings.TrimSpace(status) != "" {
			return MergeResp{}, errf("WORKTREE_DIRTY", "source worktree has uncommitted changes")
		}
	}

	site, cleanup, err := s.baseSite(ctx, repo, base)
	if err != nil {
		return MergeResp{}, err
	}
	defer cleanup()
	if p := inProgress(ctx, site); p != "" {
		return MergeResp{}, errf("OPERATION_IN_PROGRESS", "base worktree has %s in progress", p)
	}
	if !isClean(ctx, site) {
		return MergeResp{}, errf("BASE_DIRTY", "worktree holding %q has uncommitted changes; commit or stash there first", base)
	}

	conflictErr := func(stage string, files []string, out string, recovered bool) error {
		return &Err{Code: "MERGE_CONFLICT", Message: strings.TrimSpace(out), Extra: map[string]any{
			"stage": stage, "strategy": req.Strategy, "conflictFiles": files, "recovered": recovered,
		}}
	}

	switch req.Strategy {
	case "merge":
		if out, e := gitID(ctx, site, "merge", "--no-edit", "--", srcBranch); e != nil {
			files := conflictFiles(ctx, site)
			recovered := true
			if abortOut, abortErr := git(ctx, site, "merge", "--abort"); abortErr != nil {
				recovered = false
				log.Printf("worktree merge --abort in %s failed: %v (%s)", site, abortErr, abortOut)
			}
			return MergeResp{}, conflictErr("merge", files, out, recovered)
		}
	case "squash":
		if out, e := gitID(ctx, site, "merge", "--squash", "--", srcBranch); e != nil {
			files := conflictFiles(ctx, site)
			recovered := true
			if _, e2 := git(ctx, site, "merge", "--abort"); e2 != nil {
				if resetOut, resetErr := git(ctx, site, "reset", "--merge"); resetErr != nil {
					recovered = false
					log.Printf("worktree squash rollback reset --merge in %s failed: %v (%s)", site, resetErr, resetOut)
				}
			}
			return MergeResp{}, conflictErr("merge", files, out, recovered)
		}
		// Retrying cleanup after a successful squash has nothing left to commit.
		if !isClean(ctx, site) {
			if out, e := gitID(ctx, site, "commit", "--no-verify", "-m", fmt.Sprintf("squash: merge %s into %s (roam)", srcBranch, base)); e != nil {
				if resetOut, resetErr := git(ctx, site, "reset", "--merge"); resetErr != nil {
					log.Printf("worktree squash commit rollback reset --merge in %s failed: %v (%s)", site, resetErr, resetOut)
				}
				return MergeResp{}, errf("COMMIT_FAILED", "%s", out)
			}
		}
	case "rebase":
		// 第一步：在 source worktree 把 source rebase onto base
		if out, e := gitID(ctx, path, "rebase", "--", base); e != nil {
			files := conflictFiles(ctx, path)
			recovered := true
			if abortOut, abortErr := git(ctx, path, "rebase", "--abort"); abortErr != nil {
				recovered = false
				log.Printf("worktree rebase --abort in %s failed: %v (%s)", path, abortErr, abortOut)
			}
			return MergeResp{}, conflictErr("rebase", files, out, recovered)
		}
		// 第二步：base 快进到 source
		if out, e := git(ctx, site, "merge", "--ff-only", "--", srcBranch); e != nil {
			return MergeResp{}, errf("FF_FAILED", "base cannot fast-forward after rebase: %s", out)
		}
	default:
		return MergeResp{}, errf("BAD_STRATEGY", "unknown strategy %q (merge|squash|rebase)", req.Strategy)
	}
	merged, e := git(ctx, site, "rev-parse", "HEAD")
	if e != nil {
		return MergeResp{}, errf("LIFECYCLE_RESULT_UNKNOWN", "cannot confirm merged head: %s", merged)
	}
	sourceOid, e := git(ctx, path, "rev-parse", "HEAD")
	if e != nil {
		return MergeResp{}, errf("LIFECYCLE_RESULT_UNKNOWN", "cannot confirm source after merge")
	}
	return MergeResp{
		Strategy:  req.Strategy,
		Base:      base,
		MergedOid: strings.TrimSpace(merged),
		SourceOid: strings.TrimSpace(sourceOid),
	}, nil
}
