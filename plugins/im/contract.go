package im

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"

	_ "modernc.org/sqlite"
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
	rawExt := map[string]any{
		"chatType": m.ChatType,
	}
	if m.ViaAgent != "" {
		rawExt["viaAgent"] = m.ViaAgent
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
	for _, a := range accounts {
		accNames[a.ID] = a.Name
	}
	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}

	items := make([]sdk.ConnectorItem, 0, len(msgs))
	for _, m := range msgs {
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

// importSuperWork migrates accounts and recent messages from a local SuperWork
// SQLite database (e.g. /home/ai/codes/super-work/state/core/im.sqlite3) into
// roam.im-bridge without requiring any Python runtime.
func importSuperWork(ctx *sdk.Ctx, args map[string]string) (any, error) {
	dbPath := strings.TrimSpace(args["db"])
	if dbPath == "" {
		return nil, fmt.Errorf("db path is required (e.g. --db /path/to/super-work/state/core/im.sqlite3)")
	}
	limit := 500
	if n, err := strconv.Atoi(strings.TrimSpace(args["limit"])); err == nil && n > 0 && n <= 1000 {
		limit = n
	}
	db, err := sql.Open("sqlite", dbPath+"?mode=ro")
	if err != nil {
		return nil, fmt.Errorf("open super-work db: %w", err)
	}
	defer db.Close()

	// 1. Import accounts
	importedAccounts := 0
	existingAcc, _ := loadAccounts(ctx)
	accSeen := map[string]bool{}
	for _, a := range existingAcc {
		accSeen[a.ID] = true
	}
	if rows, err := db.Query(`SELECT id, platform, COALESCE(profile, ''), COALESCE(name, ''), COALESCE(user_id, '') FROM accounts`); err == nil {
		defer rows.Close()
		now := time.Now().Format(time.RFC3339)
		for rows.Next() {
			var id, platform, profile, name, userID string
			if err := rows.Scan(&id, &platform, &profile, &name, &userID); err != nil {
				continue
			}
			if accSeen[id] {
				continue
			}
			accSeen[id] = true
			existingAcc = append(existingAcc, ConnectorAccount{
				ID:              id,
				Platform:        platform,
				Name:            name,
				Profile:         profile,
				UserID:          userID,
				Connected:       true,
				CanSend:         platform != "github",
				SendPolicy:      SendPolicyConfirm,
				EnabledForAgent: true,
				UpdatedAt:       now,
			})
			importedAccounts++
		}
		if importedAccounts > 0 {
			_ = saveAccounts(ctx, existingAcc)
		}
	}

	// 2. Load conversation names map
	convNames := map[string]string{}
	if rows, err := db.Query(`SELECT account_id, chat_id, COALESCE(name, '') FROM conversations`); err == nil {
		defer rows.Close()
		for rows.Next() {
			var accID, chatID, name string
			if err := rows.Scan(&accID, &chatID, &name); err == nil && name != "" {
				convNames[accID+":"+chatID] = name
			}
		}
	}

	// 3. Import latest messages with deduplication
	var incoming []ConnectorMessage
	rows, err := db.Query(`SELECT account_id, platform, COALESCE(chat_type, ''), message_id, chat_id, COALESCE(sender_id, ''), COALESCE(direction, 'inbound'), COALESCE(content, ''), created_at_ms, COALESCE(raw_json, '') FROM messages ORDER BY created_at_ms DESC LIMIT ?`, limit)
	if err != nil {
		return nil, fmt.Errorf("query super-work messages: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var accID, platform, chatType, msgID, chatID, senderID, dir, content, rawJSON string
		var createdAtMs int64
		if err := rows.Scan(&accID, &platform, &chatType, &msgID, &chatID, &senderID, &dir, &content, &createdAtMs, &rawJSON); err != nil {
			continue
		}
		senderName := ""
		chatName := convNames[accID+":"+chatID]
		if rawJSON != "" {
			var raw map[string]any
			if json.Unmarshal([]byte(rawJSON), &raw) == nil {
				if s, ok := raw["sender"].(map[string]any); ok {
					senderName, _ = s["name"].(string)
				}
				if chatName == "" {
					if subj, ok := raw["subject"].(string); ok && subj != "" {
						chatName = subj
					}
				}
			}
		}
		incoming = append(incoming, ConnectorMessage{
			ID:          msgID,
			AccountID:   accID,
			Platform:    platform,
			ChatID:      chatID,
			ChatName:    chatName,
			ChatType:    chatType,
			SenderID:    senderID,
			SenderName:  senderName,
			Direction:   dir,
			Text:        content,
			ReadState:   "unknown",
			CreatedAtMs: createdAtMs,
		})
	}
	importedMessages, err := mergeMessagesDedup(ctx, incoming)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"imported_accounts": importedAccounts,
		"imported_messages": importedMessages,
		"source_db":         dbPath,
	}, nil
}
