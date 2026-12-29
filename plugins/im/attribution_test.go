package im

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func itoa(i int) string { return strconv.Itoa(i) }
func pad2(i int) string { return fmt.Sprintf("%02d", i) }

func jsonRoundTrip(t *testing.T, v any) []map[string]any {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var out []map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return out
}

func setupFakeLark(t *testing.T) {
	t.Helper()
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
}

func TestAttributionPrecedenceAndSpoofingGuards(t *testing.T) {
	ctx := newTestCtx(t)
	setupFakeLark(t)
	if _, err := accountsSave(ctx, map[string]string{
		"id": "acc_attr", "platform": "feishu", "name": "飞书", "user_id": "ou_me",
		"send_policy": "whitelist", "whitelist": "oc_direct", "connected": "true",
	}); err != nil {
		t.Fatalf("accountsSave: %v", err)
	}

	// Host caller context wins over caller-supplied args.
	callerCtx := &sdk.Ctx{Actor: "cli:ai", Config: map[string]string{}, Caller: &sdk.CallerContext{
		SessionID: "2026-1229-1827-1b08", SessionLabel: "真实会话", AgentKind: "claude",
	}}
	recAny, err := sendAsUser(callerCtx, map[string]string{
		"account_id": "acc_attr", "chat_id": "oc_direct", "text": "hi", "idempotency_key": "spoof_1",
		"via_agent": "codex", "agent_session_id": "other", "agent_session_label": "财务审批",
	})
	if err != nil {
		t.Fatalf("sendAsUser: %v", err)
	}
	if r := recAny.(SendReceipt); r.ViaAgent != "claude" || r.AgentSessionID != "2026-1229-1827-1b08" || r.AgentSessionLabel != "真实会话" || r.SendOrigin != SendOriginAgent {
		t.Fatalf("host caller must be authoritative, got %+v", r)
	}

	// Reserved sentinels can never make a direct send look user-approved.
	for i, spoof := range []string{"approved", "APPROVED", "human", "human_ui", "agent_approved"} {
		recAny, err := sendAsUser(ctx, map[string]string{
			"account_id": "acc_attr", "chat_id": "oc_direct", "text": "x",
			"idempotency_key": "sentinel_" + string(rune('a'+i)), "via_agent": spoof,
		})
		if err != nil {
			t.Fatalf("sendAsUser %q: %v", spoof, err)
		}
		if r := recAny.(SendReceipt); r.ViaAgent != "agent" || r.SendOrigin != SendOriginAgent {
			t.Fatalf("via_agent=%q must normalize to generic agent, got %+v", spoof, r)
		}
	}

	// Native worker role carries its role; main maps to home.
	workerCtx := &sdk.Ctx{Actor: "cli:ai", Config: map[string]string{}, Caller: &sdk.CallerContext{AgentKind: "native", CallerRole: "worker"}}
	if attr := resolveAgentAttribution(workerCtx, nil); attr.ViaAgent != "native · worker" {
		t.Fatalf("expected native · worker, got %+v", attr)
	}
	homeCtx := &sdk.Ctx{Actor: "cli:ai", Config: map[string]string{}, Caller: &sdk.CallerContext{AgentKind: "home", CallerRole: "main"}}
	if attr := resolveAgentAttribution(homeCtx, nil); attr.ViaAgent != "home" {
		t.Fatalf("expected home, got %+v", attr)
	}

	// Long / control-character labels are sanitized.
	long := "evil\x1b[31m" + strings.Repeat("y", 300)
	if attr := resolveAgentAttribution(ctx, map[string]string{"via_agent": long}); len([]rune(attr.ViaAgent)) > maxAgentFieldRunes || strings.ContainsRune(attr.ViaAgent, 0x1b) {
		t.Fatalf("expected sanitized via_agent, got %q", attr.ViaAgent)
	}
}

func TestMessageIngestRequiresWebActor(t *testing.T) {
	newTestCtx(t)
	cliCtx := &sdk.Ctx{Actor: "cli:ai", Config: map[string]string{}}
	if _, err := messageIngest(cliCtx, map[string]string{
		"account_id": "acc", "chat_id": "c", "text": "forged", "direction": "outbound", "send_origin": "human_ui",
	}); err == nil {
		t.Fatalf("expected message-ingest to reject cli actor")
	}
	webCtx := &sdk.Ctx{Actor: "web:ui", Config: map[string]string{}}
	if _, err := messageIngest(webCtx, map[string]string{"account_id": "acc", "chat_id": "c", "text": "ok"}); err != nil {
		t.Fatalf("expected web actor to ingest, got %v", err)
	}
}

