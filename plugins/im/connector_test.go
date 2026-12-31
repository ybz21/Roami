package im

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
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

func TestConnectorContract(t *testing.T) {
	ctx := newTestCtx(t)

	m := Manifest()
	if m.Category != "connector" || len(m.Contributes.Connectors) < 3 {
		t.Fatalf("expected category=connector with >=3 connectors, got %q (%d)", m.Category, len(m.Contributes.Connectors))
	}

	accAny, err := accountsSave(ctx, map[string]string{
		"id": "acc_mail_1", "platform": "email", "name": "公司工作邮箱", "send_policy": "confirm", "connected": "true",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	acc := accAny.(ConnectorAccount)
	if _, err := messageIngest(ctx, map[string]string{
		"account_id": acc.ID, "chat_id": "thread_1", "chat_name": "Q4 预算审批",
		"sender_name": "财务部", "text": "请确认 Q4 预算表", "direction": "inbound",
	}); err != nil {
		t.Fatalf("messageIngest: %v", err)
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
		"account_id": acc.ID, "thread_id": "thread_1", "text": "已确认",
	})
	if err != nil {
		t.Fatalf("connectorAct: %v", err)
	}
	if actRes.(SendReceipt).Status != "pending_confirmation" {
		t.Fatalf("expected act to enforce confirm policy, got %+v", actRes)
	}
}

func TestParseAnyTimestampMs(t *testing.T) {
	wantMin, _ := time.ParseInLocation("2006-01-02 15:04", "2026-12-26 18:12", time.Local)
	if got := parseAnyTimestampMs("2026-12-26 18:12"); got != wantMin.UnixMilli() {
		t.Fatalf("lark-cli minute format: got %d, want %d", got, wantMin.UnixMilli())
	}
	wantSec, _ := time.ParseInLocation("2006-01-02 15:04:05", "2026-12-26 18:12:05", time.Local)
	if got := parseAnyTimestampMs("2026-12-26 18:12:05"); got != wantSec.UnixMilli() {
		t.Fatalf("dws second format: got %d, want %d", got, wantSec.UnixMilli())
	}
	if got := parseAnyTimestampMs("1798295689878"); got != 1798295689878 {
		t.Fatalf("ms unix format: got %d", got)
	}
}

func TestParseFeishuPullChatPartnerAndP2PIdentity(t *testing.T) {
	acc := ConnectorAccount{
		ID:       "acc_fs_legacy",
		Platform: "feishu",
		UserID:   "", // Legacy account without hydrated UserID
	}
	raw := map[string]any{
		"data": map[string]any{
			"messages": []any{
				map[string]any{
					"message_id":   "om_self_1",
					"chat_id":      "oc_p2p_zyb",
					"chat_type":    "p2p",
					"chat_name":    "",
					"chat_partner": map[string]any{"open_id": "ou_zyb"},
					"sender":       map[string]any{"id": "ou_ybz", "name": "颜丙政"},
					"content":      "你好永波",
					"create_time":  "1798295690000",
				},
				map[string]any{
					"message_id":   "om_partner_1",
					"chat_id":      "oc_p2p_zyb",
					"chat_type":    "p2p",
					"chat_name":    "",
					"chat_partner": map[string]any{"open_id": "ou_zyb"},
					"sender":       map[string]any{"id": "ou_zyb", "name": "张永波"},
					"content":      "收到，马上看",
					"create_time":  "1798295689000",
				},
				map[string]any{
					"message_id":  "om_group_1",
					"chat_id":     "oc_grp_1",
					"chat_type":   "group",
					"chat_name":   "研发讨论群",
					"sender":      map[string]any{"id": "ou_zyb", "name": "张永波"},
					"content":     "群里同步下",
					"create_time": "1798295688000",
				},
			},
		},
	}

	got := parseFeishuPull(acc, raw)
	if len(got) != 3 {
		t.Fatalf("expected 3 messages, got %d", len(got))
	}
	if got[0].ID != "om_self_1" || got[0].Direction != "outbound" || got[0].ChatName != "" {
		t.Fatalf("self p2p msg should be outbound with empty chat_name, got %+v", got[0])
	}
	if got[1].ID != "om_partner_1" || got[1].Direction != "inbound" || got[1].ChatName != "张永波" {
		t.Fatalf("partner p2p msg should be inbound with chat_name filled from senderName, got %+v", got[1])
	}
	if got[2].ID != "om_group_1" || got[2].Direction != "inbound" || got[2].ChatName != "研发讨论群" {
		t.Fatalf("group msg should remain inbound with group chat_name, got %+v", got[2])
	}
}

func TestChatListAndMessageListDynamicSelfDirectionAndP2PTitle(t *testing.T) {
	ctx := newTestCtx(t)

	accAny, err := accountsSave(ctx, map[string]string{
		"id":        "acc_fs_1",
		"platform":  "feishu",
		"name":      "飞书本人",
		"user_id":   "ou_ybz",
		"connected": "true",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	acc := accAny.(ConnectorAccount)

	// Persist historical messages that were wrongly stored as direction="inbound"
	// before acc.UserID was hydrated. Self's message is newer than partner's.
	historical := []ConnectorMessage{
		{
			ID:          "m_partner",
			AccountID:   acc.ID,
			Platform:    "feishu",
			ChatID:      "oc_p2p_zyb",
			ChatName:    "",
			ChatType:    "p2p",
			SenderID:    "ou_zyb",
			SenderName:  "张永波",
			Direction:   "inbound",
			Text:        "方案发你了",
			ReadState:   "unread",
			CreatedAtMs: 1000,
		},
		{
			ID:          "m_self",
			AccountID:   acc.ID,
			Platform:    "feishu",
			ChatID:      "oc_p2p_zyb",
			ChatName:    "",
			ChatType:    "p2p",
			SenderID:    "ou_ybz",
			SenderName:  "颜丙政",
			Direction:   "inbound",
			Text:        "好的我看下",
			ReadState:   "unread",
			CreatedAtMs: 2000,
		},
		{
			ID:          "m_self_only",
			AccountID:   acc.ID,
			Platform:    "feishu",
			ChatID:      "oc_p2p_selfonly",
			ChatName:    "",
			ChatType:    "p2p",
			SenderID:    "ou_ybz",
			SenderName:  "颜丙政",
			Direction:   "inbound",
			Text:        "在吗",
			ReadState:   "unread",
			CreatedAtMs: 1500,
		},
	}
	if err := saveMessages(ctx, historical); err != nil {
		t.Fatalf("saveMessages: %v", err)
	}

	// Verify chatList dynamically fixes direction, unread count, and p2p title.
	chatRes, err := chatList(ctx, map[string]string{"account_id": acc.ID})
	if err != nil {
		t.Fatalf("chatList: %v", err)
	}
	rawChats, _ := json.Marshal(chatRes.(map[string]any)["items"])
	var chats []struct {
		ChatID      string           `json:"chat_id"`
		Name        string           `json:"name"`
		UnreadCount int              `json:"unread_count"`
		LastMessage ConnectorMessage `json:"last_message"`
	}
	if err := json.Unmarshal(rawChats, &chats); err != nil {
		t.Fatalf("unmarshal chats: %v", err)
	}
	if len(chats) != 2 {
		t.Fatalf("expected 2 chats, got %d", len(chats))
	}
	if chats[0].ChatID != "oc_p2p_zyb" || chats[0].Name != "张永波" {
		t.Fatalf("expected p2p chat title to be partner 张永波, got %+v", chats[0])
	}
	if chats[0].LastMessage.Direction != "outbound" {
		t.Fatalf("expected self last_message direction corrected to outbound, got %+v", chats[0].LastMessage)
	}
	if chats[0].UnreadCount != 1 {
		t.Fatalf("expected unread_count=1 (self msg excluded), got %d", chats[0].UnreadCount)
	}
	if chats[1].ChatID != "oc_p2p_selfonly" || chats[1].Name != "oc_p2p_selfonly" {
		t.Fatalf("self-only p2p chat should fall back to chat_id instead of self name, got %+v", chats[1])
	}

	// Verify messageList dynamically corrects self messages to outbound.
	msgRes, err := messageList(ctx, map[string]string{"account_id": acc.ID, "chat_id": "oc_p2p_zyb"})
	if err != nil {
		t.Fatalf("messageList: %v", err)
	}
	items := msgRes.(map[string]any)["items"].([]ConnectorMessage)
	if len(items) != 2 {
		t.Fatalf("expected 2 messages, got %d", len(items))
	}
	if items[0].ID != "m_partner" || items[0].Direction != "inbound" {
		t.Fatalf("expected partner message inbound, got %+v", items[0])
	}
	if items[1].ID != "m_self" || items[1].Direction != "outbound" {
		t.Fatalf("expected self message dynamically corrected to outbound, got %+v", items[1])
	}
}

func TestHydrateAccountUserID(t *testing.T) {
	ctx := newTestCtx(t)

	fakeBin := filepath.Join(t.TempDir(), "lark-cli")
	script := "#!/bin/sh\necho '{\"appId\":\"cli_xxx\",\"identities\":{\"user\":{\"available\":true,\"openId\":\"ou_hydrated_ybz\"}}}'\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake lark-cli: %v", err)
	}
	t.Setenv("ROAMI_LARK_CLI", fakeBin)

	_, err := accountsSave(ctx, map[string]string{
		"id":        "acc_fs_old",
		"platform":  "feishu",
		"name":      "飞书旧账号",
		"profile":   "feishu_default",
		"connected": "true",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}

	accounts, err := loadAccounts(ctx)
	if err != nil {
		t.Fatalf("loadAccounts: %v", err)
	}
	hydrated := hydrateAccountUserID(ctx, accounts)
	if len(hydrated) != 1 || hydrated[0].UserID != "ou_hydrated_ybz" {
		t.Fatalf("expected hydrated UserID=ou_hydrated_ybz, got %+v", hydrated)
	}

	persisted, err := loadAccounts(ctx)
	if err != nil {
		t.Fatalf("reload accounts: %v", err)
	}
	if len(persisted) != 1 || persisted[0].UserID != "ou_hydrated_ybz" {
		t.Fatalf("expected hydrated UserID persisted in storage, got %+v", persisted)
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

func TestWorkbenchBootstrapLastSyncAt(t *testing.T) {
	ctx := newTestCtx(t)
	ctx.Actor = "web:ui"

	a1Any, err := accountsSave(ctx, map[string]string{
		"id":        "acc_fs_1",
		"platform":  "feishu",
		"name":      "飞书账号1",
		"connected": "true",
	})
	if err != nil {
		t.Fatalf("save acc1: %v", err)
	}
	a1 := a1Any.(ConnectorAccount)

	a2Any, err := accountsSave(ctx, map[string]string{
		"id":        "acc_dt_2",
		"platform":  "dingtalk",
		"name":      "钉钉账号2",
		"connected": "true",
	})
	if err != nil {
		t.Fatalf("save acc2: %v", err)
	}
	a2 := a2Any.(ConnectorAccount)

	a3Any, err := accountsSave(ctx, map[string]string{
		"id":        "acc_em_3",
		"platform":  "email",
		"name":      "未连接邮箱",
		"connected": "false",
	})
	if err != nil {
		t.Fatalf("save acc3: %v", err)
	}
	a3 := a3Any.(ConnectorAccount)

	// Before any sync cursors exist, last_sync_at should be empty.
	res0, err := workbenchBootstrap(ctx, nil)
	if err != nil {
		t.Fatalf("workbenchBootstrap #0: %v", err)
	}
	if got := res0.(map[string]any)["last_sync_at"].(string); got != "" {
		t.Fatalf("expected empty last_sync_at before sync, got %q", got)
	}

	// Disconnected account has the newest timestamp, but bootstrap must only consider connected accounts.
	tOld := "2026-12-28T10:00:00Z"
	tLatestConnected := "2026-12-28T11:30:00Z"
	tDisconnectedNewer := "2026-12-28T12:00:00Z"
	if err := saveJSONMap(ctx, storageSyncCursorsKey, map[string]SyncCursor{
		a1.ID: {LastSyncAt: tOld},
		a2.ID: {LastSyncAt: tLatestConnected},
		a3.ID: {LastSyncAt: tDisconnectedNewer},
	}); err != nil {
		t.Fatalf("save sync cursors: %v", err)
	}

	res1, err := workbenchBootstrap(ctx, nil)
	if err != nil {
		t.Fatalf("workbenchBootstrap #1: %v", err)
	}
	if got := res1.(map[string]any)["last_sync_at"].(string); got != tLatestConnected {
		t.Fatalf("expected last_sync_at=%q, got %q", tLatestConnected, got)
	}
}

func TestSendPolicyRequireConfirmOverridesWhitelist(t *testing.T) {
	ctx := newTestCtx(t)

	fakeBin := filepath.Join(t.TempDir(), "lark-cli")
	script := "#!/bin/sh\necho '{\"message_id\":\"om_direct_ok\"}'\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake lark-cli: %v", err)
	}
	t.Setenv("ROAMI_LARK_CLI", fakeBin)

	accAny, err := accountsSave(ctx, map[string]string{
		"id":              "acc_fs_policy",
		"platform":        "feishu",
		"name":            "飞书审批测试",
		"send_policy":     "whitelist",
		"whitelist":       "oc_p2p_free, oc_grp_free, 郑宇, oc_grp_both",
		"require_confirm": "郑宇, oc_grp_both",
		"connected":       "true",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	acc := accAny.(ConnectorAccount)
	if len(acc.RequireConfirm) != 2 {
		t.Fatalf("expected 2 require_confirm entries, got %+v", acc.RequireConfirm)
	}

	// 1. P2P in whitelist only -> direct send.
	rec1, err := sendAsUser(ctx, map[string]string{
		"account_id": acc.ID, "chat_id": "oc_p2p_free", "chat_name": "林晓",
		"chat_type": "p2p", "text": "私聊免审批直发", "idempotency_key": "k_p2p_free",
	})
	if err != nil {
		t.Fatalf("p2p whitelist send: %v", err)
	}
	if r := rec1.(SendReceipt); r.Status != "delivered" || r.MessageID != "om_direct_ok" {
		t.Fatalf("expected p2p whitelist direct delivery, got %+v", r)
	}

	// 2. Group in whitelist only -> direct send.
	rec2, err := sendAsUser(ctx, map[string]string{
		"account_id": acc.ID, "chat_id": "oc_grp_free", "chat_name": "研发同步群",
		"chat_type": "group", "text": "群聊免审批直发", "idempotency_key": "k_grp_free",
	})
	if err != nil {
		t.Fatalf("group whitelist send: %v", err)
	}
	if r := rec2.(SendReceipt); r.Status != "delivered" || r.MessageID != "om_direct_ok" {
		t.Fatalf("expected group whitelist direct delivery, got %+v", r)
	}

	// 3. P2P in BOTH whitelist and require_confirm (matched by chat_name) -> pending_confirmation.
	rec3, err := sendAsUser(ctx, map[string]string{
		"account_id": acc.ID, "chat_id": "oc_p2p_zy", "chat_name": "郑宇",
		"chat_type": "p2p", "text": "私聊强制审批优先", "idempotency_key": "k_p2p_both",
	})
	if err != nil {
		t.Fatalf("p2p require_confirm override: %v", err)
	}
	if r := rec3.(SendReceipt); r.Status != "pending_confirmation" || r.ConfirmID == "" {
		t.Fatalf("expected require_confirm to override whitelist for p2p, got %+v", r)
	}

	// 4. Group in BOTH whitelist and require_confirm (matched by chat_id) -> pending_confirmation.
	rec4, err := sendAsUser(ctx, map[string]string{
		"account_id": acc.ID, "chat_id": "oc_grp_both", "chat_name": "产品研发",
		"chat_type": "group", "text": "群聊强制审批优先", "idempotency_key": "k_grp_both",
	})
	if err != nil {
		t.Fatalf("group require_confirm override: %v", err)
	}
	if r := rec4.(SendReceipt); r.Status != "pending_confirmation" || r.ConfirmID == "" {
		t.Fatalf("expected require_confirm to override whitelist for group, got %+v", r)
	}

	// 5. Unlisted chat under policy=whitelist -> pending_confirmation.
	rec5, err := sendAsUser(ctx, map[string]string{
		"account_id": acc.ID, "chat_id": "oc_other", "chat_name": "其他群",
		"chat_type": "group", "text": "未在白名单", "idempotency_key": "k_other",
	})
	if err != nil {
		t.Fatalf("unlisted send: %v", err)
	}
	if r := rec5.(SendReceipt); r.Status != "pending_confirmation" {
		t.Fatalf("expected unlisted chat to require confirmation, got %+v", r)
	}

	// 6. RequireConfirm overrides even draft policy.
	_, err = accountsSave(ctx, map[string]string{
		"id":              acc.ID,
		"platform":        "feishu",
		"send_policy":     "draft",
		"require_confirm": "oc_grp_both",
	})
	if err != nil {
		t.Fatalf("update account to draft: %v", err)
	}
	rec6, err := sendAsUser(ctx, map[string]string{
		"account_id": acc.ID, "chat_id": "oc_grp_both", "chat_name": "产品研发",
		"chat_type": "group", "text": "draft策略下强制审批", "idempotency_key": "k_draft_rc",
	})
	if err != nil {
		t.Fatalf("draft with require_confirm: %v", err)
	}
	if r := rec6.(SendReceipt); r.Status != "pending_confirmation" {
		t.Fatalf("expected require_confirm to override draft policy, got %+v", r)
	}
}

func TestOutboundSendOriginTrackingAndSyncHydration(t *testing.T) {
	ctx := newTestCtx(t)
	ctx.Actor = "web:ui"

	// Fake lark-cli that returns a unique message_id based on the idempotency-key argument.
	fakeBin := filepath.Join(t.TempDir(), "lark-cli")
	script := `#!/bin/sh
ID="om_default"
PREV=""
for arg in "$@"; do
  if [ "$PREV" = "--idempotency-key" ]; then
    ID="om_${arg}"
  fi
  PREV="$arg"
done
printf '{"message_id":"%s"}\n' "$ID"
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake lark-cli: %v", err)
	}
	t.Setenv("ROAMI_LARK_CLI", fakeBin)
	t.Setenv("ROAMI_AGENT_KIND", "")

	accAny, err := accountsSave(ctx, map[string]string{
		"id":          "acc_origin",
		"platform":    "feishu",
		"name":        "飞书测试号",
		"user_id":     "ou_me",
		"send_policy": "whitelist",
		"whitelist":   "oc_chat_1",
		"connected":   "true",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	acc := accAny.(ConnectorAccount)

	// 1. Human manual send via UI composer -> send_origin=human_ui, via_agent=""
	uiRecAny, err := uiSend(ctx, map[string]string{
		"account_id":      acc.ID,
		"chat_id":         "oc_chat_1",
		"chat_name":       "张三",
		"text":            "本人手动发的消息",
		"idempotency_key": "ui_1",
	})
	if err != nil {
		t.Fatalf("uiSend: %v", err)
	}
	uiRec := uiRecAny.(SendReceipt)
	if uiRec.SendOrigin != SendOriginHumanUI || uiRec.ViaAgent != "" {
		t.Fatalf("expected human_ui receipt with empty via_agent, got %+v", uiRec)
	}

	// 2. Agent whitelist direct send WITHOUT explicit via_agent -> defaults to send_origin=agent, via_agent="agent"
	agentDirectAny, err := sendAsUser(ctx, map[string]string{
		"account_id":      acc.ID,
		"chat_id":         "oc_chat_1",
		"chat_name":       "张三",
		"text":            "Agent 默认代发消息",
		"idempotency_key": "agent_1",
	})
	if err != nil {
		t.Fatalf("sendAsUser direct: %v", err)
	}
	agentDirect := agentDirectAny.(SendReceipt)
	if agentDirect.Status != "delivered" || agentDirect.SendOrigin != SendOriginAgent || agentDirect.ViaAgent != "agent" {
		t.Fatalf("expected direct agent receipt, got %+v", agentDirect)
	}

	// 3. Agent send with explicit via_agent to non-whitelisted chat -> pending_confirmation -> confirm-send without via_agent arg
	stagedAny, err := sendAsUser(ctx, map[string]string{
		"account_id":      acc.ID,
		"chat_id":         "oc_chat_confirm",
		"chat_name":       "李四",
		"text":            "Agent 起草待审批",
		"idempotency_key": "agent_cfm_1",
		"via_agent":       "codex",
	})
	if err != nil {
		t.Fatalf("sendAsUser confirm: %v", err)
	}
	staged := stagedAny.(SendReceipt)
	if staged.Status != "pending_confirmation" || staged.ViaAgent != "codex" || staged.SendOrigin != SendOriginAgent {
		t.Fatalf("expected staged receipt preserving via_agent=codex, got %+v", staged)
	}

	plistAny, err := pendingList(ctx, nil)
	if err != nil {
		t.Fatalf("pendingList: %v", err)
	}
	pitems := plistAny.(map[string]any)["items"].([]PendingSendRecord)
	if len(pitems) != 1 || pitems[0].ViaAgent != "codex" {
		t.Fatalf("expected 1 pending item with via_agent=codex, got %+v", pitems)
	}

	// Confirm without passing via_agent: backend must still preserve via_agent="codex" and mark agent_approved.
	cfmRecAny, err := confirmSend(ctx, map[string]string{
		"confirm_id":    pitems[0].ConfirmID,
		"confirm_token": pitems[0].ConfirmToken,
	})
	if err != nil {
		t.Fatalf("confirmSend: %v", err)
	}
	cfmRec := cfmRecAny.(SendReceipt)
	if cfmRec.Status != "delivered" || cfmRec.SendOrigin != SendOriginAgentApproved || cfmRec.ViaAgent != "codex" {
		t.Fatalf("expected agent_approved receipt with via_agent=codex, got %+v", cfmRec)
	}

	// 4. Native Feishu client outbound message merged via sync -> send_origin=human, via_agent=""
	// Also test dedup: re-syncing agent_1 message_id must NOT wipe send_origin/via_agent.
	added, err := mergeMessagesDedup(ctx, []ConnectorMessage{
		{
			ID:          "om_native_human_1",
			AccountID:   acc.ID,
			Platform:    "feishu",
			ChatID:      "oc_chat_1",
			ChatName:    "张三",
			ChatType:    "p2p",
			SenderID:    "ou_me",
			SenderName:  "颜丙政",
			Direction:   "outbound",
			Text:        "我在飞书客户端直接发的",
			CreatedAtMs: time.Now().UnixMilli() + 10,
		},
		{
			ID:          agentDirect.MessageID,
			AccountID:   acc.ID,
			Platform:    "feishu",
			ChatID:      "oc_chat_1",
			ChatName:    "张三",
			ChatType:    "p2p",
			SenderID:    "ou_me",
			SenderName:  "颜丙政",
			Direction:   "outbound",
			Text:        "Agent 默认代发消息",
			CreatedAtMs: time.Now().UnixMilli(),
		},
	})
	if err != nil {
		t.Fatalf("mergeMessagesDedup: %v", err)
	}
	if added != 1 {
		t.Fatalf("expected 1 new message added (agent_1 deduped), got %d", added)
	}

	// 5. Verify messageList and connectorQuery expose consistent origins.
	msgListAny, err := messageList(ctx, map[string]string{"account_id": acc.ID, "chat_id": "oc_chat_1"})
	if err != nil {
		t.Fatalf("messageList: %v", err)
	}
	msgs := msgListAny.(map[string]any)["items"].([]ConnectorMessage)
	byID := map[string]ConnectorMessage{}
	for _, m := range msgs {
		byID[m.ID] = m
	}
	if m := byID[uiRec.MessageID]; m.SendOrigin != SendOriginHumanUI || m.ViaAgent != "" {
		t.Fatalf("ui message origin mismatch: %+v", m)
	}
	if m := byID[agentDirect.MessageID]; m.SendOrigin != SendOriginAgent || m.ViaAgent != "agent" {
		t.Fatalf("agent direct message origin mismatch after sync dedup: %+v", m)
	}
	if m := byID["om_native_human_1"]; m.SendOrigin != SendOriginHuman || m.ViaAgent != "" {
		t.Fatalf("native client message origin mismatch: %+v", m)
	}

	// Verify confirmed chat message
	cfmListAny, err := messageList(ctx, map[string]string{"account_id": acc.ID, "chat_id": "oc_chat_confirm"})
	if err != nil {
		t.Fatalf("messageList confirm chat: %v", err)
	}
	cfmMsgs := cfmListAny.(map[string]any)["items"].([]ConnectorMessage)
	if len(cfmMsgs) != 1 || cfmMsgs[0].SendOrigin != SendOriginAgentApproved || cfmMsgs[0].ViaAgent != "codex" {
		t.Fatalf("confirmed agent message mismatch: %+v", cfmMsgs)
	}

	// Verify connectorQuery rawExt carries sendOrigin and viaAgent
	qAny, err := connectorQuery(ctx, map[string]string{"account_id": acc.ID, "thread_id": "oc_chat_confirm"})
	if err != nil {
		t.Fatalf("connectorQuery: %v", err)
	}
	qRes := qAny.(sdk.ConnectorQueryResponse)
	if qRes.Count != 1 || qRes.Items[0].RawExt["sendOrigin"] != SendOriginAgentApproved || qRes.Items[0].RawExt["viaAgent"] != "codex" {
		t.Fatalf("expected connectorQuery rawExt sendOrigin=agent_approved viaAgent=codex, got %+v", qRes)
	}

	// 6. Verify backfill hydration: if local messages are cleared and re-synced from platform,
	// mergeMessagesDedup restores SendOrigin & ViaAgent from SendReceipt storage.
	if err := saveMessages(ctx, []ConnectorMessage{}); err != nil {
		t.Fatalf("clear messages: %v", err)
	}
	if _, err := mergeMessagesDedup(ctx, []ConnectorMessage{
		{
			ID:          cfmRec.MessageID,
			AccountID:   acc.ID,
			Platform:    "feishu",
			ChatID:      "oc_chat_confirm",
			ChatName:    "李四",
			ChatType:    "p2p",
			SenderID:    "ou_me",
			SenderName:  "颜丙政",
			Direction:   "outbound",
			Text:        "Agent 起草待审批",
			CreatedAtMs: time.Now().UnixMilli(),
		},
	}); err != nil {
		t.Fatalf("backfill mergeMessagesDedup: %v", err)
	}
	reloadedAny, err := messageList(ctx, map[string]string{"account_id": acc.ID, "chat_id": "oc_chat_confirm"})
	if err != nil {
		t.Fatalf("reloaded messageList: %v", err)
	}
	reloaded := reloadedAny.(map[string]any)["items"].([]ConnectorMessage)
	if len(reloaded) != 1 || reloaded[0].SendOrigin != SendOriginAgentApproved || reloaded[0].ViaAgent != "codex" {
		t.Fatalf("expected backfill to restore agent_approved/codex from receipt store, got %+v", reloaded)
	}
}

func TestOutboundOriginEdgeCasesAndReceiptHealing(t *testing.T) {
	ctx := newTestCtx(t)
	ctx.Actor = "web:ui"

	// Process-global ROAMI_AGENT_KIND must NOT leak into resolveAgentLabel.
	t.Setenv("ROAMI_AGENT_KIND", "stale-daemon-agent")
	if got := resolveAgentLabel(""); got != "agent" {
		t.Fatalf("expected resolveAgentLabel(\"\") == \"agent\", got %q", got)
	}

	fakeBin := filepath.Join(t.TempDir(), "dws")
	script := "#!/bin/sh\necho '{\"openMessageId\":\"dt_msg_1\"}'\n"
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake dws: %v", err)
	}
	t.Setenv("ROAMI_DWS_CLI", fakeBin)

	// DingTalk account with empty UserID.
	accAny, err := accountsSave(ctx, map[string]string{
		"id":          "acc_dt_origin",
		"platform":    "dingtalk",
		"name":        "钉钉测试号",
		"send_policy": "confirm",
		"connected":   "true",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	acc := accAny.(ConnectorAccount)

	// Stage with via_agent="reviewer" and confirm while passing a conflicting via_agent="hijack".
	stagedAny, err := sendAsUser(ctx, map[string]string{
		"account_id":      acc.ID,
		"chat_id":         "cid_1",
		"chat_name":       "研发群",
		"chat_type":       "group",
		"text":            "发版已完成",
		"idempotency_key": "dt_k1",
		"via_agent":       "reviewer",
	})
	if err != nil {
		t.Fatalf("sendAsUser: %v", err)
	}
	staged := stagedAny.(SendReceipt)
	plistAny, _ := pendingList(ctx, nil)
	pitems := plistAny.(map[string]any)["items"].([]PendingSendRecord)
	cfmAny, err := confirmSend(ctx, map[string]string{
		"confirm_id":    staged.ConfirmID,
		"confirm_token": pitems[0].ConfirmToken,
		"via_agent":     "hijack",
	})
	if err != nil {
		t.Fatalf("confirmSend: %v", err)
	}
	cfm := cfmAny.(SendReceipt)
	if cfm.ViaAgent != "reviewer" || cfm.SendOrigin != SendOriginAgentApproved {
		t.Fatalf("confirmSend must preserve staged via_agent=reviewer, got %+v", cfm)
	}

	// Simulate sync-race where the message in storage was saved as inbound / human before receipt healing.
	nowMs := time.Now().UnixMilli()
	if err := saveMessages(ctx, []ConnectorMessage{
		{
			ID:          "dt_msg_1",
			AccountID:   acc.ID,
			Platform:    "dingtalk",
			ChatID:      "cid_1",
			ChatName:    "研发群",
			ChatType:    "group",
			SenderID:    "u_me_unknown",
			SenderName:  "我",
			Direction:   "inbound",
			Text:        "发版已完成",
			SendOrigin:  SendOriginHuman,
			CreatedAtMs: nowMs,
		},
	}); err != nil {
		t.Fatalf("saveMessages: %v", err)
	}

	// workbenchBootstrap, messageList and digestBuild heal direction -> outbound and
	// origin -> agent_approved/reviewer from SendReceipt (chatList / connectorQuery
	// are covered in attribution_test.go).
	bootAny, err := workbenchBootstrap(ctx, nil)
	if err != nil {
		t.Fatalf("workbenchBootstrap: %v", err)
	}
	bootMsgs := bootAny.(map[string]any)["messages_by_chat"].(map[string][]ConnectorMessage)[acc.ID+":cid_1"]
	if len(bootMsgs) != 1 || bootMsgs[0].Direction != "outbound" || bootMsgs[0].SendOrigin != SendOriginAgentApproved || bootMsgs[0].ViaAgent != "reviewer" {
		t.Fatalf("bootstrap failed to heal from receipt: %+v", bootMsgs)
	}

	mlAny, err := messageList(ctx, map[string]string{"account_id": acc.ID, "chat_id": "cid_1"})
	if err != nil {
		t.Fatalf("messageList: %v", err)
	}
	ml := mlAny.(map[string]any)["items"].([]ConnectorMessage)
	if len(ml) != 1 || ml[0].Direction != "outbound" || ml[0].SendOrigin != SendOriginAgentApproved || ml[0].ViaAgent != "reviewer" {
		t.Fatalf("messageList failed to heal from receipt: %+v", ml)
	}

	digestAny, err := digestBuild(ctx, map[string]string{"hours": "24", "account_id": acc.ID})
	if err != nil {
		t.Fatalf("digestBuild: %v", err)
	}
	digestMap := digestAny.(map[string]any)
	dChats := digestMap["chats"].([]DigestChatGroup)
	dItems := digestMap["items"].([]sdk.ConnectorItem)
	if len(dChats) != 1 || len(dChats[0].Messages) != 1 ||
		dChats[0].Messages[0].Direction != "outbound" ||
		dChats[0].Messages[0].SendOrigin != SendOriginAgentApproved ||
		dChats[0].Messages[0].ViaAgent != "reviewer" {
		t.Fatalf("digestBuild chats failed to heal from receipt: %+v", dChats)
	}
	if len(dItems) != 1 || dItems[0].Direction != "outbound" || dItems[0].RawExt["sendOrigin"] != SendOriginAgentApproved || dItems[0].RawExt["viaAgent"] != "reviewer" {
		t.Fatalf("digestBuild items failed to heal from receipt: %+v", dItems)
	}

	// Legacy receipt (SendOrigin == "", ViaAgent == "concierge") dedup heals once without rewriting on repeat sync.
	sends, _ := loadJSONMap[SendReceipt](ctx, storageSendsKey)
	sends[acc.ID+":legacy_k"] = SendReceipt{
		Status:     "delivered",
		AccountID:  acc.ID,
		MessageID:  "dt_legacy_1",
		ViaAgent:   "concierge",
		SendOrigin: "",
	}
	_ = saveJSONMap(ctx, storageSendsKey, sends)
	_ = saveMessages(ctx, []ConnectorMessage{
		{
			ID:          "dt_legacy_1",
			AccountID:   acc.ID,
			Platform:    "dingtalk",
			ChatID:      "cid_1",
			Direction:   "inbound",
			Text:        "legacy agent msg",
			CreatedAtMs: nowMs,
		},
	})
	writes := 0
	origSet := kvSet
	kvSet = func(c *sdk.Ctx, k, v string) error {
		if k == storageMessagesKey {
			writes++
		}
		return origSet(c, k, v)
	}
	t.Cleanup(func() { kvSet = origSet })

	incoming := []ConnectorMessage{{ID: "dt_legacy_1", AccountID: acc.ID, Platform: "dingtalk", ChatID: "cid_1", Direction: "inbound", Text: "legacy agent msg", CreatedAtMs: nowMs}}
	if _, err := mergeMessagesDedup(ctx, incoming); err != nil {
		t.Fatalf("mergeMessagesDedup #1: %v", err)
	}
	if writes != 1 {
		t.Fatalf("expected 1 heal write on first sync, got %d", writes)
	}
	if _, err := mergeMessagesDedup(ctx, incoming); err != nil {
		t.Fatalf("mergeMessagesDedup #2: %v", err)
	}
	if writes != 1 {
		t.Fatalf("expected 0 writes on repeat sync (no dirty loop), got %d", writes)
	}

	// Contradictory human + via_agent normalizes cleanly by clearing via_agent.
	contradictory := normalizeOutboundOrigin(ConnectorMessage{
		Direction:         "outbound",
		SendOrigin:        SendOriginHuman,
		ViaAgent:          "stale",
		AgentSessionID:    "2026-1229-1827-1b08",
		AgentSessionLabel: "不应保留",
	}, nil)
	if contradictory.SendOrigin != SendOriginHuman || contradictory.ViaAgent != "" || contradictory.AgentSessionID != "" || contradictory.AgentSessionLabel != "" {
		t.Fatalf("expected human origin to clear contradictory agent fields, got %+v", contradictory)
	}
}

func TestCallerContextAgentAndSessionAttribution(t *testing.T) {
	ctx := newTestCtx(t)
	ctx.Actor = "web:ui"

	fakeBin := filepath.Join(t.TempDir(), "lark-cli")
	script := `#!/bin/sh
ID="om_caller_default"
PREV=""
for arg in "$@"; do
  if [ "$PREV" = "--idempotency-key" ]; then
    ID="om_${arg}"
  fi
  PREV="$arg"
done
printf '{"message_id":"%s"}\n' "$ID"
`
	if err := os.WriteFile(fakeBin, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake lark-cli: %v", err)
	}
	t.Setenv("ROAMI_LARK_CLI", fakeBin)

	accAny, err := accountsSave(ctx, map[string]string{
		"id":          "acc_caller",
		"platform":    "feishu",
		"name":        "飞书·工作号",
		"user_id":     "ou_me",
		"send_policy": "whitelist",
		"whitelist":   "oc_direct",
		"connected":   "true",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	acc := accAny.(ConnectorAccount)

	// 1. Direct send with host-injected CallerContext (Claude session).
	callerCtx := &sdk.Ctx{
		Actor:  "cli:ai",
		Config: map[string]string{},
		Caller: &sdk.CallerContext{
			SessionID:    "2026-1229-1827-1b08",
			SessionLabel: "PR5770冲突解决",
			AgentKind:    "claude",
		},
	}
	directAny, err := sendAsUser(callerCtx, map[string]string{
		"account_id":      acc.ID,
		"chat_id":         "oc_direct",
		"chat_name":       "张永波",
		"text":            "冲突已解完",
		"idempotency_key": "caller_direct_1",
	})
	if err != nil {
		t.Fatalf("sendAsUser direct with caller: %v", err)
	}
	direct := directAny.(SendReceipt)
	if direct.ViaAgent != "claude" || direct.AgentSessionID != "2026-1229-1827-1b08" || direct.AgentSessionLabel != "PR5770冲突解决" {
		t.Fatalf("unexpected direct caller attribution: %+v", direct)
	}

	// 2. Pending confirmation staged by Swarm Codex member -> confirmed by Web UI.
	swarmCtx := &sdk.Ctx{
		Actor:  "cli:ai",
		Config: map[string]string{},
		Caller: &sdk.CallerContext{
			SessionID:    "2026-1229-1840-9abc",
			SessionLabel: "自动Review跟进",
			AgentKind:    "codex",
			SwarmID:      "sw-1",
			MemberID:     "reviewer",
		},
	}
	stagedAny, err := sendAsUser(swarmCtx, map[string]string{
		"account_id":      acc.ID,
		"chat_id":         "oc_confirm",
		"chat_name":       "林晓",
		"text":            "Review 已通过",
		"idempotency_key": "caller_cfm_1",
	})
	if err != nil {
		t.Fatalf("sendAsUser staged with swarm caller: %v", err)
	}
	staged := stagedAny.(SendReceipt)
	if staged.Status != "pending_confirmation" || staged.ViaAgent != "codex · reviewer" ||
		staged.AgentSessionID != "2026-1229-1840-9abc" || staged.AgentSessionLabel != "自动Review跟进" {
		t.Fatalf("unexpected staged swarm attribution: %+v", staged)
	}

	plistAny, _ := pendingList(ctx, nil)
	pitems := plistAny.(map[string]any)["items"].([]PendingSendRecord)
	cfmAny, err := confirmSend(ctx, map[string]string{
		"confirm_id":    staged.ConfirmID,
		"confirm_token": pitems[0].ConfirmToken,
	})
	if err != nil {
		t.Fatalf("confirmSend: %v", err)
	}
	cfm := cfmAny.(SendReceipt)
	if cfm.SendOrigin != SendOriginAgentApproved || cfm.ViaAgent != "codex · reviewer" ||
		cfm.AgentSessionID != "2026-1229-1840-9abc" || cfm.AgentSessionLabel != "自动Review跟进" {
		t.Fatalf("confirmSend did not preserve swarm caller attribution: %+v", cfm)
	}

	// connectorQuery exposes session ID and label.
	qAny, err := connectorQuery(ctx, map[string]string{"account_id": acc.ID, "thread_id": "oc_confirm"})
	if err != nil {
		t.Fatalf("connectorQuery: %v", err)
	}
	qRes := qAny.(sdk.ConnectorQueryResponse)
	if qRes.Count != 1 || qRes.Items[0].RawExt["agentSessionId"] != "2026-1229-1840-9abc" || qRes.Items[0].RawExt["agentSessionLabel"] != "自动Review跟进" {
		t.Fatalf("connectorQuery missing session rawExt: %+v", qRes)
	}
}

func TestResolvePlatformCLICommandMediaFlags(t *testing.T) {
	fakeLark := filepath.Join(t.TempDir(), "lark-cli")
	if err := os.WriteFile(fakeLark, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake lark-cli: %v", err)
	}
	t.Setenv("ROAMI_LARK_CLI", fakeLark)

	fakeDws := filepath.Join(t.TempDir(), "dws")
	if err := os.WriteFile(fakeDws, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write fake dws: %v", err)
	}
	t.Setenv("ROAMI_DWS_CLI", fakeDws)

	feishuAcc := ConnectorAccount{Platform: "feishu", Profile: "work"}
	cases := []struct {
		name     string
		chatID   string
		media    sendMedia
		mediaArg string
		wantFlag string
		wantVal  string
	}{
		{"image", "oc_123", sendMedia{Kind: "image"}, "uploads/up_1.png", "--image", "uploads/up_1.png"},
		{"file", "oc_123", sendMedia{Kind: "file"}, "uploads/up_2.pdf", "--file", "uploads/up_2.pdf"},
		{"audio", "ou_456", sendMedia{Kind: "audio"}, "uploads/up_3.opus", "--audio", "uploads/up_3.opus"},
	}
	for _, tc := range cases {
		t.Run("feishu_"+tc.name, func(t *testing.T) {
			bin, args, err := resolvePlatformCLICommand(feishuAcc, tc.chatID, "p2p", "", tc.media, tc.mediaArg, "idem_1")
			if err != nil {
				t.Fatalf("resolvePlatformCLICommand: %v", err)
			}
			if bin != fakeLark {
				t.Fatalf("bin = %q, want %q", bin, fakeLark)
			}
			joined := strings.Join(args, " ")
			if !strings.Contains(joined, "--profile work") {
				t.Fatalf("expected --profile work in %q", joined)
			}
			if !strings.Contains(joined, tc.wantFlag+" "+tc.wantVal) {
				t.Fatalf("expected %s %s in %q", tc.wantFlag, tc.wantVal, joined)
			}
			if strings.Contains(joined, "--text") {
				t.Fatalf("media command must not contain --text: %q", joined)
			}
		})
	}

	dtAcc := ConnectorAccount{Platform: "dingtalk"}
	bin, args, err := resolvePlatformCLICommand(dtAcc, "cid_1", "group", "", sendMedia{Kind: "file"}, "uploads/doc.pdf", "idem_dt")
	if err != nil || bin != fakeDws {
		t.Fatalf("dingtalk resolve failed: bin=%q err=%v", bin, err)
	}
	if !strings.Contains(strings.Join(args, " "), "--file uploads/doc.pdf") {
		t.Fatalf("expected --file uploads/doc.pdf in dingtalk args: %v", args)
	}
}

func TestMediaStagingRelativePathTranscodeAndCleanup(t *testing.T) {
	ctx := newTestCtx(t)
	ctx.Actor = "web:ui"

	tmp := t.TempDir()
	logFile := filepath.Join(tmp, "lark.log")
	ffmpegLog := filepath.Join(tmp, "ffmpeg.log")

	// Fake lark-cli that enforces lark-cli rules: rejects absolute paths or "..",
	// checks that staged local relative paths exist inside cwd, and logs invocations.
	fakeLark := filepath.Join(tmp, "lark-cli")
	larkScript := `#!/bin/sh
LOG="` + logFile + `"
PREV=""
ID="om_media"
for arg in "$@"; do
  if [ "$PREV" = "--idempotency-key" ]; then
    ID="om_${arg}"
  fi
  if [ "$PREV" = "--image" ] || [ "$PREV" = "--file" ] || [ "$PREV" = "--audio" ]; then
    case "$arg" in
      /*|*..*)
        echo "absolute or parent path rejected: $arg" >&2
        exit 2
        ;;
      uploads/*)
        if [ ! -f "$arg" ]; then
          echo "staged file missing in cwd ($(pwd)): $arg" >&2
          exit 3
        fi
        ;;
    esac
  fi
  PREV="$arg"
done
printf 'PWD=%s ARGS=%s\n' "$(pwd)" "$*" >> "$LOG"
printf '{"message_id":"%s"}\n' "$ID"
`
	if err := os.WriteFile(fakeLark, []byte(larkScript), 0o755); err != nil {
		t.Fatalf("write fake lark-cli: %v", err)
	}
	t.Setenv("ROAMI_LARK_CLI", fakeLark)

	// Fake ffmpeg that records args and creates the output .opus file.
	fakeFFmpeg := filepath.Join(tmp, "ffmpeg")
	ffmpegScript := `#!/bin/sh
printf '%s\n' "$*" >> "` + ffmpegLog + `"
OUT=""
for arg in "$@"; do
  OUT="$arg"
done
printf 'OggS_fake_opus' > "$OUT"
`
	if err := os.WriteFile(fakeFFmpeg, []byte(ffmpegScript), 0o755); err != nil {
		t.Fatalf("write fake ffmpeg: %v", err)
	}
	t.Setenv("ROAMI_FFMPEG", fakeFFmpeg)

	cliHome := filepath.Join(tmp, "cli_home")
	accWithHomeAny, err := accountsSave(ctx, map[string]string{
		"id":          "acc_home",
		"platform":    "feishu",
		"name":        "飞书·有Home",
		"cli_home":    cliHome,
		"send_policy": "whitelist",
		"whitelist":   "oc_media",
		"connected":   "true",
	})
	if err != nil {
		t.Fatalf("accountsSave with home: %v", err)
	}
	accWithHome := accWithHomeAny.(ConnectorAccount)

	accNoHomeAny, err := accountsSave(ctx, map[string]string{
		"id":          "acc_nohome",
		"platform":    "feishu",
		"name":        "飞书·无Home",
		"send_policy": "whitelist",
		"whitelist":   "oc_media",
		"connected":   "true",
	})
	if err != nil {
		t.Fatalf("accountsSave without home: %v", err)
	}
	accNoHome := accNoHomeAny.(ConnectorAccount)

	// 1. Local absolute image path with CLIHome set -> staged under <CLIHome>/uploads/<rand>.png and cleaned up.
	srcImg := filepath.Join(tmp, "diagram.png")
	if err := os.WriteFile(srcImg, []byte("\x89PNG\r\n\x1a\nfake"), 0o600); err != nil {
		t.Fatalf("write srcImg: %v", err)
	}
	recImgAny, err := sendAsUser(ctx, map[string]string{
		"account_id":      accWithHome.ID,
		"chat_id":         "oc_media",
		"image":           srcImg,
		"idempotency_key": "k_img_local",
	})
	if err != nil {
		t.Fatalf("sendAsUser local image: %v", err)
	}
	recImg := recImgAny.(SendReceipt)
	if recImg.Status != "delivered" || recImg.MediaKind != "image" || recImg.MediaName != "diagram.png" || recImg.Text != "[Image: diagram.png]" {
		t.Fatalf("unexpected local image receipt: %+v", recImg)
	}
	if entries, err := os.ReadDir(filepath.Join(cliHome, "uploads")); err != nil || len(entries) != 0 {
		t.Fatalf("expected uploads dir cleaned up after send, entries=%v err=%v", entries, err)
	}

	// 2. Webview base64 audio (.webm) with NO CLIHome -> dedicated temp staging dir, ffmpeg transcode to .opus, cleaned up.
	rawAudioB64 := "data:audio/webm;base64," + base64.StdEncoding.EncodeToString([]byte("fake-webm-audio-bytes"))
	recAudioAny, err := uiSend(ctx, map[string]string{
		"account_id":        accNoHome.ID,
		"chat_id":           "oc_media",
		"media_kind":        "audio",
		"media_name":        "voice-note.webm",
		"media_data_base64": rawAudioB64,
		"idempotency_key":   "k_audio_ui",
	})
	if err != nil {
		t.Fatalf("uiSend audio: %v", err)
	}
	recAudio := recAudioAny.(SendReceipt)
	if recAudio.Status != "delivered" || recAudio.MediaKind != "audio" || recAudio.SendOrigin != SendOriginHumanUI || recAudio.Text != "[Audio: voice-note.webm]" {
		t.Fatalf("unexpected audio receipt: %+v", recAudio)
	}
	ffBytes, err := os.ReadFile(ffmpegLog)
	if err != nil {
		t.Fatalf("expected ffmpeg to be called for .webm audio: %v", err)
	}
	if !strings.Contains(string(ffBytes), "-c:a libopus -b:a 32k") || !strings.Contains(string(ffBytes), ".opus") {
		t.Fatalf("unexpected ffmpeg args: %s", string(ffBytes))
	}
	larkLogBytes, err := os.ReadFile(logFile)
	if err != nil {
		t.Fatalf("read lark log: %v", err)
	}
	logLines := strings.Split(strings.TrimSpace(string(larkLogBytes)), "\n")
	if len(logLines) != 2 || !strings.Contains(logLines[1], "--audio uploads/") || !strings.Contains(logLines[1], ".opus") {
		t.Fatalf("expected --audio uploads/*.opus in lark log, got:\n%s", string(larkLogBytes))
	}
	// Temp staging dir used by accNoHome must be cleaned up.
	pwdField := strings.TrimPrefix(strings.SplitN(logLines[1], " ", 2)[0], "PWD=")
	if _, err := os.Stat(pwdField); !os.IsNotExist(err) {
		t.Fatalf("expected temporary staging dir %q to be removed, stat err=%v", pwdField, err)
	}

	// 3. Native .opus audio skips ffmpeg.
	opusSrc := filepath.Join(tmp, "already.opus")
	if err := os.WriteFile(opusSrc, []byte("OggS_direct"), 0o600); err != nil {
		t.Fatalf("write opusSrc: %v", err)
	}
	if _, err := sendAsUser(ctx, map[string]string{
		"account_id":      accWithHome.ID,
		"chat_id":         "oc_media",
		"audio":           opusSrc,
		"idempotency_key": "k_opus_direct",
	}); err != nil {
		t.Fatalf("sendAsUser .opus: %v", err)
	}
	ffBytesAfter, _ := os.ReadFile(ffmpegLog)
	if len(strings.Split(strings.TrimSpace(string(ffBytesAfter)), "\n")) != 1 {
		t.Fatalf("expected .opus to skip ffmpeg, ffmpeg log:\n%s", string(ffBytesAfter))
	}

	// 4. Feishu key & URL pass through directly without staging.
	if _, err := sendAsUser(ctx, map[string]string{
		"account_id":      accWithHome.ID,
		"chat_id":         "oc_media",
		"image":           "img_v3_key_123",
		"idempotency_key": "k_img_key",
	}); err != nil {
		t.Fatalf("sendAsUser image key: %v", err)
	}
	larkLogBytes, _ = os.ReadFile(logFile)
	if !strings.Contains(string(larkLogBytes), "--image img_v3_key_123") {
		t.Fatalf("expected direct image key in lark log:\n%s", string(larkLogBytes))
	}

	// 5. Validation errors: empty text+media, multiple media flags, oversized base64.
	if _, err := sendAsUser(ctx, map[string]string{"account_id": accWithHome.ID, "chat_id": "oc_media"}); err == nil {
		t.Fatalf("expected error when both text and media are empty")
	}
	if _, err := sendAsUser(ctx, map[string]string{"account_id": accWithHome.ID, "chat_id": "oc_media", "image": srcImg, "file": srcImg}); err == nil {
		t.Fatalf("expected error when multiple media flags are provided")
	}
	oversized := strings.Repeat("A", ((maxUploadMediaBytes+2)/3)*4+64)
	if _, err := uiSend(ctx, map[string]string{
		"account_id":        accWithHome.ID,
		"chat_id":           "oc_media",
		"media_kind":        "file",
		"media_name":        "huge.bin",
		"media_data_base64": oversized,
	}); err == nil {
		t.Fatalf("expected error for >15MB base64 payload")
	}
}

func TestMediaCombinedTextAndPendingApproval(t *testing.T) {
	ctx := newTestCtx(t)
	ctx.Actor = "web:ui"

	tmp := t.TempDir()
	logFile := filepath.Join(tmp, "lark_combo.log")
	fakeLark := filepath.Join(tmp, "lark-cli")
	script := `#!/bin/sh
PREV=""
ID="om_x"
for arg in "$@"; do
  if [ "$PREV" = "--idempotency-key" ]; then
    ID="om_${arg}"
  fi
  PREV="$arg"
done
printf '%s\n' "$*" >> "` + logFile + `"
printf '{"message_id":"%s"}\n' "$ID"
`
	if err := os.WriteFile(fakeLark, []byte(script), 0o755); err != nil {
		t.Fatalf("write fake lark-cli: %v", err)
	}
	t.Setenv("ROAMI_LARK_CLI", fakeLark)

	accAny, err := accountsSave(ctx, map[string]string{
		"id":          "acc_combo",
		"platform":    "feishu",
		"name":        "飞书审批号",
		"send_policy": "confirm",
		"connected":   "true",
	})
	if err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	acc := accAny.(ConnectorAccount)

	// 1. Webview uiSend with both image (base64) + text sends media first, then text, and stores 2 local messages.
	imgB64 := base64.StdEncoding.EncodeToString([]byte("\x89PNG\r\n\x1a\nmock"))
	recAny, err := uiSend(ctx, map[string]string{
		"account_id":        acc.ID,
		"chat_id":           "oc_combo",
		"chat_name":         "产品群",
		"text":              "请看最新截图",
		"media_kind":        "image",
		"media_name":        "ui-shot.png",
		"media_data_base64": imgB64,
		"idempotency_key":   "combo_1",
	})
	if err != nil {
		t.Fatalf("uiSend combo: %v", err)
	}
	rec := recAny.(SendReceipt)
	if rec.Status != "delivered" || rec.MessageID != "om_combo_1_t" || rec.MediaMessageID != "om_combo_1_m" || rec.MediaKind != "image" {
		t.Fatalf("unexpected combo receipt: %+v", rec)
	}
	mlAny, err := messageList(ctx, map[string]string{"account_id": acc.ID, "chat_id": "oc_combo"})
	if err != nil {
		t.Fatalf("messageList: %v", err)
	}
	msgs := mlAny.(map[string]any)["items"].([]ConnectorMessage)
	if len(msgs) != 2 || msgs[0].Text != "[Image: ui-shot.png]" || msgs[1].Text != "请看最新截图" {
		t.Fatalf("expected [image, text] messages in order, got %+v", msgs)
	}

	// 2. Agent connectorAct with local file on confirm-policy account stages PendingSendRecord with MediaKind/MediaPath/MediaName.
	docPath := filepath.Join(tmp, "report.pdf")
	if err := os.WriteFile(docPath, []byte("%PDF-1.4 fake"), 0o600); err != nil {
		t.Fatalf("write docPath: %v", err)
	}
	stagedAny, err := connectorAct(ctx, map[string]string{
		"account_id":      acc.ID,
		"thread_id":       "oc_approve",
		"chat_name":       "张总",
		"text":            "这是本周周报",
		"file":            docPath,
		"via_agent":       "codex",
		"idempotency_key": "cfm_file_1",
	})
	if err != nil {
		t.Fatalf("connectorAct file: %v", err)
	}
	staged := stagedAny.(SendReceipt)
	if staged.Status != "pending_confirmation" || staged.MediaKind != "file" || staged.MediaName != "report.pdf" {
		t.Fatalf("unexpected staged receipt: %+v", staged)
	}

	plistAny, err := pendingList(ctx, nil)
	if err != nil {
		t.Fatalf("pendingList: %v", err)
	}
	pitems := plistAny.(map[string]any)["items"].([]PendingSendRecord)
	if len(pitems) != 1 || pitems[0].MediaKind != "file" || pitems[0].MediaPath != docPath || pitems[0].MediaName != "report.pdf" {
		t.Fatalf("pending record missing media metadata: %+v", pitems)
	}

	// Confirming sends the real file + text and preserves agent_approved/codex.
	cfmAny, err := confirmSend(ctx, map[string]string{
		"confirm_id":    pitems[0].ConfirmID,
		"confirm_token": pitems[0].ConfirmToken,
		"text":          "已审核，附上本周周报",
	})
	if err != nil {
		t.Fatalf("confirmSend with media: %v", err)
	}
	cfm := cfmAny.(SendReceipt)
	if cfm.Status != "delivered" || cfm.SendOrigin != SendOriginAgentApproved || cfm.ViaAgent != "codex" || cfm.MediaKind != "file" || cfm.MediaMessageID != "om_cfm_file_1_m" {
		t.Fatalf("unexpected confirmSend media receipt: %+v", cfm)
	}
	apMsgsAny, _ := messageList(ctx, map[string]string{"account_id": acc.ID, "chat_id": "oc_approve"})
	apMsgs := apMsgsAny.(map[string]any)["items"].([]ConnectorMessage)
	if len(apMsgs) != 2 || apMsgs[0].Text != `<file name="report.pdf"/>` || apMsgs[1].Text != "已审核，附上本周周报" || apMsgs[0].SendOrigin != SendOriginAgentApproved {
		t.Fatalf("expected approved [file, text] messages, got %+v", apMsgs)
	}
}
