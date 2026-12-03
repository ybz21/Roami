package sessions

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/ybz21/Roami/internal/api/internal/apitest"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/worktree"
)

func TestWorktreeMutationsRequireNativeSessionObservation(t *testing.T) {
	root := t.TempDir()
	apitest.IsolateStorage(t, root)
	repo := apitest.InitGitRepo(t, root)
	a := newSessionFixture(root)
	router := gin.New()
	router.POST("/git/worktree/remove", a.WorktreeRemove)
	router.POST("/git/worktree/finish", a.WorktreeFinish)
	router.POST("/git/worktree/cleanup-merged", a.WorktreeCleanupMerged)

	ctx := context.Background()
	wt, err := a.WT.Create(ctx, worktree.CreateReq{Dir: repo, Branch: "pending", Base: "main"})
	if err != nil {
		t.Fatal(err)
	}
	draft := filepath.Join(wt.Path, "draft.txt")
	if err := os.WriteFile(draft, []byte("local draft"), 0o644); err != nil {
		t.Fatal(err)
	}
	head, err := a.WT.Head(ctx, wt.Path)
	if err != nil {
		t.Fatal(err)
	}

	for _, scenario := range []struct {
		code string
		rows []sessionbackend.SessionSummary
		err  error
	}{
		{code: "SESSIONS_INSIDE", rows: []sessionbackend.SessionSummary{
			{ID: "late-native", Dir: filepath.Join(wt.Path, "nested"), Backend: sessionbackend.BackendNative, Status: sessionbackend.StatusAlive},
		}},
		{code: "WORKTREE_SESSIONS_UNKNOWN", err: errors.New("host unavailable")},
	} {
		t.Run(scenario.code, func(t *testing.T) {
			a.NativeBackend = apitest.SessionObserver{ListSessions: func(context.Context) ([]sessionbackend.SessionSummary, error) {
				return scenario.rows, scenario.err
			}}
			for route, args := range map[string]map[string]any{
				"/git/worktree/remove":         {"path": wt.Path, "forceWorktree": true},
				"/git/worktree/finish":         {"path": wt.Path, "expectedHead": head, "committedOnly": true},
				"/git/worktree/cleanup-merged": {"path": wt.Path, "head": head, "branch": wt.Branch},
			} {
				code, response := apitest.PostJSON(t, router, route, args)
				detail, _ := response["error"].(map[string]any)
				if code != http.StatusConflict || detail["code"] != scenario.code {
					t.Fatalf("%s returned %d %v", route, code, response)
				}
				if got, err := os.ReadFile(draft); err != nil || string(got) != "local draft" {
					t.Fatalf("%s changed draft: %q, %v", route, got, err)
				}
				if got, err := a.WT.Head(ctx, wt.Path); err != nil || got != head {
					t.Fatalf("%s changed source HEAD: %s, %v", route, got, err)
				}
			}
		})
	}
}
