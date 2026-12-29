package im

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

const (
	storageMessagesKey = "connector_messages_v1"
	storageSendsKey    = "connector_sends_v1"
	storagePendingKey  = "connector_pending_sends_v1"

	// SendOrigin identifies who actually initiated an outbound message:
	// "human" (native IM client), "human_ui" (Roami IM workspace composer),
	// "agent" (Agent direct send), "agent_approved" (Agent staged & user confirmed).
	SendOriginHuman         = "human"
	SendOriginHumanUI       = "human_ui"
	SendOriginAgent         = "agent"
	SendOriginAgentApproved = "agent_approved"
)

// ConnectorMessage is the normalized multi-platform IM/Email message record.
type ConnectorMessage struct {
	ID                string `json:"message_id"`
	AccountID         string `json:"account_id"`
	Platform          string `json:"platform"`
	ChatID            string `json:"chat_id"`
	ChatName          string `json:"chat_name"`
	ChatType          string `json:"chat_type"` // p2p | group
	SenderID          string `json:"sender_id"`
	SenderName        string `json:"sender_name"`
	Direction         string `json:"direction"` // inbound | outbound
	Text              string `json:"text"`
	ReadState         string `json:"read_state,omitempty"` // read | unread | unknown
	SendOrigin        string `json:"send_origin,omitempty"`
	ViaAgent          string `json:"via_agent,omitempty"`
	AgentSessionID    string `json:"agent_session_id,omitempty"`
	AgentSessionLabel string `json:"agent_session_label,omitempty"`
	CreatedAtMs       int64  `json:"created_at_ms"`
}

// SendReceipt records an idempotent outbound send receipt.
type SendReceipt struct {
	Status            string `json:"status"` // delivered | pending_confirmation | draft_saved
	IdempotencyKey    string `json:"idempotency_key"`
	AccountID         string `json:"account_id"`
	AccountName       string `json:"account_name"`
	Platform          string `json:"platform"`
	ChatID            string `json:"chat_id"`
	ChatName          string `json:"chat_name,omitempty"`
	Text              string `json:"text"`
	MessageID         string `json:"message_id,omitempty"`
	ConfirmID         string `json:"confirm_id,omitempty"`
	DeliveredAt       string `json:"delivered_at,omitempty"`
	Transport         string `json:"transport,omitempty"`
	SendOrigin        string `json:"send_origin,omitempty"`
	ViaAgent          string `json:"via_agent,omitempty"`
	AgentSessionID    string `json:"agent_session_id,omitempty"`
	AgentSessionLabel string `json:"agent_session_label,omitempty"`
}

type agentAttribution struct {
	ViaAgent     string
	SessionID    string
	SessionLabel string
}

func normalizeSendOriginValue(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case SendOriginHuman:
		return SendOriginHuman
	case SendOriginHumanUI:
		return SendOriginHumanUI
	case SendOriginAgent:
		return SendOriginAgent
	case SendOriginAgentApproved:
		return SendOriginAgentApproved
	default:
		return ""
	}
}

func resolveAgentLabel(raw string) string {
	if v := sanitizeAgentField(raw); v != "" {
		return v
	}
	return "agent"
}

const maxAgentFieldRunes = 128

// reservedAgentLabels would let a caller masquerade as a human or a user-approved send.
var reservedAgentLabels = map[string]bool{
	"approved": true, "true": true, "1": true,
	SendOriginHuman: true, SendOriginHumanUI: true, SendOriginAgentApproved: true,
}

// sanitizeAgentField trims, drops control characters and caps length.
func sanitizeAgentField(raw string) string {
	var b strings.Builder
	n := 0
	for _, r := range strings.TrimSpace(raw) {
		if r < 0x20 || r == 0x7f {
			continue
		}
		if n >= maxAgentFieldRunes {
			break
		}
		b.WriteRune(r)
		n++
	}
	return strings.TrimSpace(b.String())
}

func sanitizeAgentLabel(raw string) string {
	v := sanitizeAgentField(raw)
	if reservedAgentLabels[strings.ToLower(v)] {
		return ""
	}
	return v
}

// callerAgentLabel composes a display label from host-resolved caller context.
func callerAgentLabel(c *sdk.CallerContext) string {
	kind := sanitizeAgentLabel(c.AgentKind)
	parts := []string{}
	if kind != "" {
		parts = append(parts, kind)
	}
	if role := sanitizeAgentLabel(c.CallerRole); kind == "native" && (role == "worker" || role == "research") {
		parts = append(parts, role)
	}
	if member := sanitizeAgentLabel(c.MemberID); member != "" {
		parts = append(parts, member)
	}
	return strings.Join(parts, " · ")
}

// resolveAgentAttribution prefers host-resolved caller context; explicit args only
// fill fields the host could not resolve, so an Agent cannot impersonate another
// session or claim a user-approved send.
func resolveAgentAttribution(ctx *sdk.Ctx, args map[string]string) agentAttribution {
	var attr agentAttribution
	if ctx != nil && ctx.Caller != nil {
		attr.ViaAgent = callerAgentLabel(ctx.Caller)
		attr.SessionID = sanitizeAgentField(ctx.Caller.SessionID)
		attr.SessionLabel = sanitizeAgentField(ctx.Caller.SessionLabel)
	}
	if attr.ViaAgent == "" {
		attr.ViaAgent = sanitizeAgentLabel(args["via_agent"])
	}
	if attr.SessionID == "" {
		attr.SessionID = sanitizeAgentField(args["agent_session_id"])
	}
	if attr.SessionLabel == "" {
		attr.SessionLabel = sanitizeAgentField(args["agent_session_label"])
	}
	attr.ViaAgent = resolveAgentLabel(attr.ViaAgent)
	return attr
}

func receiptRichness(r SendReceipt) int {
	n := 0
	for _, v := range []string{r.SendOrigin, r.ViaAgent, r.AgentSessionID, r.AgentSessionLabel} {
		if strings.TrimSpace(v) != "" {
			n++
		}
	}
	return n
}

