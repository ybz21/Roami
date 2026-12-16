package sdk

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

var (
	ErrWorkspaceNotFound  = errors.New("WORKSPACE_NOT_FOUND")
	ErrReadOnlyWorkspace  = errors.New("WORKSPACE_READ_ONLY")
	ErrStoragePersistence = errors.New("STORAGE_PERSISTENCE_FAILED")
)

// WorkspaceRequest describes how to establish an SDK session's working directory and mounted folders.
type WorkspaceRequest struct {
	Mode        string             `json:"mode"` // "path" | "upload" | "managed" | "worktree"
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
	Owner      Principal     `json:"-"`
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
	db      *StateStore
	mu      sync.RWMutex
	records map[string]*WorkspaceRecord
}

func NewWorkspaceStore(dataDir string) *WorkspaceStore {
	return &WorkspaceStore{
		dataDir: dataDir,
		records: make(map[string]*WorkspaceRecord),
	}
}

func NewWorkspaceStoreWithDB(dataDir string, db *StateStore) *WorkspaceStore {
	return &WorkspaceStore{
		dataDir: dataDir,
		db:      db,
		records: make(map[string]*WorkspaceRecord),
	}
}

func newWorkspaceID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "ws_" + hex.EncodeToString(b)
}

// Create validates and materializes a workspace for the default principal.
func (s *WorkspaceStore) Create(req WorkspaceRequest, policy Policy) (*WorkspaceRecord, error) {
	return s.CreateForOwner(Principal{}, req, policy)
}

