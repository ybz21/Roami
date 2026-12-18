package worktree

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ── Create ───────────────────────────────────────────────

type CreateReq struct {
	localBase         *LocalBase
	RefreshRemoteHead bool   `json:"-"`
	ExpectedPath      string `json:"-"`
	OperationID       string `json:"-"`
	Dir               string `json:"dir"`
	Branch            string `json:"branch"` // 空 = 旧时间戳行为（兼容）
	Base              string `json:"base"`   // 空 = 仓库默认分支
	Remote            string `json:"remote"` // 非空则先 fetch remote base
	// Dirname keeps session worktree paths stable across branch renames.
	Dirname string `json:"dirname"`
	// Existing = Branch 指的是一条**已存在的本地分支**：检出它，不新建分支。
	// 「已有」于是不只有 worktree：手上那条还没工作区的分支，也能直接开一个进去接着干。
	Existing bool `json:"existing"`
}

type CreateResp struct {
	Path        string `json:"path"`
	Branch      string `json:"branch"`
	Base        string `json:"base"`
	StartOid    string `json:"startOid"`
	BaseSource  string `json:"baseSource,omitempty"`
	BaseRef     string `json:"baseRef,omitempty"`
	StaleRemote bool   `json:"staleRemote,omitempty"`
}

var slugRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func pathSlug(branch string) string {
	s := slugRe.ReplaceAllString(strings.ReplaceAll(branch, "/", "-"), "-")
	s = strings.Trim(s, "-.")
	if s == "" {
		s = "wt"
	}
	return s
}

func (s *Service) Create(ctx context.Context, req CreateReq) (CreateResp, error) {
	return s.create(ctx, req, nil)
}

