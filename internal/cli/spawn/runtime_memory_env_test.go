package spawn

import (
	"os/exec"
	"strings"
	"testing"
)

func TestSpawnRuntimeMemoryEnvInjection(t *testing.T) {
	claude := AgentConfig{ClaudeBin: "claude", Kind: "claude", Interactive: true, Workdir: "/w"}
	if got := claude.Command("hi"); !strings.Contains(got, RuntimeMemoryEnvShellPrefix("claude")) {
		t.Fatalf("claude missing runtime memory env prefix: %s", got)
	}

	agy := AgentConfig{Kind: "antigravity", Interactive: true, Workdir: "/w"}
	if got := agy.Command("hi"); !strings.Contains(got, RuntimeMemoryEnvShellPrefix("antigravity")) {
		t.Fatalf("antigravity missing runtime memory env prefix: %s", got)
	}

	codex := AgentConfig{CodexBin: "codex", Kind: "codex", Interactive: true, Workdir: "/w"}
	if got := codex.Command("hi"); strings.Contains(got, "NODE_OPTIONS") || strings.Contains(got, "GOMEMLIMIT") {
		t.Fatalf("codex should not receive Node/Go memory env: %s", got)
	}

	prepended := PrependRuntimeMemoryEnv("claude", "claude --model sonnet")
	if !strings.HasPrefix(prepended, RuntimeMemoryEnvShellPrefix("claude")) {
		t.Fatalf("PrependRuntimeMemoryEnv failed: %s", prepended)
	}
	if again := PrependRuntimeMemoryEnv("claude", prepended); again != prepended {
		t.Fatalf("PrependRuntimeMemoryEnv should be idempotent: %s", again)
	}

	// Verify real POSIX shell execution for an mcode-style launch with existing NODE_OPTIONS.
	cmd := exec.Command("/bin/sh", "-c", PrependRuntimeMemoryEnv("mcode", `sh -c 'printf "%s|%s" "$MALLOC_ARENA_MAX" "$NODE_OPTIONS"'`))
	cmd.Env = []string{"PATH=/usr/bin:/bin", "NODE_OPTIONS=--trace-warnings"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("shell execution failed: %v (%s)", err, out)
	}
	if string(out) != "2|--max-old-space-size=1024 --optimize-for-size --trace-warnings" {
		t.Fatalf("unexpected env in shell: %q", string(out))
	}
}
