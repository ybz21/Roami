package agentexecution

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/agent/execution/fixture"
	"github.com/ybz21/Roami/internal/agent/execution/journal"
	"github.com/ybz21/Roami/internal/agent/execution/record"
	"github.com/ybz21/Roami/internal/project"
	sessmeta "github.com/ybz21/Roami/internal/session/store"
)

func TestPreparedSelectionReportsSelectedMetering(t *testing.T) {
	const key = "prepared-metering"
	known := true
	result := Result{State: "succeeded", InputStopped: &known, OutcomeKnown: &known}
	for _, scope := range []struct{ name, path string }{
		{name: "without-scope"},
		{name: "with-scope", path: "/sys/fs/cgroup/fixture.scope"},
	} {
		t.Run(scope.name, func(t *testing.T) {
			binding := SessionBinding{
				ID: "session", ProviderID: "provider", Directory: "/project",
				PID: 11, Processes: map[int]string{11: "start"}, Scope: scope.path,
			}
			receipt := Receipt{Session: binding.ID, Binding: &binding, Workspace: &Workspace{Directory: binding.Directory}}
			for _, allow := range []bool{true, false} {
				state := record.Lifecycle{
					State: "idle", Binding: binding, Executor: "claude", Model: "original", CompletedKey: key,
					SelectedModel: &record.ClaudeModelSelection{ModelSelectionSpec: record.ModelSelectionSpec{Model: "selected", AllowMetered: allow}},
				}
				spec := Spec{Key: key, Executor: state.Executor, Model: state.Model, Persistent: true, AllowMetered: !allow}
				proof, err := preparedSelection(key, spec, receipt, state, result)
				if err != nil || !proof.Ready || proof.ConfiguredModel != "selected" || proof.AllowMetered != allow {
					t.Fatalf("prepared selection = %+v, want allowMetered=%v (%v)", proof, allow, err)
				}
			}
		})
	}
}

func TestPreparedSessionReportsSelectedMetering(t *testing.T) {
	s, binding := preparedNativePane(t)
	ctx := context.Background()
	const key = "prepared-metering"
	dir, _ := s.directory(key)
	known := true
	result := Result{State: "succeeded", InputStopped: &known, OutcomeKnown: &known}
	for _, tc := range []struct {
		name  string
		allow bool
	}{{"metered", true}, {"free", false}} {
		t.Run(tc.name, func(t *testing.T) {
			allow := tc.allow
			state := record.Lifecycle{
				State: "idle", Binding: binding, Executor: "codex", Model: "original", CompletedKey: key,
				SelectedModel: &record.ClaudeModelSelection{ModelSelectionSpec: record.ModelSelectionSpec{Model: "selected", AllowMetered: allow}},
			}
			writeSettledSession(t, s, key, state, result)
			spec := Spec{Key: key, Executor: state.Executor, Model: state.Model, Persistent: true, AllowMetered: !allow}
			if err := journal.Write(filepath.Join(dir, "spec.json"), spec); err != nil {
				t.Fatal(err)
			}
			status, err := s.Status(key)
			if err != nil || status.SpecAllowMetered == nil || *status.SpecAllowMetered != allow {
				t.Fatalf("status metering = %v, want %v (%v)", status.SpecAllowMetered, allow, err)
			}
			t.Run("live-readiness", func(t *testing.T) {
				if binding.Scope == "" {
					t.Skip("native pane scope unavailable")
				}
				proof, err := s.PreparedSession(key)
				if err != nil || proof.ConfiguredModel != "selected" || proof.AllowMetered != allow {
					t.Fatalf("prepared session = %+v (%v)", proof, err)
				}
				observation, err := s.ObserveRecovery(ctx, key)
				if err != nil || observation.State != "ready" || observation.AllowMetered != allow {
					t.Fatalf("ready observation = %+v (%v)", observation, err)
				}
			})
		})
	}
}

