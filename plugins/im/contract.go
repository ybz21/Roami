package im

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

func connectorKindForPlatform(platform string) string {
	switch platform {
	case "email":
		return "email"
	case "github":
		return "development"
	default:
		return "im"
	}
}

func itemKindForPlatform(platform string) string {
	switch platform {
	case "email":
		return "email"
	case "github":
		return "notification"
	default:
		return "message"
	}
}

// toConnectorItem converts an internal ConnectorMessage into the canonical
// cross-source sdk.ConnectorItem envelope.
func toConnectorItem(m ConnectorMessage, accountName string) sdk.ConnectorItem {
	if accountName == "" {
		accountName = platformDisplayName(m.Platform)
	}
	readState := m.ReadState
	if readState == "" {
		readState = "unknown"
	}
	m = normalizeOutboundOrigin(m, nil)
	rawExt := map[string]any{
		"chatType": m.ChatType,
	}
	if m.SendOrigin != "" {
		rawExt["sendOrigin"] = m.SendOrigin
	}
	if m.ViaAgent != "" {
		rawExt["viaAgent"] = m.ViaAgent
	}
	if m.AgentSessionID != "" {
		rawExt["agentSessionId"] = m.AgentSessionID
	}
	if m.AgentSessionLabel != "" {
		rawExt["agentSessionLabel"] = m.AgentSessionLabel
	}
	return sdk.ConnectorItem{
		ItemUID: fmt.Sprintf("roam.im-bridge:%s:%s", m.AccountID, m.ID),
		Source: sdk.ConnectorSource{
			PluginID:      "roam.im-bridge",
			ConnectorKind: connectorKindForPlatform(m.Platform),
			Platform:      m.Platform,
			AccountID:     m.AccountID,
			AccountName:   accountName,
		},
		ThreadID:    m.ChatID,
		ThreadTitle: m.ChatName,
		Kind:        itemKindForPlatform(m.Platform),
		Direction:   m.Direction,
		Author: sdk.ConnectorActor{
			ID:   m.SenderID,
			Name: m.SenderName,
		},
		BodyText:    m.Text,
		CreatedAtMs: m.CreatedAtMs,
		ReadState:   readState,
		Unread:      m.Direction == "inbound" && readState == "unread",
		RawExt:      rawExt,
	}
}

// connectorQuery implements the standard `query` contract command for
// `roami connector query`, returning canonical sdk.ConnectorItem records.
func connectorQuery(ctx *sdk.Ctx, args map[string]string) (any, error) {
	platform := strings.ToLower(strings.TrimSpace(args["platform"]))
	accountID := strings.TrimSpace(args["account_id"])
	if accountID == "" {
		accountID = strings.TrimSpace(args["account"])
	}
	threadID := strings.TrimSpace(args["thread_id"])
	if threadID == "" {
		threadID = strings.TrimSpace(args["chat_id"])
	}
	q := strings.ToLower(strings.TrimSpace(args["q"]))
	if q == "" {
		q = strings.ToLower(strings.TrimSpace(args["query"]))
	}
	unreadOnly := args["unread_only"] == "true" || args["unread_only"] == "1"
	hours := 0
	if n, err := strconv.Atoi(strings.TrimSpace(args["hours"])); err == nil && n > 0 {
		hours = n
	}
	limit := 50
	if n, err := strconv.Atoi(strings.TrimSpace(args["limit"])); err == nil && n > 0 && n <= 200 {
		limit = n
	}

	var cutoffMs int64
	if rawSince := strings.TrimSpace(args["since"]); rawSince != "" {
		cutoffMs = parseAnyTimestampMs(rawSince)
	} else if hours > 0 {
		cutoffMs = time.Now().Add(-time.Duration(hours) * time.Hour).UnixMilli()
	}

	accounts, _ := loadAccounts(ctx)
	accNames := map[string]string{}
	selfByAcc := map[string]string{}
	for _, a := range accounts {
		accNames[a.ID] = a.Name
		if a.UserID != "" {
			selfByAcc[a.ID] = a.UserID
		}
	}
	sendsByMsg := indexSendsByMsgID(ctx)
	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}

	items := make([]sdk.ConnectorItem, 0, len(msgs))
	for _, m := range msgs {
		if selfID := selfByAcc[m.AccountID]; selfID != "" && m.SenderID == selfID {
			m.Direction = "outbound"
		}
		m = normalizeOutboundOrigin(m, sendsByMsg)
		if cutoffMs > 0 && m.CreatedAtMs < cutoffMs {
			continue
		}
		if platform != "" && platform != "all" && m.Platform != platform {
			continue
		}
		if accountID != "" && m.AccountID != accountID {
			continue
		}
		if threadID != "" && m.ChatID != threadID {
			continue
		}
		if unreadOnly && !(m.Direction == "inbound" && m.ReadState == "unread") {
			continue
		}
		if q != "" {
			hay := strings.ToLower(m.ChatName + " " + m.SenderName + " " + m.Text)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		items = append(items, toConnectorItem(m, accNames[m.AccountID]))
	}
	sort.Slice(items, func(i, j int) bool { return items[i].CreatedAtMs > items[j].CreatedAtMs })
	if len(items) > limit {
		items = items[:limit]
	}
	return sdk.ConnectorQueryResponse{Items: items, Count: len(items)}, nil
}

// connectorAct implements the standard `act` contract command by delegating to
// sendAsUser (mandatory host-side policy gating & one-time confirm_token).
func connectorAct(ctx *sdk.Ctx, args map[string]string) (any, error) {
	if args["chat_id"] == "" && args["thread_id"] != "" {
		copied := make(map[string]string, len(args)+1)
		for k, v := range args {
			copied[k] = v
		}
		copied["chat_id"] = args["thread_id"]
		args = copied
	}
	return sendAsUser(ctx, args)
}
