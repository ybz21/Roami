// Worktree lifecycle tests use real repositories and native terminals.
package api

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/backend/ttmux"
	"github.com/ybz21/Roami/backend/worktree"
	"github.com/ybz21/Roami/internal/sessionbackend"
	"github.com/ybz21/Roami/internal/sessionhost"
)

// scrubGitEnv 同 worktree 包：剥掉钩子注入的 GIT_*，避免子进程 git 被劫持。
func scrubGitEnv() []string {
	env := os.Environ()
	out := env[:0]
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_DIR", "GIT_WORK_TREE", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY",
			"GIT_COMMON_DIR", "GIT_PREFIX", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE":
			continue
		}
		out = append(out, kv)
	}
	return out
}

func e2eSetup(t *testing.T) (*gin.Engine, string, *sessionhost.Host) {
	t.Helper()
	tmp := t.TempDir()
	gin.SetMode(gin.TestMode)
	h := New(ttmux.New("roami"), "", os.Getenv("ROAMI_DATA"), "")
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir()})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	h.NativeBackend = host
	r := gin.New()
	r.POST("/worktree-sessions", h.WorktreeSessionCreate)
	r.GET("/sessions", h.Sessions)
	r.POST("/sessions/:name/fork", h.SessionFork)
	r.POST("/sessions/:name/fork-worktree", h.SessionForkWorktree)
	r.POST("/sessions/:name/close-with-worktree", h.SessionCloseWithWorktree)
	r.GET("/sessions/:name/worktree-status", h.SessionWorktreeStatus)
	r.GET("/git/worktrees", h.WorktreeList)
	r.POST("/races", h.RaceCreate)
	r.POST("/races/:id/crown", h.RaceCrown)
	r.POST("/races/:id/cleanup", h.RaceCleanup)

	return r, tmp, host
}

