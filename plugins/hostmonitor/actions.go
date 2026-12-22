package hostmonitor

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/pkg/plugin/sdk"
)

var validContainerNameRe = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)

// ProcessActionResult is returned by host-monitor.process-action.
type ProcessActionResult struct {
	PID     int    `json:"pid"`
	Action  string `json:"action"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// ContainerStopResult is returned by host-monitor.container-stop.
type ContainerStopResult struct {
	Name    string `json:"name"`
	OK      bool   `json:"ok"`
	Message string `json:"message,omitempty"`
}

// CleanOrphansResult is returned by host-monitor.clean-orphans.
type CleanOrphansResult struct {
	Applied    bool         `json:"applied"`
	Matched    int          `json:"matched"`
	Terminated int          `json:"terminated"`
	TotalBytes uint64       `json:"totalBytes"`
	Items      []OrphanItem `json:"items,omitempty"`
	Errors     []string     `json:"errors,omitempty"`
}

func validateContainerName(name string) bool {
	return validContainerNameRe.MatchString(name)
}

func processAction(_ *sdk.Ctx, args map[string]string) (any, error) {
	pidStr := strings.TrimSpace(args["pid"])
	action := strings.TrimSpace(args["action"])
	pid, err := strconv.Atoi(pidStr)
	if err != nil || pid <= 1 {
		return nil, fmt.Errorf("invalid pid: %q", pidStr)
	}
	if action != "renice" && action != "terminate" {
		return nil, fmt.Errorf("unsupported process action: %q (want renice or terminate)", action)
	}
	var expectedStartTime uint64
	if st := strings.TrimSpace(args["startTime"]); st != "" {
		v, perr := strconv.ParseUint(st, 10, 64)
		if perr != nil {
			return nil, fmt.Errorf("invalid startTime: %q", st)
		}
		expectedStartTime = v
	}
	return executeProcessAction(pid, action, expectedStartTime)
}

func containerStop(_ *sdk.Ctx, args map[string]string) (any, error) {
	name := strings.TrimSpace(args["name"])
	if !validateContainerName(name) {
		return nil, fmt.Errorf("invalid container name: %q", name)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "docker", "stop", name).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			msg = err.Error()
		}
		return ContainerStopResult{Name: name, OK: false, Message: msg}, fmt.Errorf("docker stop %s: %s", name, msg)
	}
	return ContainerStopResult{Name: name, OK: true, Message: strings.TrimSpace(string(out))}, nil
}

func cleanOrphans(ctx *sdk.Ctx, args map[string]string) (any, error) {
	apply := args["apply"] == "1"
	return executeCleanOrphans(ctx.StorageDir, apply)
}
