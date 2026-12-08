package agentlifecycle

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStableHookExecutable(t *testing.T) {
	for _, candidate := range []string{"current", "different binary", "no stable path", "home bin", "path", "group-writable path", "world-writable path"} {
		t.Run(candidate, func(t *testing.T) {
			root := t.TempDir()
			home := filepath.Join(root, "home")
			path := filepath.Join(root, "path")
			t.Setenv("HOME", home)
			t.Setenv("PATH", path)
			v1 := filepath.Join(root, "releases", "v1")
			v2 := filepath.Join(root, "releases", "v2")
			executable := writeHookExecutable(t, v1)
			other := writeHookExecutable(t, v2)
			current := filepath.Join(root, "current")
			want := executable
			switch candidate {
			case "current":
				linkHookExecutable(t, v1, current)
				linkHookExecutable(t, executable, filepath.Join(home, ".local", "bin", "roami"))
				want = filepath.Join(current, "bin", "roami")
			case "different binary":
				linkHookExecutable(t, v2, current)
				linkHookExecutable(t, other, filepath.Join(home, ".local", "bin", "roami"))
				linkHookExecutable(t, other, filepath.Join(path, "roami"))
			case "home bin":
				want = filepath.Join(home, ".local", "bin", "roami")
				linkHookExecutable(t, executable, want)
			case "path":
				want = filepath.Join(path, "roami")
				linkHookExecutable(t, executable, want)
			case "group-writable path", "world-writable path":
				linkHookExecutable(t, executable, filepath.Join(path, "roami"))
				mode := os.FileMode(0720)
				if candidate == "world-writable path" {
					mode = 0702
				}
				if err := os.Chmod(path, mode); err != nil {
					t.Fatal(err)
				}
			}
			if got := stableHookExecutable(executable); got != want {
				t.Fatalf("stableHookExecutable = %q, want %q", got, want)
			}
		})
	}
}

func TestResidentHooksKeepWorkingAfterReleaseReplacement(t *testing.T) {
	root := t.TempDir()
	v1 := filepath.Join(root, "releases", "v1")
	v2 := filepath.Join(root, "releases", "v2")
	current := filepath.Join(root, "current")
	stable := filepath.Join(current, "bin", "roami")
	options := fixtureOptions(t, map[string]any{})
	options.Executable = writeHookExecutable(t, v1)
	newExecutable := writeHookExecutable(t, v2)
	linkHookExecutable(t, v1, current)
	for provider, prepare := range map[string]func(context.Context, SessionOptions) ([]string, error){"claude": PrepareClaude, "codex": PrepareCodex} {
		args, err := prepare(context.Background(), options)
		if err != nil {
			t.Fatal(err)
		}
		stableReferenceCount := 11
		if provider == "codex" {
			stableReferenceCount = 8
		}
		if command := strings.Join(args, " "); strings.Count(command, stable) != stableReferenceCount || strings.Contains(command, options.Executable) {
			t.Fatalf("%s launch did not use the stable path for every callback: %v", provider, args)
		}
	}
	if err := os.Remove(current); err != nil {
		t.Fatal(err)
	}
	linkHookExecutable(t, v2, current)
	if err := os.Remove(options.Executable); err != nil {
		t.Fatal(err)
	}
	if got, err := filepath.EvalSymlinks(stable); err != nil || got != newExecutable {
		t.Fatalf("installed callback no longer resolves: %q %v", got, err)
	}
}

func writeHookExecutable(t *testing.T, release string) string {
	t.Helper()
	executable := filepath.Join(release, "bin", "roami")
	if err := os.MkdirAll(filepath.Dir(executable), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(executable, []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	return executable
}

func linkHookExecutable(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
}