func (s *Service) create(ctx context.Context, req CreateReq, prepared *PreparedBase) (CreateResp, error) {
	if s.lifecycle != nil {
		if err := s.lifecycle.Check(ctx, "", req.Dir); err != nil {
			return CreateResp{}, err
		}
	}
	repo, err := s.ResolveRepo(ctx, req.Dir)
	if err != nil {
		return CreateResp{}, err
	}
	if out, e := git(ctx, repo.Root, "rev-parse", "--verify", "HEAD"); e != nil {
		return CreateResp{}, errf("EMPTY_REPO", "repository has no commits yet: %s", out)
	}

	base := strings.TrimSpace(req.Base)
	if req.Existing && base == "" {
		base = s.defaultBase(ctx, repo)
		if base == "" {
			return CreateResp{}, errf("BASE_UNRESOLVED", "cannot determine existing branch base")
		}
	}
	reserved := filepath.Join(repo.Root, ".worktrees", pathSlug(req.Dirname))
	if req.ExpectedPath != "" && canonical(req.ExpectedPath) != canonical(reserved) {
		return CreateResp{}, errf("LIFECYCLE_IDENTITY_CHANGED", "reserved workspace moved")
	}
	// Reconcile a completed checkout even if the remote is now offline.
	if req.OperationID != "" && pathExists(reserved) {
		unlock, err := s.lock(ctx, repo)
		if err != nil {
			return CreateResp{}, err
		}
		result, err := recoverCreation(ctx, reserved, req.OperationID)
		unlock()
		if err != nil || result.Path != "" {
			return result, err
		}
	}

	var startOid string
	var chosen PreparedBase
	if !req.Existing {
		switch {
		case req.localBase != nil:
			snapshot := req.localBase
			oid, e := commitOID(ctx, repo, snapshot.StartOid)
			if e != nil || oid == "" || oid != snapshot.StartOid || snapshot.BaseRef == "" {
				return CreateResp{}, errf(LocalBaseUnavailable, "the approved local commit is unavailable")
			}
			chosen = PreparedBase{
				repo:         repo.CommonDir,
				base:         snapshot.Base,
				remote:       snapshot.Remote,
				remoteBranch: snapshot.RemoteBranch,
				oid:          oid,
				localRef:     snapshot.BaseRef,
			}
		case prepared != nil:
			if prepared.repo != repo.CommonDir || prepared.oid == "" {
				return CreateResp{}, errf("BAD_BASE", "prepared base belongs to another repository")
			}
			chosen = *prepared
		default:
			chosen, err = s.freshBase(ctx, repo, base, strings.TrimSpace(req.Remote), req.RefreshRemoteHead)
			if err != nil {
				return CreateResp{}, err
			}
		}
		startOid, base = chosen.oid, chosen.base
	}

	unlock, err := s.lock(ctx, repo)
	if err != nil {
		return CreateResp{}, err
	}
	defer unlock()
	defer s.invalidate(repo)
	if req.OperationID != "" {
		if result, err := recoverCreation(ctx, reserved, req.OperationID); err != nil || result.Path != "" {
			return result, err
		}
	}

	branch := strings.TrimSpace(req.Branch)
	finalBranch := branch
	if req.Existing {
		// 收养：分支必须已存在、且没被别处检出（git 本就不许一条分支同时检出两次，
		// 先自己查一遍是为了给出「谁占着」而不是一句 git 报错）。校验放锁内，
		// 免得两个请求同时收养同一条分支。
		if branch == "" {
			return CreateResp{}, errf("BAD_BRANCH", "existing branch name required")
		}
		if !branchExists(ctx, repo, branch) {
			return CreateResp{}, errf("BAD_BRANCH", "no such local branch: %s", branch)
		}
		if p := branchWorktree(ctx, repo, branch); p != "" {
			return CreateResp{}, &Err{
				Code:    "BRANCH_CHECKED_OUT",
				Message: "branch is already checked out at " + p,
				Extra:   map[string]any{"branch": branch, "path": p},
			}
		}
		// 起点记「与 base 的分叉点」而不是分支尖端：面板的 ahead / ownWork 都以
		// StartOid 为基准，记成尖端的话分支上已有的提交会被算成「没干过活」。
		if out, e := git(ctx, repo.Root, "merge-base", base, branch); e == nil {
			startOid = strings.TrimSpace(out)
		}
		if startOid == "" {
			out, e := git(ctx, repo.Root, "rev-parse", "--verify", "--end-of-options", branch+"^{commit}")
			if e != nil {
				return CreateResp{}, errf("BAD_BRANCH", "cannot resolve %s: %s", branch, out)
			}
			startOid = out
		}
	} else {
		legacy := branch == ""
		if legacy {
			now := time.Now()
			branch = "_" + now.Format("20060102150405") + fmt.Sprintf("%03d", now.Nanosecond()/1e6)
		} else {
			if out, e := git(ctx, repo.Root, "check-ref-format", "--branch", branch); e != nil {
				return CreateResp{}, errf("BAD_BRANCH", "invalid branch name %q: %s", branch, out)
			}
		}
		// 锁内分配最终 branch/path（冲突加序号后缀）
		finalBranch = branch
		for i := 2; branchExists(ctx, repo, finalBranch) && i < 100; i++ {
			finalBranch = fmt.Sprintf("%s-%d", branch, i)
		}
		if branchExists(ctx, repo, finalBranch) {
			return CreateResp{}, errf("BRANCH_TAKEN", "cannot allocate branch name from %q", branch)
		}
	}
	wtDir := filepath.Join(repo.Root, ".worktrees")
	if err := os.MkdirAll(wtDir, 0o755); err != nil {
		return CreateResp{}, errf("MKDIR_FAILED", "%v", err)
	}
	slug := pathSlug(finalBranch)
	if d := strings.TrimSpace(req.Dirname); d != "" {
		slug = pathSlug(d)
	}
	path := filepath.Join(wtDir, slug)
	for i := 2; pathExists(path) && i < 100; i++ {
		if req.OperationID != "" {
			return CreateResp{}, errf("LIFECYCLE_IDENTITY_CHANGED", "reserved worktree path is occupied")
		}
		path = filepath.Join(wtDir, fmt.Sprintf("%s-%d", slug, i))
	}

	add := []string{"worktree", "add", "--no-track", "-b", finalBranch, "--", path, startOid}
	if req.Existing {
		add = []string{"worktree", "add", "--", path, finalBranch} // 检出既有分支，不新建
	}
	if out, e := git(ctx, repo.Root, add...); e != nil {
		return CreateResp{}, errf("WORKTREE_ADD_FAILED", "%s", out)
	}
	// 身份写进 git：worktree-local config（先在 common 配置启用扩展）
	if out, err := git(ctx, repo.Root, "config", "extensions.worktreeConfig", "true"); err != nil {
		rollbackWorktree(ctx, repo, path, finalBranch, !req.Existing)
		return CreateResp{}, errf("CONFIG_FAILED", "enable worktree config: %s", out)
	}
	ident := map[string]string{
		"roam.baseref":   base,
		"roam.startoid":  startOid,
		"roam.createdby": "roam",
		"roam.createdat": time.Now().Format(time.RFC3339),
	}
	result := CreateResp{Path: path, Branch: finalBranch, Base: base, StartOid: startOid}
	if chosen.localRef != "" {
		result.BaseSource, result.BaseRef, result.StaleRemote = "local-cache", chosen.localRef, true
		ident["roam.local-baseref"] = chosen.localRef
	}
	if !req.Existing {
		ident["roam.baseremote"] = chosen.remote
		ident["roam.remote-baseref"] = chosen.remoteBranch
	}
	if req.Existing {
		ident["roam.adopted"] = "1" // 分支不是我们建的：收尾时别顺手删掉它
	}
	writeIdentity := func() error {
		for k, v := range ident {
			if out, err := git(ctx, path, "config", "--worktree", k, v); err != nil {
				return errf("CONFIG_FAILED", "git config --worktree %s: %s", k, out)
			}
		}
		// A replay can trust the owner marker only after all provenance has been written.
		if req.OperationID != "" {
			if out, err := git(ctx, path, "config", "--worktree", "roam.lifecycle-operation", req.OperationID); err != nil {
				return errf("CONFIG_FAILED", "git config lifecycle owner: %s", out)
			}
		}
		return nil
	}
	if err := writeIdentity(); err != nil {
		rollbackWorktree(ctx, repo, path, finalBranch, !req.Existing)
		return CreateResp{}, err
	}
	if err := s.ensureExclude(repo); err != nil {
		rollbackWorktree(ctx, repo, path, finalBranch, !req.Existing)
		return CreateResp{}, errf("EXCLUDE_WRITE_FAILED", "%v", err)
	}
	return result, nil
}

