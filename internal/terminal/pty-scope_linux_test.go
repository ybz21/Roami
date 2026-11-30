package terminal

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/memguard"
)

func TestNativePaneStartsWithoutSystemd(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	b := NewBackendWithMemoryGuard(func() memguard.Limits { return memguard.From("256M", "", "") })
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	term, err := b.Start(ctx, LaunchSpec{Exe: "/bin/sh", Args: []string{"-c", "test -t 0 && printf fallback; exit 7"}})
	if err != nil {
		t.Fatal(err)
	}
	defer term.Close()
	out, err := io.ReadAll(term)
	if err != nil {
		t.Fatal(err)
	}
	exit, err := term.Wait()
	if err != nil || exit.ExitCode != 7 || strings.TrimSpace(string(out)) != "fallback" {
		t.Fatalf("fallback output %q, exit %+v, error %v", out, exit, err)
	}
	if b.Capabilities().MemoryLimit {
		t.Fatal("memory limits advertised without systemd")
	}
}
