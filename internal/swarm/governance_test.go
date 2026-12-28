package swarm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/ybz21/Roami/internal/storage"
)

func TestSlugValidationNormalizationAndGeneration(t *testing.T) {
	for _, valid := range []string{"a", "main", "promo", "team-1", "a1-b2-c3", strings.Repeat("a", 32)} {
		if err := ValidateSlug(valid); err != nil {
			t.Errorf("ValidateSlug(%q) unexpected error: %v", valid, err)
		}
	}
	for _, invalid := range []string{"", "-abc", "ABC", "中文", "a_b", "a b", strings.Repeat("a", 33)} {
		if err := ValidateSlug(invalid); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateSlug(%q) = %v, want ErrInvalid", invalid, err)
		}
	}

	if got := NormalizeSlug("Roami 宣传_Team 01!"); got != "roami-team-01" {
		t.Errorf("NormalizeSlug ASCII+CJK = %q, want roami-team-01", got)
	}
	if got := NormalizeSlug("数据分析"); got != "" {
		t.Errorf("NormalizeSlug pure CJK = %q, want empty", got)
	}

	used := map[string]bool{}
	s1 := GenerateUniqueSlug("数据分析", "role", used)
	used[s1] = true
	s2 := GenerateUniqueSlug("内容运营", "role", used)
	used[s2] = true
	if s1 != "role-1" || s2 != "role-2" {
		t.Fatalf("pure CJK fallback slugs = (%q, %q), want (role-1, role-2)", s1, s2)
	}

	s3 := GenerateUniqueSlug("API Backend", "role", used)
	used[s3] = true
	s4 := GenerateUniqueSlug("api-backend", "role", used)
	used[s4] = true
	s5 := GenerateUniqueSlug("API_Backend", "role", used)
	if s3 != "api-backend" || s4 != "api-backend-2" || s5 != "api-backend-3" {
		t.Fatalf("conflict slugs = (%q, %q, %q)", s3, s4, s5)
	}
	if strings.HasPrefix(s1, "mem-") || strings.HasPrefix(s1, "sw-") {
		t.Fatalf("slug must never fall back to random id prefix: %q", s1)
	}
}