func recoverCreation(ctx context.Context, path, operationID string) (CreateResp, error) {
	if !pathExists(path) {
		return CreateResp{}, nil
	}
	owner, err := git(ctx, path, "config", "--worktree", "--get", "roam.lifecycle-operation")
	if err != nil || owner != operationID {
		return CreateResp{}, errf("LIFECYCLE_IDENTITY_CHANGED", "reserved worktree path is already occupied")
	}
	branch, err := git(ctx, path, "symbolic-ref", "--short", "HEAD")
	if err != nil {
		return CreateResp{}, err
	}
	base, baseErr := git(ctx, path, "config", "--worktree", "--get", "roam.baseref")
	start, startErr := git(ctx, path, "config", "--worktree", "--get", "roam.startoid")
	if baseErr != nil || startErr != nil || base == "" || start == "" {
		return CreateResp{}, errf("LIFECYCLE_RESULT_UNKNOWN", "worktree preparation was interrupted")
	}
	result := CreateResp{Path: path, Branch: branch, Base: base, StartOid: start}
	if ref, err := git(ctx, path, "config", "--worktree", "--get", "roam.local-baseref"); err == nil && ref != "" {
		result.BaseSource, result.BaseRef, result.StaleRemote = "local-cache", ref, true
	}
	return result, nil
}

func branchExists(ctx context.Context, repo Repo, name string) bool {
	_, err := git(ctx, repo.Root, "show-ref", "--verify", "--quiet", "refs/heads/"+name)
	return err == nil
}

// branchWorktree 返回检出着该分支的 worktree 路径（含主仓库），没被检出则为空。
func branchWorktree(ctx context.Context, repo Repo, name string) string {
	out, err := git(ctx, repo.Root, "for-each-ref", "--format=%(worktreepath)", "refs/heads/"+name)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func pathExists(p string) bool { _, err := os.Stat(p); return err == nil }

// ensureExclude 幂等追加 /.worktrees/ 到 common git dir 的 info/exclude。
func (s *Service) ensureExclude(repo Repo) error {
	const line = "/.worktrees/"
	p := filepath.Join(repo.CommonDir, "info", "exclude")
	b, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("read git exclude: %w", err)
	}
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) == line {
			return nil
		}
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return fmt.Errorf("create git info directory: %w", err)
	}
	f, err := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("open git exclude: %w", err)
	}
	if len(b) > 0 && !strings.HasSuffix(string(b), "\n") {
		if _, err := f.WriteString("\n"); err != nil {
			_ = f.Close()
			return fmt.Errorf("write git exclude: %w", err)
		}
	}
	if _, err := f.WriteString(line + "\n"); err != nil {
		_ = f.Close()
		return fmt.Errorf("write git exclude: %w", err)
	}
	if err := f.Close(); err != nil {
		return fmt.Errorf("close git exclude: %w", err)
	}
	return nil
}

