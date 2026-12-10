package sdk

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrWorkspaceNotFound = errors.New("WORKSPACE_NOT_FOUND")
	ErrReadOnlyWorkspace = errors.New("WORKSPACE_READ_ONLY")
)

// WorkspaceRequest describes how to establish an SDK session's working directory and mounted folders.
type WorkspaceRequest struct {
	Mode        string             `json:"mode"` // "path" | "upload" | "worktree"
	Path        string             `json:"path,omitempty"`
	AllowCreate bool               `json:"allowCreate,omitempty"`
	RepoPath    string             `json:"repoPath,omitempty"`
	BaseBranch  string             `json:"baseBranch,omitempty"`
	Branch      string             `json:"branch,omitempty"`
	Files       []VirtualFileEntry `json:"files,omitempty"`
	Folders     []FolderMount      `json:"folders,omitempty"`
}

// WorkspaceRecord tracks a materialized or bound SDK workspace and its mounted folders.
type WorkspaceRecord struct {
	ID         string        `json:"id"`
	Mode       string        `json:"mode"`
	Workdir    string        `json:"workdir"`
	Branch     string        `json:"branch,omitempty"`
	Ephemeral  bool          `json:"ephemeral"`
	ReadOnly   bool          `json:"readOnly"`
	Folders    []FolderMount `json:"folders"`
	CreatedAt  time.Time     `json:"createdAt"`
	TotalBytes int64         `json:"totalBytes"`
}

// WorkspaceFileInfo represents a file entry inside a jailed workspace listing.
type WorkspaceFileInfo struct {
	Path  string `json:"path"`
	IsDir bool   `json:"isDir"`
	Size  int64  `json:"size"`
}

// WorkspaceStore manages ephemeral and bound SDK workspaces with strict directory isolation.
type WorkspaceStore struct {
	dataDir string
	mu      sync.RWMutex
	records map[string]*WorkspaceRecord
}

func NewWorkspaceStore(dataDir string) *WorkspaceStore {
	return &WorkspaceStore{
		dataDir: dataDir,
		records: make(map[string]*WorkspaceRecord),
	}
}

func newWorkspaceID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "ws_" + hex.EncodeToString(b)
}

// Create validates and materializes a workspace according to mode (path / upload / worktree) and policy.
func (s *WorkspaceStore) Create(req WorkspaceRequest, policy Policy) (*WorkspaceRecord, error) {
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		if req.Path != "" {
			mode = "path"
		} else {
			mode = "upload"
		}
	}

	wsID := newWorkspaceID()
	rec := &WorkspaceRecord{
		ID:        wsID,
		Mode:      mode,
		ReadOnly:  policy.ReadOnly,
		CreatedAt: time.Now().UTC(),
		Folders:   make([]FolderMount, 0, len(req.Folders)),
	}

	switch mode {
	case "path":
		resolved, err := ValidatePathWithinRoots(req.Path, policy.AllowedRoots)
		if err != nil {
			return nil, err
		}
		if st, err := os.Stat(resolved); err != nil {
			if errors.Is(err, os.ErrNotExist) && req.AllowCreate && !policy.ReadOnly {
				if mkErr := os.MkdirAll(resolved, 0o755); mkErr != nil {
					return nil, mkErr
				}
			} else {
				return nil, err
			}
		} else if !st.IsDir() {
			return nil, fmt.Errorf("not a directory: %s", resolved)
		}
		rec.Workdir = resolved

	case "upload":
		if !policy.AllowCreateEphemeral {
			return nil, fmt.Errorf("%w: ephemeral upload workspaces disabled", ErrForbiddenPath)
		}
		dir := filepath.Join(s.dataDir, "sdk-workspaces", wsID, "workdir")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		written, err := writeVirtualFiles(dir, req.Files, policy.MaxUploadBytes)
		if err != nil {
			_ = os.RemoveAll(filepath.Dir(dir))
			return nil, err
		}
		rec.Workdir = dir
		rec.Ephemeral = true
		rec.TotalBytes = written

	case "worktree":
		if !policy.AllowWorktree {
			return nil, fmt.Errorf("%w: worktree mode disabled by policy", ErrForbiddenPath)
		}
		repoPath := strings.TrimSpace(req.RepoPath)
		if repoPath == "" {
			repoPath = strings.TrimSpace(req.Path)
		}
		resolved, err := ValidatePathWithinRoots(repoPath, policy.AllowedRoots)
		if err != nil {
			return nil, err
		}
		rec.Workdir = resolved
		rec.Branch = req.Branch

	default:
		return nil, fmt.Errorf("unsupported workspace mode %q", req.Mode)
	}

	// Materialize or validate mounted context folders.
	for idx, f := range req.Folders {
		alias := strings.TrimSpace(f.Alias)
		if alias == "" {
			alias = fmt.Sprintf("folder-%d", idx+1)
		}
		if !ValidateName(alias) {
			return nil, fmt.Errorf("%w: invalid folder alias %q", ErrInvalidVirtualPath, alias)
		}
		access := strings.ToLower(strings.TrimSpace(f.Access))
		if access != "rw" {
			access = "ro"
		}
		if policy.ReadOnly {
			access = "ro"
		}
		mount := FolderMount{
			ID:     f.ID,
			Alias:  alias,
			Type:   f.Type,
			Path:   f.Path,
			Access: access,
			Locked: f.Locked,
		}
		if mount.ID == "" {
			mount.ID = fmt.Sprintf("fld_%d", idx+1)
		}
		switch strings.ToLower(strings.TrimSpace(f.Type)) {
		case "", "path":
			mount.Type = "path"
			resolved, err := ValidatePathWithinRoots(f.Path, policy.AllowedRoots)
			if err != nil {
				return nil, err
			}
			mount.RealDir = resolved
		case "virtual":
			mountDir := filepath.Join(s.dataDir, "sdk-workspaces", wsID, "mounts", alias)
			if err := os.MkdirAll(mountDir, 0o700); err != nil {
				return nil, err
			}
			written, err := writeVirtualFiles(mountDir, f.Files, policy.MaxUploadBytes-rec.TotalBytes)
			if err != nil {
				return nil, err
			}
			rec.TotalBytes += written
			mount.RealDir = mountDir
		default:
			return nil, fmt.Errorf("unsupported folder mount type %q", f.Type)
		}
		rec.Folders = append(rec.Folders, mount)
	}

	s.mu.Lock()
	s.records[wsID] = rec
	s.mu.Unlock()
	return rec, nil
}

