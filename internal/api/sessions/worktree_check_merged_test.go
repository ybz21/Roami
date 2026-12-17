package sessions

import (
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

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"
	"github.com/ybz21/Roami/internal/gitcontext"
	"github.com/ybz21/Roami/internal/worktree"
)

func TestWorktreeCheckMergedAndCleanup(t *testing.T) {
	for _, kind := range []string{"single-squash", "multi-squash"} {
		t.Run(kind, func(t *testing.T) {
			root := t.TempDir()
			apitest.IsolateStorage(t, root)
			repo := apitest.InitGitRepo(t, root)
			a := newSessionFixture(root)
			router := gin.New()
			router.GET("/git/worktrees", a.WorktreeList)
			router.POST("/git/worktree/check-merged", a.WorktreeCheckMerged)
			router.POST("/git/worktree/cleanup-merged", a.WorktreeCleanupMerged)

			git := func(dir string, args ...string) string {
				t.Helper()
				cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
				cmd.Env = append(gitcontext.ForDirectory(os.Environ()),
					"GIT_AUTHOR_NAME=test", "GIT_AUTHOR_EMAIL=test@example.invalid",
					"GIT_COMMITTER_NAME=test", "GIT_COMMITTER_EMAIL=test@example.invalid")
				out, err := cmd.CombinedOutput()
				if err != nil {
					t.Fatalf("git %v: %v %s", args, err, out)
				}
				return strings.TrimSpace(string(out))
			}
			commit := func(dir, name, content string) {
				t.Helper()
				if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o600); err != nil {
					t.Fatal(err)
				}
				git(dir, "add", name)
				git(dir, "commit", "-m", name)
			}

			ctx := context.Background()
			wt, err := a.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "feat-" + kind, Base: "main"})
			if err != nil {
				t.Fatal(err)
			}
			commit(wt.Path, "one.txt", "one\n")
			if kind == "multi-squash" {
				commit(wt.Path, "one.txt", "one-revised\n")
				commit(wt.Path, "two.txt", "two\n")
			}
			head := git(wt.Path, "rev-parse", "HEAD")
			beforeSquash := git(repo, "rev-parse", "main")
			git(repo, "merge", "--squash", wt.Branch)
			git(repo, "commit", "-m", "squash "+wt.Branch)

			// List endpoint must stay lightweight and not run squash detection.
			listRec := httptest.NewRecorder()
			router.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/git/worktrees?dir="+url.QueryEscape(repo), nil))
			if listRec.Code != http.StatusOK {
				t.Fatalf("list status %d: %s", listRec.Code, listRec.Body.String())
			}
			var listed struct {
				Data []worktree.Worktree `json:"data"`
			}
			if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil {
				t.Fatal(err)
			}
			for _, item := range listed.Data {
				if item.Path == wt.Path && item.MergedInto != "" {
					t.Fatalf("GET /git/worktrees unexpectedly ran squash check: %+v", item)
				}
			}

			// Explicit single-worktree check detects single- and multi-commit squash.
			code, resp := apitest.PostJSON(t, router, "/git/worktree/check-merged", map[string]any{"path": wt.Path})
			if code != http.StatusOK {
				t.Fatalf("check-merged status %d: %+v", code, resp)
			}
			data, _ := resp["data"].(map[string]any)
			if data["mergedInto"] != "origin/main" || data["mergedKind"] != "squash" || data["head"] != head {
				t.Fatalf("unexpected check-merged payload: %+v", data)
			}

			// Stale head cannot clean up.
			code, _ = apitest.PostJSON(t, router, "/git/worktree/cleanup-merged", map[string]any{
				"path": wt.Path, "branch": wt.Branch, "head": wt.StartOid,
			})
			if code != http.StatusConflict {
				t.Fatalf("stale head cleanup returned %d, want 409", code)
			}

			// Rolled-back target invalidates prior check-merged evidence.
			git(repo, "reset", "--hard", beforeSquash)
			git(repo, "update-ref", "refs/remotes/origin/main", beforeSquash)
			code, _ = apitest.PostJSON(t, router, "/git/worktree/cleanup-merged", map[string]any{
				"path": wt.Path, "branch": wt.Branch, "head": head,
			})
			if code != http.StatusConflict {
				t.Fatalf("rolled-back target cleanup returned %d, want 409", code)
			}
			if _, err := os.Stat(wt.Path); err != nil {
				t.Fatalf("worktree removed despite rolled-back target: %v", err)
			}

			// Re-landing squash allows authoritative cleanup.
			git(repo, "merge", "--squash", wt.Branch)
			git(repo, "commit", "-m", "re-land squash "+wt.Branch)
			git(repo, "fetch", "origin")
			code, _ = apitest.PostJSON(t, router, "/git/worktree/cleanup-merged", map[string]any{
				"path": wt.Path, "branch": wt.Branch, "head": head,
			})
			if code != http.StatusOK {
				t.Fatalf("cleanup-merged status %d, want 200", code)
			}
			if _, err := os.Stat(wt.Path); !os.IsNotExist(err) {
				t.Fatalf("worktree still exists after cleanup: %v", err)
			}
		})
	}
}
