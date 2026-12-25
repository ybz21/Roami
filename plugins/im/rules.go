package im

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

const (
	storageRulesKey         = "inbound_rules_state_v1"
	storageInboundConfigKey = "inbound_pipeline_config_v1"
)

const defaultRuleScript = `# Roami IM -> 首页个人智能体动态规则脚本 (v1)
# 运行于受限沙箱，只能调用 ctx.trigger() / ctx.digest() 产出意图计划

def on_message(event, ctx):
    if event.type != "message.received" or event.direction != "inbound":
        return

    # 示例：重要私聊未读 5 分钟后起草回复
    if event.chat_type == "p2p" and event.read_state == "unread":
        ctx.trigger(
            rule_id="r_default_p2p",
            action="draft_reply",
            delay_seconds=300,
            hint="总结对方核心诉求并起草回复，推送到首页确认卡"
        )
`

type RuleVersion struct {
	Version   int    `json:"version"`
	Code      string `json:"code"`
	Summary   string `json:"summary"`
	CreatedAt string `json:"created_at"`
}

type RulesState struct {
	ActiveVersion int           `json:"active_version"`
	Draft         *RuleVersion  `json:"draft,omitempty"`
	Versions      []RuleVersion `json:"versions"`
}

type InboundPipelineConfig struct {
	Enabled         bool     `json:"enabled"`
	MaxAction       string   `json:"max_action"` // notify | draft_reply | auto_reply | spawn_task
	QuietHours      string   `json:"quiet_hours"`
	DebounceSeconds int      `json:"debounce_seconds"`
	MaxWakesPerHour int      `json:"max_wakes_per_hour"`
	AccountIDs      []string `json:"account_ids,omitempty"`
}

func loadRulesState(ctx *sdk.Ctx) (RulesState, error) {
	raw, err := kvGet(ctx, storageRulesKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return RulesState{
			ActiveVersion: 1,
			Versions: []RuleVersion{
				{
					Version:   1,
					Code:      defaultRuleScript,
					Summary:   "初始规则：私聊未读 5 分钟起草回复",
					CreatedAt: time.Now().Format(time.RFC3339),
				},
			},
		}, nil
	}
	var st RulesState
	if err := json.Unmarshal([]byte(raw), &st); err != nil {
		return RulesState{}, err
	}
	return st, nil
}

func saveRulesState(ctx *sdk.Ctx, st RulesState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return kvSet(ctx, storageRulesKey, string(raw))
}

func loadInboundConfig(ctx *sdk.Ctx) InboundPipelineConfig {
	raw, err := kvGet(ctx, storageInboundConfigKey)
	if err != nil || strings.TrimSpace(raw) == "" {
		return InboundPipelineConfig{
			Enabled:         true,
			MaxAction:       "draft_reply",
			QuietHours:      "22:00-08:30",
			DebounceSeconds: 15,
			MaxWakesPerHour: 10,
		}
	}
	var cfg InboundPipelineConfig
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return InboundPipelineConfig{Enabled: true, MaxAction: "draft_reply", QuietHours: "22:00-08:30", DebounceSeconds: 15, MaxWakesPerHour: 10}
	}
	return cfg
}

var forbiddenScriptTokens = regexp.MustCompile(`(\bimport\s+(os|sys|subprocess|socket|urllib|http|requests|shutil|pathlib|importlib)\b|\bfrom\s+(os|sys|subprocess|socket|urllib|http|requests|shutil|pathlib|importlib)\b|__import__|__builtins__|__subclasses__|\b(eval|exec|compile|open|getattr|setattr|globals|locals)\s*\()`)

