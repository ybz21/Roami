package im

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

const storageDigestConfigKey = "daily_digest_config_v1"

// DailyDigestConfig stores the user's daily message summary preferences.
// Scheduling reuses Roami's native daily_brief / cron rather than a duplicate timer.
type DailyDigestConfig struct {
	Enabled  bool   `json:"enabled"`
	DailyAt  string `json:"daily_at"` // HH:MM, e.g. "18:00"
	Scope    string `json:"scope"`    // all | unread | bucket
	Bucket   string `json:"bucket,omitempty"`
	Timezone string `json:"timezone,omitempty"`
}

// DigestChatGroup is a compact per-conversation slice returned to the Personal Agent
// so it can summarize a full day of IM traffic in a single tool call.
type DigestChatGroup struct {
	AccountID   string             `json:"account_id"`
	AccountName string             `json:"account_name"`
	Platform    string             `json:"platform"`
	ChatID      string             `json:"chat_id"`
	ChatName    string             `json:"chat_name"`
	ChatType    string             `json:"chat_type"`
	TotalCount  int                `json:"total_count"`
	UnreadCount int                `json:"unread_count"`
	LatestAtMs  int64              `json:"latest_at_ms"`
	Messages    []ConnectorMessage `json:"messages"`
}

func loadDigestConfig(ctx *sdk.Ctx) DailyDigestConfig {
	raw, err := kvGet(ctx, storageDigestConfigKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return DailyDigestConfig{
			Enabled:  false,
			DailyAt:  "18:00",
			Scope:    "all",
			Bucket:   "daily_1800",
			Timezone: "Asia/Shanghai",
		}
	}
	var cfg DailyDigestConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return DailyDigestConfig{Enabled: false, DailyAt: "18:00", Scope: "all", Bucket: "daily_1800", Timezone: "Asia/Shanghai"}
	}
	if cfg.DailyAt == "" {
		cfg.DailyAt = "18:00"
	}
	if cfg.Scope == "" {
		cfg.Scope = "all"
	}
	return cfg
}

