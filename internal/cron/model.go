package cron

import (
	"errors"
	"fmt"
	"strings"
	"time"
)

var (
	ErrNotFound = errors.New("CRON_JOB_NOT_FOUND")
	ErrExists   = errors.New("CRON_JOB_EXISTS")
	ErrInvalid  = errors.New("CRON_INVALID_INPUT")
)

type Config struct {
	Name        string `json:"name"`
	Cron        string `json:"cron"`
	Timezone    string `json:"timezone"`
	Action      string `json:"action"`
	Provider    string `json:"provider"`
	Prompt      string `json:"prompt"`
	Workdir     string `json:"workdir"`
	Interactive bool   `json:"interactive"`
	Command     string `json:"command"`
	Notify      bool   `json:"notify"`
	Artifact    string `json:"artifact"`
}

type Job struct {
	Config
	Enabled   bool   `json:"enabled"`
	Schedule  string `json:"schedule"`
	NextRun   int64  `json:"nextRun"`
	NextRunAt string `json:"nextRunAt"`
	LastRun   int64  `json:"lastRun"`
	LastRunAt string `json:"lastRunAt"`
	Runs      int    `json:"runs"`
}

func (j *Job) format() {
	j.Schedule = j.Cron
	location, err := scheduleLocation(j.Timezone)
	if err != nil {
		return
	}
	j.NextRunAt = formatTime(j.NextRun, location)
	j.LastRunAt = formatTime(j.LastRun, location)
}

type Run struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	At            int64  `json:"at"`
	AtStr         string `json:"atStr"`
	Trigger       string `json:"trigger"`
	Action        string `json:"action"`
	OK            bool   `json:"ok"`
	Error         string `json:"error,omitempty"`
	Session       string `json:"session,omitempty"`
	Interactive   bool   `json:"interactive"`
	Exit          *int   `json:"exit,omitempty"`
	Output        string `json:"output,omitempty"`
	DoneAt        int64  `json:"doneAt"`
	TookSec       int64  `json:"tookSec"`
	Artifact      string `json:"artifact,omitempty"`
	ArtifactSize  int64  `json:"artifactSize"`
	CommandSHA256 string `json:"commandSha256,omitempty"`
	notify        bool
}

type Status struct {
	Resident        bool   `json:"resident"`
	Running         bool   `json:"running"`
	TickIntervalSec int    `json:"tickIntervalSec"`
	HeartbeatAt     int64  `json:"heartbeatAt"`
	TotalJobs       int    `json:"totalJobs"`
	EnabledJobs     int    `json:"enabledJobs"`
	NextJob         string `json:"nextJob"`
	NextRunAt       string `json:"nextRunAt"`
	NextRun         int64  `json:"nextRun"`
}

func formatTime(unix int64, location *time.Location) string {
	if unix <= 0 {
		return ""
	}
	return time.Unix(unix, 0).In(location).Format(time.DateTime)
}

func validateAction(j Config) error {
	switch j.Action {
	case "agent":
		if strings.TrimSpace(j.Prompt) == "" {
			return fmt.Errorf("%w: action=agent requires a prompt", ErrInvalid)
		}
	case "exec":
		if strings.TrimSpace(j.Command) == "" {
			return fmt.Errorf("%w: action=exec requires a command", ErrInvalid)
		}
	default:
		return fmt.Errorf("%w: unknown action %q", ErrInvalid, j.Action)
	}
	return nil
}