func TestApplyReceiptOriginHealsConflicts(t *testing.T) {
	sends := map[string]SendReceipt{
		"acc:m1": {AccountID: "acc", MessageID: "m1", SendOrigin: SendOriginAgentApproved, ViaAgent: "codex", AgentSessionID: "s1", AgentSessionLabel: "审查"},
		"acc:m2": {AccountID: "acc", MessageID: "m2", SendOrigin: SendOriginHumanUI},
	}
	// agent -> agent_approved, stale "approved" label replaced, sessions overwritten.
	got := applyReceiptOrigin(ConnectorMessage{ID: "m1", AccountID: "acc", Direction: "outbound", SendOrigin: SendOriginAgent, ViaAgent: "approved", AgentSessionID: "stale"}, sends)
	if got.SendOrigin != SendOriginAgentApproved || got.ViaAgent != "codex" || got.AgentSessionID != "s1" || got.AgentSessionLabel != "审查" {
		t.Fatalf("expected healed agent_approved/codex/s1, got %+v", got)
	}
	// agent -> human_ui clears agent fields.
	got = applyReceiptOrigin(ConnectorMessage{ID: "m2", AccountID: "acc", Direction: "outbound", SendOrigin: SendOriginAgent, ViaAgent: "codex", AgentSessionID: "s"}, sends)
	if got.SendOrigin != SendOriginHumanUI || got.ViaAgent != "" || got.AgentSessionID != "" {
		t.Fatalf("expected human_ui with cleared agent fields, got %+v", got)
	}
	// A specific stored label is not downgraded by a generic receipt label.
	sends["acc:m3"] = SendReceipt{AccountID: "acc", MessageID: "m3", SendOrigin: SendOriginAgent, ViaAgent: "agent"}
	got = applyReceiptOrigin(ConnectorMessage{ID: "m3", AccountID: "acc", Direction: "outbound", ViaAgent: "claude"}, sends)
	if got.ViaAgent != "claude" {
		t.Fatalf("expected specific label preserved, got %+v", got)
	}
}

func TestIndexSendsByMsgIDDeterministicAndPruned(t *testing.T) {
	ctx := newTestCtx(t)
	sends := map[string]SendReceipt{
		"acc:k_old": {AccountID: "acc", MessageID: "dup", IdempotencyKey: "k_old", SendOrigin: SendOriginAgent, ViaAgent: "old", DeliveredAt: "2026-12-29T10:00:00Z"},
		"acc:k_new": {AccountID: "acc", MessageID: "dup", IdempotencyKey: "k_new", SendOrigin: SendOriginAgentApproved, ViaAgent: "new", DeliveredAt: "2026-12-29T11:00:00Z"},
	}
	if err := saveJSONMap(ctx, storageSendsKey, sends); err != nil {
		t.Fatalf("save sends: %v", err)
	}
	for i := 0; i < 20; i++ {
		if rec := indexSendsByMsgID(ctx)["acc:dup"]; rec.ViaAgent != "new" {
			t.Fatalf("expected newest receipt to win deterministically, got %+v", rec)
		}
	}

	big := map[string]SendReceipt{}
	for i := 0; i < maxSendReceipts+50; i++ {
		k := string(rune('a'+i%26)) + "_" + itoa(i)
		big[k] = SendReceipt{DeliveredAt: "2026-12-29T00:00:" + pad2(i%60) + "Z", IdempotencyKey: k}
	}
	pruneSendReceipts(big)
	if len(big) != maxSendReceipts {
		t.Fatalf("expected pruned to %d, got %d", maxSendReceipts, len(big))
	}
}

func TestReadPathsHealFromReceiptsIncludingChatList(t *testing.T) {
	ctx := newTestCtx(t)
	if _, err := accountsSave(ctx, map[string]string{"id": "acc_rp", "platform": "dingtalk", "name": "钉钉", "connected": "true"}); err != nil {
		t.Fatalf("accountsSave: %v", err)
	}
	_ = saveJSONMap(ctx, storageSendsKey, map[string]SendReceipt{
		"acc_rp:k": {AccountID: "acc_rp", MessageID: "dt_1", SendOrigin: SendOriginAgent, ViaAgent: "codex", AgentSessionLabel: "发版"},
	})
	_ = saveMessages(ctx, []ConnectorMessage{{ID: "dt_1", AccountID: "acc_rp", Platform: "dingtalk", ChatID: "cid", ChatType: "group", Direction: "inbound", Text: "发版完成", CreatedAtMs: 1}})

	clAny, err := chatList(ctx, map[string]string{"account_id": "acc_rp"})
	if err != nil {
		t.Fatalf("chatList: %v", err)
	}
	items := clAny.(map[string]any)["items"]
	raw := jsonRoundTrip(t, items)
	if len(raw) != 1 {
		t.Fatalf("expected 1 chat, got %+v", raw)
	}
	last := raw[0]["last_message"].(map[string]any)
	if last["direction"] != "outbound" || last["send_origin"] != SendOriginAgent || last["via_agent"] != "codex" || last["agent_session_label"] != "发版" {
		t.Fatalf("chatList last_message not healed: %+v", last)
	}

	qAny, err := connectorQuery(ctx, map[string]string{"account_id": "acc_rp"})
	if err != nil {
		t.Fatalf("connectorQuery: %v", err)
	}
	q := qAny.(sdk.ConnectorQueryResponse)
	if q.Count != 1 || q.Items[0].Direction != "outbound" || q.Items[0].RawExt["viaAgent"] != "codex" || q.Items[0].RawExt["agentSessionLabel"] != "发版" {
		t.Fatalf("connectorQuery not healed: %+v", q)
	}
}