func rollbackWorktree(ctx context.Context, repo Repo, path, branch string, deleteBranch bool) {
	cleanup, cancel := context.WithTimeout(context.WithoutCancel(ctx), DefaultRemoteBudget().LocalOverhead)
	defer cancel()
	cleanupWorktree(cleanup, repo, path, branch, deleteBranch)
}

func cleanupWorktree(ctx context.Context, repo Repo, path, branch string, deleteBranch bool) {
	// Best-effort rollback after a failed creation.
	if out, err := git(ctx, repo.Root, "worktree", "remove", "--force", "--", path); err != nil {
		log.Printf("worktree rollback remove %s failed: %v (%s)", path, err, out)
	}
	if deleteBranch {
		if out, err := git(ctx, repo.Root, "branch", "-D", "--", branch); err != nil {
			log.Printf("worktree rollback delete branch %s failed: %v (%s)", branch, err, out)
		}
	}
}

// ── Remove / Prune ───────────────────────────────────────

type RemoveReq struct {
	ExpectedSnapshot  string `json:"-"`
	Path              string `json:"path"`
	ForceWorktree     bool   `json:"forceWorktree"`     // 脏也删
	DeleteBranch      bool   `json:"deleteBranch"`      // git branch -d
	ForceDeleteBranch bool   `json:"forceDeleteBranch"` // git branch -D（未合并也删）
	IgnoreSessions    bool   `json:"-"`                 // 组合编排内部用（已先杀会话）
}

func (s *Service) Remove(ctx context.Context, req RemoveReq) error {
	return s.remove(ctx, req, nil)
}

// RemoveMerged rechecks the confirmed checkout under the repository lock.
func (s *Service) RemoveMerged(ctx context.Context, path, branch, head string) (Worktree, error) {
	merged := Worktree{Branch: branch, Head: head}
	err := s.remove(ctx, RemoveReq{Path: path}, &merged)
	return merged, err
}

