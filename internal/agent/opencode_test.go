package agent

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func seedOpenCodeAgentDB(t *testing.T, xdgData string) *sql.DB {
	t.Helper()
	dbPath := filepath.Join(xdgData, "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec(`CREATE TABLE session_v2 (
		id TEXT PRIMARY KEY,
		parent_id TEXT,
		directory TEXT NOT NULL,
		time_created INTEGER NOT NULL,
		time_updated INTEGER NOT NULL
	)`)
	if err != nil {
		t.Fatal(err)
	}
	return db
}

func TestOpenCodeConversationIDAndResumeCommand(t *testing.T) {
	a := Get("opencode")
	if a == nil {
		t.Fatal("opencode agent not registered")
	}
	valid := []string{
		"ses_e5a376a2cffeCG8oWNy2SX8DdI",
		"ses_01JXOPENCODE99",
		"ses_a-b_1",
	}
	for _, id := range valid {
		if !ValidOpenCodeConversationID(id) {
			t.Fatalf("ValidOpenCodeConversationID(%q)=false", id)
		}
		if got, want := a.ResumeCommand(id), "opencode --session "+id; got != want {
			t.Fatalf("ResumeCommand(%q)=%q want %q", id, got, want)
		}
	}
	invalid := []string{
		"",
		"   ",
		"ses_",
		"ses_../escape",
		"ses_foo/bar",
		"ses_foo;rm -rf /",
		"ses_foo bar",
		"11111111-2222-3333-4444-555555555555",
		"ses_" + strings.Repeat("a", 125),
	}
	for _, id := range invalid {
		if ValidOpenCodeConversationID(id) {
			t.Fatalf("ValidOpenCodeConversationID(%q)=true", id)
		}
		if got := a.ResumeCommand(id); got != "" {
			t.Fatalf("ResumeCommand(%q)=%q want empty", id, got)
		}
	}
}

func TestOpenCodeConversationDirAndDetectConversationID(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	workA := t.TempDir()
	workB := t.TempDir()
	db := seedOpenCodeAgentDB(t, xdg)

	// Insert older root, newer root, newer child subagent, and a session in another directory.
	rows := []struct {
		id, dir string
		parent  any
		updated int64
	}{
		{"ses_older_root", workA, nil, 1000},
		{"ses_latest_root", workA, nil, 2000},
		{"ses_child_subagent", workA, "ses_latest_root", 3000},
		{"ses_other_dir", workB, nil, 4000},
	}
	for _, r := range rows {
		if _, err := db.Exec(`INSERT INTO session_v2 (id, parent_id, directory, time_created, time_updated) VALUES (?, ?, ?, ?, ?)`, r.id, r.parent, r.dir, r.updated, r.updated); err != nil {
			t.Fatal(err)
		}
	}

	a := Get("opencode")
	if got := a.DetectConversationID(workA); got != "ses_latest_root" {
		t.Fatalf("DetectConversationID(workA)=%q want ses_latest_root", got)
	}
	if got := a.DetectConversationID(workB); got != "ses_other_dir" {
		t.Fatalf("DetectConversationID(workB)=%q want ses_other_dir", got)
	}
	if got := a.DetectConversationID(t.TempDir()); got != "" {
		t.Fatalf("DetectConversationID(unmatched)=%q want empty", got)
	}
	if got := a.DetectConversationID(""); got != "" {
		t.Fatalf("DetectConversationID(empty)=%q want empty", got)
	}
	if got := a.ConversationDir("ses_latest_root"); got != workA {
		t.Fatalf("ConversationDir(ses_latest_root)=%q want %q", got, workA)
	}
	if got := a.ConversationDir("ses_missing"); got != "" {
		t.Fatalf("ConversationDir(missing)=%q want empty", got)
	}
	if got := a.ConversationDir("../bad"); got != "" {
		t.Fatalf("ConversationDir(invalid)=%q want empty", got)
	}
}

func TestOpenCodeDBMissingFailsClosedWithoutCreatingFile(t *testing.T) {
	xdg := t.TempDir()
	t.Setenv("XDG_DATA_HOME", xdg)
	a := Get("opencode")
	if got := a.ConversationDir("ses_missing"); got != "" {
		t.Fatalf("ConversationDir=%q", got)
	}
	if got := a.DetectConversationID("/tmp"); got != "" {
		t.Fatalf("DetectConversationID=%q", got)
	}
	if _, err := os.Stat(OpenCodeDBPath()); !os.IsNotExist(err) {
		t.Fatalf("missing DB read created file: %v", err)
	}
}