func TestSchemaMigrationsBackfillCatalogV2AndInstanceV4(t *testing.T) {
	tmp := t.TempDir()
	paths := storage.Paths{
		Home:     tmp,
		Data:     tmp,
		Database: filepath.Join(tmp, "database"),
	}
	if _, err := paths.Ensure(); err != nil {
		t.Fatalf("paths.Ensure: %v", err)
	}

	// 1. Seed a legacy v1 catalog DB without slug column.
	catalogPath := filepath.Join(paths.Database, "swarm-catalog.db")
	rawCatalog, err := sql.Open("sqlite", catalogPath)
	if err != nil {
		t.Fatalf("open raw catalog: %v", err)
	}
	if _, err := rawCatalog.Exec(`
		CREATE TABLE schema_meta(version INTEGER PRIMARY KEY, name TEXT NOT NULL, applied_at TEXT NOT NULL);
		INSERT INTO schema_meta(version, name, applied_at) VALUES (1, 'swarm catalog', '2026-01-01T00:00:00Z');
	` + CatalogSchemaSQL); err != nil {
		t.Fatalf("init v1 catalog: %v", err)
	}
	projDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	for _, stmt := range []string{
		fmt.Sprintf(`INSERT INTO swarm_catalog(id, name, project_id, project_dir, paused, archived, created_ms, updated_ms) VALUES('sw-aaaa1111', '宣传团队', '', '%s', 0, 0, 100, 100)`, projDir),
		fmt.Sprintf(`INSERT INTO swarm_catalog(id, name, project_id, project_dir, paused, archived, created_ms, updated_ms) VALUES('sw-aaaa2222', '运营团队', '', '%s', 0, 0, 200, 200)`, projDir),
		fmt.Sprintf(`INSERT INTO swarm_catalog(id, name, project_id, project_dir, paused, archived, created_ms, updated_ms) VALUES('sw-aaaa3333', 'Roami Promo', 'proj-1', '%s', 0, 0, 300, 300)`, projDir),
		fmt.Sprintf(`INSERT INTO swarm_catalog(id, name, project_id, project_dir, paused, archived, created_ms, updated_ms) VALUES('sw-aaaa4444', 'Roami Promo', 'proj-1', '%s', 0, 0, 400, 400)`, projDir),
	} {
		if _, err := rawCatalog.Exec(stmt); err != nil {
			t.Fatalf("seed v1 catalog row: %v", err)
		}
	}
	_ = rawCatalog.Close()

	// 2. Seed a legacy v3 instance DB for sw-aaaa1111 with table-level UNIQUE(name),
	// retired member, FK references in tasks, and duplicate (task_id, path) artifacts.
	instDir := filepath.Join(tmp, "swarms", "sw-aaaa1111")
	if err := os.MkdirAll(instDir, 0700); err != nil {
		t.Fatalf("mkdir inst: %v", err)
	}
	instPath := filepath.Join(instDir, "swarm.db")
	rawInst, err := sql.Open("sqlite", instPath)
	if err != nil {
		t.Fatalf("open raw inst: %v", err)
	}
	if _, err := rawInst.Exec(InstancePragmasSQL + instanceSchemaMetaSQL + InstanceSchemaSQL); err != nil {
		t.Fatalf("init v1 inst: %v", err)
	}
	for _, v := range []int{1, 2, 3} {
		if _, err := rawInst.Exec(`INSERT INTO schema_meta(version, name, applied_at) VALUES(?, 'legacy', '2026-01-01T00:00:00Z')`, v); err != nil {
			t.Fatalf("stamp v%d: %v", v, err)
		}
	}
	for _, stmt := range []string{
		`INSERT INTO members(id, name, role, executor, retired, created_ms, updated_ms) VALUES('mem-main1', '总控', 'main', 'claude', 0, 10, 10)`,
		`INSERT INTO members(id, name, role, executor, retired, created_ms, updated_ms) VALUES('mem-cjk1', '数据分析', 'member', 'codex', 0, 20, 20)`,
		`INSERT INTO members(id, name, role, executor, retired, created_ms, updated_ms) VALUES('mem-old1', '旧运营', 'member', 'codex', 1, 30, 30)`,
		`INSERT INTO tasks(id, title, assignee_member_id, status, created_ms, updated_ms) VALUES('tsk-1', 'T1', 'mem-cjk1', 'doing', 100, 100)`,
		`INSERT INTO artifacts(id, task_id, member_id, member_name, path, summary, sha256, bytes, created_ms) VALUES('art-old', 'tsk-1', 'mem-cjk1', '数据分析', 'docs/a.md', 'v1', 's1', 10, 100)`,
		`INSERT INTO artifacts(id, task_id, member_id, member_name, path, summary, sha256, bytes, created_ms) VALUES('art-new', 'tsk-1', 'mem-cjk1', '数据分析', 'docs/a.md', 'v2', 's2', 20, 200)`,
	} {
		if _, err := rawInst.Exec(stmt); err != nil {
			t.Fatalf("seed v3 inst row: %v", err)
		}
	}
	_ = rawInst.Close()

	// 3. Open via Store -> triggers catalog v2 and instance v4 migrations!
	store, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	e1, err := store.GetSwarm("sw-aaaa1111")
	if err != nil || e1.Slug != "team-1" {
		t.Fatalf("e1 = %+v, err=%v (want slug=team-1)", e1, err)
	}
	e2, err := store.GetSwarm("sw-aaaa2222")
	if err != nil || e2.Slug != "team-2" {
		t.Fatalf("e2 = %+v, err=%v (want slug=team-2)", e2, err)
	}
	e3, err := store.GetSwarm("sw-aaaa3333")
	if err != nil || e3.Slug != "roami-promo" {
		t.Fatalf("e3 = %+v, err=%v (want slug=roami-promo)", e3, err)
	}
	e4, err := store.GetSwarm("sw-aaaa4444")
	if err != nil || e4.Slug != "roami-promo-2" {
		t.Fatalf("e4 = %+v, err=%v (want slug=roami-promo-2)", e4, err)
	}

	err = store.WithInstance("sw-aaaa1111", func(db *InstanceDB) error {
		mMain, err := db.GetMember("mem-main1")
		if err != nil || mMain.Slug != "main" {
			return fmt.Errorf("main slug = %q, err=%v", mMain.Slug, err)
		}
		mData, err := db.GetMember("mem-cjk1")
		if err != nil || mData.Slug != "role-1" {
			return fmt.Errorf("data slug = %q, err=%v", mData.Slug, err)
		}
		// Retired member's name can now be reused by a new active member!
		reused, err := db.CreateMember(Member{
			Name:     "旧运营",
			Slug:     "ops",
			Role:     RoleMember,
			Executor: "codex",
		})
		if err != nil || reused.Slug != "ops" {
			return fmt.Errorf("reusing retired member name failed: %+v, err=%v", reused, err)
		}
		// Active artifacts deduplicated: only art-new active, art-old archived.
		activeArts, err := db.ListArtifacts(ArtifactFilter{Archived: ArtifactArchivedActive})
		if err != nil || len(activeArts) != 1 || activeArts[0].ID != "art-new" || activeArts[0].UpdatedMS != 200 {
			return fmt.Errorf("active artifacts after v4 migration = %+v, err=%v", activeArts, err)
		}
		archivedArts, err := db.ListArtifacts(ArtifactFilter{Archived: ArtifactArchivedArchived})
		if err != nil || len(archivedArts) != 1 || archivedArts[0].ID != "art-old" {
			return fmt.Errorf("archived artifacts after v4 migration = %+v, err=%v", archivedArts, err)
		}
		// Ensure memory_digests table exists and works.
		if _, err := db.UpsertMemoryDigest(MemoryDigest{
			ScopeKey: "team",
			Path:     ".roami/teams/team-1/MEMORY.md",
			SHA256:   "abc",
			Bytes:    3,
			Lines:    1,
		}); err != nil {
			return fmt.Errorf("UpsertMemoryDigest: %v", err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("post-migration checks failed: %v", err)
	}
}

func newGovernanceTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	tmp := t.TempDir()
	projectDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(projectDir, 0755); err != nil {
		t.Fatalf("mkdir projectDir: %v", err)
	}
	store, err := OpenStore(storage.Paths{
		Home:     tmp,
		Data:     tmp,
		Database: filepath.Join(tmp, "database"),
	})
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store, projectDir
}

func TestSlugImmutabilityControlledRenameAndMemberResolution(t *testing.T) {
	ctx := context.Background()
	store, projectDir := newGovernanceTestStore(t)
	svc := NewService(ServiceOptions{Store: store})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "宣传团队",
		Slug:       "promo",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude"},
			{Name: "数据分析", Slug: "data", Role: RoleMember, Executor: "codex"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	if snap.Swarm.Slug != "promo" {
		t.Fatalf("swarm slug = %q, want promo", snap.Swarm.Slug)
	}

	// Regular UpdateSwarm rejects slug modification.
	otherSlug := "other"
	if _, err := svc.UpdateSwarm(ctx, swarmID, SwarmPatch{Slug: &otherSlug}); !errors.Is(err, ErrSlugImmutable) {
		t.Fatalf("UpdateSwarm slug change err = %v, want ErrSlugImmutable", err)
	}

	// Regular UpdateMember rejects slug modification.
	if _, err := svc.UpdateMember(ctx, swarmID, "data", UpdateMemberRequest{Slug: &otherSlug}); !errors.Is(err, ErrSlugImmutable) {
		t.Fatalf("UpdateMember slug change err = %v, want ErrSlugImmutable", err)
	}

	// Create .roami/teams/promo/roles/data/AGENTS.md on disk and test controlled rename.
	oldRoleDir := filepath.Join(projectDir, ".roami", "teams", "promo", "roles", "data")
	if err := os.MkdirAll(oldRoleDir, 0755); err != nil {
		t.Fatalf("mkdir role dir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(oldRoleDir, "AGENTS.md"), []byte("# data"), 0644); err != nil {
		t.Fatalf("write agents: %v", err)
	}

	// Refuse rename if target directory already exists.
	conflictRoleDir := filepath.Join(projectDir, ".roami", "teams", "promo", "roles", "taken")
	if err := os.MkdirAll(conflictRoleDir, 0755); err != nil {
		t.Fatalf("mkdir conflict dir: %v", err)
	}
	if _, err := svc.RenameMemberSlug(ctx, swarmID, "data", "taken", ""); !errors.Is(err, ErrConflict) {
		t.Fatalf("RenameMemberSlug into existing dir = %v, want ErrConflict", err)
	}

	// Rename member slug data -> metrics.
	renamedMember, err := svc.RenameMemberSlug(ctx, swarmID, "data", "metrics", "")
	if err != nil || renamedMember.Slug != "metrics" {
		t.Fatalf("RenameMemberSlug = %+v, err=%v", renamedMember, err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".roami", "teams", "promo", "roles", "metrics", "AGENTS.md")); err != nil {
		t.Fatalf("expected renamed role dir: %v", err)
	}

	// Rename swarm slug promo -> growth.
	renamedSwarm, err := svc.RenameSwarmSlug(ctx, swarmID, "growth", "")
	if err != nil || renamedSwarm.Slug != "growth" {
		t.Fatalf("RenameSwarmSlug = %+v, err=%v", renamedSwarm, err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, ".roami", "teams", "growth", "roles", "metrics", "AGENTS.md")); err != nil {
		t.Fatalf("expected renamed team dir: %v", err)
	}

	// Unified ResolveMember works by slug and case-insensitive name across tasks, messages, crons.
	task, err := svc.CreateTask(ctx, swarmID, CreateTaskRequest{
		Title:            "周报汇总",
		AssigneeMemberID: "metrics", // slug!
	})
	if err != nil || task.AssigneeMemberID != renamedMember.ID {
		t.Fatalf("CreateTask by slug = %+v, err=%v", task, err)
	}
	msg, err := svc.SendMessage(ctx, swarmID, SendMessageRequest{
		Body:              "请查收",
		RecipientMemberID: "数据分析", // name!
	})
	if err != nil || msg.RecipientMemberID != renamedMember.ID {
		t.Fatalf("SendMessage by name = %+v, err=%v", msg, err)
	}
	cronJob, err := svc.AddCron(ctx, swarmID, AddCronRequest{
		TargetMemberID: "metrics", // slug!
		Schedule:       "0 9 * * *",
		Prompt:         "早会",
	})
	if err != nil || cronJob.TargetMemberID != renamedMember.ID {
		t.Fatalf("AddCron by slug = %+v, err=%v", cronJob, err)
	}

	// Ambiguous retired members: retire two members with same name -> ResolveMember(..., true) returns ErrAmbiguousMember.
	if _, err := svc.RetireMember(ctx, swarmID, "metrics"); err != nil {
		t.Fatalf("RetireMember 1: %v", err)
	}
	m2, err := svc.AddMember(ctx, swarmID, AddMemberRequest{
		Name:     "数据分析",
		Slug:     "metrics",
		Executor: "codex",
	})
	if err != nil {
		t.Fatalf("re-add retired name/slug failed: %v", err)
	}
	if _, err := svc.RetireMember(ctx, swarmID, m2.ID); err != nil {
		t.Fatalf("RetireMember 2: %v", err)
	}
	if _, err := svc.GetMember(ctx, swarmID, "metrics"); !errors.Is(err, ErrAmbiguousMember) {
		t.Fatalf("GetMember ambiguous retired = %v, want ErrAmbiguousMember", err)
	}
	// Exact ID still resolves unambiguously.
	gotByID, err := svc.GetMember(ctx, swarmID, m2.ID)
	if err != nil || gotByID.ID != m2.ID {
		t.Fatalf("GetMember by exact ID = %+v, err=%v", gotByID, err)
	}
}

func TestArtifactGovernanceUpsertArchiveAndDelete(t *testing.T) {
	ctx := context.Background()
	store, projectDir := newGovernanceTestStore(t)
	svc := NewService(ServiceOptions{Store: store})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "宣传团队",
		Slug:       "promo",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude"},
			{Name: "Data", Slug: "data", Role: RoleMember, Executor: "codex"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	var mainID, dataID string
	for _, m := range snap.Members {
		if m.Role == RoleMain {
			mainID = m.ID
		} else {
			dataID = m.ID
		}
	}

	writeFile := func(rel, content string) {
		t.Helper()
		full := filepath.Join(projectDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0755); err != nil {
			t.Fatalf("mkdir %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}

	// Hard-blocked redlines must return ErrInvalid.
	blockedPaths := []string{
		".roami/okr/okr.json",
		".roami/tmp/debug.py",
		".roami/archive/old.md",
		".roami/cache/x.bin",
		".roami/teams/other-team/deliverables/a.html",
		".roami/teams/promo/MEMORY.md",
		".roami/teams/promo/roles/data/AGENTS.md",
		".roami/teams/promo/archive/2026-12.md",
		".git/config",
		".env",
		".env.local",
		".env.production",
		"certs/server.pem",
		"certs/private.key",
		"keys/id_rsa",
		"keys/id_ed25519",
		"secrets/credentials.json",
		"pkg/__pycache__/mod.pyc",
		"web/node_modules/pkg/index.js",
		".pytest_cache/v/cache/stepwise",
		"out/draft.tmp",
		"out/edit.swp",
		"out/old.bak",
		"out/notes~",
	}
	for _, p := range blockedPaths {
		writeFile(p, "secret-or-cache")
		if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
			MemberID: dataID,
			Path:     p,
			Summary:  "should fail",
		}); !errors.Is(err, ErrInvalid) {
			t.Errorf("SubmitArtifact(%q) = %v, want ErrInvalid", p, err)
		}
	}

	// Invalid kind rejected.
	delivPath := ".roami/teams/promo/deliverables/2026-12-21/report.html"
	writeFile(delivPath, "<h1>v1</h1>")
	if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: dataID,
		Path:     delivPath,
		Kind:     "bogus",
	}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid kind err = %v, want ErrInvalid", err)
	}

	// Non-existent explicit task rejected.
	if _, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: dataID,
		TaskID:   "tsk-missing",
		Path:     delivPath,
	}); !errors.Is(err, ErrTaskMissing) {
		t.Fatalf("missing task err = %v, want ErrTaskMissing", err)
	}

	// Allowed non-deliverables paths (.py, .sh, .gitignore, .gitkeep, .env.example, 0-byte) succeed with warnings!
	for _, allowed := range []string{"scripts/run.py", "scripts/build.sh", ".gitignore", "dir/.gitkeep", ".env.example"} {
		writeFile(allowed, "ok")
		res, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
			MemberID: dataID,
			Path:     allowed,
			Kind:     ArtifactKindEvidence,
		})
		if err != nil {
			t.Fatalf("SubmitArtifact(%q) unexpected error: %v", allowed, err)
		}
		if len(res.Warnings) == 0 {
			t.Errorf("expected outside-deliverables warning for %q", allowed)
		}
	}
	emptyDeliv := ".roami/teams/promo/deliverables/2026-12-21/empty.txt"
	writeFile(emptyDeliv, "")
	emptyRes, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: dataID,
		Path:     emptyDeliv,
	})
	if err != nil {
		t.Fatalf("SubmitArtifact empty file: %v", err)
	}
	if len(emptyRes.Warnings) != 1 || !strings.Contains(emptyRes.Warnings[0], "0 bytes") {
		t.Fatalf("expected 0-byte warning only, got %v", emptyRes.Warnings)
	}

	// Auto-bind single doing task + transactional upsert preserving original author & incrementing revision.
	doingTask, err := svc.CreateTask(ctx, swarmID, CreateTaskRequest{
		Title:            "生成周报",
		AssigneeMemberID: "data",
		Status:           TaskDoing,
	})
	if err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	sub1, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		MemberID: "data",
		Path:     delivPath,
		Summary:  "v1 report",
	})
	if err != nil {
		t.Fatalf("SubmitArtifact v1: %v", err)
	}
	if sub1.TaskID != doingTask.ID || sub1.Kind != ArtifactKindDeliverable || sub1.Revision != 1 || len(sub1.Warnings) != 0 {
		t.Fatalf("unexpected sub1: %+v", sub1)
	}

	// Second submit on same (task_id, path) by Main -> upsert revision=2, original MemberID/MemberName/CreatedMS preserved!
	writeFile(delivPath, "<h1>v2 updated</h1>")
	sub2, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{
		TaskID:   doingTask.ID,
		MemberID: mainID,
		Path:     delivPath,
		Summary:  "v2 polished",
		Kind:     ArtifactKindDeliverable,
	})
	if err != nil {
		t.Fatalf("SubmitArtifact v2: %v", err)
	}
	if sub2.ID != sub1.ID || sub2.Revision != 2 || sub2.MemberID != dataID || sub2.MemberName != "Data" || sub2.CreatedMS != sub1.CreatedMS {
		t.Fatalf("upsert did not preserve original author/id/createdMs: sub1=%+v sub2=%+v", sub1.Artifact, sub2.Artifact)
	}
	if sub2.UpdatedByMemberID != mainID || sub2.UpdatedByMemberName != "Main" || sub2.Summary != "v2 polished" {
		t.Fatalf("upsert did not update reviser fields: %+v", sub2.Artifact)
	}

	// Archive / List filter / Unarchive / Delete (disk file remains intact).
	archived, err := svc.ArchiveArtifact(ctx, swarmID, sub1.ID, true)
	if err != nil || !archived.Archived {
		t.Fatalf("ArchiveArtifact(true) = %+v, err=%v", archived, err)
	}
	activeDeliverables, err := svc.ListArtifacts(ctx, swarmID, ArtifactFilter{TaskID: doingTask.ID, Kind: ArtifactKindDeliverable, Archived: ArtifactArchivedActive})
	if err != nil || len(activeDeliverables) != 0 {
		t.Fatalf("expected 0 active deliverables for task, got %+v, err=%v", activeDeliverables, err)
	}
	archivedList, err := svc.ListArtifacts(ctx, swarmID, ArtifactFilter{TaskID: doingTask.ID, Archived: ArtifactArchivedArchived})
	if err != nil || len(archivedList) != 1 || archivedList[0].ID != sub1.ID {
		t.Fatalf("expected 1 archived artifact, got %+v, err=%v", archivedList, err)
	}
	unarchived, err := svc.ArchiveArtifact(ctx, swarmID, sub1.ID, false)
	if err != nil || unarchived.Archived {
		t.Fatalf("ArchiveArtifact(false) = %+v, err=%v", unarchived, err)
	}
	if err := svc.DeleteArtifact(ctx, swarmID, sub1.ID); err != nil {
		t.Fatalf("DeleteArtifact: %v", err)
	}
	if _, err := os.Stat(filepath.Join(projectDir, filepath.FromSlash(delivPath))); err != nil {
		t.Fatalf("DeleteArtifact must NOT delete disk file: %v", err)
	}
}