func validateRuleScript(code string) error {
	if strings.TrimSpace(code) == "" {
		return fmt.Errorf("rule script code cannot be empty")
	}
	if len(code) > 65536 {
		return fmt.Errorf("rule script exceeds 64KB limit")
	}
	if !strings.Contains(code, "def on_message(") {
		return fmt.Errorf("rule script must define entrypoint `def on_message(event, ctx):`")
	}
	if m := forbiddenScriptTokens.FindString(code); m != "" {
		return fmt.Errorf("rule script contains forbidden operation %q (sandbox forbids I/O, network, and subprocess)", m)
	}
	// Run real AST + restricted-builtins check in the isolated Python sandbox.
	if _, err := runRuleSandbox(code, nil); err != nil {
		return err
	}
	return nil
}

func activeRule(st RulesState) RuleVersion {
	for _, v := range st.Versions {
		if v.Version == st.ActiveVersion {
			return v
		}
	}
	if len(st.Versions) > 0 {
		return st.Versions[len(st.Versions)-1]
	}
	return RuleVersion{Version: 1, Code: defaultRuleScript}
}

func ruleGet(ctx *sdk.Ctx, _ map[string]string) (any, error) {
	st, err := loadRulesState(ctx)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"active":         activeRule(st),
		"active_version": st.ActiveVersion,
		"draft":          st.Draft,
		"versions":       st.Versions,
		"pipeline":       loadInboundConfig(ctx),
	}, nil
}

func ruleDraft(ctx *sdk.Ctx, args map[string]string) (any, error) {
	code := args["code"]
	if err := validateRuleScript(code); err != nil {
		return nil, err
	}
	st, err := loadRulesState(ctx)
	if err != nil {
		return nil, err
	}
	nextVer := 1
	for _, v := range st.Versions {
		if v.Version >= nextVer {
			nextVer = v.Version + 1
		}
	}
	summary := strings.TrimSpace(args["summary"])
	if summary == "" {
		summary = fmt.Sprintf("规则草稿 v%d", nextVer)
	}
	st.Draft = &RuleVersion{
		Version:   nextVer,
		Code:      code,
		Summary:   summary,
		CreatedAt: time.Now().Format(time.RFC3339),
	}
	if err := saveRulesState(ctx, st); err != nil {
		return nil, err
	}
	return map[string]any{"draft": st.Draft, "validated": true}, nil
}

// rulePreview executes the draft (or active) script inside the isolated Python
// rule_runner.py sandbox against recent local messages so the user can inspect
// exact matched hits and emitted actions before publishing.
func rulePreview(ctx *sdk.Ctx, args map[string]string) (any, error) {
	st, err := loadRulesState(ctx)
	if err != nil {
		return nil, err
	}
	target := activeRule(st)
	if st.Draft != nil && args["use_active"] != "true" {
		target = *st.Draft
	}
	hours := 24
	if n, err := strconv.Atoi(strings.TrimSpace(args["hours"])); err == nil && n > 0 && n <= 168 {
		hours = n
	}
	cutoff := time.Now().Add(-time.Duration(hours) * time.Hour).UnixMilli()
	msgs, err := loadMessages(ctx)
	if err != nil {
		return nil, err
	}
	var windowMsgs []ConnectorMessage
	msgByID := map[string]ConnectorMessage{}
	for _, m := range msgs {
		if m.Direction != "inbound" || m.CreatedAtMs < cutoff {
			continue
		}
		windowMsgs = append(windowMsgs, m)
		msgByID[m.ID] = m
	}
	results, err := runRuleSandbox(target.Code, windowMsgs)
	if err != nil {
		return nil, err
	}
	type previewHit struct {
		MessageID string `json:"message_id"`
		Platform  string `json:"platform"`
		Sender    string `json:"sender"`
		Text      string `json:"text"`
		RuleID    string `json:"rule_id"`
		Action    string `json:"action"`
		Kind      string `json:"kind"`
	}
	var hits []previewHit
	for _, r := range results {
		m, ok := msgByID[r.MessageID]
		if !ok {
			continue
		}
		for _, p := range r.Plans {
			hits = append(hits, previewHit{
				MessageID: m.ID,
				Platform:  m.Platform,
				Sender:    m.SenderName,
				Text:      m.Text,
				RuleID:    p.RuleID,
				Action:    p.Action,
				Kind:      p.Kind,
			})
		}
	}
	if hits == nil {
		hits = []previewHit{}
	}
	return map[string]any{
		"version":       target.Version,
		"window_hours":  hours,
		"scanned_count": len(windowMsgs),
		"matched_count": len(hits),
		"hits":          hits,
		"sandbox":       "python-ast-rlimit",
	}, nil
}

