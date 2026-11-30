package runtime

import (
	"os"
	"path/filepath"
	"strings"
)

// StartTerminalLog attaches the bounded writer to the session's first pane.
func (r Runtime) StartTerminalLog(session string) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	configPath := envOr("ROAMI_CONFIG", envOr("ROAM_CONFIG", filepath.Join(r.HomeDir, "config.yaml")))
	quote := func(value string) string {
		value = strings.ReplaceAll(value, "#", "##") // tmux expands formats before invoking the shell.
		return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
	}
	pipe := "exec " + quote(exe) + " __terminal-log " + quote(r.LogsDir) + " " + quote(session) + " " + quote(configPath)
	return r.Tmux("pipe-pane", "-t", "="+session+":", "-o", pipe)
}
