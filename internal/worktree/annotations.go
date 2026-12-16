package worktree

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

// ── session ↔ worktree join（cwd 现算，不写台账）──────────

type pane struct {
	ID      string // Stable session identity.
	Session string
	Active  bool
	Cwd     string
	// Dormant 只有 homePanes 造出来的「归属 pane」会置位：那不是真 pane，
	// 是台账里一个等着被点开恢复的会话。
	Dormant bool
}

// underPath 按路径段边界判断 p 是否在 root 内。
func underPath(p, root string) bool {
	return p == root || strings.HasPrefix(p, root+string(filepath.Separator))
}

func (s *Service) joinSessions(ctx context.Context, list []Worktree) []Worktree {
	out := make([]Worktree, len(list))
	copy(out, list)
	// 按会话钉死的 home 目录归属（不是实时 pane cwd）：cd 走了也还挂在原 worktree 下。
	panes := homePanes(s.sessionHomes(ctx))
	for i := range out {
		out[i].Sessions = nil
	}
	for _, p := range panes {
		// 最长前缀命中（worktree 可能嵌套于主仓库之下，主 worktree 也参与）
		best, bestLen := -1, -1
		for i := range out {
			if underPath(p.Cwd, out[i].Path) && len(out[i].Path) > bestLen {
				best, bestLen = i, len(out[i].Path)
			}
		}
		if best < 0 {
			continue
		}
		found := false
		for j := range out[best].Sessions {
			if out[best].Sessions[j].Session == p.Session {
				out[best].Sessions[j].Primary = out[best].Sessions[j].Primary || p.Active
				found = true
			}
		}
		if !found {
			out[best].Sessions = append(out[best].Sessions, SessRef{Session: p.Session, Primary: p.Active, Dormant: p.Dormant})
		}
	}
	return out
}

// ── Annotations（跨仓库：session → worktree 归属）─────────

type Annotation struct {
	SessionID string          `json:"sessionId,omitempty"` // Stable session identity.
	Home      string          `json:"home"`                // 会话钉死的归属目录（非 git 项目按它做前缀归属）
	Primary   *AnnotationHit  `json:"primary,omitempty"`
	Matches   []AnnotationHit `json:"matches"`
	Ambiguous bool            `json:"ambiguous"` // 保留字段：归属已钉死为单一 home，恒 false
	// Dormant 会话只存在于台账里（宿主重启后保留记录），点开即恢复。
	// 归属照常算，但它没有 pane、没有进程——绿点/待输入一类的判断都不适用。
	Dormant         bool `json:"dormant,omitempty"`
	RepoUnavailable bool `json:"-"`
}

type AnnotationHit struct {
	Repo     string `json:"repo"`     // 主仓库根
	Worktree string `json:"worktree"` // worktree 根（linked 才有意义）
	Branch   string `json:"branch"`
	Linked   bool   `json:"linked"`   // 是否 linked worktree（≠ 主 worktree）
	External bool   `json:"external"` // 无 roam.* 身份（用户手建），UI 标 ⧉
}

type cwdInfo struct {
	at  time.Time
	hit *AnnotationHit
}

var (
	cwdCacheMu sync.Mutex
	cwdCache   = map[string]cwdInfo{}
)

