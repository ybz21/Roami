package projects

import (
	"path/filepath"
	"strings"
)

// projectDirCandidate represents a registered project directory participating
// in longest-prefix fallback session attribution.
type projectDirCandidate struct {
	Key string
	Dir string
}

// pathWithin reports whether path equals dir or lies beneath dir on a
// path-separator boundary.
func pathWithin(path, dir string) bool {
	if path == "" || dir == "" {
		return false
	}
	path = filepath.Clean(path)
	dir = filepath.Clean(dir)
	if path == dir {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(dir, sep) {
		return strings.HasPrefix(path, dir)
	}
	return strings.HasPrefix(path, dir+sep)
}

// matchLongestProjectDir returns the index of the candidate whose cleaned Dir
// is the longest path-boundary prefix of home. Both Git and non-Git projects
// participate so a parent directory project never hijacks sessions under a
// more specific child project (for example a removed git worktree).
func matchLongestProjectDir(candidates []projectDirCandidate, home string) int {
	if home == "" {
		return -1
	}
	cleanHome := filepath.Clean(home)
	best, bestLen := -1, -1
	for i, c := range candidates {
		if c.Dir == "" {
			continue
		}
		cleanDir := filepath.Clean(c.Dir)
		if !pathWithin(cleanHome, cleanDir) {
			continue
		}
		if len(cleanDir) > bestLen || (len(cleanDir) == bestLen && best >= 0 && c.Key < candidates[best].Key) {
			best, bestLen = i, len(cleanDir)
		}
	}
	return best
}
