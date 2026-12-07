package conversations

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	sessionbackend "github.com/ybz21/Roami/internal/session/backend"
	"github.com/ybz21/Roami/internal/terminal"
)

func (a *Handler) claudeSessionTranscript(ctx context.Context, name string, status bool) (AgentProcess, string) {
	observed, ok := a.Sessions.NativeSession(ctx, name)
	if !ok || observed.Status != sessionbackend.StatusAlive {
		return AgentProcess{}, ""
	}
	provider, managed := terminalTranscriptProvider(observed, "claude")
	p := AgentProcess{Kind: "claude", Dir: observed.Cwd}
	pane, ok := observed.ProcessForPane(observed.ActivePaneID)
	if inspector, supported := terminal.NewBackend().(terminal.ProcessInspector); supported && ok && pane.ProcessID != "" {
		identity, _ := inspector.ProcessIdentity(pane.PID)
		if identity != pane.ProcessID {
			return AgentProcess{}, ""
		}
	}
	if provider != "" && !status {
		return p, claudeTranscriptSource(p, provider, nil)
	}
	children := procChildren()
	if ok {
		kind, pid := registeredAgentInTree(pane.PID, children, func(pid int) []string {
			if procStopped(pid) {
				return nil
			}
			return processArgv(pid)
		})
		if kind == "claude" {
			p.Pid = pid
			if dir := processDirectory(pid); dir != "" {
				p.Dir = dir
			}
		}
	}
	file := claudeTranscriptSource(p, provider, func() bool {
		return !managed && uniqueTranscriptProcess(p, children)
	})
	return p, file
}

// A verified provider ID is authoritative even while its JSONL is being created.
func claudeTranscriptSource(p AgentProcess, provider string, mayGuess func() bool) string {
	if provider != "" {
		return providerTranscriptFile(claudeTranscriptRoot(), provider+".jsonl", true)
	}
	if p.Pid == 0 {
		return ""
	}
	argv := procArgvOf(p.Pid)
	pdir := projectDirFor(p.Dir)
	if id := claudeProcessID(p.Pid, argv); id != "" {
		return findTranscript(claudeTranscriptRoot(), pdir, id)
	}
	if pdir != "" && mayGuess != nil && mayGuess() {
		return pickTranscript(pdir, argv, procStartOf(p.Pid))
	}
	return ""
}

func processDirectory(pid int) string {
	inspector, ok := terminal.NewBackend().(terminal.ProcessInspector)
	if !ok {
		return ""
	}
	dir, _ := inspector.CurrentDir(pid)
	return dir
}

func uniqueTranscriptProcess(p AgentProcess, children map[int][]int) bool {
	argv := procArgvOf
	if runtime.GOOS == "darwin" {
		// Query Ps once because individual argv reads also require a subprocess on macOS.
		out, err := exec.Command("ps", "-axo", "pid=", "-o", "command=").Output()
		if err != nil {
			return false
		}
		commands := make(map[int][]string)
		for _, line := range strings.Split(string(out), "\n") {
			fields := strings.Fields(strings.ToLower(line))
			if len(fields) > 1 {
				if pid, err := strconv.Atoi(fields[0]); err == nil {
					commands[pid] = fields[1:]
				}
			}
		}
		argv = func(pid int) []string { return commands[pid] }
	}
	return soleTranscriptProcess(p, children, processDirectory, argv, darwinProcessDirectory)
}

func soleTranscriptProcess(p AgentProcess, children map[int][]int, directory func(int) string, argv func(int) []string, alternateDirectory func(int) string) bool {
	var matches func([]string) bool
	switch p.Kind {
	case "claude":
		matches = argvIsClaude
	case "codex":
		matches = argvIsCodex
	default:
		return false
	}
	dir := directory(p.Pid)
	if dir == "" {
		dir = p.Dir
		if dir == "" {
			return false
		}
		if resolved, err := filepath.EvalSymlinks(dir); err == nil {
			dir = resolved
		}
	}
	for _, pids := range children {
		for _, other := range pids {
			if other == p.Pid {
				continue
			}
			otherDir := directory(other)
			if otherDir != "" && otherDir != dir || !matches(argv(other)) {
				continue
			}
			if otherDir == "" {
				otherDir = alternateDirectory(other)
			}
			if otherDir == "" || otherDir == dir {
				return false
			}
		}
	}
	return true
}

func darwinProcessDirectory(pid int) string {
	if runtime.GOOS != "darwin" {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "lsof", "-a", "-p", strconv.Itoa(pid), "-d", "cwd", "-Fn").Output()
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(out), "\n") {
		if name, ok := strings.CutPrefix(line, "n"); ok && filepath.IsAbs(name) {
			return name
		}
	}
	return ""
}

func claudeProcessID(pid int, argv []string) string {
	if id := claudeProcessSession(pid); id != "" {
		return id
	}
	return argvSessionID(argv)
}

func claudeProcessSession(pid int) string {
	raw, err := os.ReadFile(filepath.Join(claudeConfigDir(), "sessions", strconv.Itoa(pid)+".json"))
	if err != nil {
		return ""
	}
	var record struct {
		PID       int    `json:"pid"`
		ProcStart string `json:"procStart"`
		SessionID string `json:"sessionId"`
	}
	if json.Unmarshal(raw, &record) != nil || record.PID != pid || record.ProcStart == "" || !uuidLike.MatchString(record.SessionID) {
		return ""
	}
	inspector, ok := terminal.NewBackend().(terminal.ProcessInspector)
	if !ok {
		return ""
	}
	identity, err := inspector.ProcessIdentity(pid)
	if err != nil || !matchesProcessStart(identity, pid, record.ProcStart) {
		return ""
	}
	return record.SessionID
}

func matchesProcessStart(identity string, pid int, token string) bool {
	fields := strings.SplitN(identity, ":", 3)
	return token != "" && len(fields) == 3 && fields[0] != "" && fields[1] == strconv.Itoa(pid) && fields[2] == token
}