// resolveCwd distinguishes a confirmed non-Git home from one Git could not inspect.
func resolveCwd(ctx context.Context, cwd string) (*AnnotationHit, bool) {
	cwdCacheMu.Lock()
	if c, ok := cwdCache[cwd]; ok && time.Since(c.at) < 5*time.Second {
		cwdCacheMu.Unlock()
		return c.hit, true
	}
	cwdCacheMu.Unlock()
	var hit *AnnotationHit
	top, err := git(ctx, cwd, "rev-parse", "--show-toplevel")
	known := err == nil || strings.Contains(top, "not a git repository")
	if !known {
		_, statErr := os.Stat(cwd)
		known = os.IsNotExist(statErr)
	}
	cacheable := known
	if err == nil {
		top = canonical(top)
		gitDir, gitDirErr := git(ctx, cwd, "rev-parse", "--absolute-git-dir")
		commonDir, commonDirErr := git(ctx, cwd, "rev-parse", "--git-common-dir")
		if gitDirErr != nil || commonDirErr != nil {
			return nil, false
		}
		if !filepath.IsAbs(commonDir) {
			commonDir = filepath.Join(cwd, commonDir)
		}
		linked := canonical(gitDir) != canonical(commonDir)
		branch, berr := git(ctx, cwd, "rev-parse", "--abbrev-ref", "HEAD")
		if berr != nil {
			branch = "" // 空仓库 HEAD 未出生：git 的报错文本不是分支名
		}
		repoRoot := top
		if linked {
			// 主仓库根 = common dir 的宿主目录
			repoRoot = filepath.Dir(canonical(commonDir))
		}
		external := false
		if linked {
			cb, cbErr := git(ctx, top, "config", "--worktree", "--get", "roam.createdby")
			external = cbErr != nil || strings.TrimSpace(cb) != "roam"
			cacheable = cbErr == nil || noWorktreeConfig(cb, cbErr)
		}
		hit = &AnnotationHit{Repo: repoRoot, Worktree: top, Branch: strings.TrimSpace(branch), Linked: linked, External: external}
	}
	if cacheable {
		cwdCacheMu.Lock()
		if ctx.Err() == nil {
			cwdCache[cwd] = cwdInfo{at: time.Now(), hit: hit}
		}
		cwdCacheMu.Unlock()
	}
	return hit, known && ctx.Err() == nil
}

// RepoWorktrees 是 ListAll 的分组单元：一个仓库 + 其全部 worktree。
type RepoWorktrees struct {
	Repo      string     `json:"repo"`
	Worktrees []Worktree `json:"worktrees"`
}

// ListAll 汇总当前全部会话（归属目录）触达的仓库的 worktree 清单——W4 跨仓库总览。
// 仓库集合来自 home join（5s 缓存），逐仓库 List（3s 缓存），单仓库失败跳过不拖累整体。
func (s *Service) ListAll(ctx context.Context) []RepoWorktrees {
	seen := map[string]bool{}
	var repos []string
	for _, p := range homePanes(s.sessionHomes(ctx)) {
		hit, _ := resolveCwd(ctx, p.Cwd)
		if hit == nil || hit.Repo == "" || seen[hit.Repo] {
			continue
		}
		seen[hit.Repo] = true
		repos = append(repos, hit.Repo)
	}
	sort.Strings(repos)
	out := []RepoWorktrees{}
	for _, root := range repos {
		list, err := s.List(ctx, root)
		if err != nil {
			continue
		}
		out = append(out, RepoWorktrees{Repo: root, Worktrees: list})
	}
	return out
}

// SessionCwds 全部会话的**归属目录**快照（canonical，每会话一条）。供非 git 项目
// 按目录前缀归属会话（08：项目不与 git 绑定，git 只是可选能力）。
// 这里刻意不给实时 pane cwd：会话 cd 出去不该换项目（见 sessionhome.go）。
func (s *Service) SessionCwds(ctx context.Context) map[string][]string {
	out := map[string][]string{}
	for _, h := range s.sessionHomes(ctx) {
		out[h.Name] = []string{h.Home}
	}
	return out
}

// Annotations 返回 {session → {home, primary, matches[]}}。
// 归属按会话钉死的 home 目录现算：分支/worktree 状态实时（home 里切分支照样变），
// 但「属于哪个仓库/worktree」不随 pane cwd 漂移。非 git 的 home 也会给出条目
// （只有 home 字段），让非 git 项目也能按前缀认领会话。
// 响应仍以**会话名**为 map key：名字是 UI/CLI 的 handle，内部键 sessionId 随行附上。
func (s *Service) Annotations(ctx context.Context) map[string]*Annotation {
	res := map[string]*Annotation{}
	for _, sh := range s.sessionHomes(ctx) {
		a := &Annotation{SessionID: sh.ID, Home: sh.Home, Dormant: sh.Dormant, Matches: []AnnotationHit{}}
		hit, known := resolveCwd(ctx, sh.Home)
		a.RepoUnavailable = !known
		if hit != nil {
			h := *hit
			a.Primary = &h
			a.Matches = append(a.Matches, h)
		}
		res[sh.Name] = a
	}
	return res
}