func (s *WorkspaceStore) Get(id string) (*WorkspaceRecord, bool) {
	s.mu.RLock()
	rec, ok := s.records[id]
	s.mu.RUnlock()
	if !ok {
		return nil, false
	}
	cp := *rec
	cp.Folders = append([]FolderMount(nil), rec.Folders...)
	return &cp, true
}

// ListFiles returns a flat relative listing of files inside the workspace workdir (max 500 entries).
func (s *WorkspaceStore) ListFiles(id string) ([]WorkspaceFileInfo, error) {
	rec, ok := s.Get(id)
	if !ok {
		return nil, ErrWorkspaceNotFound
	}
	out := make([]WorkspaceFileInfo, 0, 32)
	err := filepath.WalkDir(rec.Workdir, func(p string, d os.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if p == rec.Workdir {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			switch name {
			case ".git", "node_modules", ".roami-mounts", ".venv", "venv", ".pytest_cache", "__pycache__", ".mypy_cache", ".ruff_cache", ".cache", "dist", ".next":
				return filepath.SkipDir
			}
		}
		rel, err := filepath.Rel(rec.Workdir, p)
		if err != nil {
			return nil
		}
		var sz int64
		if info, err := d.Info(); err == nil {
			sz = info.Size()
		}
		out = append(out, WorkspaceFileInfo{
			Path:  filepath.ToSlash(rel),
			IsDir: d.IsDir(),
			Size:  sz,
		})
		if len(out) >= 500 {
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// PutFiles writes incremental virtual files into a writable workspace.
func (s *WorkspaceStore) PutFiles(id string, files []VirtualFileEntry, maxBytes int64) (int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rec, ok := s.records[id]
	if !ok {
		return 0, ErrWorkspaceNotFound
	}
	if rec.ReadOnly {
		return 0, ErrReadOnlyWorkspace
	}
	remaining := maxBytes
	if remaining > 0 {
		remaining = maxBytes - rec.TotalBytes
		if remaining <= 0 {
			return 0, ErrUploadTooLarge
		}
	}
	written, err := writeVirtualFiles(rec.Workdir, files, remaining)
	if err != nil {
		return 0, err
	}
	rec.TotalBytes += written
	return written, nil
}

func writeVirtualFiles(root string, files []VirtualFileEntry, maxBytes int64) (int64, error) {
	var total int64
	for _, f := range files {
		rel, err := SanitizeVirtualPath(f.Path)
		if err != nil {
			return total, err
		}
		data, err := decodeVirtualBytes(f)
		if err != nil {
			return total, err
		}
		total += int64(len(data))
		if maxBytes > 0 && total > maxBytes {
			return total, ErrUploadTooLarge
		}
		full := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o700); err != nil {
			return total, err
		}
		if err := os.WriteFile(full, data, 0o600); err != nil {
			return total, err
		}
	}
	return total, nil
}
