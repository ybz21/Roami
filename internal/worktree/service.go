// Package worktree 是 Worktree 领域服务：独占一切 git worktree 操作
// （create/list/diff/merge/remove/prune + 仓库锁）。设计见
// docs/design/web/07-worktree.md §2.3——ttmux CLI 只管 session，不理解 worktree；
// HTTP handler 只做薄转发，编排（建 worktree→建会话→失败补偿）在上层组合 API。
//
// 硬规则（评审 P0/P1）：
//   - 仓库身份 = canonical git-common-dir；工作区写操作持 common-dir 级 flock，远端 refs 由 Git 原子更新。
//   - base 真相源写 worktree-local config（roam.baseref/startoid/createdby/createdat），
//     外部 worktree 无字段即 base=unknown，禁止一键合并。
//   - 最终 branch/path 在锁内分配；ref 输入过 check-ref-format / rev-parse --verify。
//   - merge 执行位 = checkout 了 base 的 worktree，找不到建临时 integration worktree；
//     三种 strategy 语义分开；冲突分别 abort 并返回 {stage, conflictFiles}。
//   - 读接口无写副作用（prune 显式）；ahead 指「未合并到 base」，与推送无关。
package worktree

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/metadb"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionlifecycle "github.com/ybz21/Roami/internal/session/lifecycle"
	"golang.org/x/sync/singleflight"
)

// ── 错误模型 ──────────────────────────────────────────────

type Err struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Extra   map[string]any `json:"extra,omitempty"`
}

func (e *Err) Error() string { return e.Code + ": " + e.Message }

func errf(code, format string, a ...any) *Err {
	return &Err{Code: code, Message: fmt.Sprintf(format, a...)}
}

// ── 服务与仓库解析 ────────────────────────────────────────

type Service struct {
	remoteHeads                    map[remoteHeadKey]*remoteHeadEntry
	remoteHeadReads, remoteFetches singleflight.Group
	lifecycle                      *sessionlifecycle.Store
	mu                             sync.Mutex
	cache                          map[string]*listCache // key: commonDir
	mergeProofs                    map[mergeProofKey]mergeProof
	onInvalidate                   func()
	beforeRemoveLockHook           func()
	remote                         map[string]remoteState // key: commonDir（Sync 的远端观测，进程内缓存）
	homes                          *homeStore             // session → 钉死的归属目录（见 sessionhome.go）
	nativeSessions                 func(context.Context) []sessionbackend.SessionSummary
	ListCacheTTL                   time.Duration // optional; defaults to 3s when <= 0
}

type listCache struct {
	at     time.Time
	data   []Worktree
	err    error
	done   chan struct{}
	cancel context.CancelFunc
}

// remoteState 一次 Sync 的远端观测（10 设计 §3/§4 S3）：heads = ls-remote 到的
// 远端分支集合，用于 branch-gone 判定；nil = 尚未成功观测，S3 静默退化不报 gone。
type remoteState struct {
	at    time.Time
	err   string
	heads map[string]bool
}

// New 建服务；db 直连可用时会话归属走 session_homes 表，否则退回 JSON，
// dataDir 也为空则纯内存（测试用）。生产由 api.New 传入。
func New(dataDir string, db *metadb.DB) *Service {
	var lifecycle *sessionlifecycle.Store
	if db.OK() {
		lifecycle = sessionlifecycle.New(db, db.Info().Path)
	}
	return &Service{
		remoteHeads: map[remoteHeadKey]*remoteHeadEntry{},
		cache:       map[string]*listCache{},
		mergeProofs: map[mergeProofKey]mergeProof{},
		remote:      map[string]remoteState{},
		homes:       newHomeStore(dataDir, db),
		lifecycle:   lifecycle,
	}
}

const (
	listCacheTTL       = 3 * time.Second
	listRefreshTimeout = time.Minute
)

// scrubGitEnv 去掉环境里的 GIT_*（GIT_DIR/GIT_INDEX_FILE/GIT_WORK_TREE…）：
// 进程若诞生于 git 钩子或被设置过这些变量，子进程 git 会被劫持到错误仓库。
func scrubGitEnv() []string {
	return gitcontext.ForDirectory(os.Environ())
}