func TestManagedMemoryPermissionsCASRollbackCompactionAndDrift(t *testing.T) {
	ctx := context.Background()
	store, projectDir := newGovernanceTestStore(t)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	svc := NewService(ServiceOptions{
		Store: store,
		Now:   func() time.Time { return now },
	})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "宣传团队",
		Slug:       "promo",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude"},
			{Name: "Data", Slug: "data", Role: RoleMember, Executor: "codex"},
			{Name: "Ops", Slug: "ops", Role: RoleMember, Executor: "codex"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	var mainID, dataID, opsID string
	for _, m := range snap.Members {
		switch m.Slug {
		case "main":
			mainID = m.ID
		case "data":
			dataID = m.ID
		case "ops":
			opsID = m.ID
		}
	}

	// 1. Read non-existent memory -> Exists: false.
	doc, err := svc.ReadMemory(ctx, swarmID, ReadMemoryRequest{Scope: MemoryScopeTeam})
	if err != nil || doc.Exists || doc.Path != ".roami/teams/promo/MEMORY.md" {
		t.Fatalf("ReadMemory missing = %+v, err=%v", doc, err)
	}

	// 2. Permission checks: regular member forbidden from writing team MEMORY.md or another member's AGENTS.md.
	if _, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:         MemoryScopeTeam,
		Content:       "# illegal",
		ActorMemberID: dataID,
	}); !errors.Is(err, ErrMemoryForbidden) {
		t.Fatalf("member writing team memory = %v, want ErrMemoryForbidden", err)
	}
	if _, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:         MemoryScopeMember,
		MemberRef:     "ops",
		Content:       "# illegal",
		ActorMemberID: dataID,
	}); !errors.Is(err, ErrMemoryForbidden) {
		t.Fatalf("member writing peer memory = %v, want ErrMemoryForbidden", err)
	}

	// 3. Main writes team MEMORY.md; CAS mismatch rejected; 3-slot cyclic rollback populated.
	v1, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:         MemoryScopeTeam,
		Content:       "# Team Memory v1\n",
		ActorMemberID: mainID,
	})
	if err != nil || !v1.Exists || v1.SHA256 == "" {
		t.Fatalf("WriteMemory v1 = %+v, err=%v", v1, err)
	}
	if _, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:          MemoryScopeTeam,
		Content:        "# Team Memory v2\n",
		ExpectedSHA256: "wrong-sha",
		ActorMemberID:  mainID,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CAS mismatch = %v, want ErrConflict", err)
	}
	v2, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:          MemoryScopeTeam,
		Content:        "# Team Memory v2\n",
		ExpectedSHA256: v1.SHA256,
		ActorMemberID:  mainID,
	})
	if err != nil || v2.SHA256 == v1.SHA256 {
		t.Fatalf("WriteMemory v2 = %+v, err=%v", v2, err)
	}
	swarmDir, _ := store.SwarmDir(swarmID)
	rb1, err := os.ReadFile(filepath.Join(swarmDir, "memory-rollback", "team.prev.1.md"))
	if err != nil || string(rb1) != "# Team Memory v1\n" {
		t.Fatalf("rollback slot 1 = %q, err=%v", string(rb1), err)
	}

	// 4. Member appends to own AGENTS.md -> lands under "## 实操经验沉淀".
	appDoc, err := svc.AppendMemory(ctx, swarmID, AppendMemoryRequest{
		Scope:         MemoryScopeMember,
		Entry:         "[2026-12-21] 用 pytest -q 跑单测最快",
		ActorMemberID: dataID,
	})
	if err != nil {
		t.Fatalf("AppendMemory self: %v", err)
	}
	if !strings.Contains(appDoc.Content, "## 实操经验沉淀") || !strings.Contains(appDoc.Content, "pytest -q") {
		t.Fatalf("AppendMemory content missing section/entry:\n%s", appDoc.Content)
	}

	// 5. Auto rolling archive at 85% capacity (lines >= 272 for team).
	var bigBuf strings.Builder
	bigBuf.WriteString("# Team Memory\n\n## 实操避坑与有效命令（跨会话复用，淘汰失效条目）\n")
	for i := 1; i <= 290; i++ {
		fmt.Fprintf(&bigBuf, "- [2026-11-%02d] 历史记录条目 #%d\n", (i%28)+1, i)
	}
	compDoc, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:         MemoryScopeTeam,
		Content:       bigBuf.String(),
		ActorMemberID: mainID,
	})
	if err != nil {
		t.Fatalf("WriteMemory auto-compact: %v", err)
	}
	if !compDoc.Compacted || !strings.Contains(compDoc.ArchivedTo, ".roami/teams/promo/archive/2026-11.md") {
		t.Fatalf("expected auto compaction to archive/2026-11.md, got %+v", compDoc)
	}
	if compDoc.Lines > 272 {
		t.Fatalf("expected compacted lines <= 272, got %d", compDoc.Lines)
	}

	// 6. Unbreakable giant blob exceeding 32768 B returns ErrMemoryCapacity.
	giant := "# Unbreakable\n" + strings.Repeat("x", 33000) + "\n"
	if _, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:         MemoryScopeTeam,
		Content:       giant,
		ActorMemberID: mainID,
	}); !errors.Is(err, ErrMemoryCapacity) {
		t.Fatalf("oversized write = %v, want ErrMemoryCapacity", err)
	}

	// 7. Out-of-band edit detected by CheckMemoryStatus, and CompactMemory syncs digest
	// without destructively archiving entries when file is below soft limit.
	statusBefore, err := svc.CheckMemoryStatus(ctx, swarmID)
	if err != nil || statusBefore.HasDrift {
		t.Fatalf("expected clean status before bypass edit, got %+v, err=%v", statusBefore, err)
	}
	teamPath := filepath.Join(projectDir, ".roami", "teams", "promo", "MEMORY.md")
	bypassContent := "# Bypassed externally\n\n## 实操避坑与有效命令\n- [2026-12-22] keep me\n"
	if err := os.WriteFile(teamPath, []byte(bypassContent), 0644); err != nil {
		t.Fatalf("bypass write: %v", err)
	}
	statusAfter, err := svc.CheckMemoryStatus(ctx, swarmID)
	if err != nil || !statusAfter.HasDrift {
		t.Fatalf("expected HasDrift=true after bypass edit, got %+v, err=%v", statusAfter, err)
	}
	syncRes, err := svc.CompactMemory(ctx, swarmID, CompactMemoryRequest{
		Scope:         MemoryScopeTeam,
		ActorMemberID: mainID,
	})
	if err != nil {
		t.Fatalf("CompactMemory drift sync: %v", err)
	}
	if syncRes.ArchivedEntries != 0 || !strings.Contains(syncRes.Content, "keep me") {
		t.Fatalf("drift sync below soft limit must not archive entries, got %+v", syncRes)
	}
	statusSynced, err := svc.CheckMemoryStatus(ctx, swarmID)
	if err != nil || statusSynced.HasDrift {
		t.Fatalf("expected HasDrift=false after CompactMemory sync, got %+v, err=%v", statusSynced, err)
	}
	_ = opsID
}

