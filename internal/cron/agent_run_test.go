package cron

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/session/coord"
	"github.com/ybz21/Roami/internal/session/host"
	"github.com/ybz21/Roami/internal/session/ipc"
)

func TestAgentRunRecordsNativeExitAndNotifiesInbox(t *testing.T) {
	dir := t.TempDir()
	bin := t.TempDir()
	const artifactText = "agent result"
	fakeCodex := "#!/bin/sh\ncat > prompt-received\nprintf '%s' '" + artifactText + "' > report\nexit 7\n"
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(fakeCodex), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	t.Setenv("ROAMI_TERM_BIN", filepath.Join(dir, "missing-roami-term"))

	s := openTest(t, dir)
	db, err := sessioncoord.Open(filepath.Join(dir, "session-host.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	host := sessionhost.NewHost(sessionhost.Config{HostID: "cron-test", LogsDir: filepath.Join(dir, "logs"), Coord: db})
	defer host.Shutdown(context.Background())
	server, err := sessionipc.NewServer(host, dir)
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	desc := server.Descriptor()
	descPath := filepath.Join(dir, "hosts", desc.HostID+".json")
	if err := sessionipc.WriteEndpointDescriptor(descPath, desc); err != nil {
		t.Fatal(err)
	}
	if err := db.RegisterHost(sessioncoord.HostRecord{HostID: desc.HostID, Endpoint: desc.Address, TokenPath: descPath, PID: desc.PID}); err != nil {
		t.Fatal(err)
	}
	pointer, err := db.Pointer()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.SwitchHost(desc.HostID, pointer.CurrentHost, pointer.Generation, sessioncoord.DefaultMaxDrainingHosts); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	go func() { _ = server.Serve(ctx) }()

	const prompt = "Generate the report"
	job, err := s.AddOrUpdate(Config{Name: "agent receipt", Cron: "0 9 * * *", Action: "agent", Provider: "codex",
		Prompt: prompt, Workdir: dir, Artifact: "report", Notify: true}, WriteOptions{})
	if err != nil {
		t.Fatal(err)
	}
	started, err := s.RunNow(ctx, job.Name)
	if err != nil || !started.OK || started.Session == "" || started.DoneAt != 0 || started.Exit != nil {
		t.Fatalf("agent launch: %+v %v", started, err)
	}
	var workers sync.WaitGroup
	var tracking sync.Map
	for range 2 {
		if err := s.followAgents(ctx, &workers, &tracking); err != nil {
			t.Fatal(err)
		}
		workers.Wait()
	}

	received, err := os.ReadFile(filepath.Join(dir, "prompt-received"))
	if err != nil || string(received) != prompt {
		t.Fatalf("agent prompt: %q %v", received, err)
	}
	runs, err := s.Runs(job.Name, 1)
	if err != nil || len(runs) != 1 {
		t.Fatalf("agent history: %+v %v", runs, err)
	}
	run := runs[0]
	if run.ID != started.ID || run.Session != started.Session || run.OK || run.Exit == nil || *run.Exit != 7 ||
		run.DoneAt < run.At || run.TookSec != run.DoneAt-run.At || run.Artifact != filepath.Join(dir, "report") || run.ArtifactSize != int64(len(artifactText)) {
		t.Fatalf("agent exit receipt: %+v", run)
	}
	var count int
	var typ, title, body, dedupe string
	err = s.db.QueryRow("SELECT COUNT(*),type,title,body,dedupe FROM plugin_notifications WHERE source='roam.web'").
		Scan(&count, &typ, &title, &body, &dedupe)
	if err != nil || count != 1 || typ != "cron.error" || title != job.Name ||
		!strings.Contains(body, artifactText) || !strings.HasPrefix(dedupe, "cron.error|"+started.Session+"|") {
		t.Fatalf("agent inbox: %d %q %q %q %q %v", count, typ, title, body, dedupe, err)
	}
}
