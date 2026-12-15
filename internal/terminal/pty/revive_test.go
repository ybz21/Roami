package pty

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/session/host"
	"github.com/ybz21/Roami/internal/session/store"
)

func TestDormantLegacySessionRevivesOnNativeHost(t *testing.T) {
	root := t.TempDir()
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	t.Setenv("ROAMI_BACKUP_DIR", filepath.Join(root, "backups"))
	t.Setenv("ROAMI_CONFIG", filepath.Join(root, "config.yaml"))
	t.Setenv("TMUX_BIN", filepath.Join(root, "missing-tmux"))

	ctx := context.Background()
	meta := sessmeta.New(root)
	const original = "legacy"
	dir := t.TempDir()
	if err := meta.Put(sessmeta.Row{Session: original, InitialCwd: dir, Label: "original label"}); err != nil {
		t.Fatal(err)
	}
	if err := meta.SetLabel(original, "original label"); err != nil {
		t.Fatal(err)
	}
	meta.ReconcileHostGone("tmux", "", "old-boot")
	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(ctx) })

	name, ok := reviveDormant(ctx, original, host)
	if !ok || name == original {
		t.Fatalf("revival: %q %v", name, ok)
	}
	state, err := host.Observe(ctx, name)
	if err != nil || state.Status != sessionbackend.StatusAlive || state.Cwd != dir || state.Label != "original label" {
		t.Fatalf("native successor: %+v %v", state, err)
	}
	if row, ok := meta.Get(name); !ok || row.Backend != "native" || row.HostInstanceID != state.HostInstanceID {
		t.Fatalf("successor ledger: %+v", row)
	}
	if successor, err := meta.RestoredAs(original); err != nil || successor != name {
		t.Fatalf("missing successor receipt: %q %v", successor, err)
	}
	if repeated, ok := reviveDormant(ctx, original, host); !ok || repeated != name {
		t.Fatalf("repeat reopened a different session: %q %v", repeated, ok)
	}
}
