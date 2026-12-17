package worktree

import (
	"context"
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// ── 合入信号链（10 设计 §4）─────────────────────────────────

// patchMergeSignal 判定 worktree 是否已按补丁等价并入 target；命中返回 (kind, true, nil)。
// 允许读/标注 w（如 S2 顺手记 AheadUnique）。约定：调用前已确保 ownWork（worktree 真
// 离开分叉点），故各判据只管「HEAD 是否已进 target」，无需再自防空 worktree。
type patchMergeSignal func(ctx context.Context, w *Worktree, target string) (kind string, merged bool, err error)

// S1 祖先：merge commit / ff / rebase 后 ff——HEAD 已是 target 的祖先（轻量 DAG 判定，可用于列表）。
func ancestryMergeSignal(ctx context.Context, w *Worktree, target string) (string, bool) {
	headRef := w.Head
	if headRef == "" {
		headRef = "HEAD"
	}
	if _, e := git(ctx, w.Path, "merge-base", "--is-ancestor", headRef, target); e == nil {
		return "ancestry", true
	}
	return "", false
}

// patchMergeSignals 仅用于单 worktree 显式权威校验（ClosePreflight / RemoveMerged），
// 不在 /projects 或 /git/worktrees 列表轮询中执行。
var patchMergeSignals = []patchMergeSignal{
	// S2 补丁等价：squash/逐提交 rebase 后，任务分支提交按 patch-id 全被 target 覆盖
	// （cherry 全 `-`）。出现 `+` 即有真领先，宁可漏判不错判。
	func(ctx context.Context, w *Worktree, target string) (string, bool, error) {
		if w.CommittedAhead <= 0 {
			return "", false, nil
		}
		if w.Behind == 0 {
			w.AheadUnique = w.CommittedAhead
			return "", false, nil
		}
		headRef := w.Head
		if headRef == "" {
			headRef = "HEAD"
		}
		out, e := git(ctx, w.Path, "cherry", target, headRef)
		if e != nil {
			if ctx.Err() != nil {
				return "", false, ctx.Err()
			}
			return "", false, errf("GIT_ERROR", "cherry: %s", out)
		}
		plus := 0
		for _, l := range strings.Split(out, "\n") {
			if strings.HasPrefix(l, "+ ") {
				plus++
			}
		}
		w.AheadUnique = plus
		return "squash", plus == 0 && strings.TrimSpace(out) != "", nil
	},
	detectCombinedSquash,
}

// ── 活动流（08 P2 活动 tab）───────────────────────────────

type LogEntry struct {
	Oid     string `json:"oid"`
	At      int64  `json:"at"`
	Refs    string `json:"refs,omitempty"` // 装饰引用（分支名等）
	Subject string `json:"subject"`
}

var (
	logCacheMu sync.Mutex
	logCache   = map[string]struct {
		at   time.Time
		data []LogEntry
	}{}
)

// RecentLog 全部分支近 30 天提交（--all 含各 worktree 分支），60s 缓存——
// 活动比 worktree 列表变化慢（08 §5.3）。
func (s *Service) RecentLog(ctx context.Context, dir string) ([]LogEntry, error) {
	repo, err := s.ResolveRepo(ctx, dir)
	if err != nil {
		return nil, err
	}
	logCacheMu.Lock()
	if c, ok := logCache[repo.CommonDir]; ok && time.Since(c.at) < 60*time.Second {
		logCacheMu.Unlock()
		return c.data, nil
	}
	logCacheMu.Unlock()
	out, e := git(ctx, repo.Root, "log", "--all", "--since=30.days",
		"-n", "120", "--format=%h%x09%ct%x09%D%x09%s")
	if e != nil {
		return nil, errf("GIT_ERROR", "%s", out)
	}
	entries := []LogEntry{}
	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "\t", 4)
		if len(parts) != 4 || parts[0] == "" {
			continue
		}
		var at int64
		if parsed, err := strconv.ParseInt(parts[1], 10, 64); err == nil {
			at = parsed
		}
		entries = append(entries, LogEntry{Oid: parts[0], At: at, Refs: parts[2], Subject: parts[3]})
	}
	logCacheMu.Lock()
	logCache[repo.CommonDir] = struct {
		at   time.Time
		data []LogEntry
	}{at: time.Now(), data: entries}
	logCacheMu.Unlock()
	return entries, nil
}

