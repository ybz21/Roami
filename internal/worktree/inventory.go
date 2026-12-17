package worktree

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sync/errgroup"
)

// ── List ─────────────────────────────────────────────────

// List shares 3-second Git snapshots and joins current sessions for each caller.
func (s *Service) List(ctx context.Context, dir string) ([]Worktree, error) {
	repo, err := s.ResolveRepo(ctx, dir)
	if err != nil {
		return nil, err
	}
	_, list, err := s.listInventory(ctx, dir, repo, 0)
	if err != nil {
		return nil, err
	}
	for i := range list {
		if list[i].StatusUnavailable {
			list[i].Dirty, list[i].Untracked = 0, 0
		}
	}
	return list, nil
}

// ListWithRepo may return the last inventory alongside a failed observation.
func (s *Service) ListWithRepo(ctx context.Context, dir string) (Repo, []Worktree, error) {
	return s.ListWithRepoTTL(ctx, dir, 0)
}

// ListWithRepoTTL behaves like ListWithRepo but lets callers (e.g. cold/archived projects)
// accept a longer cache age unless Service.ListCacheTTL is explicitly configured.
func (s *Service) ListWithRepoTTL(ctx context.Context, dir string, maxAge time.Duration) (Repo, []Worktree, error) {
	if err := ctx.Err(); err != nil {
		return s.previousInventory(ctx, dir, Repo{}, err)
	}
	dir = filepath.Clean(dir)
	common, err := repoCommonDir(ctx, dir)
	if err != nil {
		if gitErr, ok := err.(*Err); ok && gitErr.Code == "NOT_GIT_REPO" {
			return Repo{}, nil, err
		}
		return s.previousInventory(ctx, dir, Repo{}, err)
	}
	return s.listInventory(ctx, dir, Repo{CommonDir: common}, maxAge)
}

func (s *Service) listInventory(ctx context.Context, dir string, repo Repo, maxAge time.Duration) (Repo, []Worktree, error) {
	for ctx.Err() == nil {
		s.mu.Lock()
		entry := s.cache[repo.CommonDir]
		ttl := s.ListCacheTTL
		if ttl <= 0 {
			if maxAge > 0 {
				ttl = maxAge
			} else {
				ttl = listCacheTTL
			}
		}
		if entry == nil || (!entry.at.IsZero() && (entry.err != nil || time.Since(entry.at) >= ttl)) {
			var previous []Worktree
			if entry != nil {
				previous = entry.data
			}
			refreshCtx, cancel := context.WithTimeout(context.Background(), listRefreshTimeout)
			entry = &listCache{data: previous, done: make(chan struct{}), cancel: cancel}
			s.cache[repo.CommonDir] = entry
			go s.refreshList(refreshCtx, dir, repo.CommonDir, entry, previous)
		}
		s.mu.Unlock()

		select {
		case <-ctx.Done():
			return s.previousInventory(ctx, dir, repo, ctx.Err())
		case <-entry.done:
		}
		s.mu.Lock()
		current := s.cache[repo.CommonDir] == entry
		s.mu.Unlock()
		if !current {
			continue
		}
		if len(entry.data) > 0 {
			repo.Root = entry.data[0].Path
		}
		return repo, s.joinSessions(ctx, entry.data), entry.err
	}
	return s.previousInventory(ctx, dir, repo, ctx.Err())
}

func (s *Service) previousInventory(ctx context.Context, dir string, repo Repo, err error) (Repo, []Worktree, error) {
	s.mu.Lock()
	var previous []Worktree
	if repo.CommonDir != "" {
		if entry := s.cache[repo.CommonDir]; entry != nil {
			previous = entry.data
		}
	} else {
		dir = filepath.Clean(dir)
		for commonDir, entry := range s.cache {
			if len(entry.data) > 0 && entry.data[0].Path == dir {
				repo.CommonDir = commonDir
				previous = entry.data
				break
			}
		}
	}
	s.mu.Unlock()
	if len(previous) != 0 {
		repo.Root = previous[0].Path
		// Project aggregation already attached its home snapshot before starting Git.
		if _, hasHomes := ctx.Value(sessionHomesKey{}).([]sessionHome); hasHomes || ctx.Err() == nil {
			return repo, s.joinSessions(ctx, previous), err
		}
	}
	return repo, nil, err
}

func (s *Service) refreshList(ctx context.Context, dir, commonDir string, entry *listCache, previous []Worktree) {
	defer entry.cancel()
	list, err := s.readList(ctx, dir, commonDir)
	if err != nil {
		list = previous
	} else {
		retainWorktreeStatus(list, previous)
	}
	s.mu.Lock()
	entry.at, entry.data, entry.err = time.Now(), list, err
	close(entry.done)
	s.mu.Unlock()
}

// Project counts can retain a failed observation for the same checkout and tip.
func retainWorktreeStatus(list, previous []Worktree) {
	var byPath map[string]Worktree
	for i := range list {
		w := &list[i]
		if !w.StatusUnavailable || len(previous) == 0 {
			continue
		}
		if byPath == nil {
			byPath = make(map[string]Worktree, len(previous))
			for _, old := range previous {
				byPath[old.Path] = old
			}
		}
		if old, ok := byPath[w.Path]; ok && !old.Prunable && w.Branch == old.Branch && w.Head == old.Head {
			w.Dirty, w.Untracked = old.Dirty, old.Untracked
		}
	}
}

