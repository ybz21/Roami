package sessionbackend

import (
	"testing"
	"time"
)

func TestPasteSettleDelay(t *testing.T) {
	if got := PasteSettleDelay("echo ok", false); got != 15*time.Millisecond {
		t.Fatalf("short plain command settle = %v, want 15ms", got)
	}
	if got := PasteSettleDelay("hello", true); got != 150*time.Millisecond {
		t.Fatalf("short bracketed paste settle = %v, want 150ms", got)
	}
	if got := PasteSettleDelay("line1\nline2\nline3", true); got != 250*time.Millisecond {
		t.Fatalf("multi-line paste settle = %v, want 250ms", got)
	}
}

func TestSubmitDraftStillPendingDetectsStuckMCodePaste(t *testing.T) {
	payload := "【空闲巡检提醒 · X维护】\n- 你有 1 项未完成任务:\n  - [doing] 12-21 C稿正式扩包 + X 发布\n- 你有 5 条未读消息\n请按优先级推进当前工作，完成后更新任务状态。"
	stuckScreen := `
× Error · The model provider is temporarily unavailable.
Long draft · Ctrl+G edit · Enter send
────────────────────────────────────────────────────────────
> [paste #1 +13 lines]【空闲巡检提醒 · X维护】
- 你有 1 项未完成任务:
  - [doing] 12-21 C稿正式扩包 + X 发布
- 你有 5 条未读消息
请按优先级推进当前工作，完成后更新任务状态。
────────────────────────────────────────────────────────────
`
	if !SubmitDraftStillPending(stuckScreen, stuckScreen, payload) {
		t.Fatal("expected stuck mcode paste draft to be detected as pending")
	}
	if !LegacySubmitDraftPending(stuckScreen, payload) {
		t.Fatal("expected legacy detector to detect stuck mcode paste draft")
	}

	// Once submitted, prompt clears and thinking starts -> must NOT retry Enter.
	submittedScreen := `
> [paste #1 +13 lines]【空闲巡检提醒 · X维护】
● Thinking... (esc to interrupt)
────────────────────────────────────────────────────────────
>
────────────────────────────────────────────────────────────
`
	if SubmitDraftStillPending(stuckScreen, submittedScreen, payload) {
		t.Fatal("expected submitted screen to stop Enter retries")
	}
	if LegacySubmitDraftPending(submittedScreen, payload) {
		t.Fatal("expected legacy detector to stop after submission")
	}
}

func TestSubmitDraftStillPendingStopsWhenPermissionPromptAppears(t *testing.T) {
	payload := "run the test suite"
	before := `
────────────────────────────────────────
> run the test suite
────────────────────────────────────────
`
	permissionPrompt := `
> run the test suite
Allow tool Bash(go test ./...)?
  1. Yes
  2. No
`
	if SubmitDraftStillPending(before, permissionPrompt, payload) {
		t.Fatal("must not resend Enter when a permission prompt appears")
	}
	if LegacySubmitDraftPending(permissionPrompt, payload) {
		t.Fatal("legacy detector must not resend Enter when a permission prompt appears")
	}
}

func TestSubmitDraftStillPendingHandlesStreamingAboveUnchangedPrompt(t *testing.T) {
	payload := "please summarize the findings\nand update the board"
	before := `
Running step 1...
────────────────────────────────────────
> please summarize the findings
and update the board
────────────────────────────────────────
`
	after := `
Running step 2...
Finished step 2.
────────────────────────────────────────
> please summarize the findings
and update the board
────────────────────────────────────────
`
	if !SubmitDraftStillPending(before, after, payload) {
		t.Fatal("expected unchanged prompt holding pasted draft to be detected even when lines above changed")
	}
}