// ── DiffBase ─────────────────────────────────────────────

type FileStat struct {
	Path   string `json:"path"`
	Adds   int    `json:"adds"`
	Dels   int    `json:"dels"`
	Binary bool   `json:"binary"`
}

type DiffPart struct {
	Files []FileStat `json:"files"`
	Adds  int        `json:"adds"`
	Dels  int        `json:"dels"`
}

type DiffResp struct {
	Base        string   `json:"base"`
	MergeBase   string   `json:"mergeBase"`
	Committed   DiffPart `json:"committed"`   // mergeBase..HEAD（已提交差异）
	WorkingTree DiffPart `json:"workingTree"` // 未提交改动（另算，不与上混）
	Untracked   int      `json:"untracked"`
}

func parseNumstat(out string) DiffPart {
	var p DiffPart
	for _, l := range strings.Split(out, "\n") {
		parts := strings.SplitN(l, "\t", 3)
		if len(parts) < 3 {
			continue
		}
		f := FileStat{Path: parts[2]}
		if parts[0] == "-" || parts[1] == "-" {
			f.Binary = true
		} else {
			adds, addsErr := strconv.Atoi(parts[0])
			dels, delsErr := strconv.Atoi(parts[1])
			if addsErr != nil || delsErr != nil {
				continue
			}
			f.Adds, f.Dels = adds, dels
		}
		p.Adds += f.Adds
		p.Dels += f.Dels
		p.Files = append(p.Files, f)
	}
	return p
}

func (s *Service) DiffBase(ctx context.Context, path string) (DiffResp, error) {
	path = canonical(path)
	base, e := git(ctx, path, "config", "--worktree", "--get", "roam.baseref")
	if e != nil || strings.TrimSpace(base) == "" {
		return DiffResp{}, errf("BASE_UNKNOWN", "worktree has no recorded base (external worktree?)")
	}
	base = strings.TrimSpace(base)
	mb, e := git(ctx, path, "merge-base", base, "HEAD")
	if e != nil {
		return DiffResp{}, errf("GIT_ERROR", "merge-base: %s", mb)
	}
	mb = strings.TrimSpace(mb)
	resp := DiffResp{Base: base, MergeBase: mb}
	if out, e := git(ctx, path, "diff", "--numstat", mb, "HEAD"); e == nil {
		resp.Committed = parseNumstat(out)
	}
	if out, e := git(ctx, path, "diff", "--numstat", "HEAD"); e == nil {
		resp.WorkingTree = parseNumstat(out)
	}
	if out, e := git(ctx, path, "ls-files", "--others", "--exclude-standard"); e == nil && out != "" {
		resp.Untracked = len(strings.Split(out, "\n"))
	}
	return resp, nil
}

// DiffBaseFile 返回单文件相对 mergeBase 的统一 diff 文本（W3 对比视图点开文件用）。
func (s *Service) DiffBaseFile(ctx context.Context, path, file string) (string, error) {
	path = canonical(path)
	base, e := git(ctx, path, "config", "--worktree", "--get", "roam.baseref")
	if e != nil || strings.TrimSpace(base) == "" {
		return "", errf("BASE_UNKNOWN", "worktree has no recorded base")
	}
	mb, e := git(ctx, path, "merge-base", strings.TrimSpace(base), "HEAD")
	if e != nil {
		return "", errf("GIT_ERROR", "merge-base: %s", mb)
	}
	// 对比到工作区（不带 HEAD）：单文件视图呈现 已提交+未提交 的合并结果，
	// 与前端文件条目的合并口径一致（汇总统计仍分开两组数字）。
	out, e := git(ctx, path, "diff", strings.TrimSpace(mb), "--", file)
	if e != nil {
		return "", errf("GIT_ERROR", "%s", out)
	}
	return out, nil
}

// ── Head & Branches ──────────────────────────────────────

// Head 返回 worktree 当前 HEAD OID（编排层做确认后漂移校验用，如 crown 冻结）。
func (s *Service) Head(ctx context.Context, path string) (string, error) {
	out, e := git(ctx, canonical(path), "rev-parse", "--verify", "HEAD")
	if e != nil {
		return "", errf("GIT_ERROR", "rev-parse HEAD: %s", out)
	}
	return strings.TrimSpace(out), nil
}

