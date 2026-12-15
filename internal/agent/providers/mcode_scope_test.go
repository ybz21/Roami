package agentproviders

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/ybz21/Roami/internal/agent/mcode"
)

func TestMCodeRejectsSymlinkedConfigPaths(t *testing.T) {
	for _, part := range []string{".minimax", ".minimax/config.yaml"} {
		t.Run(part, func(t *testing.T) {
			ctx := context.Background()
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("MINIMAX_DATA_DIR", "")
			data := t.TempDir()
			store := NewStore(data)
			input := modelInput("mcode")
			input.Name = "Roami Gateway"
			profile, err := store.Save(ctx, "mcode", "", input)
			if err != nil {
				t.Fatal(err)
			}
			initial, err := store.View(ctx, "mcode")
			if err != nil {
				t.Fatal(err)
			}
			applied, err := store.Apply(ctx, "mcode", profile.ID, initial.Revision)
			if err != nil {
				t.Fatal(err)
			}
			path := applied.ConfigPaths[0]
			original, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			victim := filepath.Join(home, part)
			target := filepath.Join(t.TempDir(), "original")
			relative, err := filepath.Rel(victim, path)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.Rename(victim, target); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink(target, victim); err != nil {
				t.Fatal(err)
			}

			_, viewErr := store.View(ctx, "mcode")
			_, applyErr := store.Apply(ctx, "mcode", profile.ID, applied.Revision)
			_, restoreErr := store.Restore(ctx, "mcode", applied.Revision)
			_, officialErr := store.UseOfficial(ctx, "mcode", applied.Revision)
			_, sourcesErr := store.LocalSources(ctx, "mcode")
			refreshErr := store.RefreshGatewayModels(ctx, input.BaseURL, []ModelOption{{ID: "added", Name: "Added"}})
			for method, err := range map[string]error{
				"View": viewErr, "Apply": applyErr, "Restore": restoreErr, "UseOfficial": officialErr,
				"LocalSources": sourcesErr, "RefreshGatewayModels": refreshErr,
			} {
				if !errors.Is(err, errConfigPathInvalid) {
					t.Errorf("%s: expected AGENT_CONFIG_PATH_INVALID, got %v", method, err)
				}
			}
			if got, err := os.Readlink(victim); err != nil || got != target {
				t.Fatalf("symlink changed: %q, %v", got, err)
			}
			if raw, err := os.ReadFile(filepath.Join(target, relative)); err != nil || !bytes.Equal(raw, original) {
				t.Fatalf("symlink target changed: %v", err)
			}
		})
	}
}