func digestConfig(ctx *sdk.Ctx, args map[string]string) (any, error) {
	cfg := loadDigestConfig(ctx)
	changed := false
	if v, ok := args["enabled"]; ok {
		cfg.Enabled = v == "true" || v == "1"
		changed = true
	}
	if v, ok := args["daily_at"]; ok && strings.TrimSpace(v) != "" {
		if _, valid := parseHHMM(v); !valid {
			return nil, fmt.Errorf("invalid daily_at %q (expected HH:MM)", v)
		}
		cfg.DailyAt = strings.TrimSpace(v)
		changed = true
	}
	if v, ok := args["scope"]; ok && strings.TrimSpace(v) != "" {
		switch v {
		case "all", "unread", "bucket":
			cfg.Scope = v
			changed = true
		default:
			return nil, fmt.Errorf("invalid scope %q (allowed: all, unread, bucket)", v)
		}
	}
	if v, ok := args["bucket"]; ok {
		cfg.Bucket = strings.TrimSpace(v)
		changed = true
	}
	if v, ok := args["timezone"]; ok && strings.TrimSpace(v) != "" {
		cfg.Timezone = strings.TrimSpace(v)
		changed = true
	}
	if changed {
		raw, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		if err := kvSet(ctx, storageDigestConfigKey, string(raw)); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}

// digestBuild aggregates messages within the requested time window into compact
// per-conversation groups so the Personal Agent can generate a structured daily summary.
func digestBuild(ctx *sdk.Ctx, args map[string]string) (any, error) {
	hours := 24
	if n, err := strconv.Atoi(strings.TrimSpace(args["hours"])); err == nil && n > 0 && n <= 168 {
		hours = n
	}
	maxPerChat := 15
	if n, err := strconv.Atoi(strings.TrimSpace(args["max_per_chat"])); err == nil && n > 0 && n <= 50 {
		maxPerChat = n
	}
	platform := strings.ToLower(strings.TrimSpace(args["platform"]))
	accountID := strings.TrimSpace(args["account_id"])
	unreadOnly := args["unread_only"] == "true" || args["unread_only"] == "1" || args["scope"] == "unread"
	cutoffMs := time.Now().Add(-time.Duration(hours) * time.Hour).UnixMilli()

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

	groups := map[string]*DigestChatGroup{}
	totalMsgs := 0
	totalUnread := 0
	for _, m := range msgs {
		if selfID := selfByAcc[m.AccountID]; selfID != "" && m.SenderID == selfID {
			m.Direction = "outbound"
		}
		m = normalizeOutboundOrigin(m, sendsByMsg)
		if m.CreatedAtMs < cutoffMs {
			continue
		}
		if platform != "" && platform != "all" && m.Platform != platform {
			continue
		}
		if accountID != "" && m.AccountID != accountID {
			continue
		}
		if unreadOnly && !(m.Direction == "inbound" && m.ReadState == "unread") {
			continue
		}
		key := m.AccountID + ":" + m.ChatID
		g, ok := groups[key]
		if !ok {
			name := m.ChatName
			if name == "" {
				name = m.SenderName
			}
			if name == "" {
				name = m.ChatID
			}
			accName := accNames[m.AccountID]
			if accName == "" {
				accName = platformDisplayName(m.Platform)
			}
			g = &DigestChatGroup{
				AccountID:   m.AccountID,
				AccountName: accName,
				Platform:    m.Platform,
				ChatID:      m.ChatID,
				ChatName:    name,
				ChatType:    m.ChatType,
			}
			groups[key] = g
		}
		g.TotalCount++
		totalMsgs++
		if m.Direction == "inbound" && m.ReadState == "unread" {
			g.UnreadCount++
			totalUnread++
		}
		if m.CreatedAtMs > g.LatestAtMs {
			g.LatestAtMs = m.CreatedAtMs
		}
		// Truncate individual message bodies to keep the summary prompt compact.
		clipped := m
		if r := []rune(clipped.Text); len(r) > 280 {
			clipped.Text = string(r[:280]) + "…"
		}
		g.Messages = append(g.Messages, clipped)
	}

	list := make([]DigestChatGroup, 0, len(groups))
	for _, g := range groups {
		sort.Slice(g.Messages, func(i, j int) bool {
			return g.Messages[i].CreatedAtMs < g.Messages[j].CreatedAtMs
		})
		if len(g.Messages) > maxPerChat {
			g.Messages = g.Messages[len(g.Messages)-maxPerChat:]
		}
		list = append(list, *g)
	}
	// Prioritize conversations with unread messages, then most recent activity.
	sort.Slice(list, func(i, j int) bool {
		if (list[i].UnreadCount > 0) != (list[j].UnreadCount > 0) {
			return list[i].UnreadCount > 0
		}
		return list[i].LatestAtMs > list[j].LatestAtMs
	})

	canonicalItems := make([]sdk.ConnectorItem, 0, totalMsgs)
	for _, g := range list {
		for _, m := range g.Messages {
			canonicalItems = append(canonicalItems, toConnectorItem(m, g.AccountName))
		}
	}

	return map[string]any{
		"pluginId":       "roam.im-bridge",
		"window_hours":   hours,
		"generated_at":   time.Now().Format(time.RFC3339),
		"total_messages": totalMsgs,
		"total_unread":   totalUnread,
		"chat_count":     len(list),
		"chats":          list,
		"groups":         list,
		"items":          canonicalItems,
		"prompt_hint":    "请按【需立即回复/待办】【重要进展】【群聊折叠】三段式输出今日消息总结；如有重要未回复私聊可附带起草回复建议。",
	}, nil
}

// digestPush packages the current digest window into a single InboundEventEnvelope
// and pushes it to the Home Personal Agent (POST /v1/main-conversation/inbound-events).
func digestPush(ctx *sdk.Ctx, args map[string]string) (any, error) {
	built, err := digestBuild(ctx, args)
	if err != nil {
		return nil, err
	}
	res := built.(map[string]any)
	chats := res["chats"].([]DigestChatGroup)
	var flat []ConnectorMessage
	for _, g := range chats {
		for _, m := range g.Messages {
			if len(flat) >= 50 {
				break
			}
			flat = append(flat, m)
		}
	}
	if len(flat) == 0 {
		return map[string]any{"pushed": false, "reason": "window has no messages", "digest": res}, nil
	}
	now := time.Now()
	env := InboundEventEnvelope{
		EventUID:        fmt.Sprintf("im:daily-digest:%s:%d", now.Format("2006-01-02"), res["total_messages"].(int)),
		SourcePlugin:    "roam.im-bridge",
		RuleID:          "daily_digest",
		RuleVersion:     "builtin",
		TriggerMode:     "digest",
		RequestedAction: "notify",
		EffectiveAction: "notify",
		Messages:        flat,
		Hint:            res["prompt_hint"].(string),
	}
	pushErr := pushInboundToPersonalAgent(env)
	return map[string]any{
		"pushed":     pushErr == nil,
		"push_error": errString(pushErr),
		"event_uid":  env.EventUID,
		"digest":     res,
	}, nil
}

func errString(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}