// RemoteBranch 远端分支（结构化拆开 remote 与分支名：分支名可含 /，
// 前端按 "remote/name" 字符串猜切分会错，真相源在这里拆好）。
type RemoteBranch struct {
	Remote string `json:"remote"`
	Name   string `json:"name"`
}

// LocalBranch 是本地分支及其挑选时要看的两件事：最近一次提交多久以前、
// 有没有被某个 worktree（含主仓库）占着——占着的分支收养不了，git 不许同时检出两次。
type LocalBranch struct {
	Name         string `json:"name"`
	LastCommitAt int64  `json:"at,omitempty"`
	Worktree     string `json:"worktree,omitempty"`
}

// Branches 返回本地分支列表、默认 base 与已知远端分支（W1 start-from 选择器用）。
// 远端分支来自本地已有的 remote-tracking ref（不主动 fetch——Create 选定后会 fetch 锁 OID）。
func (s *Service) Branches(ctx context.Context, dir string) ([]LocalBranch, string, []RemoteBranch, error) {
	repo, err := s.ResolveRepo(ctx, dir)
	if err != nil {
		return nil, "", nil, err
	}
	out, e := git(ctx, repo.Root, "for-each-ref", "refs/heads",
		"--format=%(refname:short)%00%(committerdate:unix)%00%(worktreepath)", "--sort=-committerdate")
	if e != nil {
		return nil, "", nil, errf("GIT_ERROR", "%s", out)
	}
	var branches []LocalBranch
	for _, l := range strings.Split(out, "\n") {
		f := strings.Split(strings.TrimSpace(l), "\x00")
		if len(f) == 0 || f[0] == "" {
			continue
		}
		b := LocalBranch{Name: f[0]}
		if len(f) > 1 {
			if at, err := strconv.ParseInt(f[1], 10, 64); err == nil {
				b.LastCommitAt = at
			}
		}
		if len(f) > 2 && f[2] != "" {
			b.Worktree = canonical(f[2]) // 和 List 的 Path 同口径（软链接解开），前端才对得上
		}
		branches = append(branches, b)
	}
	return branches, s.defaultBase(ctx, repo), s.remoteBranches(ctx, repo), nil
}

// remoteBranches 列 refs/remotes 下的远端分支，按 remote 名精确切前缀
// （remote 名取自 git remote，最长匹配——分支名可含 /）；跳过 HEAD 符号引用。
func (s *Service) remoteBranches(ctx context.Context, repo Repo) []RemoteBranch {
	remOut, e := git(ctx, repo.Root, "remote")
	if e != nil {
		return nil
	}
	var remotes []string
	for _, l := range strings.Split(remOut, "\n") {
		if r := strings.TrimSpace(l); r != "" {
			remotes = append(remotes, r)
		}
	}
	if len(remotes) == 0 {
		return nil
	}
	// 全名 %(refname) 自己剥前缀：%(refname:short) 在歧义时（如本地分支恰叫
	// origin/foo）会输出 remotes/origin/foo，按 remote 前缀匹配失败被静默漏掉。
	out, e := git(ctx, repo.Root, "for-each-ref", "refs/remotes", "--format=%(refname)", "--sort=-committerdate")
	if e != nil {
		return nil
	}
	var list []RemoteBranch
	for _, l := range strings.Split(out, "\n") {
		short := strings.TrimPrefix(strings.TrimSpace(l), "refs/remotes/")
		if short == "" || short == strings.TrimSpace(l) {
			continue
		}
		match := ""
		for _, r := range remotes {
			if strings.HasPrefix(short, r+"/") && len(r) > len(match) {
				match = r
			}
		}
		if match == "" {
			continue
		}
		name := short[len(match)+1:]
		if name == "" || name == "HEAD" {
			continue
		}
		list = append(list, RemoteBranch{Remote: match, Name: name})
	}
	return list
}

// ── Worktree Enrichment ──────────────────────────────────

