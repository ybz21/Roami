package session

import (
	"bytes"
	"context"
	"encoding/json"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/session/backend"
	sessioncoord "github.com/ybz21/Roami/internal/session/coord"
	sessionhost "github.com/ybz21/Roami/internal/session/host"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
	"github.com/ybz21/Roami/internal/storage"
)

func TestNativeSessionListReconcilesRetiredHostToDormant(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, ".roami")
	workDir := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("ROAMI_HOME", dataDir)
	t.Setenv("ROAMI_DATA", dataDir)
	t.Setenv("ROAMI_DATABASE_DIR", filepath.Join(dataDir, "database"))

	coord, err := sessioncoord.Open(filepath.Join(dataDir, "session-host.db"))
	if err != nil {
		t.Fatalf("open coord db: %v", err)
	}
	if err := coord.RegisterHost(sessioncoord.HostRecord{
		HostID:    "host-retired-oom",
		PID:       99999994,
		ProcessID: "dead:99999994:1",
		State:     sessioncoord.HostStateRetired,
	}); err != nil {
		t.Fatal(err)
	}
	_ = coord.Close()

	meta := sessmeta.New(dataDir)
	meta.DataDir = dataDir
	if err := meta.Put(sessmeta.Row{
		Session:        "2026-1217-1000-lost",
		Label:          "核心任务",
		InitialCwd:     workDir,
		Home:           workDir,
		Backend:        string(sessionbackend.BackendNative),
		HostInstanceID: "host-retired-oom",
	}); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	handled, code := dispatchNativeSessionCLI("ls", []string{"--json"}, bytes.NewReader(nil), &out, &errOut)
	if !handled || code != 0 {
		t.Fatalf("ls --json failed: handled=%v code=%d stderr=%q", handled, code, errOut.String())
	}

	var items []struct {
		ID    string `json:"id"`
		Label string `json:"label"`
		State string `json:"state"`
		Dir   string `json:"dir"`
	}
	if err := json.Unmarshal(out.Bytes(), &items); err != nil {
		t.Fatalf("unmarshal ls output: %v\n%s", err, out.String())
	}
	if len(items) != 1 || items[0].ID != "2026-1217-1000-lost" || items[0].State != "dormant" || items[0].Label != "核心任务" {
		t.Fatalf("expected retired host session to surface as dormant, got %+v", items)
	}

	row, err := meta.Lookup("2026-1217-1000-lost")
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "dead" || row.DiedReason != "host-restart" {
		t.Fatalf("meta row = (%q, %q), want (dead, host-restart)", row.Status, row.DiedReason)
	}
}

func TestNativeSessionRenamePersistsLabelToMetaDB(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, ".roami")
	workDir := t.TempDir()
	paths := storage.Paths{Home: dataDir, Data: dataDir, Database: filepath.Join(dataDir, "database")}
	t.Setenv("HOME", home)
	t.Setenv("ROAMI_HOME", dataDir)
	t.Setenv("ROAMI_DATA", dataDir)
	t.Setenv("ROAMI_DATABASE_DIR", paths.Database)

	host := sessionhost.NewHost(sessionhost.Config{HostID: "host-rename-test"})
	defer host.Shutdown(context.Background())

	ref, err := host.Create(context.Background(), sessionbackend.CreateSpec{
		SessionID: "2026-1217-1200-renm",
		Dir:       workDir,
		Exe:       "/bin/sh",
		Args:      []string{"-c", "sleep 30"},
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	meta := sessmeta.New(paths.Home)
	meta.DataDir = paths.Data
	if err := meta.Put(sessmeta.Row{
		Session:        ref.SessionID,
		InitialCwd:     workDir,
		Backend:        string(sessionbackend.BackendNative),
		HostInstanceID: ref.HostInstanceID,
	}); err != nil {
		t.Fatal(err)
	}

	var out, errOut bytes.Buffer
	handled, code := nativeCLIRename(host, paths, []string{ref.SessionID, "持久化新标题"}, &out, &errOut)
	if !handled || code != 0 {
		t.Fatalf("nativeCLIRename failed: handled=%v code=%d stderr=%q", handled, code, errOut.String())
	}

	row, ok := meta.Get(ref.SessionID)
	if !ok || row.Label != "持久化新标题" {
		t.Fatalf("meta label = %q (ok=%v), want %q", row.Label, ok, "持久化新标题")
	}
}

func TestNativeCLIListHealsStaleHostRestartRowsForLiveSessions(t *testing.T) {
	home := t.TempDir()
	dataDir := filepath.Join(home, ".roami")
	workDir := t.TempDir()
	paths := storage.Paths{Home: dataDir, Data: dataDir, Database: filepath.Join(dataDir, "database")}
	t.Setenv("HOME", home)
	t.Setenv("ROAMI_HOME", dataDir)
	t.Setenv("ROAMI_DATA", dataDir)
	t.Setenv("ROAMI_DATABASE_DIR", paths.Database)

	host := sessionhost.NewHost(sessionhost.Config{HostID: "host-heal-test"})
	defer host.Shutdown(context.Background())

	ref, err := host.Create(context.Background(), sessionbackend.CreateSpec{
		SessionID: "2026-1218-0058-heal",
		Label:     "活会话自愈",
		Dir:       workDir,
		Exe:       "/bin/sh",
		Args:      []string{"-c", "sleep 30"},
	})
	if err != nil {
		t.Fatalf("create session: %v", err)
	}

	meta := sessmeta.New(paths.Home)
	meta.DataDir = paths.Data
	if err := meta.Put(sessmeta.Row{
		Session:        ref.SessionID,
		Label:          "活会话自愈",
		InitialCwd:     workDir,
		Home:           workDir,
		Backend:        string(sessionbackend.BackendNative),
		HostInstanceID: ref.HostInstanceID,
	}); err != nil {
		t.Fatal(err)
	}
	meta.ReconcileHostGone(string(sessionbackend.BackendNative), ref.HostInstanceID, "stale-boot")

	router := sessionbackend.NewRouter(ref.HostInstanceID, map[string]sessionbackend.SessionBackend{
		ref.HostInstanceID: host,
	})
	var out, errOut bytes.Buffer
	code := nativeCLIList(nil, router, paths, []string{"--json"}, false, &out, &errOut)
	if code != 0 {
		t.Fatalf("nativeCLIList failed: code=%d stderr=%q", code, errOut.String())
	}

	row, err := meta.Lookup(ref.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if row.Status != "live" || row.DiedReason != "" {
		t.Fatalf("expected stale host-restart row to heal to live, got (%q, %q)", row.Status, row.DiedReason)
	}
}
