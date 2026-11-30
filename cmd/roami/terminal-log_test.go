package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	metadb "github.com/ybz21/Roami/internal/storage"
	tmuxrt "github.com/ybz21/Roami/internal/tmuxruntime"
)

func TestPruneTerminalLogsKeepsProtectedSessions(t *testing.T) {
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("legacy descriptor observation is unavailable")
	}
	dir := t.TempDir()
	db, err := metadb.Open(dir, metadb.Options{})
	if err != nil {
		t.Fatal(err)
	}
	logs := filepath.Join(dir, "logs")
	if err := os.Mkdir(logs, 0700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Truncate(time.Second)
	old := now.Add(-96 * time.Hour)
	const live = "2026-1126-1000-000c"
	cases := []struct {
		id, status, reason, epoch string
		modified, ended           time.Time
		removed                   bool
	}{
		{"2026-1126-1000-000a", "dead", "killed", "old-epoch", old, old.Add(time.Hour), true},
		{"2026-1126-1000-000b", "dead", "killed", "old-epoch", old, now.Add(-time.Hour), false},
		{live, "dead", "killed", "old-epoch", old, old.Add(time.Hour), false},
		{"2026-1126-1000-000d", "live", "", "current-epoch", old, old.Add(time.Hour), false},
		{"2026-1126-1000-000e", "dead", "host-restart", "old-epoch", old, old.Add(time.Hour), false},
		{"2026-1126-1000-000f", "dead", "host-restart", "", old, old.Add(time.Hour), false},
		{"2026-1126-1000-000g", "dead", "killed", "", old, old.Add(time.Hour), false},
		{"2026-1126-1000-000h", "", "", "", old, old.Add(time.Hour), false},
		{"2026-1126-1000-000i", "dead", "killed", "old-epoch", now, old.Add(time.Hour), false},
		{"2026-1126-1000-000j", "dead", "killed", "old-epoch", old.Add(-2 * time.Hour), old.Add(time.Hour), false},
		{"2026-1126-1000-000k", "dead", "oom", "old-epoch", old, old.Add(time.Hour), false},
	}
	for _, c := range cases {
		path := filepath.Join(logs, c.id+".log")
		if err := os.WriteFile(path, []byte("test output"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(path, c.modified, c.modified); err != nil {
			t.Fatal(err)
		}
		if c.status != "" {
			_, err := db.Exec(`INSERT INTO sessions(id,status,died_reason,tmux_epoch,created_at,died_at)
				VALUES(?,?,?,?,?,?)`, c.id, c.status, c.reason, c.epoch, old.Add(-time.Hour).Format(time.RFC3339), c.ended.Format(time.RFC3339))
			if err != nil {
				t.Fatal(err)
			}
		}
	}
	for _, entry := range []string{"2026-1126-1000-000a.prompt", "unrecognized.log"} {
		if err := os.WriteFile(filepath.Join(logs, entry), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	link := filepath.Join(logs, "2026-1126-1000-000z.log")
	protectedFile := filepath.Join(logs, live+".log")
	if err := os.Symlink(protectedFile, link); err != nil {
		t.Fatal(err)
	}
	wrapper := filepath.Join(dir, "tmux-fixture")
	rt := tmuxrt.Runtime{TmuxBin: wrapper, LogsDir: logs}
	ctx := context.Background()
	cutoff := now.Add(-72 * time.Hour)
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexit 1\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if n, err := pruneTerminalLogs(ctx, rt, db, nil, cutoff); n != 0 || err == nil {
		t.Fatalf("unreadable tmux: removed %d, err = %v", n, err)
	}
	fake := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' '\u00241\t1700000000\t%s\tactive fixture'\n", live)
	if err := os.WriteFile(wrapper, []byte(fake), 0700); err != nil {
		t.Fatal(err)
	}
	if n, err := pruneTerminalLogs(ctx, rt, db, nil, cutoff); n != 1 || err != nil {
		t.Fatalf("removed %d, err = %v", n, err)
	}
	for _, c := range cases {
		_, err := os.Stat(filepath.Join(logs, c.id+".log"))
		if (c.removed && !os.IsNotExist(err)) || (!c.removed && err != nil) {
			t.Errorf("session %s, removed want %v, stat = %v", c.id, c.removed, err)
		}
	}
	for _, path := range []string{link, filepath.Join(logs, "2026-1126-1000-000a.prompt"), filepath.Join(logs, "unrecognized.log")} {
		if _, err := os.Lstat(path); err != nil {
			t.Errorf("unknown entry %s: %v", filepath.Base(path), err)
		}
	}
}