func TestProviderRestorePreservesSelectedMeteringAndRecordsProjectImmediately(t *testing.T) {
	s, _ := preparedNativePane(t)
	ctx := context.Background()
	fakeBin := t.TempDir()
	for _, name := range []string{"roami", "codex"} {
		if err := os.WriteFile(filepath.Join(fakeBin, name), []byte("#!/bin/sh\nexec /bin/sleep 60\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", fakeBin+string(os.PathListSeparator)+os.Getenv("PATH"))
	s.Executable = filepath.Join(fakeBin, "roami")
	db, err := s.platform(ctx)
	if err != nil {
		t.Fatal(err)
	}
	store := project.NewStore(s.Runtime.DataDir, db)
	for _, name := range []string{"metered", "free"} {
		t.Run(name, func(t *testing.T) {
			allow := name == "metered"
			workspace, err := s.rememberWorkspace(Workspace{Directory: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			projectID, added := store.Add(workspace.Directory, name)
			if !added {
				t.Fatal("could not register fixture project")
			}
			home := t.TempDir()
			binding := SessionBinding{
				ID: "exec-missing-" + name, Name: "exec-missing-" + name, PID: 1073741824, ProviderID: fixture.CompletionThread,
				Directory: workspace.Directory, HostProof: sessionHostProof(), DirectoryProof: sessionDirectoryProof(workspace.Directory),
				ProviderHome: home, ProviderHomeProof: sessionDirectoryProof(home),
				Scope:     "/sys/fs/cgroup/roami-disposable-proof/roami-native-pane-00000000-0000-4000-8000-000000000001.scope",
				Processes: map[int]string{1073741824: "fixture-token"},
			}
			if !providerStopped(binding) {
				t.Skip("recorded scope proof requires Linux cgroup v2")
			}
			prior := Spec{Key: "origin-" + name, Executor: "codex", Directory: workspace.Directory, Persistent: true,
				Model: "launch-model", AllowMetered: !allow, Prompt: "original request"}
			dir, _ := s.directory(prior.Key)
			state := record.Lifecycle{State: "idle", Binding: binding, Workspace: &workspace, Executor: prior.Executor,
				Model: prior.Model, Permission: "persisted", CompletedKey: prior.Key, TurnID: "stopped-turn",
				PromptHash:    record.Hash(record.SessionPrompt(dir, prior)),
				SelectedModel: &record.ClaudeModelSelection{ModelSelectionSpec: record.ModelSelectionSpec{Model: name, AllowMetered: allow}},
			}
			result := Result{State: "succeeded", InputStopped: boolPointer(true), OutcomeKnown: boolPointer(true)}
			writeSettledSession(t, s, prior.Key, state, result)
			for file, value := range map[string]any{
				"spec.json":    prior,
				"receipt.json": Receipt{Session: binding.ID, Binding: &binding, Workspace: &workspace},
			} {
				if err := journal.Write(filepath.Join(dir, file), value); err != nil {
					t.Fatal(err)
				}
			}
			fixture.SaveCompletionRecords(t, home, fixture.CompletionRecords(binding, state.TurnID, record.SessionPrompt(dir, prior)))

			observation, err := s.ObserveRecovery(ctx, prior.Key)
			if err != nil || observation.State != "missing" || observation.ConfiguredModel != name || observation.AllowMetered != allow {
				t.Fatalf("missing observation = %+v (%v)", observation, err)
			}
			spec := Spec{Key: "restore-" + name, Executor: prior.Executor, Persistent: true, RestoreBinding: true,
				SessionID: binding.ID, ResumeFrom: prior.Key, ResumeProvider: binding.ProviderID, Model: name,
				Prompt: recoveryReadinessPrompt, TimeoutSeconds: 60}
			status, err := s.Launch(ctx, spec)
			if err != nil || status.State != "running" || status.SpecAllowMetered == nil || *status.SpecAllowMetered != allow {
				t.Fatalf("restore status = %+v (%v)", status, err)
			}
			restoredDir, _ := s.directory(spec.Key)
			var saved Spec
			if err := journal.Read(filepath.Join(restoredDir, "spec.json"), &saved); err != nil || saved.AllowMetered != allow {
				t.Fatalf("restore spec = %+v (%v)", saved, err)
			}
			if _, err := s.recheckProviderRecovery(ctx, restoredDir, saved); err != nil {
				t.Fatal(err)
			}

			meta := sessmeta.New(s.Runtime.HomeDir)
			meta.DataDir = s.Runtime.DataDir
			if row, ok := meta.Get(status.Session); !ok || row.ProjectID != projectID {
				t.Fatalf("native session metadata project = %q, want %q", row.ProjectID, projectID)
			}
		})
	}
}
