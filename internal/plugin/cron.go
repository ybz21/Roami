package plugin

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/ybz21/Roami/internal/cron"
	"github.com/ybz21/Roami/pkg/plugin/rpc"
)

const cronPluginID = "roam.cron"

func (h *HostAPI) builtinCron(params json.RawMessage) (any, error) {
	if h.Plugin.Manifest.ID != cronPluginID || h.Plugin.Manifest.Runtime.Kind != "builtin" {
		return nil, &rpc.Error{Code: rpc.CodePermissionDenied, Message: "reserved for the builtin cron adapter"}
	}
	var req struct {
		Command string            `json:"command"`
		Args    map[string]string `json:"args"`
	}
	if err := json.Unmarshal(params, &req); err != nil {
		return nil, err
	}
	s, err := cron.Open(h.Env.RT.HomeDir, h.Env.RT.DataDir, "")
	if err != nil {
		return nil, err
	}
	result, err := legacyCron(s, req.Command, req.Args)
	outcome := "ok"
	if err != nil {
		outcome = err.Error()
	}
	h.audit("cron."+req.Command, req.Args["name"], "allowed", outcome)
	return result, err
}

func legacyCron(s *cron.Service, command string, args map[string]string) (any, error) {
	name := strings.TrimSpace(args["name"])
	switch command {
	case "add":
		options := cron.WriteOptions{RequireSameEnabled: true}
		_, timezoneProvided := args["timezone"]
		options.PreserveTimezone = !timezoneProvided
		if raw, provided := args["enabled"]; provided {
			enabled, err := strconv.ParseBool(strings.TrimSpace(raw))
			if err != nil {
				return nil, fmt.Errorf("--enabled must be true or false")
			}
			options.Enabled = &enabled
		}
		return s.AddOrUpdate(cron.Config{
			Name: name, Cron: args["cron"], Timezone: args["timezone"], Action: args["action"],
			Provider: args["provider"], Prompt: args["prompt"], Workdir: args["workdir"],
			Interactive: legacyTrue(args["interactive"]), Command: args["command"],
			Notify: legacyTrue(args["notify"]), Artifact: args["artifact"],
		}, options)
	case "list":
		jobs, err := s.List()
		return map[string]any{"count": len(jobs), "jobs": jobs, "scopedScheduler": true}, err
	case "remove":
		return map[string]any{"removed": name}, s.Remove(name)
	case "enable", "disable":
		return s.SetEnabled(name, command == "enable")
	case "run":
		run, err := s.RunNow(context.Background(), name)
		if err == nil && run.Error != "" {
			err = errors.New(run.Error)
		}
		return map[string]any{"fired": name, "result": run}, err
	case "runs":
		limit := 20
		if value := strings.TrimSpace(args["limit"]); value != "" {
			var err error
			limit, err = strconv.Atoi(value)
			if err != nil || limit <= 0 {
				return nil, fmt.Errorf("--limit must be a positive integer")
			}
		}
		runs, err := s.Runs(name, limit)
		return map[string]any{"count": len(runs), "runs": runs}, err
	case "preview":
		count, _ := strconv.Atoi(strings.TrimSpace(args["count"]))
		if count < 1 || count > 20 {
			count = 5
		}
		return s.Preview(args["cron"], args["timezone"], count)
	case "tick":
		names, err := legacyScope(args)
		if err != nil {
			return nil, err
		}
		fired, err := s.Tick(context.Background(), names)
		if errors.Is(err, cron.ErrNotFound) {
			return nil, fmt.Errorf("CRON_JOB_SCOPE_NOT_FOUND: %w", err)
		}
		return map[string]any{"count": len(fired), "fired": fired}, err
	}
	return nil, fmt.Errorf("unknown cron command %q", command)
}

func legacyTrue(raw string) bool {
	raw = strings.TrimSpace(raw)
	return raw == "true" || raw == "1"
}

func legacyScope(args map[string]string) ([]string, error) {
	for key := range args {
		if key != "name" && key != "names" && key != "json" {
			return nil, fmt.Errorf("INVALID_CRON_JOB_SCOPE: unknown option %q", key)
		}
	}
	raw, present := args["names"]
	name, single := args["name"]
	if present && single {
		return nil, fmt.Errorf("INVALID_CRON_JOB_SCOPE: use --name or --names")
	}
	var names []string
	if single {
		names = []string{name}
	} else if present {
		if err := json.Unmarshal([]byte(raw), &names); err != nil || len(names) == 0 {
			return nil, fmt.Errorf("INVALID_CRON_JOB_SCOPE: --names requires a nonempty JSON array")
		}
	}
	seen := make(map[string]bool, len(names))
	for _, name := range names {
		if name == "" || strings.TrimSpace(name) != name || seen[name] {
			return nil, fmt.Errorf("INVALID_CRON_JOB_SCOPE: names must be nonempty and unique")
		}
		seen[name] = true
	}
	return names, nil
}
