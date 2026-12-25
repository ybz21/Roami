package im

import (
	"testing"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func newTestCtx(t *testing.T) *sdk.Ctx {
	t.Helper()
	mem := map[string]string{}
	oldGet, oldSet := kvGet, kvSet
	kvGet = func(_ *sdk.Ctx, k string) (string, error) { return mem[k], nil }
	kvSet = func(_ *sdk.Ctx, k, v string) error { mem[k] = v; return nil }
	t.Cleanup(func() { kvGet, kvSet = oldGet, oldSet })
	return &sdk.Ctx{Config: map[string]string{}}
}

func TestMultiAccountAndContactDisambiguation(t *testing.T) {
	ctx := newTestCtx(t)

	a1Any, err := accountsSave(ctx, map[string]string{
		"platform":    "feishu",
		"name":        "飞书·公司A",
		"send_policy": "confirm",
		"connected":   "true",
	})
	if err != nil {
		t.Fatalf("save feishu A: %v", err)
	}
	a1 := a1Any.(ConnectorAccount)
	if !a1.IsDefault {
		t.Fatalf("first feishu account should be default")
	}

	a2Any, err := accountsSave(ctx, map[string]string{
		"platform":    "feishu",
		"name":        "飞书·客户B",
		"send_policy": "draft",
		"connected":   "true",
	})
	if err != nil {
		t.Fatalf("save feishu B: %v", err)
	}
	a2 := a2Any.(ConnectorAccount)
	if a2.IsDefault {
		t.Fatalf("second feishu account should not steal default unless requested")
	}

	// Ingest messages for 林晓 (unique) and 王磊 (ambiguous across two Feishu accounts).
	_, _ = messageIngest(ctx, map[string]string{
		"account_id": a1.ID, "chat_id": "oc_linxiao", "chat_name": "林晓",
		"sender_name": "林晓", "text": "下午评审方案",
	})
	_, _ = messageIngest(ctx, map[string]string{
		"account_id": a1.ID, "chat_id": "oc_wl_a", "chat_name": "王磊",
		"sender_name": "王磊", "text": "公司A的接口文档",
	})
	_, _ = messageIngest(ctx, map[string]string{
		"account_id": a2.ID, "chat_id": "oc_wl_b", "chat_name": "王磊",
		"sender_name": "王磊", "text": "客户B联调时间",
	})

	res1, err := contactSearch(ctx, map[string]string{"name": "林晓"})
	if err != nil {
		t.Fatalf("contactSearch 林晓: %v", err)
	}
	m1 := res1.(map[string]any)
	if m1["ambiguous"].(bool) {
		t.Fatalf("expected 林晓 to be unambiguous")
	}

	res2, err := contactSearch(ctx, map[string]string{"name": "王磊"})
	if err != nil {
		t.Fatalf("contactSearch 王磊: %v", err)
	}
	m2 := res2.(map[string]any)
	if !m2["ambiguous"].(bool) {
		t.Fatalf("expected 王磊 across two feishu accounts to be ambiguous")
	}

	// Verify send policy gating cannot be bypassed even if an untrusted caller passes --confirmed true.
	rec1, err := sendAsUser(ctx, map[string]string{
		"account_id": a1.ID, "chat_id": "oc_linxiao", "text": "方案已准备好", "idempotency_key": "k1", "confirmed": "true",
	})
	if err != nil {
		t.Fatalf("sendAsUser confirm: %v", err)
	}
	r1 := rec1.(SendReceipt)
	if r1.Status != "pending_confirmation" || r1.ConfirmID == "" {
		t.Fatalf("expected pending_confirmation even with confirmed=true flag, got %+v", r1)
	}

	// Verify confirm-send and ui-send are NOT exposed to Agent ToolDirectory.
	m := Manifest()
	for _, cmd := range m.Contributes.Commands {
		if (cmd.ID == "im-bridge.confirm-send" || cmd.ID == "im-bridge.ui-send") && cmd.ExposeToAgent {
			t.Fatalf("security violation: %s must not set ExposeToAgent=true", cmd.ID)
		}
	}

	rec2, err := sendAsUser(ctx, map[string]string{
		"account_id": a2.ID, "chat_id": "oc_wl_b", "text": "收到", "idempotency_key": "k2",
	})
	if err != nil {
		t.Fatalf("sendAsUser draft: %v", err)
	}
	r2 := rec2.(SendReceipt)
	if r2.Status != "draft_saved" {
		t.Fatalf("expected draft_saved, got %+v", r2)
	}
}

func TestDynamicRuleScriptLifecycle(t *testing.T) {
	ctx := newTestCtx(t)

	// Reject dangerous script attempting subprocess/os import (both import and from-import).
	for _, bad := range []string{
		"import os\ndef on_message(event, ctx):\n    os.system('id')\n",
		"from os import system\ndef on_message(event, ctx):\n    system('id')\n",
	} {
		if _, err := ruleDraft(ctx, map[string]string{"code": bad}); err == nil {
			t.Fatalf("expected sandbox validation to reject %q", bad)
		}
	}

	// Ingest a message so preview has real data to scan.
	_, _ = messageIngest(ctx, map[string]string{
		"account_id": "acc_feishu_1", "chat_id": "oc_linxiao", "chat_name": "林晓",
		"sender_name": "林晓", "text": "请发我最新原型", "chat_type": "p2p",
	})

	validCode := `def on_message(event, ctx):
    if event.sender_name == "林晓":
        ctx.trigger(rule_id="r_lx", action="draft_reply", delay_seconds=120)
`
	if _, err := ruleDraft(ctx, map[string]string{"code": validCode, "summary": "林晓2分钟未读起草回复"}); err != nil {
		t.Fatalf("ruleDraft valid: %v", err)
	}
	prev, err := rulePreview(ctx, map[string]string{"hours": "24"})
	if err != nil {
		t.Fatalf("rulePreview: %v", err)
	}
	if prev.(map[string]any)["matched_count"].(int) != 1 {
		t.Fatalf("expected 1 preview hit, got %+v", prev)
	}

	pub, err := rulePublish(ctx, nil)
	if err != nil {
		t.Fatalf("rulePublish: %v", err)
	}
	if pub.(map[string]any)["active_version"].(int) != 2 {
		t.Fatalf("expected active_version 2, got %+v", pub)
	}

	rb, err := ruleRollback(ctx, nil)
	if err != nil {
		t.Fatalf("ruleRollback: %v", err)
	}
	if rb.(map[string]any)["active_version"].(int) != 1 {
		t.Fatalf("expected rollback to v1, got %+v", rb)
	}
}