// receiptBetter picks deterministically between receipts sharing a message ID.
func receiptBetter(a, b SendReceipt) bool {
	if a.DeliveredAt != b.DeliveredAt {
		return a.DeliveredAt > b.DeliveredAt
	}
	if ra, rb := receiptRichness(a), receiptRichness(b); ra != rb {
		return ra > rb
	}
	return a.IdempotencyKey < b.IdempotencyKey
}

func indexSendsByMsgID(ctx *sdk.Ctx) map[string]SendReceipt {
	sends, err := loadJSONMap[SendReceipt](ctx, storageSendsKey)
	if err != nil || len(sends) == 0 {
		return nil
	}
	byMsg := make(map[string]SendReceipt, len(sends))
	for _, rec := range sends {
		if rec.AccountID == "" || rec.MessageID == "" || receiptRichness(rec) == 0 {
			continue
		}
		key := rec.AccountID + ":" + rec.MessageID
		if prev, ok := byMsg[key]; !ok || receiptBetter(rec, prev) {
			byMsg[key] = rec
		}
	}
	return byMsg
}

const maxSendReceipts = 2000

// pruneSendReceipts keeps the newest receipts so per-read indexing stays bounded.
func pruneSendReceipts(sends map[string]SendReceipt) {
	if len(sends) <= maxSendReceipts {
		return
	}
	keys := make([]string, 0, len(sends))
	for k := range sends {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool {
		if sends[keys[i]].DeliveredAt != sends[keys[j]].DeliveredAt {
			return sends[keys[i]].DeliveredAt < sends[keys[j]].DeliveredAt
		}
		return keys[i] < keys[j]
	})
	for _, k := range keys[:len(keys)-maxSendReceipts] {
		delete(sends, k)
	}
}

func isGenericAgentLabel(v string) bool {
	v = strings.ToLower(strings.TrimSpace(v))
	return v == "" || v == "agent" || reservedAgentLabels[v]
}

// applyReceiptOrigin enriches a stored message from an authoritative SendReceipt
// match (by AccountID:MessageID) without eagerly writing inferred "human" into storage.
func applyReceiptOrigin(m ConnectorMessage, sendsByMsg map[string]SendReceipt) ConnectorMessage {
	if len(sendsByMsg) == 0 || m.ID == "" {
		return m
	}
	rec, ok := sendsByMsg[m.AccountID+":"+m.ID]
	if !ok {
		return m
	}
	m.Direction = "outbound"
	recOrigin := normalizeSendOriginValue(rec.SendOrigin)
	recAgent := strings.TrimSpace(rec.ViaAgent)
	recSessID := strings.TrimSpace(rec.AgentSessionID)
	recSessLabel := strings.TrimSpace(rec.AgentSessionLabel)
	if recOrigin == "" && (recAgent != "" || recSessID != "" || recSessLabel != "") {
		// Legacy receipts predating send_origin recorded approvals as via_agent="approved".
		if strings.EqualFold(recAgent, "approved") {
			recOrigin = SendOriginAgentApproved
		} else {
			recOrigin = SendOriginAgent
		}
	}
	if recOrigin != "" {
		m.SendOrigin = recOrigin
	}
	switch m.SendOrigin {
	case SendOriginAgent, SendOriginAgentApproved:
		if !isGenericAgentLabel(recAgent) || isGenericAgentLabel(m.ViaAgent) {
			m.ViaAgent = recAgent
		}
		if isGenericAgentLabel(m.ViaAgent) {
			m.ViaAgent = "agent"
		}
		if recSessID != "" {
			m.AgentSessionID = recSessID
		}
		if recSessLabel != "" {
			m.AgentSessionLabel = recSessLabel
		}
	case SendOriginHuman, SendOriginHumanUI:
		m.ViaAgent = ""
		m.AgentSessionID = ""
		m.AgentSessionLabel = ""
	}
	return m
}

func normalizeOutboundOrigin(m ConnectorMessage, sendsByMsg map[string]SendReceipt) ConnectorMessage {
	m.SendOrigin = normalizeSendOriginValue(m.SendOrigin)
	m.ViaAgent = strings.TrimSpace(m.ViaAgent)
	m.AgentSessionID = strings.TrimSpace(m.AgentSessionID)
	m.AgentSessionLabel = strings.TrimSpace(m.AgentSessionLabel)
	m = applyReceiptOrigin(m, sendsByMsg)
	if m.Direction != "outbound" {
		m.SendOrigin = ""
		m.ViaAgent = ""
		m.AgentSessionID = ""
		m.AgentSessionLabel = ""
		return m
	}
	if m.SendOrigin == "" {
		if m.ViaAgent != "" || m.AgentSessionID != "" || m.AgentSessionLabel != "" {
			if strings.EqualFold(m.ViaAgent, "approved") {
				m.SendOrigin = SendOriginAgentApproved
			} else {
				m.SendOrigin = SendOriginAgent
			}
		} else {
			m.SendOrigin = SendOriginHuman
		}
	}
	switch m.SendOrigin {
	case SendOriginAgent, SendOriginAgentApproved:
		if m.ViaAgent == "" {
			m.ViaAgent = "agent"
		}
	case SendOriginHuman, SendOriginHumanUI:
		m.ViaAgent = ""
		m.AgentSessionID = ""
		m.AgentSessionLabel = ""
	}
	return m
}

func loadMessages(ctx *sdk.Ctx) ([]ConnectorMessage, error) {
	raw, err := kvGet(ctx, storageMessagesKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return []ConnectorMessage{}, nil
	}
	var list []ConnectorMessage
	if err := json.Unmarshal([]byte(raw), &list); err != nil {
		return nil, err
	}
	return list, nil
}

func saveMessages(ctx *sdk.Ctx, list []ConnectorMessage) error {
	// Keep storage bounded to latest 1000 messages in lightweight storage mode.
	if len(list) > 1000 {
		list = list[len(list)-1000:]
	}
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	return kvSet(ctx, storageMessagesKey, string(raw))
}