func (s *Service) readList(ctx context.Context, dir, commonDir string) ([]Worktree, error) {
	out, e := git(ctx, dir, "worktree", "list", "--porcelain")
	if e != nil {
		return nil, errf("GIT_ERROR", "%s", out)
	}
	var list []Worktree
	var cur *Worktree
	flush := func() {
		if cur != nil {
			list = append(list, *cur)
			cur = nil
		}
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			flush()
			cur = &Worktree{Path: canonical(strings.TrimPrefix(line, "worktree "))}
		case cur == nil:
		case strings.HasPrefix(line, "HEAD "):
			cur.Head = strings.TrimPrefix(line, "HEAD ")
		case strings.HasPrefix(line, "branch "):
			cur.Branch = strings.TrimPrefix(strings.TrimPrefix(line, "branch "), "refs/heads/")
		case line == "locked" || strings.HasPrefix(line, "locked "):
			cur.Locked = true
		case line == "prunable" || strings.HasPrefix(line, "prunable "):
			cur.Prunable = true
		}
	}
	flush()
	if len(list) == 0 {
		return nil, errf("GIT_ERROR", "no worktree entries under %s", dir)
	}

	s.mu.Lock()
	rs := s.remote[commonDir]
	s.mu.Unlock()

	// 逐 worktree 的加工彼此独立（各写各的 w，rs 只读），并发跑：blade-agent 一个仓库 25 个
	// worktree、每个八九条 git，串行 1.7s，/projects 整个被它压着。并发上限 4：git 起进程不算重，
	// 但同一仓库的 index / packed-refs 锁会让更高的并发互相等
	var scans errgroup.Group
	scans.SetLimit(4)
	for i := range list {
		w := &list[i]
		w.IsMain = w.Path == list[0].Path
		if w.Prunable {
			continue
		}
		scans.Go(func() error {
			s.enrichWorktree(ctx, w, rs, commonDir)
			return nil
		})
	}
	if err := scans.Wait(); err != nil && ctx.Err() == nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return list, nil
}

// ── 远端同步（10 设计 §3）────────────────────────────────

type SyncResult struct {
	SyncedAt int64  `json:"syncedAt"`           // 最近一次成功观测（unix 秒）；0 = 从未成功
	Error    string `json:"error,omitempty"`    // 本次失败原因（判定沿用上次观测）
	NoRemote bool   `json:"noRemote,omitempty"` // 无 origin：纯本地仓库，无需同步
}

// Sync 轻量同步远端：一次 ls-remote 观测远端分支集合（S3 branch-gone 的数据源），
// 再 fetch 各 worktree 的合并目标分支（更新 origin/<base>，S1/S2 的对比对象）。
// 失败静默退化：保留上次观测、只记错误，绝不阻塞/弹凭据提示（GIT_TERMINAL_PROMPT=0
// + 硬超时兜底）。无 origin 的纯本地仓库直接短路。
func (s *Service) Sync(ctx context.Context, dir string) (SyncResult, error) {
	repo, err := s.ResolveRepo(ctx, dir)
	if err != nil {
		return SyncResult{}, err
	}
	// 断网或无远端时，后续检查也必须重新读取本地提交与未提交改动。
	defer s.invalidate(repo)
	if _, e := git(ctx, repo.Root, "remote", "get-url", "origin"); e != nil {
		return SyncResult{NoRemote: true}, nil
	}
	timeout := DefaultRemoteBudget().SyncTimeout
	nctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	prev := func() remoteState { s.mu.Lock(); defer s.mu.Unlock(); return s.remote[repo.CommonDir] }()
	fail := func(msg string) SyncResult {
		s.mu.Lock()
		s.remote[repo.CommonDir] = remoteState{at: prev.at, err: msg, heads: prev.heads}
		s.mu.Unlock()
		var at int64
		if !prev.at.IsZero() {
			at = prev.at.Unix()
		}
		return SyncResult{SyncedAt: at, Error: msg}
	}

	out, e := gitRemote(nctx, repo.Root, "origin", "", 1, timeout, "ls-remote", "--heads", "origin")
	if e != nil {
		return fail(e.Error()), nil
	}
	heads := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		if _, ref, ok := strings.Cut(line, "\t"); ok {
			if name := strings.TrimPrefix(ref, "refs/heads/"); name != ref {
				heads[strings.TrimSpace(name)] = true
			}
		}
	}

	// 合并目标 = 默认主干 ∪ 各 roam worktree 记录的 base（去重，且远端确有该分支）
	bases := map[string]bool{}
	if b := s.defaultBase(nctx, repo); b != "" {
		bases[b] = true
	}
	if list, e := s.List(nctx, dir); e == nil {
		for _, w := range list {
			if !w.IsMain && !w.External && w.Base != "" {
				bases[w.Base] = true
			}
		}
	}
	var refspecs []string
	for b := range bases {
		if heads[b] {
			refspecs = append(refspecs, "+refs/heads/"+b+":refs/remotes/origin/"+b)
		}
	}
	sort.Strings(refspecs)
	if len(refspecs) > 0 {
		args := append([]string{"fetch", "--no-tags", "--no-write-fetch-head", "--no-recurse-submodules", "--no-auto-maintenance", "--refmap=", "origin"}, refspecs...)
		if _, e := gitRemote(nctx, repo.Root, "origin", "", 1, timeout, args...); e != nil {
			return fail(e.Error()), nil
		}
	}

	now := time.Now()
	s.mu.Lock()
	s.remote[repo.CommonDir] = remoteState{at: now, heads: heads}
	s.mu.Unlock()
	return SyncResult{SyncedAt: now.Unix()}, nil
}
