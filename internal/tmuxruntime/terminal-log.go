package runtime

import (
	"fmt"
	"path/filepath"
	"strings"
)

var terminalLogExecutable string

// SetTerminalLogExecutable is called once by the Roami entry point for the recording subprocess.
func SetTerminalLogExecutable(path string) {
	terminalLogExecutable = path
}

// StartTerminalLog attaches the bounded writer to the session's first pane.
func (r Runtime) StartTerminalLog(session string) error {
	if terminalLogExecutable == "" {
		return fmt.Errorf("terminal log writer executable unavailable")
	}
	configPath := envOr("ROAMI_CONFIG", envOr("ROAM_CONFIG", filepath.Join(r.HomeDir, "config.yaml")))
	quote := func(value string) string {
		value = strings.ReplaceAll(value, "#", "##") // tmux expands formats before invoking the shell.
		return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
	}
	pipe := "exec " + quote(terminalLogExecutable) + " __terminal-log " + quote(r.LogsDir) + " " + quote(session) + " " + quote(configPath)
	return r.Tmux("pipe-pane", "-t", "="+session+":", "-o", pipe)
}