func loadJSONMap[T any](ctx *sdk.Ctx, key string) (map[string]T, error) {
	raw, err := kvGet(ctx, key)
	if err != nil || strings.TrimSpace(raw) == "" {
		return map[string]T{}, nil
	}
	var m map[string]T
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]T{}
	}
	return m, nil
}

func saveJSONMap[T any](ctx *sdk.Ctx, key string, m map[string]T) error {
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return kvSet(ctx, key, string(raw))
}

// contactSearch searches synced conversations/contacts across bound accounts.
func contactSearch(ctx *sdk.Ctx, args map[string]string) (any, error) {
	query := strings.ToLower(strings.TrimSpace(args["name"]))
	if query == "" {
		query = strings.ToLower(strings.TrimSpace(args["query"]))
	}
	platform := strings.ToLower(strings.TrimSpace(args["platform"]))
	accountFilter := strings.TrimSpace(args["account_id"])

	accounts, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	accByID := map[string]ConnectorAccount{}
	for _, a := range accounts {
		accByID[a.ID] = a
	}
	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}

	type candidate struct {
		AccountID    string  `json:"account_id"`
		AccountName  string  `json:"account_name"`
		Platform     string  `json:"platform"`
		ChatID       string  `json:"chat_id"`
		Name         string  `json:"name"`
		ChatType     string  `json:"chat_type"`
		LastActiveMs int64   `json:"last_active_ms"`
		Confidence   float64 `json:"confidence"`
	}
	seen := map[string]candidate{}
	for _, m := range msgs {
		if accountFilter != "" && m.AccountID != accountFilter {
			continue
		}
		if platform != "" && platform != "all" && m.Platform != platform {
			continue
		}
		name := m.ChatName
		if name == "" && m.Direction == "inbound" {
			name = m.SenderName
		}
		if name == "" {
			name = m.ChatID
		}
		hay := strings.ToLower(name + " " + m.SenderName + " " + m.ChatID)
		if query != "" && !strings.Contains(hay, query) {
			continue
		}
		key := m.AccountID + ":" + m.ChatID
		conf := 0.85
		if strings.ToLower(name) == query {
			conf = 0.99
		}
		if prev, ok := seen[key]; !ok || m.CreatedAtMs > prev.LastActiveMs {
			accName := accByID[m.AccountID].Name
			if accName == "" {
				accName = platformDisplayName(m.Platform)
			}
			seen[key] = candidate{
				AccountID:    m.AccountID,
				AccountName:  accName,
				Platform:     m.Platform,
				ChatID:       m.ChatID,
				Name:         name,
				ChatType:     m.ChatType,
				LastActiveMs: m.CreatedAtMs,
				Confidence:   conf,
			}
		}
	}
	items := make([]candidate, 0, len(seen))
	for _, c := range seen {
		items = append(items, c)
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Confidence != items[j].Confidence {
			return items[i].Confidence > items[j].Confidence
		}
		return items[i].LastActiveMs > items[j].LastActiveMs
	})
	return map[string]any{
		"items":     items,
		"ambiguous": len(items) > 1,
	}, nil
}

// workbenchBootstrap returns accounts, chats, pending confirmations, and recent
// messages for every chat in one pure-local SQLite read so the Webview paints
// in a single round-trip and chat switching is 0ms instant with zero CLI execs.
func workbenchBootstrap(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "bootstrap"); err != nil {
		return nil, err
	}
	accounts, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}
	selfByAcc := map[string]string{}
	for _, a := range accounts {
		if a.UserID != "" {
			selfByAcc[a.ID] = a.UserID
		}
	}
	sendsByMsg := indexSendsByMsgID(ctx)

	type chatSummary struct {
		AccountID   string           `json:"account_id"`
		Platform    string           `json:"platform"`
		ChatID      string           `json:"chat_id"`
		Name        string           `json:"name"`
		ChatType    string           `json:"chat_type"`
		UnreadCount int              `json:"unread_count"`
		LastMessage ConnectorMessage `json:"last_message"`
	}
	byKey := map[string]*chatSummary{}
	msgsByChat := map[string][]ConnectorMessage{}

	for _, m := range msgs {
		key := m.AccountID + ":" + m.ChatID
		selfID := selfByAcc[m.AccountID]
		if selfID != "" && m.SenderID == selfID {
			m.Direction = "outbound"
		}
		m = normalizeOutboundOrigin(m, sendsByMsg)
		isSelf := m.Direction == "outbound"
		msgsByChat[key] = append(msgsByChat[key], m)

		cur, ok := byKey[key]
		if !ok {
			name := m.ChatName
			if name == "" && !isSelf {
				name = m.SenderName
			}
			cur = &chatSummary{
				AccountID:   m.AccountID,
				Platform:    m.Platform,
				ChatID:      m.ChatID,
				Name:        name,
				ChatType:    m.ChatType,
				LastMessage: m,
			}
			byKey[key] = cur
		} else {
			if cur.Name == "" && m.ChatName != "" {
				cur.Name = m.ChatName
			} else if cur.Name == "" && !isSelf && m.SenderName != "" {
				cur.Name = m.SenderName
			}
		}
		if !isSelf && m.Direction == "inbound" && m.ReadState == "unread" {
			cur.UnreadCount++
		}
		if m.CreatedAtMs >= cur.LastMessage.CreatedAtMs {
			cur.LastMessage = m
		}
	}

	chats := make([]chatSummary, 0, len(byKey))
	for _, c := range byKey {
		if c.Name == "" {
			if c.LastMessage.SenderName != "" && !((selfByAcc[c.AccountID] != "" && c.LastMessage.SenderID == selfByAcc[c.AccountID]) || c.LastMessage.Direction == "outbound") {
				c.Name = c.LastMessage.SenderName
			} else {
				c.Name = c.ChatID
			}
		}
		chats = append(chats, *c)
	}
	sort.Slice(chats, func(i, j int) bool {
		return chats[i].LastMessage.CreatedAtMs > chats[j].LastMessage.CreatedAtMs
	})

	for key, list := range msgsByChat {
		sort.Slice(list, func(i, j int) bool { return list[i].CreatedAtMs < list[j].CreatedAtMs })
		if len(list) > 50 {
			list = list[len(list)-50:]
		}
		msgsByChat[key] = list
	}

	pendingRes, _ := pendingList(ctx, nil)
	pendingMap, _ := pendingRes.(map[string]any)
	pendingItems := pendingMap["items"]

	var firstMsgs []ConnectorMessage
	if len(chats) > 0 {
		firstMsgs = msgsByChat[chats[0].AccountID+":"+chats[0].ChatID]
	}
	if firstMsgs == nil {
		firstMsgs = []ConnectorMessage{}
	}
	cursors, _ := loadJSONMap[SyncCursor](ctx, storageSyncCursorsKey)
	lastSyncAt := latestConnectedSyncAt(accounts, cursors)
	return map[string]any{
		"accounts":         accounts,
		"chats":            chats,
		"pending":          pendingItems,
		"first_messages":   firstMsgs,
		"messages_by_chat": msgsByChat,
		"last_sync_at":     lastSyncAt,
	}, nil
}