func TestShortSessionIDAndBootstrapPromptPaths(t *testing.T) {
	sid := newSwarmSessionID("promo", "data", "sw-63020cb635af", "mem-123456789012")
	re := regexp.MustCompile(`^sw-promo-data-[0-9a-f]{4}$`)
	if !re.MatchString(sid) {
		t.Fatalf("newSwarmSessionID = %q, want match %s", sid, re.String())
	}

	prompt := BuildBootstrapPrompt(LaunchRequest{
		SwarmID:    "sw-a7k9m2p4",
		SwarmName:  "宣传",
		SwarmSlug:  "promo",
		ProjectDir: "/tmp/repo",
		Member: Member{
			ID:      "mem-1",
			Name:    "数据分析",
			Slug:    "data",
			Role:    RoleMember,
			Mission: "分析指标",
		},
	})
	for _, want := range []string{
		".roami/teams/promo/roles/data/AGENTS.md",
		".roami/teams/promo/MEMORY.md",
		"只读",
		".roami/teams/promo/deliverables/",
		"roami swarm memory",
		"roami swarm submit --kind",
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("member bootstrap prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestMigrationV4DisambiguatesCaseInsensitiveDuplicateActiveNames(t *testing.T) {
	tmp := t.TempDir()
	paths := storage.Paths{Home: tmp, Data: tmp, Database: filepath.Join(tmp, "database")}
	if _, err := paths.Ensure(); err != nil {
		t.Fatalf("paths.Ensure: %v", err)
	}
	store, err := OpenStore(paths)
	if err != nil {
		t.Fatalf("OpenStore: %v", err)
	}
	defer store.Close()

	projDir := filepath.Join(tmp, "repo")
	if err := os.MkdirAll(projDir, 0755); err != nil {
		t.Fatalf("mkdir repo: %v", err)
	}
	// Seed a legacy v3 instance DB with "Data" (created earlier) and "data" (created later).
	swarmID := "sw-case1234"
	if _, err := store.catalog.Exec(
		`INSERT INTO swarm_catalog(id, name, slug, project_id, project_dir, paused, archived, created_ms, updated_ms)
		 VALUES(?, 'CaseTeam', 'caseteam', '', ?, 0, 0, 100, 100)`,
		swarmID, projDir,
	); err != nil {
		t.Fatalf("insert catalog: %v", err)
	}
	instDir := filepath.Join(tmp, "swarms", swarmID)
	if err := os.MkdirAll(instDir, 0700); err != nil {
		t.Fatalf("mkdir inst: %v", err)
	}
	raw, err := sql.Open("sqlite", filepath.Join(instDir, "swarm.db"))
	if err != nil {
		t.Fatalf("open raw inst: %v", err)
	}
	if _, err := raw.Exec(InstancePragmasSQL + instanceSchemaMetaSQL + InstanceSchemaSQL); err != nil {
		t.Fatalf("init v1: %v", err)
	}
	for _, v := range []int{1, 2, 3} {
		_, _ = raw.Exec(`INSERT INTO schema_meta(version, name, applied_at) VALUES(?, 'legacy', '2026-01-01T00:00:00Z')`, v)
	}
	for _, stmt := range []string{
		`INSERT INTO members(id, name, role, executor, retired, created_ms, updated_ms) VALUES('mem-1', 'Data', 'member', 'codex', 0, 100, 100)`,
		`INSERT INTO members(id, name, role, executor, retired, created_ms, updated_ms) VALUES('mem-2', 'data', 'member', 'codex', 0, 200, 200)`,
		`INSERT INTO tasks(id, title, assignee_member_id, status, created_ms, updated_ms) VALUES('tsk-1', 'T1', 'mem-2', 'todo', 300, 300)`,
	} {
		if _, err := raw.Exec(stmt); err != nil {
			t.Fatalf("seed v3: %v", err)
		}
	}
	_ = raw.Close()

	err = store.WithInstance(swarmID, func(db *InstanceDB) error {
		m1, err := db.GetMember("mem-1")
		if err != nil || m1.Name != "Data" {
			return fmt.Errorf("earliest member should keep original name 'Data', got %+v err=%v", m1, err)
		}
		m2, err := db.GetMember("mem-2")
		if err != nil || m2.Name != "data-2" {
			return fmt.Errorf("later case-duplicate should be renamed 'data-2', got %+v err=%v", m2, err)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("case-insensitive duplicate migration failed: %v", err)
	}
}

func TestMemoryCompactionProtectsCurrentRulesAndNoArchiveOnCapacityError(t *testing.T) {
	ctx := context.Background()
	store, projectDir := newGovernanceTestStore(t)
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	svc := NewService(ServiceOptions{Store: store, Now: func() time.Time { return now }})

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "宣传团队",
		Slug:       "promo",
		ProjectDir: projectDir,
		Members:    []AddMemberRequest{{Name: "Main", Role: RoleMain, Executor: "claude"}},
	})
	if err != nil {
		t.Fatalf("CreateSwarm: %v", err)
	}
	swarmID := snap.Swarm.ID
	mainID := snap.Members[0].ID

	// 1. P1-4: Three-section template > 85% protects "现行口径与约束" and static role-guide
	// sections, archives "当前交接上下文" and oldest dated entries in "实操避坑" chronologically,
	// and prunes empty ### subheadings.
	var b strings.Builder
	b.WriteString("# 宣传团队 记忆\n\n")
	b.WriteString("## 职责\n- 长期核心职责不可归档\n\n")
	b.WriteString("## 现行口径与约束（长期保留，规则变化时就地改写）\n")
	b.WriteString("- [2026-10-01] 铁律1：绝不虚报数据\n")
	b.WriteString("- [2026-10-02] 铁律2：发布前必须复核\n\n")
	b.WriteString("## 实操避坑与有效命令（跨会话复用，淘汰失效条目）\n")
	b.WriteString("### 旧专题（应随条目清空而被修剪）\n")
	b.WriteString("- [2026-10-15] 很老的专题条目\n\n")
	b.WriteString("### 最新专题\n")
	b.WriteString("- [2026-12-20] 最新有效命令（应保留）\n")
	for i := 1; i <= 265; i++ {
		fmt.Fprintf(&b, "- [2026-11-%02d] 旧避坑条目 #%d\n", (i%28)+1, i)
	}
	b.WriteString("\n## 当前交接上下文（滚动覆盖，结单即清）\n")
	for i := 1; i <= 20; i++ {
		fmt.Fprintf(&b, "- 进行中交接 #%d\n", i)
	}

	doc, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:         MemoryScopeTeam,
		Content:       b.String(),
		ActorMemberID: mainID,
	})
	if err != nil {
		t.Fatalf("WriteMemory 3-section: %v", err)
	}
	if !doc.Compacted {
		t.Fatalf("expected auto compaction")
	}
	if !strings.Contains(doc.Content, "长期核心职责不可归档") {
		t.Fatalf("static section '职责' must NOT be archived:\n%s", doc.Content)
	}
	if !strings.Contains(doc.Content, "铁律1：绝不虚报数据") || !strings.Contains(doc.Content, "铁律2：发布前必须复核") {
		t.Fatalf("protected section '现行口径与约束' must NOT be archived:\n%s", doc.Content)
	}
	if !strings.Contains(doc.Content, "最新有效命令（应保留）") {
		t.Fatalf("newest dated entry should be kept after oldest-first sort:\n%s", doc.Content)
	}
	if strings.Contains(doc.Content, "旧专题（应随条目清空而被修剪）") {
		t.Fatalf("empty ### subheading should be pruned after compaction:\n%s", doc.Content)
	}
	if strings.Contains(doc.Content, "进行中交接 #1\n") {
		t.Fatalf("handoff context should be archived with highest priority")
	}

	// 2. P1-3: Oversized unbreakable protected content + archivable bullets -> ErrMemoryCapacity
	// MUST NOT write any archive file!
	archDir := filepath.Join(projectDir, ".roami", "teams", "promo", "archive")
	_ = os.RemoveAll(archDir)
	var giant strings.Builder
	giant.WriteString("# Team\n\n## 现行口径与约束（长期保留）\n")
	giant.WriteString(strings.Repeat("R", 33000) + "\n\n")
	giant.WriteString("## 实操避坑与有效命令\n- [2026-09-01] old bullet\n")

	if _, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:         MemoryScopeTeam,
		Content:       giant.String(),
		ActorMemberID: mainID,
	}); !errors.Is(err, ErrMemoryCapacity) {
		t.Fatalf("oversized write = %v, want ErrMemoryCapacity", err)
	}
	if _, statErr := os.Stat(filepath.Join(archDir, "2026-09.md")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("capacity error must NOT write archive file, statErr=%v", statErr)
	}

	// CompactMemory also enforces hard capacity limit when disk file was externally bloated.
	teamFile := filepath.Join(projectDir, ".roami", "teams", "promo", "MEMORY.md")
	if err := os.WriteFile(teamFile, []byte(giant.String()), 0644); err != nil {
		t.Fatalf("write bloated file: %v", err)
	}
	if _, err := svc.CompactMemory(ctx, swarmID, CompactMemoryRequest{
		Scope:         MemoryScopeTeam,
		ActorMemberID: mainID,
	}); !errors.Is(err, ErrMemoryCapacity) {
		t.Fatalf("CompactMemory on unbreakable oversized file = %v, want ErrMemoryCapacity", err)
	}
	if _, statErr := os.Stat(filepath.Join(archDir, "2026-09.md")); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("CompactMemory capacity failure must NOT write archive file, statErr=%v", statErr)
	}

	// 3. P1-6: Non-NotExist error reading archive file (a directory at 2026-08.md) returns error, never overwrites.
	if err := os.MkdirAll(filepath.Join(archDir, "2026-08.md"), 0755); err != nil {
		t.Fatalf("mkdir blocking archive path: %v", err)
	}
	if _, err := writeMemoryArchives(projectDir, ".roami/teams/promo/archive", archDir, map[string][]string{
		"2026-08": {"- [2026-08-01] item"},
	}); err == nil {
		t.Fatalf("expected error when archive path is unreadable directory, got nil")
	}
}