func readWorktreeConfig(ctx context.Context, w *Worktree) {
	// Missing config identifies external worktrees; a failed observation leaves ownership unknown.
	w.Base, w.StartOid, w.CreatedBy, w.CreatedAt, w.Adopted = "", "", "", "", false
	out, configErr := git(ctx, w.Path, "config", "--worktree", "--get-regexp", `^roam\.`)
	w.IdentityUnavailable = configErr != nil && !noWorktreeConfig(out, configErr)
	if configErr == nil {
		for _, l := range strings.Split(out, "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(l), " ")
			if !ok {
				continue
			}
			switch k {
			case "roam.baseref":
				w.Base = v
			case "roam.startoid":
				w.StartOid = v
			case "roam.createdby":
				w.CreatedBy = v
			case "roam.createdat":
				w.CreatedAt = v
			case "roam.adopted":
				w.Adopted = v == "1"
			}
		}
	}
	w.External = w.CreatedBy != "roam"
}

// resolveMergeTarget resolves the preferred merge target name and its pinned commit OID.
func resolveMergeTarget(ctx context.Context, path, base string) (string, string) {
	if base == "" {
		return "", ""
	}
	if oid, e := git(ctx, path, "rev-parse", "--verify", "-q", "refs/remotes/origin/"+base+"^{commit}"); e == nil && strings.TrimSpace(oid) != "" {
		return "origin/" + base, strings.TrimSpace(oid)
	}
	if oid, e := git(ctx, path, "rev-parse", "--verify", "-q", base+"^{commit}"); e == nil && strings.TrimSpace(oid) != "" {
		return base, strings.TrimSpace(oid)
	}
	return base, ""
}

func isCommitAncestor(ctx context.Context, path, olderOID, newerOID string) bool {
	if olderOID == "" || newerOID == "" {
		return false
	}
	if olderOID == newerOID {
		return true
	}
	_, err := git(ctx, path, "merge-base", "--is-ancestor", olderOID, newerOID)
	return err == nil
}

// enrichWorktree 给列表中的单条 worktree 补轻量状态（身份、脏改动、领先/落后、S1 祖先合入、已缓存 squash 证据、已推送、最近提交）。
// 不运行 git cherry 或 patch-id，避免 /projects 和 /git/worktrees 列表轮询触发重型历史扫描。
func (s *Service) enrichWorktree(ctx context.Context, w *Worktree, rs remoteState, commonDir string) {
	_, _, _ = s.enrichWorktreeMode(ctx, w, rs, commonDir, false, true)
}

// enrichWorktreeFull 为单条 worktree 执行权威合入校验（含 S1 祖先与受进程级并发限制和 OID 缓存保护的 S2/S2b squash 判定），
// 返回本次核对所钉定的目标 ref 名及其精确 commit OID。
func (s *Service) enrichWorktreeFull(ctx context.Context, w *Worktree, rs remoteState, commonDir string, readConfig bool) (string, string, error) {
	return s.enrichWorktreeMode(ctx, w, rs, commonDir, true, readConfig)
}

