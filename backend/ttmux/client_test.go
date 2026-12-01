package ttmux

import (
	"strings"
	"testing"
)

func TestAdapterRejectsRetiredTerminalOperations(t *testing.T) {
	for _, command := range []string{
		"kill-server", "killall", "kill-session", "source-file", "run-shell",
		"list-sessions", "list-panes", "display-message", "send-keys",
	} {
		for _, bin := range []string{"roami", "missing-fixture"} {
			if _, err := New(bin).Run(command); err == nil || !strings.Contains(err.Error(), "unsupported session operation") {
				t.Fatalf("%s: operation %s reached dispatch: %v", bin, command, err)
			}
		}
	}
}
