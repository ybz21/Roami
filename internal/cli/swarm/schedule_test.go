package swarm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/ybz21/Roami/internal/terminal/tmux"
)

const scheduleFixture = `{"data":{"enabled":true,"timezone":"Asia/Shanghai","pulseIntervalMs":900000,"slots":[{"slot":"morning","dailyAt":"09:00","weekdays":[1,2,3,4,5],"label":"Release","guidance":"Verify results"}],"quietHours":{"start":"23:00","end":"08:00"},"configEpoch":4,"nextSlot":"morning","nextDueMs":1796691600000,"lastOutcome":"queued","recent":[{"slot":"morning","outcome":"queued"}]}}`

func TestScheduleShowAndPulseUseTeamTimeZone(t *testing.T) {
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		base := "/v1/swarms/" + fixtureID
		if r.Method != http.MethodGet {
			t.Errorf("unexpected method: %s", r.Method)
		}
		switch r.URL.Path {
		case base + "/schedule":
			_, _ = io.WriteString(w, scheduleFixture)
		case base + "/pulse":
			var data map[string]json.RawMessage
			if err := json.Unmarshal([]byte(scheduleFixture), &data); err != nil {
				t.Error(err)
			}
			apiReply(w, map[string]any{"state": "healthy", "schedule": data["data"]})
		default:
			t.Errorf("unexpected request: %s", r.URL.Path)
		}
	})
	const next = "定时节拍 09:00 (morning) · 2026-12-08T09:00:00+08:00"
	for _, args := range [][]string{{"schedule", "show", fixtureID}, {"pulse", fixtureID}} {
		got := commandResult(t, rt, args...)
		if !strings.Contains(got, next) {
			t.Errorf("missing team-local date: %s", got)
		}
	}
	if raw := commandResult(t, rt, "schedule", "show", fixtureID, "--json"); strings.TrimSpace(raw) != scheduleFixture {
		t.Errorf("did not preserve full schedule: %s", raw)
	}
}

func TestScheduleSetDisableAndConflict(t *testing.T) {
	t.Setenv("ROAMI_AGENT_CALLER_ROLE", "")
	t.Setenv("ROAMI_AGENT_TURN_ID", "")
	type input struct {
		scheduleConfig
		ConfigEpoch int64 `json:"expectedConfigEpoch"`
	}
	requests := make(chan input, 3)
	rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/swarms/"+fixtureID+"/schedule" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		switch r.Method {
		case http.MethodGet:
			_, _ = io.WriteString(w, scheduleFixture)
		case http.MethodPut:
			if r.Header.Get("X-Roami-Owner") != "" {
				t.Error("schedule write must use authenticated web proxy")
			}
			var body input
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Error(err)
			}
			requests <- body
			if body.Timezone == "UTC" {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"error":{"code":"SWARM_SCHEDULE_REVISION_CHANGED"}}`)
				return
			}
			_, _ = io.WriteString(w, scheduleFixture)
		default:
			t.Errorf("unexpected method: %s", r.Method)
		}
	})
	commandResult(t, rt, "schedule", "set", fixtureID, "--tz", "Asia/Shanghai", "--slots", "10:00=morning,15:00=afternoon",
		"--weekdays", "5,1,1,3", "--clear-quiet", "--pulse-minutes", "30", "--json")
	got := <-requests
	if !got.Enabled || got.ConfigEpoch != 4 || got.PulseInterval != 1_800_000 || got.QuietHours != nil ||
		len(got.Slots) != 2 || !reflect.DeepEqual(got.Slots[0], scheduleSlot{
		Slot: "morning", DailyAt: "10:00", Weekdays: []int{1, 3, 5}, Label: "Release", Guidance: "Verify results",
	}) || !reflect.DeepEqual(got.Slots[1].Weekdays, []int{1, 3, 5}) {
		t.Fatalf("unexpected schedule payload: %+v", got)
	}
	commandResult(t, rt, "schedule", "disable", fixtureID, "--json")
	got = <-requests
	if got.Enabled || got.ConfigEpoch != 4 || got.PulseInterval != 900_000 || len(got.Slots) != 1 ||
		got.QuietHours == nil || got.QuietHours.Start != "23:00" || got.Slots[0].DailyAt != "09:00" {
		t.Fatalf("disable did not preserve configuration: %+v", got)
	}
	err := runCommand(context.Background(), rt, []string{"schedule", "set", fixtureID, "--tz", "UTC", "--slots", "09:00=morning",
		"--weekdays", "1-5", "--quiet", "12:00-14:00", "--disable"}, io.Discard, strings.NewReader(""))
	var rejected *runtimeError
	if !errors.As(err, &rejected) || rejected.status != http.StatusConflict || rejected.code != "SWARM_SCHEDULE_REVISION_CHANGED" {
		t.Fatalf("expected conflict, got %v", err)
	}
	got = <-requests
	if got.Enabled || got.QuietHours == nil || got.QuietHours.Start != "12:00" ||
		!reflect.DeepEqual(got.Slots[0].Weekdays, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("unexpected flags: %+v", got)
	}
}

func TestScheduleHelpAndInputValidation(t *testing.T) {
	for _, args := range [][]string{{"schedule"}, {"schedule", "set", "-h"}, {"schedule", "show", "help"}, {"help", "schedule", "disable"}} {
		if help := commandResult(t, runtime.Runtime{}, args...); !strings.Contains(help, "团队") || strings.Contains(help, "蜂"+"群") {
			t.Errorf("unexpected help: %s", help)
		}
	}
	for _, flags := range [][]string{
		{"--tz", "Invalid/Zone", "--slots", "09:00=am"},
		{"--tz", "UTC", "--slots", "09:00=am,09:00=am"},
		{"--tz", "UTC", "--slots", "25:30=am"},
		{"--tz", "UTC", "--slots", "09:00=am", "--quiet", "23:00-08:00", "--clear-quiet"},
		{"--tz", "UTC", "--slots", "09:00=am", "--weekdays", "5-1"},
		{"--tz", "UTC", "--slots", "09:00=am", "--weekdays", "1,0"},
		{"--tz", "UTC", "--slots", "09:00=am", "--pulse-minutes", "0"},
	} {
		rt := fixtureRuntime(t, func(w http.ResponseWriter, r *http.Request) {
			t.Errorf("invalid schedule reached runtime: %s", r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
		})
		args := append([]string{"schedule", "set", fixtureID}, flags...)
		if err := runCommand(context.Background(), rt, args, io.Discard, strings.NewReader("")); err == nil {
			t.Errorf("invalid flags passed: %v", flags)
		}
	}
	t.Setenv("ROAMI_AGENT_CALLER_ROLE", "main")
	err := runCommand(context.Background(), runtime.Runtime{}, []string{"schedule", "disable", fixtureID}, io.Discard, strings.NewReader(""))
	if err == nil || err.Error() != "SWARM_HOST_CREDENTIAL_REQUIRED" {
		t.Fatalf("managed caller attempted a schedule write: %v", err)
	}
}
