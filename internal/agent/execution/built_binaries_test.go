package agentexecution

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"testing"
)

var (
	builtBinariesOnce sync.Once
	builtBinariesDir  string
	builtRoamiPath    string
	builtTermPath     string
	builtBinariesErr  error
)

func TestMain(m *testing.M) {
	// Skip the redundant 50ms double-Enter wait in fake-tmux unit tests; real native terminal
	// tests do not use tmux sendPromptSubmit.
	if os.Getenv("TTMUX_FORCE_PROMPT_SUBMIT") == "" {
		_ = os.Setenv("TTMUX_FORCE_PROMPT_SUBMIT", "0")
	}
	code := m.Run()
	if builtBinariesDir != "" {
		_ = os.RemoveAll(builtBinariesDir)
	}
	os.Exit(code)
}

func builtRoamiBinaries(t *testing.T) (roamiBin, termBin string) {
	t.Helper()
	builtBinariesOnce.Do(func() {
		repository, err := filepath.Abs("../../..")
		if err != nil {
			builtBinariesErr = err
			return
		}
		dir, err := os.MkdirTemp("", "roami-exec-test-bins-*")
		if err != nil {
			builtBinariesErr = err
			return
		}
		builtBinariesDir = dir
		build := exec.Command("go", "build", "-o", dir+string(os.PathSeparator), "./cmd/roami", "./cmd/roami-term")
		build.Dir = repository
		if output, err := build.CombinedOutput(); err != nil {
			builtBinariesErr = fmt.Errorf("build roami binaries: %w\n%s", err, output)
			return
		}
		builtRoamiPath = filepath.Join(dir, "roami")
		builtTermPath = filepath.Join(dir, "roami-term")
	})
	if builtBinariesErr != nil {
		t.Fatal(builtBinariesErr)
	}
	return builtRoamiPath, builtTermPath
}
