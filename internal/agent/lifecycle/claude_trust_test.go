package agentlifecycle

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestInheritClaudeWorktreeTrustPreservesConfig(t *testing.T) {
	root := claudeTrustTestDirectory(t)
	repo, worktree := filepath.Join(root, "repo"), filepath.Join(root, "checkout")
	if err := os.MkdirAll(filepath.Join(repo, "worktree"), 0700); err != nil {
		t.Fatal(err)
	}
	repoAlias, canonicalWorktree := filepath.Join(root, "repo-alias"), filepath.Join(repo, "worktree")
	if err := os.Symlink(repo, repoAlias); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(canonicalWorktree, worktree); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(root, ".claude.json")
	initial := fmt.Sprintf(`{"numStartups": 12345678901234567890, "oauthAccount": { "id": "<account>" , "flags": [1,  2] },
		"future": { "value" : "\u0061" }, "projects": {%q: { "hasTrustDialogAccepted": true, "counter": 1 },
		"/other": { "text" : "<keep>", "list": [ 1, 2 ] }, %q: {"hasTrustDialogAccepted": false, "setting": [ true,  false ]}}}`,
		repo, worktree)
	writeClaudeTrustTestConfig(t, configPath, initial)
	if err := inheritClaudeWorktreeTrustAt(configPath, repoAlias, worktree); err != nil {
		t.Fatal(err)
	}
	updated, projects := readClaudeTrustTestConfig(t, configPath)
	var original, originalProjects map[string]json.RawMessage
	if err := json.Unmarshal([]byte(initial), &original); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(original["projects"], &originalProjects); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"numStartups", "oauthAccount", "future"} {
		if !bytes.Equal(updated[key], original[key]) {
			t.Errorf("config %s changed from %s to %s", key, original[key], updated[key])
		}
	}
	for _, key := range []string{repo, "/other"} {
		if !bytes.Equal(projects[key], originalProjects[key]) {
			t.Errorf("project %s changed from %s to %s", key, originalProjects[key], projects[key])
		}
	}
	for _, path := range []string{worktree, canonicalWorktree} {
		var project map[string]json.RawMessage
		if err := json.Unmarshal(projects[path], &project); err != nil || string(project[claudeTrustField]) != "true" {
			t.Fatalf("worktree %s is missing trust: %s (%v)", path, projects[path], err)
		}
		if path == worktree && string(project["setting"]) != `[ true,  false ]` {
			t.Errorf("existing worktree setting changed: %s", project["setting"])
		}
	}
	if info, err := os.Stat(configPath); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Errorf("expected config mode 0600: %v (%v)", info, err)
	}
}

func TestInheritClaudeWorktreeTrustNoOp(t *testing.T) {
	for _, test := range []struct {
		name, repoFields, worktreeFields string
	}{
		{name: "false", repoFields: `{"hasTrustDialogAccepted": false}`, worktreeFields: `{}`},
		{name: "missing", repoFields: `{}`, worktreeFields: `{}`},
		{name: "string", repoFields: `{"hasTrustDialogAccepted": "true"}`, worktreeFields: `{}`},
		{name: "other field", repoFields: `{"HasTrustDialogAccepted": true}`, worktreeFields: `{}`},
		{name: "already trusted", repoFields: `{"hasTrustDialogAccepted": true}`, worktreeFields: `{"hasTrustDialogAccepted": true}`},
	} {
		t.Run(test.name, func(t *testing.T) {
			root := claudeTrustTestDirectory(t)
			path, repo, worktree := filepath.Join(root, ".claude.json"), filepath.Join(root, "repo"), filepath.Join(root, "worktree")
			initial := fmt.Sprintf(`{ "projects": {%q: %s, %q: %s, "/unrelated": {"hasTrustDialogAccepted": true}} }`, repo, test.repoFields, worktree, test.worktreeFields)
			writeClaudeTrustTestConfig(t, path, initial)
			before := stampClaudeTrustTestConfig(t, path)
			if err := inheritClaudeWorktreeTrustAt(path, repo, worktree); err != nil {
				t.Fatal(err)
			}
			assertClaudeTrustConfigUnchanged(t, path, initial, before)
		})
	}
}

func TestInheritClaudeWorktreeTrustUnusableConfig(t *testing.T) {
	root := claudeTrustTestDirectory(t)
	path, repo, worktree := filepath.Join(root, ".claude.json"), filepath.Join(root, "repo"), filepath.Join(root, "worktree")
	if err := inheritClaudeWorktreeTrustAt(path, repo, worktree); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing config was created: %v", err)
	}
	target := filepath.Join(root, "real-config")
	initial := fmt.Sprintf(`{"projects": {%q: {"hasTrustDialogAccepted": true}}}`, repo)
	writeClaudeTrustTestConfig(t, target, initial)
	before := stampClaudeTrustTestConfig(t, target)
	if err := os.Symlink(target, path); err != nil {
		t.Fatal(err)
	}
	if err := inheritClaudeWorktreeTrustAt(path, repo, worktree); err != nil {
		t.Fatal(err)
	}
	if destination, err := os.Readlink(path); err != nil || destination != target {
		t.Fatalf("symlink changed: %q (%v)", destination, err)
	}
	assertClaudeTrustConfigUnchanged(t, target, initial, before)
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{`{"projects":`, `{"projects": true}`} {
		writeClaudeTrustTestConfig(t, path, raw)
		before := stampClaudeTrustTestConfig(t, path)
		_ = inheritClaudeWorktreeTrustAt(path, repo, worktree)
		assertClaudeTrustConfigUnchanged(t, path, raw, before)
	}
	writeClaudeTrustTestConfig(t, path, initial)
	if err := os.Truncate(path, claudeTrustMaxBytes+1); err != nil {
		t.Fatal(err)
	}
	if err := inheritClaudeWorktreeTrustAt(path, repo, worktree); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Size() != claudeTrustMaxBytes+1 {
		t.Fatalf("oversized config changed: %v (%v)", info, err)
	}
}

