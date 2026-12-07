package swarm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/terminal/tmux"
)

type scheduleSlot struct {
	Slot     string `json:"slot"`
	DailyAt  string `json:"dailyAt"`
	Weekdays []int  `json:"weekdays,omitempty"`
	Label    string `json:"label,omitempty"`
	Guidance string `json:"guidance,omitempty"`
}

type quietHours struct {
	Start string `json:"start"`
	End   string `json:"end"`
}

type scheduleConfig struct {
	Enabled       bool           `json:"enabled"`
	Timezone      string         `json:"timezone"`
	PulseInterval int            `json:"pulseIntervalMs"`
	Slots         []scheduleSlot `json:"slots"`
	QuietHours    *quietHours    `json:"quietHours"`
}

type teamSchedule struct {
	scheduleConfig
	ConfigEpoch int64  `json:"configEpoch"`
	NextSlot    string `json:"nextSlot"`
	NextDueMs   *int64 `json:"nextDueMs"`
	LastOutcome string `json:"lastOutcome"`
}

var scheduleTimePattern = regexp.MustCompile(`^(?:[01][0-9]|2[0-3]):[0-5][0-9]$`)
var scheduleSlotPattern = regexp.MustCompile(`^[a-z][a-z0-9-]{0,39}$`)

func scheduleWeekdays(value string) ([]int, error) {
	invalid := fmt.Errorf("--weekdays 需要 1–7 范围内的单日、区间或逗号分隔列表")
	if start, end, ok := strings.Cut(value, "-"); ok {
		first, firstErr := strconv.Atoi(start)
		last, lastErr := strconv.Atoi(end)
		if firstErr != nil || lastErr != nil || first < 1 || first > last || last > 7 {
			return nil, invalid
		}
		var days []int
		for day := first; day <= last; day++ {
			days = append(days, day)
		}
		return days, nil
	}
	var days []int
	for _, part := range strings.Split(value, ",") {
		day, err := strconv.Atoi(part)
		if err != nil || day < 1 || day > 7 {
			return nil, invalid
		}
		days = append(days, day)
	}
	slices.Sort(days)
	return slices.Compact(days), nil
}

func scheduleSlots(value string) ([]scheduleSlot, error) {
	parts := strings.Split(value, ",")
	if len(parts) > 24 {
		return nil, fmt.Errorf("--slots 最多支持 24 个槽位")
	}
	slots := make([]scheduleSlot, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		at, id, ok := strings.Cut(part, "=")
		if !ok || !scheduleTimePattern.MatchString(at) || !scheduleSlotPattern.MatchString(id) {
			return nil, fmt.Errorf("--slots 需要 HH:MM=slot 格式的逗号分隔列表")
		}
		if seen[id] {
			return nil, fmt.Errorf("槽位 ID 重复：%s", id)
		}
		slots = append(slots, scheduleSlot{Slot: id, DailyAt: at})
		seen[id] = true
	}
	return slots, nil
}

func runSchedule(ctx context.Context, rt runtime.Runtime, args []string, w io.Writer) error {
	if len(args) == 0 {
		return showHelp(w, []string{"schedule"})
	}
	action := args[0]
	var valueFlags, switchFlags string
	switch action {
	case "show", "disable":
	case "set":
		valueFlags = "tz slots weekdays quiet pulse-minutes"
		switchFlags = "clear-quiet disable"
	default:
		return fmt.Errorf("未知团队节拍命令 %q", action)
	}
	opts, err := parseOptions(args[1:], valueFlags, switchFlags)
	if err != nil {
		return err
	}
	if err := opts.arguments(1, 1); err != nil {
		return err
	}
	path, err := swarmPath(opts.args[0])
	if err != nil {
		return err
	}
	var changes scheduleConfig
	if action == "set" {
		changes, err = parseScheduleConfig(opts)
		if err != nil {
			return err
		}
	}
	if action != "show" && (os.Getenv("ROAMI_AGENT_CALLER_ROLE") != "" || os.Getenv("ROAMI_AGENT_TURN_ID") != "") {
		return fmt.Errorf("SWARM_HOST_CREDENTIAL_REQUIRED")
	}
	client, err := newRuntimeClient(rt)
	if err != nil {
		return err
	}
	defer client.close()
	path += "/schedule"
	raw, err := client.request(ctx, http.MethodGet, path, nil)
	if err != nil {
		return err
	}
	if action != "show" {
		raw, err = updateSchedule(ctx, path, raw, action, opts.switches["clear-quiet"], changes)
		if err != nil {
			return err
		}
	}
	if opts.switches["json"] {
		return writeJSON(w, raw)
	}
	var saved teamSchedule
	if err := responseData(raw, &saved); err != nil {
		return err
	}
	return printSchedule(w, saved)
}

