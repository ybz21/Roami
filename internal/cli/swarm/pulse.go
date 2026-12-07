package swarm

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func readPulse(ctx context.Context, client *runtimeClient, path string, w io.Writer, jsonOutput bool) error {
	raw, err := client.request(ctx, http.MethodGet, path+"/pulse", nil)
	if err != nil {
		return err
	}
	if jsonOutput {
		return writeJSON(w, raw)
	}
	var pulse struct {
		State    string
		Schedule *teamSchedule
		Goal     *struct {
			NextDueMs *int64
		}
		History []struct {
			AtMs    int64
			Outcome string
			Reason  string
		}
		Members []struct {
			ID    string
			Name  string
			State string
		}
		Approvals []struct {
			State string
		}
		Recovery struct {
			BreakerOpen     bool
			BreakerAttempts int
			UnresolvedCount int
			Blocked         bool
			Reason          string
			LastAttempt     *struct {
				Step   string
				Status string
				Code   string
			}
		}
	}
	if err := responseData(raw, &pulse); err != nil {
		return err
	}
	var out strings.Builder
	fmt.Fprintln(&out, "团队脉搏", pulse.State)
	if n := len(pulse.History); n > 0 {
		beat := pulse.History[n-1]
		fmt.Fprintf(&out, "最近一拍 %s %s\n", pulseTime(beat.AtMs), strings.TrimSpace(beat.Outcome+" "+beat.Reason))
	} else {
		fmt.Fprintln(&out, "暂无脉搏记录")
	}
	if pulse.Goal != nil && pulse.Goal.NextDueMs != nil {
		fmt.Fprintln(&out, "下一拍", pulseTime(*pulse.Goal.NextDueMs))
	}
	printNextSchedule(&out, pulse.Schedule)
	for _, member := range pulse.Members {
		name := member.Name
		if member.ID == "main" {
			name = "Main"
		}
		fmt.Fprintf(&out, "  %s  %s\n", name, member.State)
	}
	pending := 0
	for _, card := range pulse.Approvals {
		if card.State == "waiting_approval" {
			pending++
		}
	}
	fmt.Fprintf(&out, "待批准 %d · 需人工核对的审批 %d\n", pending, len(pulse.Approvals)-pending)
	recovery := pulse.Recovery
	breaker := "closed"
	if recovery.BreakerOpen {
		breaker = "open"
	}
	fmt.Fprintf(&out, "熔断 %s · 受阻拍数 %d · 未决对账 %d\n", breaker, recovery.BreakerAttempts, recovery.UnresolvedCount)
	if recovery.Reason != "" {
		fmt.Fprintln(&out, recovery.Reason)
	}
	if recovery.Blocked {
		fmt.Fprintln(&out, "恢复已阻断，请先完成人工对账")
	}
	if attempt := recovery.LastAttempt; attempt != nil {
		fmt.Fprintln(&out, "最近恢复", strings.TrimSpace(attempt.Step+" "+attempt.Status+" "+attempt.Code))
	}
	_, err = io.WriteString(w, out.String())
	return err
}

func pulseTime(ms int64) string {
	return time.UnixMilli(ms).Local().Format(time.RFC3339)
}