func latestConnectedSyncAt(accounts []ConnectorAccount, cursors map[string]SyncCursor) string {
	var latest time.Time
	var latestRaw string
	for _, a := range accounts {
		if !a.Connected {
			continue
		}
		raw := strings.TrimSpace(cursors[a.ID].LastSyncAt)
		if raw == "" {
			continue
		}
		ts, err := time.Parse(time.RFC3339Nano, raw)
		if err != nil {
			ts, err = time.Parse(time.RFC3339, raw)
			if err != nil {
				continue
			}
		}
		if latestRaw == "" || ts.After(latest) {
			latest = ts
			latestRaw = raw
		}
	}
	return latestRaw
}

// chatList aggregates conversations sorted by latest message timestamp.
func chatList(ctx *sdk.Ctx, args map[string]string) (any, error) {
	accountFilter := strings.TrimSpace(args["account_id"])
	platform := strings.ToLower(strings.TrimSpace(args["platform"]))
	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}
	type chatSummary struct {
		AccountID   string           `json:"account_id"`
		Platform    string           `json:"platform"`
		ChatID      string           `json:"chat_id"`
		Name        string           `json:"name"`
		ChatType    string           `json:"chat_type"`
		UnreadCount int              `json:"unread_count"`
		LastMessage ConnectorMessage `json:"last_message"`
	}
	accounts, _ := loadAccounts(ctx)
	selfByAcc := map[string]string{}
	for _, a := range accounts {
		if a.UserID != "" {
			selfByAcc[a.ID] = a.UserID
		}
	}
	sendsByMsg := indexSendsByMsgID(ctx)
	byKey := map[string]*chatSummary{}
	partnerName := map[string]string{}
	for _, m := range msgs {
		if accountFilter != "" && m.AccountID != accountFilter {
			continue
		}
		if platform != "" && platform != "all" && m.Platform != platform {
			continue
		}
		key := m.AccountID + ":" + m.ChatID
		selfID := selfByAcc[m.AccountID]
		if selfID != "" && m.SenderID == selfID {
			m.Direction = "outbound"
		}
		m = normalizeOutboundOrigin(m, sendsByMsg)
		isSelf := m.Direction == "outbound"
		if m.ChatType == "p2p" && !isSelf && strings.TrimSpace(m.SenderName) != "" {
			partnerName[key] = strings.TrimSpace(m.SenderName)
		}
		cur, ok := byKey[key]
		if !ok {
			name := m.ChatName
			if name == "" && !isSelf {
				name = m.SenderName
			}
			cur = &chatSummary{
				AccountID:   m.AccountID,
				Platform:    m.Platform,
				ChatID:      m.ChatID,
				Name:        name,
				ChatType:    m.ChatType,
				LastMessage: m,
			}
			byKey[key] = cur
		} else {
			if cur.Name == "" && m.ChatName != "" {
				cur.Name = m.ChatName
			} else if cur.Name == "" && !isSelf && m.SenderName != "" {
				cur.Name = m.SenderName
			}
		}
		if m.Direction == "inbound" && m.ReadState == "unread" {
			cur.UnreadCount++
		}
		if m.CreatedAtMs >= cur.LastMessage.CreatedAtMs {
			cur.LastMessage = m
		}
	}
	items := make([]chatSummary, 0, len(byKey))
	for key, c := range byKey {
		if c.ChatType == "p2p" && partnerName[key] != "" {
			c.Name = partnerName[key]
		}
		if c.Name == "" {
			if c.LastMessage.Direction != "outbound" && c.LastMessage.SenderName != "" {
				c.Name = c.LastMessage.SenderName
			} else {
				c.Name = c.ChatID
			}
		}
		items = append(items, *c)
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].LastMessage.CreatedAtMs > items[j].LastMessage.CreatedAtMs
	})
	return map[string]any{"items": items, "count": len(items)}, nil
}

// messageList returns messages for a specific account + chat.
func messageList(ctx *sdk.Ctx, args map[string]string) (any, error) {
	accountID := strings.TrimSpace(args["account_id"])
	chatID := strings.TrimSpace(args["chat_id"])
	limit := 50
	if n, err := strconv.Atoi(strings.TrimSpace(args["limit"])); err == nil && n > 0 && n <= 200 {
		limit = n
	}
	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}
	accounts, _ := loadAccounts(ctx)
	selfByAcc := map[string]string{}
	for _, a := range accounts {
		if a.UserID != "" {
			selfByAcc[a.ID] = a.UserID
		}
	}
	sendsByMsg := indexSendsByMsgID(ctx)
	var out []ConnectorMessage
	for _, m := range msgs {
		if accountID != "" && m.AccountID != accountID {
			continue
		}
		if chatID != "" && m.ChatID != chatID {
			continue
		}
		if selfID := selfByAcc[m.AccountID]; selfID != "" && m.SenderID == selfID {
			m.Direction = "outbound"
		}
		m = normalizeOutboundOrigin(m, sendsByMsg)
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAtMs < out[j].CreatedAtMs })
	if len(out) > limit {
		out = out[len(out)-limit:]
	}
	if out == nil {
		out = []ConnectorMessage{}
	}
	return map[string]any{"items": out, "count": len(out)}, nil
}