func TestInheritClaudeWorktreeTrustPathValidation(t *testing.T) {
	root := claudeTrustTestDirectory(t)
	path, repo := filepath.Join(root, ".claude.json"), filepath.Join(root, "repo")
	initial := fmt.Sprintf(`{"projects": {%q: {"hasTrustDialogAccepted": true}}}`, repo)
	writeClaudeTrustTestConfig(t, path, initial)
	before := stampClaudeTrustTestConfig(t, path)
	for _, dirs := range [][2]string{{"repo", root}, {repo, "checkout"}, {repo, repo + string(filepath.Separator) + "."}} {
		if err := inheritClaudeWorktreeTrustAt(path, dirs[0], dirs[1]); err == nil {
			t.Errorf("accepted invalid paths %q", dirs)
		}
	}
	assertClaudeTrustConfigUnchanged(t, path, initial, before)
}

func TestInheritClaudeWorktreeTrustConfigDirectory(t *testing.T) {
	home, profile := claudeTrustTestDirectory(t), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	defaultConfig, profileConfig := filepath.Join(home, ".claude.json"), filepath.Join(profile, ".claude.json")
	repo, worktree := filepath.Join(home, "repo"), filepath.Join(home, "worktree")
	initial := fmt.Sprintf(`{"projects": {%q: {"hasTrustDialogAccepted": true}}}`, repo)
	writeClaudeTrustTestConfig(t, defaultConfig, initial)
	before := stampClaudeTrustTestConfig(t, defaultConfig)
	t.Setenv("CLAUDE_CONFIG_DIR", profile)
	if err := InheritClaudeWorktreeTrust(repo, worktree); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(profileConfig); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing profile config was created: %v", err)
	}
	writeClaudeTrustTestConfig(t, profileConfig, initial)
	if err := InheritClaudeWorktreeTrust(repo, worktree); err != nil {
		t.Fatal(err)
	}
	_, projects := readClaudeTrustTestConfig(t, profileConfig)
	if string(projects[worktree]) != string(encodeClaudeTrustObject(map[string]json.RawMessage{claudeTrustField: json.RawMessage("true")})) {
		t.Fatalf("custom profile did not inherit trust: %s", projects[worktree])
	}
	assertClaudeTrustConfigUnchanged(t, defaultConfig, initial, before)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	if err := InheritClaudeWorktreeTrust(repo, worktree); err != nil {
		t.Fatal(err)
	}
	_, projects = readClaudeTrustTestConfig(t, defaultConfig)
	if projects[worktree] == nil {
		t.Fatal("default config did not inherit trust")
	}
}

func TestInheritClaudeWorktreeTrustConcurrent(t *testing.T) {
	root := claudeTrustTestDirectory(t)
	config, aliasDir := filepath.Join(root, ".claude.json"), filepath.Join(t.TempDir(), "config")
	if err := os.Symlink(root, aliasDir); err != nil {
		t.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	writeClaudeTrustTestConfig(t, config, fmt.Sprintf(`{"projects": {%q: {"hasTrustDialogAccepted": true}}}`, repo))
	const count = 8
	done := make(chan error, count)
	start := make(chan struct{})
	paths := make([]string, count)
	for i := range paths {
		paths[i] = filepath.Join(root, fmt.Sprintf("worktree-%d", i))
		configPath := config
		if i%2 == 1 {
			configPath = filepath.Join(aliasDir, ".claude.json")
		}
		go func(path string) {
			<-start
			done <- inheritClaudeWorktreeTrustAt(configPath, repo, path)
		}(paths[i])
	}
	close(start)
	for range paths {
		if err := <-done; err != nil {
			t.Error(err)
		}
	}
	_, projects := readClaudeTrustTestConfig(t, config)
	if len(projects) != count+1 {
		t.Errorf("expected %d project entries, got %d", count+1, len(projects))
	}
	for _, path := range paths {
		var project map[string]bool
		if err := json.Unmarshal(projects[path], &project); err != nil || !project[claudeTrustField] {
			t.Errorf("worktree %s is missing trust: %s (%v)", path, projects[path], err)
		}
	}
}

func claudeTrustTestDirectory(t *testing.T) string {
	t.Helper()
	root, lockDir := t.TempDir(), t.TempDir()
	t.Setenv("TMPDIR", lockDir)
	t.Setenv("TMP", lockDir)
	t.Setenv("TEMP", lockDir)
	return root
}

func writeClaudeTrustTestConfig(t *testing.T, path, raw string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
}

func readClaudeTrustTestConfig(t *testing.T, path string) (config, projects map[string]json.RawMessage) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(raw, &config); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(config["projects"], &projects); err != nil {
		t.Fatal(err)
	}
	return config, projects
}

func stampClaudeTrustTestConfig(t *testing.T, path string) os.FileInfo {
	t.Helper()
	stamp := time.Unix(1600000000, 0)
	if err := os.Chtimes(path, stamp, stamp); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info
}

func assertClaudeTrustConfigUnchanged(t *testing.T, path, initial string, before os.FileInfo) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != initial {
		t.Fatalf("config changed: %s (%v)", raw, err)
	}
	after, err := os.Stat(path)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatalf("config was rewritten: %v (%v)", after, err)
	}
}
