package mcode

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"syscall"
	"testing"
)

func mcodeTestDirectory(t *testing.T, parent string) string {
	t.Helper()
	dir, err := os.MkdirTemp(parent, "roami-mcode-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func setDirectoryMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func requireDirectoryMode(t *testing.T, path string, mode os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != mode {
		t.Fatalf("%s: want directory mode %04o, got %v (%v)", path, mode, info, err)
	}
}

func TestScopedProfileOnGroupWritableAncestor(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("group-writable ancestors are only supported on Linux")
	}
	for _, privateParent := range []bool{false, true} {
		name := "private group"
		if privateParent {
			name = "private parent"
		}
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			if !privateParent {
				if !soleUserPrivateGroup(uint32(os.Getegid())) {
					t.Skip("host has no verified Linux user private group")
				}
				// Exercise the private group proof without a 0700 parent masking it.
				parent = mcodeTestDirectory(t, "/tmp")
				setDirectoryMode(t, parent, 0755)
			}
			data := filepath.Join(parent, ".roami")
			if err := os.Mkdir(data, 0700); err != nil {
				t.Fatal(err)
			}
			setDirectoryMode(t, data, 0775)
			if err := EnsureScopedProfile(data); err != nil {
				t.Fatal(err)
			}
			profile := filepath.Join(data, "agents", "mcode")
			requireDirectoryMode(t, profile, 0700)
			requireDirectoryMode(t, filepath.Join(profile, "v2"), 0700)
			hooks := []byte(`{"enabled":true}`)
			if err := WriteScopedHooks(data, hooks); err != nil {
				t.Fatal(err)
			}
			if got, err := ReadPrivateFile(profile, "hooks.json", 1024); err != nil || string(got) != string(hooks) {
				t.Fatalf("hooks = %q, %v", got, err)
			}
			workspace, _ := mcodeStoreAt(t, profile, `{"turn_id":"`+sampleTurnID+`","message":{"role":"user"}}
{"turn_id":"`+sampleTurnID+`","message":{"role":"assistant","stopReason":"stop","content":[{"type":"text","text":"ok"}]}}
`)
			if got, err := Lookup(profile, sampleSessionID); err != nil || got.Directory != workspace {
				t.Fatalf("lookup = %+v, %v", got, err)
			}
			if got, err := ObserveTurn(profile, sampleSessionID, workspace, sampleTurnID); err != nil || got.Answer != "ok" {
				t.Fatalf("turn = %+v, %v", got, err)
			}
			if got, more, err := Display(profile, sampleSessionID, 0, 0, 10); err != nil || more || len(got) != 1 || got[0].Turn != sampleTurnID {
				t.Fatalf("display = %+v, more = %t, %v", got, more, err)
			}
			requireDirectoryMode(t, data, 0775)
		})
	}
}

func TestScopedProfileTightensLegacyPrivateGroupDirectories(t *testing.T) {
	if !soleUserPrivateGroup(uint32(os.Getegid())) {
		t.Skip("host has no verified Linux user private group")
	}
	for _, entry := range []struct {
		name    string
		prepare func(string) error
	}{
		{"verification", EnsureScopedProfile},
		{"hooks", func(data string) error { return WriteScopedHooks(data, []byte("fixture")) }},
	} {
		t.Run(entry.name, func(t *testing.T) {
			data := mcodeTestDirectory(t, "/tmp")
			agents := filepath.Join(data, "agents")
			store := filepath.Join(agents, "mcode", "v2")
			if err := os.MkdirAll(store, 0700); err != nil {
				t.Fatal(err)
			}
			for _, path := range []string{data, agents, filepath.Dir(store), store} {
				setDirectoryMode(t, path, 0775)
			}
			marker := filepath.Join(store, "existing")
			if err := os.WriteFile(marker, []byte("saved"), 0600); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 2; i++ {
				if err := entry.prepare(data); err != nil {
					t.Fatal(err)
				}
			}
			requireDirectoryMode(t, data, 0775)
			requireDirectoryMode(t, agents, 0700)
			requireDirectoryMode(t, filepath.Dir(store), 0700)
			requireDirectoryMode(t, store, 0700)
			if got, err := os.ReadFile(marker); err != nil || string(got) != "saved" {
				t.Fatalf("existing data = %q, %v", got, err)
			}
		})
	}
}