// messageIngest appends a normalized message for local testing/simulation. It is
// Web-UI-only because it writes arbitrary send_origin/agent attribution.
func messageIngest(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "message-ingest"); err != nil {
		return nil, err
	}
	accountID := strings.TrimSpace(args["account_id"])
	chatID := strings.TrimSpace(args["chat_id"])
	text := strings.TrimSpace(args["text"])
	if accountID == "" || chatID == "" || text == "" {
		return nil, fmt.Errorf("account_id, chat_id, and text are required")
	}
	accounts, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	platform := strings.ToLower(strings.TrimSpace(args["platform"]))
	for _, a := range accounts {
		if a.ID == accountID {
			platform = a.Platform
			break
		}
	}
	if platform == "" {
		platform = "feishu"
	}
	dir := strings.TrimSpace(args["direction"])
	if dir != "outbound" {
		dir = "inbound"
	}
	chatType := strings.TrimSpace(args["chat_type"])
	if chatType != "group" {
		chatType = "p2p"
	}
	readState := strings.TrimSpace(args["read_state"])
	if readState == "" {
		readState = "unread"
	}
	msg := normalizeOutboundOrigin(ConnectorMessage{
		ID:                randomHexID("msg"),
		AccountID:         accountID,
		Platform:          platform,
		ChatID:            chatID,
		ChatName:          strings.TrimSpace(args["chat_name"]),
		ChatType:          chatType,
		SenderID:          strings.TrimSpace(args["sender_id"]),
		SenderName:        strings.TrimSpace(args["sender_name"]),
		Direction:         dir,
		Text:              text,
		ReadState:         readState,
		SendOrigin:        strings.TrimSpace(args["send_origin"]),
		ViaAgent:          sanitizeAgentField(args["via_agent"]),
		AgentSessionID:    sanitizeAgentField(args["agent_session_id"]),
		AgentSessionLabel: sanitizeAgentField(args["agent_session_label"]),
		CreatedAtMs:       time.Now().UnixMilli(),
	}, nil)
	list, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}
	list = append(list, msg)
	if err := saveMessages(ctx, list); err != nil {
		return nil, err
	}
	return msg, nil
}

func resolveTargetAccount(accounts []ConnectorAccount, accountID, platform string) (ConnectorAccount, error) {
	if accountID != "" {
		for _, a := range accounts {
			if a.ID == accountID {
				return a, nil
			}
		}
		return ConnectorAccount{}, fmt.Errorf("account not found: %s", accountID)
	}
	var matches []ConnectorAccount
	for _, a := range accounts {
		if platform == "" || a.Platform == platform {
			matches = append(matches, a)
		}
	}
	if len(matches) == 0 {
		return ConnectorAccount{}, fmt.Errorf("no connected account found (platform=%q); configure in 能力 -> 插件 -> IM", platform)
	}
	if len(matches) == 1 {
		return matches[0], nil
	}
	for _, a := range matches {
		if a.IsDefault {
			return a, nil
		}
	}
	return ConnectorAccount{}, fmt.Errorf("multiple accounts matched platform=%q; specify account_id explicitly", platform)
}

func inWhitelist(whitelist []string, targets ...string) bool {
	for _, w := range whitelist {
		w = strings.TrimSpace(w)
		if w == "" {
			continue
		}
		for _, t := range targets {
			if t != "" && strings.EqualFold(w, strings.TrimSpace(t)) {
				return true
			}
		}
	}
	return false
}

// sendAsUser executes an Agent-callable outbound send with mandatory host-side
// policy gating and idempotency-key deduplication. It never accepts a bypass flag.
func sendAsUser(ctx *sdk.Ctx, args map[string]string) (any, error) {
	chatID := strings.TrimSpace(args["chat_id"])
	text := strings.TrimSpace(args["text"])
	idemKey := strings.TrimSpace(args["idempotency_key"])
	if chatID == "" || text == "" {
		return nil, fmt.Errorf("chat_id and text are required")
	}
	if idemKey == "" {
		idemKey = randomHexID("idem")
	}

	accounts, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	acc, err := resolveTargetAccount(accounts, strings.TrimSpace(args["account_id"]), strings.ToLower(strings.TrimSpace(args["platform"])))
	if err != nil {
		return nil, err
	}
	if !acc.CanSend {
		return nil, fmt.Errorf("account %s (%s) does not have send permission enabled", acc.Name, acc.Platform)
	}

	// 1. Idempotency check: never double-send on retry.
	sends, err := loadJSONMap[SendReceipt](ctx, storageSendsKey)
	if err != nil {
		return nil, err
	}
	dedupKey := acc.ID + ":" + idemKey
	if existing, ok := sends[dedupKey]; ok {
		return existing, nil
	}

	// 2. Always enforce host-side send_policy (Agent prompt/flags cannot bypass).
	// Priority: RequireConfirm (always pending_confirmation) > Whitelist (when policy==whitelist) > policy default.
	attr := resolveAgentAttribution(ctx, args)
	chatName := strings.TrimSpace(args["chat_name"])
	if chatName == "" {
		chatName = inferChatName(ctx, acc.ID, chatID)
	}
	chatType := inferChatType(ctx, acc.ID, chatID, strings.TrimSpace(args["chat_type"]))
	if inWhitelist(acc.RequireConfirm, chatID, chatName) {
		return stagePendingSend(ctx, acc, chatID, chatName, text, idemKey, attr)
	}
	policy := normalizePolicy(acc.SendPolicy)
	switch policy {
	case SendPolicyDraft:
		return SendReceipt{
			Status:            "draft_saved",
			IdempotencyKey:    idemKey,
			AccountID:         acc.ID,
			AccountName:       acc.Name,
			Platform:          acc.Platform,
			ChatID:            chatID,
			ChatName:          chatName,
			Text:              text,
			SendOrigin:        SendOriginAgent,
			ViaAgent:          attr.ViaAgent,
			AgentSessionID:    attr.SessionID,
			AgentSessionLabel: attr.SessionLabel,
		}, nil
	case SendPolicyConfirm:
		return stagePendingSend(ctx, acc, chatID, chatName, text, idemKey, attr)
	case SendPolicyWhitelist:
		if !inWhitelist(acc.Whitelist, chatID, chatName) {
			return stagePendingSend(ctx, acc, chatID, chatName, text, idemKey, attr)
		}
	}

	return executeSendAsUser(ctx, acc, chatID, chatName, chatType, text, idemKey, SendOriginAgent, attr)
}