// CreateForOwner validates and materializes a workspace strictly owned by owner.
func (s *WorkspaceStore) CreateForOwner(owner Principal, req WorkspaceRequest, policy Policy) (*WorkspaceRecord, error) {
	owner = owner.Normalize()
	mode := strings.ToLower(strings.TrimSpace(req.Mode))
	if mode == "" {
		if req.Path != "" {
			mode = "path"
		} else {
			mode = "managed"
		}
	}

	wsID := newWorkspaceID()
	rec := &WorkspaceRecord{
		ID:        wsID,
		Owner:     owner,
		Mode:      mode,
		ReadOnly:  policy.ReadOnly,
		CreatedAt: time.Now().UTC(),
		Folders:   make([]FolderMount, 0, len(req.Folders)),
	}
	var cleanupDirs []string
	committed := false
	defer func() {
		if committed {
			return
		}
		for _, dir := range cleanupDirs {
			_ = os.RemoveAll(dir)
		}
	}()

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

	case "upload", "managed":
		if !policy.AllowCreateEphemeral {
			return nil, fmt.Errorf("%w: ephemeral/managed workspaces disabled", ErrForbiddenPath)
		}
		dir := filepath.Join(owner.ManagedWorkspacesDir(s.dataDir), wsID, "workdir")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		cleanupDirs = append(cleanupDirs, filepath.Dir(dir))
		written, err := writeVirtualFiles(dir, req.Files, policy.MaxUploadBytes)
		if err != nil {
			return nil, err
		}
		rec.Workdir = dir
		rec.Ephemeral = mode == "upload"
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
	virtualRootAdded := false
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
			wsMountRoot := filepath.Join(s.dataDir, "sdk-workspaces", wsID)
			mountDir := filepath.Join(wsMountRoot, "mounts", alias)
			if err := os.MkdirAll(mountDir, 0o700); err != nil {
				return nil, err
			}
			if !virtualRootAdded {
				cleanupDirs = append(cleanupDirs, wsMountRoot)
				virtualRootAdded = true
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

	if s.db != nil {
		if err := s.db.SaveWorkspace(owner, rec); err != nil {
			return nil, fmt.Errorf("%w: persist workspace %s: %w", ErrStoragePersistence, wsID, err)
		}
	}
	s.mu.Lock()
	s.records[wsID] = rec
	s.mu.Unlock()
	committed = true
	return rec, nil
}

func (s *WorkspaceStore) Get(id string) (*WorkspaceRecord, bool) {
	return s.GetForOwner(Principal{}, id)
}

// GetForOwner loads a workspace only if owned by owner (checking SQLite if not cached in memory).
func (s *WorkspaceStore) GetForOwner(owner Principal, id string) (*WorkspaceRecord, bool) {
	owner = owner.Normalize()
	s.mu.RLock()
	rec, ok := s.records[id]
	s.mu.RUnlock()
	if ok {
		if !rec.Owner.Equals(owner) {
			return nil, false
		}
		cp := *rec
		cp.Folders = append([]FolderMount(nil), rec.Folders...)
		return &cp, true
	}
	if s.db != nil {
		loaded, err := s.db.GetWorkspace(owner, id)
		if err != nil && !errors.Is(err, ErrWorkspaceNotFound) {
			log.Printf("sdk workspace: load %s: %v", id, err)
		}
		if err == nil && loaded != nil {
			s.mu.Lock()
			s.records[id] = loaded
			s.mu.Unlock()
			cp := *loaded
			cp.Folders = append([]FolderMount(nil), loaded.Folders...)
			return &cp, true
		}
	}
	return nil, false
}

// ListFiles returns a flat relative listing of files inside the workspace workdir (max 500 entries).
func (s *WorkspaceStore) ListFiles(id string) ([]WorkspaceFileInfo, error) {
	return s.ListFilesForOwner(Principal{}, id)
}

func (s *WorkspaceStore) ListFilesForOwner(owner Principal, id string) ([]WorkspaceFileInfo, error) {
	rec, ok := s.GetForOwner(owner, id)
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
			case ".git", ".worktrees", "node_modules", ".roami-mounts", ".venv", "venv", ".pytest_cache", "__pycache__", ".mypy_cache", ".ruff_cache", ".cache", "dist", ".next":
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
	sort.Slice(out, func(i, j int) bool {
		hi := strings.HasPrefix(out[i].Path, ".")
		hj := strings.HasPrefix(out[j].Path, ".")
		if hi != hj {
			return !hi
		}
		return out[i].Path < out[j].Path
	})
	return out, nil
}

// PutFiles writes incremental virtual files into a writable workspace.
func (s *WorkspaceStore) PutFiles(id string, files []VirtualFileEntry, maxBytes int64) (int64, error) {
	return s.PutFilesForOwner(Principal{}, id, files, maxBytes)
}

func (s *WorkspaceStore) PutFilesForOwner(owner Principal, id string, files []VirtualFileEntry, maxBytes int64) (int64, error) {
	owner = owner.Normalize()
	rec, ok := s.GetForOwner(owner, id)
	if !ok {
		return 0, ErrWorkspaceNotFound
	}
	if rec.ReadOnly {
		return 0, ErrReadOnlyWorkspace
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	cached := s.records[id]
	if cached == nil {
		cached = rec
		s.records[id] = cached
	}
	remaining := maxBytes
	if remaining > 0 {
		remaining = maxBytes - cached.TotalBytes
		if remaining <= 0 {
			return 0, ErrUploadTooLarge
		}
	}
	written, err := writeVirtualFiles(cached.Workdir, files, remaining)
	if err != nil {
		return 0, err
	}
	cached.TotalBytes += written
	if s.db != nil {
		if err := s.db.SaveWorkspace(owner, cached); err != nil {
			return written, fmt.Errorf("%w: persist workspace %s: %w", ErrStoragePersistence, id, err)
		}
	}
	return written, nil
}

// ReadFileForOwner safely reads a relative file inside an owner's workspace for preview/download.
func (s *WorkspaceStore) ReadFileForOwner(owner Principal, id, relPath string, maxBytes int64) ([]byte, bool, error) {
	rec, ok := s.GetForOwner(owner, id)
	if !ok {
		return nil, false, ErrWorkspaceNotFound
	}
	cleanRel, err := SanitizeVirtualPath(relPath)
	if err != nil {
		return nil, false, err
	}
	full := filepath.Join(rec.Workdir, cleanRel)
	resolved, err := ValidatePathWithinRoots(full, []string{rec.Workdir})
	if err != nil {
		return nil, false, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, false, err
	}
	if info.IsDir() {
		return nil, false, fmt.Errorf("path is a directory")
	}
	if maxBytes <= 0 {
		maxBytes = 512 << 10 // 512KB preview limit
	}
	f, err := os.Open(resolved)
	if err != nil {
		return nil, false, err
	}
	defer f.Close()
	buf := make([]byte, maxBytes+1)
	n, readErr := f.Read(buf)
	if readErr != nil && n == 0 {
		return nil, false, readErr
	}
	truncated := int64(n) > maxBytes
	if truncated {
		n = int(maxBytes)
	}
	return buf[:n], truncated, nil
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
