package files

import (
	"os"
	"path/filepath"
	"strings"
)

// resolveHomePath expands a leading "~" or "~/" to the current user's home directory
// before cleaning the path. Empty input stays empty; non-tilde paths pass through filepath.Clean.
func resolveHomePath(raw string) string {
	if raw == "" {
		return ""
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(raw, `~\`)) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if raw == "~" {
				return filepath.Clean(home)
			}
			return filepath.Clean(filepath.Join(home, raw[2:]))
		}
	}
	return filepath.Clean(raw)
}