// requireWebActor blocks CLI/bash invocations from accessing user-only
// confirmation tokens or bypassing policy via interactive UI commands.
func requireWebActor(ctx *sdk.Ctx, cmd string) error {
	if ctx != nil && ctx.Actor != "" && ctx.Actor != "web:ui" {
		return fmt.Errorf("%s requires Web UI host bridge origin (got actor=%q)", cmd, ctx.Actor)
	}
	return nil
}

// uiSend is an interactive-only command (ExposeToAgent=false) invoked directly
// by the user from the plugin Webview composer.
func uiSend(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "ui-send"); err != nil {
		return nil, err
	}
	chatID := strings.TrimSpace(args["chat_id"])
	text := strings.TrimSpace(args["text"])
	idemKey := strings.TrimSpace(args["idempotency_key"])
	if chatID == "" || text == "" {
		return nil, fmt.Errorf("chat_id and text are required")
	}
	if idemKey == "" {
		idemKey = randomHexID("idem")
	}
	accounts, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	acc, err := resolveTargetAccount(accounts, strings.TrimSpace(args["account_id"]), strings.ToLower(strings.TrimSpace(args["platform"])))
	if err != nil {
		return nil, err
	}
	if !acc.CanSend {
		return nil, fmt.Errorf("account %s (%s) does not have send permission enabled", acc.Name, acc.Platform)
	}
	chatName := strings.TrimSpace(args["chat_name"])
	chatType := inferChatType(ctx, acc.ID, chatID, strings.TrimSpace(args["chat_type"]))
	return executeSendAsUser(ctx, acc, chatID, chatName, chatType, text, idemKey, SendOriginHumanUI, agentAttribution{})
}

func inferChatType(ctx *sdk.Ctx, accountID, chatID, explicit string) string {
	if explicit == "group" || explicit == "p2p" {
		return explicit
	}
	msgs, _ := loadMessages(ctx)
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].AccountID == accountID && msgs[i].ChatID == chatID && msgs[i].ChatType != "" {
			return msgs[i].ChatType
		}
	}
	return "p2p"
}

func inferChatName(ctx *sdk.Ctx, accountID, chatID string) string {
	msgs, _ := loadMessages(ctx)
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].AccountID == accountID && msgs[i].ChatID == chatID {
			if name := strings.TrimSpace(msgs[i].ChatName); name != "" {
				return name
			}
			if msgs[i].Direction == "inbound" {
				if name := strings.TrimSpace(msgs[i].SenderName); name != "" {
					return name
				}
			}
		}
	}
	return ""
}

func executeSendAsUser(ctx *sdk.Ctx, acc ConnectorAccount, chatID, chatName, chatType, text, idemKey, sendOrigin string, attr agentAttribution) (SendReceipt, error) {
	sends, err := loadJSONMap[SendReceipt](ctx, storageSendsKey)
	if err != nil {
		return SendReceipt{}, err
	}
	dedupKey := acc.ID + ":" + idemKey
	if existing, ok := sends[dedupKey]; ok {
		return existing, nil
	}

	sendOrigin = normalizeSendOriginValue(sendOrigin)
	viaAgent := strings.TrimSpace(attr.ViaAgent)
	sessID := strings.TrimSpace(attr.SessionID)
	sessLabel := strings.TrimSpace(attr.SessionLabel)
	if sendOrigin == "" {
		if viaAgent != "" || sessID != "" || sessLabel != "" {
			sendOrigin = SendOriginAgent
		} else {
			sendOrigin = SendOriginHumanUI
		}
	}
	switch sendOrigin {
	case SendOriginAgent, SendOriginAgentApproved:
		if viaAgent == "" {
			viaAgent = "agent"
		}
	case SendOriginHuman, SendOriginHumanUI:
		viaAgent = ""
		sessID = ""
		sessLabel = ""
	}

	msgID, transport, err := deliverViaPlatformCLI(ctx, acc, chatID, chatName, chatType, text, idemKey)
	if err != nil {
		return SendReceipt{}, err
	}
	now := time.Now()
	receipt := SendReceipt{
		Status:            "delivered",
		IdempotencyKey:    idemKey,
		AccountID:         acc.ID,
		AccountName:       acc.Name,
		Platform:          acc.Platform,
		ChatID:            chatID,
		ChatName:          chatName,
		Text:              text,
		MessageID:         msgID,
		DeliveredAt:       now.Format(time.RFC3339),
		Transport:         transport,
		SendOrigin:        sendOrigin,
		ViaAgent:          viaAgent,
		AgentSessionID:    sessID,
		AgentSessionLabel: sessLabel,
	}
	sends[dedupKey] = receipt
	pruneSendReceipts(sends)
	if err := saveJSONMap(ctx, storageSendsKey, sends); err != nil {
		// Delivery already happened; never fail the call, but keep the evidence in logs.
		ctx.Logf("persist send receipt %s failed (origin may degrade to human on next sync): %v", msgID, err)
	}

	// Record into local message history so the workspace reflects it immediately.
	// Upsert by (account_id, message_id) so a concurrent sync never causes duplicates or drops origin metadata.
	msgs, _ := loadMessages(ctx)
	updated := false
	for i := range msgs {
		if msgs[i].AccountID == acc.ID && msgs[i].ID == msgID {
			msgs[i].Direction = "outbound"
			msgs[i].SendOrigin = sendOrigin
			msgs[i].ViaAgent = viaAgent
			msgs[i].AgentSessionID = sessID
			msgs[i].AgentSessionLabel = sessLabel
			if msgs[i].ChatName == "" {
				msgs[i].ChatName = chatName
			}
			if msgs[i].ChatType == "" {
				msgs[i].ChatType = chatType
			}
			updated = true
			break
		}
	}
	if !updated {
		msgs = append(msgs, ConnectorMessage{
			ID:                msgID,
			AccountID:         acc.ID,
			Platform:          acc.Platform,
			ChatID:            chatID,
			ChatName:          chatName,
			ChatType:          chatType,
			SenderID:          acc.UserID,
			SenderName:        "我",
			Direction:         "outbound",
			Text:              text,
			ReadState:         "read",
			SendOrigin:        sendOrigin,
			ViaAgent:          viaAgent,
			AgentSessionID:    sessID,
			AgentSessionLabel: sessLabel,
			CreatedAtMs:       now.UnixMilli(),
		})
	}
	if err := saveMessages(ctx, msgs); err != nil {
		ctx.Logf("persist outbound message %s failed: %v", msgID, err)
	}
	return receipt, nil
}