func rulePublish(ctx *sdk.Ctx, _ map[string]string) (any, error) {
	st, err := loadRulesState(ctx)
	if err != nil {
		return nil, err
	}
	if st.Draft == nil {
		return nil, fmt.Errorf("no draft to publish; call rule-draft first")
	}
	if err := validateRuleScript(st.Draft.Code); err != nil {
		return nil, err
	}
	published := *st.Draft
	published.CreatedAt = time.Now().Format(time.RFC3339)
	st.Versions = append(st.Versions, published)
	st.ActiveVersion = published.Version
	st.Draft = nil
	if err := saveRulesState(ctx, st); err != nil {
		return nil, err
	}
	return map[string]any{"published": published, "active_version": st.ActiveVersion}, nil
}

func ruleRollback(ctx *sdk.Ctx, args map[string]string) (any, error) {
	st, err := loadRulesState(ctx)
	if err != nil {
		return nil, err
	}
	targetVer := 0
	if raw := strings.TrimSpace(args["version"]); raw != "" {
		n, err := strconv.Atoi(strings.TrimPrefix(raw, "v"))
		if err != nil {
			return nil, fmt.Errorf("invalid version %q", raw)
		}
		targetVer = n
	} else if len(st.Versions) >= 2 {
		// Default rollback: previous version before active.
		for i := len(st.Versions) - 1; i >= 0; i-- {
			if st.Versions[i].Version < st.ActiveVersion {
				targetVer = st.Versions[i].Version
				break
			}
		}
	}
	if targetVer == 0 {
		return nil, fmt.Errorf("no earlier rule version available to rollback")
	}
	found := false
	for _, v := range st.Versions {
		if v.Version == targetVer {
			found = true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("rule version v%d not found", targetVer)
	}
	st.ActiveVersion = targetVer
	if err := saveRulesState(ctx, st); err != nil {
		return nil, err
	}
	return map[string]any{"active_version": st.ActiveVersion, "active": activeRule(st)}, nil
}

func inboundConfig(ctx *sdk.Ctx, args map[string]string) (any, error) {
	cfg := loadInboundConfig(ctx)
	changed := false
	if v, ok := args["enabled"]; ok {
		cfg.Enabled = v == "true" || v == "1"
		changed = true
	}
	if v, ok := args["max_action"]; ok && v != "" {
		switch v {
		case "notify", "draft_reply", "auto_reply", "spawn_task":
			cfg.MaxAction = v
			changed = true
		default:
			return nil, fmt.Errorf("invalid max_action %q", v)
		}
	}
	if v, ok := args["quiet_hours"]; ok {
		cfg.QuietHours = strings.TrimSpace(v)
		changed = true
	}
	if v, ok := args["debounce_seconds"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 0 && n <= 300 {
			cfg.DebounceSeconds = n
			changed = true
		}
	}
	if v, ok := args["max_wakes_per_hour"]; ok {
		if n, err := strconv.Atoi(v); err == nil && n >= 1 && n <= 120 {
			cfg.MaxWakesPerHour = n
			changed = true
		}
	}
	if v, ok := args["account_ids"]; ok {
		cfg.AccountIDs = parseCSV(v)
		changed = true
	}
	if changed {
		raw, err := json.Marshal(cfg)
		if err != nil {
			return nil, err
		}
		if err := kvSet(ctx, storageInboundConfigKey, string(raw)); err != nil {
			return nil, err
		}
	}
	return cfg, nil
}