func (s *Service) enrichWorktreeMode(ctx context.Context, w *Worktree, rs remoteState, commonDir string, includePatchSignals, readConfig bool) (string, string, error) {
	if readConfig {
		readWorktreeConfig(ctx, w)
	}
	// 状态
	w.Dirty, w.Untracked = 0, 0
	st, statusErr := git(ctx, w.Path, "status", "--porcelain=v1")
	w.StatusUnavailable = statusErr != nil
	if statusErr == nil {
		for _, l := range strings.Split(st, "\n") {
			if strings.HasPrefix(l, "??") {
				w.Untracked++
			} else if strings.TrimSpace(l) != "" {
				w.Dirty++
			}
		}
	}
	w.Behind, w.CommittedAhead, w.AheadUnique = 0, 0, 0
	w.MergedInto, w.MergedKind = "", ""
	w.RemoteGone, w.Pushed = false, false
	var target, targetOID string
	if w.Base != "" && !w.IsMain {
		// 对比目标优先远端主干（Sync fetch 更新的 origin/<base>）：远端 PR 合并后
		// 本地 base 没 pull 也能翻绿；无远端跟踪 ref 时退回本地 base（旧行为）。
		target, targetOID = resolveMergeTarget(ctx, w.Path, w.Base)
		targetRef := targetOID
		if targetRef == "" {
			targetRef = target
		}
		headRef := w.Head
		if headRef == "" {
			headRef = "HEAD"
		}
		cnt, revListErr := git(ctx, w.Path, "rev-list", "--left-right", "--count", targetRef+"..."+headRef)
		if revListErr == nil {
			parts := strings.Fields(cnt)
			if len(parts) == 2 {
				behind, behindErr := strconv.Atoi(parts[0])
				ahead, aheadErr := strconv.Atoi(parts[1])
				if behindErr == nil && aheadErr == nil {
					w.Behind, w.CommittedAhead = behind, ahead
				}
			}
		} else if includePatchSignals {
			if ctx.Err() != nil {
				return target, targetOID, ctx.Err()
			}
			return target, targetOID, errf("GIT_ERROR", "rev-list: %s", cnt)
		}
		// 统一前置 ownWork——worktree 必须真离开建时分叉点(StartOid)才算干过活；否则
		// 新开的空 worktree HEAD==分叉点，天然是 target 的祖先，S1 会把它秒判「已合入」。
		ownWork := w.Head != w.StartOid
		if w.StartOid == "" {
			ownWork = w.CommittedAhead > 0
		}
		if ownWork {
			if kind, ok := ancestryMergeSignal(ctx, w, targetRef); ok {
				w.MergedInto, w.MergedKind = target, kind
			} else if w.CommittedAhead > 0 {
				if w.Behind == 0 {
					w.AheadUnique = w.CommittedAhead
				} else if proof, ok := s.lookupMergeProof(commonDir, w.Head, targetOID); ok {
					w.AheadUnique = proof.aheadUnique
					if proof.merged {
						w.MergedInto, w.MergedKind = target, proof.kind
					}
				} else if includePatchSignals {
					var mergedKind string
					var merged bool
					err := withHeavyMergeSlot(ctx, func() error {
						for _, sig := range patchMergeSignals {
							kind, ok, sigErr := sig(ctx, w, targetRef)
							if sigErr != nil {
								return sigErr
							}
							if ok {
								mergedKind, merged = kind, true
								break
							}
						}
						return nil
					})
					if err != nil {
						return target, targetOID, err
					}
					if merged {
						w.MergedInto, w.MergedKind = target, mergedKind
					}
					if ctx.Err() == nil {
						s.storeMergeProof(commonDir, w.Head, targetOID, mergeProof{
							merged:      merged,
							kind:        mergedKind,
							aheadUnique: w.AheadUnique,
						})
					}
				}
			}
		}
		// S3 branch-gone（仅佐证）：曾有远端跟踪 ref，而最近一次 ls-remote 观测里
		// 远端分支已不在。观测缺失（nil）时静默退化，不报 gone。
		if w.Branch != "" && rs.heads != nil && !rs.heads[w.Branch] {
			if _, e := git(ctx, w.Path, "rev-parse", "--verify", "-q", "refs/remotes/origin/"+w.Branch); e == nil {
				w.RemoteGone = true
			}
		}
		// 已推送：当前 HEAD 已是 origin/<branch> 的祖先（含相等）=提交都已在远端。
		// 纯本地跟踪 ref 判定（Sync fetch 会刷新它），ref 不存在时 merge-base 报错→false。
		if w.Branch != "" {
			if _, e := git(ctx, w.Path, "merge-base", "--is-ancestor", headRef, "refs/remotes/origin/"+w.Branch); e == nil {
				w.Pushed = true
			}
		}
	}
	if ts, e := git(ctx, w.Path, "log", "-1", "--format=%ct"); e == nil {
		if parsed, err := strconv.ParseInt(strings.TrimSpace(ts), 10, 64); err == nil {
			w.LastCommitAt = parsed
		}
	}
	if includePatchSignals && ctx.Err() != nil {
		return target, targetOID, ctx.Err()
	}
	return target, targetOID, nil
}

func noWorktreeConfig(out string, err error) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) {
		return false
	}
	return (exit.ExitCode() == 1 && out == "") ||
		(exit.ExitCode() == 128 && strings.HasPrefix(out, "fatal: --worktree cannot be used with multiple working trees unless the config"))
}
