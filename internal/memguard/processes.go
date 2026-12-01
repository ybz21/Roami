package memguard

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Process struct {
	PID       int    `json:"pid"`
	PPID      int    `json:"ppid"`
	Name      string `json:"name"`
	Command   string `json:"command"`
	State     string `json:"state"`
	RSS       int64  `json:"rss"`
	Swap      int64  `json:"swap"`
	Start     string `json:"start"`
	Protected bool   `json:"protected"`
	ReadOnly  bool   `json:"readOnly,omitempty"`
	cpuTicks  uint64
}

func processStat(data string) (int, string, string, error) {
	fields, err := processStatFields(data)
	if err != nil {
		return 0, "", "", err
	}
	parent, err := strconv.Atoi(fields[1])
	return parent, fields[0], fields[19], err
}

func processStatFields(data string) ([]string, error) {
	end := strings.LastIndex(data, ")")
	if end < 0 {
		return nil, fmt.Errorf("invalid process stat")
	}
	fields := strings.Fields(data[end+1:])
	if len(fields) < 20 {
		return nil, fmt.Errorf("incomplete process stat")
	}
	return fields, nil
}

func readProcess(pid int) (Process, error) {
	dir := filepath.Join("/proc", strconv.Itoa(pid))
	stat, err := os.ReadFile(filepath.Join(dir, "stat"))
	if err != nil {
		return Process{}, err
	}
	fields, err := processStatFields(string(stat))
	if err != nil {
		return Process{}, err
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return Process{}, err
	}
	status, err := os.ReadFile(filepath.Join(dir, "status"))
	if err != nil {
		return Process{}, err
	}
	user, _ := strconv.ParseUint(fields[11], 10, 64)
	system, _ := strconv.ParseUint(fields[12], 10, 64)
	p := Process{PID: pid, PPID: parent, State: fields[0], Start: fields[19], cpuTicks: user + system}
	for _, line := range strings.Split(string(status), "\n") {
		key, value, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		switch key {
		case "Name":
			p.Name = strings.TrimSpace(value)
		case "VmRSS", "VmSwap":
			fields := strings.Fields(value)
			if len(fields) > 0 {
				n, _ := strconv.ParseInt(fields[0], 10, 64)
				if key == "VmRSS" {
					p.RSS = n << 10
				} else {
					p.Swap = n << 10
				}
			}
		}
	}
	command, _ := os.ReadFile(filepath.Join(dir, "cmdline"))
	if len(command) > 4096 {
		command = command[:4096]
	}
	p.Command = strings.TrimSpace(strings.ReplaceAll(string(command), "\x00", " "))
	return p, nil
}

func processScopes(panes []int) (map[string]bool, error) {
	scopes := map[string]bool{}
	if len(panes) == 0 {
		return nil, fmt.Errorf("SESSION_PROCESS_UNAVAILABLE")
	}
	for _, pid := range panes {
		dir, err := freezeDirectory(pid)
		if err != nil {
			return nil, fmt.Errorf("SESSION_PROCESS_UNAVAILABLE: %w", err)
		}
		scopes[dir] = true
	}
	return scopes, nil
}

func inProcessScopes(pid int, scopes map[string]bool) bool {
	dir := cgroupDir(pid)
	for root := range scopes {
		if dir == root || strings.HasPrefix(dir, root+"/") {
			return true
		}
	}
	return false
}

func StopProcess(panes []int, pid int, start string, force bool) error {
	scopes, err := processScopes(panes)
	if err != nil {
		return err
	}
	if pid <= 1 || pid == os.Getpid() {
		return fmt.Errorf("SESSION_PROCESS_PROTECTED")
	}
	for _, root := range panes {
		if root == pid {
			return fmt.Errorf("SESSION_PROCESS_PROTECTED")
		}
	}
	return signalProcess(pid, start, force, scopes)
}

// ProcessDescendsFrom verifies a caller against its terminal pane process.
func ProcessDescendsFrom(pid, ancestor int) bool {
	for pid > 1 && ancestor > 1 {
		if pid == ancestor {
			return true
		}
		stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
		if err != nil {
			return false
		}
		parent, _, _, err := processStat(string(stat))
		if err != nil || parent == pid {
			return false
		}
		pid = parent
	}
	return false
}