func gitCommand(ctx context.Context, dir string, args ...string) *exec.Cmd {
	full := append([]string{"-C", dir, "-c", "core.quotepath=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(scrubGitEnv(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	return cmd
}

func git(ctx context.Context, dir string, args ...string) (string, error) {
	cmd := gitCommand(ctx, dir, args...)
	out, err := cmd.CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}

// gitID 同 git()，用于会产生提交的操作（merge/squash commit/rebase/wip commit）：
// 仓库连全局都没配 user.name/email 时（CI、裸机），注入 roam 机器身份兜底——
// 作者和提交者分别兜底，保留用户已配置的身份。
func gitID(ctx context.Context, dir string, args ...string) (string, error) {
	full := append([]string{"-C", dir, "-c", "core.quotepath=false"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(scrubGitEnv(), "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	for _, role := range []string{"AUTHOR", "COMMITTER"} {
		if _, err := git(ctx, dir, "var", "GIT_"+role+"_IDENT"); err != nil {
			cmd.Env = append(cmd.Env, "GIT_"+role+"_NAME=roam", "GIT_"+role+"_EMAIL=roam@localhost")
		}
	}
	out, err := cmd.CombinedOutput()
	return strings.TrimRight(string(out), "\n"), err
}

// Repo 是解析后的仓库身份。
type Repo struct {
	CommonDir string // canonical git-common-dir（仓库身份）
	Root      string // 主 worktree 根（common dir 的宿主）
}

func canonical(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		p = r
	}
	return filepath.Clean(p)
}

// ResolveRepo 从任意目录解析仓库身份。不能假设 root/.git 是目录
// （linked worktree / submodule 是 gitfile）。
func (s *Service) ResolveRepo(ctx context.Context, dir string) (Repo, error) {
	dir = filepath.Clean(dir)
	common, err := repoCommonDir(ctx, dir)
	if err != nil {
		return Repo{}, err
	}
	out, err := git(ctx, dir, "worktree", "list", "--porcelain")
	if err != nil {
		return Repo{}, errf("GIT_ERROR", "%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if root, ok := strings.CutPrefix(line, "worktree "); ok {
			return Repo{CommonDir: common, Root: canonical(root)}, nil
		}
	}
	return Repo{}, errf("NOT_GIT_REPO", "no worktree entries under %s", dir)
}

func repoCommonDir(ctx context.Context, dir string) (string, error) {
	if !filepath.IsAbs(dir) {
		return "", errf("BAD_PATH", "dir must be absolute: %s", dir)
	}
	common, err := git(ctx, dir, "rev-parse", "--git-common-dir")
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if _, statErr := os.Stat(dir); os.IsNotExist(statErr) || strings.Contains(common, "not a git repository") {
			return "", errf("NOT_GIT_REPO", "%s", common)
		}
		return "", errf("GIT_ERROR", "%s: %v", common, err)
	}
	if !filepath.IsAbs(common) {
		common = filepath.Join(dir, common)
	}
	return canonical(common), nil
}

// WorktreeRoot resolves the current checkout, preserving independence between linked worktrees.
func WorktreeRoot(ctx context.Context, directory string) (string, error) {
	if !filepath.IsAbs(directory) {
		return "", errf("BAD_PATH", "directory must be absolute")
	}
	root, err := git(ctx, directory, "rev-parse", "--show-toplevel")
	if err != nil {
		return "", errf("NOT_GIT_REPO", "%s", root)
	}
	return canonical(root), nil
}

// lock 持仓库级 flock；返回解锁函数。
func (s *Service) lock(ctx context.Context, repo Repo) (func(), error) {
	path := filepath.Join(repo.CommonDir, "roam-worktree.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return nil, errf("LOCK_FAILED", "%v", err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	var unlock func() error
	for {
		unlock, err = filelock.Lock(f, false, true)
		if err == nil {
			break
		}
		if !errors.Is(err, filelock.ErrWouldBlock) {
			_ = f.Close()
			return nil, errf("LOCK_FAILED", "%v", err)
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
	return func() {
		// Best-effort unlock on defer cleanup.
		_ = unlock()
		_ = f.Close()
	}, nil
}

// SetListInvalidation connects dependent read models before the service starts serving.
func (s *Service) SetListInvalidation(notify func()) { s.onInvalidate = notify }

func (s *Service) invalidate(repo Repo) {
	s.mu.Lock()
	if entry := s.cache[repo.CommonDir]; entry != nil {
		entry.cancel()
		delete(s.cache, repo.CommonDir)
	}
	s.mu.Unlock()
	if s.onInvalidate != nil {
		s.onInvalidate()
	}
}

// defaultBase reads local refs for branch lists, adoption and repositories without a remote default.
func (s *Service) defaultBase(ctx context.Context, repo Repo) string {
	if out, err := git(ctx, repo.Root, "symbolic-ref", "--short", "refs/remotes/origin/HEAD"); err == nil {
		if name := strings.TrimPrefix(strings.TrimSpace(out), "origin/"); branchExists(ctx, repo, name) {
			return name
		}
	}
	for _, name := range []string{"main", "master"} {
		if branchExists(ctx, repo, name) {
			return name
		}
	}

	return ""
}

// ── 数据模型 ─────────────────────────────────────────────

type SessRef struct {
	Session string `json:"session"`
	Primary bool   `json:"primary"` // 该会话的 active pane 是否落在此 worktree
	// Dormant 会话被机器重启带走了，但台账还认得它，点开即恢复。
	// 它照样算「这个 worktree 有人用着」——清掉目录，会话就再也恢复不出来了。
	Dormant bool `json:"dormant,omitempty"`
}

type Worktree struct {
	Path      string `json:"path"`
	Branch    string `json:"branch"` // 短名；detached 为空
	Head      string `json:"head"`
	IsMain    bool   `json:"isMain"`
	Base      string `json:"base"` // roam.baseref 短名；"" = unknown
	StartOid  string `json:"startOid,omitempty"`
	CreatedBy string `json:"createdBy,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	External  bool   `json:"external"` // 非 roam 创建（无 roam.* 字段）
	// Adopted = 这个 worktree 是给一条**既有分支**开的（roam.adopted），分支不是我们建的。
	// 收尾时「顺手删分支」对它就是删用户自己的东西：调用方据此把删分支默认关掉。
	Adopted        bool      `json:"adopted,omitempty"`
	Dirty          int       `json:"dirty"` // 未提交改动（含暂存）
	Untracked      int       `json:"untracked"`
	CommittedAhead int       `json:"committedAhead"` // 未合并到 base 的提交（≠ 未推送）
	Behind         int       `json:"behind"`
	LastCommitAt   int64     `json:"lastCommitAt"`
	Locked         bool      `json:"locked"`
	Prunable       bool      `json:"prunable"`
	Sessions       []SessRef `json:"sessions"`
	// 合入检测（10 设计 §4）：对比目标优先 origin/<base>（Sync fetch 来的远端真相），
	// 无远端时退回本地 base——此时语义与旧版一致。
	MergedInto  string `json:"mergedInto,omitempty"`  // 非空 = 已检出合入的目标 ref
	MergedKind  string `json:"mergedKind,omitempty"`  // ancestry(S1) | squash(S2 patch-id 等价)
	RemoteGone  bool   `json:"remoteGone,omitempty"`  // S3：曾推送、远端分支现已删（仅佐证）
	AheadUnique int    `json:"aheadUnique,omitempty"` // git cherry 的 + 数（补丁级真领先）
	// 三态细化（已提交→已推送→已合入）：Pushed = 当前 HEAD 已落在 origin/<branch>，
	// 把旧「待收尾」黄条里的「本地已提交未推送」与「已推送待合入」拆开（本地 ref 判定，无网络）。
	Pushed bool `json:"pushed,omitempty"`

	IdentityUnavailable bool `json:"-"`
	StatusUnavailable   bool `json:"statusUnavailable,omitempty"`
}