func TestMCodeApplyPreparesProfileForLifecycle(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{"user private group", 0775},
		{"readable directory", 0755},
		{"world writable", 0777},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := context.Background()
			parent := t.TempDir()
			if tc.mode == 0775 {
				probe := filepath.Join(parent, "probe", ".minimax")
				if err := os.MkdirAll(filepath.Dir(probe), 0700); err != nil {
					t.Fatal(err)
				}
				if err := mcode.EnsureProfile(probe); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(probe, 0775); err != nil {
					t.Fatal(err)
				}
				if err := mcode.EnsureProfile(probe); errors.Is(err, os.ErrPermission) {
					t.Skip("host has no verified Linux user private group")
				} else if err != nil {
					t.Fatal(err)
				}
			}
			home := filepath.Join(parent, "user")
			if err := os.MkdirAll(home, 0700); err != nil {
				t.Fatal(err)
			}
			t.Setenv("HOME", home)
			t.Setenv("MINIMAX_DATA_DIR", "")
			data := filepath.Join(parent, ".roami")
			store := NewStore(data)
			path, err := store.mcodeConfigPath()
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Dir(path)
			v2 := filepath.Join(dir, "v2")
			if err := os.MkdirAll(v2, 0700); err != nil {
				t.Fatal(err)
			}
			const original = "logLevel: debug\n"
			if err := os.WriteFile(path, []byte(original), 0644); err != nil {
				t.Fatal(err)
			}
			profile, err := store.Save(ctx, "mcode", "", modelInput("mcode"))
			if err != nil {
				t.Fatal(err)
			}
			view, err := store.View(ctx, "mcode")
			if err != nil {
				t.Fatal(err)
			}

			if tc.mode == 0775 {
				if err := os.Chmod(home, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			for _, directory := range []string{dir, v2} {
				if err := os.Chmod(directory, tc.mode); err != nil {
					t.Fatal(err)
				}
			}
			if tc.mode != 0777 {
				legacy, err := store.View(ctx, "mcode")
				if err != nil || legacy.Revision != view.Revision {
					t.Fatalf("view could not read the legacy profile: %+v, %v", legacy, err)
				}
				assertMCodeMode(t, dir, tc.mode)
				assertMCodeMode(t, v2, tc.mode)
			}
			applied, err := store.Apply(ctx, "mcode", profile.ID, view.Revision)
			if tc.mode == 0777 {
				if !errors.Is(err, errConfigPathInvalid) {
					t.Fatalf("accepted world-writable profile: %v", err)
				}
				assertMCodeMode(t, dir, 0777)
				assertMCodeMode(t, v2, 0777)
				assertMCodeMode(t, path, 0644)
				if raw, err := os.ReadFile(path); err != nil || string(raw) != original {
					t.Fatalf("unsafe profile was changed: %v", err)
				}
				return
			}
			if err != nil || applied.ActiveID != profile.ID {
				t.Fatalf("apply: %+v, %v", applied, err)
			}
			assertMCodeMode(t, dir, 0700)
			assertMCodeMode(t, v2, 0700)
			assertMCodeMode(t, path, 0600)
			if tc.mode == 0775 {
				assertMCodeMode(t, home, 0775)
			}
			hooks := []byte(`{"hooks":{}}`)
			if err := mcode.WriteProfileHooks(dir, hooks); err != nil {
				t.Fatal(err)
			}
			if raw, err := mcode.ReadPrivateFile(dir, "hooks.json", 1024); err != nil || !bytes.Equal(raw, hooks) {
				t.Fatalf("hooks inaccessible after Apply: %v", err)
			}
		})
	}
}

func TestMCodeRecoveryRejectsLinkAndRestoresPrivateConfig(t *testing.T) {
	ctx := context.Background()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("MINIMAX_DATA_DIR", "")
	store := NewStore(t.TempDir())
	path, err := store.mcodeConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	const original = "logLevel: debug\n"
	if err := writePrivate(path, []byte(original)); err != nil {
		t.Fatal(err)
	}
	before, err := store.loadNative(ctx, "mcode")
	if err != nil {
		t.Fatal(err)
	}
	after, err := before.render([]field{{Document: "config", Path: []string{"defaultModel"}, Value: jsonValue("fixture-model")}})
	if err != nil {
		t.Fatal(err)
	}
	journal := applyJournal{ID: "12345678901234567890123456789012", Before: before.Documents, After: after.Documents}
	pending := filepath.Join(store.root, "pending-apply.json")
	if err := writePrivate(pending, jsonValue(journal)); err != nil {
		t.Fatal(err)
	}

	target := filepath.Join(filepath.Dir(path), "interrupted.yaml")
	expected := after.Documents[0].Data
	if err := os.WriteFile(target, expected, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Base(target), path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.View(ctx, "mcode"); err == nil || err.Error() != "AGENT_CONFIG_RECOVERY_REQUIRED" {
		t.Fatalf("recovery accepted a symlink inside the profile: %v", err)
	}
	if raw, err := os.ReadFile(target); err != nil || !bytes.Equal(raw, expected) {
		t.Fatalf("recovery changed the target: %v", err)
	}
	if err := os.Rename(target, path); err != nil {
		t.Fatal(err)
	}
	if _, err := store.View(ctx, "mcode"); err != nil {
		t.Fatal(err)
	}
	assertMCodeMode(t, path, 0600)
	if raw, err := os.ReadFile(path); err != nil || string(raw) != original {
		t.Fatalf("interrupted write was not rolled back: %v", err)
	}
	if _, err := os.Lstat(pending); !os.IsNotExist(err) {
		t.Fatalf("pending journal remained after successful rollback: %v", err)
	}
}

func assertMCodeMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if info, err := os.Lstat(path); err != nil || info.Mode().Perm() != mode {
		t.Fatalf("%s: want %04o, got %v (%v)", path, mode, info, err)
	}
}
