package im

import (
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

//go:embed rule_runner.py
var ruleRunnerScript string

const storageWakeLogKey = "inbound_wake_log_v1"

// RulePlan is one action plan emitted by rules.py inside the Python sandbox.
type RulePlan struct {
	Kind         string         `json:"kind"` // trigger | digest
	RuleID       string         `json:"rule_id"`
	Action       string         `json:"action"` // notify | draft_reply | auto_reply | spawn_task
	Priority     string         `json:"priority,omitempty"`
	DelaySeconds int            `json:"delay_seconds,omitempty"`
	Bucket       string         `json:"bucket,omitempty"`
	Schedule     string         `json:"schedule,omitempty"`
	Condition    map[string]any `json:"condition,omitempty"`
	Hint         string         `json:"hint,omitempty"`
}

type sandboxEventResult struct {
	MessageID string     `json:"message_id"`
	Plans     []RulePlan `json:"plans"`
}

// InboundEventEnvelope is posted to agent-runtime's POST /v1/main-conversation/inbound-events.
type InboundEventEnvelope struct {
	EventUID        string             `json:"eventUid"`
	SourcePlugin    string             `json:"sourcePlugin"`
	RuleID          string             `json:"ruleId"`
	RuleVersion     string             `json:"ruleVersion"`
	TriggerMode     string             `json:"triggerMode"` // immediate | unread_delayed | digest
	RequestedAction string             `json:"requestedAction"`
	EffectiveAction string             `json:"effectiveAction"`
	Messages        []ConnectorMessage `json:"messages"`
	Hint            string             `json:"hint,omitempty"`
}

func runRuleSandbox(code string, msgs []ConnectorMessage) ([]sandboxEventResult, error) {
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		return nil, fmt.Errorf("python3 not found for rule sandbox: %w", err)
	}
	events := make([]map[string]any, 0, len(msgs))
	for _, m := range msgs {
		events = append(events, map[string]any{
			"type":          "message.received",
			"message_id":    m.ID,
			"account_id":    m.AccountID,
			"platform":      m.Platform,
			"chat_id":       m.ChatID,
			"chat_name":     m.ChatName,
			"chat_type":     m.ChatType,
			"sender_id":     m.SenderID,
			"sender_name":   m.SenderName,
			"direction":     m.Direction,
			"text":          m.Text,
			"content":       m.Text,
			"read_state":    m.ReadState,
			"created_at_ms": m.CreatedAtMs,
		})
	}
	reqBody, err := json.Marshal(map[string]any{
		"code":   code,
		"events": events,
		"config": map[string]any{},
	})
	if err != nil {
		return nil, err
	}

	cctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(cctx, pyBin, "-I", "-c", ruleRunnerScript)
	cmd.Stdin = bytes.NewReader(reqBody)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("rule sandbox execution failed: %s", msg)
	}
	var resp struct {
		OK      bool                 `json:"ok"`
		Error   string               `json:"error"`
		Results []sandboxEventResult `json:"results"`
	}
	if err := json.Unmarshal(stdout.Bytes(), &resp); err != nil {
		return nil, fmt.Errorf("invalid sandbox output: %w", err)
	}
	if !resp.OK {
		return nil, fmt.Errorf("rule sandbox error: %s", resp.Error)
	}
	return resp.Results, nil
}

// clampAction enforces the host-configured max_action ceiling so a rule script
// can never escalate beyond what the user permitted.
func clampAction(requested, maxAllowed string) string {
	order := map[string]int{
		"notify":      1,
		"draft_reply": 2,
		"auto_reply":  3,
		"spawn_task":  4,
	}
	reqRank := order[requested]
	if reqRank == 0 {
		reqRank = 1
		requested = "notify"
	}
	maxRank := order[maxAllowed]
	if maxRank == 0 {
		maxRank = 2
		maxAllowed = "draft_reply"
	}
	if reqRank > maxRank {
		return maxAllowed
	}
	return requested
}

// inQuietHours checks whether now (local HH:MM) falls inside "HH:MM-HH:MM".
func inQuietHours(quietRange string, now time.Time) bool {
	parts := strings.Split(strings.TrimSpace(quietRange), "-")
	if len(parts) != 2 {
		return false
	}
	startMin, ok1 := parseHHMM(parts[0])
	endMin, ok2 := parseHHMM(parts[1])
	if !ok1 || !ok2 {
		return false
	}
	cur := now.Hour()*60 + now.Minute()
	if startMin <= endMin {
		return cur >= startMin && cur < endMin
	}
	// Overnight window (e.g. 22:00-08:30)
	return cur >= startMin || cur < endMin
}

