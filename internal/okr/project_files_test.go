package okr

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func fileStore(t *testing.T) (*Store, string) {
	t.Helper()
	s, _ := testStore(t)
	project := fastTempDir(t)
	s.SetProjects(func() map[string]string { return map[string]string{"project": project} })
	return s, project
}

func editJSON(t *testing.T, name string, edit func(map[string]any)) {
	t.Helper()
	b, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	edit(v)
	b, err = json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestProjectFilesLifecycleSyncAndMemory(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	if w, err := s.Get("project"); err != nil || w != nil {
		t.Fatal(w, err)
	}
	root := filepath.Join(project, ".roami", "okr")
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("ordinary project acquired files", err)
	}
	c := testConfig()
	c.Initiatives = []Initiative{{ID: "post", Title: "Publish introduction", Channel: "x", KeyResultIDs: []string{"reach"}, Acceptance: "Publication URL"}}
	w, err := s.Save("project", c)
	if err != nil {
		t.Fatal(err)
	}
	if w.ProjectFiles == nil || w.ProjectFiles.PendingChanges || w.ProjectFiles.TeamMemorySha256 != hashText(nil) || w.Dashboard == nil {
		t.Fatalf("metadata: %+v", w)
	}
	w, err = s.Observe("project", w.Revision, "users", "2026-11-03", 5, "original")
	if err != nil {
		t.Fatal(err)
	}
	if w.ProjectFiles.PendingChanges {
		t.Fatal("observation created a definition edit")
	}
	editJSON(t, filepath.Join(root, "okr.json"), func(v map[string]any) { v["objective"] = "Edited objective" })
	pending, err := s.Get("project")
	if err != nil || pending.Objective == "Edited objective" || !pending.ProjectFiles.PendingChanges {
		t.Fatal(pending, err)
	}
	if _, err := s.Save("project", pending.Config); !errors.Is(err, ErrPending) {
		t.Fatal("GUI save overwrote staged definitions", err)
	}
	w, err = s.Observe("project", w.Revision, "users", "2026-11-03", 3, "correction")
	if err != nil {
		t.Fatal(err)
	}
	if !w.ProjectFiles.PendingChanges {
		t.Fatal("observation lost pending definition")
	}
	if _, err := s.Sync("project", w.Revision-1); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	w, err = s.Sync("project", w.Revision)
	if err != nil || w.Objective != "Edited objective" || w.ProjectFiles.PendingChanges || len(w.Observations) != 2 {
		t.Fatal(w, err)
	}
	w, err = s.WriteMemory("project", "# Team\nVerified with receipts.\n", w.ProjectFiles.TeamMemorySha256)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.WriteMemory("project", "overwrite", hashText(nil)); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	before := *w
	w, err = s.Review("project", w.Revision, "Evidence", "Next")
	if err != nil {
		t.Fatal(err)
	}
	evidence, err := s.Evidence("project", w.Reviews[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	before.ProjectFiles = nil
	if !reflect.DeepEqual(before, *evidence) {
		t.Fatalf("review snapshot changed: %+v %+v", before, evidence)
	}
	editJSON(t, filepath.Join(root, "connectors", "users", "connector.json"), func(v map[string]any) { v["execution"] = "shell" })
	if _, err := s.Sync("project", w.Revision); !errors.Is(err, ErrInvalid) {
		t.Fatal("custom execution accepted", err)
	}
	current, err := s.Get("project")
	if err != nil || current.Revision != w.Revision {
		t.Fatal(current, err)
	}
}

func TestProjectFilesMigratePreservesArchiveAndNeverFallsBack(t *testing.T) {
	t.Parallel()
	s, paths := testStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	w, err = s.Observe("project", w.Revision, "users", "2026-11-03", 8, "legacy")
	if err != nil {
		t.Fatal(err)
	}
	w, err = s.Review("project", w.Revision, "Legacy review", "")
	if err != nil {
		t.Fatal(err)
	}
	project := t.TempDir()
	s.SetProjects(func() map[string]string { return map[string]string{"project": project} })
	migrated, err := s.Get("project")
	if err != nil || migrated.Revision != w.Revision || len(migrated.Observations) != 1 {
		t.Fatal(migrated, err)
	}
	evidence, err := s.Evidence("project", w.Reviews[0].ID)
	if err != nil || evidence.Revision != 2 {
		t.Fatal(evidence, err)
	}
	archived, err := read(s.db, "project")
	if err != nil || archived.Revision != 3 {
		t.Fatal("legacy archive lost", archived, err)
	}
	migrated, err = s.Observe("project", migrated.Revision, "users", "2026-11-03", 7, "new")
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(paths)
	if err != nil {
		t.Fatal(err)
	}
	reopened.SetProjects(s.projects)
	got, err := reopened.Get("project")
	if err != nil || len(got.Observations) != 2 {
		t.Fatal(got, err)
	}
	pointer := filepath.Join(project, ".roami", "okr", "state", "current.json")
	if err := os.Remove(pointer); err != nil {
		t.Fatal(err)
	}
	if got, err := reopened.Get("project"); err == nil || got != nil {
		t.Fatal("fell back to legacy after pointer deletion", got, err)
	}
	if _, err := reopened.Save("project", migrated.Config); err == nil {
		t.Fatal("recreated missing pointer")
	}
}

func TestProjectFilesConcurrentWritersAndSymlinkDefense(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wait sync.WaitGroup
	for i := 0; i < 2; i++ {
		wait.Add(1)
		go func() {
			defer wait.Done()
			<-start
			_, err := s.Observe("project", w.Revision, "users", "2026-11-03", 1, "")
			results <- err
		}()
	}
	close(start)
	wait.Wait()
	close(results)
	success, conflict := 0, 0
	for err := range results {
		if err == nil {
			success++
		} else if errors.Is(err, ErrConflict) {
			conflict++
		} else {
			t.Fatal(err)
		}
	}
	if success != 1 || conflict != 1 {
		t.Fatal(success, conflict)
	}
	memory := filepath.Join(project, ".roami", "okr", "memory", "team.md")
	outside := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(outside, []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(memory); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, memory); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("project"); err == nil {
		t.Fatal("followed external symlink")
	}
	if _, err := s.WriteMemory("project", "changed", hashText([]byte("private"))); err == nil {
		t.Fatal("wrote external symlink")
	}
	b, _ := os.ReadFile(outside)
	if string(b) != "private" {
		t.Fatal("external file changed")
	}
}

func TestInitiativeAndDashboardReferences(t *testing.T) {
	t.Parallel()
	s, _ := testStore(t)
	for _, edit := range []func(*Config){
		func(c *Config) {
			c.Initiatives = []Initiative{{ID: "post", Title: "Post", Channel: "x", KeyResultIDs: []string{"missing"}}}
		},
		func(c *Config) {
			c.Dashboard = &Dashboard{SchemaVersion: 1, Widgets: []DashboardWidget{{ID: "metric", Type: "script"}}}
		},
		func(c *Config) {
			c.Dashboard = &Dashboard{SchemaVersion: 1, Widgets: []DashboardWidget{{ID: "metric", Type: "metricTrend", MetricIDs: []string{"missing"}}}}
		},
	} {
		c := testConfig()
		edit(&c)
		if _, err := s.Save("project", c); !errors.Is(err, ErrInvalid) {
			t.Fatal(err)
		}
	}
}

func TestProjectFilesFailedPublishKeepsConfirmedRevision(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	stale := testConfig()
	stale.Revision = 9
	if _, err := s.Save("project", stale); !errors.Is(err, ErrConflict) {
		t.Fatal(err)
	}
	root := filepath.Join(project, ".roami", "okr")
	if _, err := os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("stale creation wrote files", err)
	}
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	_, err = s.mutateFiles("project", w.Revision, false, func(current *Workspace) error {
		current.Reviews = append(current.Reviews, Review{ID: "interrupted", Summary: "uncommitted", EvidenceRevision: current.Revision})
		records := filepath.Join(root, "data", "observations.jsonl")
		if err := os.Remove(records); err != nil {
			return err
		}
		return os.Mkdir(records, 0700)
	}, false)
	if err == nil {
		t.Fatal("publish over directory succeeded")
	}
	after, err := s.Get("project")
	if err != nil || after.Revision != w.Revision || len(after.Reviews) != 0 {
		t.Fatal("failed publication changed live evidence", after, err)
	}
	if _, err := s.Evidence("project", "interrupted"); !errors.Is(err, ErrNotFound) {
		t.Fatal("uncommitted evidence became visible", err)
	}
}

func TestProjectFilesBuiltinCodeIsReferenceAndNeverOverwritten(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(project, ".roami", "okr", "connectors", "users", "store.go")
	code := []byte("user-authored connector source")
	if err := os.WriteFile(source, code, 0600); err != nil {
		t.Fatal(err)
	}
	pending, err := s.Get("project")
	if err != nil || !pending.ProjectFiles.PendingChanges {
		t.Fatal(pending, err)
	}
	if _, err := s.Sync("project", w.Revision); !errors.Is(err, ErrInvalid) {
		t.Fatal("edited reference was accepted as executed code", err)
	}
	if _, err := s.Save("project", w.Config); !errors.Is(err, ErrPending) {
		t.Fatal("GUI save accepted pending source", err)
	}
	after, _ := os.ReadFile(source)
	if string(after) != string(code) {
		t.Fatal("user code overwritten")
	}
}

func TestProjectFilesBuiltinReferenceUpgrade(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	root, err := s.openBundle("project")
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	snapshot, err := loadSnapshot(root)
	if err != nil {
		t.Fatal(err)
	}
	reference := "connectors/users/store.go"
	previousVersion := []byte("previous builtin implementation reference\n")
	snapshot.ReferenceSources[reference] = hashText(previousVersion)
	if err := atomicFile(root, reference, previousVersion); err != nil {
		t.Fatal(err)
	}
	var pointer confirmedPointer
	if err := decodeFile(root, "state/current.json", &pointer); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(root, pointer.Snapshot, snapshot); err != nil {
		t.Fatal(err)
	}
	current, err := s.Get("project")
	if err != nil || current.ProjectFiles.PendingChanges {
		t.Fatal("untouched older reference marked as user edit", current, err)
	}
	current, err = s.Save("project", w.Config)
	if err != nil {
		t.Fatal(err)
	}
	if current.ProjectFiles.PendingChanges {
		t.Fatal("upgraded reference remains pending")
	}
	compiled, _ := builtinSources.ReadFile("store.go")
	exported, err := os.ReadFile(filepath.Join(project, ".roami", "okr", reference))
	if err != nil || !reflect.DeepEqual(compiled, exported) {
		t.Fatal("reference was not upgraded", err)
	}
}

func TestTeamLayoutDualPathLoadSavePublishWithoutLegacyFiles(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	teamDir := filepath.Join(project, ".roami", "teams", "promo")
	if err := os.MkdirAll(teamDir, 0700); err != nil {
		t.Fatal(err)
	}

	// Save & Publish on a new-layout project where MEMORY.md and roles/main/AGENTS.md do not exist yet.
	c := testConfig()
	c.Swarm = "sw-promo12345"
	w, err := s.Save("project", c)
	if err != nil {
		t.Fatalf("save with .roami/teams/promo failed: %v", err)
	}
	if w.ProjectFiles == nil ||
		w.ProjectFiles.TeamMemoryDir != ".roami/teams/promo" ||
		w.ProjectFiles.TeamMemoryFile != ".roami/teams/promo/MEMORY.md" ||
		w.ProjectFiles.MainInstructionsFile != ".roami/teams/promo/roles/main/AGENTS.md" ||
		w.ProjectFiles.TeamMemory != "" ||
		w.ProjectFiles.MainInstructions != "" ||
		w.ProjectFiles.TeamMemorySha256 != hashText(nil) {
		t.Fatalf("unexpected team layout metadata: %+v", w.ProjectFiles)
	}

	// Ensure legacy files and workspaces/ were NOT seeded onto disk.
	for _, legacyPath := range []string{
		filepath.Join(project, ".roami", "okr", "agents", "main.md"),
		filepath.Join(project, ".roami", "okr", "memory", "team.md"),
		filepath.Join(project, "workspaces"),
		filepath.Join(project, "materials"),
	} {
		if _, err := os.Stat(legacyPath); !os.IsNotExist(err) {
			t.Fatalf("legacy path should not be created for team layout: %s (err=%v)", legacyPath, err)
		}
	}

	// Load (Get) and Sync succeed without legacy files.
	loaded, err := s.Get("project")
	if err != nil || loaded.ProjectFiles.TeamMemoryDir != ".roami/teams/promo" || loaded.ProjectFiles.PendingChanges {
		t.Fatalf("load failed on team layout: %+v err=%v", loaded, err)
	}

	// Populate new-layout MEMORY.md and roles/main/AGENTS.md and verify Load + Save + Sync.
	teamMem := "# Promo 记忆\n\n## 现行口径与约束\n- [2026-12-21] 口径已统一。\n"
	mainSOP := "# Main 角色手册\n\n负责团队调度与复盘。\n"
	if err := os.WriteFile(filepath.Join(teamDir, "MEMORY.md"), []byte(teamMem), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(teamDir, "roles", "main"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(teamDir, "roles", "main", "AGENTS.md"), []byte(mainSOP), 0600); err != nil {
		t.Fatal(err)
	}

	loaded, err = s.Get("project")
	if err != nil ||
		loaded.ProjectFiles.TeamMemory != teamMem ||
		loaded.ProjectFiles.TeamMemorySha256 != hashText([]byte(teamMem)) ||
		loaded.ProjectFiles.MainInstructions != mainSOP {
		t.Fatalf("failed reading team layout files: %+v err=%v", loaded.ProjectFiles, err)
	}

	// Edit okr.json and Sync (Publish) again; verify legacy files still do not reappear.
	editJSON(t, filepath.Join(project, ".roami", "okr", "okr.json"), func(v map[string]any) {
		v["objective"] = "Updated promo objective"
	})
	synced, err := s.Sync("project", loaded.Revision)
	if err != nil || synced.Objective != "Updated promo objective" || synced.ProjectFiles.TeamMemoryDir != ".roami/teams/promo" {
		t.Fatalf("sync failed on team layout: %+v err=%v", synced, err)
	}
	if _, err := os.Stat(filepath.Join(project, ".roami", "okr", "agents", "main.md")); !os.IsNotExist(err) {
		t.Fatalf("sync re-seeded legacy agents/main.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, "workspaces")); !os.IsNotExist(err) {
		t.Fatalf("sync re-seeded legacy workspaces/: %v", err)
	}

	// Multi-team disambiguation via SwarmSlugResolver.
	otherDir := filepath.Join(project, ".roami", "teams", "website")
	if err := os.MkdirAll(otherDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "MEMORY.md"), []byte("# Website memory\n"), 0600); err != nil {
		t.Fatal(err)
	}
	s.SetSwarmSlugResolver(func(swarmID string) string {
		if swarmID == "sw-promo12345" {
			return "website"
		}
		return ""
	})
	resolved, err := s.Get("project")
	if err != nil || resolved.ProjectFiles.TeamMemoryDir != ".roami/teams/website" || resolved.ProjectFiles.TeamMemory != "# Website memory\n" {
		t.Fatalf("SwarmSlugResolver did not select bound team: %+v err=%v", resolved.ProjectFiles, err)
	}
}

func TestLegacyOKRLayoutRemainsCompatible(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	w, err := s.Save("project", testConfig())
	if err != nil {
		t.Fatal(err)
	}
	if w.ProjectFiles == nil ||
		w.ProjectFiles.TeamMemoryDir != ".roami/okr/memory" ||
		w.ProjectFiles.TeamMemoryFile != "memory/team.md" ||
		w.ProjectFiles.MainInstructionsFile != "agents/main.md" {
		t.Fatalf("legacy layout metadata regressed: %+v", w.ProjectFiles)
	}
	if _, err := os.Stat(filepath.Join(project, ".roami", "okr", "agents", "main.md")); err != nil {
		t.Fatalf("legacy agents/main.md missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".roami", "okr", "memory", "team.md")); err != nil {
		t.Fatalf("legacy memory/team.md missing: %v", err)
	}
}

func TestTeamLayoutDualPathMemoryWriteAppendAndEdit(t *testing.T) {
	t.Parallel()
	s, project := fileStore(t)
	teamDir := filepath.Join(project, ".roami", "teams", "promo")
	if err := os.MkdirAll(teamDir, 0700); err != nil {
		t.Fatal(err)
	}
	c := testConfig()
	c.Swarm = "sw-promo12345"
	w, err := s.Save("project", c)
	if err != nil {
		t.Fatal(err)
	}

	// WriteMemory on new layout when MEMORY.md does not exist yet.
	initial := "# Promo 记忆\n\n## 现行口径与约束\n- [2026-12-21] 初始口径。\n"
	w, err = s.WriteMemory("project", initial, w.ProjectFiles.TeamMemorySha256)
	if err != nil || w.ProjectFiles.TeamMemory != initial {
		t.Fatalf("WriteMemory failed on team layout: %v %+v", err, w)
	}
	if _, err := s.WriteMemory("project", "stale", hashText(nil)); !errors.Is(err, ErrConflict) {
		t.Fatalf("expected CAS ErrConflict, got %v", err)
	}

	// AppendMemory and AppendMemoryOnce write to .roami/teams/promo/MEMORY.md.
	w, err = s.AppendMemory("project", "- [2026-12-22] 追加条目 A。", w.ProjectFiles.TeamMemorySha256)
	if err != nil || !containsAll(w.ProjectFiles.TeamMemory, initial, "追加条目 A") {
		t.Fatalf("AppendMemory failed on team layout: %v", err)
	}
	w, err = s.AppendMemoryOnce("project", "op-append-1", "- [2026-12-23] 追加条目 B。", w.ProjectFiles.TeamMemorySha256)
	if err != nil || w.ProjectFiles.OperationReceipt == nil || !containsAll(w.ProjectFiles.TeamMemory, "追加条目 B") {
		t.Fatalf("AppendMemoryOnce failed on team layout: %v", err)
	}

	// EditMemoryOnce edits .roami/teams/promo/MEMORY.md in place.
	w, err = s.EditMemoryOnce("project", "op-edit-1", w.ProjectFiles.TeamMemorySha256, []MemoryEdit{
		{OldText: "初始口径。", NewText: "已修订口径。"},
	})
	if err != nil || !containsAll(w.ProjectFiles.TeamMemory, "已修订口径。") {
		t.Fatalf("EditMemoryOnce failed on team layout: %v", err)
	}

	// Verify disk state: new MEMORY.md updated, legacy memory/team.md never created.
	diskBody, err := os.ReadFile(filepath.Join(teamDir, "MEMORY.md"))
	if err != nil || string(diskBody) != w.ProjectFiles.TeamMemory {
		t.Fatalf("new MEMORY.md mismatch: err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(project, ".roami", "okr", "memory", "team.md")); !os.IsNotExist(err) {
		t.Fatalf("legacy memory/team.md should not be created during team layout writes: %v", err)
	}
	if entries, err := os.ReadDir(filepath.Join(project, bundleRoot, "memory", "history")); err == nil && len(entries) != 0 {
		t.Fatalf("team layout writes must not create legacy SHA history snapshots: %v", entries)
	} else if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestTeamLayoutFallbackReadAndSecurityBoundaries(t *testing.T) {
	t.Parallel()

	t.Run("gentle fallback to legacy files then write promotes to new layout", func(t *testing.T) {
		s, project := fileStore(t)
		w, err := s.Save("project", testConfig())
		if err != nil {
			t.Fatal(err)
		}
		legacyMain := "# Legacy Main\n"
		legacyMem := "# Legacy Team Memory\n"
		if err := os.WriteFile(filepath.Join(project, bundleRoot, "agents/main.md"), []byte(legacyMain), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(project, bundleRoot, "memory/team.md"), []byte(legacyMem), 0600); err != nil {
			t.Fatal(err)
		}
		// Activate .roami/teams/promo without creating new MEMORY.md or roles/main/AGENTS.md.
		teamDir := filepath.Join(project, ".roami", "teams", "promo")
		if err := os.MkdirAll(teamDir, 0700); err != nil {
			t.Fatal(err)
		}
		loaded, err := s.Get("project")
		if err != nil || loaded.ProjectFiles.TeamMemoryDir != ".roami/teams/promo" ||
			loaded.ProjectFiles.MainInstructions != legacyMain ||
			loaded.ProjectFiles.TeamMemory != legacyMem {
			t.Fatalf("gentle fallback failed: %+v err=%v", loaded, err)
		}
		// Appending promotes into .roami/teams/promo/MEMORY.md without mutating legacy memory/team.md.
		updated, err := s.AppendMemory("project", "Promoted entry", loaded.ProjectFiles.TeamMemorySha256)
		if err != nil || !containsAll(updated.ProjectFiles.TeamMemory, legacyMem, "Promoted entry") {
			t.Fatalf("promote append failed: %v", err)
		}
		if body, _ := os.ReadFile(filepath.Join(project, bundleRoot, "memory/team.md")); string(body) != legacyMem {
			t.Fatalf("legacy memory/team.md was mutated during team-layout write: %q", string(body))
		}
		if body, err := os.ReadFile(filepath.Join(teamDir, "MEMORY.md")); err != nil || string(body) != updated.ProjectFiles.TeamMemory {
			t.Fatalf("new MEMORY.md was not written: err=%v", err)
		}
		_ = w
	})

	t.Run("multi-team swarm.json teamSlug resolution, legacy fallback, and stale teamSlug overwrite", func(t *testing.T) {
		s, project := fileStore(t)
		w, err := s.Save("project", testConfig())
		if err != nil {
			t.Fatal(err)
		}
		for _, slug := range []string{"alpha", "beta"} {
			dir := filepath.Join(project, ".roami", "teams", slug)
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, "MEMORY.md"), []byte("# "+slug+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
		}
		// Multiple teams without resolver or teamSlug fall back to legacy layout.
		got, err := s.Get("project")
		if err != nil || got.ProjectFiles.TeamMemoryDir != ".roami/okr/memory" {
			t.Fatalf("expected legacy fallback for ambiguous multi-team, got %+v err=%v", got, err)
		}
		// Setting teamSlug in agents/swarm.json selects beta.
		swarmJSON := filepath.Join(project, bundleRoot, "agents/swarm.json")
		editJSON(t, swarmJSON, func(v map[string]any) { v["teamSlug"] = "beta" })
		got, err = s.Get("project")
		if err != nil || got.ProjectFiles.TeamMemoryDir != ".roami/teams/beta" || got.ProjectFiles.TeamMemory != "# beta\n" {
			t.Fatalf("expected beta via swarm.json teamSlug, got %+v err=%v", got, err)
		}
		// Stale teamSlug ("ghost") is overwritten by resolved active slug ("alpha") on Sync (P2-1).
		if err := os.RemoveAll(filepath.Join(project, ".roami", "teams", "beta")); err != nil {
			t.Fatal(err)
		}
		editJSON(t, swarmJSON, func(v map[string]any) { v["teamSlug"] = "ghost" })
		synced, err := s.Sync("project", w.Revision)
		if err != nil || synced.ProjectFiles.TeamMemoryDir != ".roami/teams/alpha" {
			t.Fatalf("sync did not resolve active alpha over stale teamSlug: %+v err=%v", synced, err)
		}
		var swarm struct {
			TeamSlug string `json:"teamSlug"`
		}
		raw, err := os.ReadFile(swarmJSON)
		if err != nil || json.Unmarshal(raw, &swarm) != nil || swarm.TeamSlug != "alpha" {
			t.Fatalf("stale teamSlug was not replaced with resolved alpha: %s err=%v", string(raw), err)
		}
	})

	t.Run("rejects symlinks and invalid resolver slugs", func(t *testing.T) {
		s, project := fileStore(t)
		c := testConfig()
		c.Swarm = "sw-sec123"
		if _, err := s.Save("project", c); err != nil {
			t.Fatal(err)
		}
		outside := t.TempDir()
		teamsPath := filepath.Join(project, ".roami", "teams")
		if err := os.Symlink(outside, teamsPath); err != nil {
			t.Fatal(err)
		}
		if _, err := s.Get("project"); err == nil {
			t.Fatal("expected error when .roami/teams is a symlink")
		}
		if err := os.Remove(teamsPath); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(teamsPath, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, filepath.Join(teamsPath, "promo")); err != nil {
			t.Fatal(err)
		}
		s.SetSwarmSlugResolver(func(string) string { return "promo" })
		if _, err := s.Get("project"); err == nil {
			t.Fatal("expected error when .roami/teams/promo is a symlink")
		}
		for _, badSlug := range []string{"../outside", "a/b", "UPPER", ".hidden"} {
			s.SetSwarmSlugResolver(func(string) string { return badSlug })
			got, err := s.Get("project")
			if err != nil || got.ProjectFiles.TeamMemoryDir != ".roami/okr/memory" {
				t.Fatalf("invalid resolver slug %q should be ignored safely: got=%+v err=%v", badSlug, got, err)
			}
		}
	})
}

func containsAll(s string, subs ...string) bool {
	for _, sub := range subs {
		if !containsSubstring(s, sub) {
			return false
		}
	}
	return true
}

func containsSubstring(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && func() bool {
		for i := 0; i <= len(s)-len(sub); i++ {
			if s[i:i+len(sub)] == sub {
				return true
			}
		}
		return false
	}())
}
