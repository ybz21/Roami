package agentlifecycle

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/ybz21/Roami/internal/filelock"
	"github.com/ybz21/Roami/internal/fsguard"
)

const (
	claudeTrustField    = "hasTrustDialogAccepted"
	claudeTrustMaxBytes = 16 << 20
)

// InheritClaudeWorktreeTrust copies existing directory trust to a caller-verified worktree.
func InheritClaudeWorktreeTrust(repoDir, worktreeDir string) error {
	configDir := os.Getenv("CLAUDE_CONFIG_DIR")
	if !filepath.IsAbs(configDir) {
		var err error
		configDir, err = os.UserHomeDir()
		if err != nil {
			return err
		}
		if !filepath.IsAbs(configDir) {
			return errors.New("Claude config directory must be absolute")
		}
	}
	return inheritClaudeWorktreeTrustAt(filepath.Join(configDir, ".claude.json"), repoDir, worktreeDir)
}

func inheritClaudeWorktreeTrustAt(configPath, repoDir, worktreeDir string) error {
	if !filepath.IsAbs(repoDir) || !filepath.IsAbs(worktreeDir) || filepath.Clean(repoDir) == filepath.Clean(worktreeDir) {
		return errors.New("Claude trust inheritance requires distinct absolute paths")
	}
	// Resolve directory aliases for locking without following a symlink at the config file itself.
	configDir, err := filepath.EvalSymlinks(filepath.Dir(configPath))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	configPath = filepath.Join(configDir, filepath.Base(configPath))
	info, err := os.Lstat(configPath)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !eligibleClaudeTrustConfig(info)) {
		return nil
	}
	if err != nil {
		return err
	}
	lockPath := filepath.Join(os.TempDir(), fmt.Sprintf("roami-claude-trust-%x.lock", sha256.Sum256([]byte(configPath))))
	lock, err := fsguard.OpenNoFollow(lockPath, true, true, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	lockInfo, err := lock.Stat()
	if err != nil {
		return err
	}
	if !lockInfo.Mode().IsRegular() || !fsguard.OwnedByCurrentUser(lockInfo) {
		return errors.New("invalid Claude trust lock file")
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	unlock, err := filelock.LockContext(ctx, lock, false)
	if err != nil {
		return err
	}
	defer unlock()

	info, err = os.Lstat(configPath)
	if errors.Is(err, os.ErrNotExist) || (err == nil && !eligibleClaudeTrustConfig(info)) {
		return nil
	}
	if err != nil {
		return err
	}
	config, err := readClaudeTrustConfig(configPath, info)
	if err != nil || config == nil || config["projects"] == nil {
		return err
	}
	var projects map[string]json.RawMessage
	if err := json.Unmarshal(config["projects"], &projects); err != nil {
		return err
	}
	parents := claudeTrustPaths(repoDir)
	worktrees := claudeTrustPaths(worktreeDir)
	if slices.Contains(parents, worktrees[len(worktrees)-1]) || !slices.ContainsFunc(parents, func(path string) bool {
		var project map[string]json.RawMessage
		return json.Unmarshal(projects[path], &project) == nil && string(project[claudeTrustField]) == "true"
	}) {
		return nil
	}
	changed := false
	for _, path := range worktrees {
		project := make(map[string]json.RawMessage)
		if raw, exists := projects[path]; exists {
			if err := json.Unmarshal(raw, &project); err != nil {
				return err
			}
			if project == nil {
				project = make(map[string]json.RawMessage)
			}
		}
		if string(project[claudeTrustField]) == "true" {
			continue
		}
		project[claudeTrustField] = json.RawMessage("true")
		projects[path] = encodeClaudeTrustObject(project)
		changed = true
	}
	if !changed {
		return nil
	}
	config["projects"] = encodeClaudeTrustObject(projects)
	return writeClaudeTrustConfig(configPath, info, encodeClaudeTrustObject(config))
}

func claudeTrustPaths(path string) []string {
	path = filepath.Clean(path)
	if canonical, err := filepath.EvalSymlinks(path); err == nil && filepath.IsAbs(canonical) && canonical != path {
		return []string{path, canonical}
	}
	return []string{path}
}

func eligibleClaudeTrustConfig(info os.FileInfo) bool {
	return info.Mode().IsRegular() && info.Size() <= claudeTrustMaxBytes
}

func readClaudeTrustConfig(path string, expected os.FileInfo) (map[string]json.RawMessage, error) {
	f, err := fsguard.OpenReadNoFollow(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !eligibleClaudeTrustConfig(opened) || !os.SameFile(expected, opened) {
		return nil, errors.New("Claude config changed before reading")
	}
	raw, err := io.ReadAll(io.LimitReader(f, claudeTrustMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > claudeTrustMaxBytes {
		return nil, nil
	}
	var config map[string]json.RawMessage
	if err := json.Unmarshal(raw, &config); err != nil {
		return nil, err
	}
	return config, nil
}

// json.Marshal compacts RawMessage values, including unrelated config and project entries.
func encodeClaudeTrustObject(fields map[string]json.RawMessage) []byte {
	data := []byte{'{'}
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		if len(data) > 1 {
			data = append(data, ',')
		}
		quoted, _ := json.Marshal(key)
		data = append(data, '\n', ' ', ' ')
		data = append(data, quoted...)
		data = append(data, ':', ' ')
		data = append(data, fields[key]...)
	}
	return append(data, '\n', '}')
}

func writeClaudeTrustConfig(path string, original os.FileInfo, data []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".claude.json.roami-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		return err
	}
	if err := tmp.Chmod(original.Mode().Perm()); err != nil {
		return err
	}
	if err := tmp.Sync(); err != nil {
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	// Claude Code may update its config without taking Roami's lock.
	current, err := os.Lstat(path)
	if err != nil || current.Mode() != original.Mode() || !os.SameFile(original, current) ||
		current.Size() != original.Size() || !current.ModTime().Equal(original.ModTime()) {
		return errors.New("Claude config changed before replacement")
	}
	return os.Rename(tmp.Name(), path)
}
