package sessions

import (
	"strings"
	"testing"
)

func TestSessionWaitingRejectsAgentCommandList(t *testing.T) {
	capture := `Running implementation work…
  1. Run the formatter command
  2. Continue with the typecheck
  3. Write the result > report.txt
Working…`
	if SessionWaiting(capture) {
		t.Fatal("normal agent command list must not be treated as waiting for confirmation")
	}
}

func TestSessionWaitingRejectsQuotedListAndHistoricalYesNo(t *testing.T) {
	capture := `Documentation example:
> 1. Run the command
> 2. Continue editing
Answer prompts with (y/n).
Done.`
	if SessionWaiting(capture) {
		t.Fatal("quoted list or historical y/n text must not be treated as a current prompt")
	}
}

func TestSessionWaitingAcceptsCursorMenu(t *testing.T) {
	capture := `Select model
  1. Default
❯ 2. Opus
  3. Fable
Enter to select · Esc to cancel`
	if !SessionWaiting(capture) {
		t.Fatal("menu with an option cursor must be treated as waiting for confirmation")
	}
}

func TestSessionWaitingAcceptsExplicitPromptWithoutCursor(t *testing.T) {
	capture := `Are you sure you want to proceed?
  1. Yes, continue
  2. No, go back
Enter to confirm · Esc to cancel`
	if !SessionWaiting(capture) {
		t.Fatal("explicit question with action hints must be treated as waiting for confirmation")
	}
}

func TestSessionWaitingRejectsNumberedCodexComposer(t *testing.T) {
	capture := `Worked for 56m 58s
› 1. 手机支持下拉刷新页面
  2. 下载 App 要有能够感知到的地方
GPT-6-Sol medium · ← for agents · ? for shortcuts`
	if SessionWaiting(capture) {
		t.Fatal("numbered task text in the Codex composer is not a choice menu")
	}
}

func TestScreenBusyAgentStatus(t *testing.T) {
	cases := []struct {
		name    string
		capture string
		busy    bool
	}{
		{"pi working", "── ⠸ Working ──────────\n~/codes/project\n↑46k ↓18k", true},
		{"pi idle", "Result delivered\n~/codes/project\n↑46k ↓18k", false},
		{"opencode running", "Output in progress\nesc interrupt\n", true},
		{"opencode progress bar", "Output in progress\n⬝■■■⬝⬝⬝⬝ esc interrupt      79.8K (8%)  ctrl+p commands\n", true},
		{"opencode progress armed", "Output in progress\n■■⬝⬝⬝ esc again to interrupt      79.8K (8%)\n", true},
		{"opencode interrupt armed", "Output in progress\nesc again to interrupt\n", true},
		{"opencode idle", "Output complete\n~/codes/project\n", false},
		{"historical opencode status", "esc interrupt\n" + strings.Repeat("new output\n", 12), false},
		{"antigravity working", "⣿ Working...\n└ Tip: Press shift+tab to cycle modes\n────────\n> \n────────\nesc to cancel    auto · Gemini 4 Neon · high\n", true},
		{"antigravity running command", "⣻  Running command...\n────────\n> Auto mode (shift+tab to cycle)\n────────\nesc to cancel   auto · Gemini 4 Neon · high\n", true},
		{"antigravity spinner only", "⣿ Working...\n> \n", true},
		{"antigravity idle", "● Finished.\n────────\n> \n────────\n? for shortcuts  auto · Gemini 4 Neon · high\n", false},
		{"antigravity timer idle", "────────\n> \n────────\n  ● [00:58:26] 3m timer running\n────────\n? for shortcuts  auto · Gemini 4 Neon · high\n", false},
		{"confirm footer esc to cancel", "Are you sure?\n  1. Yes\n  2. No\nEnter to confirm · Esc to cancel\n", false},
		{"historical antigravity footer", "esc to cancel    auto · Gemini 4 Neon · high\n" + strings.Repeat("new output\n", 12), false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := screenBusy(tc.capture); got != tc.busy {
				t.Errorf("screenBusy() = %v, want %v", got, tc.busy)
			}
		})
	}
}

func TestSessionTailSkipsAntigravityChrome(t *testing.T) {
	cap := "● Ran 4 commands\n○ Running (go test) (ctrl+o to expand)\n⣻  Running command...\n────────\n> Auto mode (shift+tab to cycle)\n────────\nesc to cancel    auto · Gemini 4 Neon · high\n"
	if got := SessionTail(cap, 80); got != "● Ran 4 commands" {
		t.Fatalf("tail = %q", got)
	}
}

func TestSessionTailSkipsOpenCodeProgress(t *testing.T) {
	cap := "Actual answer\nBuild · GLM 5.3 Blade AI · medium\n╹▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀▀\n⬝■■■⬝⬝⬝⬝ esc interrupt      79.8K (8%)  ctrl+p commands\n"
	if got := SessionTail(cap, 80); got != "Actual answer" {
		t.Fatalf("tail = %q", got)
	}
}

func TestSessionWaitingAcceptsUnnumberedTrustMenu(t *testing.T) {
	choices := "Trust this folder?\n   ❯ No, exit\n     Yes, I trust this folder\n"
	if !SessionWaiting(choices + "   Enter to confirm · Esc to cancel\n") {
		t.Fatal("trust menu must stay visible in the shared waiting status")
	}
	if SessionWaiting(choices + "   Shift+Tab to cycle\n") {
		t.Fatal("indented text alone is not a prompt")
	}
}

func TestSessionWaitingIgnoresMenuAboveNewOutput(t *testing.T) {
	old := "Would you like to run this command?\n   ❯ 1. Yes\n     2. No\n   Enter to select\n"
	if SessionWaiting(old + strings.Repeat("fixture output\n", 30)) {
		t.Fatal("history must not keep the waiting indicator active")
	}
}