// PendingSendRecord stores a confirmation-gated outbound send together with a
// secret user-only ConfirmToken that is NEVER returned to the Agent.
type PendingSendRecord struct {
	SendReceipt
	ConfirmToken string `json:"confirm_token"`
	CreatedAt    string `json:"created_at"`
}

func stagePendingSend(ctx *sdk.Ctx, acc ConnectorAccount, chatID, chatName, text, idemKey string, attr agentAttribution) (SendReceipt, error) {
	pending, err := loadJSONMap[PendingSendRecord](ctx, storagePendingKey)
	if err != nil {
		return SendReceipt{}, err
	}
	viaAgent := resolveAgentLabel(attr.ViaAgent)
	confirmID := randomHexID("cfm")
	confirmToken := randomHexID("tok") + randomHexID("")
	receipt := SendReceipt{
		Status:            "pending_confirmation",
		IdempotencyKey:    idemKey,
		AccountID:         acc.ID,
		AccountName:       acc.Name,
		Platform:          acc.Platform,
		ChatID:            chatID,
		ChatName:          chatName,
		Text:              text,
		ConfirmID:         confirmID,
		SendOrigin:        SendOriginAgent,
		ViaAgent:          viaAgent,
		AgentSessionID:    strings.TrimSpace(attr.SessionID),
		AgentSessionLabel: strings.TrimSpace(attr.SessionLabel),
	}
	pending[confirmID] = PendingSendRecord{
		SendReceipt:  receipt,
		ConfirmToken: confirmToken,
		CreatedAt:    time.Now().Format(time.RFC3339),
	}
	if err := saveJSONMap(ctx, storagePendingKey, pending); err != nil {
		return SendReceipt{}, err
	}
	return receipt, nil
}

// pendingList is a UI-only command (ExposeToAgent=false) returning staged sends
// with their one-time confirm_token for user confirmation cards.
func pendingList(ctx *sdk.Ctx, _ map[string]string) (any, error) {
	if err := requireWebActor(ctx, "pending-list"); err != nil {
		return nil, err
	}
	pending, err := loadJSONMap[PendingSendRecord](ctx, storagePendingKey)
	if err != nil {
		return nil, err
	}
	items := make([]PendingSendRecord, 0, len(pending))
	for _, rec := range pending {
		items = append(items, rec)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAt > items[j].CreatedAt })
	return map[string]any{"items": items, "count": len(items)}, nil
}

func pendingCancel(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "pending-cancel"); err != nil {
		return nil, err
	}
	confirmID := strings.TrimSpace(args["confirm_id"])
	if confirmID == "" {
		return nil, fmt.Errorf("confirm_id is required")
	}
	pending, err := loadJSONMap[PendingSendRecord](ctx, storagePendingKey)
	if err != nil {
		return nil, err
	}
	if _, ok := pending[confirmID]; !ok {
		return nil, fmt.Errorf("pending confirmation not found: %s", confirmID)
	}
	delete(pending, confirmID)
	if err := saveJSONMap(ctx, storagePendingKey, pending); err != nil {
		return nil, err
	}
	return map[string]any{"cancelled": confirmID}, nil
}

func confirmSend(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if err := requireWebActor(ctx, "confirm-send"); err != nil {
		return nil, err
	}
	confirmID := strings.TrimSpace(args["confirm_id"])
	token := strings.TrimSpace(args["confirm_token"])
	if confirmID == "" || token == "" {
		return nil, fmt.Errorf("confirm_id and confirm_token are required")
	}
	pending, err := loadJSONMap[PendingSendRecord](ctx, storagePendingKey)
	if err != nil {
		return nil, err
	}
	item, ok := pending[confirmID]
	if !ok {
		return nil, fmt.Errorf("pending confirmation not found: %s", confirmID)
	}
	if subtle.ConstantTimeCompare([]byte(item.ConfirmToken), []byte(token)) != 1 {
		return nil, fmt.Errorf("invalid confirm_token for %s", confirmID)
	}

	text := item.Text
	if override := strings.TrimSpace(args["text"]); override != "" {
		text = override
	}
	accounts, err := loadAccounts(ctx)
	if err != nil {
		return nil, err
	}
	acc, err := resolveTargetAccount(accounts, item.AccountID, item.Platform)
	if err != nil {
		return nil, err
	}
	chatType := inferChatType(ctx, acc.ID, item.ChatID, "")
	// The staged record is the only source of attribution; confirm-time args cannot rewrite it.
	attr := agentAttribution{
		ViaAgent:     resolveAgentLabel(sanitizeAgentLabel(item.ViaAgent)),
		SessionID:    sanitizeAgentField(item.AgentSessionID),
		SessionLabel: sanitizeAgentField(item.AgentSessionLabel),
	}
	receipt, err := executeSendAsUser(ctx, acc, item.ChatID, item.ChatName, chatType, text, item.IdempotencyKey, SendOriginAgentApproved, attr)
	if err != nil {
		return nil, err
	}
	delete(pending, confirmID)
	_ = saveJSONMap(ctx, storagePendingKey, pending)
	return receipt, nil
}

