package swarm

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func createLegacyRuntimeDB(t *testing.T, projectDir string) (string, string) {
	t.Helper()
	legacyPath := filepath.Join(t.TempDir(), "runtime.db")
	db, err := sql.Open("sqlite", legacyPath)
	if err != nil {
		t.Fatalf("open legacy sqlite: %v", err)
	}
	defer db.Close()

	schema := `
CREATE TABLE swarm_groups(
  id TEXT PRIMARY KEY,
  owner_id TEXT NOT NULL,
  name TEXT NOT NULL,
  conversation_id TEXT NOT NULL,
  goal TEXT NOT NULL,
  target_json TEXT NOT NULL,
  revision INTEGER NOT NULL DEFAULT 1,
  paused INTEGER NOT NULL DEFAULT 0,
  archived INTEGER NOT NULL DEFAULT 0,
  created_ms INTEGER NOT NULL,
  updated_ms INTEGER NOT NULL,
  scope_kind TEXT,
  scope_id TEXT
);

CREATE TABLE swarm_members(
  id TEXT PRIMARY KEY,
  swarm_id TEXT NOT NULL,
  name TEXT NOT NULL,
  executor TEXT NOT NULL,
  model TEXT,
  duty TEXT NOT NULL,
  current_work_id TEXT,
  created_ms INTEGER NOT NULL,
  legacy INTEGER NOT NULL DEFAULT 0,
  retired_ms INTEGER
);

CREATE TABLE tasks(
  id TEXT PRIMARY KEY,
  state TEXT NOT NULL,
  created_ms INTEGER NOT NULL,
  updated_ms INTEGER NOT NULL
);

CREATE TABLE swarm_work_items(
  id TEXT PRIMARY KEY,
  swarm_id TEXT NOT NULL,
  member_name TEXT NOT NULL,
  executor TEXT NOT NULL,
  title TEXT NOT NULL,
  goal TEXT NOT NULL,
  acceptance TEXT NOT NULL,
  task_id TEXT,
  dispatch_error TEXT
);

CREATE TABLE swarm_member_work(
  member_id TEXT NOT NULL,
  work_id TEXT PRIMARY KEY
);

CREATE TABLE swarm_posts(
  id INTEGER PRIMARY KEY AUTOINCREMENT,
  swarm_id TEXT NOT NULL,
  author TEXT NOT NULL,
  text TEXT NOT NULL,
  task_id TEXT,
  created_ms INTEGER NOT NULL,
  private_member_id TEXT
);

CREATE TABLE swarm_post_routes(
  post_id INTEGER PRIMARY KEY,
  swarm_id TEXT NOT NULL,
  author_kind TEXT NOT NULL,
  author_member_id TEXT,
  kind TEXT NOT NULL,
  recipient_member_id TEXT
);
`
	if _, err := db.Exec(schema); err != nil {
		t.Fatalf("create legacy schema: %v", err)
	}

	legacySwarmID := "sw-63020cb635af47eeb76d1025a865aa56"
	targetJSON := fmt.Sprintf(`{"kind":"project","projectId":"proj-growth","directory":%q}`, projectDir)
	if _, err := db.Exec(
		`INSERT INTO swarm_groups(id, owner_id, name, conversation_id, goal, target_json, paused, archived, created_ms, updated_ms, scope_kind, scope_id)
		 VALUES(?, 'owner-1', 'Growth Team', 'conv-1', 'Grow adoption', ?, 0, 0, 1000, 2000, 'project', 'proj-growth')`,
		legacySwarmID, targetJSON,
	); err != nil {
		t.Fatalf("insert legacy swarm: %v", err)
	}

	// Active members (should be migrated preserving exact member_id and importing duty -> mission).
	members := []struct {
		id, name, executor, model, duty string
		createdMS                       int64
		legacy                          int
		retiredMS                       any
	}{
		{"mem-keep-main-01", "Main", "native", "claude-opus", "Lead the growth team", 1001, 0, nil},
		{"mem-keep-soc-02", "SocialOps", "mcode", "minimax-m2", "Operate daily social posts", 1002, 0, nil},
		{"mem-keep-data-03", "DataAnalyst", "codex", "gpt-5", "Track funnel metrics weekly", 1003, 0, nil},
		// Should be excluded: retired member.
		{"mem-retired-04", "OldMember", "claude", "", "Deprecated duty", 1004, 0, 5000},
		// Should be excluded: legacy=1 member.
		{"mem-legacy-05", "LegacyStub", "claude", "", "Legacy row", 1005, 1, nil},
	}
	for _, m := range members {
		if _, err := db.Exec(
			`INSERT INTO swarm_members(id, swarm_id, name, executor, model, duty, created_ms, legacy, retired_ms)
			 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			m.id, legacySwarmID, m.name, m.executor, m.model, m.duty, m.createdMS, m.legacy, m.retiredMS,
		); err != nil {
			t.Fatalf("insert legacy member %s: %v", m.id, err)
		}
	}

	// Legacy tasks and work items: 3 active + 3 inactive (succeeded, cancelled, retired member).
	legacyTasks := []struct {
		id, state string
		created   int64
	}{
		{"rt-task-running", "running", 3001},
		{"rt-task-waiting", "waiting_user", 3002},
		{"rt-task-done", "succeeded", 3003},
		{"rt-task-cancel", "cancelled", 3004},
		{"rt-task-retired", "running", 3005},
	}
	for _, lt := range legacyTasks {
		if _, err := db.Exec(`INSERT INTO tasks(id, state, created_ms, updated_ms) VALUES(?, ?, ?, ?)`, lt.id, lt.state, lt.created, lt.created+10); err != nil {
			t.Fatalf("insert legacy task: %v", err)
		}
	}

	workItems := []struct {
		id, memberID, memberName, title, goal, acceptance string
		taskID, dispatchErr                               any
	}{
		{"work-active-1", "mem-keep-soc-02", "SocialOps", "Draft launch thread", "Write 5-part post", "Reviewed by Main", "rt-task-running", nil},
		{"work-active-2", "mem-keep-data-03", "DataAnalyst", "Audit retention", "Compare cohort D7", "", "rt-task-waiting", nil},
		{"work-active-3", "mem-keep-main-01", "Main", "Queued sprint plan", "Prepare next sprint", "", nil, nil},
		{"work-done-4", "mem-keep-soc-02", "SocialOps", "Completed work", "Already shipped", "", "rt-task-done", nil},
		{"work-cancel-5", "mem-keep-data-03", "DataAnalyst", "Cancelled work", "Dropped", "", "rt-task-cancel", nil},
		{"work-retired-6", "mem-retired-04", "OldMember", "Retired member work", "Should skip", "", "rt-task-retired", nil},
	}
	for _, w := range workItems {
		if _, err := db.Exec(
			`INSERT INTO swarm_work_items(id, swarm_id, member_name, executor, title, goal, acceptance, task_id, dispatch_error)
			 VALUES(?, ?, ?, 'claude', ?, ?, ?, ?, ?)`,
			w.id, legacySwarmID, w.memberName, w.title, w.goal, w.acceptance, w.taskID, w.dispatchErr,
		); err != nil {
			t.Fatalf("insert legacy work item %s: %v", w.id, err)
		}
		if _, err := db.Exec(`INSERT INTO swarm_member_work(member_id, work_id) VALUES(?, ?)`, w.memberID, w.id); err != nil {
			t.Fatalf("insert legacy member_work: %v", err)
		}
	}

	// Insert 225 legacy posts inside one transaction to verify only the latest 200 are imported.
	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("begin legacy post tx: %v", err)
	}
	for i := 1; i <= 225; i++ {
		author := "human"
		authorKind := "human"
		var authorMemberID any = nil
		var recipientMemberID any = nil
		var privateMemberID any = nil
		if i%3 == 0 {
			author = "SocialOps"
			authorKind = "member"
			authorMemberID = "mem-keep-soc-02"
		}
		if i == 224 {
			recipientMemberID = "mem-keep-data-03"
			privateMemberID = "mem-keep-data-03"
		}
		res, err := tx.Exec(
			`INSERT INTO swarm_posts(swarm_id, author, text, created_ms, private_member_id)
			 VALUES(?, ?, ?, ?, ?)`,
			legacySwarmID, author, fmt.Sprintf("legacy message #%d", i), int64(10000+i), privateMemberID,
		)
		if err != nil {
			t.Fatalf("insert legacy post %d: %v", i, err)
		}
		postID, _ := res.LastInsertId()
		if _, err := tx.Exec(
			`INSERT INTO swarm_post_routes(post_id, swarm_id, author_kind, author_member_id, kind, recipient_member_id)
			 VALUES(?, ?, ?, ?, 'progress', ?)`,
			postID, legacySwarmID, authorKind, authorMemberID, recipientMemberID,
		); err != nil {
			t.Fatalf("insert legacy post route %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit legacy post tx: %v", err)
	}

	return legacyPath, legacySwarmID
}

func fileSHA256(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestMigrateLegacySwarmIdempotentAndPreservesMemberIDs(t *testing.T) {
	store, _ := openTestStore(t)
	projectDir := t.TempDir()
	legacyPath, legacySwarmID := createLegacyRuntimeDB(t, projectDir)

	beforeHash := fileSHA256(t, legacyPath)

	// First migration pass.
	res1, err := store.MigrateLegacySwarm(LegacyMigrateOptions{
		LegacyDBPath:  legacyPath,
		LegacySwarmID: legacySwarmID,
	})
	if err != nil {
		t.Fatalf("MigrateLegacySwarm (1st): %v", err)
	}
	if res1.AlreadyExisted {
		t.Fatalf("expected AlreadyExisted=false on first run")
	}
	if res1.Swarm.ID != legacySwarmID || res1.Swarm.Name != "Growth Team" || res1.Swarm.ProjectID != "proj-growth" || res1.Swarm.ProjectDir != projectDir {
		t.Fatalf("unexpected migrated swarm entry: %+v", res1.Swarm)
	}
	if res1.MembersImported != 3 || res1.MembersSkipped != 0 {
		t.Fatalf("expected 3 members imported, 0 skipped; got %+v", res1)
	}
	if res1.MessagesImported != 200 || res1.MessagesSkipped != 0 {
		t.Fatalf("expected 200 messages imported, 0 skipped; got %+v", res1)
	}
	if res1.TasksImported != 3 || res1.TasksSkipped != 0 {
		t.Fatalf("expected 3 active tasks imported, 0 skipped; got %+v", res1)
	}

	// Verify old runtime.db was opened strictly read-only and never modified.
	if afterHash := fileSHA256(t, legacyPath); afterHash != beforeHash {
		t.Fatalf("legacy runtime.db was modified during migration")
	}

	// Verify migrated contents in isolated swarm.db.
	err = store.WithInstance(legacySwarmID, func(db *InstanceDB) error {
		members, err := db.ListMembers(true)
		if err != nil {
			return err
		}
		if len(members) != 3 {
			t.Fatalf("expected 3 migrated members, got %d: %+v", len(members), members)
		}
		// Original member_id preserved and duty imported into mission.
		mainMember, err := db.GetMember("mem-keep-main-01")
		if err != nil {
			return err
		}
		if mainMember.Role != RoleMain || mainMember.Mission != "Lead the growth team" || mainMember.Executor != "native" {
			t.Fatalf("unexpected Main member: %+v", mainMember)
		}
		socMember, err := db.GetMember("mem-keep-soc-02")
		if err != nil {
			return err
		}
		if socMember.Role != RoleMember || socMember.Mission != "Operate daily social posts" || socMember.Executor != "mcode" || socMember.Model != "minimax-m2" {
			t.Fatalf("unexpected SocialOps member: %+v", socMember)
		}
		if _, err := db.GetMember("mem-retired-04"); !errors.Is(err, ErrMemberMissing) {
			t.Fatalf("expected retired member excluded, got err=%v", err)
		}
		if _, err := db.GetMember("mem-legacy-05"); !errors.Is(err, ErrMemberMissing) {
			t.Fatalf("expected legacy=1 member excluded, got err=%v", err)
		}

		// Messages: latest 200 (IDs 26..225), chronological, with DM preserved.
		allMsgs, err := db.ListMessages(MessageFilter{Limit: 250})
		if err != nil {
			return err
		}
		if len(allMsgs) != 200 || allMsgs[0].ID != 26 || allMsgs[199].ID != 225 {
			t.Fatalf("expected message IDs 26..225 (len 200), got len=%d first=%d last=%d", len(allMsgs), allMsgs[0].ID, allMsgs[len(allMsgs)-1].ID)
		}
		dm, err := db.GetMessage(224)
		if err != nil {
			return err
		}
		if dm.Kind != MsgDirect || dm.RecipientMemberID != "mem-keep-data-03" {
			t.Fatalf("expected message 224 to be direct to mem-keep-data-03, got %+v", dm)
		}

		// Tasks: 3 active work items with status mapping.
		tasks, err := db.ListTasks(TaskFilter{})
		if err != nil {
			return err
		}
		if len(tasks) != 3 {
			t.Fatalf("expected 3 active tasks, got %d: %+v", len(tasks), tasks)
		}
		t1, err := db.GetTask("work-active-1")
		if err != nil || t1.Status != TaskDoing || t1.AssigneeMemberID != "mem-keep-soc-02" {
			t.Fatalf("unexpected work-active-1: %+v, err=%v", t1, err)
		}
		t2, err := db.GetTask("work-active-2")
		if err != nil || t2.Status != TaskBlocked || !t2.NeedHuman || t2.AssigneeMemberID != "mem-keep-data-03" {
			t.Fatalf("unexpected work-active-2: %+v, err=%v", t2, err)
		}
		t3, err := db.GetTask("work-active-3")
		if err != nil || t3.Status != TaskTodo || t3.AssigneeMemberID != "mem-keep-main-01" {
			t.Fatalf("unexpected work-active-3: %+v, err=%v", t3, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("verify migrated db: %v", err)
	}

	// Second migration pass must be 100% idempotent.
	res2, err := store.MigrateLegacySwarm(LegacyMigrateOptions{
		LegacyDBPath:  legacyPath,
		LegacySwarmID: legacySwarmID,
	})
	if err != nil {
		t.Fatalf("MigrateLegacySwarm (2nd): %v", err)
	}
	if !res2.AlreadyExisted {
		t.Fatalf("expected AlreadyExisted=true on second run")
	}
	if res2.MembersImported != 0 || res2.MembersSkipped != 3 ||
		res2.MessagesImported != 0 || res2.MessagesSkipped != 200 ||
		res2.TasksImported != 0 || res2.TasksSkipped != 3 {
		t.Fatalf("expected full skip on idempotent re-run, got %+v", res2)
	}

	// Creating a new message after migration must auto-increment beyond legacy post ID 225.
	err = store.WithInstance(legacySwarmID, func(db *InstanceDB) error {
		newMsg, err := db.CreateMessage(Message{
			Kind:       MsgGroup,
			AuthorKind: AuthorHuman,
			AuthorName: "human",
			Body:       "Post-migration message",
		})
		if err != nil {
			return err
		}
		if newMsg.ID <= 225 {
			t.Fatalf("expected new message ID > 225, got %d", newMsg.ID)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("post-migration message insert: %v", err)
	}
}

func TestMigrateLegacySwarmTargetIDOverrideAndErrors(t *testing.T) {
	store, _ := openTestStore(t)
	projectDir := t.TempDir()
	legacyPath, legacySwarmID := createLegacyRuntimeDB(t, projectDir)

	res, err := store.MigrateLegacySwarm(LegacyMigrateOptions{
		LegacyDBPath:  legacyPath,
		LegacySwarmID: legacySwarmID,
		TargetSwarmID: "sw-a7k9m2p4",
		MessageLimit:  10,
	})
	if err != nil {
		t.Fatalf("MigrateLegacySwarm with target override: %v", err)
	}
	if res.Swarm.ID != "sw-a7k9m2p4" || res.MessagesImported != 10 {
		t.Fatalf("unexpected override migration result: %+v", res)
	}

	// Missing swarm ID returns ErrNotFound.
	if _, err := store.MigrateLegacySwarm(LegacyMigrateOptions{
		LegacyDBPath:  legacyPath,
		LegacySwarmID: "sw-missing1",
	}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("expected ErrNotFound for missing legacy swarm, got %v", err)
	}

	// Path-traversal TargetSwarmID rejected.
	if _, err := store.MigrateLegacySwarm(LegacyMigrateOptions{
		LegacyDBPath:  legacyPath,
		LegacySwarmID: legacySwarmID,
		TargetSwarmID: "../escape",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("expected ErrInvalid for bad targetSwarmID, got %v", err)
	}
}
