package opencode

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	execrecord "github.com/ybz21/Roami/internal/agent/execution/record"
	_ "modernc.org/sqlite"
)

type dbFixtureMessage struct {
	ID      string
	Kind    string
	Seq     int64
	Created int64
	Updated int64
	Data    any
}

func createOpenCodeFixtureDB(t *testing.T, providerHome, sessionID, dir string, parentID any, timeIdle, timeBusy int64, idleOutcome string, messages []dbFixtureMessage) string {
	t.Helper()
	dbPath := filepath.Join(providerHome, "opencode", "opencode.db")
	if err := os.MkdirAll(filepath.Dir(dbPath), 0o700); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE session_v2 (
			id TEXT PRIMARY KEY,
			parent_id TEXT,
			directory TEXT NOT NULL,
			time_created INTEGER NOT NULL,
			time_updated INTEGER NOT NULL,
			time_idle INTEGER,
			idle_outcome TEXT,
			time_busy INTEGER
		);
		CREATE TABLE session_message (
			id TEXT PRIMARY KEY,
			session_id TEXT NOT NULL,
			type TEXT NOT NULL,
			seq INTEGER NOT NULL,
			time_created INTEGER NOT NULL,
			time_updated INTEGER NOT NULL,
			data TEXT NOT NULL
		);
	`)
	if err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(
		`INSERT INTO session_v2 (id, parent_id, directory, time_created, time_updated, time_idle, idle_outcome, time_busy) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		sessionID, parentID, dir, 1000, 2000, timeIdle, idleOutcome, timeBusy,
	)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range messages {
		raw, err := json.Marshal(m.Data)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := db.Exec(
			`INSERT INTO session_message (id, session_id, type, seq, time_created, time_updated, data) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			m.ID, sessionID, m.Kind, m.Seq, m.Created, m.Updated, string(raw),
		); err != nil {
			t.Fatal(err)
		}
	}
	return dbPath
}

func TestOpenCodeStorageOutcomeVerificationAndFailClosedCases(t *testing.T) {
	const (
		sessionID = "ses_storage_verify_01"
		turnID    = "msg_user_turn_1"
		prompt    = "implement opencode resident tui"
	)
	promptHash := execrecord.Hash(prompt)

	baseMessages := func() []dbFixtureMessage {
		return []dbFixtureMessage{
			{
				ID: turnID, Kind: "user", Seq: 1, Created: 1100, Updated: 1100,
				Data: map[string]any{"text": prompt, "time": map[string]any{"created": 1100}},
			},
			{
				ID: "msg_asst_1", Kind: "assistant", Seq: 2, Created: 1200, Updated: 1500,
				Data: map[string]any{
					"finish": "stop",
					"time":   map[string]any{"created": 1200, "completed": 1500},
					"content": []any{
						map[string]any{"type": "tool", "id": "call_1", "state": map[string]any{"status": "completed"}, "time": map[string]any{"completed": 1400}},
						map[string]any{"type": "text", "text": "Implemented OpenCode adapter."},
					},
				},
			},
			{
				ID: "msg_idle_1", Kind: "idle", Seq: 3, Created: 1600, Updated: 1600,
				Data: map[string]any{"outcome": "succeeded", "time": map[string]any{"created": 1600}},
			},
		}
	}

	t.Run("valid succeeded", func(t *testing.T) {
		home := t.TempDir()
		dir := t.TempDir()
		createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1100, "succeeded", baseMessages())
		binding := execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
		res, evidence, tools := observedTerminal(binding, turnID, promptHash, false, false)
		if res == nil || res.State != "succeeded" || res.Summary != "Implemented OpenCode adapter." || res.FinishedMS != 1600 {
			t.Fatalf("unexpected result: %+v", res)
		}
		if !execrecord.EvidenceDigest.MatchString(evidence) || tools["call_1"] != 1400 {
			t.Fatalf("evidence=%q tools=%v", evidence, tools)
		}
	})

	t.Run("cancelled interrupted", func(t *testing.T) {
		home := t.TempDir()
		dir := t.TempDir()
		msgs := baseMessages()
		msgs[2].Data = map[string]any{"outcome": "interrupted", "time": map[string]any{"created": 1600}}
		createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1100, "interrupted", msgs)
		binding := execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
		if res, _ := ObservedOutcome(binding, turnID, promptHash, false); res != nil {
			t.Fatalf("uncancelled interrupt must fail closed: %+v", res)
		}
		res, evidence := ObservedOutcome(binding, turnID, promptHash, true)
		if res == nil || res.State != "cancelled" || !execrecord.EvidenceDigest.MatchString(evidence) {
			t.Fatalf("cancelled interrupt: res=%+v evidence=%q", res, evidence)
		}
	})

	t.Run("failed turn", func(t *testing.T) {
		home := t.TempDir()
		dir := t.TempDir()
		msgs := baseMessages()
		msgs[2].Data = map[string]any{
			"outcome": "failed",
			"time":    map[string]any{"created": 1600},
			"error":   map[string]any{"type": "provider.error", "message": "quota exceeded"},
		}
		createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1100, "failed", msgs)
		binding := execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
		res, _ := ObservedOutcome(binding, turnID, promptHash, false)
		if res == nil || res.State != "failed" || res.Summary != "quota exceeded" {
			t.Fatalf("failed turn result=%+v", res)
		}
	})

	t.Run("reconcile input scope change", func(t *testing.T) {
		home := t.TempDir()
		dir := t.TempDir()
		msgs := append(baseMessages()[:2],
			dbFixtureMessage{
				ID: "msg_user_followup", Kind: "user", Seq: 3, Created: 1700, Updated: 1700,
				Data: map[string]any{"text": "manual steering", "time": map[string]any{"created": 1700}},
			},
			dbFixtureMessage{
				ID: "msg_idle_2", Kind: "idle", Seq: 4, Created: 1800, Updated: 1800,
				Data: map[string]any{"outcome": "succeeded", "time": map[string]any{"created": 1800}},
			},
		)
		createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1800, 1700, "succeeded", msgs)
		binding := execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
		if res, _ := ObservedOutcome(binding, turnID, promptHash, false); res != nil {
			t.Fatalf("follow-up user message must fail closed in normal mode: %+v", res)
		}
		res, evidence, _ := observedTerminal(binding, turnID, promptHash, false, true)
		if res == nil || res.State != "failed" || res.Summary != "SESSION_SCOPE_CHANGED_STOPPED" || !execrecord.EvidenceDigest.MatchString(evidence) {
			t.Fatalf("reconcileInput result=%+v evidence=%q", res, evidence)
		}
	})

	failCases := []struct {
		name  string
		setup func(home, dir string) execrecord.SessionBinding
	}{
		{
			name: "wrong directory",
			setup: func(home, dir string) execrecord.SessionBinding {
				createOpenCodeFixtureDB(t, home, sessionID, t.TempDir(), nil, 1600, 1100, "succeeded", baseMessages())
				return execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
			},
		},
		{
			name: "child subagent session rejected",
			setup: func(home, dir string) execrecord.SessionBinding {
				createOpenCodeFixtureDB(t, home, sessionID, dir, "ses_root_parent", 1600, 1100, "succeeded", baseMessages())
				return execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
			},
		},
		{
			name: "busy newer than idle",
			setup: func(home, dir string) execrecord.SessionBinding {
				createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1700, "succeeded", baseMessages())
				return execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
			},
		},
		{
			name: "running tool",
			setup: func(home, dir string) execrecord.SessionBinding {
				msgs := baseMessages()
				msgs[1].Data = map[string]any{
					"finish": "stop",
					"time":   map[string]any{"created": 1200, "completed": 1500},
					"content": []any{
						map[string]any{"type": "tool", "id": "call_1", "state": map[string]any{"status": "running"}},
						map[string]any{"type": "text", "text": "still running"},
					},
				}
				createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1100, "succeeded", msgs)
				return execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
			},
		},
		{
			name: "missing idle row",
			setup: func(home, dir string) execrecord.SessionBinding {
				createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1100, "succeeded", baseMessages()[:2])
				return execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
			},
		},
		{
			name: "world writable db rejected",
			setup: func(home, dir string) execrecord.SessionBinding {
				dbPath := createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1100, "succeeded", baseMessages())
				if err := os.Chmod(dbPath, 0o666); err != nil {
					t.Fatal(err)
				}
				return execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
			},
		},
		{
			name: "symlinked db rejected",
			setup: func(home, dir string) execrecord.SessionBinding {
				other := t.TempDir()
				realDB := createOpenCodeFixtureDB(t, other, sessionID, dir, nil, 1600, 1100, "succeeded", baseMessages())
				linkDir := filepath.Join(home, "opencode")
				if err := os.MkdirAll(linkDir, 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.Symlink(realDB, filepath.Join(linkDir, "opencode.db")); err != nil {
					t.Fatal(err)
				}
				return execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
			},
		},
	}

	for _, tc := range failCases {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			dir := t.TempDir()
			binding := tc.setup(home, dir)
			if res, _ := ObservedOutcome(binding, turnID, promptHash, false); res != nil {
				t.Fatalf("%s unexpectedly accepted: %+v", tc.name, res)
			}
		})
	}
}

func TestOpenCodeTranscriptTailReadsChronologicalExcerptsAndFailsClosed(t *testing.T) {
	const sessionID = "ses_tail_verify_01"
	home := t.TempDir()
	dir := t.TempDir()
	var msgs []dbFixtureMessage
	for i := 1; i <= 8; i++ {
		msgs = append(msgs, dbFixtureMessage{
			ID:      "msg_asst_" + string(rune('0'+i)),
			Kind:    "assistant",
			Seq:     int64(i),
			Created: int64(1000 + i*10),
			Updated: int64(1000 + i*10),
			Data: map[string]any{
				"finish":  "stop",
				"content": []any{map[string]any{"type": "text", "text": "Answer #" + string(rune('0'+i))}},
			},
		})
	}
	createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 2000, 1000, "succeeded", msgs)
	binding := execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}

	tail, err := TranscriptTail(binding)
	if err != nil {
		t.Fatalf("TranscriptTail: %v", err)
	}
	if !execrecord.EvidenceDigest.MatchString(tail.SHA256) || tail.Start != 3 || tail.End != 8 {
		t.Fatalf("unexpected tail bounds/hash: %+v", tail)
	}
	want := strings.Join([]string{"Answer #3", "Answer #4", "Answer #5", "Answer #6", "Answer #7", "Answer #8"}, "\n\n")
	if tail.Text != want {
		t.Fatalf("tail.Text=%q want %q", tail.Text, want)
	}

	// Busy session must fail closed.
	busyHome := t.TempDir()
	createOpenCodeFixtureDB(t, busyHome, sessionID, dir, nil, 1500, 1600, "succeeded", msgs)
	if _, err := TranscriptTail(execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: busyHome}); err == nil || err.Error() != "ROLLOVER_TRANSCRIPT_UNAVAILABLE" {
		t.Fatalf("busy session tail err=%v", err)
	}
}

func TestOpenCodeStorageRejectsOversizedRowAndCumulativeBudget(t *testing.T) {
	const (
		sessionID = "ses_budget_verify_01"
		turnID    = "msg_budget_turn_1"
		prompt    = "check budgets"
	)
	promptHash := execrecord.Hash(prompt)

	origRowCap := maxOpenCodeRowBytes
	origEvidenceCap := maxOpenCodeEvidenceBytes
	t.Cleanup(func() {
		maxOpenCodeRowBytes = origRowCap
		maxOpenCodeEvidenceBytes = origEvidenceCap
	})

	t.Run("single row exceeds maxOpenCodeRowBytes", func(t *testing.T) {
		maxOpenCodeRowBytes = 256
		maxOpenCodeEvidenceBytes = 4096
		home := t.TempDir()
		dir := t.TempDir()
		createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1100, "succeeded", []dbFixtureMessage{
			{ID: turnID, Kind: "user", Seq: 1, Created: 1100, Updated: 1100, Data: map[string]any{"text": prompt, "time": map[string]any{"created": 1100}}},
			{ID: "msg_big_asst", Kind: "assistant", Seq: 2, Created: 1200, Updated: 1500, Data: map[string]any{
				"finish": "stop", "time": map[string]any{"created": 1200, "completed": 1500},
				"content": []any{map[string]any{"type": "text", "text": strings.Repeat("X", 512)}},
			}},
			{ID: "msg_idle", Kind: "idle", Seq: 3, Created: 1600, Updated: 1600, Data: map[string]any{"outcome": "succeeded", "time": map[string]any{"created": 1600}}},
		})
		binding := execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
		if res, _ := ObservedOutcome(binding, turnID, promptHash, false); res != nil {
			t.Fatalf("oversized single row must fail closed: %+v", res)
		}
		if _, err := TranscriptTail(binding); err == nil || err.Error() != "ROLLOVER_TRANSCRIPT_UNAVAILABLE" {
			t.Fatalf("oversized single row tail err=%v", err)
		}
	})

	t.Run("cumulative rows exceed maxOpenCodeEvidenceBytes", func(t *testing.T) {
		maxOpenCodeRowBytes = 1024
		maxOpenCodeEvidenceBytes = 400
		home := t.TempDir()
		dir := t.TempDir()
		createOpenCodeFixtureDB(t, home, sessionID, dir, nil, 1600, 1100, "succeeded", []dbFixtureMessage{
			{ID: "msg_filler_1", Kind: "assistant", Seq: 1, Created: 900, Updated: 900, Data: map[string]any{"finish": "stop", "content": []any{map[string]any{"type": "text", "text": strings.Repeat("A", 180)}}}},
			{ID: turnID, Kind: "user", Seq: 2, Created: 1100, Updated: 1100, Data: map[string]any{"text": prompt, "time": map[string]any{"created": 1100}}},
			{ID: "msg_asst_ok", Kind: "assistant", Seq: 3, Created: 1200, Updated: 1500, Data: map[string]any{
				"finish": "stop", "time": map[string]any{"created": 1200, "completed": 1500},
				"content": []any{map[string]any{"type": "text", "text": strings.Repeat("B", 180)}},
			}},
			{ID: "msg_idle", Kind: "idle", Seq: 4, Created: 1600, Updated: 1600, Data: map[string]any{"outcome": "succeeded", "time": map[string]any{"created": 1600}}},
		})
		binding := execrecord.SessionBinding{ProviderID: sessionID, Directory: dir, ProviderHome: home}
		if res, _ := ObservedOutcome(binding, turnID, promptHash, false); res != nil {
			t.Fatalf("cumulative evidence over budget must fail closed: %+v", res)
		}
	})
}
