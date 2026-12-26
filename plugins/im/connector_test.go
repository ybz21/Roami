package im

import (
	"database/sql"
	"path/filepath"
	"testing"
	"time"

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

	// Verify confirmSend rejects missing or guessed confirm_token (prevents bash bypass).
	if _, err := confirmSend(ctx, map[string]string{"confirm_id": r1.ConfirmID}); err == nil {
		t.Fatalf("expected confirmSend without confirm_token to fail")
	}
	if _, err := confirmSend(ctx, map[string]string{"confirm_id": r1.ConfirmID, "confirm_token": "guessed"}); err == nil {
		t.Fatalf("expected confirmSend with wrong confirm_token to fail")
	}
	plist, err := pendingList(ctx, nil)
	if err != nil || plist.(map[string]any)["count"].(int) != 1 {
		t.Fatalf("expected 1 pending item, got %+v err=%v", plist, err)
	}
	if _, err := pendingCancel(ctx, map[string]string{"confirm_id": r1.ConfirmID}); err != nil {
		t.Fatalf("pendingCancel: %v", err)
	}

	// Verify confirm-send and ui-send are NOT exposed to Agent ToolDirectory.
	m := Manifest()
	for _, cmd := range m.Contributes.Commands {
		if (cmd.ID == "im-bridge.confirm-send" || cmd.ID == "im-bridge.ui-send" || cmd.ID == "im-bridge.pending-list") && cmd.ExposeToAgent {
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

func TestPythonRuleSandboxAndHostGuardrails(t *testing.T) {
	ctx := newTestCtx(t)

	// Host ceiling is draft_reply; script requests spawn_task -> must be clamped to draft_reply.
	_, err := inboundConfig(ctx, map[string]string{
		"enabled":            "true",
		"max_action":         "draft_reply",
		"quiet_hours":        "22:00-08:30",
		"max_wakes_per_hour": "2",
	})
	if err != nil {
		t.Fatalf("inboundConfig: %v", err)
	}

	code := `def on_message(event, ctx):
    if event.platform == "dingtalk" and "线上告警" in event.text:
        ctx.trigger(rule_id="r_alert", action="spawn_task", hint="查日志")
    if event.chat_name == "研发群":
        ctx.digest(rule_id="r_digest", bucket="daily_1800", schedule="18:00")
`
	if _, err := ruleDraft(ctx, map[string]string{"code": code, "summary": "告警与群汇总"}); err != nil {
		t.Fatalf("ruleDraft: %v", err)
	}
	if _, err := rulePublish(ctx, nil); err != nil {
		t.Fatalf("rulePublish: %v", err)
	}

	msgs := []ConnectorMessage{
		{ID: "m1", AccountID: "acc_ding", Platform: "dingtalk", ChatID: "g1", ChatName: "运维群", ChatType: "group", SenderName: "王磊", Direction: "inbound", Text: "【线上告警】P99 飙升", CreatedAtMs: 1000},
		{ID: "m2", AccountID: "acc_fs", Platform: "feishu", ChatID: "g2", ChatName: "研发群", ChatType: "group", SenderName: "林晓", Direction: "inbound", Text: "进度同步", CreatedAtMs: 2000},
	}

	// Daytime (14:00): should emit 2 envelopes with action clamped to draft_reply.
	day := mustParseTime(t, "2026-12-25T14:00:00+08:00")
	envs, err := evaluateInboundMessages(ctx, msgs, day)
	if err != nil {
		t.Fatalf("evaluateInboundMessages daytime: %v", err)
	}
	if len(envs) != 2 {
		t.Fatalf("expected 2 envelopes, got %d (%+v)", len(envs), envs)
	}
	if envs[0].RequestedAction != "spawn_task" || envs[0].EffectiveAction != "draft_reply" {
		t.Fatalf("expected spawn_task clamped to draft_reply, got %+v", envs[0])
	}
	if envs[1].TriggerMode != "digest" {
		t.Fatalf("expected second envelope to be digest, got %+v", envs[1])
	}

	// Rate limit (max_wakes_per_hour=2 already reached): next call in same hour yields 0.
	envsLimited, err := evaluateInboundMessages(ctx, msgs, day)
	if err != nil {
		t.Fatalf("evaluateInboundMessages rate-limited: %v", err)
	}
	if len(envsLimited) != 0 {
		t.Fatalf("expected rate-limited 0 envelopes, got %d", len(envsLimited))
	}

	// Nighttime (23:30): yields 0.
	night := mustParseTime(t, "2026-12-25T23:30:00+08:00")
	envsNight, err := evaluateInboundMessages(ctx, msgs, night)
	if err != nil {
		t.Fatalf("evaluateInboundMessages night: %v", err)
	}
	if len(envsNight) != 0 {
		t.Fatalf("expected 0 envelopes during quiet hours, got %d", len(envsNight))
	}
}

func TestWebActorOriginGuardAndIncrementalSyncCursor(t *testing.T) {
	ctx := newTestCtx(t)

	// 1. CLI/bash actor must be rejected from user-only confirmation & UI send commands.
	cliCtx := &sdk.Ctx{Actor: "cli:ai", Config: map[string]string{}}
	if _, err := pendingList(cliCtx, nil); err == nil {
		t.Fatalf("expected pendingList to reject cli:ai actor")
	}
	if _, err := confirmSend(cliCtx, map[string]string{"confirm_id": "cfm_1", "confirm_token": "tok_1"}); err == nil {
		t.Fatalf("expected confirmSend to reject cli:ai actor")
	}
	if _, err := uiSend(cliCtx, map[string]string{"chat_id": "oc_1", "text": "hi"}); err == nil {
		t.Fatalf("expected uiSend to reject cli:ai actor")
	}

	// Web UI actor is permitted.
	webCtx := &sdk.Ctx{Actor: "web:ui", Config: map[string]string{}}
	if _, err := pendingList(webCtx, nil); err != nil {
		t.Fatalf("expected pendingList to accept web:ui actor, got %v", err)
	}

	// 2. Incremental sync cursor prevents re-evaluating old messages.
	_, _ = inboundConfig(ctx, map[string]string{
		"enabled":            "true",
		"max_action":         "draft_reply",
		"quiet_hours":        "",
		"max_wakes_per_hour": "20",
	})
	_, _ = messageIngest(ctx, map[string]string{
		"account_id": "acc_fs", "chat_id": "oc_1", "chat_name": "林晓",
		"sender_name": "林晓", "chat_type": "p2p", "read_state": "unread", "text": "第一条消息",
	})

	s1, err := syncAccount(ctx, map[string]string{"pull": "false"})
	if err != nil {
		t.Fatalf("syncAccount #1: %v", err)
	}
	if s1.(map[string]any)["scanned"].(int) != 1 || s1.(map[string]any)["triggered"].(int) != 1 {
		t.Fatalf("expected 1 scanned and 1 triggered on first sync, got %+v", s1)
	}

	// Second sync with no new messages must scan 0 and trigger 0.
	s2, err := syncAccount(ctx, map[string]string{"pull": "false"})
	if err != nil {
		t.Fatalf("syncAccount #2: %v", err)
	}
	if s2.(map[string]any)["scanned"].(int) != 0 || s2.(map[string]any)["triggered"].(int) != 0 {
		t.Fatalf("expected 0 scanned and 0 triggered on repeat sync, got %+v", s2)
	}

	// Ingest one newer message -> third sync scans ONLY that 1 new message.
	time.Sleep(2 * time.Millisecond)
	_, _ = messageIngest(ctx, map[string]string{
		"account_id": "acc_fs", "chat_id": "oc_1", "chat_name": "林晓",
		"sender_name": "林晓", "chat_type": "p2p", "read_state": "unread", "text": "第二条新消息",
	})
	s3, err := syncAccount(ctx, map[string]string{"pull": "false"})
	if err != nil {
		t.Fatalf("syncAccount #3: %v", err)
	}
	if s3.(map[string]any)["scanned"].(int) != 1 || s3.(map[string]any)["triggered"].(int) != 1 {
		t.Fatalf("expected 1 scanned and 1 triggered on incremental sync, got %+v", s3)
	}
}

func TestDailyDigestAggregationAndConfig(t *testing.T) {
	ctx := newTestCtx(t)

	// Configure daily digest at 18:00.
	cfgAny, err := digestConfig(ctx, map[string]string{"enabled": "true", "daily_at": "18:00", "scope": "all"})
	if err != nil {
		t.Fatalf("digestConfig: %v", err)
	}
	cfg := cfgAny.(DailyDigestConfig)
	if !cfg.Enabled || cfg.DailyAt != "18:00" {
		t.Fatalf("unexpected digest config: %+v", cfg)
	}
	if _, err := digestConfig(ctx, map[string]string{"daily_at": "99:99"}); err == nil {
		t.Fatalf("expected invalid daily_at to fail")
	}

	// Ingest messages across 2 chats: one with unread, one already read.
	_, _ = messageIngest(ctx, map[string]string{
		"account_id": "acc_fs", "chat_id": "oc_read", "chat_name": "研发群",
		"sender_name": "陈默", "chat_type": "group", "read_state": "read", "text": "CI 全部通过",
	})
	_, _ = messageIngest(ctx, map[string]string{
		"account_id": "acc_fs", "chat_id": "oc_unread", "chat_name": "林晓",
		"sender_name": "林晓", "chat_type": "p2p", "read_state": "unread", "text": "明天评审时间确认一下",
	})

	allRes, err := digestBuild(ctx, map[string]string{"hours": "24"})
	if err != nil {
		t.Fatalf("digestBuild all: %v", err)
	}
	allMap := allRes.(map[string]any)
	if allMap["total_messages"].(int) != 2 || allMap["total_unread"].(int) != 1 {
		t.Fatalf("unexpected digest totals: %+v", allMap)
	}
	chats := allMap["chats"].([]DigestChatGroup)
	if len(chats) != 2 || chats[0].ChatID != "oc_unread" {
		t.Fatalf("expected unread chat prioritized first, got %+v", chats)
	}

	unreadRes, err := digestBuild(ctx, map[string]string{"hours": "24", "unread_only": "true"})
	if err != nil {
		t.Fatalf("digestBuild unread: %v", err)
	}
	if unreadRes.(map[string]any)["total_messages"].(int) != 1 {
		t.Fatalf("expected 1 unread message, got %+v", unreadRes)
	}
}

func TestConnectorContractAndSuperWorkImport(t *testing.T) {
	ctx := newTestCtx(t)

	m := Manifest()
	if m.Category != "connector" || len(m.Contributes.Connectors) < 3 {
		t.Fatalf("expected category=connector with >=3 connectors, got %q (%d)", m.Category, len(m.Contributes.Connectors))
	}

	// Build a minimal SuperWork SQLite fixture and import it.
	dbPath := filepath.Join(t.TempDir(), "im.sqlite3")
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open fixture sqlite: %v", err)
	}
	defer db.Close()
	_, err = db.Exec(`
		CREATE TABLE accounts (id TEXT PRIMARY KEY, platform TEXT, profile TEXT, name TEXT, user_id TEXT);
		CREATE TABLE conversations (account_id TEXT, chat_id TEXT, name TEXT);
		CREATE TABLE messages (account_id TEXT, platform TEXT, chat_type TEXT, message_id TEXT, chat_id TEXT, sender_id TEXT, direction TEXT, content TEXT, created_at_ms INTEGER, raw_json TEXT);
		INSERT INTO accounts VALUES ('acc_mail_1', 'email', 'work', '公司工作邮箱', 'dev@company.com');
		INSERT INTO conversations VALUES ('acc_mail_1', 'thread_1', 'Q4 预算审批');
		INSERT INTO messages VALUES ('acc_mail_1', 'email', 'p2p', 'em_1', 'thread_1', 'cfo@company.com', 'inbound', '请确认 Q4 预算表', 1766634000000, '{"sender":{"name":"财务部"},"subject":"Q4 预算审批"}');
	`)
	if err != nil {
		t.Fatalf("seed fixture sqlite: %v", err)
	}

	impAny, err := importSuperWork(ctx, map[string]string{"db": dbPath})
	if err != nil {
		t.Fatalf("importSuperWork: %v", err)
	}
	imp := impAny.(map[string]any)
	if imp["imported_accounts"].(int) != 1 || imp["imported_messages"].(int) != 1 {
		t.Fatalf("unexpected import counts: %+v", imp)
	}

	// Query canonical ConnectorItems via standard `query` contract.
	qAny, err := connectorQuery(ctx, map[string]string{"platform": "email", "q": "预算"})
	if err != nil {
		t.Fatalf("connectorQuery: %v", err)
	}
	qRes := qAny.(sdk.ConnectorQueryResponse)
	if qRes.Count != 1 || qRes.Items[0].Kind != "email" || qRes.Items[0].Source.ConnectorKind != "email" || qRes.Items[0].Source.AccountName != "公司工作邮箱" {
		t.Fatalf("unexpected ConnectorItem: %+v", qRes)
	}

	// Standard `act` must enforce policy gating (pending_confirmation).
	actRes, err := connectorAct(ctx, map[string]string{
		"account_id": "acc_mail_1", "thread_id": "thread_1", "text": "已确认",
	})
	if err != nil {
		t.Fatalf("connectorAct: %v", err)
	}
	if actRes.(SendReceipt).Status != "pending_confirmation" {
		t.Fatalf("expected act to enforce confirm policy, got %+v", actRes)
	}
}

func mustParseTime(t *testing.T, s string) time.Time {
	t.Helper()
	parsed, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("parse time %q: %v", s, err)
	}
	return parsed
}