func (s *Service) remove(ctx context.Context, req RemoveReq, merged *Worktree) error {
	if s.lifecycle != nil {
		if err := s.lifecycle.Check(ctx, "", req.Path); err != nil {
			return err
		}
	}
	path := canonical(req.Path)
	repo, err := s.ResolveRepo(ctx, path)
	if err != nil {
		// 半删残缺态（10 §7 实测）：上次删除半路失败后 gitfile 已没，从 path 解析
		// 仓库必败。改从父目录解析，且必须仍在注册表里（worktree list 可见），
		// 才允许继续走删除（后面的 git remove 失败会落入 RemoveAll 兜底）。
		repo2, e2 := s.ResolveRepo(ctx, filepath.Dir(path))
		if e2 != nil || !s.isRegisteredWorktree(ctx, repo2, path) {
			return err
		}
		repo = repo2
	}
	if path == repo.Root {
		return errf("MAIN_WORKTREE", "refusing to remove the main worktree")
	}
	// Run heavy merge verification outside the repository lock against pinned commit OIDs,
	// then re-verify checkout, target ancestry, dirtiness, and session occupancy under the lock.
	var pre Worktree
	var preTarget, preTargetOID string
	if merged != nil {
		var preErr error
		pre, preErr = s.LifecycleDetails(ctx, path)
		if preErr != nil {
			return preErr
		}
		if pre.IdentityUnavailable {
			return errf("GIT_ERROR", "cannot verify worktree metadata")
		}
		if pre.External || pre.Head != merged.Head || pre.Branch != merged.Branch {
			return errf("WORKTREE_CHANGED", "worktree changed after confirmation")
		}
		preTarget, preTargetOID, preErr = s.enrichWorktreeFull(ctx, &pre, remoteState{}, repo.CommonDir, false)
		if preErr != nil {
			return preErr
		}
		if pre.MergedInto == "" {
			return errf("WORKTREE_NOT_MERGED", "worktree is no longer merged")
		}
	}
	if s.beforeRemoveLockHook != nil {
		s.beforeRemoveLockHook()
	}
	unlock, err := s.lock(ctx, repo)
	if err != nil {
		return err
	}
	defer unlock()
	defer s.invalidate(repo)
	if merged != nil {
		current, err := s.LifecycleDetails(ctx, path)
		if err != nil {
			return err
		}
		if current.IdentityUnavailable {
			return errf("GIT_ERROR", "cannot verify worktree metadata")
		}
		if current.External || current.Head != merged.Head || current.Branch != merged.Branch {
			return errf("WORKTREE_CHANGED", "worktree changed after confirmation")
		}
		lockedTarget, lockedTargetOID := resolveMergeTarget(ctx, path, current.Base)
		if pre.MergedInto == "" ||
			current.Head != pre.Head ||
			current.Base != pre.Base ||
			current.StartOid != pre.StartOid ||
			lockedTarget != preTarget ||
			lockedTargetOID == "" ||
			!isCommitAncestor(ctx, path, preTargetOID, lockedTargetOID) {
			return errf("WORKTREE_CHANGED", "worktree or merge target changed before lock; retry cleanup")
		}
		current.MergedInto = pre.MergedInto
		current.MergedKind = pre.MergedKind
		current.CommittedAhead = pre.CommittedAhead
		current.Behind = pre.Behind
		current.AheadUnique = pre.AheadUnique
		if len(s.joinSessions(ctx, []Worktree{current})[0].Sessions) > 0 {
			return errf("SESSIONS_INSIDE", "sessions are still using this worktree")
		}
		*merged = current
	}
	if req.ExpectedSnapshot != "" {
		actual, e := s.Snapshot(ctx, path)
		if e != nil {
			return e
		}
		if actual != req.ExpectedSnapshot {
			return errf("LIFECYCLE_WORKSPACE_CHANGED", "worktree changed after confirmation")
		}
	}

	// 占用检查：还有 session/pane 在里面默认禁止删
	if !req.IgnoreSessions {
		var inside []string
		for _, home := range s.nativeHomes(ctx) {
			if underPath(home.Home, path) {
				inside = append(inside, home.Name)
			}
		}
		if len(inside) > 0 {
			return &Err{Code: "SESSIONS_INSIDE", Message: "sessions are still using this worktree", Extra: map[string]any{"sessions": dedup(inside)}}
		}
	}
	var branch string
	if req.DeleteBranch || req.ForceDeleteBranch {
		wtTop, topErr := WorktreeRoot(ctx, path)
		if topErr != nil || wtTop != path {
			return errf("GIT_ERROR", "cannot resolve worktree branch: worktree git metadata missing at %s", path)
		}
		var err error
		branch, err = git(ctx, path, "rev-parse", "--abbrev-ref", "HEAD")
		if err != nil {
			return errf("GIT_ERROR", "cannot resolve worktree branch: %s", branch)
		}
	}
	if !req.ForceWorktree {
		st, err := git(ctx, path, "status", "--porcelain=v1")
		if err != nil && merged != nil {
			return errf("GIT_ERROR", "%s", st)
		}
		if strings.TrimSpace(st) != "" {
			dirty, untracked := 0, 0
			for _, l := range strings.Split(st, "\n") {
				if strings.HasPrefix(l, "??") {
					untracked++
				} else if strings.TrimSpace(l) != "" {
					dirty++
				}
			}
			return &Err{Code: "WORKTREE_DIRTY", Message: "worktree has uncommitted changes", Extra: map[string]any{"dirty": dirty, "untracked": untracked}}
		}
	}
	if merged != nil {
		head, headErr := s.Head(ctx, path)
		ref, refErr := lifecycleBranch(ctx, path)
		if headErr != nil || refErr != nil || head != merged.Head || strings.TrimPrefix(ref, "refs/heads/") != merged.Branch {
			return errf("WORKTREE_CHANGED", "worktree changed after confirmation")
		}
	}
	wasRegistered := req.ForceWorktree && s.isRegisteredWorktree(ctx, repo, path)
	args := []string{"worktree", "remove"}
	if req.ForceWorktree {
		args = append(args, "--force")
	}
	args = append(args, "--", path)
	if out, e := git(ctx, repo.Root, args...); e != nil {
		// git worktree remove may delete the admin registration before failing to unlink
		// read-only or concurrently written entries, so check registration before invoking it.
		if !wasRegistered {
			return errf("WORKTREE_REMOVE_FAILED", "%s", out)
		}
		if rmErr := os.RemoveAll(path); rmErr != nil {
			if errors.Is(rmErr, os.ErrPermission) {
				makeOwnedDirsWritable(path)
				rmErr = os.RemoveAll(path)
			}
			if rmErr != nil {
				return errf("WORKTREE_REMOVE_FAILED", "%s; fallback rm: %v", out, rmErr)
			}
		}
		if pruneOut, pruneErr := git(ctx, repo.Root, "worktree", "prune", "--expire", "now"); pruneErr != nil {
			return errf("WORKTREE_REMOVE_FAILED", "%s; fallback prune: %s", out, pruneOut)
		}
	}
	if merged != nil && !merged.Adopted && merged.Branch != "" {
		ref := "refs/heads/" + merged.Branch
		checkedOut, err := git(ctx, repo.Root, "for-each-ref", "--format=%(worktreepath)", ref)
		if err != nil || checkedOut != "" {
			return errf("WORKTREE_BRANCH_RETAINED", "worktree removed; branch %q is still in use", merged.Branch)
		}
		// Keep a newer branch tip if another Git process moved it during removal.
		if out, err := git(ctx, repo.Root, "update-ref", "--no-deref", "-d", ref, merged.Head); err != nil {
			return errf("WORKTREE_BRANCH_RETAINED", "%s", out)
		}
	}
	if branch != "" && branch != "HEAD" {
		flag := "-d"
		if req.ForceDeleteBranch {
			flag = "-D"
		}
		if out, e := git(ctx, repo.Root, "branch", flag, "--", branch); e != nil {
			return &Err{Code: "BRANCH_NOT_MERGED", Message: strings.TrimSpace(out), Extra: map[string]any{"branch": branch, "worktreeRemoved": true}}
		}
	}
	return nil
}

