package apitest

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	agentstartup "github.com/ybz21/Roami/internal/agent/startup"
)

func RunIsolated(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case agentstartup.CommandName:
			os.Exit(agentstartup.RunAntigravity(os.Args[2:]))
		case agentstartup.CLICommandName:
			os.Exit(agentstartup.RunCLIStart(os.Args[2:]))
		}
	}
	if os.Getenv("ROAMI_API_TEST_ISOLATED") == "1" {
		os.Exit(m.Run())
	}
	root, e := os.MkdirTemp("", "roami-api-tests-*")
	if e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
	launcher := filepath.Join(RepoRoot(), "scripts/dev/isolated-roami.sh")
	args := append([]string{root, "env", "ROAMI_API_TEST_ISOLATED=1", os.Args[0]}, os.Args[1:]...)
	cmd := exec.Command(launcher, args...)
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	code := 0
	if err := cmd.Run(); err != nil {
		code = 1
		if exit, ok := err.(*exec.ExitError); ok {
			code = exit.ExitCode()
		}
	}
	if out, err := exec.Command(launcher, root, "--stop").CombinedOutput(); err != nil {
		fmt.Fprintf(os.Stderr, "isolated cleanup: %v %s\n", err, out)
		code = 1
	}
	_ = os.RemoveAll(root)
	os.Exit(code)
}
