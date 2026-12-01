package runtime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestScopedCommandIgnoresInheritedTmux(t *testing.T) {
	dir := t.TempDir()
	sentinel := filepath.Join(dir, "invoked")
	binary := filepath.Join(dir, "tmux")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\ntouch \"$ROAMI_TEST_TMUX_SENTINEL\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX", filepath.Join(dir, "unrelated.sock")+",123,0")
	t.Setenv("TMUX_BIN", binary)
	t.Setenv("ROAMI_TEST_TMUX_SENTINEL", sentinel)
	t.Setenv("ROAMI_ISOLATED_TMUX", "")
	if got := NewReadOnly().TmuxBin; got != "" {
		t.Fatalf("terminal selected inherited executable %q", got)
	}
	if err := ScopedCommand(context.Background(), "list-sessions").Run(); err == nil {
		t.Fatal("legacy command ran without a fixture")
	}
	if _, err := os.Stat(sentinel); !os.IsNotExist(err) {
		t.Fatalf("unscoped executable was called: %v", err)
	}

	t.Setenv("ROAMI_ISOLATED_TMUX", filepath.Join(dir, "fixture.sock"))
	if err := ScopedCommand(context.Background(), "list-sessions").Run(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(sentinel); err != nil {
		t.Fatal(err)
	}
}