func parseHHMM(s string) (int, bool) {
	parts := strings.Split(strings.TrimSpace(s), ":")
	if len(parts) != 2 {
		return 0, false
	}
	h, err1 := strconv.Atoi(parts[0])
	m, err2 := strconv.Atoi(parts[1])
	if err1 != nil || err2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, false
	}
	return h*60 + m, true
}

func allowHourlyWake(ctx *sdk.Ctx, maxPerHour int, now time.Time) bool {
	if maxPerHour <= 0 {
		return true
	}
	raw, _ := kvGet(ctx, storageWakeLogKey)
	var stamps []int64
	_ = json.Unmarshal([]byte(raw), &stamps)
	cutoff := now.Add(-time.Hour).Unix()
	var recent []int64
	for _, ts := range stamps {
		if ts >= cutoff {
			recent = append(recent, ts)
		}
	}
	if len(recent) >= maxPerHour {
		return false
	}
	recent = append(recent, now.Unix())
	encoded, _ := json.Marshal(recent)
	_ = kvSet(ctx, storageWakeLogKey, string(encoded))
	return true
}

// evaluateInboundMessages runs active rules.py inside the Python sandbox,
// applies host guardrails (switch, account filter, quiet hours, rate limit,
// action ceiling), and returns the envelopes ready for Personal Agent delivery.
func evaluateInboundMessages(ctx *sdk.Ctx, msgs []ConnectorMessage, now time.Time) ([]InboundEventEnvelope, error) {
	cfg := loadInboundConfig(ctx)
	if !cfg.Enabled || len(msgs) == 0 {
		return nil, nil
	}
	if inQuietHours(cfg.QuietHours, now) {
		return nil, nil
	}
	allowedAcc := map[string]bool{}
	for _, id := range cfg.AccountIDs {
		allowedAcc[id] = true
	}
	var eligible []ConnectorMessage
	for _, m := range msgs {
		if m.Direction != "inbound" {
			continue
		}
		if len(allowedAcc) > 0 && !allowedAcc[m.AccountID] {
			continue
		}
		eligible = append(eligible, m)
	}
	if len(eligible) == 0 {
		return nil, nil
	}

	st, err := loadRulesState(ctx)
	if err != nil {
		return nil, err
	}
	active := activeRule(st)
	results, err := runRuleSandbox(active.Code, eligible)
	if err != nil {
		return nil, err
	}
	msgByID := map[string]ConnectorMessage{}
	for _, m := range eligible {
		msgByID[m.ID] = m
	}

	var envelopes []InboundEventEnvelope
	for _, r := range results {
		msg, ok := msgByID[r.MessageID]
		if !ok {
			continue
		}
		for _, plan := range r.Plans {
			if !allowHourlyWake(ctx, cfg.MaxWakesPerHour, now) {
				break
			}
			mode := "immediate"
			if plan.Kind == "digest" {
				mode = "digest"
			} else if plan.DelaySeconds > 0 || plan.Condition != nil {
				mode = "unread_delayed"
			}
			envelopes = append(envelopes, InboundEventEnvelope{
				EventUID:        fmt.Sprintf("im:%s:%s:%s", msg.AccountID, msg.ID, plan.RuleID),
				SourcePlugin:    "roam.im-bridge",
				RuleID:          plan.RuleID,
				RuleVersion:     fmt.Sprintf("v%d", active.Version),
				TriggerMode:     mode,
				RequestedAction: plan.Action,
				EffectiveAction: clampAction(plan.Action, cfg.MaxAction),
				Messages:        []ConnectorMessage{msg},
				Hint:            plan.Hint,
			})
		}
	}
	return envelopes, nil
}

// pushInboundToPersonalAgent posts an evaluated InboundEventEnvelope to the local
// agent-runtime Unix socket (ROAMI_AGENT_SOCKET) when available.
func pushInboundToPersonalAgent(env InboundEventEnvelope) error {
	sock := strings.TrimSpace(os.Getenv("ROAMI_AGENT_SOCKET"))
	if sock == "" {
		return nil
	}
	body, err := json.Marshal(env)
	if err != nil {
		return err
	}
	client := &http.Client{
		Timeout: 10 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			},
		},
	}
	req, err := http.NewRequest(http.MethodPost, "http://roami-agent/v1/main-conversation/inbound-events", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	owner := strings.TrimSpace(os.Getenv("ROAMI_OWNER"))
	if owner == "" {
		owner = "local"
	}
	req.Header.Set("X-Roami-Owner", owner)
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("agent-runtime inbound-events returned HTTP %d", resp.StatusCode)
	}
	return nil
}
