package spawn

import (
	"strings"
	"testing"
)

func TestClaudeOneShot(t *testing.T) {
	ac := AgentConfig{ClaudeBin: "claude", Kind: "claude", Permission: "dangerously-skip-permissions", Workdir: "/work"}
	got := ac.Command("do the thing")
	want := "cd '/work' && " + RuntimeMemoryEnvShellPrefix("claude") + "claude -p --dangerously-skip-permissions --output-format text <<'TTMUX_TASK_EOF'\ndo the thing\nTTMUX_TASK_EOF"
	if got != want {
		t.Fatalf("claude one-shot mismatch:\n got=%q\nwant=%q", got, want)
	}
}

func TestClaudeInteractiveWithModelAndPerm(t *testing.T) {
	ac := AgentConfig{ClaudeBin: "claude", Kind: "claude", Interactive: true, Permission: "auto", Model: "opus", Workdir: "/w"}
	got := ac.Command("hi")
	want := "cd '/w' && " + RuntimeMemoryEnvShellPrefix("claude") + "claude --model opus --permission-mode auto 'hi'"
	if got != want {
		t.Fatalf("claude interactive mismatch:\n got=%q\nwant=%q", got, want)
	}
}

func TestCodexOneShot(t *testing.T) {
	ac := AgentConfig{CodexBin: "codex", Kind: "codex", Permission: "dangerously-skip-permissions", Workdir: "/w"}
	got := ac.Command("task")
	want := "cd '/w' && codex exec --skip-git-repo-check --dangerously-bypass-approvals-and-sandbox - <<'TTMUX_TASK_EOF'\ntask\nTTMUX_TASK_EOF"
	if got != want {
		t.Fatalf("codex one-shot mismatch:\n got=%q\nwant=%q", got, want)
	}
}

func TestCodexInteractive(t *testing.T) {
	ac := AgentConfig{CodexBin: "codex", Kind: "codex", Interactive: true, Model: "gpt", Workdir: "/w"}
	got := ac.Command("go")
	want := "cd '/w' && codex -m gpt 'go'"
	if got != want {
		t.Fatalf("codex interactive mismatch:\n got=%q\nwant=%q", got, want)
	}
}

func TestCodexResumeKeepsAutoMode(t *testing.T) {
	ac := AgentConfig{CodexBin: "codex", Kind: "codex", Interactive: true, Permission: "auto", Workdir: "/w"}
	want := "cd '/w' && codex --dangerously-bypass-approvals-and-sandbox resume 'existing-id'"
	if got := ac.ResumeInteractive("existing-id"); got != want {
		t.Fatalf("resume command: got %q, want %q", got, want)
	}
}

func TestOpenCodeAutoModePrecedesPrompt(t *testing.T) {
	ac := AgentConfig{Kind: "opencode", Interactive: true, Permission: "auto", Workdir: "/w"}
	for _, command := range []string{ac.Command("task"), ac.InteractiveFromPromptFile("/prompt.txt")} {
		if !strings.Contains(command, " --auto --prompt ") {
			t.Fatalf("auto flag must not become part of the prompt: %s", command)
		}
	}
	if got := ac.CommandFromPromptFile("/prompt.txt"); !strings.Contains(got, " run --auto ") {
		t.Fatalf("one-shot command omitted auto mode: %s", got)
	}
}

func TestAntigravityResumeInteractiveOmitsPromptFlag(t *testing.T) {
	ac := AgentConfig{
		Kind:          "antigravity",
		Interactive:   true,
		Permission:    "auto",
		Workdir:       "/w",
		lifecycleArgs: []string{"--settings", `{"trustedWorkspaces":["/w"]}`, "--add-dir", "/w"},
	}
	resume := ac.ResumeInteractive("11111111-2222-3333-4444-555555555555")
	if strings.Contains(resume, "--prompt-interactive") {
		t.Fatalf("ResumeInteractive must omit --prompt-interactive: %s", resume)
	}
	if !strings.Contains(resume, "--settings") || !strings.HasSuffix(resume, "--conversation '11111111-2222-3333-4444-555555555555'") {
		t.Fatalf("unexpected antigravity resume command: %s", resume)
	}
	resumePrompt := ac.ResumeInteractiveFromPromptFile("11111111-2222-3333-4444-555555555555", "/p.txt")
	if !strings.Contains(resumePrompt, "--conversation '11111111-2222-3333-4444-555555555555' --prompt-interactive \"$(cat '/p.txt')\"") {
		t.Fatalf("unexpected antigravity resume-with-prompt command: %s", resumePrompt)
	}
	start := ac.Command("fix it")
	if !strings.HasSuffix(start, "'--add-dir' '/w' --prompt-interactive 'fix it'") {
		t.Fatalf("antigravity prompt flag must follow lifecycle args: %s", start)
	}
}

func TestShellQuoteEscapesSingleQuote(t *testing.T) {
	if got := shellQuote("a'b"); got != `'a'\''b'` {
		t.Fatalf("shellQuote mismatch: %q", got)
	}
}
