package swarm

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/storage"
)

func openTestStore(t *testing.T) (*Store, storage.Paths) {
	t.Helper()
	root := t.TempDir()
	paths, err := storage.ResolvePaths(root, root)
	if err != nil {
		t.Fatalf("resolve paths: %v", err)
	}
	store, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})
	return store, paths
}

func TestNewSwarmIDAndValidateSwarmID(t *testing.T) {
	re := regexp.MustCompile(`^sw-[a-z0-9]{8}$`)
	seen := map[string]bool{}
	for i := 0; i < 200; i++ {
		id, err := NewSwarmID()
		if err != nil {
			t.Fatalf("NewSwarmID: %v", err)
		}
		if !re.MatchString(id) {
			t.Fatalf("unexpected Swarm ID format: %q", id)
		}
		if err := ValidateSwarmID(id); err != nil {
			t.Fatalf("ValidateSwarmID(%q) failed: %v", id, err)
		}
		if seen[id] {
			t.Fatalf("duplicate Swarm ID generated: %q", id)
		}
		seen[id] = true
	}

	validCases := []string{
		"sw-a7k9m2p4",
		"sw-63020cb635af47eeb76d1025a865aa56",
		"sw-team-alpha1",
	}
	for _, id := range validCases {
		if err := ValidateSwarmID(id); err != nil {
			t.Errorf("expected %q to be valid, got %v", id, err)
		}
	}

	invalidCases := []string{
		"",
		".",
		"..",
		"../sw-a7k9m2p4",
		"sw-../etc",
		"sw-a7k9/m2p4",
		`sw-a7k9\m2p4`,
		"sw-A7K9M2P4",
		"sw-abc",
		"sw--a7k9m2p4",
		"sw-a7k9m2p4-",
		"sw-a7k9 m2p4",
		"team-a7k9m2p4",
		"sw-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa12345",
	}
	for _, id := range invalidCases {
		if err := ValidateSwarmID(id); !errors.Is(err, ErrInvalid) {
			t.Errorf("expected ErrInvalid for %q, got %v", id, err)
		}
	}
}

