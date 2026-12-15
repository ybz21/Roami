package session

import (
	"bytes"
	"context"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	metadb "github.com/ybz21/Roami/internal/storage"
)

func TestNativeCLICreateRollsBackUnrecordedSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("requires Unix shell")
	}
	root := t.TempDir()
	t.Setenv("ROAMI_HOME", root)
	t.Setenv("ROAMI_DATA", root)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(root, "database"))
	db, err := metadb.Open(root, metadb.Options{DataDir: root})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_cli_record BEFORE INSERT ON sessions
		WHEN NEW.id='record-failure' BEGIN SELECT RAISE(ABORT,'metadata unavailable'); END`); err != nil {
		t.Fatal(err)
	}

	host := sessionhost.NewHost(sessionhost.Config{LogsDir: t.TempDir(), TerminateGrace: 50 * time.Millisecond})
	t.Cleanup(func() { host.Shutdown(context.Background()) })
	var out, errOut bytes.Buffer
	code := nativeCLICreate(host, []string{"record-failure", "--dir", root, "--json", "--", "/bin/sh", "-c", "sleep 60"}, bytes.NewReader(nil), &out, &errOut)
	if code != 1 || out.Len() != 0 || !strings.Contains(errOut.String(), "metadata unavailable") {
		t.Fatalf("write failure reported code %d, output %q, stderr %q", code, out.String(), errOut.String())
	}
	state, _ := host.Observe(context.Background(), "record-failure")
	if state.Status != sessionbackend.StatusExited {
		t.Fatalf("unrecorded session remains live: %+v", state)
	}
}