func TestClassifyMemorySectionRecognizesEnglishHeadings(t *testing.T) {
	for _, heading := range []string{"Current Rules", "Current operating rules"} {
		if protected, _ := classifyMemorySection(heading); !protected {
			t.Errorf("%q should be protected", heading)
		}
	}
	if protected, priority := classifyMemorySection("Handoff context"); protected || priority != 0 {
		t.Errorf("handoff heading = (%v, %d), want (false, 0)", protected, priority)
	}
	for _, heading := range []string{"Pitfalls", "Lessons learned"} {
		if protected, priority := classifyMemorySection(heading); protected || priority != 1 {
			t.Errorf("%q classification = (%v, %d), want (false, 1)", heading, protected, priority)
		}
	}
}

func TestGovernanceP1P2DirectoryOwnershipDigestMigrationPermissionsSymlinkAndSSE(t *testing.T) {
	ctx := context.Background()
	store, projectDir := newGovernanceTestStore(t)
	svc := NewService(ServiceOptions{Store: store})

	// P1-7: Pre-existing .roami/teams/legacy-team/ blocks CreateSwarm with explicit slug AND RenameSwarmSlug
	// even when the renaming swarm has no oldDir on disk yet.
	legacyDir := filepath.Join(projectDir, ".roami", "teams", "legacy-team")
	if err := os.MkdirAll(legacyDir, 0755); err != nil {
		t.Fatalf("mkdir legacyDir: %v", err)
	}
	if _, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "New Team",
		Slug:       "legacy-team",
		ProjectDir: projectDir,
	}); !errors.Is(err, ErrConflict) {
		t.Fatalf("CreateSwarm into existing .roami/teams/<slug> = %v, want ErrConflict", err)
	}

	snap, err := svc.CreateSwarm(ctx, CreateSwarmRequest{
		Name:       "Active Team",
		Slug:       "active-team",
		ProjectDir: projectDir,
		Members: []AddMemberRequest{
			{Name: "Main", Role: RoleMain, Executor: "claude"},
			{Name: "Data", Slug: "data", Role: RoleMember, Executor: "codex"},
			{Name: "Ops", Slug: "ops", Role: RoleMember, Executor: "codex"},
		},
	})
	if err != nil {
		t.Fatalf("CreateSwarm active: %v", err)
	}
	swarmID := snap.Swarm.ID
	var mainID, dataID, opsID string
	for _, m := range snap.Members {
		switch m.Slug {
		case "main":
			mainID = m.ID
		case "data":
			dataID = m.ID
		case "ops":
			opsID = m.ID
		}
	}

	// RenameSwarmSlug when oldDir does NOT exist must still reject existing target legacy-team!
	if _, err := svc.RenameSwarmSlug(ctx, swarmID, "legacy-team", mainID); !errors.Is(err, ErrConflict) {
		t.Fatalf("RenameSwarmSlug into existing dir (no oldDir) = %v, want ErrConflict", err)
	}

	// P2-3: Permission checks on slug-rename: non-main cannot rename team or peer member.
	if _, err := svc.RenameSwarmSlug(ctx, swarmID, "hijacked", dataID); !errors.Is(err, ErrMemoryForbidden) {
		t.Fatalf("member RenameSwarmSlug = %v, want ErrMemoryForbidden", err)
	}
	if _, err := svc.RenameMemberSlug(ctx, swarmID, "ops", "hijacked-ops", dataID); !errors.Is(err, ErrMemoryForbidden) {
		t.Fatalf("member RenameMemberSlug on peer = %v, want ErrMemoryForbidden", err)
	}

	// P1-8: Write member memory, rename member slug, verify memory_digests migrated so drift detection works!
	if _, err := svc.AppendMemory(ctx, swarmID, AppendMemoryRequest{
		Scope:         MemoryScopeMember,
		Entry:         "[2026-12-21] baseline tip",
		ActorMemberID: dataID,
	}); err != nil {
		t.Fatalf("AppendMemory data: %v", err)
	}
	if _, err := svc.RenameMemberSlug(ctx, swarmID, "data", "analytics", dataID); err != nil {
		t.Fatalf("self RenameMemberSlug: %v", err)
	}
	stClean, err := svc.CheckMemoryStatus(ctx, swarmID)
	if err != nil || stClean.HasDrift || len(stClean.Items) != len(stClean.Scopes) {
		t.Fatalf("status after rename should be clean with matching items/scopes: %+v err=%v", stClean, err)
	}
	// Bypass edit on new path MUST now be detected as Drifted=true!
	newAgentsPath := filepath.Join(projectDir, ".roami", "teams", "active-team", "roles", "analytics", "AGENTS.md")
	if err := os.WriteFile(newAgentsPath, []byte("# externally tampered\n"), 0644); err != nil {
		t.Fatalf("tamper new path: %v", err)
	}
	stDrifted, err := svc.CheckMemoryStatus(ctx, swarmID)
	if err != nil || !stDrifted.HasDrift {
		t.Fatalf("expected HasDrift=true after bypass edit on renamed member path, got %+v err=%v", stDrifted, err)
	}

	// P2-7: Symlink component inside .roami/teams/... rejected with ErrScopeMismatch.
	outsideDir := t.TempDir()
	symlinkRoleDir := filepath.Join(projectDir, ".roami", "teams", "active-team", "roles", "ops")
	if err := os.MkdirAll(filepath.Dir(symlinkRoleDir), 0755); err != nil {
		t.Fatalf("mkdir roles: %v", err)
	}
	if err := os.Symlink(outsideDir, symlinkRoleDir); err != nil {
		t.Fatalf("symlink: %v", err)
	}
	if _, err := svc.WriteMemory(ctx, swarmID, WriteMemoryRequest{
		Scope:         MemoryScopeMember,
		MemberRef:     "ops",
		Content:       "# escape",
		ActorMemberID: opsID,
	}); !errors.Is(err, ErrScopeMismatch) {
		t.Fatalf("WriteMemory through symlink = %v, want ErrScopeMismatch", err)
	}

	// P2-1: ArchiveArtifact emits artifact.updated and DeleteArtifact emits artifact.deleted.
	ch, cancel := svc.Subscribe(swarmID)
	defer cancel()
	delivRel := ".roami/teams/active-team/deliverables/out.txt"
	delivAbs := filepath.Join(projectDir, filepath.FromSlash(delivRel))
	if err := os.MkdirAll(filepath.Dir(delivAbs), 0755); err != nil {
		t.Fatalf("mkdir deliverables: %v", err)
	}
	if err := os.WriteFile(delivAbs, []byte("ok"), 0644); err != nil {
		t.Fatalf("write deliverable: %v", err)
	}
	sub, err := svc.SubmitArtifact(ctx, swarmID, SubmitArtifactRequest{MemberID: mainID, Path: delivRel, Summary: "s"})
	if err != nil {
		t.Fatalf("SubmitArtifact: %v", err)
	}
	if _, err := svc.ArchiveArtifact(ctx, swarmID, sub.ID, true); err != nil {
		t.Fatalf("ArchiveArtifact: %v", err)
	}
	if err := svc.DeleteArtifact(ctx, swarmID, sub.ID); err != nil {
		t.Fatalf("DeleteArtifact: %v", err)
	}

	var sawUpdated, sawDeleted bool
	drainDeadline := time.After(500 * time.Millisecond)
	for !(sawUpdated && sawDeleted) {
		select {
		case ev := <-ch:
			if ev.Type == EventArtifactUpdated {
				if a, ok := ev.Payload.(Artifact); ok && a.ID == sub.ID && a.Archived {
					sawUpdated = true
				}
			}
			if ev.Type == EventArtifactDeleted {
				if m, ok := ev.Payload.(map[string]any); ok && m["artifactId"] == sub.ID {
					sawDeleted = true
				}
			}
		case <-drainDeadline:
			t.Fatalf("expected artifact.updated (%v) and artifact.deleted (%v) SSE events", sawUpdated, sawDeleted)
		}
	}
}