func TestCatalogCRUDAndArchiveDeleteLifecycle(t *testing.T) {
	store, _ := openTestStore(t)
	projectDir := t.TempDir()

	created, err := store.CreateSwarm(SwarmEntry{
		Name:       "Launch Team",
		ProjectID:  "proj-1",
		ProjectDir: projectDir,
	}, []Member{
		{Name: "Main", Role: RoleMain, Executor: "claude", Mission: "Coordinate team"},
		{Name: "Writer", Role: RoleMember, Executor: "codex", Model: "gpt-5", Mission: "Draft posts"},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	if err := ValidateSwarmID(created.ID); err != nil {
		t.Fatalf("generated id invalid: %v", err)
	}

	// Verify directory permissions (0700), DB file permissions (0600), and SQLite PRAGMAs.
	dir, err := store.SwarmDir(created.ID)
	if err != nil {
		t.Fatalf("SwarmDir: %v", err)
	}
	dbPath, err := store.SwarmDBPath(created.ID)
	if err != nil {
		t.Fatalf("SwarmDBPath: %v", err)
	}
	if info, err := os.Stat(dir); err != nil {
		t.Fatalf("stat swarm dir: %v", err)
	} else if info.Mode().Perm() != 0700 {
		t.Fatalf("expected dir perm 0700, got %o", info.Mode().Perm())
	}
	if info, err := os.Stat(dbPath); err != nil {
		t.Fatalf("stat swarm db: %v", err)
	} else if info.Mode().Perm() != 0600 {
		t.Fatalf("expected db perm 0600, got %o", info.Mode().Perm())
	}

	if err := store.WithInstance(created.ID, func(inst *InstanceDB) error {
		var mode string
		if err := inst.db.QueryRow(`PRAGMA journal_mode`).Scan(&mode); err != nil {
			return err
		}
		if mode != "wal" {
			t.Fatalf("expected journal_mode=wal, got %q", mode)
		}
		var fk int
		if err := inst.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
			return err
		}
		if fk != 1 {
			t.Fatalf("expected foreign_keys=1, got %d", fk)
		}
		var busy int
		if err := inst.db.QueryRow(`PRAGMA busy_timeout`).Scan(&busy); err != nil {
			return err
		}
		if busy != 5000 {
			t.Fatalf("expected busy_timeout=5000, got %d", busy)
		}
		members, err := inst.ListMembers(false)
		if err != nil {
			return err
		}
		if len(members) != 2 || members[0].Name != "Main" || members[1].Name != "Writer" {
			t.Fatalf("unexpected initial members: %+v", members)
		}
		return nil
	}); err != nil {
		t.Fatalf("WithInstance: %v", err)
	}
	if !store.HasOpenInstance(created.ID) {
		t.Fatalf("expected cached instance to be open")
	}

	// GetSwarm and ListSwarms filtering.
	fetched, err := store.GetSwarm(created.ID)
	if err != nil || fetched.Name != "Launch Team" || fetched.ProjectID != "proj-1" {
		t.Fatalf("GetSwarm mismatch: %+v, err=%v", fetched, err)
	}
	list, err := store.ListSwarms(SwarmFilter{ProjectID: "proj-1"})
	if err != nil || len(list) != 1 || list[0].ID != created.ID {
		t.Fatalf("ListSwarms(proj-1) mismatch: %+v, err=%v", list, err)
	}
	emptyList, err := store.ListSwarms(SwarmFilter{ProjectID: "other"})
	if err != nil || len(emptyList) != 0 {
		t.Fatalf("ListSwarms(other) expected empty, got %+v, err=%v", emptyList, err)
	}

	// UpdateSwarm: rename, pause, then archive (which must close the instance connection).
	newName := "Launch Team v2"
	paused := true
	archived := true
	updated, err := store.UpdateSwarm(created.ID, SwarmPatch{
		Name:     &newName,
		Paused:   &paused,
		Archived: &archived,
	})
	if err != nil {
		t.Fatalf("UpdateSwarm: %v", err)
	}
	if updated.Name != newName || !updated.Paused || !updated.Archived {
		t.Fatalf("unexpected updated entry: %+v", updated)
	}
	if store.HasOpenInstance(created.ID) {
		t.Fatalf("expected archived swarm instance connection to be closed")
	}

	activeOnly, err := store.ListSwarms(SwarmFilter{IncludeArchived: false})
	if err != nil || len(activeOnly) != 0 {
		t.Fatalf("expected 0 active swarms, got %+v, err=%v", activeOnly, err)
	}
	withArchived, err := store.ListSwarms(SwarmFilter{IncludeArchived: true})
	if err != nil || len(withArchived) != 1 {
		t.Fatalf("expected 1 swarm with archived included, got %+v, err=%v", withArchived, err)
	}

	// DeleteSwarm must remove ~/.roami/swarms/<id> and catalog entry.
	if err := store.DeleteSwarm(created.ID); err != nil {
		t.Fatalf("DeleteSwarm: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("expected swarm dir %s to be deleted, stat err=%v", dir, err)
	}
	if _, err := store.GetSwarm(created.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}

	// Rollback test: duplicate initial member names should leave no catalog entry or dir.
	_, err = store.CreateSwarm(SwarmEntry{
		ID:         "sw-roll1234",
		Name:       "Broken Swarm",
		ProjectDir: projectDir,
	}, []Member{
		{Name: "Dup", Executor: "claude"},
		{Name: "Dup", Executor: "codex"},
	})
	if !errors.Is(err, ErrConflict) {
		t.Fatalf("expected ErrConflict on duplicate initial members, got %v", err)
	}
	if _, err := store.GetSwarm("sw-roll1234"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected rollback to remove catalog entry, got %v", err)
	}
	if rollDir, _ := store.SwarmDir("sw-roll1234"); rollDir != "" {
		if _, err := os.Stat(rollDir); !os.IsNotExist(err) {
			t.Fatalf("expected rollback to remove swarm dir, stat err=%v", err)
		}
	}
}

func TestPhysicalIsolationBetweenSwarms(t *testing.T) {
	store, _ := openTestStore(t)
	dirA := t.TempDir()
	dirB := t.TempDir()

	swarmA, err := store.CreateSwarm(SwarmEntry{Name: "Team A", ProjectDir: dirA}, nil)
	if err != nil {
		t.Fatalf("create swarm A: %v", err)
	}
	swarmB, err := store.CreateSwarm(SwarmEntry{Name: "Team B", ProjectDir: dirB}, nil)
	if err != nil {
		t.Fatalf("create swarm B: %v", err)
	}

	pathA, _ := store.SwarmDBPath(swarmA.ID)
	pathB, _ := store.SwarmDBPath(swarmB.ID)
	if pathA == pathB {
		t.Fatalf("expected distinct DB paths, both were %s", pathA)
	}

	// Write identically named members, tasks, messages, artifacts, crons, tick states to both Swarms.
	var memberBID string
	for _, tc := range []struct {
		swarmID string
		label   string
	}{
		{swarmA.ID, "A"},
		{swarmB.ID, "B"},
	} {
		err := store.WithInstance(tc.swarmID, func(db *InstanceDB) error {
			m, err := db.CreateMember(Member{
				Name:     "Analyst",
				Role:     RoleMember,
				Mission:  "Mission " + tc.label,
				Executor: "codex",
			})
			if err != nil {
				return err
			}
			if tc.label == "B" {
				memberBID = m.ID
			}
			task, err := db.CreateTask(Task{
				Title:            "Task " + tc.label,
				AssigneeMemberID: m.ID,
			})
			if err != nil {
				return err
			}
			if _, err := db.CreateMessage(Message{
				Kind:       MsgGroup,
				AuthorKind: AuthorHuman,
				AuthorName: "human",
				Body:       "Hello " + tc.label,
			}); err != nil {
				return err
			}
			if _, err := db.CreateArtifact(Artifact{
				TaskID:     task.ID,
				MemberID:   m.ID,
				MemberName: m.Name,
				Path:       "reports/out.md",
				Summary:    "Summary " + tc.label,
				Bytes:      128,
			}); err != nil {
				return err
			}
			if _, err := db.CreateCron(CronJob{
				TargetMemberID: m.ID,
				Schedule:       "0 9 * * *",
				Prompt:         "Check " + tc.label,
				Enabled:        true,
				NextRunMS:      1000,
			}); err != nil {
				return err
			}
			if _, err := db.SaveTickState(TickState{
				MemberID:      m.ID,
				LastCursor:    "cursor-" + tc.label,
				RepeatedCount: 1,
			}); err != nil {
				return err
			}
			return nil
		})
		if err != nil {
			t.Fatalf("seed swarm %s: %v", tc.label, err)
		}
	}

	// Delete Swarm A completely and verify Swarm B is completely untouched.
	if err := store.DeleteSwarm(swarmA.ID); err != nil {
		t.Fatalf("DeleteSwarm(A): %v", err)
	}
	if _, err := os.Stat(pathA); !os.IsNotExist(err) {
		t.Fatalf("expected Swarm A db file deleted, got %v", err)
	}

	err = store.WithInstance(swarmB.ID, func(db *InstanceDB) error {
		m, err := db.GetMember(memberBID)
		if err != nil || m.Mission != "Mission B" {
			return fmt.Errorf("unexpected member B: %+v, err=%v", m, err)
		}
		tasks, err := db.ListTasks(TaskFilter{})
		if err != nil || len(tasks) != 1 || tasks[0].Title != "Task B" {
			return fmt.Errorf("unexpected tasks B: %+v, err=%v", tasks, err)
		}
		msgs, err := db.ListGroupMessages(0, 0, 10)
		if err != nil || len(msgs) != 1 || msgs[0].Body != "Hello B" {
			return fmt.Errorf("unexpected messages B: %+v, err=%v", msgs, err)
		}
		arts, err := db.ListArtifacts(ArtifactFilter{Limit: 10})
		if err != nil || len(arts) != 1 || arts[0].Summary != "Summary B" {
			return fmt.Errorf("unexpected artifacts B: %+v, err=%v", arts, err)
		}
		crons, err := db.ListCrons(true)
		if err != nil || len(crons) != 1 || crons[0].Prompt != "Check B" {
			return fmt.Errorf("unexpected crons B: %+v, err=%v", crons, err)
		}
		ts, err := db.GetTickState(memberBID)
		if err != nil || ts.LastCursor != "cursor-B" {
			return fmt.Errorf("unexpected tick_state B: %+v, err=%v", ts, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify Swarm B after deleting Swarm A: %v", err)
	}
}

func TestMembersCRUDAndMissionVersionIncrement(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{Name: "Ops", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}

	err = store.WithInstance(sw.ID, func(db *InstanceDB) error {
		m, err := db.CreateMember(Member{
			Name:     "Scout",
			Role:     RoleMember,
			Mission:  "Track daily metrics",
			Executor: "mcode",
			Model:    "minimax-m2",
		})
		if err != nil {
			return err
		}
		if m.MissionVersion != 1 {
			t.Fatalf("expected initial MissionVersion=1, got %d", m.MissionVersion)
		}

		// Duplicate name -> ErrConflict.
		if _, err := db.CreateMember(Member{Name: "Scout", Executor: "claude"}); !errors.Is(err, ErrConflict) {
			t.Fatalf("expected ErrConflict for duplicate name, got %v", err)
		}

		// Changing mission increments mission_version.
		m, err = db.UpdateMemberMission(m.ID, "Track weekly metrics and trends")
		if err != nil {
			return err
		}
		if m.MissionVersion != 2 || m.Mission != "Track weekly metrics and trends" {
			t.Fatalf("expected MissionVersion=2, got %+v", m)
		}

		// Updating unrelated field (paused) does NOT bump mission_version.
		paused := true
		sameMission := m.Mission
		m, err = db.UpdateMember(m.ID, MemberPatch{Paused: &paused, Mission: &sameMission})
		if err != nil {
			return err
		}
		if m.MissionVersion != 2 || !m.Paused {
			t.Fatalf("expected MissionVersion still 2 and Paused=true, got %+v", m)
		}

		// Hot-switch runtime executor/model/session and clear lastError.
		m, err = db.UpdateMemberRuntime(m.ID, "codex", "gpt-5.3-codex", "sess-123", "")
		if err != nil {
			return err
		}
		if m.Executor != "codex" || m.Model != "gpt-5.3-codex" || m.SessionID != "sess-123" {
			t.Fatalf("unexpected runtime update: %+v", m)
		}

		// Record session launch error without losing member identity.
		m, err = db.SetMemberSession(m.ID, "", "binary not found")
		if err != nil {
			return err
		}
		if m.SessionID != "" || m.LastError != "binary not found" {
			t.Fatalf("unexpected session error update: %+v", m)
		}

		// Lookup by name works.
		byName, err := db.GetMemberByName("Scout")
		if err != nil || byName.ID != m.ID {
			t.Fatalf("GetMemberByName failed: %+v, err=%v", byName, err)
		}

		// Retire member hides from active list but preserves record.
		m, err = db.RetireMember(m.ID)
		if err != nil {
			return err
		}
		if !m.Retired || m.SessionID != "" {
			t.Fatalf("expected retired member with empty session, got %+v", m)
		}
		active, err := db.ListMembers(false)
		if err != nil || len(active) != 0 {
			t.Fatalf("expected 0 active members, got %+v, err=%v", active, err)
		}
		all, err := db.ListMembers(true)
		if err != nil || len(all) != 1 || !all[0].Retired {
			t.Fatalf("expected 1 retired member in full list, got %+v, err=%v", all, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("members CRUD: %v", err)
	}
}

func TestTasksCRUDAndVersionIncrement(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{Name: "Tasks", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}

	err = store.WithInstance(sw.ID, func(db *InstanceDB) error {
		m, err := db.CreateMember(Member{Name: "Builder", Executor: "claude"})
		if err != nil {
			return err
		}

		// Unassigned task must succeed with foreign_keys=ON.
		unassigned, err := db.CreateTask(Task{Title: "Backlog item", Description: "Needs triage"})
		if err != nil {
			t.Fatalf("CreateTask(unassigned): %v", err)
		}
		if unassigned.AssigneeMemberID != "" || unassigned.Status != TaskTodo || unassigned.Version != 1 {
			t.Fatalf("unexpected unassigned task: %+v", unassigned)
		}

		// Assigning to non-existent member must fail with ErrMemberMissing.
		if _, err := db.CreateTask(Task{Title: "Bad", AssigneeMemberID: "mem-nonexistent"}); !errors.Is(err, ErrMemberMissing) {
			t.Fatalf("expected ErrMemberMissing for invalid assignee, got %v", err)
		}

		// UpdateTask increments version on every mutation.
		doing := TaskDoing
		needHuman := true
		updated, err := db.UpdateTask(unassigned.ID, TaskPatch{
			AssigneeMemberID: &m.ID,
			Status:           &doing,
			NeedHuman:        &needHuman,
		})
		if err != nil {
			return err
		}
		if updated.Version != 2 || updated.AssigneeMemberID != m.ID || updated.Status != TaskDoing || !updated.NeedHuman {
			t.Fatalf("unexpected updated task v2: %+v", updated)
		}

		done := TaskDone
		noHuman := false
		updated, err = db.UpdateTask(unassigned.ID, TaskPatch{Status: &done, NeedHuman: &noHuman})
		if err != nil {
			return err
		}
		if updated.Version != 3 || updated.Status != TaskDone || updated.NeedHuman {
			t.Fatalf("unexpected updated task v3: %+v", updated)
		}

		// Filter tests.
		if _, err := db.CreateTask(Task{
			Title:            "Blocked task",
			AssigneeMemberID: m.ID,
			Status:           TaskBlocked,
			NeedHuman:        true,
		}); err != nil {
			return err
		}
		blocked, err := db.ListTasks(TaskFilter{
			AssigneeMemberID: m.ID,
			Statuses:         []TaskStatus{TaskBlocked},
			NeedHumanOnly:    true,
		})
		if err != nil || len(blocked) != 1 || blocked[0].Title != "Blocked task" {
			t.Fatalf("unexpected filtered tasks: %+v, err=%v", blocked, err)
		}

		if _, err := db.GetTask("tsk-missing"); !errors.Is(err, ErrTaskMissing) {
			t.Fatalf("expected ErrTaskMissing, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("tasks CRUD: %v", err)
	}
}

func TestMessagesGroupDirectAndInboxCursors(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{Name: "Chat", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}

	err = store.WithInstance(sw.ID, func(db *InstanceDB) error {
		alice, err := db.CreateMember(Member{Name: "Alice", Executor: "claude"})
		if err != nil {
			return err
		}
		bob, err := db.CreateMember(Member{Name: "Bob", Executor: "codex"})
		if err != nil {
			return err
		}

		m1, err := db.CreateMessage(Message{
			Kind:       MsgGroup,
			AuthorKind: AuthorHuman,
			AuthorName: "human",
			Body:       "@Alice @Bob kick off",
			Mentions:   []string{alice.ID, bob.ID},
		})
		if err != nil {
			return err
		}
		m2, err := db.CreateMessage(Message{
			Kind:              MsgDirect,
			AuthorKind:        AuthorMember,
			AuthorMemberID:    alice.ID,
			AuthorName:        alice.Name,
			RecipientMemberID: bob.ID,
			Body:              "DM to Bob",
			HopCount:          1,
		})
		if err != nil {
			return err
		}
		m3, err := db.CreateMessage(Message{
			Kind:           MsgGroup,
			AuthorKind:     AuthorMember,
			AuthorMemberID: bob.ID,
			AuthorName:     bob.Name,
			Body:           "Group reply from Bob",
		})
		if err != nil {
			return err
		}
		m4, err := db.CreateMessage(Message{
			Kind:              MsgCron,
			AuthorKind:        AuthorSystem,
			AuthorName:        "cron",
			RecipientMemberID: alice.ID,
			Body:              "Morning check",
		})
		if err != nil {
			return err
		}

		// Group chat only returns m1 and m3 in ascending order.
		groupMsgs, err := db.ListGroupMessages(0, 0, 10)
		if err != nil || len(groupMsgs) != 2 || groupMsgs[0].ID != m1.ID || groupMsgs[1].ID != m3.ID {
			t.Fatalf("unexpected group messages: %+v, err=%v", groupMsgs, err)
		}
		if len(groupMsgs[0].Mentions) != 2 || groupMsgs[0].Mentions[0] != alice.ID {
			t.Fatalf("expected mentions round-trip, got %+v", groupMsgs[0].Mentions)
		}

		// Pagination with beforeID and afterID.
		beforeM3, err := db.ListGroupMessages(0, m3.ID, 10)
		if err != nil || len(beforeM3) != 1 || beforeM3[0].ID != m1.ID {
			t.Fatalf("unexpected beforeID group messages: %+v, err=%v", beforeM3, err)
		}
		afterM1, err := db.ListGroupMessages(m1.ID, 0, 10)
		if err != nil || len(afterM1) != 1 || afterM1[0].ID != m3.ID {
			t.Fatalf("unexpected afterID group messages: %+v, err=%v", afterM1, err)
		}

		// Direct messages for Bob includes m2; for Alice includes m2 (authored DM) and m4 (directed cron).
		bobDMs, err := db.ListDirectMessages(bob.ID, 0, 0, 10)
		if err != nil || len(bobDMs) != 1 || bobDMs[0].ID != m2.ID {
			t.Fatalf("unexpected bob DMs: %+v, err=%v", bobDMs, err)
		}
		aliceDMs, err := db.ListDirectMessages(alice.ID, 0, 0, 10)
		if err != nil || len(aliceDMs) != 2 || aliceDMs[0].ID != m2.ID || aliceDMs[1].ID != m4.ID {
			t.Fatalf("unexpected alice DMs: %+v, err=%v", aliceDMs, err)
		}

		// Inbox messages for Bob: m1 (group by human), m2 (DM from Alice); excludes m3 (self) and m4 (cron to Alice).
		bobInbox, err := db.ListInboxMessages(bob.ID, 0, 10)
		if err != nil || len(bobInbox) != 2 || bobInbox[0].ID != m1.ID || bobInbox[1].ID != m2.ID {
			t.Fatalf("unexpected bob inbox: %+v, err=%v", bobInbox, err)
		}
		unread, err := db.CountUnreadMessages(bob.ID)
		if err != nil || unread != 2 {
			t.Fatalf("expected 2 unread messages for bob, got %d, err=%v", unread, err)
		}

		// Monotonic cursor advances for delivered and read.
		r, err := db.AdvanceDeliveredMsgID(bob.ID, m2.ID)
		if err != nil || r.LastDeliveredMsgID != m2.ID || r.LastReadMsgID != 0 {
			t.Fatalf("unexpected delivered cursor: %+v, err=%v", r, err)
		}
		// Smaller ID must not move cursor backward.
		r, err = db.AdvanceDeliveredMsgID(bob.ID, m1.ID)
		if err != nil || r.LastDeliveredMsgID != m2.ID {
			t.Fatalf("cursor moved backward: %+v, err=%v", r, err)
		}
		r, err = db.AdvanceReadMsgID(bob.ID, m2.ID)
		if err != nil || r.LastReadMsgID != m2.ID || r.LastDeliveredMsgID != m2.ID {
			t.Fatalf("unexpected read cursor: %+v, err=%v", r, err)
		}
		r, err = db.AdvanceReadMsgID(bob.ID, m1.ID)
		if err != nil || r.LastReadMsgID != m2.ID {
			t.Fatalf("read cursor moved backward: %+v, err=%v", r, err)
		}

		unread, err = db.CountUnreadMessages(bob.ID)
		if err != nil || unread != 0 {
			t.Fatalf("expected 0 unread after read advance, got %d, err=%v", unread, err)
		}

		maxID, err := db.MaxMessageID()
		if err != nil || maxID != m4.ID {
			t.Fatalf("expected MaxMessageID=%d, got %d, err=%v", m4.ID, maxID, err)
		}

		reads, err := db.ListMemberReads()
		if err != nil || len(reads) != 1 || reads[0].MemberID != bob.ID {
			t.Fatalf("unexpected member_reads: %+v, err=%v", reads, err)
		}
		if _, err := db.AdvanceReadMsgID("mem-missing", 1); !errors.Is(err, ErrMemberMissing) {
			t.Fatalf("expected ErrMemberMissing for unknown member cursor, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("messages and cursors: %v", err)
	}
}

func TestArtifactsCronsAndTickState(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{Name: "Delivery", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}

	err = store.WithInstance(sw.ID, func(db *InstanceDB) error {
		m, err := db.CreateMember(Member{Name: "Editor", Executor: "claude"})
		if err != nil {
			return err
		}

		// Artifacts: reject path traversal and verify reverse chronological ordering.
		for _, badPath := range []string{"", "../secret.txt", "/etc/passwd", "a/../../b"} {
			if _, err := db.CreateArtifact(Artifact{MemberName: m.Name, Path: badPath}); !errors.Is(err, ErrInvalid) {
				t.Fatalf("expected ErrInvalid for artifact path %q, got %v", badPath, err)
			}
		}

		a1, err := db.CreateArtifact(Artifact{
			TaskID:     "tsk-1",
			MemberID:   m.ID,
			MemberName: m.Name,
			Path:       "drafts/v1.md",
			Summary:    "First draft",
			SHA256:     "abc123",
			Bytes:      512,
			CreatedMS:  1000,
		})
		if err != nil {
			return err
		}
		a2, err := db.CreateArtifact(Artifact{
			TaskID:     "tsk-1",
			MemberID:   m.ID,
			MemberName: m.Name,
			Path:       "drafts/v2.md",
			Summary:    "Second draft",
			SHA256:     "def456",
			Bytes:      1024,
			CreatedMS:  2000,
		})
		if err != nil {
			return err
		}
		if _, err := db.CreateArtifact(Artifact{
			TaskID:     "tsk-2",
			MemberID:   m.ID,
			MemberName: m.Name,
			Path:       "assets/cover.png",
			CreatedMS:  3000,
		}); err != nil {
			return err
		}

		taskArts, err := db.ListArtifacts(ArtifactFilter{TaskID: "tsk-1", Limit: 10})
		if err != nil || len(taskArts) != 2 || taskArts[0].ID != a2.ID || taskArts[1].ID != a1.ID {
			t.Fatalf("expected artifacts ordered newest-first for tsk-1, got %+v, err=%v", taskArts, err)
		}
		gotArt, err := db.GetArtifact(a1.ID)
		if err != nil || gotArt.SHA256 != "abc123" {
			t.Fatalf("GetArtifact failed: %+v, err=%v", gotArt, err)
		}

		// Crons: periodic + one-shot due scan + record run + delete.
		if _, err := db.CreateCron(CronJob{
			TargetMemberID: "mem-missing",
			Schedule:       "0 9 * * *",
			Prompt:         "Daily",
			Enabled:        true,
		}); !errors.Is(err, ErrMemberMissing) {
			t.Fatalf("expected ErrMemberMissing for unknown cron target, got %v", err)
		}

		periodic, err := db.CreateCron(CronJob{
			Name:           "Daily standup",
			TargetMemberID: m.ID,
			Schedule:       "0 9 * * *",
			Timezone:       "Asia/Shanghai",
			Prompt:         "Post standup summary",
			Enabled:        true,
			NextRunMS:      5000,
		})
		if err != nil {
			return err
		}
		oneShot, err := db.CreateCron(CronJob{
			Name:           "Follow up",
			TargetMemberID: m.ID,
			RunAtMS:        3000,
			Prompt:         "Check replies",
			Enabled:        true,
		})
		if err != nil {
			return err
		}
		if oneShot.NextRunMS != 3000 {
			t.Fatalf("expected one-shot NextRunMS default to RunAtMS=3000, got %d", oneShot.NextRunMS)
		}

		dueAt4000, err := db.ListDueCrons(4000)
		if err != nil || len(dueAt4000) != 1 || dueAt4000[0].ID != oneShot.ID {
			t.Fatalf("expected only oneShot due at 4000, got %+v, err=%v", dueAt4000, err)
		}

		// Mark one-shot executed and disabled.
		updatedShot, err := db.RecordCronRun(oneShot.ID, 3005, 0, false)
		if err != nil || updatedShot.Enabled || updatedShot.LastRunMS != 3005 {
			t.Fatalf("RecordCronRun(oneShot) mismatch: %+v, err=%v", updatedShot, err)
		}
		dueAt6000, err := db.ListDueCrons(6000)
		if err != nil || len(dueAt6000) != 1 || dueAt6000[0].ID != periodic.ID {
			t.Fatalf("expected only periodic due at 6000, got %+v, err=%v", dueAt6000, err)
		}

		if err := db.DeleteCron(periodic.ID); err != nil {
			return err
		}
		if err := db.DeleteCron(periodic.ID); !errors.Is(err, ErrCronMissing) {
			t.Fatalf("expected ErrCronMissing on second delete, got %v", err)
		}

		// TickState read/write/upsert.
		zeroTick, err := db.GetTickState(m.ID)
		if err != nil || zeroTick.MemberID != m.ID || zeroTick.LastCursor != "" {
			t.Fatalf("expected zero TickState, got %+v, err=%v", zeroTick, err)
		}
		saved, err := db.SaveTickState(TickState{
			MemberID:      m.ID,
			LastCursor:    "m:2|t:abc|msg:10",
			RepeatedCount: 1,
			LastTickMS:    9000,
			ReviveCount:   2,
			NextReviveMS:  15000,
		})
		if err != nil {
			return err
		}
		loaded, err := db.GetTickState(m.ID)
		if err != nil || loaded != saved {
			t.Fatalf("TickState round-trip mismatch: got %+v, want %+v, err=%v", loaded, saved, err)
		}
		states, err := db.ListTickStates()
		if err != nil || len(states) != 1 || states[0] != saved {
			t.Fatalf("ListTickStates mismatch: %+v, err=%v", states, err)
		}
		if _, err := db.SaveTickState(TickState{MemberID: "mem-missing"}); !errors.Is(err, ErrMemberMissing) {
			t.Fatalf("expected ErrMemberMissing for unknown tick_state member, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("artifacts/crons/tick_state: %v", err)
	}
}

func TestConcurrentWALReadsAndWrites(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{Name: "Concurrent", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}

	const workers = 6
	const perWorker = 15
	var wg sync.WaitGroup
	errCh := make(chan error, workers*2)

	for w := 0; w < workers; w++ {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
					_, err := db.CreateMessage(Message{
						Kind:       MsgGroup,
						AuthorKind: AuthorHuman,
						AuthorName: "human",
						Body:       fmt.Sprintf("worker-%d-msg-%d", idx, i),
					})
					return err
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}(w)

		go func() {
			defer wg.Done()
			for i := 0; i < perWorker; i++ {
				err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
					_, err := db.ListGroupMessages(0, 0, 20)
					return err
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent WAL error: %v", err)
	}

	if err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
		msgs, err := db.ListGroupMessages(0, 0, 200)
		if err != nil {
			return err
		}
		if len(msgs) != workers*perWorker {
			t.Fatalf("expected %d messages, got %d", workers*perWorker, len(msgs))
		}
		return nil
	}); err != nil {
		t.Fatalf("verify concurrent writes: %v", err)
	}
}

func TestMemberReadsUpdatedMSOnlyOnAdvance(t *testing.T) {
	store, _ := openTestStore(t)
	now := time.UnixMilli(10000)
	store.now = func() time.Time { return now }

	sw, err := store.CreateSwarm(SwarmEntry{Name: "CursorClock", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}

	err = store.WithInstance(sw.ID, func(db *InstanceDB) error {
		m, err := db.CreateMember(Member{Name: "Reader", Executor: "claude"})
		if err != nil {
			return err
		}

		// Initial delivered advance records t=10000.
		r, err := db.AdvanceDeliveredMsgID(m.ID, 10)
		if err != nil || r.LastDeliveredMsgID != 10 || r.UpdatedMS != 10000 {
			t.Fatalf("initial delivered advance mismatch: %+v, err=%v", r, err)
		}

		// Equal and smaller IDs must NOT bump updated_ms.
		now = time.UnixMilli(20000)
		r, err = db.AdvanceDeliveredMsgID(m.ID, 10)
		if err != nil || r.LastDeliveredMsgID != 10 || r.UpdatedMS != 10000 {
			t.Fatalf("equal delivered cursor unexpectedly bumped updated_ms: %+v, err=%v", r, err)
		}
		now = time.UnixMilli(25000)
		r, err = db.AdvanceDeliveredMsgID(m.ID, 5)
		if err != nil || r.LastDeliveredMsgID != 10 || r.UpdatedMS != 10000 {
			t.Fatalf("smaller delivered cursor unexpectedly bumped updated_ms: %+v, err=%v", r, err)
		}

		// Strictly larger delivered ID advances cursor AND updates updated_ms.
		now = time.UnixMilli(30000)
		r, err = db.AdvanceDeliveredMsgID(m.ID, 15)
		if err != nil || r.LastDeliveredMsgID != 15 || r.UpdatedMS != 30000 {
			t.Fatalf("larger delivered cursor mismatch: %+v, err=%v", r, err)
		}

		// Read cursor advances from 0 -> 12 updates updated_ms to 40000.
		now = time.UnixMilli(40000)
		r, err = db.AdvanceReadMsgID(m.ID, 12)
		if err != nil || r.LastReadMsgID != 12 || r.UpdatedMS != 40000 {
			t.Fatalf("read advance mismatch: %+v, err=%v", r, err)
		}

		// Equal and smaller read IDs must NOT bump updated_ms.
		now = time.UnixMilli(50000)
		r, err = db.AdvanceReadMsgID(m.ID, 12)
		if err != nil || r.LastReadMsgID != 12 || r.UpdatedMS != 40000 {
			t.Fatalf("equal read cursor unexpectedly bumped updated_ms: %+v, err=%v", r, err)
		}
		now = time.UnixMilli(55000)
		r, err = db.AdvanceReadMsgID(m.ID, 3)
		if err != nil || r.LastReadMsgID != 12 || r.UpdatedMS != 40000 {
			t.Fatalf("smaller read cursor unexpectedly bumped updated_ms: %+v, err=%v", r, err)
		}

		// Strictly larger read ID updates updated_ms to 60000.
		now = time.UnixMilli(60000)
		r, err = db.AdvanceReadMsgID(m.ID, 20)
		if err != nil || r.LastReadMsgID != 20 || r.UpdatedMS != 60000 {
			t.Fatalf("larger read cursor mismatch: %+v, err=%v", r, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("cursor clock test: %v", err)
	}
}

func TestDeleteSwarmConcurrentWithInstanceNoZombieHandle(t *testing.T) {
	store, _ := openTestStore(t)

	for round := 0; round < 10; round++ {
		sw, err := store.CreateSwarm(SwarmEntry{
			Name:       fmt.Sprintf("DeleteRace-%d", round),
			ProjectDir: t.TempDir(),
		}, nil)
		if err != nil {
			t.Fatalf("round %d CreateSwarm: %v", round, err)
		}
		// Alternate between hot cache and cold cache to exercise both fast and slow open paths.
		if round%2 == 1 {
			if err := store.CloseInstance(sw.ID); err != nil {
				t.Fatalf("round %d CloseInstance: %v", round, err)
			}
		}

		start := make(chan struct{})
		const workers = 6
		var wg sync.WaitGroup
		errCh := make(chan error, workers*10+1)

		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				for i := 0; i < 8; i++ {
					callErr := store.WithInstance(sw.ID, func(db *InstanceDB) error {
						_, err := db.CreateMessage(Message{
							Kind:       MsgGroup,
							AuthorKind: AuthorHuman,
							AuthorName: "human",
							Body:       fmt.Sprintf("r%d-w%d-%d", round, idx, i),
						})
						return err
					})
					if callErr != nil && !errors.Is(callErr, ErrNotFound) {
						errCh <- fmt.Errorf("round %d worker %d unexpected error: %w", round, idx, callErr)
						return
					}
				}
			}(w)
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if delErr := store.DeleteSwarm(sw.ID); delErr != nil {
				errCh <- fmt.Errorf("round %d DeleteSwarm: %w", round, delErr)
			}
		}()

		close(start)
		wg.Wait()
		close(errCh)
		for e := range errCh {
			t.Fatal(e)
		}

		if store.HasOpenInstance(sw.ID) {
			t.Fatalf("round %d: zombie open instance left after DeleteSwarm", round)
		}
		dir, err := store.SwarmDir(sw.ID)
		if err != nil {
			t.Fatalf("round %d SwarmDir: %v", round, err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatalf("round %d: swarm directory %s still exists after DeleteSwarm (err=%v)", round, dir, err)
		}
		if err := store.WithInstance(sw.ID, func(db *InstanceDB) error { return nil }); !errors.Is(err, ErrNotFound) {
			t.Fatalf("round %d: expected ErrNotFound after delete, got %v", round, err)
		}
		if store.HasOpenInstance(sw.ID) {
			t.Fatalf("round %d: WithInstance after delete leaked cached handle", round)
		}
	}
}

func TestArchiveSwarmConcurrentWithInstanceBlocksReopen(t *testing.T) {
	store, _ := openTestStore(t)

	for round := 0; round < 8; round++ {
		sw, err := store.CreateSwarm(SwarmEntry{
			Name:       fmt.Sprintf("ArchiveRace-%d", round),
			ProjectDir: t.TempDir(),
		}, nil)
		if err != nil {
			t.Fatalf("round %d CreateSwarm: %v", round, err)
		}
		if round%2 == 1 {
			if err := store.CloseInstance(sw.ID); err != nil {
				t.Fatalf("round %d CloseInstance: %v", round, err)
			}
		}

		start := make(chan struct{})
		const workers = 6
		var wg sync.WaitGroup
		errCh := make(chan error, workers*10+1)

		for w := 0; w < workers; w++ {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				<-start
				for i := 0; i < 8; i++ {
					callErr := store.WithInstance(sw.ID, func(db *InstanceDB) error {
						_, err := db.CreateMessage(Message{
							Kind:       MsgGroup,
							AuthorKind: AuthorHuman,
							AuthorName: "human",
							Body:       fmt.Sprintf("arch-r%d-w%d-%d", round, idx, i),
						})
						return err
					})
					if callErr != nil && !errors.Is(callErr, ErrInvalid) {
						errCh <- fmt.Errorf("round %d worker %d unexpected error: %w", round, idx, callErr)
						return
					}
				}
			}(w)
		}

		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			archived := true
			if _, updErr := store.UpdateSwarm(sw.ID, SwarmPatch{Archived: &archived}); updErr != nil {
				errCh <- fmt.Errorf("round %d UpdateSwarm(archived=true): %w", round, updErr)
			}
		}()

		close(start)
		wg.Wait()
		close(errCh)
		for e := range errCh {
			t.Fatal(e)
		}

		if store.HasOpenInstance(sw.ID) {
			t.Fatalf("round %d: zombie open instance left after archive", round)
		}
		if err := store.WithInstance(sw.ID, func(db *InstanceDB) error { return nil }); !errors.Is(err, ErrInvalid) {
			t.Fatalf("round %d: expected ErrInvalid for archived swarm, got %v", round, err)
		}
		if store.HasOpenInstance(sw.ID) {
			t.Fatalf("round %d: archived swarm reopened handle", round)
		}

		// Unarchiving must allow reopening cleanly.
		unarchived := false
		if _, err := store.UpdateSwarm(sw.ID, SwarmPatch{Archived: &unarchived}); err != nil {
			t.Fatalf("round %d unarchive: %v", round, err)
		}
		if err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
			_, err := db.ListGroupMessages(0, 0, 5)
			return err
		}); err != nil {
			t.Fatalf("round %d WithInstance after unarchive: %v", round, err)
		}
	}
}

func TestConcurrentUpdateMemberTaskVersionsAndReadCursors(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{Name: "VersionRace", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}

	var memberID, taskID string
	if err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
		m, err := db.CreateMember(Member{Name: "Worker", Executor: "claude", Mission: "v1"})
		if err != nil {
			return err
		}
		memberID = m.ID
		tsk, err := db.CreateTask(Task{Title: "Concurrent task", AssigneeMemberID: m.ID})
		if err != nil {
			return err
		}
		taskID = tsk.ID
		return nil
	}); err != nil {
		t.Fatalf("seed: %v", err)
	}

	const workers = 6
	const iters = 10
	const total = workers * iters

	var wg sync.WaitGroup
	errCh := make(chan error, workers*4)

	for w := 0; w < workers; w++ {
		wg.Add(4)
		// 1. Concurrent UpdateMemberMission: every call changes mission text uniquely.
		go func(idx int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
					_, err := db.UpdateMemberMission(memberID, fmt.Sprintf("mission-%d-%d", idx, i))
					return err
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}(w)

		// 2. Concurrent UpdateTask: every call increments task version.
		go func(idx int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
					desc := fmt.Sprintf("desc-%d-%d", idx, i)
					_, err := db.UpdateTask(taskID, TaskPatch{Description: &desc})
					return err
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}(w)

		// 3. Concurrent AdvanceDeliveredMsgID with out-of-order IDs 1..total.
		go func(idx int) {
			defer wg.Done()
			for i := iters - 1; i >= 0; i-- {
				msgID := int64(idx*iters + i + 1)
				err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
					r, err := db.AdvanceDeliveredMsgID(memberID, msgID)
					if err != nil {
						return err
					}
					if r.LastDeliveredMsgID < msgID {
						return fmt.Errorf("delivered cursor %d < written %d", r.LastDeliveredMsgID, msgID)
					}
					return nil
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}(w)

		// 4. Concurrent AdvanceReadMsgID with out-of-order IDs 1..total.
		go func(idx int) {
			defer wg.Done()
			for i := iters - 1; i >= 0; i-- {
				msgID := int64(idx*iters + i + 1)
				err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
					r, err := db.AdvanceReadMsgID(memberID, msgID)
					if err != nil {
						return err
					}
					if r.LastReadMsgID < msgID {
						return fmt.Errorf("read cursor %d < written %d", r.LastReadMsgID, msgID)
					}
					return nil
				})
				if err != nil {
					errCh <- err
					return
				}
			}
		}(w)
	}

	wg.Wait()
	close(errCh)
	for err := range errCh {
		t.Fatalf("concurrent update error: %v", err)
	}

	if err := store.WithInstance(sw.ID, func(db *InstanceDB) error {
		m, err := db.GetMember(memberID)
		if err != nil {
			return err
		}
		if m.MissionVersion != 1+total {
			t.Fatalf("expected MissionVersion=%d, got %d", 1+total, m.MissionVersion)
		}
		tsk, err := db.GetTask(taskID)
		if err != nil {
			return err
		}
		if tsk.Version != 1+total {
			t.Fatalf("expected Task.Version=%d, got %d", 1+total, tsk.Version)
		}
		r, err := db.GetMemberRead(memberID)
		if err != nil {
			return err
		}
		if r.LastDeliveredMsgID != total || r.LastReadMsgID != total {
			t.Fatalf("expected delivered/read cursors=%d, got %+v", total, r)
		}
		return nil
	}); err != nil {
		t.Fatalf("verify concurrent versions and cursors: %v", err)
	}
}

func TestLegacyV1SchemaSafeIdempotentMigration(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{
		ID:         "sw-legacyv1",
		Name:       "Legacy V1 Swarm",
		ProjectDir: t.TempDir(),
	}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	if err := store.CloseInstance(sw.ID); err != nil {
		t.Fatalf("CloseInstance: %v", err)
	}

	dbPath, err := store.SwarmDBPath(sw.ID)
	if err != nil {
		t.Fatalf("SwarmDBPath: %v", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(dbPath + suffix)
	}

	// Manually build a legacy v1 swarm.db WITHOUT author_executor/author_model or pending_* columns.
	rawDB, err := sql.Open("sqlite", filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatalf("open raw sqlite: %v", err)
	}
	legacyDDL := `
	CREATE TABLE schema_meta (
	  version INTEGER PRIMARY KEY,
	  name TEXT NOT NULL,
	  applied_at TEXT NOT NULL
	);
	INSERT INTO schema_meta(version, name, applied_at) VALUES(1, 'swarm instance v1', '2026-12-01T00:00:00Z');
	CREATE TABLE members (
	  id TEXT PRIMARY KEY,
	  name TEXT NOT NULL UNIQUE,
	  role TEXT NOT NULL DEFAULT 'member',
	  mission TEXT NOT NULL DEFAULT '',
	  mission_version INTEGER NOT NULL DEFAULT 1,
	  executor TEXT NOT NULL,
	  model TEXT NOT NULL DEFAULT '',
	  session_id TEXT NOT NULL DEFAULT '',
	  paused INTEGER NOT NULL DEFAULT 0,
	  retired INTEGER NOT NULL DEFAULT 0,
	  last_error TEXT NOT NULL DEFAULT '',
	  created_ms INTEGER NOT NULL,
	  updated_ms INTEGER NOT NULL
	);
	CREATE TABLE tasks (
	  id TEXT PRIMARY KEY,
	  title TEXT NOT NULL,
	  description TEXT NOT NULL DEFAULT '',
	  assignee_member_id TEXT REFERENCES members(id),
	  status TEXT NOT NULL DEFAULT 'todo',
	  need_human INTEGER NOT NULL DEFAULT 0,
	  version INTEGER NOT NULL DEFAULT 1,
	  created_by TEXT NOT NULL DEFAULT 'human',
	  created_ms INTEGER NOT NULL,
	  updated_ms INTEGER NOT NULL
	);
	CREATE TABLE messages (
	  id INTEGER PRIMARY KEY AUTOINCREMENT,
	  kind TEXT NOT NULL,
	  author_kind TEXT NOT NULL,
	  author_member_id TEXT NOT NULL DEFAULT '',
	  author_name TEXT NOT NULL,
	  recipient_member_id TEXT NOT NULL DEFAULT '',
	  body TEXT NOT NULL,
	  mentions_json TEXT NOT NULL DEFAULT '[]',
	  hop_count INTEGER NOT NULL DEFAULT 0,
	  created_ms INTEGER NOT NULL
	);
	CREATE TABLE member_reads (
	  member_id TEXT PRIMARY KEY REFERENCES members(id),
	  last_delivered_msg_id INTEGER NOT NULL DEFAULT 0,
	  last_read_msg_id INTEGER NOT NULL DEFAULT 0,
	  updated_ms INTEGER NOT NULL
	);
	CREATE TABLE artifacts (
	  id TEXT PRIMARY KEY,
	  task_id TEXT NOT NULL DEFAULT '',
	  member_id TEXT NOT NULL DEFAULT '',
	  member_name TEXT NOT NULL,
	  path TEXT NOT NULL,
	  summary TEXT NOT NULL DEFAULT '',
	  sha256 TEXT NOT NULL DEFAULT '',
	  bytes INTEGER NOT NULL DEFAULT 0,
	  created_ms INTEGER NOT NULL
	);
	CREATE TABLE crons (
	  id TEXT PRIMARY KEY,
	  name TEXT NOT NULL DEFAULT '',
	  target_member_id TEXT NOT NULL REFERENCES members(id),
	  schedule TEXT NOT NULL DEFAULT '',
	  timezone TEXT NOT NULL DEFAULT '',
	  run_at_ms INTEGER NOT NULL DEFAULT 0,
	  prompt TEXT NOT NULL,
	  enabled INTEGER NOT NULL DEFAULT 1,
	  last_run_ms INTEGER NOT NULL DEFAULT 0,
	  next_run_ms INTEGER NOT NULL DEFAULT 0,
	  created_by TEXT NOT NULL DEFAULT 'human',
	  created_ms INTEGER NOT NULL
	);
	CREATE TABLE tick_state (
	  member_id TEXT PRIMARY KEY REFERENCES members(id),
	  last_cursor TEXT NOT NULL DEFAULT '',
	  repeated_count INTEGER NOT NULL DEFAULT 0,
	  last_tick_ms INTEGER NOT NULL DEFAULT 0,
	  revive_count INTEGER NOT NULL DEFAULT 0,
	  next_revive_ms INTEGER NOT NULL DEFAULT 0
	);
	INSERT INTO members(id, name, role, mission, mission_version, executor, model, created_ms, updated_ms)
	VALUES('mem-old', 'OldMain', 'main', 'Legacy duty', 1, 'claude', 'claude-sonnet-4', 1000, 1000);
	INSERT INTO messages(kind, author_kind, author_member_id, author_name, body, created_ms)
	VALUES('group', 'member', 'mem-old', 'OldMain', 'legacy message without snapshot', 1001);
	`
	if _, err := rawDB.Exec(legacyDDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed legacy v1 db: %v", err)
	}
	_ = rawDB.Close()

	// Reopening via Store.WithInstance triggers idempotent v2 migration.
	err = store.WithInstance(sw.ID, func(db *InstanceDB) error {
		// Calling EnsureInstanceSchema again must be a safe idempotent no-op.
		if err := EnsureInstanceSchema(db.db); err != nil {
			return fmt.Errorf("second EnsureInstanceSchema: %w", err)
		}

		m, err := db.GetMember("mem-old")
		if err != nil {
			return err
		}
		if m.PendingExecutor != "" || m.PendingModel != "" || m.PendingSwitchMode != "" {
			t.Fatalf("expected empty pending fields on legacy member, got %+v", m)
		}

		msgs, err := db.ListGroupMessages(0, 0, 10)
		if err != nil || len(msgs) != 1 {
			t.Fatalf("expected 1 legacy message, got %+v err=%v", msgs, err)
		}
		if msgs[0].AuthorExecutor != "" || msgs[0].AuthorModel != "" {
			t.Fatalf("expected empty snapshot on legacy message, got %+v", msgs[0])
		}

		// New writes with snapshots & pending switch persist cleanly after migration.
		pExec, pModel, pMode := "codex", "gpt-5.4", string(SwitchModeAfterTurn)
		updM, err := db.UpdateMember("mem-old", MemberPatch{
			PendingExecutor:   &pExec,
			PendingModel:      &pModel,
			PendingSwitchMode: &pMode,
		})
		if err != nil {
			return err
		}
		if updM.PendingExecutor != "codex" || updM.PendingModel != "gpt-5.4" || updM.PendingSwitchMode != "after_turn" {
			t.Fatalf("pending switch fields not persisted: %+v", updM)
		}

		snapMsg, err := db.CreateMessage(Message{
			Kind:           MsgGroup,
			AuthorKind:     AuthorMember,
			AuthorMemberID: "mem-old",
			AuthorName:     "OldMain",
			AuthorExecutor: "claude",
			AuthorModel:    "claude-sonnet-4",
			Body:           "post-migration snapshot message",
		})
		if err != nil {
			return err
		}
		reloaded, err := db.GetMessage(snapMsg.ID)
		if err != nil {
			return err
		}
		if reloaded.AuthorExecutor != "claude" || reloaded.AuthorModel != "claude-sonnet-4" {
			t.Fatalf("snapshot fields not persisted: %+v", reloaded)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithInstance after v1 migration: %v", err)
	}
}

func TestUpdateCronPersistence(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{Name: "CronUpdate", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	err = store.WithInstance(sw.ID, func(db *InstanceDB) error {
		m, err := db.CreateMember(Member{Name: "Main", Role: RoleMain, Executor: "claude"})
		if err != nil {
			return err
		}
		job, err := db.CreateCron(CronJob{
			Name:           "Daily",
			TargetMemberID: m.ID,
			Schedule:       "0 9 * * *",
			Prompt:         "Check status",
			Enabled:        true,
			NextRunMS:      5000,
		})
		if err != nil {
			return err
		}

		disabled := false
		newName := "Weekly"
		newSched := "0 10 * * 1"
		newTZ := "Asia/Shanghai"
		newPrompt := "Weekly review"
		newNext := int64(9000)
		updated, err := db.UpdateCron(job.ID, CronPatch{
			Enabled:   &disabled,
			Name:      &newName,
			Schedule:  &newSched,
			Timezone:  &newTZ,
			Prompt:    &newPrompt,
			NextRunMS: &newNext,
		})
		if err != nil {
			return err
		}
		if updated.Enabled || updated.Name != newName || updated.Schedule != newSched ||
			updated.Timezone != newTZ || updated.Prompt != newPrompt || updated.NextRunMS != newNext {
			t.Fatalf("unexpected updated cron: %+v", updated)
		}

		emptyPrompt := "   "
		if _, err := db.UpdateCron(job.ID, CronPatch{Prompt: &emptyPrompt}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for empty prompt, got %v", err)
		}
		if _, err := db.UpdateCron("crn-missing", CronPatch{Enabled: &disabled}); !errors.Is(err, ErrCronMissing) {
			t.Fatalf("expected ErrCronMissing, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateCron test: %v", err)
	}
}

func TestSchemaMigrationV2ToV3CronDeliveryModeIdempotent(t *testing.T) {
	store, _ := openTestStore(t)
	sw, err := store.CreateSwarm(SwarmEntry{Name: "LegacyV2", ProjectDir: t.TempDir()}, nil)
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	if err := store.CloseInstance(sw.ID); err != nil {
		t.Fatalf("CloseInstance: %v", err)
	}
	dbPath, err := store.SwarmDBPath(sw.ID)
	if err != nil {
		t.Fatalf("SwarmDBPath: %v", err)
	}
	for _, suffix := range []string{"", "-wal", "-shm"} {
		_ = os.Remove(dbPath + suffix)
	}

	rawDB, err := sql.Open("sqlite", filepath.ToSlash(dbPath))
	if err != nil {
		t.Fatalf("open raw legacy v2 db: %v", err)
	}
	legacyV2DDL := `
	CREATE TABLE schema_meta (version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL);
	INSERT INTO schema_meta VALUES (1, 'swarm instance v1', '2026-01-01T00:00:00Z');
	INSERT INTO schema_meta VALUES (2, 'swarm instance v2', '2026-01-02T00:00:00Z');
	CREATE TABLE members (
	  id TEXT PRIMARY KEY,
	  name TEXT NOT NULL UNIQUE,
	  role TEXT NOT NULL DEFAULT 'member' CHECK(role IN ('main','member')),
	  mission TEXT NOT NULL DEFAULT '',
	  mission_version INTEGER NOT NULL DEFAULT 1,
	  executor TEXT NOT NULL,
	  model TEXT NOT NULL DEFAULT '',
	  session_id TEXT NOT NULL DEFAULT '',
	  paused INTEGER NOT NULL DEFAULT 0,
	  retired INTEGER NOT NULL DEFAULT 0,
	  last_error TEXT NOT NULL DEFAULT '',
	  pending_executor TEXT NOT NULL DEFAULT '',
	  pending_model TEXT NOT NULL DEFAULT '',
	  pending_switch_mode TEXT NOT NULL DEFAULT '',
	  created_ms INTEGER NOT NULL,
	  updated_ms INTEGER NOT NULL
	);
	CREATE TABLE tasks (
	  id TEXT PRIMARY KEY,
	  title TEXT NOT NULL,
	  description TEXT NOT NULL DEFAULT '',
	  assignee_member_id TEXT REFERENCES members(id),
	  status TEXT NOT NULL DEFAULT 'todo' CHECK(status IN ('todo','doing','done','blocked')),
	  need_human INTEGER NOT NULL DEFAULT 0,
	  version INTEGER NOT NULL DEFAULT 1,
	  created_by TEXT NOT NULL DEFAULT 'human',
	  created_ms INTEGER NOT NULL,
	  updated_ms INTEGER NOT NULL
	);
	CREATE TABLE messages (
	  id INTEGER PRIMARY KEY AUTOINCREMENT,
	  kind TEXT NOT NULL CHECK(kind IN ('group','direct','system','tick','cron')),
	  author_kind TEXT NOT NULL CHECK(author_kind IN ('human','member','system')),
	  author_member_id TEXT NOT NULL DEFAULT '',
	  author_name TEXT NOT NULL,
	  author_executor TEXT NOT NULL DEFAULT '',
	  author_model TEXT NOT NULL DEFAULT '',
	  recipient_member_id TEXT NOT NULL DEFAULT '',
	  body TEXT NOT NULL,
	  mentions_json TEXT NOT NULL DEFAULT '[]',
	  hop_count INTEGER NOT NULL DEFAULT 0,
	  created_ms INTEGER NOT NULL
	);
	CREATE TABLE member_reads (
	  member_id TEXT PRIMARY KEY REFERENCES members(id),
	  last_delivered_msg_id INTEGER NOT NULL DEFAULT 0,
	  last_read_msg_id INTEGER NOT NULL DEFAULT 0,
	  updated_ms INTEGER NOT NULL
	);
	CREATE TABLE artifacts (
	  id TEXT PRIMARY KEY,
	  task_id TEXT NOT NULL DEFAULT '',
	  member_id TEXT NOT NULL DEFAULT '',
	  member_name TEXT NOT NULL,
	  path TEXT NOT NULL,
	  summary TEXT NOT NULL DEFAULT '',
	  sha256 TEXT NOT NULL DEFAULT '',
	  bytes INTEGER NOT NULL DEFAULT 0,
	  created_ms INTEGER NOT NULL
	);
	CREATE TABLE crons (
	  id TEXT PRIMARY KEY,
	  name TEXT NOT NULL DEFAULT '',
	  target_member_id TEXT NOT NULL REFERENCES members(id),
	  schedule TEXT NOT NULL DEFAULT '',
	  timezone TEXT NOT NULL DEFAULT '',
	  run_at_ms INTEGER NOT NULL DEFAULT 0,
	  prompt TEXT NOT NULL,
	  enabled INTEGER NOT NULL DEFAULT 1,
	  last_run_ms INTEGER NOT NULL DEFAULT 0,
	  next_run_ms INTEGER NOT NULL DEFAULT 0,
	  created_by TEXT NOT NULL DEFAULT 'human',
	  created_ms INTEGER NOT NULL
	);
	CREATE TABLE tick_state (
	  member_id TEXT PRIMARY KEY REFERENCES members(id),
	  last_cursor TEXT NOT NULL DEFAULT '',
	  repeated_count INTEGER NOT NULL DEFAULT 0,
	  last_tick_ms INTEGER NOT NULL DEFAULT 0,
	  revive_count INTEGER NOT NULL DEFAULT 0,
	  next_revive_ms INTEGER NOT NULL DEFAULT 0
	);
	INSERT INTO members(id, name, role, mission, mission_version, executor, model, created_ms, updated_ms)
	VALUES('mem-a', 'Alpha', 'main', 'Primary', 1, 'claude', 'claude-sonnet-4', 1000, 1000);
	INSERT INTO members(id, name, role, mission, mission_version, executor, model, created_ms, updated_ms)
	VALUES('mem-b', 'Beta', 'member', 'Secondary', 1, 'codex', 'gpt-5.4', 1000, 1000);
	INSERT INTO crons(id, name, target_member_id, schedule, timezone, run_at_ms, prompt, enabled, last_run_ms, next_run_ms, created_by, created_ms)
	VALUES('crn-legacy', 'Legacy Cron', 'mem-a', '0 9 * * *', 'UTC', 0, 'Morning check', 1, 0, 5000, 'human', 1002);
	`
	if _, err := rawDB.Exec(legacyV2DDL); err != nil {
		_ = rawDB.Close()
		t.Fatalf("seed legacy v2 db: %v", err)
	}
	_ = rawDB.Close()

	err = store.WithInstance(sw.ID, func(db *InstanceDB) error {
		// Re-running EnsureInstanceSchema must remain idempotent.
		if err := EnsureInstanceSchema(db.db); err != nil {
			return fmt.Errorf("repeat EnsureInstanceSchema: %w", err)
		}

		legacy, err := db.GetCron("crn-legacy")
		if err != nil {
			return err
		}
		if legacy.DeliveryMode != CronDeliveryDirect {
			t.Fatalf("expected migrated deliveryMode=%q, got %+v", CronDeliveryDirect, legacy)
		}

		groupMode := CronDeliveryGroup
		targetB := "mem-b"
		updated, err := db.UpdateCron("crn-legacy", CronPatch{
			TargetMemberID: &targetB,
			DeliveryMode:   &groupMode,
		})
		if err != nil {
			return err
		}
		if updated.TargetMemberID != targetB || updated.DeliveryMode != CronDeliveryGroup {
			t.Fatalf("unexpected updated migrated cron: %+v", updated)
		}

		badMode := "broadcast"
		if _, err := db.UpdateCron("crn-legacy", CronPatch{DeliveryMode: &badMode}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for bad deliveryMode, got %v", err)
		}
		missingTarget := "mem-missing"
		if _, err := db.UpdateCron("crn-legacy", CronPatch{TargetMemberID: &missingTarget}); !errors.Is(err, ErrMemberMissing) {
			t.Fatalf("expected ErrMemberMissing for unknown targetMemberId, got %v", err)
		}
		if _, err := db.RetireMember("mem-a"); err != nil {
			return err
		}
		retiredTarget := "mem-a"
		if _, err := db.UpdateCron("crn-legacy", CronPatch{TargetMemberID: &retiredTarget}); !errors.Is(err, ErrInvalid) {
			t.Fatalf("expected ErrInvalid for retired targetMemberId inside applyCronPatchTx, got %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WithInstance after v2->v3 migration: %v", err)
	}
}
