package group

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/ybz21/Roami/internal/runtime"
	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
)

type groupInfo struct {
	Group  string `json:"group"`
	Total  int    `json:"total"`
	Alive  int    `json:"alive"`
	Status string `json:"status"`
}

type groupStatus struct {
	Group string     `json:"group"`
	Tasks []taskInfo `json:"tasks"`
}

type taskInfo struct {
	Name     string `json:"name"`
	Label    string `json:"label,omitempty"`
	Type     string `json:"type"`
	Status   string `json:"status"`
	Process  string `json:"process"`
	ExitCode string `json:"exit_code"`
	Task     string `json:"task"`
}

type collectResult struct {
	Group   string         `json:"group"`
	Results []collectEntry `json:"results"`
}

type collectEntry struct {
	Task   string `json:"task"`
	Label  string `json:"label,omitempty"`
	Type   string `json:"type"`
	Prompt string `json:"prompt"`
	Output string `json:"output"`
}

func ListJSON(rt runtime.Runtime, w io.Writer) error {
	matches, _ := filepath.Glob(filepath.Join(rt.GroupsDir, "*.group"))
	_, live, closeHost := liveNativeStates(rt)
	defer closeHost()
	var groups []groupInfo
	for _, f := range matches {
		name := strings.TrimSuffix(filepath.Base(f), ".group")
		sessions, err := rt.GroupSessions(name)
		if err != nil {
			continue
		}
		alive := 0
		for _, s := range sessions {
			if st, ok := live[s]; ok && st.Status == sessionbackend.StatusAlive {
				alive++
			}
		}
		status := "done"
		if alive == len(sessions) && len(sessions) > 0 {
			status = "running"
		} else if alive > 0 {
			status = "partial"
		}
		groups = append(groups, groupInfo{Group: name, Total: len(sessions), Alive: alive, Status: status})
	}
	return json.NewEncoder(w).Encode(groups)
}

func StatusJSON(rt runtime.Runtime, group string, w io.Writer) error {
	sessions, err := rt.GroupSessions(group)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "group not found"})
		return fmt.Errorf("group not found: %s", group)
	}
	backend, live, closeHost := liveNativeStates(rt)
	defer closeHost()
	res := groupStatus{Group: group, Tasks: []taskInfo{}}
	for _, sess := range sessions {
		item := taskInfo{Name: sess, Label: rt.TaskLabel(sess), Type: rt.TaskType(sess), Status: "exited", Task: rt.TaskDesc(sess)}
		if st, ok := live[sess]; ok {
			if st.Status == sessionbackend.StatusExited {
				item.Status = "done"
				if backend != nil {
					ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
					if obs, err := backend.Observe(ctx, sess); err == nil && obs.ExitCode != nil {
						item.ExitCode = strconv.Itoa(*obs.ExitCode)
					}
					cancel()
				}
			} else {
				item.Status = "running"
			}
		}
		res.Tasks = append(res.Tasks, item)
	}
	return json.NewEncoder(w).Encode(res)
}

func CollectJSON(rt runtime.Runtime, group string, w io.Writer) error {
	sessions, err := rt.GroupSessions(group)
	if err != nil {
		return fmt.Errorf("group not found: %s", group)
	}
	backend, live, closeHost := liveNativeStates(rt)
	defer closeHost()
	res := collectResult{Group: group, Results: []collectEntry{}}
	for _, sess := range sessions {
		output := ""
		logPath := filepath.Join(rt.LogsDir, sess+".log")
		if b, err := os.ReadFile(logPath); err == nil {
			output = tailString(string(b), 200)
		} else if out, err := captureGroupSession(rt, backend, live, sess, 200); err == nil {
			output = out
		}
		res.Results = append(res.Results, collectEntry{
			Task:   sess,
			Label:  rt.TaskLabel(sess),
			Type:   rt.TaskType(sess),
			Prompt: rt.TaskDescRaw(sess),
			Output: output,
		})
	}
	return json.NewEncoder(w).Encode(res)
}

func tailString(s string, n int) string {
	lines := strings.Split(s, "\n")
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}
