package okr

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/ybz21/Roami/internal/teammemory"
)

const teamsRoot = ".roami/teams"

var teamSlugPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

type teamLayout struct {
	Slug                 string
	TeamMemoryDir        string
	TeamMemoryFile       string
	MainInstructionsFile string
}

func (l teamLayout) active() bool { return l.Slug != "" }

func legacyTeamLayout() teamLayout {
	return teamLayout{
		TeamMemoryDir:        ".roami/okr/memory",
		TeamMemoryFile:       "memory/team.md",
		MainInstructionsFile: "agents/main.md",
	}
}

func newTeamLayout(slug string) teamLayout {
	dir := path.Join(teamsRoot, slug)
	return teamLayout{
		Slug:                 slug,
		TeamMemoryDir:        dir,
		TeamMemoryFile:       path.Join(dir, "MEMORY.md"),
		MainInstructionsFile: path.Join(dir, "roles/main/AGENTS.md"),
	}
}

func validTeamSlug(slug string) bool {
	return teamSlugPattern.MatchString(slug)
}

func safeTeamDirExists(project *os.Root, slug string) (bool, error) {
	if !validTeamSlug(slug) {
		return false, nil
	}
	info, err := project.Lstat(path.Join(teamsRoot, slug))
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("unsafe OKR directory: %s", path.Join(teamsRoot, slug))
	}
	return true, nil
}

func readSwarmTeamSlug(bundle *os.Root) string {
	var swarm struct {
		SchemaVersion int    `json:"schemaVersion"`
		SwarmID       string `json:"swarmId"`
		TeamSlug      string `json:"teamSlug,omitempty"`
	}
	if err := decodeFile(bundle, "agents/swarm.json", &swarm); err != nil {
		return ""
	}
	if validTeamSlug(swarm.TeamSlug) {
		return swarm.TeamSlug
	}
	return ""
}

func (s *Store) resolveTeamLayout(projectID string, bundle *os.Root, swarmID string) (teamLayout, error) {
	if s.projects == nil {
		return legacyTeamLayout(), nil
	}
	dir, ok := s.projects()[projectID]
	if !ok {
		return legacyTeamLayout(), nil
	}
	project, err := os.OpenRoot(dir)
	if err != nil {
		return teamLayout{}, err
	}
	defer project.Close()

	for _, p := range []string{".roami", teamsRoot} {
		info, err := project.Lstat(p)
		if errors.Is(err, fs.ErrNotExist) {
			return legacyTeamLayout(), nil
		}
		if err != nil {
			return teamLayout{}, err
		}
		if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return teamLayout{}, fmt.Errorf("unsafe OKR directory: %s", p)
		}
	}

	if swarmID != "" && s.SwarmSlugResolver != nil {
		if slug := strings.TrimSpace(s.SwarmSlugResolver(swarmID)); slug != "" {
			if ok, err := safeTeamDirExists(project, slug); err != nil {
				return teamLayout{}, err
			} else if ok {
				return newTeamLayout(slug), nil
			}
		}
	}

	if slug := readSwarmTeamSlug(bundle); slug != "" {
		if ok, err := safeTeamDirExists(project, slug); err != nil {
			return teamLayout{}, err
		} else if ok {
			return newTeamLayout(slug), nil
		}
	}

	teamsDir, err := project.Open(teamsRoot)
	if err != nil {
		return teamLayout{}, err
	}
	defer teamsDir.Close()
	entries, err := teamsDir.ReadDir(-1)
	if err != nil {
		return teamLayout{}, err
	}
	var candidates []string
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".") || !validTeamSlug(name) {
			continue
		}
		info, err := project.Lstat(path.Join(teamsRoot, name))
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		candidates = append(candidates, name)
	}
	if len(candidates) == 1 {
		return newTeamLayout(candidates[0]), nil
	}
	return legacyTeamLayout(), nil
}

func (s *Store) readProjectTextFile(projectID, name string, limit int64) ([]byte, error) {
	dir, ok := s.projects()[projectID]
	if !ok {
		return nil, ErrNotFound
	}
	project, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer project.Close()
	return readTextFile(project, name, limit)
}

func (s *Store) readTeamOrLegacyText(projectID string, bundle *os.Root, teamPath, legacyPath string, limit int64) ([]byte, error) {
	body, err := s.readProjectTextFile(projectID, teamPath, limit)
	if err == nil {
		return body, nil
	}
	if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	fallback, err := readTextFile(bundle, legacyPath, limit)
	if err == nil {
		return fallback, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return nil, err
}

func isSwarmV2ID(swarmID string) bool {
	return strings.HasPrefix(swarmID, "sw-")
}

type memoryTarget struct {
	root       *os.Root
	closeRoot  bool
	memoryFile string
	archiveDir string
	activeTeam bool
}

func (s *Store) lockMemoryTarget(projectID string, target *memoryTarget) func() {
	return teammemory.LockPath(filepath.Join(s.projects()[projectID], filepath.FromSlash(target.memoryFile)))
}

func (t *memoryTarget) Close() {
	if t != nil && t.closeRoot && t.root != nil {
		_ = t.root.Close()
	}
}

func readSwarmID(bundle *os.Root) string {
	var swarm struct {
		SchemaVersion int    `json:"schemaVersion"`
		SwarmID       string `json:"swarmId"`
		TeamSlug      string `json:"teamSlug,omitempty"`
	}
	if err := decodeFile(bundle, "agents/swarm.json", &swarm); err != nil {
		return ""
	}
	return swarm.SwarmID
}

func (s *Store) openMemoryTarget(projectID string, bundle *os.Root) (*memoryTarget, error) {
	swarmID := readSwarmID(bundle)
	layout, err := s.resolveTeamLayout(projectID, bundle, swarmID)
	if err != nil {
		return nil, err
	}
	if !layout.active() {
		return &memoryTarget{
			root:       bundle,
			memoryFile: "memory/team.md",
			archiveDir: "memory/archive",
		}, nil
	}
	dir, ok := s.projects()[projectID]
	if !ok {
		return nil, ErrNotFound
	}
	project, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	return &memoryTarget{
		root:       project,
		closeRoot:  true,
		memoryFile: layout.TeamMemoryFile,
		archiveDir: path.Join(layout.TeamMemoryDir, "archive"),
		activeTeam: true,
	}, nil
}

func (t *memoryTarget) readCurrent(bundle *os.Root) ([]byte, error) {
	body, err := readTextFile(t.root, t.memoryFile, maxMemory)
	if err == nil {
		return body, nil
	}
	if !t.activeTeam || !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	fallback, err := readTextFile(bundle, "memory/team.md", maxMemory)
	if err == nil {
		return fallback, nil
	}
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return nil, err
}

func (t *memoryTarget) writeMemory(result []byte) error {
	return atomicFile(t.root, t.memoryFile, result)
}

func (t *memoryTarget) writeArchive(previous string, roll *memoryRoll) error {
	return writeMemoryArchiveIn(t.root, t.archiveDir, previous, roll)
}
