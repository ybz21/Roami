package app

import (
	"io"
	"testing"

	"github.com/ybz21/Roami/internal/runtime"
)

func TestUnsupportedCommandsAreRejected(t *testing.T) {
	for _, args := range [][]string{{"kill-server"}, {"killall"}, {"source"}, {"list-sessions", ";", "kill-server"}, {"-S", "/production", "kill-server"}, {"run-shell", "false"}, {"typo"}} {
		t.Run(args[0], func(t *testing.T) {
			root := t.TempDir()
			a := App{rt: runtime.Runtime{HomeDir: root, DataDir: root}, out: io.Discard}
			if err := a.Run(args); err == nil {
				t.Fatal("unsupported command accepted")
			}
		})
	}
}

func TestSessionClientRejectsCommandsOutsideSession(t *testing.T) {
	for _, command := range []string{
		"kill-server", "killall", "kill-session", "source-file", "run-shell",
		"list-sessions", "list-panes", "display-message", "send-keys", "cron",
	} {
		if _, err := (SessionClient{}).Run(command); err == nil {
			t.Errorf("accepted unsupported command %q", command)
		}
	}
}
