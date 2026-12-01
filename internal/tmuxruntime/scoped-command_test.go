package runtime

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRuntimeIgnoresInheritedTerminalExecutables(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "invoked")
	binary := filepath.Join(dir, "terminal")
	if err := os.WriteFile(binary, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMUX_BIN", binary)
	t.Setenv("ROAMI_ISOLATED_TMUX", filepath.Join(dir, "socket"))
	t.Setenv("TMUX", filepath.Join(dir, "socket")+",1,0")
	rt := NewReadOnly()
	if rt.TmuxBin != "" {
		t.Fatal("external terminal executable was selected")
	}
	if _, err := rt.TmuxOutput("list-sessions"); err == nil {
		t.Fatal("legacy operation unexpectedly succeeded")
	}
	if _, err := os.Stat(marker); !os.IsNotExist(err) {
		t.Fatalf("legacy executable ran or marker could not be verified: %v", err)
	}
}