func e2eRepo(t *testing.T, tmp string) string {
	t.Helper()
	repo := filepath.Join(tmp, "repo")
	run := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", repo}, args...)...)
		cmd.Env = append(scrubGitEnv(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	if err := os.MkdirAll(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run("init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repo, "a.txt"), []byte("hi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "init")
	run("remote", "add", "origin", repo)
	return repo
}

func post(t *testing.T, r *gin.Engine, path string, body any) (int, map[string]any) {
	t.Helper()
	b, _ := json.Marshal(body)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	return w.Code, resp
}

func TestWorktreeSessionLifecycle(t *testing.T) {
	if isolatedSessionLifecycleFixture(t) {
		return
	}
	r, tmp, host := e2eSetup(t)
	ctx := context.Background()
	repo := e2eRepo(t, tmp)

	// ① 缺省分支使用会话 ID，即使展示名与已有分支前缀冲突。
	const label = "整理下docs目录"
	cmd := exec.Command("git", "-C", repo, "branch", "docs/unified-sdk-design")
	cmd.Env = scrubGitEnv()
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("seed branch: %v %s", err, out)
	}
	code, resp := post(t, r, "/worktree-sessions", map[string]any{
		"name": label, "dir": repo, "base": "main",
	})
	if code != 200 {
		t.Fatalf("worktree-sessions: %d %v", code, resp)
	}
	data := resp["data"].(map[string]any)
	wtPath := data["path"].(string)
	if data["branch"] != data["session"] || !strings.Contains(wtPath, ".worktrees") {
		t.Fatalf("bad data: %v", data)
	}
	mainSess := data["session"].(string)
	if st, err := host.Observe(ctx, mainSess); err != nil || st.Label != label || st.Status != sessionbackend.StatusAlive {
		t.Fatalf("native session not created: %+v %v", st, err)
	}
	waitCwd := func(sess, want string) {
		t.Helper()
		for i := 0; i < 50; i++ {
			if st, err := host.Observe(ctx, sess); err == nil && st.Cwd == want {
				return
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("session %s cwd never reached %q", sess, want)
	}
	waitCwd(mainSess, wtPath)

	// ② fork 子会话进新 worktree（仓库自动取父 cwd）
	code, resp = post(t, r, "/sessions/"+mainSess+"/fork-worktree", map[string]any{
		"child": "e2e-kid", "branch": "roam/e2e-kid",
	})
	if code != 200 {
		t.Fatalf("fork-worktree: %d %v", code, resp)
	}
	kid := resp["data"].(map[string]any)
	kidPath := kid["path"].(string)
	kidSess := kid["session"].(string)
	if kid["parent"] != mainSess {
		t.Fatalf("bad fork data: %v", kid)
	}
	waitCwd(kidSess, kidPath)

	// ②b 纯 fork（无 worktree）：显式 dir，parent 记入 meta，tree=1 投影可见
	code, resp = post(t, r, "/sessions/"+mainSess+"/fork", map[string]any{"child": "e2e-flat", "dir": repo})
	if code != 200 {
		t.Fatalf("fork: %d %v", code, resp)
	}
	flatSess := resp["data"].(map[string]any)["session"].(string)
	waitCwd(flatSess, repo)
	{
		req := httptest.NewRequest(http.MethodGet, "/sessions?tree=1", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		var roots []map[string]any
		if err := json.Unmarshal(w.Body.Bytes(), &roots); err != nil {
			t.Fatalf("tree json: %v (%s)", err, w.Body.String())
		}
		found := false
		var walk func(nodes []map[string]any)
		walk = func(nodes []map[string]any) {
			for _, n := range nodes {
				if n["label"] == "e2e-flat" && n["parent"] == mainSess {
					found = true
				}
				if kids, ok := n["children"].([]any); ok {
					sub := make([]map[string]any, 0, len(kids))
					for _, k := range kids {
						if m, ok := k.(map[string]any); ok {
							sub = append(sub, m)
						}
					}
					walk(sub)
				}
			}
		}
		walk(roots)
		if !found {
			t.Fatalf("e2e-flat not under %s in tree: %s", mainSess, w.Body.String())
		}
	}
	// 收尾：清掉 flat 子会话，别影响后面 merge close 的占用语义
	if err := host.Close(ctx, flatSess); err != nil {
		t.Fatal(err)
	}

	// ③ discard 关闭子会话：会话/worktree/分支全清
	code, resp = post(t, r, "/sessions/e2e-kid/close-with-worktree", map[string]any{
		"mode": "discard", "path": kidPath,
	})
	if code != 200 {
		t.Fatalf("discard close: %d %v", code, resp)
	}
	if st, _ := host.Observe(ctx, kidSess); st.Status == sessionbackend.StatusAlive {
		t.Fatal("kid session survived discard")
	}
	if _, err := os.Stat(kidPath); err == nil {
		t.Fatal("kid worktree survived discard")
	}
	lsBranch := exec.Command("git", "-C", repo, "branch", "--list", "roam/e2e-kid")
	lsBranch.Env = scrubGitEnv()
	if out, _ := lsBranch.Output(); strings.TrimSpace(string(out)) != "" {
		t.Fatal("kid branch survived discard")
	}

	// ④ merge 关闭主 worktree 会话：未提交改动 wip 落盘 → squash 回 main → 清理
	if err := os.WriteFile(filepath.Join(wtPath, "feature.txt"), []byte("done\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, resp = post(t, r, "/sessions/"+mainSess+"/close-with-worktree", map[string]any{
		"mode": "merge", "strategy": "squash", "path": wtPath,
	})
	if code != 200 {
		t.Fatalf("merge close: %d %v", code, resp)
	}
	if _, err := os.Stat(filepath.Join(repo, "feature.txt")); err != nil {
		t.Fatal("merged change missing in main worktree")
	}
	if _, err := os.Stat(wtPath); err == nil {
		t.Fatal("worktree survived merge close")
	}
	if st, _ := host.Observe(ctx, mainSess); st.Status == sessionbackend.StatusAlive {
		t.Fatal("session survived merge close")
	}
}

// Race Service：开赛（先会话后 worktree × N）→ 赢家做出改动 → crown（wip→squash→清理输家）。
func TestRaceLifecycle(t *testing.T) {
	if isolatedSessionLifecycleFixture(t) {
		return
	}
	r, tmp, host := e2eSetup(t)
	ctx := context.Background()
	repo := e2eRepo(t, tmp)

	// ① 开赛：2 选手（cmd 留空 = 纯 shell 会话，不真起 agent）
	code, resp := post(t, r, "/races", map[string]any{
		"name": "race-x", "dir": repo, "base": "main", "prompt": "fix it",
		"contestants": []map[string]any{{"agent": "claude"}, {"agent": "codex"}},
	})
	if code != 200 {
		t.Fatalf("races: %d %v", code, resp)
	}
	race := resp["data"].(map[string]any)
	raceID := race["id"].(string)
	cts := race["contestants"].([]any)
	if len(cts) != 2 {
		t.Fatalf("want 2 contestants: %v", cts)
	}
	a := cts[0].(map[string]any)
	loser := cts[1].(map[string]any)
	if a["branch"] != "race-x-a" || loser["branch"] != "race-x-b" {
		t.Fatalf("bad lane branches: %v / %v", a["branch"], loser["branch"])
	}
	for _, contestant := range []map[string]any{a, loser} {
		if st, err := host.Observe(ctx, contestant["session"].(string)); err != nil || st.Status != sessionbackend.StatusAlive || st.Label != contestant["label"] {
			t.Fatalf("contestant session missing: %+v %v", st, err)
		}
	}

	// ② 赢家 worktree 里留未提交改动（crown 应先 wip-commit 再合并）
	winPath := a["path"].(string)
	if err := os.WriteFile(filepath.Join(winPath, "win.txt"), []byte("winner\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// ③ crown：squash 合回 main + 清理输家
	code, resp = post(t, r, "/races/"+raceID+"/crown", map[string]any{
		"winner": a["session"], "strategy": "squash", "cleanup": true,
	})
	if code != 200 {
		t.Fatalf("crown: %d %v", code, resp)
	}
	if st := resp["data"].(map[string]any)["status"]; st != "crowned" {
		t.Fatalf("race status %v", st)
	}
	if _, err := os.Stat(filepath.Join(repo, "win.txt")); err != nil {
		t.Fatal("winner change not merged into main")
	}
	if _, err := os.Stat(loser["path"].(string)); err == nil {
		t.Fatal("loser worktree survived cleanup")
	}
	if st, _ := host.Observe(ctx, loser["session"].(string)); st.Status == sessionbackend.StatusAlive {
		t.Fatal("loser session survived cleanup")
	}
	// 赢家会话/worktree 保留（收尾走 W7/W4）
	if st, _ := host.Observe(ctx, a["session"].(string)); st.Status != sessionbackend.StatusAlive {
		t.Fatal("winner session should survive crown")
	}

	// ④ 全部清理：赢家也收掉
	code, resp = post(t, r, "/races/"+raceID+"/cleanup", nil)
	if code != 200 {
		t.Fatalf("cleanup: %d %v", code, resp)
	}
	if _, err := os.Stat(winPath); err == nil {
		t.Fatal("winner worktree survived full cleanup")
	}
}

// 缺省基准跟随远端主干最新：本地 main 落后于 origin/main 时，未显式指定 base/remote
// 建 worktree 应从 origin/main 最新处开分叉（自动 fetch），而非本地旧 main。
func TestWorktreeCreateAutoBaseFollowsRemote(t *testing.T) {
	tmp := t.TempDir()
	h := New(ttmux.New(filepath.Join(tmp, "ttmux-absent")), "", tmp, "")
	repo := e2eRepo(t, tmp)
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(scrubGitEnv(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin := filepath.Join(tmp, "origin.git")
	gitIn(repo, "clone", "--bare", repo, origin)
	gitIn(repo, "remote", "set-url", "origin", origin)
	localHead := gitIn(repo, "rev-parse", "HEAD")

	// 在独立克隆里推进 origin/main 一格：本地 repo 的 main 与 origin 跟踪 ref 都不动，
	// 从而制造「本地 main 落后于 origin/main」的局面。
	work := filepath.Join(tmp, "work")
	gitIn(tmp, "clone", origin, work)
	if err := os.WriteFile(filepath.Join(work, "b.txt"), []byte("b\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(work, "add", ".")
	gitIn(work, "commit", "-m", "advance main")
	remoteHead := gitIn(work, "rev-parse", "HEAD")
	gitIn(work, "push", "-q", "origin", "main")
	if remoteHead == localHead {
		t.Fatal("setup: origin/main not advanced")
	}

	// 不传 base/remote → autoBase 路径应自动 fetch 并从 origin/main 起步。
	wt, err := h.WT.Create(context.Background(), worktree.CreateReq{Dir: repo, Branch: "roam/auto-base"})
	if err != nil {
		t.Fatal(err)
	}
	got := gitIn(wt.Path, "rev-parse", "HEAD")
	if got != remoteHead {
		t.Fatalf("auto-base worktree should start from origin/main %s, got %s (local main %s)", remoteHead, got, localHead)
	}
	if wt.Base != "main" {
		t.Fatalf("baseref should stay \"main\", got %q", wt.Base)
	}
	if wt.StartOid != remoteHead {
		t.Fatalf("startOid should be origin/main %s, got %s", remoteHead, wt.StartOid)
	}
}

// /git/worktree/sync 路由（10 §3/§4）：本地 bare origin 上「合并」后，sync → list
// 能看到 mergedInto/mergedKind。不依赖 tmux/CLI（session join 优雅降级为空）。
func TestWorktreeSyncRoute(t *testing.T) {
	gin.SetMode(gin.TestMode)
	tmp := t.TempDir()
	h := New(ttmux.New(filepath.Join(tmp, "ttmux-absent")), "", tmp, "")
	r := gin.New()
	r.POST("/git/worktree/sync", h.WorktreeSync)
	r.GET("/git/worktrees", h.WorktreeList)
	repo := e2eRepo(t, tmp)
	gitIn := func(dir string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
		cmd.Env = append(scrubGitEnv(),
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@t", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@t")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	origin := filepath.Join(tmp, "origin.git")
	gitIn(repo, "clone", "--bare", repo, origin)
	gitIn(repo, "remote", "set-url", "origin", origin)

	wt, err := h.WT.Create(context.Background(), worktree.CreateReq{Dir: repo, Branch: "roam/feat-sync", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt.Path, "f.txt"), []byte("f\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	gitIn(wt.Path, "add", ".")
	gitIn(wt.Path, "commit", "-m", "feat sync")
	head := gitIn(wt.Path, "rev-parse", "HEAD")
	gitIn(repo, "push", "-q", "origin", "roam/feat-sync")
	gitIn(origin, "update-ref", "refs/heads/main", head) // 远端 ff「合并」，本地 main 不动

	code, resp := post(t, r, "/git/worktree/sync", map[string]any{"dir": repo})
	if code != 200 {
		t.Fatalf("sync http %d: %v", code, resp)
	}
	data, _ := resp["data"].(map[string]any)
	if at, _ := data["syncedAt"].(float64); at == 0 {
		t.Fatalf("syncedAt missing: %v", resp)
	}

	req := httptest.NewRequest(http.MethodGet, "/git/worktrees?dir="+url.QueryEscape(repo), nil)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	var lresp struct {
		Data []worktree.Worktree `json:"data"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &lresp); err != nil {
		t.Fatalf("list decode: %v\n%s", err, w.Body.String())
	}
	found := false
	for _, x := range lresp.Data {
		if x.Path == wt.Path {
			found = true
			if x.MergedInto != "origin/main" || x.MergedKind != "ancestry" {
				t.Fatalf("want merged ancestry via route, got %+v", x)
			}
		}
	}
	if !found {
		t.Fatalf("worktree not in list: %s", w.Body.String())
	}
}
