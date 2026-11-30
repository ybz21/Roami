package worktree

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestListCacheCoalescesAndDiscardsInvalidatedRead(t *testing.T) {
	repo := mkRepo(t)
	git, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	firstStatus := filepath.Join(dir, "first-status")
	statusLog := filepath.Join(dir, "status-log")
	t.Setenv("ROAMI_TEST_GIT", git)
	t.Setenv("ROAMI_TEST_GIT_DIR", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	if err := os.WriteFile(filepath.Join(dir, "git"), []byte(`#!/bin/sh
if [ "$5" = status ]; then
	printf 'status\n' >> "$ROAMI_TEST_GIT_DIR/status-log"
	if mkdir "$ROAMI_TEST_GIT_DIR/first-status" 2>/dev/null; then
		exec sleep 20
	fi
fi
exec "$ROAMI_TEST_GIT" "$@"
`), 0700); err != nil {
		t.Fatal(err)
	}

	s := New("", nil)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	type response struct {
		list []Worktree
		err  error
	}
	read := func() <-chan response {
		done := make(chan response, 1)
		go func() {
			list, err := s.List(ctx, repo)
			done <- response{list, err}
		}()
		return done
	}
	first := read()
	for {
		if _, err := os.Stat(firstStatus); err == nil {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("Git status did not start")
		}
		time.Sleep(time.Millisecond)
	}
	requests := []<-chan response{first, read(), read(), read(), read()}
	time.Sleep(60 * time.Millisecond)
	calls, err := os.ReadFile(statusLog)
	if err != nil || strings.Count(string(calls), "status\n") != 1 {
		t.Fatalf("concurrent cold worktree reads: %q %v", calls, err)
	}
	created, err := s.Create(ctx, CreateReq{Dir: repo, Base: "main", Branch: "new-worktree"})
	if err != nil {
		t.Fatal(err)
	}
	for _, request := range requests {
		select {
		case got := <-request:
			if got.err != nil || len(got.list) != 2 || got.list[1].Path != created.Path {
				t.Fatalf("read used invalidated worktrees: %+v, %v", got.list, got.err)
			}
		case <-ctx.Done():
			t.Fatal("read waited for invalidated Git status")
		}
	}
	calls, err = os.ReadFile(statusLog)
	if err != nil || strings.Count(string(calls), "status\n") != 3 {
		t.Fatalf("expected one old status and two statuses from one current read: %q %v", calls, err)
	}
	t.Log("five readers shared the old Git scan, and all saw the new worktree after invalidation")
}