// isRegisteredWorktree 校验 path 是本仓库注册的 linked worktree（含半删残缺态——
// gitfile 没了注册表还在时 worktree list 依然列出）。RemoveAll 兜底前的安全闸。
func (s *Service) isRegisteredWorktree(ctx context.Context, repo Repo, path string) bool {
	_, ok := s.registeredWorktree(ctx, repo, path)
	return ok
}

func (s *Service) registeredWorktree(ctx context.Context, repo Repo, path string) (Worktree, bool) {
	out, err := git(ctx, repo.Root, "worktree", "list", "--porcelain")
	if err != nil {
		return Worktree{}, false
	}
	var cur *Worktree
	match := func() (Worktree, bool) {
		if cur != nil && cur.Path == path && cur.Path != repo.Root {
			return *cur, true
		}
		return Worktree{}, false
	}
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			if w, ok := match(); ok {
				return w, true
			}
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
	return match()
}

func (s *Service) Prune(ctx context.Context, dir string) error {
	return s.prune(ctx, dir, false)
}

func (s *Service) PruneNow(ctx context.Context, dir string) error {
	return s.prune(ctx, dir, true)
}

func (s *Service) prune(ctx context.Context, dir string, now bool) error {
	repo, err := s.ResolveRepo(ctx, dir)
	if err != nil {
		return err
	}
	unlock, err := s.lock(ctx, repo)
	if err != nil {
		return err
	}
	defer unlock()
	defer s.invalidate(repo)
	args := []string{"worktree", "prune"}
	if now {
		args = append(args, "--expire", "now")
	}
	if out, e := git(ctx, repo.Root, args...); e != nil {
		return errf("PRUNE_FAILED", "%s", out)
	}
	return nil
}

// makeOwnedDirsWritable restores owner rwx on read-only directories (e.g. Go module caches)
// without following symlinks; directories owned by another user simply stay unchanged.
func makeOwnedDirsWritable(root string) {
	_ = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			if errors.Is(err, os.ErrPermission) {
				_ = os.Chmod(p, 0700)
			}
			return nil
		}
		if d.IsDir() {
			if info, e := d.Info(); e == nil && info.Mode().Perm()&0700 != 0700 {
				_ = os.Chmod(p, info.Mode().Perm()|0700)
			}
		}
		return nil
	})
}

func dedup(in []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range in {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}
