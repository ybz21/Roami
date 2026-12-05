package memguard

import (
	"path/filepath"
	"regexp"
	"strings"
)

var legacyPaneScopeUnit = regexp.MustCompile(`^tmux-spawn-[a-f0-9]{8}(-[a-f0-9]{4}){3}-[a-f0-9]{12}\.scope$`)

func IsLegacyPaneScope(path string) bool {
	return strings.HasPrefix(path, "/sys/fs/cgroup/") && filepath.Clean(path) == path && legacyPaneScopeUnit.MatchString(filepath.Base(path))
}
