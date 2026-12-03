package apitest

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type SessionObserver struct {
	sessionbackend.SessionBackend
	ListSessions func(context.Context) ([]sessionbackend.SessionSummary, error)
}

func (s SessionObserver) List(ctx context.Context) ([]sessionbackend.SessionSummary, error) {
	return s.ListSessions(ctx)
}

func RunInLifecycleInstance(t *testing.T) bool {
	t.Helper()
	if os.Getenv("ROAMI_LIFECYCLE_TEST_CHILD") == "1" {
		return false
	}
	directory := t.TempDir()
	launcher := filepath.Join(RepoRoot(), "scripts/dev/isolated-roami.sh")
	t.Cleanup(func() {
		if out, err := exec.Command(launcher, directory, "--stop").CombinedOutput(); err != nil {
			t.Errorf("isolated cleanup: %v %s", err, out)
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, launcher, directory, "env", "ROAMI_LIFECYCLE_TEST_CHILD=1", os.Args[0], "-test.run=^"+t.Name()+"$", "-test.v")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("isolated fixture: %v\n%s", err, out)
	} else {
		t.Log(string(out))
	}
	return true
}