func TestScopedProfileTightensDirectoriesUnderPrivateParent(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("private ancestors are only supported on Linux")
	}
	for _, tc := range []struct {
		name                          string
		parent, data, agents, profile os.FileMode
		wantAgents                    os.FileMode
	}{
		{"private data directory", 0755, 0700, 0775, 0775, 0700},
		{"private data ancestor", 0700, 0755, 0775, 0775, 0700},
		{"private agents directory", 0755, 0755, 0700, 0775, 0700},
		{"tightened profile directory", 0755, 0755, 0755, 0755, 0755},
	} {
		t.Run(tc.name, func(t *testing.T) {
			for _, entry := range []struct {
				name    string
				prepare func(string) error
			}{
				{"verification", EnsureScopedProfile},
				{"hooks", func(data string) error { return WriteScopedHooks(data, []byte("fixture")) }},
			} {
				t.Run(entry.name, func(t *testing.T) {
					parent := mcodeTestDirectory(t, "/tmp")
					data := filepath.Join(parent, ".roami")
					agents := filepath.Join(data, "agents")
					profile := filepath.Join(agents, "mcode")
					store := filepath.Join(profile, "v2")
					if err := os.MkdirAll(store, 0700); err != nil {
						t.Fatal(err)
					}
					for _, path := range []string{agents, profile, store} {
						useUnverifiedGroup(t, path)
					}
					setDirectoryMode(t, parent, tc.parent)
					setDirectoryMode(t, data, tc.data)
					setDirectoryMode(t, agents, tc.agents)
					setDirectoryMode(t, profile, tc.profile)
					setDirectoryMode(t, store, 0775)
					if err := os.WriteFile(filepath.Join(profile, "config.yaml"), []byte("model: fixture\n"), 0600); err != nil {
						t.Fatal(err)
					}
					config, err := OpenScopedConfig(data)
					if err != nil {
						t.Fatal(err)
					}
					contents, err := io.ReadAll(config)
					config.Close()
					if err != nil || string(contents) != "model: fixture\n" {
						t.Fatalf("config = %q, %v", contents, err)
					}
					requireDirectoryMode(t, agents, tc.agents)
					requireDirectoryMode(t, profile, tc.profile)
					if err := entry.prepare(data); err != nil {
						t.Fatal(err)
					}
					requireDirectoryMode(t, data, tc.data)
					requireDirectoryMode(t, agents, tc.wantAgents)
					requireDirectoryMode(t, profile, 0700)
					requireDirectoryMode(t, store, 0700)
				})
			}
		})
	}
}

func TestScopedProfileRejectsUnsafeDirectories(t *testing.T) {
	const unverifiedGroup = "unverified group without a private parent"
	for _, path := range []string{".roami", ".roami/agents", ".roami/agents/mcode", ".roami/agents/mcode/v2"} {
		kinds := []string{"symlink", "world writable"}
		if path != ".roami/agents/mcode/v2" {
			kinds = append(kinds, unverifiedGroup)
		}
		for _, kind := range kinds {
			t.Run(path+"/"+kind, func(t *testing.T) {
				parent := t.TempDir()
				if kind == unverifiedGroup {
					parent = mcodeTestDirectory(t, "/tmp")
				}
				data, target := filepath.Join(parent, ".roami"), filepath.Join(parent, path)
				if err := os.MkdirAll(filepath.Join(data, "agents", "mcode", "v2"), 0700); err != nil {
					t.Fatal(err)
				}
				wantMode := os.FileMode(0777)
				switch kind {
				case "symlink":
					original := target + "-original"
					if err := os.Rename(target, original); err != nil {
						t.Fatal(err)
					}
					if err := os.Symlink(original, target); err != nil {
						t.Fatal(err)
					}
					target, wantMode = original, 0700
				case unverifiedGroup:
					for dir := filepath.Dir(target); dir != filepath.Dir(parent); dir = filepath.Dir(dir) {
						setDirectoryMode(t, dir, 0755)
					}
					useUnverifiedGroup(t, target)
					wantMode = 0775
				}
				setDirectoryMode(t, target, wantMode)
				for _, check := range []error{EnsureScopedProfile(data), WriteScopedHooks(data, nil)} {
					if !errors.Is(check, os.ErrPermission) {
						t.Fatalf("want permission error, got %v", check)
					}
				}
				requireDirectoryMode(t, target, wantMode)
			})
		}
	}
}

func useUnverifiedGroup(t *testing.T, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !soleUserPrivateGroup(info.Sys().(*syscall.Stat_t).Gid) {
		return
	}
	groups, err := os.Getgroups()
	if err != nil {
		t.Fatal(err)
	}
	for _, gid := range groups {
		if gid != os.Getegid() && os.Chown(path, -1, gid) == nil {
			return
		}
	}
	t.Skip("host has no alternate group for an unverified directory")
}

func TestPrivateParentDirectoryOnNonLinux(t *testing.T) {
	if runtime.GOOS == "linux" {
		t.Skip("exercises the non-Linux directory policy")
	}
	path := t.TempDir()
	setDirectoryMode(t, path, 0700)
	root, err := os.OpenRoot(path)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	info, err := root.Stat(".")
	if err != nil {
		t.Fatal(err)
	}
	if privateParentDirectory(root, info) {
		t.Fatal("mode bits alone must not establish a private ancestor")
	}
}