func parseScheduleConfig(opts commandOptions) (scheduleConfig, error) {
	config := scheduleConfig{Enabled: !opts.switches["disable"], Timezone: opts.value("tz")}
	if config.Timezone == "" || config.Timezone == "Local" {
		return config, fmt.Errorf("--tz 需要 IANA 时区名称")
	}
	if _, err := time.LoadLocation(config.Timezone); err != nil {
		return config, fmt.Errorf("--tz 需要 IANA 时区名称")
	}
	var err error
	config.Slots, err = scheduleSlots(opts.value("slots"))
	if err != nil {
		return config, err
	}
	if value := opts.value("weekdays"); value != "" {
		days, err := scheduleWeekdays(value)
		if err != nil {
			return config, err
		}
		for i := range config.Slots {
			config.Slots[i].Weekdays = days
		}
	}
	if value := opts.value("quiet"); value != "" {
		start, end, ok := strings.Cut(value, "-")
		if opts.switches["clear-quiet"] || !ok || start == end || !scheduleTimePattern.MatchString(start) || !scheduleTimePattern.MatchString(end) {
			return config, fmt.Errorf("请使用 --quiet HH:MM-HH:MM 或 --clear-quiet")
		}
		config.QuietHours = &quietHours{Start: start, End: end}
	}
	if value := opts.value("pulse-minutes"); value != "" {
		minutes, err := strconv.Atoi(value)
		if err != nil || minutes < 1 || minutes > 1440 {
			return config, fmt.Errorf("--pulse-minutes 需要 1–1440 范围内的整数")
		}
		config.PulseInterval = minutes * 60_000
	}
	return config, nil
}

func updateSchedule(ctx context.Context, path string, raw json.RawMessage, action string, clearQuiet bool, changes scheduleConfig) (json.RawMessage, error) {
	var saved teamSchedule
	if err := responseData(raw, &saved); err != nil {
		return nil, err
	}
	if action == "disable" {
		changes = saved.scheduleConfig
		changes.Enabled = false
	} else {
		if changes.QuietHours == nil && !clearQuiet {
			changes.QuietHours = saved.QuietHours
		}
		if changes.PulseInterval == 0 {
			changes.PulseInterval = saved.PulseInterval
		}
		for i := range changes.Slots {
			slot := &changes.Slots[i]
			for _, previous := range saved.Slots {
				if previous.Slot == slot.Slot {
					slot.Label, slot.Guidance = previous.Label, previous.Guidance
					if slot.Weekdays == nil {
						slot.Weekdays = previous.Weekdays
					}
					break
				}
			}
		}
	}
	payload := struct {
		scheduleConfig
		ExpectedEpoch int64 `json:"expectedConfigEpoch"`
	}{changes, saved.ConfigEpoch}
	return requestHumanMethod(ctx, http.MethodPut, path, payload, 30*time.Second)
}

func printSchedule(w io.Writer, saved teamSchedule) error {
	status := "未启用"
	if saved.Enabled {
		status = "已启用"
	}
	var out strings.Builder
	fmt.Fprintf(&out, "团队定时节拍 %s · %s\n", status, saved.Timezone)
	fmt.Fprintf(&out, "健康脉搏间隔 %s\n", time.Duration(saved.PulseInterval)*time.Millisecond)
	for _, slot := range saved.Slots {
		fmt.Fprintf(&out, "  %s (%s) · %v\n", slot.DailyAt, slot.Slot, slot.Weekdays)
	}
	if saved.QuietHours != nil {
		fmt.Fprintf(&out, "静默 %s–%s\n", saved.QuietHours.Start, saved.QuietHours.End)
	}
	printNextSchedule(&out, &saved)
	if saved.LastOutcome != "" {
		fmt.Fprintln(&out, "最近结果", saved.LastOutcome)
	}
	_, err := io.WriteString(w, out.String())
	return err
}

func printNextSchedule(out *strings.Builder, schedule *teamSchedule) {
	if schedule == nil || !schedule.Enabled || schedule.NextDueMs == nil {
		return
	}
	due := time.UnixMilli(*schedule.NextDueMs).UTC()
	if zone, err := time.LoadLocation(schedule.Timezone); err == nil {
		due = due.In(zone)
	}
	at := due.Format("15:04")
	for _, slot := range schedule.Slots {
		if slot.Slot == schedule.NextSlot {
			at = slot.DailyAt
			break
		}
	}
	fmt.Fprintf(out, "定时节拍 %s (%s) · %s\n", at, schedule.NextSlot, due.Format(time.RFC3339))
}
