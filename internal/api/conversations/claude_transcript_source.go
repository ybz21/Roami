package conversations

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"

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
	dir, _ := os.Readlink(filepath.Join("/proc", strconv.Itoa(pid), "cwd"))
	return dir
}

func uniqueTranscriptProcess(p AgentProcess, children map[int][]int) bool {
	dir := processDirectory(p.Pid)
	if dir == "" {
		return false
	}
	for _, pids := range children {
		for _, other := range pids {
			if other != p.Pid && processDirectory(other) == dir {
				argv := processArgv(other)
				if argvIsClaude(argv) || argvIsCodex(argv) {
					return false
				}
			}
		}
	}
	return true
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
	if err != nil || identity != "linux:"+strconv.Itoa(pid)+":"+record.ProcStart {
		return ""
	}
	return record.SessionID
}