// deliverViaPlatformCLI invokes official lark-cli / dws or native SMTP transport.
func deliverViaPlatformCLI(ctx *sdk.Ctx, acc ConnectorAccount, chatID, chatName, chatType, text, idemKey string) (string, string, error) {
	if acc.Platform == "email" {
		return deliverEmailSMTP(ctx, acc, chatID, chatName, text, idemKey)
	}
	bin, cliArgs, err := resolvePlatformCLICommand(acc, chatID, chatType, text, idemKey)
	if err != nil {
		return "", "", err
	}
	cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, bin, cliArgs...)
	cmd.Env = sanitizedCLIEnv(acc)
	if acc.CLIHome != "" {
		cmd.Dir = acc.CLIHome
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", bin, fmt.Errorf("%s send failed: %s", acc.Platform, msg)
	}
	var parsed map[string]any
	if err := json.Unmarshal(stdout.Bytes(), &parsed); err != nil {
		return "", bin, fmt.Errorf("%s returned non-JSON receipt; verify in client before retrying", acc.Platform)
	}
	msgID := extractReceiptMessageID(parsed)
	if msgID == "" {
		return "", bin, fmt.Errorf("%s did not return message_id; do not blindly retry", acc.Platform)
	}
	return msgID, filepath.Base(bin), nil
}

func resolvePlatformCLICommand(acc ConnectorAccount, chatID, chatType, text, idemKey string) (string, []string, error) {
	switch acc.Platform {
	case "feishu":
		bin := findPlatformBinary("lark-cli", os.Getenv("ROAMI_LARK_CLI"))
		if bin == "" {
			return "", nil, fmt.Errorf("未找到飞书官方 CLI (lark-cli)；请将其加入 PATH 或设置 ROAMI_LARK_CLI")
		}
		if len(idemKey) > 50 {
			idemKey = idemKey[:50]
		}
		targetFlag := "--chat-id"
		if strings.HasPrefix(chatID, "ou_") {
			targetFlag = "--user-id"
		}
		args := []string{"im", "+messages-send", "--as", "user", targetFlag, chatID, "--text", text, "--idempotency-key", idemKey, "--format", "json"}
		if acc.Profile != "" {
			args = append([]string{"--profile", acc.Profile}, args...)
		}
		return bin, args, nil
	case "dingtalk":
		bin := findPlatformBinary("dws", os.Getenv("ROAMI_DWS_CLI"))
		if bin == "" {
			return "", nil, fmt.Errorf("未找到钉钉官方 CLI (dws)；请将其加入 PATH 或设置 ROAMI_DWS_CLI")
		}
		targetFlag := "--group"
		if chatType == "p2p" {
			targetFlag = "--user"
		}
		return bin, []string{"chat", "+messages-send", "--as", "user", targetFlag, chatID, "--text", text, "--idempotency-key", idemKey, "--yes", "--format", "json"}, nil
	default:
		return "", nil, fmt.Errorf("platform %q CLI send transport not yet wired", acc.Platform)
	}
}

func pluginToolsDir(platform string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return filepath.Join("/tmp", "roami-im-tools", platform)
	}
	return filepath.Join(home, ".roami", "plugins", "roam.im-bridge", "tools", platform)
}

func findPlatformBinary(name, fallback string) string {
	if fallback != "" {
		if st, err := os.Stat(fallback); err == nil && !st.IsDir() {
			return fallback
		}
	}
	if p, err := exec.LookPath(name); err == nil {
		return p
	}
	var candidates []string
	switch name {
	case "lark-cli":
		feishuDir := pluginToolsDir("feishu")
		candidates = append(candidates,
			filepath.Join(feishuDir, "node_modules", "@larksuite", "cli", "bin", "lark-cli"),
			filepath.Join(feishuDir, "node_modules", ".bin", "lark-cli"),
		)
	case "dws":
		dtDir := pluginToolsDir("dingtalk")
		candidates = append(candidates,
			filepath.Join(dtDir, "node_modules", "dingtalk-workspace-cli", "vendor", "dws"),
			filepath.Join(dtDir, "node_modules", ".bin", "dws"),
		)
	}
	for _, c := range candidates {
		if st, err := os.Stat(c); err == nil && !st.IsDir() {
			return c
		}
	}
	return ""
}

func sanitizedCLIEnv(acc ConnectorAccount) []string {
	var safe []string
	for _, entry := range os.Environ() {
		key := strings.SplitN(entry, "=", 2)[0]
		if strings.HasPrefix(key, "LARK") || strings.HasPrefix(key, "FEISHU") ||
			strings.HasPrefix(key, "DWS_") || strings.HasPrefix(key, "DINGTALK") {
			continue
		}
		safe = append(safe, entry)
	}
	safe = append(safe, "LARKSUITE_CLI_NO_UPDATE_NOTIFIER=1", "LARK_CLI_NO_PROXY_WARN=1", "DWS_LANG=zh")
	if acc.CLIHome != "" {
		safe = append(safe,
			"HOME="+acc.CLIHome,
			"XDG_CONFIG_HOME="+filepath.Join(acc.CLIHome, ".config"),
			"XDG_DATA_HOME="+filepath.Join(acc.CLIHome, ".local/share"),
		)
	}
	return safe
}

func extractReceiptMessageID(v any) string {
	switch x := v.(type) {
	case map[string]any:
		for _, k := range []string{"message_id", "messageId", "openMessageId"} {
			if s, ok := x[k].(string); ok && s != "" {
				return s
			}
		}
		for _, child := range x {
			if id := extractReceiptMessageID(child); id != "" {
				return id
			}
		}
	case []any:
		for _, child := range x {
			if id := extractReceiptMessageID(child); id != "" {
				return id
			}
		}
	}
	return ""
}
